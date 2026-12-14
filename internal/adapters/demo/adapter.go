package demo

import (
	"context"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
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
