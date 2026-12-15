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

	// HasOutboxForEpisode & LastSentOutbox checks
	hasPending, err := st.HasOutboxForEpisode(ctx, "ep_1", "srenautix", []string{"pending"})
	if err != nil || !hasPending {
		t.Fatalf("expected HasOutboxForEpisode(pending)=true, got %v err=%v", hasPending, err)
	}
	hasSentBefore, err := st.HasOutboxForEpisode(ctx, "ep_1", "srenautix", []string{"sent", "degraded"})
	if err != nil || hasSentBefore {
		t.Fatalf("expected HasOutboxForEpisode(sent)=false before send, got %v err=%v", hasSentBefore, err)
	}
	sentAt := now.Add(2 * time.Second)
	if err := st.MarkOutboxResult(ctx, "ob_2", "sent", "", sentAt); err != nil {
		t.Fatalf("MarkOutboxResult: %v", err)
	}
	hasSentAfter, err := st.HasOutboxForEpisode(ctx, "ep_1", "srenautix", []string{"sent", "degraded"})
	if err != nil || !hasSentAfter {
		t.Fatalf("expected HasOutboxForEpisode(sent)=true after send, got %v err=%v", hasSentAfter, err)
	}
	// Resolved (seq=3) only row MUST NOT count as firing in HasOutboxForEpisode (sequence < 3)
	_ = st.EnqueueOutbox(ctx, ports.OutboxItem{ID: "ob_res_only", EpisodeID: "ep_res_only", Channel: "telegram", Sequence: 3, Status: "sent", PayloadJSON: `{}`, NextAttempt: sentAt.Add(time.Second), CreatedAt: sentAt.Add(time.Second)})
	hasResOnly, err := st.HasOutboxForEpisode(ctx, "ep_res_only", "telegram", []string{"sent", "degraded"})
	if err != nil || hasResOnly {
		t.Fatalf("seq=3 resolved item must not match HasOutboxForEpisode (sequence < 3), got %v err=%v", hasResOnly, err)
	}
	lastTG, err := st.LastSentOutbox(ctx, "telegram")
	if err != nil || lastTG == nil || lastTG.ID != "ob_res_only" {
		t.Fatalf("expected LastSentOutbox(telegram)=ob_res_only, got %+v err=%v", lastTG, err)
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

func TestSQLiteV3ToV4LiveMigrationZeroDataLossAndTuningCRUD(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-v3.db")

	// Simulate an existing live v3 PVC SQLite database:
	// opportunity_5m has ONLY the 24 v1 columns (NO user_billed_cache_tokens / guarantee_applied_requests / user_paid_cost_units)
	// and NO tuning_annotations table!
	rawDB, err := sql.Open("sqlite", buildDSN(dbPath, false, false))
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	v3DDL := `
	CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL);
	INSERT INTO schema_migrations(version, applied_at) VALUES (1, 1700000000), (2, 1700000000), (3, 1700000000);
	CREATE TABLE opportunity_5m (
		source_id TEXT NOT NULL,
		ts INTEGER NOT NULL,
		kind TEXT NOT NULL,
		model_ref TEXT NOT NULL,
		provider_ref TEXT NOT NULL,
		provider_name TEXT NOT NULL DEFAULT '',
		key_ref TEXT NOT NULL,
		key_name TEXT NOT NULL DEFAULT '',
		trigger_code TEXT NOT NULL,
		requests INTEGER NOT NULL DEFAULT 0,
		attempts INTEGER NOT NULL DEFAULT 0,
		affected_users INTEGER NOT NULL DEFAULT 0,
		failover_requests INTEGER NOT NULL DEFAULT 0,
		severe_tear_requests INTEGER NOT NULL DEFAULT 0,
		wasted_wait_ms INTEGER NOT NULL DEFAULT 0,
		max_wait_ms INTEGER NOT NULL DEFAULT 0,
		sum_ttft_ms INTEGER NOT NULL DEFAULT 0,
		theoretical_cache_tokens INTEGER NOT NULL DEFAULT 0,
		actual_cache_tokens INTEGER NOT NULL DEFAULT 0,
		cache_gap_tokens INTEGER NOT NULL DEFAULT 0,
		failover_gap_tokens INTEGER NOT NULL DEFAULT 0,
		sunk_cost_units TEXT NOT NULL DEFAULT '0',
		platform_cost_units TEXT NOT NULL DEFAULT '0',
		delivered_cost_units TEXT NOT NULL DEFAULT '0',
		PRIMARY KEY (source_id, ts, kind, model_ref, provider_ref, key_ref, trigger_code)
	);
	INSERT INTO opportunity_5m (
		source_id, ts, kind, model_ref, provider_ref, provider_name, key_ref, key_name, trigger_code,
		requests, attempts, theoretical_cache_tokens, actual_cache_tokens, cache_gap_tokens, delivered_cost_units
	) VALUES (
		'cchp-prod', 1765700400, 'cache_truth', 'gpt-5.4', 'prov-mdkj', 'mdkj', 'k-old', 'mdkj-old', 'CACHE_AUDIT',
		45, 45, 5000000, 4600000, 400000, '38000000000'
	);
	`
	if _, err := rawDB.Exec(v3DDL); err != nil {
		t.Fatalf("seed v3 schema: %v", err)
	}
	_ = rawDB.Close()

	// Re-open with Store.Open (triggers idempotent v3 -> v4 additive migration)
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open v3 DB failed: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Re-running Migrate must stay idempotent
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate failed: %v", err)
	}

	// Verify existing live v3 row survived with ZERO data loss and defaults on new v2 cols
	oldTS := time.Unix(1765700400, 0).UTC()
	legacyRows, err := st.ListOpportunityBuckets5m(ctx, "cchp-prod", oldTS.Add(-5*time.Minute), oldTS.Add(5*time.Minute))
	if err != nil || len(legacyRows) != 1 {
		t.Fatalf("expected 1 preserved v3 row, got len=%d err=%v", len(legacyRows), err)
	}
	if legacyRows[0].Requests != 45 || legacyRows[0].ActualCacheTokens != 4_600_000 ||
		legacyRows[0].UserBilledCacheTokens != 0 || legacyRows[0].GuaranteeAppliedRequests != 0 ||
		legacyRows[0].UserPaidCostUnits != domain.ZeroUnits {
		t.Fatalf("v3 row mismatch after v4 migration: %+v", legacyRows[0])
	}

	// Verify new v2 26-column round-trip & idempotent upsert
	v2TS := time.Now().UTC().Truncate(5 * time.Minute)
	v2Bucket := domain.OpportunityBucket{
		SourceID:                 "cchp-prod",
		BucketAt:                 v2TS,
		Kind:                     domain.OpportunityKindCacheTruth,
		ModelRef:                 "gpt-5.4",
		ProviderRef:              "prov-cm",
		ProviderName:             "聪明API",
		KeyRef:                   "k-cm",
		KeyName:                  "聪明·保底90缓",
		TriggerCode:              "CACHE_AUDIT",
		Requests:                 36,
		Attempts:                 36,
		TheoreticalCacheTokens:   2_400_000,
		ActualCacheTokens:        1_183_200,
		CacheGapTokens:           1_216_800,
		PlatformCostUnits:        domain.Units("24000000000"),
		DeliveredCostUnits:       domain.Units("44000000000"),
		UserBilledCacheTokens:    2_181_600,
		GuaranteeAppliedRequests: 29,
		UserPaidCostUnits:        domain.Units("20000000000"),
	}
	if err := st.UpsertOpportunityBuckets5m(ctx, []domain.OpportunityBucket{v2Bucket}); err != nil {
		t.Fatalf("UpsertOpportunityBuckets5m v2: %v", err)
	}
	gotV2, err := st.ListOpportunityBuckets5m(ctx, "cchp-prod", v2TS.Add(-5*time.Minute), v2TS.Add(5*time.Minute))
	if err != nil || len(gotV2) != 1 {
		t.Fatalf("ListOpportunityBuckets5m v2: len=%d err=%v", len(gotV2), err)
	}
	if gotV2[0].UserBilledCacheTokens != 2_181_600 || gotV2[0].GuaranteeAppliedRequests != 29 || gotV2[0].UserPaidCostUnits != domain.Units("20000000000") {
		t.Fatalf("v2 columns round-trip mismatch: %+v", gotV2[0])
	}

	// Verify tuning_annotations CRUD
	cp1 := domain.TuningCheckpoint{
		ID:              "tune_a1",
		SourceID:        "cchp-prod",
		CreatedAt:       v2TS.Add(-2 * time.Hour),
		AppliedAt:       v2TS.Add(-2 * time.Hour),
		Actor:           "alice",
		ScopeKind:       domain.TuningScopeKeyModel,
		OpportunityKind: domain.OpportunityKindCacheTruth,
		ModelRef:        "gpt-5.4",
		ProviderRef:     "prov-cm",
		ProviderName:    "聪明API",
		KeyRef:          "k-cm",
		KeyName:         "聪明·保底90缓",
		TriggerCode:     "CACHE_AUDIT",
		ActionLabel:     "下调低缓密钥权重",
		Note:            "权重 100 -> 10",
	}
	cp2 := cp1
	cp2.ID = "tune_b2"
	cp2.AppliedAt = v2TS.Add(-30 * time.Minute)
	cp2.ActionLabel = "收紧首字超时"

	if err := st.CreateTuningCheckpoint(ctx, cp1); err != nil {
		t.Fatalf("CreateTuningCheckpoint cp1: %v", err)
	}
	if err := st.CreateTuningCheckpoint(ctx, cp2); err != nil {
		t.Fatalf("CreateTuningCheckpoint cp2: %v", err)
	}
	list, err := st.ListTuningCheckpoints(ctx, "cchp-prod", 10)
	if err != nil || len(list) != 2 || list[0].ID != "tune_b2" || list[1].ID != "tune_a1" {
		t.Fatalf("expected tuning checkpoints ordered by applied_at DESC, got %+v err=%v", list, err)
	}
	gotCP, err := st.GetTuningCheckpoint(ctx, "tune_a1")
	if err != nil || gotCP == nil || gotCP.ActionLabel != "下调低缓密钥权重" || gotCP.Note != "权重 100 -> 10" {
		t.Fatalf("GetTuningCheckpoint mismatch: %+v err=%v", gotCP, err)
	}
	if err := st.DeleteTuningCheckpoint(ctx, "tune_a1"); err != nil {
		t.Fatalf("DeleteTuningCheckpoint: %v", err)
	}
	deletedCP, err := st.GetTuningCheckpoint(ctx, "tune_a1")
	if err != nil || deletedCP != nil {
		t.Fatalf("expected nil after delete, got %+v err=%v", deletedCP, err)
	}
}
