package collector

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
	"github.com/Zzhihon/gatepulse/internal/store/sqlite"
)

type fakeBackfillAdapter struct {
	id    string
	calls atomic.Int32
}

func (f *fakeBackfillAdapter) ID() string { return f.id }
func (f *fakeBackfillAdapter) Capabilities(context.Context) (ports.Capabilities, error) {
	return ports.Capabilities{RequestHealth: true, AttemptHealth: true}, nil
}
func (f *fakeBackfillAdapter) Traffic(context.Context, domain.Window) ([]domain.TrafficBucket, error) {
	return nil, nil
}
func (f *fakeBackfillAdapter) TopUsers(context.Context, domain.Window) ([]domain.UserErrorEntry, error) {
	return nil, nil
}
func (f *fakeBackfillAdapter) Supply(context.Context) (domain.SupplySnapshot, error) {
	return domain.SupplySnapshot{SourceID: f.id}, nil
}
func (f *fakeBackfillAdapter) ErrorSummary(context.Context, domain.Window) ([]domain.ErrorSignature, error) {
	return nil, nil
}
func (f *fakeBackfillAdapter) TrafficBackfill5m(_ context.Context, w domain.Window) ([]domain.TrafficBucket, error) {
	f.calls.Add(1)
	return []domain.TrafficBucket{
		{
			SourceID:               f.id,
			Grain:                  domain.GrainRequestModel,
			OrgRef:                 "all",
			ModelRef:               "glm-5",
			ProviderRef:            "all",
			BucketAt:               w.From.UTC().Truncate(5 * time.Minute),
			Eligible:               100,
			Succeeded:              98,
			Failed:                 2,
			CacheReadTokens:        9500,
			CacheTheoreticalTokens: 10000,
		},
	}, nil
}

func TestRunnerStartBackfillPurgesUnknownAndWrites5m(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "backfill.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	now := time.Now().UTC().Truncate(5 * time.Minute)
	// Seed legacy polluted model_ref="unknown" row in both 1m and 5m tables.
	if err := st.UpsertTrafficBuckets1m(ctx, []domain.TrafficBucket{
		{SourceID: "cchp-prod", Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "unknown", ProviderRef: "all", BucketAt: now.Add(-10 * time.Minute), Eligible: 500, Succeeded: 500},
	}); err != nil {
		t.Fatalf("seed 1m unknown: %v", err)
	}
	if err := st.UpsertTrafficBuckets5m(ctx, []domain.TrafficBucket{
		{SourceID: "cchp-prod", Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "unknown", ProviderRef: "all", BucketAt: now.Add(-15 * time.Minute), Eligible: 500, Succeeded: 500},
	}); err != nil {
		t.Fatalf("seed 5m unknown: %v", err)
	}

	gw := &fakeBackfillAdapter{id: "cchp-prod"}
	r := NewRunner(config.Default(), gw, nil, nil, st, nil, nil, nil)

	st0, err := r.StartBackfill(BackfillOptions{
		Days:         1,
		ChunkMinutes: 60,
		SleepMs:      50,
		PurgeUnknown: true,
	})
	if err != nil {
		t.Fatalf("StartBackfill: %v", err)
	}
	if !st0.Running || st0.TotalChunks != 24 {
		t.Fatalf("expected running with 24 chunks, got %+v", st0)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		cur := r.BackfillStatus()
		if !cur.Running {
			if cur.LastError != "" {
				t.Fatalf("backfill failed: %s", cur.LastError)
			}
			if cur.CompletedChunks != 24 || cur.RowsWritten != 24 || cur.PurgedUnknownRows != 2 {
				t.Fatalf("unexpected completed backfill status: %+v", cur)
			}
			// Verify unknown rows were purged and glm-5 5m buckets were persisted.
			got5m, err := st.ListTrafficBuckets5m(ctx, "cchp-prod", domain.GrainRequestModel, now.Add(-25*time.Hour), now.Add(time.Minute))
			if err != nil {
				t.Fatalf("list 5m: %v", err)
			}
			if len(got5m) != 24 {
				t.Fatalf("expected 24 backfilled 5m buckets, got %d", len(got5m))
			}
			for _, b := range got5m {
				if b.ModelRef == "unknown" {
					t.Fatalf("expected unknown model rows to be purged")
				}
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("backfill did not finish before deadline: %+v", r.BackfillStatus())
}
