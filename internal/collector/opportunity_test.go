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
