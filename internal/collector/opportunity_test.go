package collector

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
	"github.com/Zzhihon/gatepulse/internal/store/sqlite"
)

type fakeOppAdapter struct {
	id         string
	mu         sync.Mutex
	oppWindows []domain.Window
	oppCalls   atomic.Int32
	returnNil  bool
}

func (f *fakeOppAdapter) ID() string { return f.id }
func (f *fakeOppAdapter) Capabilities(context.Context) (ports.Capabilities, error) {
	return ports.Capabilities{RequestHealth: true, AttemptHealth: true}, nil
}
func (f *fakeOppAdapter) Traffic(context.Context, domain.Window) ([]domain.TrafficBucket, error) {
	return nil, nil
}
func (f *fakeOppAdapter) TopUsers(context.Context, domain.Window) ([]domain.UserErrorEntry, error) {
	return nil, nil
}
func (f *fakeOppAdapter) Supply(context.Context) (domain.SupplySnapshot, error) {
	return domain.SupplySnapshot{SourceID: f.id}, nil
}
func (f *fakeOppAdapter) ErrorSummary(context.Context, domain.Window) ([]domain.ErrorSignature, error) {
	return nil, nil
}
func (f *fakeOppAdapter) Opportunity5m(_ context.Context, w domain.Window) ([]domain.OpportunityBucket, error) {
	f.oppCalls.Add(1)
	f.mu.Lock()
	f.oppWindows = append(f.oppWindows, w)
	retNil := f.returnNil
	f.mu.Unlock()
	if retNil {
		return nil, nil
	}
	var out []domain.OpportunityBucket
	for ts := w.From.UTC().Truncate(5 * time.Minute); ts.Before(w.To.UTC()); ts = ts.Add(5 * time.Minute) {
		out = append(out, domain.OpportunityBucket{
			SourceID:     f.id,
			BucketAt:     ts,
			Kind:         domain.OpportunityKindTimeoutSwitch,
			ModelRef:     "claude-sonnet-4-6",
			ProviderRef:  "prov-a",
			ProviderName: "Pool A",
			KeyRef:       "k-a",
			KeyName:      "key-a",
			TriggerCode:  "TIMEOUT",
			Requests:     1,
			Attempts:     1,
			WastedWaitMs: 60_000,
		})
	}
	return out, nil
}

func TestRunnerOpportunityRunOnceAnd24hWarmup(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "opp-runner.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	cfg := config.Default()
	cfg.Gateway.Type = "cchp"
	gw := &fakeOppAdapter{id: "cchp-prod"}
	r := NewRunner(cfg, gw, nil, nil, st, nil, nil, nil)

	// 1. RunOnce polls trailing 15m aligned to 5m boundary and stores opportunity_5m buckets
	now := time.Now().UTC().Truncate(time.Minute)
	r.RunOnce(ctx, now)
	if got := gw.oppCalls.Load(); got != 1 {
		t.Fatalf("expected 1 Opportunity5m call from RunOnce, got %d", got)
	}
	gw.mu.Lock()
	w0 := gw.oppWindows[0]
	gw.mu.Unlock()
	if w0.From.Minute()%5 != 0 || w0.To.Sub(w0.From) < 15*time.Minute || w0.To.Sub(w0.From) > 20*time.Minute {
		t.Fatalf("expected 5m-aligned ~15m polling window, got [%v, %v)", w0.From, w0.To)
	}

	// 2. Startup 24h warmup runs 48 x 30m chunks when store has < 20h of buckets
	r.warmupOpportunities24h(ctx, 0)
	if got := gw.oppCalls.Load(); got != 49 {
		t.Fatalf("expected 1 (RunOnce) + 48 (warmup chunks) = 49 calls, got %d", got)
	}
	stored, err := st.ListOpportunityBuckets5m(ctx, "cchp-prod", now.Add(-25*time.Hour), now.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("ListOpportunityBuckets5m: %v", err)
	}
	if len(stored) < 280 {
		t.Fatalf("expected ~288 5m buckets across 24h after warmup, got %d", len(stored))
	}

	// 3. A fresh Runner pointing to the SAME store skips 24h warmup because >= 20h coverage already exists
	gw2 := &fakeOppAdapter{id: "cchp-prod"}
	r2 := NewRunner(cfg, gw2, nil, nil, st, nil, nil, nil)
	r2.warmupOpportunities24h(ctx, 0)
	if got := gw2.oppCalls.Load(); got != 0 {
		t.Fatalf("expected warmup skipped when store already has >=20h coverage, got %d calls", got)
	}

	// 4. Undefined function (nil, nil) stops warmup cleanly after 1 probe
	stEmpty, err := sqlite.Open(filepath.Join(t.TempDir(), "opp-empty.db"))
	if err != nil {
		t.Fatalf("open empty sqlite: %v", err)
	}
	defer func() { _ = stEmpty.Close() }()
	gwOld := &fakeOppAdapter{id: "cchp-old", returnNil: true}
	rOld := NewRunner(cfg, gwOld, nil, nil, stEmpty, nil, nil, nil)
	rOld.warmupOpportunities24h(ctx, 0)
	if got := gwOld.oppCalls.Load(); got != 1 {
		t.Fatalf("expected warmup to stop after 1 probe on nil/undefined function, got %d", got)
	}
}

type fakeOppV2Adapter struct {
	fakeOppAdapter
	emitV2Kinds bool
}

func (f *fakeOppV2Adapter) OpportunityV2Capable() bool { return true }

func (f *fakeOppV2Adapter) Opportunity5m(ctx context.Context, w domain.Window) ([]domain.OpportunityBucket, error) {
	out, err := f.fakeOppAdapter.Opportunity5m(ctx, w)
	if err != nil || out == nil || !f.emitV2Kinds {
		return out, err
	}
	for ts := w.From.UTC().Truncate(5 * time.Minute); ts.Before(w.To.UTC()); ts = ts.Add(5 * time.Minute) {
		out = append(out, domain.OpportunityBucket{
			SourceID: f.id, BucketAt: ts, Kind: domain.OpportunityKindClientProtocol,
			ModelRef: "cl_codex", ProviderRef: "openai_responses->openai_responses", KeyRef: "native", TriggerCode: "CLIENT_PROTO",
			Requests: 10, SumTTFTMs: 15_000, WastedWaitMs: 3_000,
		})
	}
	return out, nil
}

func TestRunnerOpportunityV2BackfillUpgrade(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "opp-v2-upgrade.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	cfg := config.Default()
	cfg.Gateway.Type = "cchp"

	// 1. Seed full 24h of v1-only rows (288 slots, no client_protocol / vip_5m)
	gwV1 := &fakeOppAdapter{id: "cchp-prod"}
	rV1 := NewRunner(cfg, gwV1, nil, nil, st, nil, nil, nil)
	rV1.warmupOpportunities24h(ctx, 0)
	if gwV1.oppCalls.Load() != 48 {
		t.Fatalf("expected 48 initial v1 warmup calls, got %d", gwV1.oppCalls.Load())
	}

	// 2. If v2-capable adapter probes chunk 0 and DB is still on v1 (no v2 kinds returned),
	//    warmup stops cleanly after 1 probe!
	gwFallback := &fakeOppV2Adapter{fakeOppAdapter: fakeOppAdapter{id: "cchp-prod"}, emitV2Kinds: false}
	rFallback := NewRunner(cfg, gwFallback, nil, nil, st, nil, nil, nil)
	rFallback.warmupOpportunities24h(ctx, 0)
	if got := gwFallback.oppCalls.Load(); got != 1 {
		t.Fatalf("expected v2 upgrade probe to stop after 1 chunk when DB still returns v1 rows, got %d", got)
	}

	// 3. Once DB serves v2 kinds, fresh Runner detects missing v2 kinds and runs one-time 48 x 30m backfill!
	gwV2 := &fakeOppV2Adapter{fakeOppAdapter: fakeOppAdapter{id: "cchp-prod"}, emitV2Kinds: true}
	rV2 := NewRunner(cfg, gwV2, nil, nil, st, nil, nil, nil)
	rV2.warmupOpportunities24h(ctx, 0)
	if got := gwV2.oppCalls.Load(); got != 48 {
		t.Fatalf("expected 48 x 30m v2 upgrade backfill calls, got %d", got)
	}

	// 4. Next restart sees both >= 20h slots AND v2 kinds -> skips warmup completely (0 calls)!
	gwV2Again := &fakeOppV2Adapter{fakeOppAdapter: fakeOppAdapter{id: "cchp-prod"}, emitV2Kinds: true}
	rV2Again := NewRunner(cfg, gwV2Again, nil, nil, st, nil, nil, nil)
	rV2Again.warmupOpportunities24h(ctx, 0)
	if got := gwV2Again.oppCalls.Load(); got != 0 {
		t.Fatalf("expected 0 warmup calls once 24h store already contains v2 kinds, got %d", got)
	}
}
