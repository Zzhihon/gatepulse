package demo

import (
	"context"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
)

// Opportunity5m generates rich, deterministic 5-minute opportunity & cache-truth buckets
// across [w.From, w.To) so demo mode exercises every ledger card, cache truth peer matrix,
// opportunity narrative, and 6h/24h/7d trend chart.
func (a *Adapter) Opportunity5m(_ context.Context, w domain.Window) ([]domain.OpportunityBucket, error) {
	from := w.From.UTC().Truncate(5 * time.Minute)
	to := w.To.UTC()
	if !to.After(from) {
		return []domain.OpportunityBucket{}, nil
	}

	out := make([]domain.OpportunityBucket, 0, 256)
	for ts := from; ts.Before(to); ts = ts.Add(5 * time.Minute) {
		slotIdx := int((ts.Unix() / 300) % 288)
		wave := 0.80 + 0.35*math.Sin(float64(slotIdx)*2*math.Pi/48.0) // realistic 4h wave
		spike := 1.0
		if slotIdx%36 >= 30 {
			spike = 1.65 // periodic congestion spike for rich trend visuals
		}

		// 1. Cache Truth — gpt-5.4 (huge peer spread: mdkj 92.8% vs 聪明·GPT稳定90缓 64.9% vs 哈基米 74.2% failover tear)
		mdkjTheo := int64(float64(2_850_000) * wave)
		mdkjActual := int64(float64(mdkjTheo) * 0.928)
		mdkjGap := mdkjTheo - mdkjActual

		cmTheo := int64(float64(2_400_000) * wave)
		cmActual := int64(float64(cmTheo) * 0.649)
		cmGap := cmTheo - cmActual

		hjmTheo := int64(float64(1_650_000) * wave)
		hjmActual := int64(float64(hjmTheo) * 0.742)
		hjmGap := hjmTheo - hjmActual
		hjmFailGap := int64(float64(hjmGap) * 0.68)

		// Cache Truth — claude-sonnet-4-6 (Anthropic Pool B 91.4% vs Pool A 61.8% failover tearing)
		anthBTheo := int64(float64(2_600_000) * wave)
		anthBActual := int64(float64(anthBTheo) * 0.914)
		anthBGap := anthBTheo - anthBActual

		anthATheo := int64(float64(1_850_000) * wave)
		anthAActual := int64(float64(anthATheo) * 0.618)
		anthAGap := anthATheo - anthAActual
		anthAFailGap := int64(float64(anthAGap) * 0.62)

		// Cache Truth — deepseek-v4 (healthy control)
		dsTheo := int64(float64(1_500_000) * wave)
		dsActual := int64(float64(dsTheo) * 0.941)
		dsGap := dsTheo - dsActual

		// 2. Timeout Switch — claude-sonnet-4-6 @ Anthropic Pool A (60s first_content timeout)
		toSonnetReqs := int64(math.Max(1, math.Round(0.18*spike*10)/10))
		if slotIdx%6 == 0 || spike > 1.2 {
			toSonnetReqs = 1
		} else if slotIdx%13 == 0 {
			toSonnetReqs = 2
		} else {
			toSonnetReqs = 0
		}
		toSonnetWait := toSonnetReqs * 60_200

		// Timeout Switch — glm-5 @ Zhipu Coding Plan (28s timeout)
		toGlmReqs := int64(0)
		if slotIdx%8 == 0 {
			toGlmReqs = 1
		}
		toGlmWait := toGlmReqs * 28_400

		// 3. Rejected Pingpong — 404 (gpt-5.4 @ mdkj ChatGPT【不降智特惠】, avg 12.7s before failover!)
		pp404Reqs := int64(1)
		if spike > 1.2 {
			pp404Reqs = 2
		}
		pp404Wait := pp404Reqs * 12_700

		// Rejected Pingpong — 400 (claude-sonnet-4-6 @ 聪明API 聪明·Claude通道, rescued 400 not penalized)
		pp400Reqs := int64(2)
		if spike > 1.2 {
			pp400Reqs = 4
		}
		pp400Wait := pp400Reqs * 3_850

		// 4. Serial Retry Wait — glm-5 @ Zhipu Coding Plan (429 serial retries)
		retryReqs := int64(2)
		if spike > 1.2 {
			retryReqs = 5
		}
		retryAttempts := retryReqs * 2
		retryWait := retryAttempts * 6_400

		// 5. Hedge Sunk Cost — gpt-5.4 @ 哈基米 (~$68.30/24h -> ~$0.237/5m) & claude-sonnet-4-6 @ Pool B (~$14.20/24h)
		hedgeGptAtt := int64(math.Round(5.0 * wave * spike))
		if hedgeGptAtt < 2 {
			hedgeGptAtt = 2
		}
		hedgeGptSunkUnits := domain.Units(strconv.FormatInt(hedgeGptAtt*475_000_000, 10)) // $0.0475/attempt
		hedgeGptPlatUnits := domain.Units(strconv.FormatInt(hedgeGptAtt*475_000_000, 10))

		hedgeAnthAtt := int64(math.Round(2.0 * wave))
		if hedgeAnthAtt < 1 {
			hedgeAnthAtt = 1
		}
		hedgeAnthSunkUnits := domain.Units(strconv.FormatInt(hedgeAnthAtt*245_000_000, 10)) // $0.0245/attempt
		hedgeAnthPlatUnits := domain.Units(strconv.FormatInt(hedgeAnthAtt*245_000_000, 10))

		// 6. Delivered Cost Anchor — full 5m succeeded baseline
		totalWaitMs := toSonnetWait + toGlmWait + pp404Wait + pp400Wait + retryWait
		totalFailoverReqs := toSonnetReqs + toGlmReqs + pp404Reqs + pp400Reqs + retryReqs
		deliveredCostUnits := domain.Units(strconv.FormatInt(int64(float64(145_000_000_000)*wave), 10)) // ~$14.50/5m -> ~$4,176/24h

		out = append(out,
			domain.OpportunityBucket{
				SourceID: a.id, BucketAt: ts, Kind: domain.OpportunityKindDeliveredCostAnchor,
				ModelRef: "_all", ProviderRef: "_all", ProviderName: "_all", KeyRef: "_all", KeyName: "_all",
				TriggerCode: "PRIMARY_DELIVERED",
				Requests: 195, Attempts: 248, AffectedUsers: 18, FailoverRequests: totalFailoverReqs,
				WastedWaitMs: totalWaitMs, MaxWaitMs: 60_200,
				DeliveredCostUnits: deliveredCostUnits,
			},
			// cache_truth rows
			domain.OpportunityBucket{
				SourceID: a.id, BucketAt: ts, Kind: domain.OpportunityKindCacheTruth,
				ModelRef: "gpt-5.4", ProviderRef: "prov-mdkj", ProviderName: "mdkj",
				KeyRef: "key-mdkj-gpt54", KeyName: "mdkj-gpt54-prime", TriggerCode: "CACHE_AUDIT",
				Requests: 42, Attempts: 42, AffectedUsers: 14, FailoverRequests: 1, SevereTearRequests: 0,
				SumTTFTMs: 42 * 1_920,
				TheoreticalCacheTokens: mdkjTheo, ActualCacheTokens: mdkjActual, CacheGapTokens: mdkjGap, FailoverGapTokens: mdkjGap / 20,
				DeliveredCostUnits: domain.Units("38000000000"),
			},
			domain.OpportunityBucket{
				SourceID: a.id, BucketAt: ts, Kind: domain.OpportunityKindCacheTruth,
				ModelRef: "gpt-5.4", ProviderRef: "prov-congming", ProviderName: "聪明API",
				KeyRef: "key-cm-gpt90", KeyName: "聪明·GPT稳定90缓", TriggerCode: "CACHE_AUDIT",
				Requests: 36, Attempts: 36, AffectedUsers: 11, FailoverRequests: 2, SevereTearRequests: 3,
				SumTTFTMs: 36 * 4_680,
				TheoreticalCacheTokens: cmTheo, ActualCacheTokens: cmActual, CacheGapTokens: cmGap, FailoverGapTokens: cmGap / 12,
				DeliveredCostUnits: domain.Units("44000000000"),
			},
			domain.OpportunityBucket{
				SourceID: a.id, BucketAt: ts, Kind: domain.OpportunityKindCacheTruth,
				ModelRef: "gpt-5.4", ProviderRef: "prov-hajimi", ProviderName: "哈基米",
				KeyRef: "key-hjm-astra", KeyName: "GPT-6.3 Astra", TriggerCode: "CACHE_AUDIT",
				Requests: 24, Attempts: 24, AffectedUsers: 8, FailoverRequests: 14, SevereTearRequests: 4,
				SumTTFTMs: 24 * 5_420,
				TheoreticalCacheTokens: hjmTheo, ActualCacheTokens: hjmActual, CacheGapTokens: hjmGap, FailoverGapTokens: hjmFailGap,
				DeliveredCostUnits: domain.Units("29000000000"),
			},
			domain.OpportunityBucket{
				SourceID: a.id, BucketAt: ts, Kind: domain.OpportunityKindCacheTruth,
				ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-anthropic-pool-b", ProviderName: "Anthropic Pool B",
				KeyRef: "key-anth-b1", KeyName: "anth-pool-b-01", TriggerCode: "CACHE_AUDIT",
				Requests: 38, Attempts: 38, AffectedUsers: 12, FailoverRequests: 2, SevereTearRequests: 0,
				SumTTFTMs: 38 * 2_140,
				TheoreticalCacheTokens: anthBTheo, ActualCacheTokens: anthBActual, CacheGapTokens: anthBGap, FailoverGapTokens: anthBGap / 15,
				DeliveredCostUnits: domain.Units("34000000000"),
			},
			domain.OpportunityBucket{
				SourceID: a.id, BucketAt: ts, Kind: domain.OpportunityKindCacheTruth,
				ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-anthropic-pool-a", ProviderName: "Anthropic Pool A",
				KeyRef: "key-anth-a1", KeyName: "anth-pool-a-01", TriggerCode: "CACHE_AUDIT",
				Requests: 26, Attempts: 26, AffectedUsers: 9, FailoverRequests: 15, SevereTearRequests: 4,
				SumTTFTMs: 26 * 6_180,
				TheoreticalCacheTokens: anthATheo, ActualCacheTokens: anthAActual, CacheGapTokens: anthAGap, FailoverGapTokens: anthAFailGap,
				DeliveredCostUnits: domain.Units("26000000000"),
			},
			domain.OpportunityBucket{
				SourceID: a.id, BucketAt: ts, Kind: domain.OpportunityKindCacheTruth,
				ModelRef: "deepseek-v4", ProviderRef: "prov-deepseek-official", ProviderName: "DeepSeek Official",
				KeyRef: "key-ds-01", KeyName: "ds-official-01", TriggerCode: "CACHE_AUDIT",
				Requests: 29, Attempts: 29, AffectedUsers: 10, FailoverRequests: 0, SevereTearRequests: 0,
				SumTTFTMs: 29 * 1_480,
				TheoreticalCacheTokens: dsTheo, ActualCacheTokens: dsActual, CacheGapTokens: dsGap, FailoverGapTokens: 0,
				DeliveredCostUnits: domain.Units("12000000000"),
			},
			// rejected_pingpong: 404 & 400
			domain.OpportunityBucket{
				SourceID: a.id, BucketAt: ts, Kind: domain.OpportunityKindRejectedPingpong,
				ModelRef: "gpt-5.4", ProviderRef: "prov-mdkj", ProviderName: "mdkj",
				KeyRef: "key-mdkj-promo", KeyName: "ChatGPT【不降智特惠】", TriggerCode: "404_RESOURCE_NOT_FOUND",
				Requests: pp404Reqs, Attempts: pp404Reqs, AffectedUsers: 5,
				WastedWaitMs: pp404Wait, MaxWaitMs: 14_200,
			},
			domain.OpportunityBucket{
				SourceID: a.id, BucketAt: ts, Kind: domain.OpportunityKindRejectedPingpong,
				ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-congming", ProviderName: "聪明API",
				KeyRef: "key-cm-claude", KeyName: "聪明·Claude通道", TriggerCode: "400_UPSTREAM_REJECTED",
				Requests: pp400Reqs, Attempts: pp400Reqs, AffectedUsers: 6,
				WastedWaitMs: pp400Wait, MaxWaitMs: 5_100,
			},
			// serial_retry_wait
			domain.OpportunityBucket{
				SourceID: a.id, BucketAt: ts, Kind: domain.OpportunityKindSerialRetryWait,
				ModelRef: "glm-5", ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan",
				KeyRef: "key-zhipu-sub-01", KeyName: "zhipu-coding-pro-01", TriggerCode: "UPSTREAM_RATE_LIMIT",
				Requests: retryReqs, Attempts: retryAttempts, AffectedUsers: 7,
				WastedWaitMs: retryWait, MaxWaitMs: 9_800,
			},
			// hedge_sunk_cost
			domain.OpportunityBucket{
				SourceID: a.id, BucketAt: ts, Kind: domain.OpportunityKindHedgeSunkCost,
				ModelRef: "gpt-5.4", ProviderRef: "prov-hajimi", ProviderName: "哈基米",
				KeyRef: "key-hjm-astra", KeyName: "GPT-6.3 Astra", TriggerCode: "HEDGE_LOST",
				Requests: hedgeGptAtt, Attempts: hedgeGptAtt, AffectedUsers: 11,
				WastedWaitMs: hedgeGptAtt * 8_600, MaxWaitMs: 16_400,
				SunkCostUnits: hedgeGptSunkUnits, PlatformCostUnits: hedgeGptPlatUnits,
			},
			domain.OpportunityBucket{
				SourceID: a.id, BucketAt: ts, Kind: domain.OpportunityKindHedgeSunkCost,
				ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-anthropic-pool-b", ProviderName: "Anthropic Pool B",
				KeyRef: "key-anth-b1", KeyName: "anth-pool-b-01", TriggerCode: "PRIMARY_HEDGE_LOST",
				Requests: hedgeAnthAtt, Attempts: hedgeAnthAtt, AffectedUsers: 4,
				WastedWaitMs: hedgeAnthAtt * 11_200, MaxWaitMs: 19_500,
				SunkCostUnits: hedgeAnthSunkUnits, PlatformCostUnits: hedgeAnthPlatUnits,
			},
		)

		if toSonnetReqs > 0 {
			out = append(out, domain.OpportunityBucket{
				SourceID: a.id, BucketAt: ts, Kind: domain.OpportunityKindTimeoutSwitch,
				ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-anthropic-pool-a", ProviderName: "Anthropic Pool A",
				KeyRef: "key-anth-a1", KeyName: "anth-pool-a-01", TriggerCode: "TIMEOUT",
				Requests: toSonnetReqs, Attempts: toSonnetReqs, AffectedUsers: 6,
				WastedWaitMs: toSonnetWait, MaxWaitMs: 61_400,
			})
		}
		if toGlmReqs > 0 {
			out = append(out, domain.OpportunityBucket{
				SourceID: a.id, BucketAt: ts, Kind: domain.OpportunityKindTimeoutSwitch,
				ModelRef: "glm-5", ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan",
				KeyRef: "key-zhipu-sub-01", KeyName: "zhipu-coding-pro-01", TriggerCode: "TIMEOUT",
				Requests: toGlmReqs, Attempts: toGlmReqs, AffectedUsers: 4,
				WastedWaitMs: toGlmWait, MaxWaitMs: 30_200,
			})
		}
	}
	return out, nil
}

type demoOppSample struct {
	kind   string
	keyRef string
	sample domain.SessionSample
}

// SampleOpportunitySessions returns rich, sortable opportunity request samples for demo mode,
// including the flagship mdkj 12.7s 404 -> 哈基米 15.3s 200 (cache 6.8%) pattern.
func (a *Adapter) SampleOpportunitySessions(
	_ context.Context,
	w domain.Window,
	kind, model, provider, key, sortBy string,
	limit int,
) ([]domain.SessionSample, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 30 {
		limit = 30
	}
	kind = strings.TrimSpace(kind)
	if kind == "all" {
		kind = ""
	}
	model = strings.TrimSpace(model)
	provider = strings.TrimSpace(provider)
	key = strings.TrimSpace(key)
	sortBy = strings.TrimSpace(sortBy)

	to := w.To.UTC()
	from := w.From.UTC()
	if to.IsZero() {
		to = time.Now().UTC()
	}
	if from.IsZero() || !to.After(from) {
		from = to.Add(-24 * time.Hour)
	}
	span := to.Sub(from)

	catalog := []demoOppSample{
		{
			kind:   domain.OpportunityKindRejectedPingpong,
			keyRef: "key-mdkj-promo",
			sample: domain.SessionSample{
				RequestID: "req_01opp_mdkj404_hjm200", ClientSessionID: "sess_codex_gpt54_8a91c2",
				ClientID: "cl_codex", ModelRef: "gpt-5.4", FinalModel: "gpt-5.4",
				ProviderRef: "prov-mdkj", ProviderName: "mdkj", KeyName: "ChatGPT【不降智特惠】",
				Status: "succeeded", HTTPStatus: 200, ErrorCategory: "RESOURCE_NOT_FOUND",
				TTFTMs: 30200, DurationMs: 31400, AttemptCount: 2, AttemptTotal: 2,
				ReasoningTokens: 1840, CacheHitRatioPPM: 68000, CostCredits: "0.42", UserRef: "u_9f2a1c08",
				WastedWaitMs: 12700, CacheGapTokens: 184200, SunkCostUSD: 0,
			},
		},
		{
			kind:   domain.OpportunityKindTimeoutSwitch,
			keyRef: "key-anth-a1",
			sample: domain.SessionSample{
				RequestID: "req_01opp_timeout_60s", ClientSessionID: "sess_cc_sonnet_7b42e1",
				ClientID: "cl_claude_code", ModelRef: "claude-sonnet-4-6", FinalModel: "claude-sonnet-4-6",
				ProviderRef: "prov-anthropic-pool-a", ProviderName: "Anthropic Pool A", KeyName: "anth-pool-a-01",
				Status: "succeeded", HTTPStatus: 200, ErrorCategory: "TIMEOUT",
				TTFTMs: 68400, DurationMs: 73800, AttemptCount: 2, AttemptTotal: 2,
				ReasoningTokens: 2910, CacheHitRatioPPM: 245000, CostCredits: "0.78", UserRef: "u_a41e88a2",
				WastedWaitMs: 60120, CacheGapTokens: 162000, SunkCostUSD: 0,
			},
		},
		{
			kind:   domain.OpportunityKindCacheTruth,
			keyRef: "key-cm-gpt90",
			sample: domain.SessionSample{
				RequestID: "req_01opp_lowcache_cm", ClientSessionID: "sess_codex_gpt54_4c19d7",
				ClientID: "cl_codex", ModelRef: "gpt-5.4", FinalModel: "gpt-5.4",
				ProviderRef: "prov-congming", ProviderName: "聪明API", KeyName: "聪明·GPT稳定90缓",
				Status: "succeeded", HTTPStatus: 200, ErrorCategory: "",
				TTFTMs: 5240, DurationMs: 14900, AttemptCount: 1, AttemptTotal: 1,
				ReasoningTokens: 1250, CacheHitRatioPPM: 612000, CostCredits: "0.56", UserRef: "u_c91e4a02",
				WastedWaitMs: 0, CacheGapTokens: 245000, SunkCostUSD: 0,
			},
		},
		{
			kind:   domain.OpportunityKindCacheTruth,
			keyRef: "key-hjm-astra",
			sample: domain.SessionSample{
				RequestID: "req_01opp_mdkj404_hjm200", ClientSessionID: "sess_codex_gpt54_8a91c2",
				ClientID: "cl_codex", ModelRef: "gpt-5.4", FinalModel: "gpt-5.4",
				ProviderRef: "prov-hajimi", ProviderName: "哈基米", KeyName: "GPT-6.3 Astra",
				Status: "succeeded", HTTPStatus: 200, ErrorCategory: "",
				TTFTMs: 30200, DurationMs: 31400, AttemptCount: 2, AttemptTotal: 2,
				ReasoningTokens: 1840, CacheHitRatioPPM: 68000, CostCredits: "0.42", UserRef: "u_9f2a1c08",
				WastedWaitMs: 12700, CacheGapTokens: 184200, SunkCostUSD: 0,
			},
		},
		{
			kind:   domain.OpportunityKindCacheTruth,
			keyRef: "key-anth-a1",
			sample: domain.SessionSample{
				RequestID: "req_01opp_failover_tear", ClientSessionID: "sess_cc_sonnet_11e8a0",
				ClientID: "cl_claude_code", ModelRef: "claude-sonnet-4-6", FinalModel: "claude-sonnet-4-6",
				ProviderRef: "prov-anthropic-pool-a", ProviderName: "Anthropic Pool A", KeyName: "anth-pool-a-01",
				Status: "succeeded", HTTPStatus: 200, ErrorCategory: "UPSTREAM_RATE_LIMIT",
				TTFTMs: 12900, DurationMs: 24100, AttemptCount: 2, AttemptTotal: 2,
				ReasoningTokens: 3120, CacheHitRatioPPM: 145000, CostCredits: "0.91", UserRef: "u_f18a902d",
				WastedWaitMs: 7400, CacheGapTokens: 312000, SunkCostUSD: 0.012,
			},
		},
		{
			kind:   domain.OpportunityKindRejectedPingpong,
			keyRef: "key-cm-claude",
			sample: domain.SessionSample{
				RequestID: "req_01opp_400_pingpong", ClientSessionID: "sess_cursor_claude_6a02f4",
				ClientID: "cl_cursor", ModelRef: "claude-sonnet-4-6", FinalModel: "claude-sonnet-4-6",
				ProviderRef: "prov-congming", ProviderName: "聪明API", KeyName: "聪明·Claude通道",
				Status: "succeeded", HTTPStatus: 200, ErrorCategory: "UPSTREAM_REJECTED",
				TTFTMs: 9120, DurationMs: 15800, AttemptCount: 2, AttemptTotal: 2,
				ReasoningTokens: 980, CacheHitRatioPPM: 540000, CostCredits: "0.39", UserRef: "u_771c3b90",
				WastedWaitMs: 3920, CacheGapTokens: 94000, SunkCostUSD: 0,
			},
		},
		{
			kind:   domain.OpportunityKindHedgeSunkCost,
			keyRef: "key-hjm-astra",
			sample: domain.SessionSample{
				RequestID: "req_01opp_hedge_lost", ClientSessionID: "sess_codex_gpt54_55d2e9",
				ClientID: "cl_codex", ModelRef: "gpt-5.4", FinalModel: "gpt-5.4",
				ProviderRef: "prov-hajimi", ProviderName: "哈基米", KeyName: "GPT-6.3 Astra",
				Status: "succeeded", HTTPStatus: 200, ErrorCategory: "",
				TTFTMs: 8240, DurationMs: 11400, AttemptCount: 2, AttemptTotal: 2,
				ReasoningTokens: 1620, CacheHitRatioPPM: 865000, CostCredits: "0.29", UserRef: "u_e20f881b",
				WastedWaitMs: 5000, CacheGapTokens: 28000, SunkCostUSD: 0.185,
			},
		},
		{
			kind:   domain.OpportunityKindSerialRetryWait,
			keyRef: "key-zhipu-sub-01",
			sample: domain.SessionSample{
				RequestID: "req_01opp_retry_429", ClientSessionID: "sess_codex_glm5_2a8c55",
				ClientID: "cl_codex", ModelRef: "glm-5", FinalModel: "glm-5",
				ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan", KeyName: "zhipu-coding-pro-01",
				Status: "succeeded", HTTPStatus: 200, ErrorCategory: "UPSTREAM_RATE_LIMIT",
				TTFTMs: 17400, DurationMs: 24900, AttemptCount: 3, AttemptTotal: 3,
				ReasoningTokens: 640, CacheHitRatioPPM: 580000, CostCredits: "0.21", UserRef: "u_b73d11e0",
				WastedWaitMs: 14800, CacheGapTokens: 76000, SunkCostUSD: 0,
			},
		},
		{
			kind:   domain.OpportunityKindTimeoutSwitch,
			keyRef: "key-zhipu-sub-01",
			sample: domain.SessionSample{
				RequestID: "req_01opp_glm_timeout", ClientSessionID: "sess_opencode_glm5_9d41a3",
				ClientID: "cl_opencode", ModelRef: "glm-5", FinalModel: "glm-5",
				ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan", KeyName: "zhipu-coding-pro-01",
				Status: "succeeded", HTTPStatus: 200, ErrorCategory: "TIMEOUT",
				TTFTMs: 32900, DurationMs: 38200, AttemptCount: 2, AttemptTotal: 2,
				ReasoningTokens: 480, CacheHitRatioPPM: 620000, CostCredits: "0.19", UserRef: "u_d54c7721",
				WastedWaitMs: 28400, CacheGapTokens: 62000, SunkCostUSD: 0,
			},
		},
		{
			kind:   domain.OpportunityKindHedgeSunkCost,
			keyRef: "key-anth-b1",
			sample: domain.SessionSample{
				RequestID: "req_01opp_hedge_primary_lost", ClientSessionID: "sess_cc_sonnet_3f88b1",
				ClientID: "cl_claude_code", ModelRef: "claude-sonnet-4-6", FinalModel: "claude-sonnet-4-6",
				ProviderRef: "prov-anthropic-pool-b", ProviderName: "Anthropic Pool B", KeyName: "anth-pool-b-01",
				Status: "succeeded", HTTPStatus: 200, ErrorCategory: "",
				TTFTMs: 9100, DurationMs: 13800, AttemptCount: 2, AttemptTotal: 2,
				ReasoningTokens: 2140, CacheHitRatioPPM: 882000, CostCredits: "0.44", UserRef: "u_88a1c3f2",
				WastedWaitMs: 6000, CacheGapTokens: 32000, SunkCostUSD: 0.142,
			},
		},
	}

	filtered := make([]domain.SessionSample, 0, len(catalog))
	seenReq := make(map[string]bool)
	for _, entry := range catalog {
		if kind != "" && entry.kind != kind {
			continue
		}
		if model != "" && entry.sample.ModelRef != model {
			continue
		}
		if provider != "" && entry.sample.ProviderRef != provider {
			continue
		}
		if key != "" && entry.keyRef != key && entry.sample.KeyName != key {
			continue
		}
		if seenReq[entry.sample.RequestID] {
			continue
		}
		seenReq[entry.sample.RequestID] = true
		filtered = append(filtered, entry.sample)
	}

	// Assign deterministic timestamps inside [from, to) before sorting.
	step := span / time.Duration(len(filtered)+2)
	if step < time.Second {
		step = time.Second
	}
	if step > 12*time.Minute {
		step = 12 * time.Minute
	}
	for i := range filtered {
		ts := to.Add(-time.Duration(i+1) * step)
		if ts.Before(from) {
			ts = from.Add(time.Duration(len(filtered)-i) * time.Millisecond)
		}
		filtered[i].StartedAt = ts.UTC()
	}

	switch sortBy {
	case "waste":
		sort.Slice(filtered, func(i, j int) bool {
			if filtered[i].WastedWaitMs != filtered[j].WastedWaitMs {
				return filtered[i].WastedWaitMs > filtered[j].WastedWaitMs
			}
			return filtered[i].StartedAt.After(filtered[j].StartedAt)
		})
	case "cache_gap":
		sort.Slice(filtered, func(i, j int) bool {
			if filtered[i].CacheGapTokens != filtered[j].CacheGapTokens {
				return filtered[i].CacheGapTokens > filtered[j].CacheGapTokens
			}
			return filtered[i].StartedAt.After(filtered[j].StartedAt)
		})
	case "cost":
		sort.Slice(filtered, func(i, j int) bool {
			if filtered[i].SunkCostUSD != filtered[j].SunkCostUSD {
				return filtered[i].SunkCostUSD > filtered[j].SunkCostUSD
			}
			return filtered[i].StartedAt.After(filtered[j].StartedAt)
		})
	default: // recent
		sort.Slice(filtered, func(i, j int) bool {
			return filtered[i].StartedAt.After(filtered[j].StartedAt)
		})
	}

	if len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return filtered, nil
}

// RequestAttempts returns a realistic multi-attempt waterfall for demo mode,
// including the exact mdkj 12.7s 404 -> 哈基米 15.3s 200 (cache 6.8%) trace.
func (a *Adapter) RequestAttempts(_ context.Context, requestID string, startedAt time.Time) (*domain.RequestWaterfallResponse, error) {
	rid := strings.TrimSpace(requestID)
	base := startedAt.UTC()
	if base.IsZero() {
		base = time.Now().UTC().Add(-4 * time.Minute)
	}

	var rows []domain.RawRequestAttemptRow
	switch rid {
	case "req_01opp_mdkj404_hjm200":
		t1Start := base.Add(3400 * time.Millisecond)
		t1End := t1Start.Add(12700 * time.Millisecond)
		t2Start := t1End // +16.1s
		t2First := t2Start.Add(14100 * time.Millisecond)
		t2End := t2Start.Add(15300 * time.Millisecond)
		rows = []domain.RawRequestAttemptRow{
			{
				ReqStartedAt: base, ReqCompletedAt: t2End, ReqDurationMs: 31400, ReqTTFTMs: 30200, ReqTTFBMs: 29800,
				ReqStatus: "succeeded", ReqHTTPStatus: 200, ClientID: "cl_codex", ClientSessionID: "sess_codex_gpt54_8a91c2",
				RequestedModel: "gpt-5.4", FinalModel: "gpt-5.4",
				ReqCacheReadTokens: 13440, ReqCacheTheoreticalTokens: 197640, ReqCacheHitRatioPPM: 68000,
				ReqCostUnits: "4200000000", UserRef: "u_9f2a1c08",
				AttemptNo: 1, AttemptIndex: 0, AttemptKind: "primary",
				ProviderRef: "prov-mdkj", ProviderName: "mdkj", KeyRef: "key-mdkj-promo", KeyName: "ChatGPT【不降智特惠】", EndpointName: "openai-responses-hk",
				Result: "failed", FailureClass: "RESOURCE_NOT_FOUND", HTTPStatus: 404, UpstreamErrorKind: "model_not_found",
				CompletionStatus: "failed", HealthOutcome: "unhealthy", NextAction: "failover", RouteReason: "priority_primary",
				AttemptStartedAt: t1Start, AttemptFinishedAt: &t1End, LatencyMs: 12700,
				DeliveredToUser: false, BillToUser: false, SupplierCostUnits: "0", PlatformCostUnits: "0",
			},
			{
				ReqStartedAt: base, ReqCompletedAt: t2End, ReqDurationMs: 31400, ReqTTFTMs: 30200, ReqTTFBMs: 29800,
				ReqStatus: "succeeded", ReqHTTPStatus: 200, ClientID: "cl_codex", ClientSessionID: "sess_codex_gpt54_8a91c2",
				RequestedModel: "gpt-5.4", FinalModel: "gpt-5.4",
				ReqCacheReadTokens: 13440, ReqCacheTheoreticalTokens: 197640, ReqCacheHitRatioPPM: 68000,
				ReqCostUnits: "4200000000", UserRef: "u_9f2a1c08",
				AttemptNo: 2, AttemptIndex: 1, AttemptKind: "failover",
				ProviderRef: "prov-hajimi", ProviderName: "哈基米", KeyRef: "key-hjm-astra", KeyName: "GPT-6.3 Astra", EndpointName: "gpt-astra-us",
				Result: "succeeded", HTTPStatus: 200, CompletionStatus: "completed", HealthOutcome: "healthy",
				NextAction: "deliver", RouteReason: "failover_after_404",
				AttemptStartedAt: t2Start, FirstContentAt: &t2First, AttemptFinishedAt: &t2End,
				LatencyMs: 15300, AttemptTTFTMs: 14100, AttemptTTFBMs: 13700, TPSMilli: 54200,
				DeliveredToUser: true, BillToUser: true,
				TheoreticalCacheTokens: 197640, ActualCacheTokens: 13440, CacheGapTokens: 184200,
				SupplierCostUnits: "3480000000", PlatformCostUnits: "3480000000",
			},
		}

	case "req_01opp_timeout_60s":
		t1Start := base.Add(180 * time.Millisecond)
		t1End := t1Start.Add(60120 * time.Millisecond)
		t2Start := t1End
		t2First := t2Start.Add(8100 * time.Millisecond)
		t2End := t2Start.Add(13500 * time.Millisecond)
		rows = []domain.RawRequestAttemptRow{
			{
				ReqStartedAt: base, ReqCompletedAt: t2End, ReqDurationMs: 73800, ReqTTFTMs: 68400, ReqTTFBMs: 68100,
				ReqStatus: "succeeded", ReqHTTPStatus: 200, ClientID: "cl_claude_code", ClientSessionID: "sess_cc_sonnet_7b42e1",
				RequestedModel: "claude-sonnet-4-6", FinalModel: "claude-sonnet-4-6",
				ReqCacheReadTokens: 52600, ReqCacheTheoreticalTokens: 214600, ReqCacheHitRatioPPM: 245000,
				ReqCostUnits: "7800000000", UserRef: "u_a41e88a2",
				AttemptNo: 1, AttemptIndex: 0, AttemptKind: "primary",
				ProviderRef: "prov-anthropic-pool-a", ProviderName: "Anthropic Pool A", KeyRef: "key-anth-a1", KeyName: "anth-pool-a-01", EndpointName: "anthropic-us-east",
				Result: "failed", FailureClass: "TIMEOUT", HTTPStatus: 504, UpstreamErrorKind: "first_content_timeout",
				CompletionStatus: "timed_out", HealthOutcome: "unhealthy", NextAction: "failover", RouteReason: "session_affinity",
				AttemptStartedAt: t1Start, AttemptFinishedAt: &t1End, LatencyMs: 60120,
				DeliveredToUser: false, BillToUser: false, SupplierCostUnits: "0", PlatformCostUnits: "0",
			},
			{
				ReqStartedAt: base, ReqCompletedAt: t2End, ReqDurationMs: 73800, ReqTTFTMs: 68400, ReqTTFBMs: 68100,
				ReqStatus: "succeeded", ReqHTTPStatus: 200, ClientID: "cl_claude_code", ClientSessionID: "sess_cc_sonnet_7b42e1",
				RequestedModel: "claude-sonnet-4-6", FinalModel: "claude-sonnet-4-6",
				ReqCacheReadTokens: 52600, ReqCacheTheoreticalTokens: 214600, ReqCacheHitRatioPPM: 245000,
				ReqCostUnits: "7800000000", UserRef: "u_a41e88a2",
				AttemptNo: 2, AttemptIndex: 1, AttemptKind: "failover",
				ProviderRef: "prov-anthropic-pool-b", ProviderName: "Anthropic Pool B", KeyRef: "key-anth-b1", KeyName: "anth-pool-b-01", EndpointName: "anthropic-us-west",
				Result: "succeeded", HTTPStatus: 200, CompletionStatus: "completed", HealthOutcome: "healthy",
				NextAction: "deliver", RouteReason: "failover_after_timeout",
				AttemptStartedAt: t2Start, FirstContentAt: &t2First, AttemptFinishedAt: &t2End,
				LatencyMs: 13500, AttemptTTFTMs: 8100, AttemptTTFBMs: 7800, TPSMilli: 48600,
				DeliveredToUser: true, BillToUser: true,
				TheoreticalCacheTokens: 214600, ActualCacheTokens: 52600, CacheGapTokens: 162000,
				SupplierCostUnits: "6400000000", PlatformCostUnits: "6400000000",
			},
		}

	case "req_01opp_hedge_lost":
		t1Start := base.Add(120 * time.Millisecond)
		t2Start := base.Add(5120 * time.Millisecond) // hedge fired after 5s wait
		t2First := t2Start.Add(3120 * time.Millisecond)
		t2End := t2Start.Add(6280 * time.Millisecond)
		t1End := t1Start.Add(14800 * time.Millisecond) // slow primary finished later as hedge_lost
		rows = []domain.RawRequestAttemptRow{
			{
				ReqStartedAt: base, ReqCompletedAt: t2End, ReqDurationMs: 11400, ReqTTFTMs: 8240, ReqTTFBMs: 7900,
				ReqStatus: "succeeded", ReqHTTPStatus: 200, ClientID: "cl_codex", ClientSessionID: "sess_codex_gpt54_55d2e9",
				RequestedModel: "gpt-5.4", FinalModel: "gpt-5.4",
				ReqCacheReadTokens: 179400, ReqCacheTheoreticalTokens: 207400, ReqCacheHitRatioPPM: 865000,
				ReqCostUnits: "2900000000", UserRef: "u_e20f881b",
				AttemptNo: 1, AttemptIndex: 0, AttemptKind: "primary",
				ProviderRef: "prov-hajimi", ProviderName: "哈基米", KeyRef: "key-hjm-astra", KeyName: "GPT-6.3 Astra", EndpointName: "gpt-astra-us",
				Result: "hedge_lost", HTTPStatus: 200, CompletionStatus: "canceled_by_hedge", HealthOutcome: "slow",
				NextAction: "cancel", RouteReason: "priority_primary",
				AttemptStartedAt: t1Start, AttemptFinishedAt: &t1End, LatencyMs: 14800,
				DeliveredToUser: false, BillToUser: false,
				TheoreticalCacheTokens: 207400, ActualCacheTokens: 164000, CacheGapTokens: 43400,
				SupplierCostUnits: "1850000000", PlatformCostUnits: "1850000000",
			},
			{
				ReqStartedAt: base, ReqCompletedAt: t2End, ReqDurationMs: 11400, ReqTTFTMs: 8240, ReqTTFBMs: 7900,
				ReqStatus: "succeeded", ReqHTTPStatus: 200, ClientID: "cl_codex", ClientSessionID: "sess_codex_gpt54_55d2e9",
				RequestedModel: "gpt-5.4", FinalModel: "gpt-5.4",
				ReqCacheReadTokens: 179400, ReqCacheTheoreticalTokens: 207400, ReqCacheHitRatioPPM: 865000,
				ReqCostUnits: "2900000000", UserRef: "u_e20f881b",
				AttemptNo: 2, AttemptIndex: 1, AttemptKind: "hedge",
				ProviderRef: "prov-mdkj", ProviderName: "mdkj", KeyRef: "key-mdkj-gpt54", KeyName: "mdkj-gpt54-prime", EndpointName: "openai-responses-hk",
				Result: "succeeded", HTTPStatus: 200, CompletionStatus: "completed", HealthOutcome: "healthy",
				NextAction: "deliver", RouteReason: "hedge_after_5000ms",
				AttemptStartedAt: t2Start, FirstContentAt: &t2First, AttemptFinishedAt: &t2End,
				LatencyMs: 6280, AttemptTTFTMs: 3120, AttemptTTFBMs: 2800, TPSMilli: 62400,
				DeliveredToUser: true, BillToUser: true,
				TheoreticalCacheTokens: 207400, ActualCacheTokens: 179400, CacheGapTokens: 28000,
				SupplierCostUnits: "2300000000", PlatformCostUnits: "2300000000",
			},
		}

	case "req_01opp_lowcache_cm":
		t1Start := base.Add(90 * time.Millisecond)
		t1First := t1Start.Add(5150 * time.Millisecond)
		t1End := t1Start.Add(14810 * time.Millisecond)
		rows = []domain.RawRequestAttemptRow{
			{
				ReqStartedAt: base, ReqCompletedAt: t1End, ReqDurationMs: 14900, ReqTTFTMs: 5240, ReqTTFBMs: 4920,
				ReqStatus: "succeeded", ReqHTTPStatus: 200, ClientID: "cl_codex", ClientSessionID: "sess_codex_gpt54_4c19d7",
				RequestedModel: "gpt-5.4", FinalModel: "gpt-5.4",
				ReqCacheReadTokens: 386400, ReqCacheTheoreticalTokens: 631400, ReqCacheHitRatioPPM: 612000,
				ReqCostUnits: "5600000000", UserRef: "u_c91e4a02",
				AttemptNo: 1, AttemptIndex: 0, AttemptKind: "primary",
				ProviderRef: "prov-congming", ProviderName: "聪明API", KeyRef: "key-cm-gpt90", KeyName: "聪明·GPT稳定90缓", EndpointName: "congming-gpt-sg",
				Result: "succeeded", HTTPStatus: 200, CompletionStatus: "completed", HealthOutcome: "healthy",
				NextAction: "deliver", RouteReason: "weighted_primary",
				AttemptStartedAt: t1Start, FirstContentAt: &t1First, AttemptFinishedAt: &t1End,
				LatencyMs: 14810, AttemptTTFTMs: 5150, AttemptTTFBMs: 4830, TPSMilli: 51800,
				DeliveredToUser: true, BillToUser: true,
				TheoreticalCacheTokens: 631400, ActualCacheTokens: 386400, CacheGapTokens: 245000,
				SupplierCostUnits: "4850000000", PlatformCostUnits: "4850000000",
			},
		}

	case "req_01opp_400_pingpong":
		t1Start := base.Add(220 * time.Millisecond)
		t1End := t1Start.Add(3920 * time.Millisecond)
		t2Start := t1End
		t2First := t2Start.Add(4980 * time.Millisecond)
		t2End := t2Start.Add(11660 * time.Millisecond)
		rows = []domain.RawRequestAttemptRow{
			{
				ReqStartedAt: base, ReqCompletedAt: t2End, ReqDurationMs: 15800, ReqTTFTMs: 9120, ReqTTFBMs: 8800,
				ReqStatus: "succeeded", ReqHTTPStatus: 200, ClientID: "cl_cursor", ClientSessionID: "sess_cursor_claude_6a02f4",
				RequestedModel: "claude-sonnet-4-6", FinalModel: "claude-sonnet-4-6",
				ReqCacheReadTokens: 110400, ReqCacheTheoreticalTokens: 204400, ReqCacheHitRatioPPM: 540000,
				ReqCostUnits: "3900000000", UserRef: "u_771c3b90",
				AttemptNo: 1, AttemptIndex: 0, AttemptKind: "primary",
				ProviderRef: "prov-congming", ProviderName: "聪明API", KeyRef: "key-cm-claude", KeyName: "聪明·Claude通道", EndpointName: "congming-claude-sg",
				Result: "failed", FailureClass: "UPSTREAM_REJECTED", HTTPStatus: 400, UpstreamErrorKind: "invalid_request_error",
				CompletionStatus: "failed", HealthOutcome: "neutral_4xx", NextAction: "failover", RouteReason: "priority_primary",
				AttemptStartedAt: t1Start, AttemptFinishedAt: &t1End, LatencyMs: 3920,
				DeliveredToUser: false, BillToUser: false, SupplierCostUnits: "0", PlatformCostUnits: "0",
			},
			{
				ReqStartedAt: base, ReqCompletedAt: t2End, ReqDurationMs: 15800, ReqTTFTMs: 9120, ReqTTFBMs: 8800,
				ReqStatus: "succeeded", ReqHTTPStatus: 200, ClientID: "cl_cursor", ClientSessionID: "sess_cursor_claude_6a02f4",
				RequestedModel: "claude-sonnet-4-6", FinalModel: "claude-sonnet-4-6",
				ReqCacheReadTokens: 110400, ReqCacheTheoreticalTokens: 204400, ReqCacheHitRatioPPM: 540000,
				ReqCostUnits: "3900000000", UserRef: "u_771c3b90",
				AttemptNo: 2, AttemptIndex: 1, AttemptKind: "failover",
				ProviderRef: "prov-anthropic-pool-b", ProviderName: "Anthropic Pool B", KeyRef: "key-anth-b1", KeyName: "anth-pool-b-01", EndpointName: "anthropic-us-west",
				Result: "succeeded", HTTPStatus: 200, CompletionStatus: "completed", HealthOutcome: "healthy",
				NextAction: "deliver", RouteReason: "failover_after_400",
				AttemptStartedAt: t2Start, FirstContentAt: &t2First, AttemptFinishedAt: &t2End,
				LatencyMs: 11660, AttemptTTFTMs: 4980, AttemptTTFBMs: 4650, TPSMilli: 49100,
				DeliveredToUser: true, BillToUser: true,
				TheoreticalCacheTokens: 204400, ActualCacheTokens: 110400, CacheGapTokens: 94000,
				SupplierCostUnits: "3200000000", PlatformCostUnits: "3200000000",
			},
		}

	case "req_01opp_failover_tear":
		t1Start := base.Add(150 * time.Millisecond)
		t1End := t1Start.Add(7400 * time.Millisecond)
		t2Start := t1End
		t2First := t2Start.Add(5350 * time.Millisecond)
		t2End := t2Start.Add(16550 * time.Millisecond)
		rows = []domain.RawRequestAttemptRow{
			{
				ReqStartedAt: base, ReqCompletedAt: t2End, ReqDurationMs: 24100, ReqTTFTMs: 12900, ReqTTFBMs: 12500,
				ReqStatus: "succeeded", ReqHTTPStatus: 200, ClientID: "cl_claude_code", ClientSessionID: "sess_cc_sonnet_11e8a0",
				RequestedModel: "claude-sonnet-4-6", FinalModel: "claude-sonnet-4-6",
				ReqCacheReadTokens: 52900, ReqCacheTheoreticalTokens: 364900, ReqCacheHitRatioPPM: 145000,
				ReqCostUnits: "9100000000", UserRef: "u_f18a902d",
				AttemptNo: 1, AttemptIndex: 0, AttemptKind: "primary",
				ProviderRef: "prov-anthropic-pool-a", ProviderName: "Anthropic Pool A", KeyRef: "key-anth-a1", KeyName: "anth-pool-a-01", EndpointName: "anthropic-us-east",
				Result: "failed", FailureClass: "UPSTREAM_RATE_LIMIT", HTTPStatus: 429, UpstreamErrorKind: "rate_limit_error",
				CompletionStatus: "failed", HealthOutcome: "rate_limited", NextAction: "failover", RouteReason: "session_affinity",
				AttemptStartedAt: t1Start, AttemptFinishedAt: &t1End, LatencyMs: 7400,
				DeliveredToUser: false, BillToUser: false, SupplierCostUnits: "120000000", PlatformCostUnits: "120000000",
			},
			{
				ReqStartedAt: base, ReqCompletedAt: t2End, ReqDurationMs: 24100, ReqTTFTMs: 12900, ReqTTFBMs: 12500,
				ReqStatus: "succeeded", ReqHTTPStatus: 200, ClientID: "cl_claude_code", ClientSessionID: "sess_cc_sonnet_11e8a0",
				RequestedModel: "claude-sonnet-4-6", FinalModel: "claude-sonnet-4-6",
				ReqCacheReadTokens: 52900, ReqCacheTheoreticalTokens: 364900, ReqCacheHitRatioPPM: 145000,
				ReqCostUnits: "9100000000", UserRef: "u_f18a902d",
				AttemptNo: 2, AttemptIndex: 1, AttemptKind: "failover",
				ProviderRef: "prov-anthropic-pool-b", ProviderName: "Anthropic Pool B", KeyRef: "key-anth-b1", KeyName: "anth-pool-b-01", EndpointName: "anthropic-us-west",
				Result: "succeeded", HTTPStatus: 200, CompletionStatus: "completed", HealthOutcome: "healthy",
				NextAction: "deliver", RouteReason: "failover_after_429",
				AttemptStartedAt: t2Start, FirstContentAt: &t2First, AttemptFinishedAt: &t2End,
				LatencyMs: 16550, AttemptTTFTMs: 5350, AttemptTTFBMs: 5020, TPSMilli: 47200,
				DeliveredToUser: true, BillToUser: true,
				TheoreticalCacheTokens: 364900, ActualCacheTokens: 52900, CacheGapTokens: 312000,
				SupplierCostUnits: "7650000000", PlatformCostUnits: "7650000000",
			},
		}

	default:
		// Deterministic realistic fallback waterfall for any other demo request_id (e.g. fault session samples)
		t1Start := base.Add(240 * time.Millisecond)
		t1End := t1Start.Add(6800 * time.Millisecond)
		t2Start := t1End
		t2First := t2Start.Add(4200 * time.Millisecond)
		t2End := t2Start.Add(9600 * time.Millisecond)
		rows = []domain.RawRequestAttemptRow{
			{
				ReqStartedAt: base, ReqCompletedAt: t2End, ReqDurationMs: 16640, ReqTTFTMs: 11240, ReqTTFBMs: 10900,
				ReqStatus: "succeeded", ReqHTTPStatus: 200, ClientID: "cl_codex", ClientSessionID: "sess_demo_fallback",
				RequestedModel: "glm-5", FinalModel: "glm-5",
				ReqCacheReadTokens: 118000, ReqCacheTheoreticalTokens: 194000, ReqCacheHitRatioPPM: 608247,
				ReqCostUnits: "2100000000", UserRef: "u_b73d11e0",
				AttemptNo: 1, AttemptIndex: 0, AttemptKind: "primary",
				ProviderRef: "prov-zhipu-coding", ProviderName: "Zhipu Coding Plan", KeyRef: "key-zhipu-sub-01", KeyName: "zhipu-coding-pro-01", EndpointName: "zhipu-coding-cn",
				Result: "failed", FailureClass: "UPSTREAM_RATE_LIMIT", HTTPStatus: 429, UpstreamErrorKind: "rate_limit_exceeded",
				CompletionStatus: "failed", HealthOutcome: "rate_limited", NextAction: "failover", RouteReason: "priority_primary",
				AttemptStartedAt: t1Start, AttemptFinishedAt: &t1End, LatencyMs: 6800,
				DeliveredToUser: false, BillToUser: false, SupplierCostUnits: "0", PlatformCostUnits: "0",
			},
			{
				ReqStartedAt: base, ReqCompletedAt: t2End, ReqDurationMs: 16640, ReqTTFTMs: 11240, ReqTTFBMs: 10900,
				ReqStatus: "succeeded", ReqHTTPStatus: 200, ClientID: "cl_codex", ClientSessionID: "sess_demo_fallback",
				RequestedModel: "glm-5", FinalModel: "glm-5",
				ReqCacheReadTokens: 118000, ReqCacheTheoreticalTokens: 194000, ReqCacheHitRatioPPM: 608247,
				ReqCostUnits: "2100000000", UserRef: "u_b73d11e0",
				AttemptNo: 2, AttemptIndex: 1, AttemptKind: "failover",
				ProviderRef: "prov-zhipu-payg-a", ProviderName: "Zhipu PayG A", KeyRef: "key-zhipu-payg-a", KeyName: "zhipu-payg-01", EndpointName: "zhipu-payg-cn",
				Result: "succeeded", HTTPStatus: 200, CompletionStatus: "completed", HealthOutcome: "healthy",
				NextAction: "deliver", RouteReason: "failover_after_429",
				AttemptStartedAt: t2Start, FirstContentAt: &t2First, AttemptFinishedAt: &t2End,
				LatencyMs: 9600, AttemptTTFTMs: 4200, AttemptTTFBMs: 3900, TPSMilli: 44800,
				DeliveredToUser: true, BillToUser: true,
				TheoreticalCacheTokens: 194000, ActualCacheTokens: 118000, CacheGapTokens: 76000,
				SupplierCostUnits: "1800000000", PlatformCostUnits: "1800000000",
			},
		}
	}

	return domain.BuildRequestWaterfall(rid, "", rows), nil
}
