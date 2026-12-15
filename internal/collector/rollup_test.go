package collector

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
	"github.com/Zzhihon/gatepulse/internal/store/sqlite"
)

type steadyGatewayStub struct {
	id         string
	perMinReqs int64
}

func (g *steadyGatewayStub) ID() string { return g.id }
func (g *steadyGatewayStub) Traffic(_ context.Context, win domain.Window) ([]domain.TrafficBucket, error) {
	var out []domain.TrafficBucket
	start := win.From.UTC().Truncate(time.Minute)
	end := win.To.UTC().Truncate(time.Minute)
	for ts := start; ts.Before(end); ts = ts.Add(time.Minute) {
		out = append(out, domain.TrafficBucket{
			SourceID:    g.id,
			Grain:       domain.GrainRequestModel,
			OrgRef:      "all",
			ModelRef:    "gpt-6.3-astra",
			ProviderRef: "all",
			BucketAt:    ts,
			Eligible:    g.perMinReqs,
			Succeeded:   g.perMinReqs,
		})
	}
	return out, nil
}
func (g *steadyGatewayStub) Capabilities(context.Context) (ports.Capabilities, error) {
	return ports.Capabilities{RequestHealth: true, AttemptHealth: true}, nil
}
func (g *steadyGatewayStub) Supply(_ context.Context) (domain.SupplySnapshot, error) {
	return domain.SupplySnapshot{SourceID: g.id}, nil
}
func (g *steadyGatewayStub) TopUsers(_ context.Context, _ domain.Window) ([]domain.UserErrorEntry, error) {
	return nil, nil
}
func (g *steadyGatewayStub) ErrorSummary(_ context.Context, _ domain.Window) ([]domain.ErrorSignature, error) {
	return nil, nil
}

func TestRollup5mPreservesFullWindowAcrossMinuteBoundaries(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "rollup.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	cfg := config.Default()
	cfg.Gateway.Type = "cchp"
	gw := &steadyGatewayStub{id: "cchp-prod", perMinReqs: 20}
	r := NewRunner(cfg, gw, nil, nil, st, nil, nil, nil)

	// Poll every minute across 17:00..17:10; previously at 17:09 hotWin=[17:04,17:09] clobbered
	// telemetry_5m@17:00 down to 1 minute (20 reqs) instead of all 5 minutes (100 reqs).
	base := time.Date(2026, 12, 15, 17, 0, 0, 0, time.UTC)
	for m := 1; m <= 11; m++ {
		r.RunOnce(ctx, base.Add(time.Duration(m)*time.Minute))
	}

	b5, err := st.ListTrafficBuckets5m(ctx, "cchp-prod", domain.GrainRequestModel, base, base.Add(15*time.Minute))
	if err != nil {
		t.Fatalf("ListTrafficBuckets5m: %v", err)
	}
	gotByTS := make(map[time.Time]int64)
	for _, b := range b5 {
		gotByTS[b.BucketAt.UTC()] = b.Eligible
	}
	if got := gotByTS[base]; got != 100 {
		t.Fatalf("telemetry_5m @ 17:00 expected 100 (5×20), got %d (clobbered by partial hotWin!)", got)
	}
	if got := gotByTS[base.Add(5*time.Minute)]; got != 100 {
		t.Fatalf("telemetry_5m @ 17:05 expected 100 (5×20), got %d", got)
	}

	// Verify repair heals corrupted 1/5 telemetry_5m rows back to full 1m sum.
	if err := st.UpsertTrafficBuckets5m(ctx, []domain.TrafficBucket{{
		SourceID: "cchp-prod", Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "gpt-6.3-astra",
		ProviderRef: "all", BucketAt: base, Eligible: 20, Succeeded: 20,
	}}); err != nil {
		t.Fatalf("seed corrupted 5m row: %v", err)
	}
	repaired := r.rollup5mWindow(ctx, base, base.Add(10*time.Minute))
	if repaired < 2 {
		t.Fatalf("expected >= 2 repaired 5m rows, got %d", repaired)
	}
	b5After, _ := st.ListTrafficBuckets5m(ctx, "cchp-prod", domain.GrainRequestModel, base, base.Add(5*time.Minute))
	if len(b5After) != 1 || b5After[0].Eligible != 100 {
		t.Fatalf("expected repaired telemetry_5m @ 17:00 == 100, got %+v", b5After)
	}
}
