package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
)

func TestSQLiteIdempotentWholeBucketReplacement(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "pulse.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	ctx := context.Background()
	ts := time.Now().UTC().Truncate(time.Minute)
	b := domain.TrafficBucket{
		SourceID:          "cchp-prod",
		BucketAt:          ts,
		Grain:             domain.GrainRequestModel,
		OrgRef:            "all",
		ModelRef:          "glm-5",
		ProviderRef:       "all",
		Eligible:          100,
		Succeeded:         80,
		Failed:            20,
		AffectedUsers:     8,
		ClientCostUnits:   domain.Units("90071992547409930001"),
		SupplierCostUnits: domain.Units("50000000000"),
		TTFTHistogram:     []int64{0, 10, 20, 50, 10, 5, 5, 0, 0, 0},
	}

	// Re-ingest same minute bucket 10 times; counts MUST equal exact replacement (no double counting).
	for i := 0; i < 10; i++ {
		if err := st.UpsertTrafficBuckets1m(ctx, []domain.TrafficBucket{b}); err != nil {
			t.Fatalf("upsert %d: %v", i, err)
		}
	}

	rows, err := st.ListTrafficBuckets1m(ctx, "cchp-prod", domain.GrainRequestModel, ts.Add(-time.Minute), ts.Add(time.Minute))
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if rows[0].Eligible != 100 || rows[0].Failed != 20 || rows[0].ClientCostUnits != b.ClientCostUnits {
		t.Fatalf("unexpected row after idempotent upserts: %+v", rows[0])
	}
	if rows[0].Revision != 10 {
		t.Fatalf("expected revision=10 after 10 replacements, got %d", rows[0].Revision)
	}
}

func TestSQLitePhenomenonFeedbackOutboxAndPruning(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "pulse.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	fp := domain.PhenomenonFingerprint("cchp", "provider", "prov-glm", "glm-5", "quota_supply")
	p := domain.Phenomenon{
		ID:          "ph_1",
		Fingerprint: fp,
		EpisodeID:   "ep_1",
		SourceID:    "cchp",
		EntityKind:  "provider",
		EntityRef:   "prov-glm",
		ModelRef:    "glm-5",
		Lifecycle:   domain.LifecycleDegraded,
		Cause:       domain.CauseSuspectedQuota,
		Confidence:  domain.ConfidenceSuspected,
		HotScore:    82.5,
		OpenedAt:    now.Add(-10 * time.Minute),
		UpdatedAt:   now,
	}
	if err := st.UpsertPhenomenon(ctx, p); err != nil {
		t.Fatalf("UpsertPhenomenon: %v", err)
	}
	got, err := st.GetActivePhenomenonByFingerprint(ctx, fp)
	if err != nil || got == nil || got.ID != "ph_1" {
		t.Fatalf("GetActivePhenomenonByFingerprint failed: %+v err=%v", got, err)
	}

	// Outbox ordering + stale firing drop on resolve
	_ = st.EnqueueOutbox(ctx, ports.OutboxItem{ID: "ob_1", EpisodeID: "ep_1", Channel: "srenautix", Sequence: 1, Status: "pending", PayloadJSON: `{}`, NextAttempt: now, CreatedAt: now})
	_ = st.EnqueueOutbox(ctx, ports.OutboxItem{ID: "ob_2", EpisodeID: "ep_1", Channel: "srenautix", Sequence: 2, Status: "pending", PayloadJSON: `{}`, NextAttempt: now, CreatedAt: now})
	if err := st.DropStaleFiringOutbox(ctx, "ep_1", "srenautix", 2); err != nil {
		t.Fatalf("DropStaleFiringOutbox: %v", err)
	}
	due, err := st.ListDueOutbox(ctx, now.Add(time.Second), 10)
	if err != nil || len(due) != 1 || due[0].Sequence != 2 {
		t.Fatalf("expected only sequence=2 due after drop, got %+v err=%v", due, err)
	}

	// Status override must reject unbounded expiration
	if err := st.CreateStatusOverride(ctx, domain.StatusOverride{ID: "ov_bad", ModelSlug: "glm-5", State: domain.PublicOperational, StartsAt: now}); err == nil {
		t.Fatalf("expected error on permanent status override without ends_at")
	}

	// Prune old resolved phenomena and 1m buckets
	oldTS := now.Add(-72 * time.Hour)
	_ = st.UpsertTrafficBuckets1m(ctx, []domain.TrafficBucket{{SourceID: "cchp", Grain: domain.GrainRequestModel, BucketAt: oldTS, ModelRef: "glm-5", ProviderRef: "all", OrgRef: "all"}})
	pruned, err := st.PruneExpired(ctx, now, 30)
	if err != nil || pruned < 1 {
		t.Fatalf("expected >=1 pruned row, got %d err=%v", pruned, err)
	}
}
