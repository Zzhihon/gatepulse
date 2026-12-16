package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/collector"
	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
	"github.com/Zzhihon/gatepulse/internal/store/sqlite"
)

type staticFastMetricsStub struct {
	ev domain.MetricEvidence
}

func (s staticFastMetricsStub) Evidence(context.Context, domain.EntityRef, domain.Window) (domain.MetricEvidence, error) {
	return s.ev, nil
}
func (s staticFastMetricsStub) FastPrecursors(context.Context) (domain.MetricEvidence, error) {
	return s.ev, nil
}

// TestOverviewEarlyWarningRecentShocksAndFamilyKline verifies:
// 1. After a GPT meltdown recovers 5m ago (18:01 -> viewed at 18:06), GET /api/overview returns it in recent_shocks,
//    deduplicating child provider shocks in the same 15m window and excluding 28h quiet-retired zombies.
// 2. family_health and early_warning status fields follow the exact shared API contract.
// 3. classifyPrevalence never demotes family, pool-exhausted, confirmed, or high-volume supply faults to "isolated".
// 4. GET /api/kline?family=GPT returns real aggregated candles across all GPT models.
func TestOverviewEarlyWarningRecentShocksAndFamilyKline(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now().UTC().Truncate(time.Minute)
	sourceID := "cchp-prod"
	histBase10s := []int64{0, 0, 0, 0, 0, 20, 80, 0, 0, 0}  // ~9.7s
	histSpike35s := []int64{0, 0, 0, 0, 0, 0, 20, 74, 6, 0} // 35.0s

	if err := st.SaveSupplySnapshot(ctx, domain.SupplySnapshot{
		SourceID:    sourceID,
		CollectedAt: now,
		Providers: []domain.SupplyProvider{
			{ProviderRef: "prov-cm", ProviderName: "聪明API", ProviderEnabled: true},
			{ProviderRef: "prov-routex", ProviderName: "routex", ProviderEnabled: true},
			{ProviderRef: "prov-anth", ProviderName: "Anthropic Direct", ProviderEnabled: true},
		},
		Keys: []domain.SupplyKeyState{
			{ProviderRef: "prov-cm", ProviderName: "聪明API", ProviderEnabled: true, KeyRef: "k-cm", KeyName: "cm-01", Status: "active"},
			{ProviderRef: "prov-routex", ProviderName: "routex", ProviderEnabled: true, KeyRef: "k-rx", KeyName: "rx-01", Status: "active"},
			{ProviderRef: "prov-anth", ProviderName: "Anthropic Direct", ProviderEnabled: true, KeyRef: "k-anth", KeyName: "anth-01", Status: "active"},
		},
	}); err != nil {
		t.Fatalf("SaveSupplySnapshot: %v", err)
	}

	// Seed 1m buckets across multiple GPT models (gpt-5.4 + gpt-5.3-codex) covering the meltdown [t-25m..t-6m] and recovery [t-5m..t-1m]
	var buckets []domain.TrafficBucket
	// Meltdown window at t-15m..t-10m
	for m := 15; m >= 10; m-- {
		ts := now.Add(-time.Duration(m) * time.Minute)
		buckets = append(buckets,
			domain.TrafficBucket{
				SourceID: sourceID, BucketAt: ts, Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "all",
				Eligible: 20, Succeeded: 6, Failed: 14, Exhausted: 10, AffectedUsers: 4,
				TTFTHistogram: histSpike35s, LatencyHistogram: histSpike35s,
			},
			domain.TrafficBucket{
				SourceID: sourceID, BucketAt: ts, Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "gpt-5.3-codex", ProviderRef: "all",
				Eligible: 10, Succeeded: 5, Failed: 5, Exhausted: 4, AffectedUsers: 2,
				TTFTHistogram: histSpike35s, LatencyHistogram: histSpike35s,
			},
		)
	}
	// Baseline [t-30m..t-20m] + live recovered 5m [t-5m..t-1m]
	for _, m := range []int{25, 22, 4, 2, 1} {
		ts := now.Add(-time.Duration(m) * time.Minute)
		buckets = append(buckets,
			domain.TrafficBucket{
				SourceID: sourceID, BucketAt: ts, Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "all",
				Eligible: 30, Succeeded: 29, Failed: 1,
				TTFTHistogram: histBase10s, LatencyHistogram: histBase10s,
			},
			domain.TrafficBucket{
				SourceID: sourceID, BucketAt: ts, Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all",
				Eligible: 40, Succeeded: 40, Failed: 0,
				TTFTHistogram: histBase10s, LatencyHistogram: histBase10s,
			},
			domain.TrafficBucket{
				SourceID: sourceID, BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-cm",
				Eligible: 15, Succeeded: 15, Failed: 0,
			},
			domain.TrafficBucket{
				SourceID: sourceID, BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-routex",
				Eligible: 15, Succeeded: 14, Failed: 1,
			},
			domain.TrafficBucket{
				SourceID: sourceID, BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-anth",
				Eligible: 40, Succeeded: 40, Failed: 0,
			},
		)
	}
	if err := st.UpsertTrafficBuckets1m(ctx, buckets); err != nil {
		t.Fatalf("UpsertTrafficBuckets1m: %v", err)
	}

	// Seed phenomena:
	// 1. Recovered GPT family meltdown shock (resolved 5m ago, duration 25m) -> MUST appear in recent_shocks
	// 2. Child provider shock (gpt-5.4 @ 聪明API) resolved 6m ago -> MUST be deduplicated by parent GPT family shock!
	// 3. Stale 28h quiet-retired zombie resolved 5m ago -> MUST be excluded from recent_shocks!
	// 4. Active supply-dominated fault with 1 user & 15 failures -> MUST NOT be classified as "isolated"!
	res5m := now.Add(-5 * time.Minute)
	res6m := now.Add(-6 * time.Minute)
	for _, p := range []domain.Phenomenon{
		{
			ID: "ph_gpt_meltdown", Fingerprint: "fp_gpt_fam", EpisodeID: "ep_gpt_fam", SourceID: sourceID,
			EntityKind: "family", EntityRef: "GPT", EntityDisplay: "GPT 全系", Family: "GPT",
			Lifecycle: domain.LifecycleResolved, Cause: domain.CauseFamilyOutage, Confidence: domain.ConfidenceConfirmed,
			HotScore: 88, EligibleRequests: 150, FailedRequests: 95, FailureRatio: 0.633, AffectedUsers: 6, P95TTFTMs: 35000,
			Headline: "[家族波动 · 穿透 6 人] GPT 全系 · 模型家族大面积波动（失败率 63.3%）",
			PublicDraft: "【服务状态同步】监测到 GPT 系列模型当前出现较大范围上游响应波动，我们正在紧急扩容与切换可用线路。",
			ResolutionKind: "recovered",
			OpenedAt:       now.Add(-30 * time.Minute), UpdatedAt: res5m, ResolvedAt: &res5m,
		},
		{
			ID: "ph_gpt_child_cm", Fingerprint: "fp_gpt_cm", EpisodeID: "ep_gpt_cm", SourceID: sourceID,
			EntityKind: "provider", EntityRef: "prov-cm", EntityDisplay: "gpt-5.4 @ 聪明API",
			ModelRef: "gpt-5.4", ProviderRef: "prov-cm", Family: "GPT",
			Lifecycle: domain.LifecycleResolved, Cause: domain.CauseProviderOutage, Confidence: domain.ConfidenceSuspected,
			HotScore: 70, EligibleRequests: 40, FailedRequests: 32, FailureRatio: 0.80, AffectedUsers: 3,
			Headline: "[穿透 3 人] gpt-5.4 @ 聪明API · 疑似：单供应商上游故障",
			ResolutionKind: "recovered",
			OpenedAt:       now.Add(-28 * time.Minute), UpdatedAt: res6m, ResolvedAt: &res6m,
		},
		{
			ID: "ph_zombie_retired", Fingerprint: "fp_zomb", EpisodeID: "ep_zomb", SourceID: sourceID,
			EntityKind: "provider", EntityRef: "prov-old", EntityDisplay: "glm-5 @ old",
			ModelRef: "glm-5", ProviderRef: "prov-old", Family: "GLM",
			Lifecycle: domain.LifecycleResolved, Cause: domain.CauseProviderOutage, Confidence: domain.ConfidenceSuspected,
			HotScore: 60, EligibleRequests: 20, FailedRequests: 12, FailureRatio: 0.60,
			ResolutionKind: "quiet_retired",
			OpenedAt:       now.Add(-28 * time.Hour), UpdatedAt: res5m, ResolvedAt: &res5m,
		},
		{
			ID: "ph_active_supply_1u", Fingerprint: "fp_sup_1u", EpisodeID: "ep_sup_1u", SourceID: sourceID,
			EntityKind: "provider", EntityRef: "prov-routex", EntityDisplay: "gpt-5.4 @ routex",
			ModelRef: "gpt-5.4", ProviderRef: "prov-routex", Family: "GPT",
			Lifecycle: domain.LifecycleEmerging, Cause: domain.CauseAuthFailure, Confidence: domain.ConfidenceSuspected,
			HotScore: 55, EligibleRequests: 20, FailedRequests: 15, FailureRatio: 0.75, AffectedUsers: 1,
			OpenedAt: now.Add(-3 * time.Minute), UpdatedAt: now,
		},
	} {
		if err := st.UpsertPhenomenon(ctx, p); err != nil {
			t.Fatalf("UpsertPhenomenon %s: %v", p.ID, err)
		}
	}

	// Seed a sent Telegram outbox item so early_warning.last_push_at / last_push_status populate
	pushTS := now.Add(-5 * time.Minute)
	if err := st.EnqueueOutbox(ctx, ports.OutboxItem{
		ID: "ep_gpt_fam_telegram_3", EpisodeID: "ep_gpt_fam", Channel: "telegram",
		Sequence: 3, Status: "sent", PayloadJSON: `{}`, NextAttempt: pushTS, CreatedAt: pushTS,
	}); err != nil {
		t.Fatalf("EnqueueOutbox: %v", err)
	}

	cfg := config.Default()
	cfg.Auth.Mode = "none"
	cfg.Notify.Telegram = config.TelegramConfig{Enabled: true, BotToken: "tok", ChatID: "-1001"}

	// Create runner with fast metrics stub and run a single fast-precursor refresh via RunOnce on a stub
	metStub := staticFastMetricsStub{ev: domain.MetricEvidence{Available: true, ExhaustedBurst2m: 2, CooldownBurst3m: 1}}
	runner := collector.NewRunner(cfg, &minimalGatewayStub{id: sourceID}, metStub, nil, st, nil, nil, nil)
	runner.RunOnce(ctx, now)

	srv := New(cfg, st, runner, nil, nil, sourceID)
	h := srv.Handler(nil)

	// 1. Check GET /api/overview
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/overview", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/overview status=%d body=%s", rec.Code, rec.Body.String())
	}
	var ov struct {
		FamilyHealth []domain.FamilyHealthRow  `json:"family_health"`
		RecentShocks []domain.RecentShock      `json:"recent_shocks"`
		EarlyWarning domain.EarlyWarningStatus `json:"early_warning"`
		RankedIssues []domain.Phenomenon       `json:"ranked_issues"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatalf("decode overview: %v", err)
	}

	if len(ov.FamilyHealth) < 2 {
		t.Fatalf("expected >= 2 families (GPT, Claude) in family_health, got %+v", ov.FamilyHealth)
	}
	if len(ov.RecentShocks) != 1 || ov.RecentShocks[0].ID != "ph_gpt_meltdown" {
		t.Fatalf("expected only ph_gpt_meltdown in recent_shocks (child deduped, zombie excluded), got %+v", ov.RecentShocks)
	}
	sh := ov.RecentShocks[0]
	if sh.Severity != "critical" || sh.Family != "GPT" || sh.ResolutionKind != "recovered" || sh.DurationSeconds != 1500 || sh.P95TTFTMs != 35000 {
		t.Fatalf("unexpected recent_shock payload: %+v", sh)
	}

	if !ov.EarlyWarning.TelegramEnabled || !ov.EarlyWarning.FastMetricsAvailable ||
		ov.EarlyWarning.ExhaustedBurst2m != 2 || ov.EarlyWarning.CooldownBurst3m != 1 ||
		ov.EarlyWarning.RecentShocksCount != 1 || ov.EarlyWarning.LastPushAt == nil || ov.EarlyWarning.LastPushStatus != "sent" {
		t.Fatalf("unexpected early_warning status: %+v", ov.EarlyWarning)
	}

	// Verify 1-user structural supply fault with high failure is "localized" (NOT "isolated", NOT "widespread")
	if lvl, _, _ := classifyPrevalence(domain.Phenomenon{
		EntityKind: "provider", Cause: domain.CauseAuthFailure,
		AffectedUsers: 1, FailedRequests: 15, FailureRatio: 0.75,
	}); lvl != "localized" {
		t.Fatalf("1-user structural supply fault with 15 failures (75%%) must be localized, got %q", lvl)
	}
	// Verify 1-user CausePoolExhausted (e.g. gpt-6.1-terra 20002) is "localized", NEVER inflated to "widespread",
	// whereas multi-user (>=5) CausePoolExhausted / CauseFamilyOutage IS "widespread".
	if lvl, _, _ := classifyPrevalence(domain.Phenomenon{EntityKind: "family", Cause: domain.CauseFamilyOutage, AffectedUsers: 1, FailedRequests: 20, FailureRatio: 0.80}); lvl != "localized" {
		t.Fatalf("expected 1-user CauseFamilyOutage -> localized, got %q", lvl)
	}
	if lvl, _, _ := classifyPrevalence(domain.Phenomenon{EntityKind: "family", Cause: domain.CauseFamilyOutage, AffectedUsers: 5, FailedRequests: 20, FailureRatio: 0.80}); lvl != "widespread" {
		t.Fatalf("expected 5-user CauseFamilyOutage -> widespread, got %q", lvl)
	}
	if lvl, _, _ := classifyPrevalence(domain.Phenomenon{EntityKind: "model", Cause: domain.CausePoolExhausted, AffectedUsers: 1, FailedRequests: 148, FailureRatio: 1.0}); lvl != "localized" {
		t.Fatalf("expected 1-user CausePoolExhausted -> localized (never widespread), got %q", lvl)
	}
	if lvl, _, _ := classifyPrevalence(domain.Phenomenon{EntityKind: "model", Cause: domain.CausePoolExhausted, AffectedUsers: 5, FailedRequests: 40, FailureRatio: 0.80}); lvl != "widespread" {
		t.Fatalf("expected 5-user CausePoolExhausted -> widespread, got %q", lvl)
	}
	if lvl, _, _ := classifyPrevalence(domain.Phenomenon{EntityKind: "family", Cause: domain.CauseFamilyPrecursor, AffectedUsers: 1}); lvl == "isolated" {
		t.Fatalf("CauseFamilyPrecursor must never be isolated, got %q", lvl)
	}

	// 2. Check GET /api/kline?family=gpt&range=1h&metric=failure (case-insensitive family filter!)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?family=gpt&range=1h&metric=failure", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/kline?family=gpt status=%d body=%s", rec.Code, rec.Body.String())
	}
	var kl struct {
		Model   string        `json:"model"`
		Family  string        `json:"family"`
		Candles []klineCandle `json:"candles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &kl); err != nil {
		t.Fatalf("decode family kline: %v", err)
	}
	if kl.Family != "GPT" || kl.Model != "family:GPT" {
		t.Fatalf("expected family=GPT model=family:GPT, got family=%q model=%q", kl.Family, kl.Model)
	}
	if len(kl.Candles) < 2 {
		t.Fatalf("expected >= 2 real candles for GPT family meltdown + recovery, got %d", len(kl.Candles))
	}
	var sawMeltdownSpike bool
	for _, c := range kl.Candles {
		// At meltdown minutes, gpt-5.4 (20 req, 14 fail) + gpt-5.3-codex (10 req, 5 fail) = 30 req, 19 fail (~63.3%)
		if c.High >= 0.60 && c.Failed >= 19 {
			sawMeltdownSpike = true
		}
	}
	if !sawMeltdownSpike {
		t.Fatalf("expected GPT family kline to aggregate gpt-5.4 + gpt-5.3-codex meltdown spike, got %+v", kl.Candles)
	}
	if strings.Contains(rec.Body.String(), "claude-sonnet-4-6") {
		t.Fatalf("GPT family kline must exclude non-GPT models")
	}

	// 3. Check RPM across /api/overview and /api/kline?metric=rpm (15m 1m-buckets + 24h)
	var ovRPM struct {
		BusinessHealth struct {
			RPM5m       float64 `json:"rpm_5m"`
			RPMBaseline float64 `json:"rpm_baseline"`
			RPMPeak5m   float64 `json:"rpm_peak_5m"`
			Sparklines  struct {
				RPM []float64 `json:"rpm"`
			} `json:"sparklines"`
			ModelHealthGrid []struct {
				ModelRef string  `json:"model_ref"`
				RPM      float64 `json:"rpm"`
			} `json:"model_health_grid"`
			ProviderHealthGrid []struct {
				ProviderRef string  `json:"provider_ref"`
				RPM         float64 `json:"rpm"`
			} `json:"provider_health_grid"`
		} `json:"business_health"`
		FamilyHealth []domain.FamilyHealthRow `json:"family_health"`
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/overview", nil))
	if err := json.Unmarshal(rec.Body.Bytes(), &ovRPM); err != nil {
		t.Fatalf("decode overview rpm: %v", err)
	}
	if ovRPM.BusinessHealth.RPM5m <= 0 || ovRPM.BusinessHealth.RPMPeak5m < ovRPM.BusinessHealth.RPM5m {
		t.Fatalf("expected positive rpm_5m and rpm_peak_5m >= rpm_5m, got %+v", ovRPM.BusinessHealth)
	}
	if len(ovRPM.BusinessHealth.Sparklines.RPM) == 0 {
		t.Fatalf("expected non-empty sparklines.rpm")
	}
	if len(ovRPM.BusinessHealth.ModelHealthGrid) == 0 || ovRPM.BusinessHealth.ModelHealthGrid[0].RPM <= 0 {
		t.Fatalf("expected positive model_health_grid[].rpm, got %+v", ovRPM.BusinessHealth.ModelHealthGrid)
	}
	if len(ovRPM.BusinessHealth.ProviderHealthGrid) == 0 || ovRPM.BusinessHealth.ProviderHealthGrid[0].RPM <= 0 {
		t.Fatalf("expected positive provider_health_grid[].rpm, got %+v", ovRPM.BusinessHealth.ProviderHealthGrid)
	}
	if len(ovRPM.FamilyHealth) == 0 || ovRPM.FamilyHealth[0].RPM5m <= 0 {
		t.Fatalf("expected positive family_health[].rpm_5m, got %+v", ovRPM.FamilyHealth)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/kline?range=15m&metric=rpm", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/kline?range=15m&metric=rpm status=%d body=%s", rec.Code, rec.Body.String())
	}
	var klRPM struct {
		Metric   string        `json:"metric"`
		Baseline float64       `json:"baseline"`
		Candles  []klineCandle `json:"candles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &klRPM); err != nil {
		t.Fatalf("decode rpm kline: %v", err)
	}
	if klRPM.Metric != "rpm" || len(klRPM.Candles) == 0 || klRPM.Baseline <= 0 {
		t.Fatalf("unexpected /api/kline?metric=rpm payload: %+v", klRPM)
	}
	for _, c := range klRPM.Candles {
		if c.RPM <= 0 || c.Close <= 0 {
			t.Fatalf("expected positive candle.RPM and candle.Close in rpm mode: %+v", c)
		}
	}
}

func TestBuildBusinessHealthRPMBoundaryNormalization(t *testing.T) {
	// At an exact minute boundary, [now-5m, now] includes 6 distinct 1m buckets (t-5m..t).
	// Flat 100 req/min traffic must report rpm_5m == 100.0 (never inflated to 120.0 > rpm_peak_5m).
	now := time.Date(2026, 12, 15, 17, 4, 0, 0, time.UTC)
	now5mCut := now.Add(-5 * time.Minute)
	var buckets []domain.TrafficBucket
	for m := 15; m >= 0; m-- {
		buckets = append(buckets, domain.TrafficBucket{
			BucketAt:  now.Add(-time.Duration(m) * time.Minute),
			ModelRef:  "gpt-5.2",
			Eligible:  100,
			Succeeded: 100,
		})
	}
	bh := buildBusinessHealth(buckets, nil, nil, now5mCut)
	if bh.RPM5m != 100.0 {
		t.Fatalf("expected flat 100 req/min across 6 boundary buckets -> rpm_5m=100.0, got %.1f", bh.RPM5m)
	}
	if bh.RPMPeak5m != 100.0 {
		t.Fatalf("expected rpm_peak_5m=100.0, got %.1f", bh.RPMPeak5m)
	}
	if bh.RPMBaseline != 100.0 {
		t.Fatalf("expected rpm_baseline=100.0 across 10 observed baseline mins, got %.1f", bh.RPMBaseline)
	}
	if len(bh.ModelHealthGrid) != 1 || bh.ModelHealthGrid[0].RPM != 100.0 {
		t.Fatalf("expected model rpm=100.0, got %+v", bh.ModelHealthGrid)
	}
}

func TestOrthogonalPrevalenceImpactTierAndReadTimeDedup(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute)
	active := []domain.Phenomenon{
		// 1. 1-user gpt-6.1-terra 20002 -> localized (penetrating), NEVER widespread
		{
			ID: "ph_terra_1u", EntityKind: "model", EntityRef: "gpt-6.1-terra", ModelRef: "gpt-6.1-terra",
			Lifecycle: domain.LifecycleDegraded, Cause: domain.CausePoolExhausted, Confidence: domain.ConfidenceConfirmed,
			ConfirmedFact: true, HotScore: 52, EligibleRequests: 148, FailedRequests: 148, FailureRatio: 1.0,
			AffectedUsers: 1, UserVisibleAffectedUsers: 1, ActiveUsers5m: 1, HasExactImpact: true,
			UpdatedAt: now,
		},
		// 2. 6-user real outage -> widespread (penetrating), must outrank 1-user 20002
		{
			ID: "ph_multi_6u", EntityKind: "provider", EntityRef: "prov-a", ModelRef: "gpt-6.3-astra", ProviderRef: "prov-a",
			Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseProviderOutage, Confidence: domain.ConfidenceSuspected,
			HotScore: 80, EligibleRequests: 100, FailedRequests: 60, FailureRatio: 0.60,
			AffectedUsers: 6, UserVisibleAffectedUsers: 6, ActiveUsers5m: 12, HasExactImpact: true,
			UpdatedAt: now,
		},
		// 3. 3-user incident dominated 95% by 1 user -> localized (NOT frequent)
		{
			ID: "ph_dom_user", EntityKind: "provider", EntityRef: "prov-dom", ModelRef: "gemini-4-neon", ProviderRef: "prov-dom",
			Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseProviderOutage, Confidence: domain.ConfidenceSuspected,
			HotScore: 45, EligibleRequests: 100, FailedRequests: 40, FailureRatio: 0.40,
			AffectedUsers: 3, UserVisibleAffectedUsers: 3, DominantUserShare: 0.95, HasExactImpact: true,
			UpdatedAt: now,
		},
		// 4 & 5. Two legacy duplicate active phenomena on same (deepseek, Minimax), 100% failover rescued
		{
			ID: "ph_mm_dup_old", EntityKind: "provider", EntityRef: "prov-minimax", ModelRef: "deepseek-v4.1-flash-1214", ProviderRef: "prov-minimax",
			Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseProviderOutage, Confidence: domain.ConfidenceSuspected,
			HotScore: 30, SupplyRisk: 85, FailoverRescue: true, RescuedRatio: 1.0,
			EligibleRequests: 16, FailedRequests: 16, FailureRatio: 1.0,
			AffectedUsers: 0, UserVisibleAffectedUsers: 0, AttemptAffectedUsers: 1, HasExactImpact: true,
			UpdatedAt: now.Add(-3 * time.Hour),
		},
		{
			ID: "ph_mm_primary", EntityKind: "provider", EntityRef: "prov-minimax", ModelRef: "deepseek-v4.1-flash-1214", ProviderRef: "prov-minimax",
			Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseQuotaConfirmed, Confidence: domain.ConfidenceConfirmed,
			ConfirmedFact: true, HotScore: 35, SupplyRisk: 95, FailoverRescue: true, RescuedRatio: 1.0,
			EligibleRequests: 20, FailedRequests: 20, FailureRatio: 1.0,
			AffectedUsers: 0, UserVisibleAffectedUsers: 0, AttemptAffectedUsers: 1, HasExactImpact: true,
			UpdatedAt: now,
		},
	}

	ranked := buildRankedIssues(active)
	if len(ranked) != 4 {
		t.Fatalf("expected read-time entity dedup to collapse 5 rows -> 4 unique rows, got %d: %+v", len(ranked), ranked)
	}
	if ranked[0].ID != "ph_multi_6u" || ranked[0].PrevalenceLevel != "widespread" || ranked[0].ImpactTier != "penetrating" {
		t.Fatalf("expected 6-user outage first as widespread/penetrating, got %+v", ranked[0])
	}
	byID := make(map[string]domain.Phenomenon, len(ranked))
	for _, r := range ranked {
		byID[r.ID] = r
	}
	if terra := byID["ph_terra_1u"]; terra.PrevalenceLevel != "localized" || terra.ImpactTier != "penetrating" {
		t.Fatalf("expected 1-user gpt-6.1-terra 20002 -> localized/penetrating, got %+v", terra)
	}
	if dom := byID["ph_dom_user"]; dom.PrevalenceLevel != "localized" {
		t.Fatalf("expected 95%% single-user dominated 3-user issue -> localized (not frequent), got %+v", dom)
	}
	if ranked[len(ranked)-1].ID != "ph_mm_primary" || ranked[len(ranked)-1].PrevalenceLevel != "rescued" || ranked[len(ranked)-1].ImpactTier != "rescued" {
		t.Fatalf("expected consolidated Minimax rescued issue last as rescued/rescued, got %+v", ranked[len(ranked)-1])
	}
	if _, hasDup := byID["ph_mm_dup_old"]; hasDup {
		t.Fatalf("legacy duplicate ph_mm_dup_old must be deduplicated out of ranked_issues")
	}

	// Verify superseded phenomena are excluded from recent_shocks
	resAt := now.Add(-2 * time.Minute)
	shocks := buildRecentShocks([]domain.Phenomenon{
		{
			ID: "ph_sup", EntityKind: "provider", EntityRef: "prov-minimax", ModelRef: "deepseek-v4.1-flash-1214",
			Lifecycle: domain.LifecycleResolved, ResolutionKind: "superseded",
			Cause: domain.CauseProviderOutage, FailedRequests: 20, FailureRatio: 1.0,
			OpenedAt: now.Add(-30 * time.Minute), ResolvedAt: &resAt,
		},
	}, now)
	if len(shocks) != 0 {
		t.Fatalf("superseded phenomena must never appear in recent_shocks, got %+v", shocks)
	}
}
