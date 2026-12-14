package sqlite

import (
	"context"
	"database/sql"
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

func TestSQLiteAdditiveMigrationFromLegacyV1Schema(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-v1.db")

	// Seed a legacy v1 DB missing the 6 additive cache/tps/wasted-cost columns
	rawDB, err := sql.Open("sqlite", buildDSN(dbPath, false, false))
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	legacyDDL := `
	CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL);
	INSERT INTO schema_migrations(version, applied_at) VALUES (1, 1700000000);
	CREATE TABLE telemetry_1m (
		source_id TEXT NOT NULL, grain TEXT NOT NULL, org_ref TEXT NOT NULL,
		model_ref TEXT NOT NULL, provider_ref TEXT NOT NULL, key_ref TEXT NOT NULL,
		ts INTEGER NOT NULL, revision INTEGER NOT NULL DEFAULT 1,
		eligible INTEGER NOT NULL DEFAULT 0, succeeded INTEGER NOT NULL DEFAULT 0, failed INTEGER NOT NULL DEFAULT 0,
		excluded INTEGER NOT NULL DEFAULT 0, unknown_health INTEGER NOT NULL DEFAULT 0,
		affected_users INTEGER NOT NULL DEFAULT 0, affected_orgs INTEGER NOT NULL DEFAULT 0, largest_user_failures INTEGER NOT NULL DEFAULT 0,
		auth_failed INTEGER NOT NULL DEFAULT 0, payment_failed INTEGER NOT NULL DEFAULT 0, upstream_limited INTEGER NOT NULL DEFAULT 0,
		local_supply_limited INTEGER NOT NULL DEFAULT 0, local_caller_limited INTEGER NOT NULL DEFAULT 0,
		upstream_5xx INTEGER NOT NULL DEFAULT 0, transport_failed INTEGER NOT NULL DEFAULT 0, timed_out INTEGER NOT NULL DEFAULT 0,
		interrupted INTEGER NOT NULL DEFAULT 0, empty_output INTEGER NOT NULL DEFAULT 0, fallback_count INTEGER NOT NULL DEFAULT 0,
		attempt_fault_reqs INTEGER NOT NULL DEFAULT 0, rescued INTEGER NOT NULL DEFAULT 0, exhausted INTEGER NOT NULL DEFAULT 0,
		input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0,
		client_cost_units TEXT NOT NULL DEFAULT '0', supplier_cost_units TEXT NOT NULL DEFAULT '0',
		unknown_cost_count INTEGER NOT NULL DEFAULT 0, ttft_hist_json TEXT NOT NULL DEFAULT '[]', latency_hist_json TEXT NOT NULL DEFAULT '[]',
		PRIMARY KEY (source_id, grain, org_ref, model_ref, provider_ref, key_ref, ts)
	);
	CREATE TABLE telemetry_5m (
		source_id TEXT NOT NULL, grain TEXT NOT NULL, org_ref TEXT NOT NULL,
		model_ref TEXT NOT NULL, provider_ref TEXT NOT NULL, key_ref TEXT NOT NULL,
		ts INTEGER NOT NULL, revision INTEGER NOT NULL DEFAULT 1,
		eligible INTEGER NOT NULL DEFAULT 0, succeeded INTEGER NOT NULL DEFAULT 0, failed INTEGER NOT NULL DEFAULT 0,
		excluded INTEGER NOT NULL DEFAULT 0, unknown_health INTEGER NOT NULL DEFAULT 0,
		affected_users INTEGER NOT NULL DEFAULT 0, affected_orgs INTEGER NOT NULL DEFAULT 0, largest_user_failures INTEGER NOT NULL DEFAULT 0,
		auth_failed INTEGER NOT NULL DEFAULT 0, payment_failed INTEGER NOT NULL DEFAULT 0, upstream_limited INTEGER NOT NULL DEFAULT 0,
		local_supply_limited INTEGER NOT NULL DEFAULT 0, local_caller_limited INTEGER NOT NULL DEFAULT 0,
		upstream_5xx INTEGER NOT NULL DEFAULT 0, transport_failed INTEGER NOT NULL DEFAULT 0, timed_out INTEGER NOT NULL DEFAULT 0,
		interrupted INTEGER NOT NULL DEFAULT 0, empty_output INTEGER NOT NULL DEFAULT 0, fallback_count INTEGER NOT NULL DEFAULT 0,
		attempt_fault_reqs INTEGER NOT NULL DEFAULT 0, rescued INTEGER NOT NULL DEFAULT 0, exhausted INTEGER NOT NULL DEFAULT 0,
		input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0,
		client_cost_units TEXT NOT NULL DEFAULT '0', supplier_cost_units TEXT NOT NULL DEFAULT '0',
		unknown_cost_count INTEGER NOT NULL DEFAULT 0, ttft_hist_json TEXT NOT NULL DEFAULT '[]', latency_hist_json TEXT NOT NULL DEFAULT '[]',
		PRIMARY KEY (source_id, grain, org_ref, model_ref, provider_ref, key_ref, ts)
	);
	INSERT INTO telemetry_1m (source_id, grain, org_ref, model_ref, provider_ref, key_ref, ts, eligible, succeeded, failed)
	VALUES ('cchp', 'request_model', 'all', 'glm-5', 'all', '', 1700000040, 50, 48, 2);
	`
	if _, err := rawDB.Exec(legacyDDL); err != nil {
		t.Fatalf("seed legacy v1 schema: %v", err)
	}
	_ = rawDB.Close()

	// Re-open with Store.Open (triggers additive Migrate)
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open legacy DB failed: %v", err)
	}
	defer func() { _ = st.Close() }()

	ctx := context.Background()
	oldRows, err := st.ListTrafficBuckets1m(ctx, "cchp", domain.GrainRequestModel, time.Unix(1700000000, 0).UTC(), time.Unix(1700000100, 0).UTC())
	if err != nil || len(oldRows) != 1 || oldRows[0].Eligible != 50 || oldRows[0].FailedSupplierCostUnits != domain.ZeroUnits {
		t.Fatalf("legacy row preservation failed: rows=%+v err=%v", oldRows, err)
	}

	// Verify round-trip of all 6 new columns on both 1m and 5m tables
	ts := time.Now().UTC().Truncate(5 * time.Minute)
	newBucket := domain.TrafficBucket{
		SourceID:                "cchp",
		BucketAt:                ts,
		Grain:                   domain.GrainRequestModel,
		OrgRef:                  "all",
		ModelRef:                "claude-sonnet-4-6",
		ProviderRef:             "all",
		Eligible:                100,
		Succeeded:               98,
		Failed:                  2,
		CacheReadTokens:         820000,
		CacheWriteTokens:        120000,
		CacheTheoreticalTokens:  1000000,
		TPSMilliSum:             4850000,
		TPSCount:                100,
		FailedSupplierCostUnits: domain.Units("12500000000"),
	}
	if err := st.UpsertTrafficBuckets1m(ctx, []domain.TrafficBucket{newBucket}); err != nil {
		t.Fatalf("UpsertTrafficBuckets1m after migration: %v", err)
	}
	if err := st.UpsertTrafficBuckets5m(ctx, []domain.TrafficBucket{newBucket}); err != nil {
		t.Fatalf("UpsertTrafficBuckets5m after migration: %v", err)
	}
	got5m, err := st.ListTrafficBuckets5m(ctx, "cchp", domain.GrainRequestModel, ts.Add(-time.Minute), ts.Add(time.Minute))
	if err != nil || len(got5m) != 1 {
		t.Fatalf("ListTrafficBuckets5m failed: len=%d err=%v", len(got5m), err)
	}
	r := got5m[0]
	if r.CacheReadTokens != 820000 || r.CacheWriteTokens != 120000 || r.CacheTheoreticalTokens != 1000000 ||
		r.TPSMilliSum != 4850000 || r.TPSCount != 100 || r.FailedSupplierCostUnits != domain.Units("12500000000") {
		t.Fatalf("additive column round-trip mismatch: %+v", r)
	}
	if r.CacheHitRatio() != 0.82 || r.AvgTPS() != 48.5 {
		t.Fatalf("unexpected computed cache/tps: cache=%v tps=%v", r.CacheHitRatio(), r.AvgTPS())
	}
}

func TestSQLiteOpportunityBucketsUpsertQueryLatestAndPrune(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "opp.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(5 * time.Minute)

	// Empty store returns zero latest timestamp
	latest, err := st.LatestOpportunityBucketAt(ctx, "cchp-prod")
	if err != nil || !latest.IsZero() {
		t.Fatalf("expected zero latest timestamp on empty store, got %v err=%v", latest, err)
	}

	oldSlot := now.AddDate(0, 0, -40)
	curSlot := now.Add(-10 * time.Minute)
	b1 := domain.OpportunityBucket{
		SourceID:               "cchp-prod",
		BucketAt:               curSlot,
		Kind:                   domain.OpportunityKindHedgeSunkCost,
		ModelRef:               "gpt-5.4",
		ProviderRef:            "prov-hjm",
		ProviderName:           "哈基米",
		KeyRef:                 "k-hjm",
		KeyName:                "GPT-6.3 Astra",
		TriggerCode:            "HEDGE_LOST",
		Requests:               12,
		Attempts:               12,
		AffectedUsers:          5,
		WastedWaitMs:           84_000,
		MaxWaitMs:              14_500,
		SunkCostUnits:          domain.Units("90071992547409930001"),
		PlatformCostUnits:      domain.Units("90071992547409930001"),
		DeliveredCostUnits:     domain.ZeroUnits,
	}
	bOld := domain.OpportunityBucket{
		SourceID:    "cchp-prod",
		BucketAt:    oldSlot,
		Kind:        domain.OpportunityKindTimeoutSwitch,
		ModelRef:    "glm-5",
		ProviderRef: "prov-old",
		KeyRef:      "k-old",
		TriggerCode: "TIMEOUT",
		Requests:    3,
		Attempts:    3,
		WastedWaitMs: 90_000,
	}
	bOtherSource := b1
	bOtherSource.SourceID = "other-gw"

	if err := st.UpsertOpportunityBuckets5m(ctx, []domain.OpportunityBucket{b1, bOld, bOtherSource}); err != nil {
		t.Fatalf("UpsertOpportunityBuckets5m initial: %v", err)
	}

	// Idempotent replacement updates values without duplicating PK
	b1Updated := b1
	b1Updated.Requests = 15
	b1Updated.Attempts = 15
	b1Updated.WastedWaitMs = 105_000
	if err := st.UpsertOpportunityBuckets5m(ctx, []domain.OpportunityBucket{b1Updated}); err != nil {
		t.Fatalf("UpsertOpportunityBuckets5m update: %v", err)
	}

	got, err := st.ListOpportunityBuckets5m(ctx, "cchp-prod", curSlot.Add(-5*time.Minute), curSlot.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("ListOpportunityBuckets5m: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 idempotent row for cchp-prod in cur window, got %d", len(got))
	}
	if got[0].Requests != 15 || got[0].WastedWaitMs != 105_000 || got[0].SunkCostUnits != b1.SunkCostUnits || got[0].KeyName != "GPT-6.3 Astra" {
		t.Fatalf("unexpected updated opportunity bucket: %+v", got[0])
	}

	latest, err = st.LatestOpportunityBucketAt(ctx, "cchp-prod")
	if err != nil || !latest.Equal(curSlot) {
		t.Fatalf("expected latest=%v, got %v err=%v", curSlot, latest, err)
	}

	// PruneExpired removes >30d old bucket while preserving recent bucket
	pruned, err := st.PruneExpired(ctx, now, 30)
	if err != nil || pruned < 1 {
		t.Fatalf("expected >=1 pruned row, got %d err=%v", pruned, err)
	}
	allAfterPrune, err := st.ListOpportunityBuckets5m(ctx, "cchp-prod", oldSlot.Add(-time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatalf("ListOpportunityBuckets5m after prune: %v", err)
	}
	if len(allAfterPrune) != 1 || !allAfterPrune[0].BucketAt.Equal(curSlot) {
		t.Fatalf("expected only curSlot after prune, got %+v", allAfterPrune)
	}
}
