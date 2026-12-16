package demo

import (
	"context"
	"strings"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
)

var (
	_ ports.GatewayAdapter                  = (*Adapter)(nil)
	_ ports.SessionSampleAdapter            = (*Adapter)(nil)
	_ ports.P0InsightsAdapter               = (*Adapter)(nil)
	_ ports.OpportunityAdapter              = (*Adapter)(nil)
	_ ports.RequestWaterfallAdapter         = (*Adapter)(nil)
	_ ports.OpportunitySessionSampleAdapter = (*Adapter)(nil)
	_ ports.StageTimingsAdapter             = (*Adapter)(nil)
	_ ports.Impact5mAdapter                 = (*Adapter)(nil)
)

// Adapter generates deterministic, realistic multi-scenario gateway telemetry so
// operators can preview every GatePulse radar & /status capability with zero setup.
//
// Live synthetic scenarios included simultaneously:
// 1. glm-5 @ zhipu-coding-plan: sudden 5xx/429 cliff hitting 14 distinct users across 4 orgs,
//    while peer pay-as-you-go providers remain healthy -> triggers suspected_subscription_exhaustion.
// 2. claude-sonnet-4-6 @ anthropic-pool-a: upstream_balance_paused_at + 65% attempt faults,
//    BUT 91% failover-rescued onto anthropic-pool-b -> users stay green, surfaced in Supply Risk.
// 3. gpt-5.2 @ openai-direct: single broken user script (U01) failing 45/48 times -> single_user_loop
//    (demoted on radar, visible on Top User Errors, /status stays operational).
// 4. deepseek-v4 @ deepseek-official: completely healthy baseline with minor local user credit5h limits.
type Adapter struct {
	id string
}

func New(id string) *Adapter {
	if id == "" {
		id = "demo-cchp"
	}
	return &Adapter{id: id}
}

func (a *Adapter) ID() string { return a.id }

func (a *Adapter) Capabilities(context.Context) (ports.Capabilities, error) {
	return ports.Capabilities{
		RequestHealth:     true,
		AttemptHealth:     true,
		DistinctUsers:     true,
		ProviderKeyHealth: true,
		SupplierCost:      true,
		LocalQuota:        true,
		PublishedBalance:  true,
		Suppressions:      true,
	}, nil
}

func (a *Adapter) Traffic(_ context.Context, w domain.Window) ([]domain.TrafficBucket, error) {
	now := time.Now().UTC().Truncate(time.Minute)
	var out []domain.TrafficBucket

	for ts := w.From.UTC().Truncate(time.Minute); ts.Before(w.To.UTC()); ts = ts.Add(time.Minute) {
		ageMin := int(now.Sub(ts).Minutes())
		// GLM cliff started 12 minutes ago (before that, base failure rate was ~2%)
		glmInCliff := ageMin <= 12

		// --- Scenario 1: GLM-5 (multi-user penetration cliff on Coding Plan, 2 peers healthy) ---
		glmPlanElig := int64(36)
		glmPlanFail := int64(1)
		glmPlanUsers := int64(1)
		glmPlan5xx := int64(0)
		glmPlan429 := int64(1)
		glmSupCost := domain.Units("48000000000") // 4.8 credits/min
		if glmInCliff {
			glmPlanFail = 33
			glmPlanUsers = 14
			glmPlan5xx = 12
			glmPlan429 = 21
		}
		glmPeer1Elig, glmPeer1Fail := int64(14), int64(0)
		glmPeer2Elig, glmPeer2Fail := int64(12), int64(1)

		glmReqElig := glmPlanElig + glmPeer1Elig + glmPeer2Elig
		glmReqFail := glmPlanFail + glmPeer1Fail + glmPeer2Fail
		out = append(out,
			domain.TrafficBucket{
				SourceID: a.id, BucketAt: ts, Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "glm-5", ProviderRef: "all",
				Eligible: glmReqElig, Succeeded: glmReqElig - glmReqFail, Failed: glmReqFail,
				AffectedUsers: glmPlanUsers, AffectedOrgs: 4, LargestUserFailures: 4,
				Upstream5xx: glmPlan5xx, UpstreamLimited: glmPlan429, Exhausted: glmPlanFail,
				InputTokens: 920000, OutputTokens: 185000,
				ClientCostUnits:        domain.Units("62000000000"),
				CacheReadTokens:        540000,
				CacheWriteTokens:       120000,
				CacheTheoreticalTokens: 780000,
				TPSMilliSum:            42000 * (glmReqElig - glmReqFail),
				TPSCount:               glmReqElig - glmReqFail,
				TTFTHistogram:          []int64{0, 2, 10, 22, 18, 6, 4, 0, 0, 0},
				LatencyHistogram:       []int64{0, 0, 4, 18, 22, 14, 4, 0, 0, 0},
			},
			domain.TrafficBucket{
				SourceID: a.id, BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "glm-5", ProviderRef: "prov-zhipu-coding",
				Eligible: glmPlanElig, Succeeded: glmPlanElig - glmPlanFail, Failed: glmPlanFail,
				AffectedUsers: glmPlanUsers, AffectedOrgs: 4, LargestUserFailures: 4,
				Upstream5xx: glmPlan5xx, UpstreamLimited: glmPlan429,
				AttemptFaultRequests: glmPlanFail, Rescued: 2, Exhausted: max0(glmPlanFail - 2),
				SupplierCostUnits:       glmSupCost,
				FailedSupplierCostUnits: domain.Units(ternaryStr(glmInCliff, "16000000000", "500000000")),
				LatencyHistogram:        []int64{0, 0, 4, 14, 12, 6, 0, 0, 0, 0},
			},
			domain.TrafficBucket{
				SourceID: a.id, BucketAt: ts, Grain: domain.GrainAttemptModelKey,
				OrgRef: "all", ModelRef: "glm-5", ProviderRef: "prov-zhipu-coding", KeyRef: "key-zhipu-sub-01",
				Eligible: glmPlanElig, Succeeded: glmPlanElig - glmPlanFail, Failed: glmPlanFail,
				AffectedUsers: glmPlanUsers, AffectedOrgs: 4, LargestUserFailures: 4,
				Upstream5xx: glmPlan5xx, UpstreamLimited: glmPlan429,
				SupplierCostUnits: glmSupCost,
			},
			// Sibling model on same coding plan suffering simultaneously during cliff
			domain.TrafficBucket{
				SourceID: a.id, BucketAt: ts, Grain: domain.GrainAttemptModelKey,
				OrgRef: "all", ModelRef: "glm-4.7-air", ProviderRef: "prov-zhipu-coding", KeyRef: "key-zhipu-sub-01",
				Eligible: 12, Succeeded: ternary(glmInCliff, 2, 12), Failed: ternary(glmInCliff, 10, 0),
				AffectedUsers: ternary(glmInCliff, 5, 0), AffectedOrgs: 2,
				Upstream5xx: ternary(glmInCliff, 4, 0), UpstreamLimited: ternary(glmInCliff, 6, 0),
				SupplierCostUnits: domain.Units("12000000000"),
			},
			// Healthy peer providers serving glm-5 (pay-as-you-go)
			domain.TrafficBucket{
				SourceID: a.id, BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "glm-5", ProviderRef: "prov-zhipu-payg-a",
				Eligible: glmPeer1Elig, Succeeded: glmPeer1Elig - glmPeer1Fail, Failed: glmPeer1Fail,
				SupplierCostUnits: domain.Units("19000000000"),
			},
			domain.TrafficBucket{
				SourceID: a.id, BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "glm-5", ProviderRef: "prov-zhipu-payg-b",
				Eligible: glmPeer2Elig, Succeeded: glmPeer2Elig - glmPeer2Fail, Failed: glmPeer2Fail,
				SupplierCostUnits: domain.Units("15000000000"),
			},
		)

		// --- Scenario 2: Claude Sonnet (pool-a failing 68%, rescued 91% by pool-b -> user UX healthy, cache drop in last 10m) ---
		claudeCacheRead := int64(2050000)
		if ageMin <= 10 {
			claudeCacheRead = 1025000 // 82% -> 41% cache hit drop during failover shift
		}
		out = append(out,
			domain.TrafficBucket{
				SourceID: a.id, BucketAt: ts, Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "all",
				Eligible: 110, Succeeded: 108, Failed: 2,
				AffectedUsers: 2, AffectedOrgs: 1, LargestUserFailures: 1,
				Interrupted: 1,
				AttemptFaultRequests: 24, Rescued: 22, Exhausted: 2,
				InputTokens: 2800000, OutputTokens: 420000,
				ClientCostUnits:        domain.Units("185000000000"),
				CacheReadTokens:        claudeCacheRead,
				CacheWriteTokens:       450000,
				CacheTheoreticalTokens: 2500000,
				TPSMilliSum:            48500 * 108,
				TPSCount:               108,
				TTFTHistogram:          []int64{0, 5, 18, 52, 26, 7, 2, 0, 0, 0},
				LatencyHistogram:       []int64{0, 2, 12, 40, 38, 14, 4, 0, 0, 0},
			},
			domain.TrafficBucket{
				SourceID: a.id, BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-anthropic-pool-a",
				Eligible: 36, Succeeded: 12, Failed: 24,
				AffectedUsers: 9, AffectedOrgs: 3, LargestUserFailures: 4,
				PaymentFailed: 8, UpstreamLimited: 16,
				AttemptFaultRequests: 24, Rescued: 22,
				SupplierCostUnits:       domain.Units("65000000000"),
				FailedSupplierCostUnits: domain.Units("18000000000"),
				LatencyHistogram:        []int64{0, 0, 6, 14, 10, 6, 0, 0, 0, 0},
			},
			domain.TrafficBucket{
				SourceID: a.id, BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-anthropic-pool-b",
				Eligible: 98, Succeeded: 96, Failed: 2,
				SupplierCostUnits: domain.Units("120000000000"),
			},
		)

		// --- Scenario 3: GPT-5.2 (single broken user script causing 45/46 failures -> single_user_loop) ---
		out = append(out,
			domain.TrafficBucket{
				SourceID: a.id, BucketAt: ts, Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "gpt-5.2", ProviderRef: "all",
				Eligible: 90, Succeeded: 44, Failed: 46,
				AffectedUsers: 1, AffectedOrgs: 1, LargestUserFailures: 45,
				LocalCallerLimited: 45, Upstream5xx: 1,
				InputTokens: 1100000, OutputTokens: 210000,
				ClientCostUnits: domain.Units("94000000000"),
				TTFTHistogram:   []int64{0, 12, 34, 30, 10, 4, 0, 0, 0, 0},
			},
			domain.TrafficBucket{
				SourceID: a.id, BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-5.2", ProviderRef: "prov-openai-direct",
				Eligible: 45, Succeeded: 44, Failed: 1,
				SupplierCostUnits: domain.Units("88000000000"),
			},
		)

		// --- Scenario 4: DeepSeek V4 (healthy baseline) ---
		out = append(out,
			domain.TrafficBucket{
				SourceID: a.id, BucketAt: ts, Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "deepseek-v4", ProviderRef: "all",
				Eligible: 85, Succeeded: 84, Failed: 1,
				AffectedUsers: 1, AffectedOrgs: 1, LargestUserFailures: 1,
				LocalCallerLimited: 1,
				InputTokens: 1600000, OutputTokens: 390000,
				ClientCostUnits:        domain.Units("24000000000"),
				CacheReadTokens:        1180000,
				CacheWriteTokens:       160000,
				CacheTheoreticalTokens: 1400000,
				TPSMilliSum:            52000 * 84,
				TPSCount:               84,
				TTFTHistogram:          []int64{4, 22, 38, 16, 4, 1, 0, 0, 0, 0},
				LatencyHistogram:       []int64{0, 10, 32, 28, 12, 3, 0, 0, 0, 0},
			},
			domain.TrafficBucket{
				SourceID: a.id, BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "deepseek-v4", ProviderRef: "prov-deepseek-official",
				Eligible: 85, Succeeded: 84, Failed: 1,
				SupplierCostUnits: domain.Units("21000000000"),
			},
		)
	}
	return out, nil
}

func (a *Adapter) Impact5m(_ context.Context, _ domain.Window) ([]domain.Impact5mRow, error) {
	return []domain.Impact5mRow{
		{
			Scope: "platform", ActiveUsers: 42, ActiveOrgs: 9,
			TouchedUsers: 17, UnrescuedUsers: 16, UnrescuedOrgs: 5,
			LargestUserFailures: 20, TotalFailures: 180,
		},
		{
			Scope: "family", Family: "GLM", ActiveUsers: 22, ActiveOrgs: 5,
			TouchedUsers: 14, UnrescuedUsers: 14, UnrescuedOrgs: 4,
			LargestUserFailures: 20, TotalFailures: 165,
		},
		{
			Scope: "family", Family: "Claude", ActiveUsers: 18, ActiveOrgs: 4,
			TouchedUsers: 2, UnrescuedUsers: 2, UnrescuedOrgs: 1,
			LargestUserFailures: 5, TotalFailures: 10,
		},
		{
			Scope: "family", Family: "GPT", ActiveUsers: 12, ActiveOrgs: 3,
			TouchedUsers: 1, UnrescuedUsers: 0, UnrescuedOrgs: 0,
			LargestUserFailures: 0, TotalFailures: 0,
		},
		{
			Scope: "family", Family: "DeepSeek", ActiveUsers: 10, ActiveOrgs: 3,
			TouchedUsers: 1, UnrescuedUsers: 0, UnrescuedOrgs: 0,
		},
		{
			Scope: "request_model", Family: "GLM", ModelRef: "glm-5",
			ActiveUsers: 22, ActiveOrgs: 5,
			TouchedUsers: 14, UnrescuedUsers: 14, UnrescuedOrgs: 4,
			LargestUserFailures: 20, TotalFailures: 165,
		},
		{
			Scope: "request_model", Family: "Claude", ModelRef: "claude-sonnet-4-6",
			ActiveUsers: 18, ActiveOrgs: 4,
			TouchedUsers: 2, UnrescuedUsers: 2, UnrescuedOrgs: 1,
			LargestUserFailures: 5, TotalFailures: 10,
		},
		{
			Scope: "request_model", Family: "GPT", ModelRef: "gpt-5.2",
			ActiveUsers: 12, ActiveOrgs: 3,
			TouchedUsers: 1, UnrescuedUsers: 1, UnrescuedOrgs: 1,
			LargestUserFailures: 225, TotalFailures: 230,
		},
		{
			Scope: "request_model", Family: "DeepSeek", ModelRef: "deepseek-v4",
			ActiveUsers: 10, ActiveOrgs: 3,
			TouchedUsers: 1, UnrescuedUsers: 1, UnrescuedOrgs: 1,
			LargestUserFailures: 5, TotalFailures: 5,
		},
		{
			Scope: "attempt_model_provider", ModelRef: "glm-5", ProviderRef: "prov-zhipu-coding",
			ActiveUsers: 16, ActiveOrgs: 4,
			TouchedUsers: 14, UnrescuedUsers: 14, UnrescuedOrgs: 4,
			LargestUserFailures: 20, TotalFailures: 165,
			FaultRequests: 165, RescuedRequests: 10,
		},
		{
			Scope: "attempt_model_provider", ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-anthropic-pool-a",
			ActiveUsers: 12, ActiveOrgs: 3,
			TouchedUsers: 9, UnrescuedUsers: 0, UnrescuedOrgs: 0,
			LargestUserFailures: 20, TotalFailures: 120,
			FaultRequests: 120, RescuedRequests: 110,
		},
	}, nil
}

func (a *Adapter) TopUsers(_ context.Context, w domain.Window) ([]domain.UserErrorEntry, error) {
	resetAt := w.To.UTC().Add(2*time.Hour + 15*time.Minute)
	return []domain.UserErrorEntry{
		{
			BucketAt: w.To.UTC(), Rank: 1, UserRef: "U01", OrgRef: "org_a91f20c4", ModelRef: "gpt-5.2",
			Requests: 230, Failed: 225, FailureRatio: 0.978,
			LocalQuotaCount: 225, QuotaScopeType: "user_key", QuotaMetric: "rpm", QuotaWindowKind: "rolling",
			CostUnits: domain.Units("12000000000"), DominantError: "RATE_LIMIT_LOCAL_QUOTA",
		},
		{
			BucketAt: w.To.UTC(), Rank: 2, UserRef: "U02", OrgRef: "org_b73d11e0", ModelRef: "glm-5",
			Requests: 24, Failed: 22, FailureRatio: 0.917,
			UpstreamQuotaCount: 14, CostUnits: domain.Units("34000000000"), DominantError: "PROVIDER_ERROR",
		},
		{
			BucketAt: w.To.UTC(), Rank: 3, UserRef: "U03", OrgRef: "org_c41e88a2", ModelRef: "claude-sonnet-4-6",
			Requests: 18, Failed: 11, FailureRatio: 0.611,
			BillingRejectedCount: 11, QuotaScopeType: "user", QuotaMetric: "credit5h", QuotaWindowKind: "rolling",
			QuotaResetAt: &resetAt, CostUnits: domain.Units("48000000000"), DominantError: "BILLING_INSUFFICIENT",
		},
	}, nil
}

func (a *Adapter) Supply(_ context.Context) (domain.SupplySnapshot, error) {
	now := time.Now().UTC()
	paused := now.Add(-18 * time.Minute)
	checked := now.Add(-4 * time.Minute)
	exp := now.Add(42 * time.Minute)
	return domain.SupplySnapshot{
		SourceID:    a.id,
		CollectedAt: now,
		Keys: []domain.SupplyKeyState{
			{
				OrgRef: "org_main", ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan",
				ProviderEnabled: true, KeyRef: "key-zhipu-sub-01", KeyName: "zhipu-coding-pro-01",
				Status: "active", Priority: 0, Weight: 100, CostMultiplierPPM: 1_000_000,
				UpstreamType: "unknown", BalanceStatus: "unsupported",
			},
			{
				OrgRef: "org_main", ProviderRef: "prov-zhipu-payg-a", ProviderName: "Zhipu PayG A",
				ProviderEnabled: true, KeyRef: "key-zhipu-payg-a", KeyName: "zhipu-payg-01",
				Status: "active", Priority: 10, Weight: 100, CostMultiplierPPM: 1_000_000,
				UpstreamType: "cchp", BalanceStatus: "ok", BalanceAmount: "412.80", BalanceUnit: "USD",
				BalanceCheckedAt: &checked,
			},
			{
				OrgRef: "org_main", ProviderRef: "prov-anthropic-pool-a", ProviderName: "Anthropic Pool A",
				ProviderEnabled: true, KeyRef: "key-anth-a1", KeyName: "anth-pool-a-01",
				Status: "active", Priority: 0, Weight: 100, CostMultiplierPPM: 1_000_000,
				UpstreamType: "sub2api", UpstreamBalancePausedAt: &paused,
				BalanceStatus: "ok", BalanceAmount: "1.20", BalanceUnit: "USD", BalanceCheckedAt: &checked,
				ActiveSuppressionReason: "balance_exhausted", ActiveSuppressionExpires: &exp,
			},
			{
				OrgRef: "org_main", ProviderRef: "prov-anthropic-pool-b", ProviderName: "Anthropic Pool B",
				ProviderEnabled: true, KeyRef: "key-anth-b1", KeyName: "anth-pool-b-01",
				Status: "active", Priority: 5, Weight: 100, CostMultiplierPPM: 1_000_000,
				UpstreamType: "cchp", BalanceStatus: "ok", BalanceAmount: "1840.50", BalanceUnit: "USD",
				BalanceCheckedAt: &checked,
			},
			{
				OrgRef: "org_main", ProviderRef: "prov-openai-direct", ProviderName: "OpenAI Direct",
				ProviderEnabled: true, KeyRef: "key-oai-01", KeyName: "oai-direct-01",
				Status: "active", Priority: 0, Weight: 100, CostMultiplierPPM: 1_000_000,
				UpstreamType: "unknown", BalanceStatus: "unsupported",
			},
			{
				OrgRef: "org_main", ProviderRef: "prov-deepseek-official", ProviderName: "DeepSeek Official",
				ProviderEnabled: true, KeyRef: "key-ds-01", KeyName: "ds-official-01",
				Status: "active", Priority: 0, Weight: 100, CostMultiplierPPM: 1_000_000,
				UpstreamType: "cchp", BalanceStatus: "ok", BalanceAmount: "620.00", BalanceUnit: "USD",
				BalanceCheckedAt: &checked,
			},
		},
	}, nil
}

func (a *Adapter) ErrorSummary(_ context.Context, _ domain.Window) ([]domain.ErrorSignature, error) {
	return []domain.ErrorSignature{
		{
			ProviderRef: "prov-zhipu-coding", ModelRef: "glm-5",
			Signature: "upstream.rate_limit", HTTPStatus: 429, ErrorKind: "rate_limit", Count: 105,
			Sample: "上游返回 429 限流或周期配额触顶",
		},
		{
			ProviderRef: "prov-zhipu-coding", ModelRef: "glm-5",
			Signature: "upstream.upstream_5xx", HTTPStatus: 500, ErrorKind: "upstream_5xx", Count: 60,
			Sample: "上游服务返回 5xx 错误（高并发过载或隐式订阅额度触发拦截）",
		},
		{
			ProviderRef: "prov-anthropic-pool-a", ModelRef: "claude-sonnet-4-6",
			Signature: "upstream.payment_required", HTTPStatus: 402, ErrorKind: "payment_required", Count: 40,
			Sample: "上游返回 402，要求检查账户余额或订阅计划支付状态",
		},
	}, nil
}

// SampleSessions returns deterministic, realistic anomalous request samples with copyable
// sessionId & request_id scoped to the requested model/provider/time-window for demo preview.
func (a *Adapter) SampleSessions(_ context.Context, w domain.Window, model, provider string, limit int) ([]domain.SessionSample, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 30 {
		limit = 30
	}
	model = strings.TrimSpace(model)
	provider = strings.TrimSpace(provider)

	to := w.To.UTC()
	from := w.From.UTC()
	if to.IsZero() {
		to = time.Now().UTC()
	}
	if from.IsZero() || !to.After(from) {
		from = to.Add(-2 * time.Hour)
	}
	span := to.Sub(from)

	templates := []domain.SessionSample{
		{
			RequestID: "req_01jfd9a8c2e4109a", ClientSessionID: "sess_codex_9f2a1c08_glm5",
			ClientID: "cl_codex", ModelRef: "glm-5", FinalModel: "glm-5",
			ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan",
			Status: "failed", HTTPStatus: 429, ErrorCategory: "UPSTREAM_RATE_LIMIT",
			TTFTMs: 1840, DurationMs: 4210, AttemptCount: 3, ReasoningTokens: 0,
			CacheHitRatioPPM: 612000, CostCredits: "0.18", UserRef: "u_b73d11e0",
		},
		{
			RequestID: "req_01jfd9a4b7d2081c", ClientSessionID: "sess_cc_4b81e2d0_71a9",
			ClientID: "cl_claude_code", ModelRef: "glm-5", FinalModel: "glm-5",
			ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan",
			Status: "failed", HTTPStatus: 500, ErrorCategory: "PROVIDER_ERROR",
			TTFTMs: 3120, DurationMs: 6890, AttemptCount: 3, ReasoningTokens: 420,
			CacheHitRatioPPM: 485000, CostCredits: "0.24", UserRef: "u_c91e4a02",
		},
		{
			RequestID: "req_01jfd99f88a1052d", ClientSessionID: "sess_cursor_77d4a31e",
			ClientID: "cl_cursor", ModelRef: "claude-sonnet-4-6", FinalModel: "claude-haiku-4-5",
			ProviderRef: "prov-anthropic-pool-a", ProviderName: "Anthropic Pool A",
			Status: "succeeded", HTTPStatus: 402, ErrorCategory: "PAYMENT_REQUIRED",
			TTFTMs: 4650, DurationMs: 11240, AttemptCount: 2, ReasoningTokens: 1280,
			CacheHitRatioPPM: 410000, CostCredits: "0.62", UserRef: "u_a41e88a2",
		},
		{
			RequestID: "req_01jfd99b21f0940b", ClientSessionID: "sess_codex_2a8c55f1_glm5",
			ClientID: "cl_codex", ModelRef: "glm-5", FinalModel: "glm-5",
			ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan",
			Status: "interrupted", HTTPStatus: 429, ErrorCategory: "UPSTREAM_RATE_LIMIT",
			TTFTMs: 5420, DurationMs: 14800, AttemptCount: 4, ReasoningTokens: 0,
			CacheHitRatioPPM: 350000, CostCredits: "0.11", UserRef: "u_e20f881b",
		},
		{
			RequestID: "req_01jfd9970c99312e", ClientSessionID: "sess_cc_8f02c91a_sonnet",
			ClientID: "cl_claude_code", ModelRef: "claude-sonnet-4-6", FinalModel: "claude-sonnet-4-6",
			ProviderRef: "prov-anthropic-pool-a", ProviderName: "Anthropic Pool A",
			Status: "failed", HTTPStatus: 429, ErrorCategory: "UPSTREAM_RATE_LIMIT",
			TTFTMs: 2890, DurationMs: 8420, AttemptCount: 3, ReasoningTokens: 2150,
			CacheHitRatioPPM: 392000, CostCredits: "0.84", UserRef: "u_a41e88a2",
		},
		{
			RequestID: "req_01jfd992e4b8170f", ClientSessionID: "sess_codex_loop_01a9f2",
			ClientID: "cl_codex", ModelRef: "gpt-5.2", FinalModel: "gpt-5.2",
			ProviderRef: "prov-openai-direct", ProviderName: "OpenAI Direct",
			Status: "failed", HTTPStatus: 429, ErrorCategory: "RATE_LIMIT_LOCAL_QUOTA",
			TTFTMs: 120, DurationMs: 145, AttemptCount: 1, ReasoningTokens: 0,
			CacheHitRatioPPM: 0, CostCredits: "0.00", UserRef: "u_a91f20c4",
		},
		{
			RequestID: "req_01jfd98d91c7021a", ClientSessionID: "",
			ClientID: "cl_opencode", ModelRef: "glm-5", FinalModel: "glm-5",
			ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan",
			Status: "timed_out", HTTPStatus: 504, ErrorCategory: "TIMEOUT",
			TTFTMs: 18400, DurationMs: 30050, AttemptCount: 2, ReasoningTokens: 0,
			CacheHitRatioPPM: 510000, CostCredits: "0.09", UserRef: "u_d54c7721",
		},
		{
			RequestID: "req_01jfd9883fa6419c", ClientSessionID: "sess_cc_5e19a7b4_sonnet",
			ClientID: "cl_claude_code", ModelRef: "claude-sonnet-4-6", FinalModel: "claude-sonnet-4-6",
			ProviderRef: "prov-anthropic-pool-a", ProviderName: "Anthropic Pool A",
			Status: "interrupted", HTTPStatus: 502, ErrorCategory: "TRANSPORT_FAILURE",
			TTFTMs: 7120, DurationMs: 19340, AttemptCount: 3, ReasoningTokens: 3420,
			CacheHitRatioPPM: 448000, CostCredits: "0.95", UserRef: "u_f18a902d",
		},
		{
			RequestID: "req_01jfd982a0d5301b", ClientSessionID: "sess_codex_6c41d0e8_ds4",
			ClientID: "cl_codex", ModelRef: "deepseek-v4", FinalModel: "deepseek-v4",
			ProviderRef: "prov-deepseek-official", ProviderName: "DeepSeek Official",
			Status: "succeeded", HTTPStatus: 200, ErrorCategory: "",
			TTFTMs: 16820, DurationMs: 28450, AttemptCount: 1, ReasoningTokens: 6420,
			CacheHitRatioPPM: 842000, CostCredits: "0.31", UserRef: "u_771c3b90",
		},
		{
			RequestID: "req_01jfd97c44e4198d", ClientSessionID: "sess_codex_9f2a1c08_glm5",
			ClientID: "cl_codex", ModelRef: "glm-5", FinalModel: "glm-4.7-air",
			ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan",
			Status: "failed", HTTPStatus: 429, ErrorCategory: "UPSTREAM_RATE_LIMIT",
			TTFTMs: 2210, DurationMs: 5340, AttemptCount: 3, ReasoningTokens: 890,
			CacheHitRatioPPM: 580000, CostCredits: "0.15", UserRef: "u_b73d11e0",
		},
		{
			RequestID: "req_01jfd976b8f3072e", ClientSessionID: "sess_cursor_19b8e4c2",
			ClientID: "cl_cursor", ModelRef: "gpt-5.2", FinalModel: "gpt-5.2",
			ProviderRef: "prov-openai-direct", ProviderName: "OpenAI Direct",
			Status: "failed", HTTPStatus: 500, ErrorCategory: "PROVIDER_ERROR",
			TTFTMs: 3890, DurationMs: 9120, AttemptCount: 2, ReasoningTokens: 1640,
			CacheHitRatioPPM: 620000, CostCredits: "0.47", UserRef: "u_a91f20c4",
		},
		{
			RequestID: "req_01jfd97121a2044c", ClientSessionID: "sess_cc_3d74f821_glm5",
			ClientID: "cl_claude_code", ModelRef: "glm-5", FinalModel: "glm-5",
			ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan",
			Status: "failed", HTTPStatus: 500, ErrorCategory: "PROVIDER_ERROR",
			TTFTMs: 2740, DurationMs: 6180, AttemptCount: 2, ReasoningTokens: 0,
			CacheHitRatioPPM: 645000, CostCredits: "0.21", UserRef: "u_88a1c3f2",
		},
	}

	filtered := make([]domain.SessionSample, 0, len(templates))
	for _, item := range templates {
		if model != "" && item.ModelRef != model {
			continue
		}
		if provider != "" && item.ProviderRef != provider {
			continue
		}
		filtered = append(filtered, item)
	}
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}

	// Distribute sample timestamps strictly inside [from, to), newest first.
	step := span / time.Duration(len(filtered)+2)
	if step < time.Second {
		step = time.Second
	}
	if step > 4*time.Minute {
		step = 4 * time.Minute
	}
	for i := range filtered {
		ts := to.Add(-time.Duration(i+1) * step)
		if ts.Before(from) {
			ts = from.Add(time.Duration(len(filtered)-i) * time.Millisecond)
		}
		filtered[i].StartedAt = ts.UTC()
	}
	return filtered, nil
}

// P0Insights returns deterministic, realistic multi-perspective executive insights for demo mode
// covering both 1h and 24h windows.
func (a *Adapter) P0Insights(_ context.Context, w domain.Window) (*domain.P0Insights, error) {
	is24h := w.To.Sub(w.From) >= 12*time.Hour

	if is24h {
		ins := &domain.P0Insights{
			FanoutTax: domain.FanoutTaxInsight{
				LLMRequests:                  34820,
				TotalAttempts:                55016,
				AmplificationRatio:           1.58,
				PrimaryAttempts:              34820,
				FailoverAttempts:             11840,
				HedgeAttempts:                6310,
				HedgeLostAttempts:            4120,
				RetryAttempts:                2046,
				DeliveredRatio:               0.633,
				UndeliveredAttempts:          20196,
				TotalSupplierCostUnits:       "89420000000000", // 8942.00 Cr
				UndeliveredSupplierCostUnits: "14860000000000", // 1486.00 Cr
				HedgeLostSupplierCostUnits:   "7240000000000",  // 724.00 Cr
				TotalClientCostUnits:         "114800000000000",
				FallbackBillingRatio:         0.118,
				TopCostLeaks: []domain.FanoutCostLeak{
					{ProviderRef: "prov-anthropic-pool-a", ProviderName: "Anthropic Pool A", TotalAttempts: 16420, UndeliveredAttempts: 7840, HedgeLostAttempts: 1620, UndeliveredSupplierCostUnits: "6420000000000"},
					{ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan", TotalAttempts: 14210, UndeliveredAttempts: 6180, HedgeLostAttempts: 1180, UndeliveredSupplierCostUnits: "4180000000000"},
					{ProviderRef: "prov-openai-direct", ProviderName: "OpenAI Direct", TotalAttempts: 11240, UndeliveredAttempts: 3420, HedgeLostAttempts: 840, UndeliveredSupplierCostUnits: "2540000000000"},
					{ProviderRef: "prov-zhipu-payg-a", ProviderName: "Zhipu PayG A", TotalAttempts: 7420, UndeliveredAttempts: 1710, HedgeLostAttempts: 320, UndeliveredSupplierCostUnits: "1120000000000"},
				},
			},
			CacheTearing: domain.CacheTearingInsight{
				TheoreticalCacheTokens: 2_420_000_000,
				ActualCacheTokens:      2_182_840_000,
				CacheGapTokens:         237_160_000,
				GapRatio:               0.098,
				AffinityMatchedRatio:   0.874,
				ConvertedRatio:         0.162,
				AffinityMissGapTokens:  151_780_000,
				ConvertedGapTokens:     61_660_000,
				CacheWrite5mTokens:     188_400_000,
				TopTearingProviders: []domain.CacheTearingProvider{
					{ProviderRef: "prov-anthropic-pool-a", ProviderName: "Anthropic Pool A", Attempts: 16420, CacheGapTokens: 102_400_000, TheoreticalCacheTokens: 640_000_000, GapRatio: 0.16, AffinityMatchedRatio: 0.68},
					{ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan", Attempts: 14210, CacheGapTokens: 74_800_000, TheoreticalCacheTokens: 520_000_000, GapRatio: 0.1438, AffinityMatchedRatio: 0.74},
					{ProviderRef: "prov-openai-direct", ProviderName: "OpenAI Direct", Attempts: 11240, CacheGapTokens: 38_900_000, TheoreticalCacheTokens: 610_000_000, GapRatio: 0.0638, AffinityMatchedRatio: 0.91},
					{ProviderRef: "prov-deepseek-official", ProviderName: "DeepSeek Official", Attempts: 9820, CacheGapTokens: 21_060_000, TheoreticalCacheTokens: 650_000_000, GapRatio: 0.0324, AffinityMatchedRatio: 0.96},
				},
			},
			SilentDegradation: domain.SilentDegradationInsight{
				TotalLLMRequests:          34820,
				ModelRemapCount:           1149,
				ModelRemapRatio:           0.033,
				EffortDowngradeCount:      731,
				EffortDowngradeRatio:      0.021,
				ReasoningHeavyCount:       5084,
				ReasoningHeavyRatio:       0.146,
				AvgReasoningToOutputRatio: 0.39,
				AvgTTFBMs:                 440,
				AvgPrefillQueueMs:         1120,
				TopRemaps: []domain.ModelRemapEntry{
					{RequestedModel: "claude-sonnet-4-6", FinalModel: "claude-haiku-4-5", Count: 684},
					{RequestedModel: "glm-5", FinalModel: "glm-4.7-air", Count: 342},
					{RequestedModel: "gpt-5.2", FinalModel: "gpt-5.2-mini", Count: 123},
				},
				TopClients: []domain.ClientExperienceEntry{
					{ClientID: "cl_codex", Requests: 16420, SuccessRatio: 0.968, InterruptedRatio: 0.022, AvgTTFTMs: 1680},
					{ClientID: "cl_claude_code", Requests: 11280, SuccessRatio: 0.979, InterruptedRatio: 0.018, AvgTTFTMs: 1940},
					{ClientID: "cl_cursor", Requests: 4920, SuccessRatio: 0.985, InterruptedRatio: 0.011, AvgTTFTMs: 1320},
					{ClientID: "cl_opencode", Requests: 2200, SuccessRatio: 0.941, InterruptedRatio: 0.039, AvgTTFTMs: 2450},
				},
				ProtocolConversions: []domain.ProtocolConversionEntry{
					{InProtocol: "anthropic", OutProtocol: "openai_responses", Requests: 3820, FailureRatio: 0.058},
					{InProtocol: "openai_chat", OutProtocol: "anthropic", Requests: 1840, FailureRatio: 0.031},
				},
			},
			VIPImpact: domain.VIPImpactInsight{
				TotalClientCostUnits: "114800000000000",
				TopVIPCostShare:      0.642,
				RevenueAtRiskRatio:   0.184,
				DegradedVIPCount:     2,
				VIPs: []domain.VIPImpactEntry{
					{Rank: 1, VIPRef: "VIP-01", OrgRef: "org_b73d11e0", TopClientID: "cl_codex", TopModel: "glm-5", Requests: 5420, Failed: 596, FailureRatio: 0.11, Interrupted: 112, CostUnits: "22400000000000", P95TTFTMs: 4120, LatestFailedSessionID: "sess_codex_9f2a1c08_glm5", LatestFailedRequestID: "req_01jfd9a8c2e4109a"},
					{Rank: 2, VIPRef: "VIP-02", OrgRef: "org_a41e88a2", TopClientID: "cl_claude_code", TopModel: "claude-sonnet-4-6", Requests: 4810, Failed: 312, FailureRatio: 0.0649, Interrupted: 94, CostUnits: "18900000000000", P95TTFTMs: 3890, LatestFailedSessionID: "sess_cc_8f02c91a_sonnet", LatestFailedRequestID: "req_01jfd9970c99312e"},
					{Rank: 3, VIPRef: "VIP-03", OrgRef: "org_c91e4a02", TopClientID: "cl_cursor", TopModel: "claude-sonnet-4-6", Requests: 3640, Failed: 72, FailureRatio: 0.0198, Interrupted: 28, CostUnits: "13200000000000", P95TTFTMs: 2140, LatestFailedSessionID: "sess_cursor_77d4a31e", LatestFailedRequestID: "req_01jfd99f88a1052d"},
					{Rank: 4, VIPRef: "VIP-04", OrgRef: "org_a91f20c4", TopClientID: "cl_codex", TopModel: "gpt-5.2", Requests: 2980, Failed: 84, FailureRatio: 0.0282, Interrupted: 19, CostUnits: "9850000000000", P95TTFTMs: 1860, LatestFailedSessionID: "sess_codex_loop_01a9f2", LatestFailedRequestID: "req_01jfd992e4b8170f"},
					{Rank: 5, VIPRef: "VIP-05", OrgRef: "org_771c3b90", TopClientID: "cl_claude_code", TopModel: "deepseek-v4", Requests: 2410, Failed: 24, FailureRatio: 0.01, Interrupted: 12, CostUnits: "5420000000000", P95TTFTMs: 1490, LatestFailedSessionID: "sess_codex_6c41d0e8_ds4", LatestFailedRequestID: "req_01jfd982a0d5301b"},
					{Rank: 6, VIPRef: "VIP-06", OrgRef: "org_d54c7721", TopClientID: "cl_opencode", TopModel: "glm-5", Requests: 1840, Failed: 38, FailureRatio: 0.0207, Interrupted: 21, CostUnits: "3940000000000", P95TTFTMs: 2740, LatestFailedSessionID: "", LatestFailedRequestID: "req_01jfd98d91c7021a"},
				},
			},
		}
		ins.Normalize()
		return ins, nil
	}

	ins := &domain.P0Insights{
		FanoutTax: domain.FanoutTaxInsight{
			LLMRequests:                  1840,
			TotalAttempts:                3054,
			AmplificationRatio:           1.66,
			PrimaryAttempts:              1840,
			FailoverAttempts:             682,
			HedgeAttempts:                398,
			HedgeLostAttempts:            268,
			RetryAttempts:                134,
			DeliveredRatio:               0.6025,
			UndeliveredAttempts:          1214,
			TotalSupplierCostUnits:       "4825000000000", // 482.50 Cr
			UndeliveredSupplierCostUnits: "942000000000",  // 94.20 Cr
			HedgeLostSupplierCostUnits:   "425000000000",  // 42.50 Cr
			TotalClientCostUnits:         "6120000000000", // 612.00 Cr
			FallbackBillingRatio:         0.146,
			TopCostLeaks: []domain.FanoutCostLeak{
				{ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan", TotalAttempts: 912, UndeliveredAttempts: 486, HedgeLostAttempts: 94, UndeliveredSupplierCostUnits: "384000000000"},
				{ProviderRef: "prov-anthropic-pool-a", ProviderName: "Anthropic Pool A", TotalAttempts: 784, UndeliveredAttempts: 412, HedgeLostAttempts: 108, UndeliveredSupplierCostUnits: "348000000000"},
				{ProviderRef: "prov-openai-direct", ProviderName: "OpenAI Direct", TotalAttempts: 620, UndeliveredAttempts: 196, HedgeLostAttempts: 46, UndeliveredSupplierCostUnits: "142000000000"},
				{ProviderRef: "prov-zhipu-payg-a", ProviderName: "Zhipu PayG A", TotalAttempts: 410, UndeliveredAttempts: 82, HedgeLostAttempts: 20, UndeliveredSupplierCostUnits: "68000000000"},
			},
		},
		CacheTearing: domain.CacheTearingInsight{
			TheoreticalCacheTokens: 128_400_000,
			ActualCacheTokens:      112_632_000,
			CacheGapTokens:         15_768_000,
			GapRatio:               0.1228,
			AffinityMatchedRatio:   0.842,
			ConvertedRatio:         0.185,
			AffinityMissGapTokens:  10_249_000,
			ConvertedGapTokens:     4_099_000,
			CacheWrite5mTokens:     11_820_000,
			TopTearingProviders: []domain.CacheTearingProvider{
				{ProviderRef: "prov-anthropic-pool-a", ProviderName: "Anthropic Pool A", Attempts: 784, CacheGapTokens: 6_840_000, TheoreticalCacheTokens: 31_200_000, GapRatio: 0.2192, AffinityMatchedRatio: 0.61},
				{ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan", Attempts: 912, CacheGapTokens: 5_120_000, TheoreticalCacheTokens: 29_800_000, GapRatio: 0.1718, AffinityMatchedRatio: 0.69},
				{ProviderRef: "prov-openai-direct", ProviderName: "OpenAI Direct", Attempts: 620, CacheGapTokens: 2_480_000, TheoreticalCacheTokens: 34_600_000, GapRatio: 0.0717, AffinityMatchedRatio: 0.89},
				{ProviderRef: "prov-deepseek-official", ProviderName: "DeepSeek Official", Attempts: 512, CacheGapTokens: 1_328_000, TheoreticalCacheTokens: 32_800_000, GapRatio: 0.0405, AffinityMatchedRatio: 0.95},
			},
		},
		SilentDegradation: domain.SilentDegradationInsight{
			TotalLLMRequests:          1840,
			ModelRemapCount:           83,
			ModelRemapRatio:           0.0451,
			EffortDowngradeCount:      49,
			EffortDowngradeRatio:      0.0266,
			ReasoningHeavyCount:       279,
			ReasoningHeavyRatio:       0.1516,
			AvgReasoningToOutputRatio: 0.42,
			AvgTTFBMs:                 480,
			AvgPrefillQueueMs:         1290,
			TopRemaps: []domain.ModelRemapEntry{
				{RequestedModel: "claude-sonnet-4-6", FinalModel: "claude-haiku-4-5", Count: 51},
				{RequestedModel: "glm-5", FinalModel: "glm-4.7-air", Count: 24},
				{RequestedModel: "gpt-5.2", FinalModel: "gpt-5.2-mini", Count: 8},
			},
			TopClients: []domain.ClientExperienceEntry{
				{ClientID: "cl_codex", Requests: 862, SuccessRatio: 0.942, InterruptedRatio: 0.031, AvgTTFTMs: 1920},
				{ClientID: "cl_claude_code", Requests: 614, SuccessRatio: 0.968, InterruptedRatio: 0.024, AvgTTFTMs: 2140},
				{ClientID: "cl_cursor", Requests: 248, SuccessRatio: 0.984, InterruptedRatio: 0.012, AvgTTFTMs: 1410},
				{ClientID: "cl_opencode", Requests: 116, SuccessRatio: 0.914, InterruptedRatio: 0.052, AvgTTFTMs: 2860},
			},
			ProtocolConversions: []domain.ProtocolConversionEntry{
				{InProtocol: "anthropic", OutProtocol: "openai_responses", Requests: 242, FailureRatio: 0.068},
				{InProtocol: "openai_chat", OutProtocol: "anthropic", Requests: 98, FailureRatio: 0.041},
			},
		},
		VIPImpact: domain.VIPImpactInsight{
			TotalClientCostUnits: "6120000000000",
			TopVIPCostShare:      0.684,
			RevenueAtRiskRatio:   0.248,
			DegradedVIPCount:     2,
			VIPs: []domain.VIPImpactEntry{
				{Rank: 1, VIPRef: "VIP-01", OrgRef: "org_b73d11e0", TopClientID: "cl_codex", TopModel: "glm-5", Requests: 312, Failed: 48, FailureRatio: 0.1538, Interrupted: 11, CostUnits: "1280000000000", P95TTFTMs: 4680, LatestFailedSessionID: "sess_codex_9f2a1c08_glm5", LatestFailedRequestID: "req_01jfd9a8c2e4109a"},
				{Rank: 2, VIPRef: "VIP-02", OrgRef: "org_a41e88a2", TopClientID: "cl_claude_code", TopModel: "claude-sonnet-4-6", Requests: 264, Failed: 22, FailureRatio: 0.0833, Interrupted: 8, CostUnits: "1040000000000", P95TTFTMs: 4120, LatestFailedSessionID: "sess_cc_8f02c91a_sonnet", LatestFailedRequestID: "req_01jfd9970c99312e"},
				{Rank: 3, VIPRef: "VIP-03", OrgRef: "org_c91e4a02", TopClientID: "cl_cursor", TopModel: "claude-sonnet-4-6", Requests: 198, Failed: 4, FailureRatio: 0.0202, Interrupted: 2, CostUnits: "740000000000", P95TTFTMs: 2280, LatestFailedSessionID: "sess_cursor_77d4a31e", LatestFailedRequestID: "req_01jfd99f88a1052d"},
				{Rank: 4, VIPRef: "VIP-04", OrgRef: "org_a91f20c4", TopClientID: "cl_codex", TopModel: "gpt-5.2", Requests: 172, Failed: 6, FailureRatio: 0.0349, Interrupted: 1, CostUnits: "560000000000", P95TTFTMs: 1940, LatestFailedSessionID: "sess_codex_loop_01a9f2", LatestFailedRequestID: "req_01jfd992e4b8170f"},
				{Rank: 5, VIPRef: "VIP-05", OrgRef: "org_771c3b90", TopClientID: "cl_claude_code", TopModel: "deepseek-v4", Requests: 145, Failed: 1, FailureRatio: 0.0069, Interrupted: 1, CostUnits: "320000000000", P95TTFTMs: 1560, LatestFailedSessionID: "sess_codex_6c41d0e8_ds4", LatestFailedRequestID: "req_01jfd982a0d5301b"},
				{Rank: 6, VIPRef: "VIP-06", OrgRef: "org_d54c7721", TopClientID: "cl_opencode", TopModel: "glm-5", Requests: 108, Failed: 3, FailureRatio: 0.0278, Interrupted: 2, CostUnits: "246000000000", P95TTFTMs: 3120, LatestFailedSessionID: "", LatestFailedRequestID: "req_01jfd98d91c7021a"},
			},
		},
	}
	ins.Normalize()
	return ins, nil
}

func max0(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

func ternary(cond bool, a, b int64) int64 {
	if cond {
		return a
	}
	return b
}

func ternaryStr(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}
