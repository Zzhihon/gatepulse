package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/explain"
	"github.com/Zzhihon/gatepulse/internal/store/sqlite"
)

func TestHandleOverviewEnrichmentAndFeedSeparation(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now().UTC().Truncate(time.Minute)
	sourceID := "cchp-prod"

	provMDKJ := "7a3f1b2c-1234-5678-9abc-def012345678"
	provZZSHU := "8b4e2c3d-1234-5678-9abc-def012345678"
	provOrphan := "9c5f3d4e-1234-5678-9abc-def012345678"
	provRescued := "1d2e3f4a-1234-5678-9abc-def012345678"

	// Seed supply snapshot (provOrphan intentionally omitted to verify #<first8> fallback)
	balChecked := now.Add(-2 * time.Minute)
	supExp := now.Add(30 * time.Minute)
	pausedAt := now.Add(-10 * time.Minute)
	if err := st.SaveSupplySnapshot(ctx, domain.SupplySnapshot{
		SourceID:    sourceID,
		CollectedAt: now,
		Keys: []domain.SupplyKeyState{
			{
				OrgRef: "org_1", ProviderRef: provMDKJ, ProviderName: "mdkj", ProviderEnabled: true,
				KeyRef: "k-mdkj-1", KeyName: "mdkj-ds-01", Status: "active",
				BalanceStatus: "ok", BalanceAmount: "42.80", BalanceUnit: "USD", BalanceCheckedAt: &balChecked,
				ActiveSuppressionReason: "auth_failed", ActiveSuppressionExpires: &supExp,
			},
			{
				OrgRef: "org_1", ProviderRef: provMDKJ, ProviderName: "mdkj", ProviderEnabled: true,
				KeyRef: "k-mdkj-2", KeyName: "mdkj-ds-02", Status: "active",
				BalanceStatus: "ok", BalanceAmount: "100.00", BalanceUnit: "USD", BalanceCheckedAt: &balChecked,
			},
			{
				OrgRef: "org_1", ProviderRef: provMDKJ, ProviderName: "mdkj", ProviderEnabled: true,
				KeyRef: "k-mdkj-3", KeyName: "mdkj-ds-03", Status: "active",
			},
			{
				OrgRef: "org_1", ProviderRef: provMDKJ, ProviderName: "mdkj", ProviderEnabled: true,
				KeyRef: "k-mdkj-4", KeyName: "mdkj-ds-04", Status: "active",
			},
			{
				OrgRef: "org_1", ProviderRef: provMDKJ, ProviderName: "mdkj", ProviderEnabled: true,
				KeyRef: "k-mdkj-5", KeyName: "mdkj-ds-05", Status: "active",
			},
			{
				OrgRef: "org_1", ProviderRef: provMDKJ, ProviderName: "mdkj", ProviderEnabled: true,
				KeyRef: "k-mdkj-6", KeyName: "mdkj-ds-06", Status: "active",
			},
			{
				OrgRef: "org_1", ProviderRef: provZZSHU, ProviderName: "zzshu", ProviderEnabled: true,
				KeyRef: "k-zzshu-1", KeyName: "zzshu-ds-01", Status: "active",
				BalanceStatus: "ok", BalanceAmount: "310.00", BalanceUnit: "USD", BalanceCheckedAt: &balChecked,
			},
			{
				OrgRef: "org_1", ProviderRef: provRescued, ProviderName: "Anthropic Pool A", ProviderEnabled: true,
				KeyRef: "k-anth-a1", KeyName: "anth-pool-a-01", Status: "active",
				UpstreamBalancePausedAt: &pausedAt,
				BalanceStatus: "ok", BalanceAmount: "0.00", BalanceUnit: "USD", BalanceCheckedAt: &balChecked,
				ActiveSuppressionReason: "balance_exhausted", ActiveSuppressionExpires: &supExp,
			},
		},
	}); err != nil {
		t.Fatalf("SaveSupplySnapshot: %v", err)
	}

	// Seed 30m baseline + 5m live attempt_model_provider, attempt_model_key, and request_model buckets
	buckets := []domain.TrafficBucket{
		// 30m baseline for deepseek @ mdkj: 4 failed / 200 eligible = 0.02
		{
			SourceID: sourceID, BucketAt: now.Add(-20 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1017", ProviderRef: provMDKJ,
			Eligible: 100, Succeeded: 98, Failed: 2,
		},
		{
			SourceID: sourceID, BucketAt: now.Add(-15 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1017", ProviderRef: provMDKJ,
			Eligible: 100, Succeeded: 98, Failed: 2,
		},
		// 5m live attempt_model_provider for deepseek @ mdkj (2 buckets to verify latency hist merge & credit sum)
		{
			SourceID: sourceID, BucketAt: now.Add(-3 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1017", ProviderRef: provMDKJ,
			Eligible: 10, Succeeded: 6, Failed: 4, AffectedUsers: 2,
			AttemptFaultRequests: 4, Rescued: 0,
			SupplierCostUnits: domain.Units("50000000000"), // 5.00 credits
			LatencyHistogram:  []int64{0, 0, 2, 5, 3, 0, 0, 0, 0, 0},
		},
		{
			SourceID: sourceID, BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1017", ProviderRef: provMDKJ,
			Eligible: 11, Succeeded: 6, Failed: 5, AffectedUsers: 2,
			AttemptFaultRequests: 5, Rescued: 0,
			SupplierCostUnits: domain.Units("75000000000"), // 7.50 credits -> total 12.50
			LatencyHistogram:  []int64{0, 0, 0, 5, 4, 2, 0, 0, 0, 0},
		},
		// Healthy peer provider zzshu serving same model
		{
			SourceID: sourceID, BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1017", ProviderRef: provZZSHU,
			Eligible: 100, Succeeded: 99, Failed: 1, AffectedUsers: 1,
			AttemptFaultRequests: 1, Rescued: 1,
			SupplierCostUnits: domain.Units("20000000000"),
		},
		// 6 keys under deepseek @ mdkj to verify top-5 + failed DESC sorting
		{
			SourceID: sourceID, BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelKey,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1017", ProviderRef: provMDKJ, KeyRef: "k-mdkj-1",
			Eligible: 11, Succeeded: 2, Failed: 9, AuthFailed: 8, Upstream5xx: 1,
		},
		{
			SourceID: sourceID, BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelKey,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1017", ProviderRef: provMDKJ, KeyRef: "k-mdkj-2",
			Eligible: 10, Succeeded: 4, Failed: 6, UpstreamLimited: 6,
		},
		{
			SourceID: sourceID, BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelKey,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1017", ProviderRef: provMDKJ, KeyRef: "k-mdkj-3",
			Eligible: 10, Succeeded: 5, Failed: 5, Upstream5xx: 5,
		},
		{
			SourceID: sourceID, BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelKey,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1017", ProviderRef: provMDKJ, KeyRef: "k-mdkj-4",
			Eligible: 10, Succeeded: 6, Failed: 4, AuthFailed: 4,
		},
		{
			SourceID: sourceID, BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelKey,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1017", ProviderRef: provMDKJ, KeyRef: "k-mdkj-5",
			Eligible: 10, Succeeded: 7, Failed: 3, UpstreamLimited: 3,
		},
		{
			SourceID: sourceID, BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelKey,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1017", ProviderRef: provMDKJ, KeyRef: "k-mdkj-6",
			Eligible: 10, Succeeded: 9, Failed: 1, Upstream5xx: 1,
		},
		// 5m request_model totals
		{
			SourceID: sourceID, BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1017", ProviderRef: "all",
			Eligible: 121, Succeeded: 112, Failed: 9, Rescued: 1,
		},
	}
	if err := st.UpsertTrafficBuckets1m(ctx, buckets); err != nil {
		t.Fatalf("UpsertTrafficBuckets1m: %v", err)
	}

	// Seed 3 phenomena:
	// 1) User-penetrating phenomenon stored earlier with raw 36-char UUID in entity_display & headline
	pHot := domain.Phenomenon{
		ID:               "ph_hot_1",
		Fingerprint:      "fp_hot_1",
		EpisodeID:        "ep_hot_1",
		SourceID:         sourceID,
		EntityKind:       "provider",
		EntityRef:        provMDKJ,
		EntityDisplay:    "deepseek-v4.1-flash-1017 @ " + provMDKJ,
		ModelRef:         "deepseek-v4.1-flash-1017",
		ProviderRef:      provMDKJ,
		Lifecycle:        domain.LifecycleDegraded,
		Cause:            domain.CauseAuthFailure,
		Confidence:       domain.ConfidenceConfirmed,
		CauseScore:       100,
		HotScore:         82,
		SupplyRisk:       88,
		EligibleRequests: 21,
		FailedRequests:   9,
		FailureRatio:     0.429,
		AffectedUsers:    2,
		Headline:         "[穿透 2 人] deepseek-v4.1-flash-1017 @ " + provMDKJ + " · 上游鉴权失效（401/403）（失败率 42.9%）",
		OpenedAt:         now.Add(-8 * time.Minute),
		UpdatedAt:        now,
	}
	// 2) Failover-rescued phenomenon: MUST ONLY go to supply_feed, NEVER hot_feed
	pRescued := domain.Phenomenon{
		ID:               "ph_rescued_1",
		Fingerprint:      "fp_rescued_1",
		EpisodeID:        "ep_rescued_1",
		SourceID:         sourceID,
		EntityKind:       "provider",
		EntityRef:        provRescued,
		EntityDisplay:    "claude-sonnet-4-6 @ Anthropic Pool A",
		ModelRef:         "claude-sonnet-4-6",
		ProviderRef:      provRescued,
		Lifecycle:        domain.LifecycleDegraded,
		Cause:            domain.CauseBalanceZero,
		Confidence:       domain.ConfidenceConfirmed,
		CauseScore:       100,
		HotScore:         45,
		SupplyRisk:       95,
		FailoverRescue:   true,
		RescuedRatio:     1.0,
		EligibleRequests: 40,
		FailedRequests:   40,
		FailureRatio:     1.0,
		AffectedUsers:    5,
		Headline:         "[已救回 100%] claude-sonnet-4-6 @ Anthropic Pool A · 确认：上游余额耗尽",
		OpenedAt:         now.Add(-12 * time.Minute),
		UpdatedAt:        now,
	}
	// 3) Stored phenomenon whose provider UUID is NOT in supplySnap -> must fallback to #<first8>
	pOrphan := domain.Phenomenon{
		ID:            "ph_orphan_1",
		Fingerprint:   "fp_orphan_1",
		EpisodeID:     "ep_orphan_1",
		SourceID:      sourceID,
		EntityKind:    "provider",
		EntityRef:     provOrphan,
		EntityDisplay: "gpt-5.2 @ " + provOrphan,
		ModelRef:      "gpt-5.2",
		ProviderRef:   provOrphan,
		Lifecycle:     domain.LifecycleResolved,
		Cause:         domain.CauseProviderOutage,
		Confidence:    domain.ConfidenceSuspected,
		Headline:      "[穿透 3 人] gpt-5.2 @ " + provOrphan + " · 疑似：单供应商上游故障",
		OpenedAt:      now.Add(-25 * time.Minute),
		UpdatedAt:     now.Add(-5 * time.Minute),
	}
	resAt := now.Add(-5 * time.Minute)
	pOrphan.ResolvedAt = &resAt

	for _, p := range []domain.Phenomenon{pHot, pRescued, pOrphan} {
		if err := st.UpsertPhenomenon(ctx, p); err != nil {
			t.Fatalf("UpsertPhenomenon %s: %v", p.ID, err)
		}
	}

	// Verify both public_status_enabled = false and true
	for _, pubEnabled := range []bool{false, true} {
		cfg := config.Default()
		cfg.Auth.Mode = "none"
		cfg.PublicStatus.Enabled = pubEnabled

		srv := New(cfg, st, nil, nil, nil, sourceID)
		req := httptest.NewRequest(http.MethodGet, "/api/overview", nil)
		rec := httptest.NewRecorder()
		srv.Handler(nil).ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/overview status=%d body=%s", rec.Code, rec.Body.String())
		}

		var resp struct {
			PublicStatusEnabled bool `json:"public_status_enabled"`
			KPIs                struct {
				ActivePhenomena int `json:"active_phenomena"`
				SupplyRisks     int `json:"supply_risks"`
			} `json:"kpis"`
			HotFeed      []domain.Phenomenon `json:"hot_feed"`
			SupplyFeed   []domain.Phenomenon `json:"supply_feed"`
			ResolvedFeed []domain.Phenomenon `json:"resolved_feed"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode overview: %v", err)
		}

		if resp.PublicStatusEnabled != pubEnabled {
			t.Fatalf("public_status_enabled=%v want %v", resp.PublicStatusEnabled, pubEnabled)
		}

		// FailoverRescue MUST be excluded from hot_feed and routed ONLY to supply_feed
		if len(resp.HotFeed) != 1 || resp.HotFeed[0].ID != "ph_hot_1" {
			t.Fatalf("expected only ph_hot_1 in hot_feed, got %+v", resp.HotFeed)
		}
		if resp.KPIs.ActivePhenomena != 1 {
			t.Fatalf("expected kpis.active_phenomena=1, got %d", resp.KPIs.ActivePhenomena)
		}
		if len(resp.SupplyFeed) != 2 || resp.KPIs.SupplyRisks != 2 {
			t.Fatalf("expected 2 items in supply_feed, got len=%d kpi=%d", len(resp.SupplyFeed), resp.KPIs.SupplyRisks)
		}
		// supply_feed sorted by SupplyRisk DESC -> ph_rescued_1 (95) first, ph_hot_1 (88) second
		if resp.SupplyFeed[0].ID != "ph_rescued_1" || !resp.SupplyFeed[0].FailoverRescue {
			t.Fatalf("expected ph_rescued_1 first in supply_feed, got %+v", resp.SupplyFeed[0])
		}
		// Suppressed zero-traffic key on rescued provider still surfaces in affected_keys
		if len(resp.SupplyFeed[0].AffectedKeys) != 1 || resp.SupplyFeed[0].AffectedKeys[0].KeyName != "anth-pool-a-01" ||
			resp.SupplyFeed[0].AffectedKeys[0].KeyState != "suppressed:balance_exhausted" {
			t.Fatalf("expected suppressed zero-traffic key in rescued affected_keys, got %+v", resp.SupplyFeed[0].AffectedKeys)
		}

		// Verify enriched decision context on hot_feed[0]
		hot := resp.HotFeed[0]
		if hot.ProviderName != "mdkj" {
			t.Fatalf("expected provider_name=mdkj, got %q", hot.ProviderName)
		}
		if strings.Contains(hot.EntityDisplay, provMDKJ) || !strings.Contains(hot.EntityDisplay, "mdkj") {
			t.Fatalf("expected UUID rewritten to mdkj in entity_display, got %q", hot.EntityDisplay)
		}
		if strings.Contains(hot.Headline, provMDKJ) || !strings.Contains(hot.Headline, "mdkj") {
			t.Fatalf("expected UUID rewritten to mdkj in headline, got %q", hot.Headline)
		}
		if hot.DurationSeconds < 480 {
			t.Fatalf("expected duration_seconds >= 480, got %d", hot.DurationSeconds)
		}
		if hot.BaselineFailureRatio != 0.02 {
			t.Fatalf("expected baseline_failure_ratio=0.02, got %v", hot.BaselineFailureRatio)
		}
		if hot.P95LatencyMs != 5000 {
			t.Fatalf("expected merged p95_latency_ms=5000, got %d", hot.P95LatencyMs)
		}
		if hot.SupplierCredits != "12.50" {
			t.Fatalf("expected supplier_credits=12.50, got %q", hot.SupplierCredits)
		}
		if hot.ActiveKeyState != "suppressed:auth_failed" {
			t.Fatalf("expected active_key_state=suppressed:auth_failed, got %q", hot.ActiveKeyState)
		}
		if hot.BalanceDisplay != "42.80 USD" {
			t.Fatalf("expected balance_display='42.80 USD', got %q", hot.BalanceDisplay)
		}

		// Affected keys: sorted by failed DESC, capped at top 5
		if len(hot.AffectedKeys) != 5 {
			t.Fatalf("expected top 5 affected_keys, got %d: %+v", len(hot.AffectedKeys), hot.AffectedKeys)
		}
		if hot.AffectedKeys[0].KeyName != "mdkj-ds-01" || hot.AffectedKeys[0].Failed != 9 ||
			hot.AffectedKeys[0].AuthFailed != 8 || hot.AffectedKeys[0].Upstream5xx != 1 ||
			hot.AffectedKeys[0].KeyState != "suppressed:auth_failed" || hot.AffectedKeys[0].BalanceDisplay != "42.80 USD" {
			t.Fatalf("unexpected top affected key: %+v", hot.AffectedKeys[0])
		}
		if hot.AffectedKeys[1].KeyName != "mdkj-ds-02" || hot.AffectedKeys[1].Failed != 6 || hot.AffectedKeys[1].UpstreamLimited != 6 {
			t.Fatalf("unexpected 2nd affected key: %+v", hot.AffectedKeys[1])
		}
		if hot.AffectedKeys[4].Failed != 3 {
			t.Fatalf("expected 5th affected key to have failed=3 (k-mdkj-6 with failed=1 trimmed), got %+v", hot.AffectedKeys[4])
		}

		// Peer providers: both mdkj (current) and zzshu (peer)
		if len(hot.PeerProviders) != 2 {
			t.Fatalf("expected 2 peer_providers, got %+v", hot.PeerProviders)
		}
		if !hot.PeerProviders[0].IsCurrent || hot.PeerProviders[0].ProviderName != "mdkj" {
			t.Fatalf("expected current provider mdkj first in peer_providers, got %+v", hot.PeerProviders[0])
		}
		if hot.PeerProviders[1].IsCurrent || hot.PeerProviders[1].ProviderName != "zzshu" || hot.PeerProviders[1].RescuedRatio != 1.0 {
			t.Fatalf("expected healthy peer zzshu second in peer_providers, got %+v", hot.PeerProviders[1])
		}

		// Orphan UUID provider not in supplySnap must fall back to #<first8> (never raw 36-char UUID)
		if len(resp.ResolvedFeed) != 1 {
			t.Fatalf("expected 1 resolved phenomenon, got %d", len(resp.ResolvedFeed))
		}
		orphan := resp.ResolvedFeed[0]
		if orphan.ProviderName != "#9c5f3d4e" {
			t.Fatalf("expected short fallback #9c5f3d4e, got %q", orphan.ProviderName)
		}
		if strings.Contains(orphan.EntityDisplay, provOrphan) || !strings.Contains(orphan.EntityDisplay, "#9c5f3d4e") {
			t.Fatalf("expected raw UUID replaced by #9c5f3d4e in entity_display, got %q", orphan.EntityDisplay)
		}
		if strings.Contains(orphan.Headline, provOrphan) || !strings.Contains(orphan.Headline, "#9c5f3d4e") {
			t.Fatalf("expected raw UUID replaced by #9c5f3d4e in headline, got %q", orphan.Headline)
		}
		if orphan.DurationSeconds != 1200 {
			t.Fatalf("expected resolved duration_seconds=1200 (20m), got %d", orphan.DurationSeconds)
		}
	}
}

func TestOverviewBusinessHealthAndRankedIssues(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now().UTC().Truncate(time.Minute)
	sourceID := "cchp-prod"

	buckets := []domain.TrafficBucket{
		// 30m baseline request_model: 196/200 success (0.98), cache 820k/1000k (0.82)
		{
			SourceID: sourceID, BucketAt: now.Add(-20 * time.Minute), Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all",
			Eligible: 200, Succeeded: 196, Failed: 4,
			CacheReadTokens: 820000, CacheTheoreticalTokens: 1000000,
		},
		// 5m live request_model for claude-sonnet-4-6: 98/100 success, cache dropped to 410k/1000k (0.41), 1 interrupted
		{
			SourceID: sourceID, BucketAt: now.Add(-2 * time.Minute), Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all",
			Eligible: 100, Succeeded: 98, Failed: 2, AffectedUsers: 2, Interrupted: 1,
			ClientCostUnits:        domain.Units("120000000000"), // 12.00 credits
			CacheReadTokens:        410000,
			CacheTheoreticalTokens: 1000000,
			TPSMilliSum:            46000 * 98,
			TPSCount:               98,
			TTFTHistogram:          []int64{0, 10, 40, 40, 10, 0, 0, 0, 0, 0},  // P50=500, P95=2500
			LatencyHistogram:       []int64{0, 0, 10, 30, 40, 20, 0, 0, 0, 0},  // P95=5000
		},
		// 5m live request_model for glm-5: 20/100 success (80% fail), 14 users affected, cache 600k/1000k (0.60)
		{
			SourceID: sourceID, BucketAt: now.Add(-2 * time.Minute), Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "glm-5", ProviderRef: "all",
			Eligible: 100, Succeeded: 20, Failed: 80, AffectedUsers: 14, Interrupted: 1,
			ClientCostUnits:        domain.Units("80000000000"), // 8.00 credits -> total 20.00
			CacheReadTokens:        600000,
			CacheTheoreticalTokens: 1000000,
			TPSMilliSum:            40000 * 20,
			TPSCount:               20,
			TTFTHistogram:          []int64{0, 0, 10, 30, 50, 10, 0, 0, 0, 0},
			LatencyHistogram:       []int64{0, 0, 0, 20, 40, 30, 10, 0, 0, 0},
		},
		// 5m live attempt_model_provider: rescued=15, empty_output=4, supplier=15.00, wasted=3.50
		{
			SourceID: sourceID, BucketAt: now.Add(-2 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-anth",
			Eligible: 115, Succeeded: 98, Failed: 17, EmptyOutput: 2, Rescued: 15,
			SupplierCostUnits:       domain.Units("100000000000"), // 10.00
			FailedSupplierCostUnits: domain.Units("15000000000"),  // 1.50
		},
		{
			SourceID: sourceID, BucketAt: now.Add(-2 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "glm-5", ProviderRef: "prov-zhipu",
			Eligible: 100, Succeeded: 20, Failed: 80, EmptyOutput: 2, Rescued: 0,
			SupplierCostUnits:       domain.Units("50000000000"), // 5.00 -> total 15.00
			FailedSupplierCostUnits: domain.Units("20000000000"), // 2.00 -> total 3.50
		},
	}
	if err := st.UpsertTrafficBuckets1m(ctx, buckets); err != nil {
		t.Fatalf("UpsertTrafficBuckets1m: %v", err)
	}

	// Seed 4 active phenomena covering all 4 prevalence levels + 1 resolved (must not appear in ranked_issues)
	phenomena := []domain.Phenomenon{
		{
			ID: "ph_glm_widespread", Fingerprint: "fp_1", EpisodeID: "ep_1", SourceID: sourceID,
			EntityKind: "provider", EntityRef: "prov-zhipu", ModelRef: "glm-5", ProviderRef: "prov-zhipu",
			Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseSuspectedQuota, Confidence: domain.ConfidenceSuspected,
			HotScore: 90, SupplyRisk: 92, AffectedUsers: 14, FailedRequests: 80, FailureRatio: 0.80,
			OpenedAt: now.Add(-10 * time.Minute), UpdatedAt: now,
		},
		{
			ID: "ph_ds_localized", Fingerprint: "fp_2", EpisodeID: "ep_2", SourceID: sourceID,
			EntityKind: "provider", EntityRef: "prov-mdkj", ModelRef: "deepseek-v4", ProviderRef: "prov-mdkj",
			Lifecycle: domain.LifecycleEmerging, Cause: domain.CauseAuthFailure, Confidence: domain.ConfidenceSuspected,
			HotScore: 68, SupplyRisk: 70, AffectedUsers: 2, FailedRequests: 9, FailureRatio: 0.429,
			OpenedAt: now.Add(-5 * time.Minute), UpdatedAt: now,
		},
		{
			ID: "ph_claude_rescued", Fingerprint: "fp_3", EpisodeID: "ep_3", SourceID: sourceID,
			EntityKind: "provider", EntityRef: "prov-anth", ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-anth",
			Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseBalanceZero, Confidence: domain.ConfidenceConfirmed,
			HotScore: 40, SupplyRisk: 95, FailoverRescue: true, RescuedRatio: 0.92,
			AffectedUsers: 5, FailedRequests: 40, FailureRatio: 0.65,
			OpenedAt: now.Add(-12 * time.Minute), UpdatedAt: now,
		},
		{
			ID: "ph_gpt_single", Fingerprint: "fp_4", EpisodeID: "ep_4", SourceID: sourceID,
			EntityKind: "model", EntityRef: "gpt-5.2", ModelRef: "gpt-5.2",
			Lifecycle: domain.LifecycleEmerging, Cause: domain.CauseSingleUserLoop, Confidence: domain.ConfidenceObserved,
			HotScore: 18, SingleUserLoop: true, AffectedUsers: 1, FailedRequests: 45, FailureRatio: 0.50,
			OpenedAt: now.Add(-4 * time.Minute), UpdatedAt: now,
		},
		{
			ID: "ph_old_resolved", Fingerprint: "fp_5", EpisodeID: "ep_5", SourceID: sourceID,
			EntityKind: "provider", EntityRef: "prov-old", ModelRef: "glm-5", ProviderRef: "prov-old",
			Lifecycle: domain.LifecycleResolved, Cause: domain.CauseProviderOutage, Confidence: domain.ConfidenceSuspected,
			HotScore: 99, AffectedUsers: 20, OpenedAt: now.Add(-30 * time.Minute), UpdatedAt: now.Add(-10 * time.Minute),
		},
	}
	for _, p := range phenomena {
		if err := st.UpsertPhenomenon(ctx, p); err != nil {
			t.Fatalf("UpsertPhenomenon %s: %v", p.ID, err)
		}
	}

	cfg := config.Default()
	cfg.Auth.Mode = "none"
	srv := New(cfg, st, nil, nil, nil, sourceID)

	req := httptest.NewRequest(http.MethodGet, "/api/overview", nil)
	rec := httptest.NewRecorder()
	srv.Handler(nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		BusinessHealth businessHealthSummary `json:"business_health"`
		RankedIssues   []domain.Phenomenon   `json:"ranked_issues"`
		HotFeed        []domain.Phenomenon   `json:"hot_feed"`
		SupplyFeed     []domain.Phenomenon   `json:"supply_feed"`
		SingleUserFeed []domain.Phenomenon   `json:"single_user_feed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal overview: %v", err)
	}

	bh := resp.BusinessHealth
	// Weighted cache hit: (410k + 600k) / 2000k = 0.505; baseline = 0.82
	if bh.CacheHitRatio != 0.505 || bh.CacheHitBaselineRatio != 0.82 || !bh.HasCacheData || !bh.HasTTFTData {
		t.Fatalf("unexpected cache/ttft flags or ratios: cur=%v base=%v hasCache=%v hasTTFT=%v", bh.CacheHitRatio, bh.CacheHitBaselineRatio, bh.HasCacheData, bh.HasTTFTData)
	}
	// Success: (98+20)/200 = 0.59; baseline: 196/200 = 0.98
	if bh.SuccessRatio != 0.59 || bh.SuccessBaselineRatio != 0.98 {
		t.Fatalf("unexpected success ratios: cur=%v base=%v", bh.SuccessRatio, bh.SuccessBaselineRatio)
	}
	if bh.RescuedCount5m != 15 {
		t.Fatalf("expected rescued_count_5m=15 (from attempt_model_provider fallback), got %d", bh.RescuedCount5m)
	}
	if bh.InterruptedRatio != 0.01 {
		t.Fatalf("expected interrupted_ratio=0.01 (2/200), got %v", bh.InterruptedRatio)
	}
	if bh.EmptyOutputRatio == 0 {
		t.Fatalf("expected non-zero empty_output_ratio from attempt_model_provider, got 0")
	}
	if bh.ClientCredits5m != "20.00" || bh.SupplierCredits5m != "15.00" || bh.WastedFailCredits5m != "3.50" {
		t.Fatalf("unexpected credits: client=%s supplier=%s wasted=%s", bh.ClientCredits5m, bh.SupplierCredits5m, bh.WastedFailCredits5m)
	}
	if bh.P50TTFTMs != 1000 || bh.P95TTFTMs != 2500 || bh.P95LatencyMs != 5000 {
		t.Fatalf("unexpected latency percentiles: p50_ttft=%d p95_ttft=%d p95_lat=%d", bh.P50TTFTMs, bh.P95TTFTMs, bh.P95LatencyMs)
	}
	if bh.AffectedUsers5m != 16 {
		t.Fatalf("expected affected_users_5m=16 (14+2), got %d", bh.AffectedUsers5m)
	}
	if len(bh.ModelHealthGrid) != 2 {
		t.Fatalf("expected 2 models in model_health_grid, got %d", len(bh.ModelHealthGrid))
	}
	// Both models have 1 active issue; glm-5 has lower success_ratio (0.20) so it sorts first with critical status
	if bh.ModelHealthGrid[0].ModelRef != "glm-5" || bh.ModelHealthGrid[0].Status != "critical" || bh.ModelHealthGrid[0].ActiveIssueCount != 1 {
		t.Fatalf("unexpected top model_health_grid row: %+v", bh.ModelHealthGrid[0])
	}
	if bh.ModelHealthGrid[1].ModelRef != "claude-sonnet-4-6" || bh.ModelHealthGrid[1].CacheHitRatio != 0.41 || bh.ModelHealthGrid[1].Status != "degraded" {
		t.Fatalf("unexpected second model_health_grid row: %+v", bh.ModelHealthGrid[1])
	}

	// Verify ranked_issues merges all 4 active phenomena uniquely and excludes resolved
	if len(resp.RankedIssues) != 4 {
		t.Fatalf("expected 4 unique active ranked_issues, got %d", len(resp.RankedIssues))
	}
	if resp.RankedIssues[0].ID != "ph_glm_widespread" || resp.RankedIssues[0].PrevalenceLevel != "widespread" {
		t.Fatalf("expected ph_glm_widespread (widespread) at rank 0, got %+v", resp.RankedIssues[0])
	}
	if resp.RankedIssues[3].ID != "ph_gpt_single" || resp.RankedIssues[3].PrevalenceLevel != "isolated" {
		t.Fatalf("expected ph_gpt_single (isolated) at rank 3, got %+v", resp.RankedIssues[3])
	}
	levelByID := map[string]string{}
	for _, r := range resp.RankedIssues {
		levelByID[r.ID] = r.PrevalenceLevel
	}
	if levelByID["ph_claude_rescued"] != "frequent" || levelByID["ph_ds_localized"] != "localized" {
		t.Fatalf("unexpected prevalence levels: %+v", levelByID)
	}
	// Legacy feeds remain backward-compatible
	if len(resp.HotFeed) != 2 || len(resp.SupplyFeed) != 3 || len(resp.SingleUserFeed) != 1 {
		t.Fatalf("legacy feeds broken: hot=%d supply=%d single=%d", len(resp.HotFeed), len(resp.SupplyFeed), len(resp.SingleUserFeed))
	}
}

func TestHandleKlineOHLCAndMetrics(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now().UTC().Truncate(time.Hour).Add(30 * time.Minute)
	// Align 1m test points cleanly inside a single 5-minute candle slot within the last hour
	slot5m := time.Now().UTC().Add(-15 * time.Minute).Truncate(5 * time.Minute)
	sourceID := "cchp-prod"
	provUUID := "7a3f1b2c-1234-5678-9abc-def012345678"

	_ = st.SaveSupplySnapshot(ctx, domain.SupplySnapshot{
		SourceID: sourceID, CollectedAt: now,
		Keys: []domain.SupplyKeyState{{ProviderRef: provUUID, ProviderName: "mdkj", KeyRef: "k1", KeyName: "mdkj-1", Status: "active"}},
	})

	// 4 one-minute points inside slot5m: failure ratios 0.10 (open), 0.80 (high), 0.05 (low), 0.50 (close)
	oneMin := []domain.TrafficBucket{
		{
			SourceID: sourceID, BucketAt: slot5m.Add(0 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "glm-5", ProviderRef: provUUID,
			Eligible: 100, Succeeded: 90, Failed: 10, AffectedUsers: 3, Rescued: 2, UpstreamLimited: 10,
			SupplierCostUnits: domain.Units("10000000000"), FailedSupplierCostUnits: domain.Units("1000000000"),
			LatencyHistogram: []int64{0, 0, 50, 50, 0, 0, 0, 0, 0, 0}, // P95=1000ms
		},
		{
			SourceID: sourceID, BucketAt: slot5m.Add(1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "glm-5", ProviderRef: provUUID,
			Eligible: 100, Succeeded: 20, Failed: 80, AffectedUsers: 14, Rescued: 5, UpstreamLimited: 60, Upstream5xx: 20,
			SupplierCostUnits: domain.Units("20000000000"), FailedSupplierCostUnits: domain.Units("12000000000"),
			LatencyHistogram: []int64{0, 0, 0, 20, 40, 30, 10, 0, 0, 0}, // P95=10000ms
		},
		{
			SourceID: sourceID, BucketAt: slot5m.Add(2 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "glm-5", ProviderRef: provUUID,
			Eligible: 100, Succeeded: 95, Failed: 5, AffectedUsers: 2, Rescued: 1,
			SupplierCostUnits: domain.Units("10000000000"),
			LatencyHistogram: []int64{0, 50, 50, 0, 0, 0, 0, 0, 0, 0}, // P95=500ms
		},
		{
			SourceID: sourceID, BucketAt: slot5m.Add(3 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "glm-5", ProviderRef: provUUID,
			Eligible: 100, Succeeded: 50, Failed: 50, AffectedUsers: 9, Rescued: 4, UpstreamLimited: 50,
			SupplierCostUnits: domain.Units("15000000000"), FailedSupplierCostUnits: domain.Units("5000000000"),
			LatencyHistogram: []int64{0, 0, 0, 40, 50, 10, 0, 0, 0, 0}, // P95=5000ms
		},
		// Matching request_model_provider bucket for cache_hit_ratio enrichment on the provider candle
		{
			SourceID: sourceID, BucketAt: slot5m.Add(1 * time.Minute), Grain: domain.GrainRequestModelProvider,
			OrgRef: "all", ModelRef: "glm-5", ProviderRef: provUUID,
			Eligible: 100, Succeeded: 20, Failed: 80,
			CacheReadTokens: 700000, CacheTheoreticalTokens: 1000000,
		},
	}
	if err := st.UpsertTrafficBuckets1m(ctx, oneMin); err != nil {
		t.Fatalf("UpsertTrafficBuckets1m: %v", err)
	}

	// Seed 5m buckets in a 24h range for claude-sonnet-4-6 cache K-line (inside one 1h slot: 0.85 -> 0.40)
	slot1h := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Hour)
	fiveMin := []domain.TrafficBucket{
		{
			SourceID: sourceID, BucketAt: slot1h.Add(5 * time.Minute), Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all",
			Eligible: 100, Succeeded: 99, Failed: 1, AffectedUsers: 1,
			CacheReadTokens: 850000, CacheTheoreticalTokens: 1000000,
		},
		{
			SourceID: sourceID, BucketAt: slot1h.Add(25 * time.Minute), Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all",
			Eligible: 100, Succeeded: 97, Failed: 3, AffectedUsers: 3,
			CacheReadTokens: 400000, CacheTheoreticalTokens: 1000000,
		},
		{
			SourceID: sourceID, BucketAt: slot1h.Add(45 * time.Minute), Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all",
			Eligible: 100, Succeeded: 98, Failed: 2, AffectedUsers: 2,
			CacheReadTokens: 550000, CacheTheoreticalTokens: 1000000,
		},
		{
			SourceID: sourceID, BucketAt: slot1h.Add(25 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-anth",
			Eligible: 110, Succeeded: 97, Failed: 13, Rescued: 10,
			SupplierCostUnits: domain.Units("95000000000"), // 9.50
		},
	}
	if err := st.UpsertTrafficBuckets5m(ctx, fiveMin); err != nil {
		t.Fatalf("UpsertTrafficBuckets5m: %v", err)
	}

	cfg := config.Default()
	cfg.Auth.Mode = "none"
	srv := New(cfg, st, nil, nil, nil, sourceID)
	handler := srv.Handler(nil)

	// 1. Failure metric (1h -> 5m candles) for glm-5 @ mdkj
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?model=glm-5&provider="+provUUID+"&range=1h&metric=failure", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("kline failure status=%d body=%s", rec.Code, rec.Body.String())
	}
	var failResp struct {
		ProviderName    string        `json:"provider_name"`
		IntervalSeconds int64         `json:"interval_seconds"`
		Candles         []klineCandle `json:"candles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &failResp); err != nil {
		t.Fatalf("decode kline failure: %v", err)
	}
	if failResp.ProviderName != "mdkj" || failResp.IntervalSeconds != 300 || len(failResp.Candles) != 1 {
		t.Fatalf("unexpected kline header/len: %+v", failResp)
	}
	c := failResp.Candles[0]
	if c.Open != 0.1 || c.High != 0.8 || c.Low != 0.05 || c.Close != 0.5 {
		t.Fatalf("unexpected failure OHLC: open=%v high=%v low=%v close=%v", c.Open, c.High, c.Low, c.Close)
	}
	if c.Requests != 400 || c.Failed != 145 || c.AffectedUsers != 14 || c.Rescued != 12 {
		t.Fatalf("unexpected candle totals: %+v", c)
	}
	if c.SupplierCredits != "5.50" || c.WastedFailCredits != "1.80" || c.CacheHitRatio != 0.7 || c.P95Ms != 5000 {
		t.Fatalf("unexpected candle economics/latency/cache: %+v", c)
	}

	// 2. Latency metric (1h -> 5m candles) for glm-5 @ mdkj: P95 series [1000, 10000, 500, 5000]
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?model=glm-5&provider="+provUUID+"&range=1h&metric=latency", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("kline latency status=%d body=%s", rec.Code, rec.Body.String())
	}
	var latResp struct {
		Candles []klineCandle `json:"candles"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &latResp)
	if len(latResp.Candles) != 1 || latResp.Candles[0].Open != 1000 || latResp.Candles[0].High != 10000 || latResp.Candles[0].Low != 500 || latResp.Candles[0].Close != 5000 {
		t.Fatalf("unexpected latency OHLC: %+v", latResp.Candles)
	}

	// 3. Cache metric (24h -> 1h candles from 5m store) for claude-sonnet-4-6: [0.85, 0.40, 0.55]
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?model=claude-sonnet-4-6&range=24h&metric=cache", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("kline cache status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cacheResp struct {
		IntervalSeconds int64         `json:"interval_seconds"`
		Candles         []klineCandle `json:"candles"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &cacheResp)
	if cacheResp.IntervalSeconds != 3600 || len(cacheResp.Candles) != 1 {
		t.Fatalf("unexpected 24h cache candles: %+v", cacheResp)
	}
	cc := cacheResp.Candles[0]
	if cc.Open != 0.85 || cc.High != 0.85 || cc.Low != 0.4 || cc.Close != 0.55 {
		t.Fatalf("unexpected cache OHLC: open=%v high=%v low=%v close=%v", cc.Open, cc.High, cc.Low, cc.Close)
	}
	if cc.Requests != 300 || cc.Failed != 6 || cc.Rescued != 10 || cc.SupplierCredits != "9.50" || cc.CacheHitRatio != 0.6 {
		t.Fatalf("unexpected 24h cache candle rollups: %+v", cc)
	}

	// 4. Invalid range and metric return 400
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?range=99d", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid range, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?metric=bogus", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid metric, got %d", rec.Code)
	}
}

func TestKlineGlobalSparseBaselineAndCacheDataFlags(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	sourceID := "cchp-prod"
	cfg := config.Default()
	cfg.Auth.Mode = "none"
	srv := New(cfg, st, nil, nil, nil, sourceID)
	handler := srv.Handler(nil)

	// 1. Empty store (0 buckets): all 5 ranges × 3 metrics must return 200 with empty candles & finite baseline=0
	for _, rng := range []string{"15m", "1h", "6h", "24h", "7d"} {
		for _, met := range []string{"failure", "latency", "cache"} {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?range="+rng+"&metric="+met, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("empty kline range=%s metric=%s status=%d body=%s", rng, met, rec.Code, rec.Body.String())
			}
			var r struct {
				Baseline     float64       `json:"baseline"`
				HasCacheData bool          `json:"has_cache_data"`
				Candles      []klineCandle `json:"candles"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
				t.Fatalf("decode empty kline range=%s metric=%s: %v", rng, met, err)
			}
			if len(r.Candles) != 0 || r.Baseline != 0 || r.HasCacheData {
				t.Fatalf("expected empty/zero kline for range=%s metric=%s, got %+v", rng, met, r)
			}
		}
	}

	// 2. Verify traffic_v1 (no cache/TTFT samples) sets has_cache_data=false and has_ttft_data=false in /api/overview
	now := time.Now().UTC().Truncate(time.Minute)
	if err := st.UpsertTrafficBuckets1m(ctx, []domain.TrafficBucket{
		{
			SourceID: sourceID, BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "deepseek-v4", ProviderRef: "all",
			Eligible: 50, Succeeded: 49, Failed: 1,
		},
	}); err != nil {
		t.Fatalf("UpsertTrafficBuckets1m: %v", err)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/overview", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status=%d", rec.Code)
	}
	var ov struct {
		BusinessHealth businessHealthSummary `json:"business_health"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if ov.BusinessHealth.HasCacheData || ov.BusinessHealth.HasTTFTData {
		t.Fatalf("expected has_cache_data=false & has_ttft_data=false on v1 traffic, got %+v", ov.BusinessHealth)
	}
	if len(ov.BusinessHealth.ModelHealthGrid) != 1 || ov.BusinessHealth.ModelHealthGrid[0].HasCacheData || ov.BusinessHealth.ModelHealthGrid[0].HasTTFTData {
		t.Fatalf("expected model row cache/ttft flags false on v1 traffic, got %+v", ov.BusinessHealth.ModelHealthGrid)
	}

	// 3. Single-bucket sparse kline across all 5 ranges & 3 metrics (no NaN, baseline == close)
	for _, rng := range []string{"15m", "1h", "6h", "24h", "7d"} {
		for _, met := range []string{"failure", "latency", "cache"} {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?range="+rng+"&metric="+met, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("single-bucket kline range=%s metric=%s status=%d", rng, met, rec.Code)
			}
			var r struct {
				Baseline float64       `json:"baseline"`
				Candles  []klineCandle `json:"candles"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
				t.Fatalf("decode single-bucket kline range=%s metric=%s: %v", rng, met, err)
			}
			if len(r.Candles) != 1 {
				t.Fatalf("expected 1 candle for range=%s metric=%s, got %d", rng, met, len(r.Candles))
			}
			if r.Baseline != r.Candles[0].Close {
				t.Fatalf("expected single-candle baseline (%v) == close (%v)", r.Baseline, r.Candles[0].Close)
			}
		}
	}

	// 4. Multi-candle median baseline resists outlier spike (3 hourly candles: 0.02, 0.90, 0.04 -> median 0.04)
	hBase := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Hour)
	if err := st.UpsertTrafficBuckets5m(ctx, []domain.TrafficBucket{
		{SourceID: sourceID, BucketAt: hBase, Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "glm-5", ProviderRef: "all", Eligible: 100, Succeeded: 98, Failed: 2},
		{SourceID: sourceID, BucketAt: hBase.Add(time.Hour), Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "glm-5", ProviderRef: "all", Eligible: 100, Succeeded: 10, Failed: 90},
		{SourceID: sourceID, BucketAt: hBase.Add(2 * time.Hour), Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "glm-5", ProviderRef: "all", Eligible: 100, Succeeded: 96, Failed: 4},
	}); err != nil {
		t.Fatalf("UpsertTrafficBuckets5m: %v", err)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?model=glm-5&range=24h&metric=failure", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("median baseline kline status=%d", rec.Code)
	}
	var medResp struct {
		Baseline float64       `json:"baseline"`
		Candles  []klineCandle `json:"candles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &medResp); err != nil {
		t.Fatalf("decode median kline: %v", err)
	}
	if len(medResp.Candles) != 3 || medResp.Baseline != 0.04 {
		t.Fatalf("expected 3 candles with median baseline=0.04, got len=%d baseline=%v", len(medResp.Candles), medResp.Baseline)
	}
}

func TestExplainRewritesUUIDAndPublicStatusDisabledReturns404(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now().UTC().Truncate(time.Minute)
	sourceID := "cchp-prod"
	provUUID := "7a3f1b2c-1234-5678-9abc-def012345678"

	_ = st.SaveSupplySnapshot(ctx, domain.SupplySnapshot{
		SourceID: sourceID, CollectedAt: now,
		Keys: []domain.SupplyKeyState{{ProviderRef: provUUID, ProviderName: "mdkj", KeyRef: "k1", KeyName: "mdkj-ds-04", Status: "active"}},
	})
	_ = st.UpsertPhenomenon(ctx, domain.Phenomenon{
		ID:            "ph_explain_1",
		Fingerprint:   "fp_explain_1",
		EpisodeID:     "ep_explain_1",
		SourceID:      sourceID,
		EntityKind:    "provider",
		EntityRef:     provUUID,
		EntityDisplay: "deepseek-v4.1-flash-1017 @ #7a3f1b2c",
		ModelRef:      "deepseek-v4.1-flash-1017",
		ProviderRef:   provUUID,
		Lifecycle:     domain.LifecycleDegraded,
		Cause:         domain.CauseAuthFailure,
		Confidence:    domain.ConfidenceSuspected,
		CauseScore:    85,
		Headline:      "[穿透 2 人] deepseek-v4.1-flash-1017 @ " + provUUID + " · 上游鉴权失效（401/403）（失败率 42.9%）",
		Summary:       "近 5 分钟有效请求 21 次，失败 9 次（42.9%）。",
		PublicDraft:   "【服务状态同步】deepseek-v4.1-flash-1017 当前存在上游响应波动，我们已介入调优。",
		OpenedAt:      now.Add(-8 * time.Minute),
		UpdatedAt:     now,
	})

	cfg := config.Default()
	cfg.Auth.Mode = "none"
	cfg.PublicStatus.Enabled = false
	cfg.LLM.Enabled = false

	dummyPublic := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("public-status-page"))
	})
	srv := New(cfg, st, nil, explain.New(cfg.LLM), nil, sourceID)
	handler := srv.Handler(dummyPublic)

	// 1. Public status endpoints MUST return 404 when public_status.enabled == false (even if publicHandler != nil)
	for _, p := range []string{"/status", "/status/", "/status/glm-5", "/api/public/status.json"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 on %s when public_status disabled, got %d body=%q", p, rec.Code, rec.Body.String())
		}
	}

	// 2. POST /api/phenomena/{id}/explain rewrites UUID/#tag to mdkj and returns clean Chinese structured fallback
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/phenomena/ph_explain_1/explain", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/phenomena/ph_explain_1/explain status=%d body=%s", rec.Code, rec.Body.String())
	}
	var exp struct {
		Summary          string   `json:"summary"`
		LikelyMechanism  string   `json:"likely_mechanism"`
		SuggestedChecks  []string `json:"suggested_checks"`
		PublicNoticeHint string   `json:"public_notice_hint"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &exp); err != nil {
		t.Fatalf("decode explain response: %v", err)
	}
	if strings.Contains(exp.Summary, provUUID) || strings.Contains(exp.Summary, "#7a3f1b2c") || !strings.Contains(exp.Summary, "mdkj") {
		t.Fatalf("expected explain summary to replace UUID with mdkj, got %q", exp.Summary)
	}
	if strings.Contains(exp.LikelyMechanism, string(domain.CauseAuthFailure)) || !strings.Contains(exp.LikelyMechanism, "上游鉴权失效") {
		t.Fatalf("expected Chinese cause label in likely_mechanism, got %q", exp.LikelyMechanism)
	}
	for _, chk := range exp.SuggestedChecks {
		if strings.Contains(chk, "反馈按钮") || strings.Contains(chk, "校准") {
			t.Fatalf("obsolete manual calibration check must be removed, got %q", chk)
		}
	}
}
