package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/adapters/demo"
	"github.com/Zzhihon/gatepulse/internal/collector"
	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/explain"
	"github.com/Zzhihon/gatepulse/internal/ports"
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
		if hot.P95LatencyMs != 3687 {
			t.Fatalf("expected merged interpolated p95_latency_ms=3687, got %d", hot.P95LatencyMs)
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
	if bh.P50TTFTMs != 786 || bh.P95TTFTMs != 2500 || bh.P95LatencyMs != 5000 {
		t.Fatalf("unexpected latency percentiles: p50_ttft=%d p95_ttft=%d p95_lat=%d", bh.P50TTFTMs, bh.P95TTFTMs, bh.P95LatencyMs)
	}
	// Without exact impact_5m_v1, platform fallback uses max across models (14) instead of double-counting (14+2).
	if bh.AffectedUsers5m != 14 {
		t.Fatalf("expected affected_users_5m=14 (non-double-counted fallback), got %d", bh.AffectedUsers5m)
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
	if c.SupplierCredits != "5.50" || c.WastedFailCredits != "1.80" || c.CacheHitRatio != 0.7 || !c.HasCacheData || c.P95Ms != 4375 {
		t.Fatalf("unexpected candle economics/latency/cache: %+v", c)
	}

	// 2. Latency metric (1h -> 5m candles) for glm-5 @ mdkj: interpolated P95 series [950, 7500, 475, 3750]
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?model=glm-5&provider="+provUUID+"&range=1h&metric=latency", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("kline latency status=%d body=%s", rec.Code, rec.Body.String())
	}
	var latResp struct {
		Candles []klineCandle `json:"candles"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &latResp)
	if len(latResp.Candles) != 1 || latResp.Candles[0].Open != 950 || latResp.Candles[0].High != 7500 || latResp.Candles[0].Low != 475 || latResp.Candles[0].Close != 3750 {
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
	// For interval >= 1h, Close reflects true slot-aggregated cache ratio (0.6), while Low/High keep sub-bucket volatility range [0.4, 0.85].
	if cc.Open != 0.85 || cc.High != 0.85 || cc.Low != 0.4 || cc.Close != 0.6 {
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

func TestKlineCacheV1GapAndBaseline(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	sourceID := "cchp-prod"
	hBase := time.Now().UTC().Add(-6 * time.Hour).Truncate(time.Hour)

	// 3 historical traffic_v1 hours (no cache columns) + 1 mixed transition hour (V1 at :10, V2 at :35 & :50) + 1 pure V2 hour
	fiveMin := []domain.TrafficBucket{
		{SourceID: sourceID, BucketAt: hBase, Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all", Eligible: 100, Succeeded: 99, Failed: 1, InputTokens: 500000},
		{SourceID: sourceID, BucketAt: hBase.Add(1 * time.Hour), Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all", Eligible: 120, Succeeded: 118, Failed: 2, InputTokens: 600000},
		{SourceID: sourceID, BucketAt: hBase.Add(2 * time.Hour), Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all", Eligible: 110, Succeeded: 109, Failed: 1, InputTokens: 550000},
		// Transition hour: V1 at +3h10m must NOT pull open/low to 0.0; V2 at +3h35m (0.951) and +3h50m (0.957)
		{SourceID: sourceID, BucketAt: hBase.Add(3*time.Hour + 10*time.Minute), Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all", Eligible: 80, Succeeded: 80, Failed: 0, InputTokens: 400000},
		{SourceID: sourceID, BucketAt: hBase.Add(3*time.Hour + 35*time.Minute), Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all", Eligible: 90, Succeeded: 90, Failed: 0, CacheReadTokens: 951000, CacheTheoreticalTokens: 1000000},
		{SourceID: sourceID, BucketAt: hBase.Add(3*time.Hour + 50*time.Minute), Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all", Eligible: 95, Succeeded: 94, Failed: 1, CacheReadTokens: 957000, CacheTheoreticalTokens: 1000000},
		// Pure V2 hour: 0.955
		{SourceID: sourceID, BucketAt: hBase.Add(4*time.Hour + 15*time.Minute), Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all", Eligible: 150, Succeeded: 149, Failed: 1, CacheReadTokens: 955000, CacheTheoreticalTokens: 1000000},
	}
	if err := st.UpsertTrafficBuckets5m(ctx, fiveMin); err != nil {
		t.Fatalf("UpsertTrafficBuckets5m: %v", err)
	}

	cfg := config.Default()
	cfg.Auth.Mode = "none"
	srv := New(cfg, st, nil, nil, nil, sourceID)
	rec := httptest.NewRecorder()
	srv.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?range=24h&metric=cache", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Baseline     float64       `json:"baseline"`
		HasCacheData bool          `json:"has_cache_data"`
		Candles      []klineCandle `json:"candles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode kline cache: %v", err)
	}
	if !resp.HasCacheData {
		t.Fatalf("expected top-level has_cache_data=true")
	}
	if len(resp.Candles) != 5 {
		t.Fatalf("expected 5 hourly candles, got %d", len(resp.Candles))
	}
	// First 3 V1 candles must have has_cache_data=false
	for i := 0; i < 3; i++ {
		if resp.Candles[i].HasCacheData {
			t.Fatalf("candle %d (v1) must have has_cache_data=false, got %+v", i, resp.Candles[i])
		}
	}
	// Transition candle (idx 3): V1 sub-point must NOT drag open/low down to 0, while total requests include V1+V2 (265).
	// For interval >= 1h, Close reflects true slot-aggregated V2 cache ratio ((951k+957k)/2000k = 0.954), keeping Low/High volatility [0.951, 0.957].
	c3 := resp.Candles[3]
	if !c3.HasCacheData || c3.Open != 0.951 || c3.Low != 0.951 || c3.High != 0.957 || c3.Close != 0.954 || c3.Requests != 265 {
		t.Fatalf("unexpected transition candle: %+v", c3)
	}
	c4 := resp.Candles[4]
	if !c4.HasCacheData || c4.Close != 0.955 {
		t.Fatalf("unexpected v2 candle: %+v", c4)
	}
	// Baseline MUST be median of ONLY has_cache_data==true candles ([0.954, 0.955] -> 0.9545), NOT dragged down by 3 V1 zeros!
	if resp.Baseline != 0.9545 {
		t.Fatalf("expected v2-only cache baseline=0.9545, got %v", resp.Baseline)
	}
}

func TestOverviewSparklinesProviderGridAndLegacyNormalization(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now().UTC().Truncate(time.Minute)
	sourceID := "cchp-prod"
	provKeyless := "01a1cdd4-1234-5678-9abc-def012345678"
	provHealthy := "7a3f1b2c-1234-5678-9abc-def012345678"
	provCrit := "8b4e2c3d-1234-5678-9abc-def012345678"

	balChecked := now.Add(-2 * time.Minute)
	supExp := now.Add(20 * time.Minute)
	if err := st.SaveSupplySnapshot(ctx, domain.SupplySnapshot{
		SourceID:    sourceID,
		CollectedAt: now,
		Providers: []domain.SupplyProvider{
			{ProviderRef: provKeyless, ProviderName: "智元 API", ProviderEnabled: false},
			{ProviderRef: provHealthy, ProviderName: "mdkj", ProviderEnabled: true},
			{ProviderRef: provCrit, ProviderName: "Minimax", ProviderEnabled: true},
		},
		Keys: []domain.SupplyKeyState{
			{
				ProviderRef: provHealthy, ProviderName: "mdkj", ProviderEnabled: true,
				KeyRef: "k-mdkj-1", KeyName: "mdkj-01", Status: "active",
				BalanceStatus: "ok", BalanceAmount: "200.00", BalanceUnit: "USD", BalanceCheckedAt: &balChecked,
			},
			{
				ProviderRef: provCrit, ProviderName: "Minimax", ProviderEnabled: true,
				KeyRef: "k-mm-1", KeyName: "mm-01", Status: "active",
				ActiveSuppressionReason: "quota_exhausted", ActiveSuppressionExpires: &supExp,
			},
		},
	}); err != nil {
		t.Fatalf("SaveSupplySnapshot: %v", err)
	}

	// Seed 5m history older than 35m: 2 V1 buckets (no cache, no TTFT on bucket 0) + 2 V2 buckets
	base5m := now.Add(-2 * time.Hour).Truncate(5 * time.Minute)
	if err := st.UpsertTrafficBuckets5m(ctx, []domain.TrafficBucket{
		{
			SourceID: sourceID, BucketAt: base5m, Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all",
			Eligible: 100, Succeeded: 99, Failed: 1,
		},
		{
			SourceID: sourceID, BucketAt: base5m.Add(15 * time.Minute), Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all",
			Eligible: 120, Succeeded: 118, Failed: 2,
			TTFTHistogram: []int64{0, 0, 20, 60, 40, 0, 0, 0, 0, 0},
		},
		{
			SourceID: sourceID, BucketAt: base5m.Add(30 * time.Minute), Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all",
			Eligible: 200, Succeeded: 198, Failed: 2,
			CacheReadTokens: 951000, CacheTheoreticalTokens: 1000000,
			TTFTHistogram: []int64{0, 0, 40, 100, 50, 10, 0, 0, 0, 0},
		},
	}); err != nil {
		t.Fatalf("UpsertTrafficBuckets5m: %v", err)
	}

	// Live 1m tail + 5m attempt_model_provider buckets across 3 providers (including multi-model rollup for mdkj & keyless provKeyless)
	if err := st.UpsertTrafficBuckets1m(ctx, []domain.TrafficBucket{
		{
			SourceID: sourceID, BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all",
			Eligible: 260, Succeeded: 259, Failed: 1,
			CacheReadTokens: 957000, CacheTheoreticalTokens: 1000000,
			TTFTHistogram: []int64{0, 0, 60, 140, 50, 10, 0, 0, 0, 0},
		},
		// mdkj serving 2 models -> aggregated into 1 healthy provider_health_grid row
		{
			SourceID: sourceID, BucketAt: now.Add(-2 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "deepseek-v4", ProviderRef: provHealthy,
			Eligible: 200, Succeeded: 199, Failed: 1, Rescued: 1, AffectedUsers: 1,
			SupplierCostUnits: domain.Units("40000000000"),
			LatencyHistogram:  []int64{0, 0, 50, 100, 50, 0, 0, 0, 0, 0},
		},
		{
			SourceID: sourceID, BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "glm-5", ProviderRef: provHealthy,
			Eligible: 100, Succeeded: 100, Failed: 0, Rescued: 0, AffectedUsers: 0,
			SupplierCostUnits: domain.Units("25000000000"),
			LatencyHistogram:  []int64{0, 0, 20, 60, 20, 0, 0, 0, 0, 0},
		},
		// Keyless disabled provider (智元 API) with degraded failure rate
		{
			SourceID: sourceID, BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "gemini-4-argon-high", ProviderRef: provKeyless,
			Eligible: 20, Succeeded: 18, Failed: 2, Rescued: 2, AffectedUsers: 1,
			SupplierCostUnits: domain.Units("10000000000"),
		},
		// Critical suppressed provider (Minimax)
		{
			SourceID: sourceID, BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "minimax-m2", ProviderRef: provCrit,
			Eligible: 40, Succeeded: 10, Failed: 30, Rescued: 15, AffectedUsers: 6,
			SupplierCostUnits: domain.Units("5000000000"),
			LatencyHistogram:  []int64{0, 0, 0, 0, 10, 20, 10, 0, 0, 0},
		},
	}); err != nil {
		t.Fatalf("UpsertTrafficBuckets1m: %v", err)
	}

	// Seed persisted legacy phenomena containing `（仅 1 人，占比 0%）`, `[穿透 0 人]`, and `#01a1cdd4`
	for _, p := range []domain.Phenomenon{
		{
			ID: "ph_legacy_single", Fingerprint: "fp_leg_1", EpisodeID: "ep_leg_1", SourceID: sourceID,
			EntityKind: "provider", EntityRef: provKeyless, EntityDisplay: "gemini-4-argon-high @ #01a1cdd4",
			ModelRef: "gemini-4-argon-high", ProviderRef: provKeyless,
			Lifecycle: domain.LifecycleEmerging, Cause: domain.CauseProviderOutage, Confidence: domain.ConfidenceSuspected,
			SingleUserLoop: true, EligibleRequests: 20, FailedRequests: 2, FailureRatio: 0.1,
			AffectedUsers: 1, DominantUserShare: 0,
			Headline: "[单用户高频] gemini-4-argon-high @ #01a1cdd4 · 疑似：单供应商上游故障（仅 1 人，占比 0%）",
			OpenedAt: now.Add(-5 * time.Minute), UpdatedAt: now,
		},
		{
			ID: "ph_legacy_zero", Fingerprint: "fp_leg_2", EpisodeID: "ep_leg_2", SourceID: sourceID,
			EntityKind: "provider", EntityRef: provCrit, EntityDisplay: "minimax-m2 @ Minimax",
			ModelRef: "minimax-m2", ProviderRef: provCrit,
			Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseQuotaConfirmed, Confidence: domain.ConfidenceConfirmed,
			EligibleRequests: 40, FailedRequests: 30, FailureRatio: 0.75,
			AffectedUsers: 0, AffectedOrgs: 0,
			Headline: "[穿透 0 人] minimax-m2 @ Minimax · 确认：配额耗尽停用（失败率 75.0%）",
			Summary:  "近 5 分钟有效请求 40 次，失败 30 次（75.0%），波及 0 个独立用户 / 0 个组织；判定：确认：配额耗尽停用。",
			OpenedAt: now.Add(-6 * time.Minute), UpdatedAt: now,
		},
	} {
		if err := st.UpsertPhenomenon(ctx, p); err != nil {
			t.Fatalf("UpsertPhenomenon: %v", err)
		}
	}

	cfg := config.Default()
	cfg.Auth.Mode = "none"
	srv := New(cfg, st, nil, nil, nil, sourceID)
	rec := httptest.NewRecorder()
	srv.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/overview", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status=%d body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		BusinessHealth businessHealthSummary `json:"business_health"`
		RankedIssues   []domain.Phenomenon   `json:"ranked_issues"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal overview: %v", err)
	}

	// 1. Verify sparklines: 4 chronological points (2 V1 with cache_hit=null, 2 V2 with ~0.951/0.957)
	sp := resp.BusinessHealth.Sparklines
	if len(sp.Timestamps) != 4 || len(sp.CacheHit) != 4 || len(sp.P95TTFTMs) != 4 || len(sp.SuccessRatio) != 4 || len(sp.Requests) != 4 {
		t.Fatalf("expected 4 aligned sparkline points, got ts=%d cache=%d ttft=%d succ=%d req=%d",
			len(sp.Timestamps), len(sp.CacheHit), len(sp.P95TTFTMs), len(sp.SuccessRatio), len(sp.Requests))
	}
	if sp.CacheHit[0] != nil || sp.CacheHit[1] != nil {
		t.Fatalf("expected null cache_hit on V1 sparkline buckets, got %v, %v", sp.CacheHit[0], sp.CacheHit[1])
	}
	if sp.CacheHit[2] == nil || *sp.CacheHit[2] != 0.951 || sp.CacheHit[3] == nil || *sp.CacheHit[3] != 0.957 {
		t.Fatalf("unexpected V2 sparkline cache_hit values: %+v", sp.CacheHit)
	}
	if sp.P95TTFTMs[0] != nil {
		t.Fatalf("expected null p95_ttft_ms when bucket has no TTFT samples, got %v", *sp.P95TTFTMs[0])
	}
	if sp.P95TTFTMs[1] == nil || *sp.P95TTFTMs[1] <= 1000 || *sp.P95TTFTMs[1] >= 2500 {
		t.Fatalf("expected interpolated p95_ttft_ms in (1000,2500), got %v", sp.P95TTFTMs[1])
	}
	if sp.Requests[3] != 260 || sp.SuccessRatio[3] != 0.9962 {
		t.Fatalf("unexpected live tail sparkline point: req=%d succ=%v", sp.Requests[3], sp.SuccessRatio[3])
	}

	// 2. Verify provider_health_grid: sorted critical (Minimax) -> degraded (智元 API) -> healthy (mdkj)
	pg := resp.BusinessHealth.ProviderHealthGrid
	if len(pg) != 3 {
		t.Fatalf("expected 3 rows in provider_health_grid, got %d: %+v", len(pg), pg)
	}
	if pg[0].ProviderRef != provCrit || pg[0].ProviderName != "Minimax" || pg[0].Status != "critical" || pg[0].ActiveIssueCount != 1 || pg[0].ActiveKeyState != "suppressed:quota_exhausted" || pg[0].Rescued != 15 {
		t.Fatalf("unexpected rank-0 provider_health_grid row: %+v", pg[0])
	}
	if pg[1].ProviderRef != provKeyless || pg[1].ProviderName != "智元 API" || pg[1].Status != "degraded" || pg[1].ActiveKeyState != "disabled" {
		t.Fatalf("unexpected rank-1 keyless provider_health_grid row: %+v", pg[1])
	}
	if pg[2].ProviderRef != provHealthy || pg[2].ProviderName != "mdkj" || pg[2].Status != "healthy" || pg[2].Eligible != 300 || pg[2].SupplierCredits != "6.50" || pg[2].BalanceDisplay != "200.00 USD" {
		t.Fatalf("unexpected rank-2 healthy provider_health_grid row: %+v", pg[2])
	}

	// 3. Verify legacy persisted phenomena normalized on read (name rewrite + 占比 100% + no 穿透 0 人)
	byID := map[string]domain.Phenomenon{}
	for _, p := range resp.RankedIssues {
		byID[p.ID] = p
	}
	pLeg1 := byID["ph_legacy_single"]
	if pLeg1.ProviderName != "智元 API" || strings.Contains(pLeg1.EntityDisplay, "#01a1cdd4") || strings.Contains(pLeg1.Headline, "#01a1cdd4") {
		t.Fatalf("expected keyless provider UUID/#tag rewritten to '智元 API', got display=%q headline=%q", pLeg1.EntityDisplay, pLeg1.Headline)
	}
	if pLeg1.DominantUserShare != 1.0 || strings.Contains(pLeg1.Headline, "占比 0%") || !strings.Contains(pLeg1.Headline, "仅 1 人，占比 100%") {
		t.Fatalf("expected legacy 0%% share normalized to 100%%, got share=%v headline=%q", pLeg1.DominantUserShare, pLeg1.Headline)
	}
	pLeg2 := byID["ph_legacy_zero"]
	if strings.Contains(pLeg2.Headline, "穿透 0 人") || !strings.HasPrefix(pLeg2.Headline, "[供给异常]") {
		t.Fatalf("expected legacy '[穿透 0 人]' normalized to '[供给异常]', got %q", pLeg2.Headline)
	}
	if strings.Contains(pLeg2.Summary, "波及 0 个独立用户") {
		t.Fatalf("expected legacy 0-user summary normalized, got %q", pLeg2.Summary)
	}
}

func TestKline14dAnd30dRanges(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	const sourceID = "cchp-prod"
	now := time.Now().UTC().Truncate(time.Hour)
	var b5 []domain.TrafficBucket
	for d := 0; d < 20; d++ {
		ts := now.AddDate(0, 0, -d)
		b5 = append(b5, domain.TrafficBucket{
			SourceID:               sourceID,
			Grain:                  domain.GrainRequestModel,
			OrgRef:                 "all",
			ModelRef:               "glm-5",
			ProviderRef:            "all",
			BucketAt:               ts,
			Eligible:               200,
			Succeeded:              196,
			Failed:                 4,
			CacheReadTokens:        9500,
			CacheTheoreticalTokens: 10000,
		})
	}
	if err := st.UpsertTrafficBuckets5m(ctx, b5); err != nil {
		t.Fatalf("seed 5m: %v", err)
	}

	cfg := config.Default()
	cfg.Auth.Mode = "none"
	srv := New(cfg, st, nil, nil, nil, sourceID)
	h := srv.Handler(nil)

	for _, tc := range []struct {
		rng      string
		metric   string
		wantInt  int64
		minCount int
	}{
		{"14d", "cache", 43200, 14},
		{"30d", "failure", 86400, 19},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?range="+tc.rng+"&metric="+tc.metric, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("range=%s status=%d body=%s", tc.rng, rec.Code, rec.Body.String())
		}
		var out struct {
			IntervalSeconds int64         `json:"interval_seconds"`
			Baseline        float64       `json:"baseline"`
			HasCacheData    bool          `json:"has_cache_data"`
			Candles         []klineCandle `json:"candles"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal range=%s: %v", tc.rng, err)
		}
		if out.IntervalSeconds != tc.wantInt {
			t.Fatalf("range=%s interval=%d want %d", tc.rng, out.IntervalSeconds, tc.wantInt)
		}
		if len(out.Candles) < tc.minCount {
			t.Fatalf("range=%s candles=%d want >= %d", tc.rng, len(out.Candles), tc.minCount)
		}
		if tc.metric == "cache" && (!out.HasCacheData || out.Baseline < 0.90) {
			t.Fatalf("range=%s expected cache baseline >=0.90, got has=%v base=%v", tc.rng, out.HasCacheData, out.Baseline)
		}
	}
}

func TestKlineMultiHourSlotAggregationResistsEdgeNoise(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	const sourceID = "cchp-prod"
	// Anchor 3 distinct 12h slots well inside the 14d window
	slot12h := time.Now().UTC().Add(-48 * time.Hour).Truncate(12 * time.Hour)
	var b5 []domain.TrafficBucket
	for i := 0; i < 3; i++ {
		s := slot12h.Add(time.Duration(i*12) * time.Hour)
		// Heavy traffic sub-bucket at 95% cache hit
		b5 = append(b5, domain.TrafficBucket{
			SourceID: sourceID, BucketAt: s.Add(15 * time.Minute), Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all",
			Eligible: 1000, Succeeded: 990, Failed: 10,
			CacheReadTokens: 9500000, CacheTheoreticalTokens: 10000000,
			LatencyHistogram: []int64{0, 0, 100, 800, 100, 0, 0, 0, 0, 0},
		})
		// Tiny noisy trailing 5m sub-bucket at 100% cache hit & 100% failure
		b5 = append(b5, domain.TrafficBucket{
			SourceID: sourceID, BucketAt: s.Add(11*time.Hour + 50*time.Minute), Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all",
			Eligible: 2, Succeeded: 0, Failed: 2,
			CacheReadTokens: 1000, CacheTheoreticalTokens: 1000,
			LatencyHistogram: []int64{0, 0, 0, 0, 0, 0, 2, 0, 0, 0},
		})
	}
	if err := st.UpsertTrafficBuckets5m(ctx, b5); err != nil {
		t.Fatalf("seed 5m: %v", err)
	}

	cfg := config.Default()
	cfg.Auth.Mode = "none"
	srv := New(cfg, st, nil, nil, nil, sourceID)
	h := srv.Handler(nil)

	// 1. 14d cache: Close and baseline MUST reflect true ~0.95 aggregated cache hit, NOT noisy 1.0 edge bucket!
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?range=14d&metric=cache", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("14d cache status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cacheOut struct {
		Baseline float64       `json:"baseline"`
		Candles  []klineCandle `json:"candles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cacheOut); err != nil {
		t.Fatalf("decode 14d cache: %v", err)
	}
	if len(cacheOut.Candles) != 3 {
		t.Fatalf("expected 3 12h candles, got %d", len(cacheOut.Candles))
	}
	for _, c := range cacheOut.Candles {
		if c.High != 1.0 || c.Low != 0.95 {
			t.Fatalf("expected sub-bucket volatility range [0.95, 1.0], got low=%v high=%v", c.Low, c.High)
		}
		if c.Close != 0.95 {
			t.Fatalf("expected slot-aggregated Close=0.95 (not 1.0 edge noise), got %v", c.Close)
		}
		if c.Close < c.Low || c.Close > c.High {
			t.Fatalf("violated Low <= Close <= High: low=%v close=%v high=%v", c.Low, c.Close, c.High)
		}
	}
	if cacheOut.Baseline != 0.95 {
		t.Fatalf("expected 14d cache baseline=0.95 (not 1.0), got %v", cacheOut.Baseline)
	}

	// 2. 14d failure: Close MUST reflect 12/1002 = 0.012 (not 1.0 edge spike), while High keeps 1.0!
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?range=14d&metric=failure", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("14d failure status=%d body=%s", rec.Code, rec.Body.String())
	}
	var failOut struct {
		Baseline float64       `json:"baseline"`
		Candles  []klineCandle `json:"candles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &failOut); err != nil {
		t.Fatalf("decode 14d failure: %v", err)
	}
	if failOut.Candles[0].Close != 0.012 || failOut.Candles[0].High != 1.0 || failOut.Candles[0].Low != 0.01 {
		t.Fatalf("unexpected 14d failure candle: %+v", failOut.Candles[0])
	}
	if failOut.Baseline != 0.012 {
		t.Fatalf("expected 14d failure baseline=0.012, got %v", failOut.Baseline)
	}

	// 3. 14d latency: Close MUST equal merged slot P95Ms with Low <= Close <= High!
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?range=14d&metric=latency", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("14d latency status=%d body=%s", rec.Code, rec.Body.String())
	}
	var latOut struct {
		Candles []klineCandle `json:"candles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &latOut); err != nil {
		t.Fatalf("decode 14d latency: %v", err)
	}
	lc := latOut.Candles[0]
	if lc.Close != float64(lc.P95Ms) || lc.Close < lc.Low || lc.Close > lc.High {
		t.Fatalf("expected 14d latency Close==P95Ms within [Low,High], got close=%v p95=%d low=%v high=%v", lc.Close, lc.P95Ms, lc.Low, lc.High)
	}
}

type minimalGatewayStub struct{ id string }

func (m *minimalGatewayStub) ID() string { return m.id }
func (m *minimalGatewayStub) Capabilities(context.Context) (ports.Capabilities, error) {
	return ports.Capabilities{}, nil
}
func (m *minimalGatewayStub) Traffic(context.Context, domain.Window) ([]domain.TrafficBucket, error) {
	return nil, nil
}
func (m *minimalGatewayStub) TopUsers(context.Context, domain.Window) ([]domain.UserErrorEntry, error) {
	return nil, nil
}
func (m *minimalGatewayStub) Supply(context.Context) (domain.SupplySnapshot, error) {
	return domain.SupplySnapshot{SourceID: m.id}, nil
}
func (m *minimalGatewayStub) ErrorSummary(context.Context, domain.Window) ([]domain.ErrorSignature, error) {
	return nil, nil
}

type countingInsightsAdapter struct {
	minimalGatewayStub
	mu               sync.Mutex
	sessionCalls     atomic.Int32
	insightCalls     atomic.Int32
	lastSessionLimit int
	lastSessionWin   domain.Window
	returnNilInsight bool
	errToReturn      error
}

func (c *countingInsightsAdapter) SampleSessions(_ context.Context, w domain.Window, model, provider string, limit int) ([]domain.SessionSample, error) {
	c.sessionCalls.Add(1)
	c.mu.Lock()
	c.lastSessionLimit = limit
	c.lastSessionWin = w
	err := c.errToReturn
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return []domain.SessionSample{
		{
			StartedAt:       w.To.Add(-time.Minute),
			RequestID:       "req_stub_1",
			ClientSessionID: "sess_stub_1",
			ClientID:        "cl_codex",
			ModelRef:        model,
			ProviderRef:     provider,
			ProviderName:    provider,
			Status:          "failed",
			HTTPStatus:      429,
			CostCredits:     "0.42",
		},
	}, nil
}

func (c *countingInsightsAdapter) P0Insights(_ context.Context, w domain.Window) (*domain.P0Insights, error) {
	c.insightCalls.Add(1)
	c.mu.Lock()
	retNil := c.returnNilInsight
	err := c.errToReturn
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if retNil {
		return nil, nil
	}
	is24h := w.To.Sub(w.From) >= 12*time.Hour
	reqs := int64(1000)
	if is24h {
		reqs = 24000
	}
	return &domain.P0Insights{
		FanoutTax: domain.FanoutTaxInsight{
			LLMRequests:                  reqs,
			TotalAttempts:                reqs * 166 / 100,
			AmplificationRatio:           1.66,
			TotalSupplierCostUnits:       "500000000000",
			UndeliveredSupplierCostUnits: "120000000000",
			HedgeLostSupplierCostUnits:   "45000000000",
			TotalClientCostUnits:         "640000000000",
		},
		VIPImpact: domain.VIPImpactInsight{
			TotalClientCostUnits: "640000000000",
			VIPs: []domain.VIPImpactEntry{
				{Rank: 1, VIPRef: "VIP-01", CostUnits: "250000000000", LatestFailedSessionID: "sess_vip_1"},
			},
		},
	}, nil
}

func TestHandleSessionsAPI(t *testing.T) {
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	// 1. Demo adapter end-to-end: default window, model/provider filter, limit clamping, non-nil slice
	cfg := config.Default()
	cfg.Auth.Mode = "none"
	demoRunner := collector.NewRunner(cfg, demo.New("demo-cchp"), nil, nil, st, nil, nil, nil)
	srv := New(cfg, st, demoRunner, nil, nil, "demo-cchp")
	h := srv.Handler(nil)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions?model=glm-5&provider=prov-zhipu-coding&limit=5", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/sessions status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp sessionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	if !resp.Supported || resp.Model != "glm-5" || resp.Provider != "prov-zhipu-coding" || len(resp.Items) == 0 || len(resp.Items) > 5 {
		t.Fatalf("unexpected demo sessions response: supported=%v len=%d", resp.Supported, len(resp.Items))
	}
	for _, item := range resp.Items {
		if item.ModelRef != "glm-5" || item.ProviderRef != "prov-zhipu-coding" || item.RequestID == "" {
			t.Fatalf("unexpected filtered sample: %+v", item)
		}
	}

	// Non-matching filter must return non-nil empty JSON array []
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions?model=no-such-model", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("expected non-nil empty items array, status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Clamping (>7d window clamped to 7d, future `to` clamped to now, limit > 30 clamped to 30, limit <= 0 clamped to 1)
	stub := &countingInsightsAdapter{minimalGatewayStub: minimalGatewayStub{id: "cchp-prod"}}
	stubRunner := collector.NewRunner(cfg, stub, nil, nil, st, nil, nil, nil)
	stubSrv := New(cfg, st, stubRunner, nil, nil, "cchp-prod")
	sh := stubSrv.Handler(nil)

	from20d := time.Now().UTC().Add(-20 * 24 * time.Hour).Format(time.RFC3339)
	toFuture := time.Now().UTC().Add(3 * time.Hour).Format(time.RFC3339)
	rec = httptest.NewRecorder()
	sh.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions?from="+url.QueryEscape(from20d)+"&to="+url.QueryEscape(toFuture)+"&limit=99", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("clamped sessions status=%d body=%s", rec.Code, rec.Body.String())
	}
	if stub.lastSessionLimit != 30 {
		t.Fatalf("expected limit clamped to 30, got %d", stub.lastSessionLimit)
	}
	if span := stub.lastSessionWin.To.Sub(stub.lastSessionWin.From); span > sessionsMaxWindow+time.Second {
		t.Fatalf("expected window clamped to <=7d, got %v", span)
	}
	if stub.lastSessionWin.To.After(time.Now().UTC().Add(2 * time.Second)) {
		t.Fatalf("expected future `to` clamped to now, got %v", stub.lastSessionWin.To)
	}

	rec = httptest.NewRecorder()
	sh.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions?limit=0", nil))
	if rec.Code != http.StatusOK || stub.lastSessionLimit != 1 {
		t.Fatalf("expected limit=0 clamped to 1, status=%d limit=%d", rec.Code, stub.lastSessionLimit)
	}

	// 3. Invalid params return 400
	for _, bad := range []string{
		"/api/sessions?from=not-a-date",
		"/api/sessions?to=not-a-date",
		"/api/sessions?limit=abc",
		"/api/sessions?from=" + url.QueryEscape(time.Now().UTC().Format(time.RFC3339)) + "&to=" + url.QueryEscape(time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)),
	} {
		rec = httptest.NewRecorder()
		sh.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, bad, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", bad, rec.Code)
		}
	}

	// 4. Unsupported gateway adapter returns supported=false & items=[]
	unsupRunner := collector.NewRunner(cfg, &minimalGatewayStub{id: "plain"}, nil, nil, st, nil, nil, nil)
	unsupSrv := New(cfg, st, unsupRunner, nil, nil, "plain")
	rec = httptest.NewRecorder()
	unsupSrv.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"supported":false`) || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("expected unsupported empty response, status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 5. Auth enforced when auth mode requires credentials
	authCfg := config.Default()
	authCfg.Auth.Mode = "local"
	authCfg.Auth.AdminUsername = "admin"
	authCfg.Auth.AdminPassword = "secret"
	authSrv := New(authCfg, st, demoRunner, nil, nil, "demo-cchp")
	rec = httptest.NewRecorder()
	authSrv.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/sessions when unauthenticated, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	authSrv.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/insights", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/insights when unauthenticated, got %d", rec.Code)
	}
}

func TestHandleInsightsAPIAndTTLCache(t *testing.T) {
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	cfg := config.Default()
	cfg.Auth.Mode = "none"

	// 1. Verify per-window 60s TTL cache, credit formatting, and race safety
	stub := &countingInsightsAdapter{minimalGatewayStub: minimalGatewayStub{id: "cchp-prod"}}
	runner := collector.NewRunner(cfg, stub, nil, nil, st, nil, nil, nil)
	srv := New(cfg, st, runner, nil, nil, "cchp-prod")
	h := srv.Handler(nil)

	// First call (default window -> 1h)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/insights", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/insights status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp1 insightsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("decode insights: %v", err)
	}
	if !resp1.Supported || resp1.Window != "1h" || resp1.FanoutTax.LLMRequests != 1000 ||
		resp1.FanoutTax.TotalSupplierCredits != "50.00" || resp1.FanoutTax.UndeliveredSupplierCredits != "12.00" ||
		resp1.FanoutTax.HedgeLostSupplierCredits != "4.50" || resp1.FanoutTax.TotalClientCredits != "64.00" ||
		resp1.VIPImpact.TotalClientCredits != "64.00" || len(resp1.VIPImpact.VIPs) != 1 ||
		resp1.VIPImpact.VIPs[0].CostCredits != "25.00" {
		t.Fatalf("unexpected 1h insights payload: %+v", resp1)
	}

	// Second call to 1h must hit in-memory cache (still 1 adapter call)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/insights?window=1h", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("cached 1h status=%d", rec.Code)
	}
	if got := stub.insightCalls.Load(); got != 1 {
		t.Fatalf("expected 1h cache hit (1 adapter call), got %d", got)
	}

	// Call to 24h uses separate cache slot (2nd adapter call)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/insights?window=24h", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("24h status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp24 insightsResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp24)
	if !resp24.Supported || resp24.Window != "24h" || resp24.FanoutTax.LLMRequests != 24000 {
		t.Fatalf("unexpected 24h insights payload: %+v", resp24)
	}
	if got := stub.insightCalls.Load(); got != 2 {
		t.Fatalf("expected 2 total adapter calls (1h + 24h), got %d", got)
	}

	// Concurrent reads across both cached windows under -race
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		win := "1h"
		if i%2 == 1 {
			win = "24h"
		}
		go func(w string) {
			defer wg.Done()
			r := httptest.NewRecorder()
			h.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/insights?window="+w, nil))
			if r.Code != http.StatusOK {
				t.Errorf("concurrent insights window=%s status=%d", w, r.Code)
			}
		}(win)
	}
	wg.Wait()
	if got := stub.insightCalls.Load(); got != 2 {
		t.Fatalf("expected cached concurrent calls to keep count at 2, got %d", got)
	}

	// 2. Unsupported window returns 400
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/insights?window=7d", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for window=7d, got %d", rec.Code)
	}

	// 3. Adapter error returns 502 and is NOT cached
	errStub := &countingInsightsAdapter{minimalGatewayStub: minimalGatewayStub{id: "err"}, errToReturn: errors.New("replica timeout")}
	errSrv := New(cfg, st, collector.NewRunner(cfg, errStub, nil, nil, st, nil, nil, nil), nil, nil, "err")
	rec = httptest.NewRecorder()
	errSrv.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/insights?window=1h", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on adapter error, got %d", rec.Code)
	}
	errStub.mu.Lock()
	errStub.errToReturn = nil
	errStub.mu.Unlock()
	rec = httptest.NewRecorder()
	errSrv.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/insights?window=1h", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected retry after error not to be cached, got %d", rec.Code)
	}

	// 4. Graceful (nil, nil) from older DB returns supported=false with non-nil arrays
	nilStub := &countingInsightsAdapter{minimalGatewayStub: minimalGatewayStub{id: "old"}, returnNilInsight: true}
	nilSrv := New(cfg, st, collector.NewRunner(cfg, nilStub, nil, nil, st, nil, nil, nil), nil, nil, "old")
	rec = httptest.NewRecorder()
	nilSrv.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/insights?window=1h", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"supported":false`) ||
		!strings.Contains(rec.Body.String(), `"top_cost_leaks":[]`) || !strings.Contains(rec.Body.String(), `"vips":[]`) {
		t.Fatalf("expected graceful unsupported response with non-nil arrays, status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 5. Demo adapter end-to-end returns distinct 1h & 24h data with copyable VIP session IDs
	demoSrv := New(cfg, st, collector.NewRunner(cfg, demo.New("demo-cchp"), nil, nil, st, nil, nil, nil), nil, nil, "demo-cchp")
	dh := demoSrv.Handler(nil)
	var d1, d24 insightsResponse
	rec = httptest.NewRecorder()
	dh.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/insights?window=1h", nil))
	_ = json.Unmarshal(rec.Body.Bytes(), &d1)
	rec = httptest.NewRecorder()
	dh.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/insights?window=24h", nil))
	_ = json.Unmarshal(rec.Body.Bytes(), &d24)
	if !d1.Supported || !d24.Supported || d1.FanoutTax.LLMRequests == d24.FanoutTax.LLMRequests ||
		len(d1.VIPImpact.VIPs) < 6 || d1.VIPImpact.VIPs[0].LatestFailedSessionID == "" {
		t.Fatalf("unexpected demo insights 1h/24h: d1=%+v d24=%+v", d1.FanoutTax.LLMRequests, d24.FanoutTax.LLMRequests)
	}
}
