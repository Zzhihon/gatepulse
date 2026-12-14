package domain

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestBuildOpportunitiesPeerSampleFloorAndFallback(t *testing.T) {
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	slot := now.Add(-10 * time.Minute)

	// Model A in 24h: tiny outlier key (4 reqs, 99.5%) must NOT beat qualified key (60 reqs, 91.0%, >= 50 floor).
	buckets24h := []OpportunityBucket{
		{
			BucketAt: slot, Kind: OpportunityKindCacheTruth,
			ModelRef: "gpt-5.4", ProviderRef: "prov-tiny", ProviderName: "Tiny",
			KeyRef: "k-tiny", KeyName: "tiny-outlier", TriggerCode: "CACHE_AUDIT",
			Requests: 4, Attempts: 4, TheoreticalCacheTokens: 400_000, ActualCacheTokens: 398_000, CacheGapTokens: 2_000,
		},
		{
			BucketAt: slot, Kind: OpportunityKindCacheTruth,
			ModelRef: "gpt-5.4", ProviderRef: "prov-prime", ProviderName: "Prime",
			KeyRef: "k-prime", KeyName: "prime-01", TriggerCode: "CACHE_AUDIT",
			Requests: 60, Attempts: 60, TheoreticalCacheTokens: 6_000_000, ActualCacheTokens: 5_460_000, CacheGapTokens: 540_000,
		},
		{
			BucketAt: slot, Kind: OpportunityKindCacheTruth,
			ModelRef: "gpt-5.4", ProviderRef: "prov-lag", ProviderName: "Lag",
			KeyRef: "k-lag", KeyName: "lag-01", TriggerCode: "CACHE_AUDIT",
			Requests: 55, Attempts: 55, TheoreticalCacheTokens: 5_500_000, ActualCacheTokens: 3_575_000, CacheGapTokens: 1_925_000,
		},
	}

	resp24 := BuildOpportunities(buckets24h, "24h", "all", now)
	if len(resp24.CacheMatrix) != 1 {
		t.Fatalf("expected 1 model in cache_matrix, got %d", len(resp24.CacheMatrix))
	}
	cm24 := resp24.CacheMatrix[0]
	if cm24.BenchmarkLowSample {
		t.Fatalf("expected benchmark_low_sample=false when qualified peer reaches 50 floor")
	}
	if cm24.BestSampleCount != 60 || cm24.BestCacheHitRatio != 0.91 {
		t.Fatalf("expected k-prime (60 reqs, 91%%) as benchmark, got count=%d ratio=%v", cm24.BestSampleCount, cm24.BestCacheHitRatio)
	}
	if len(resp24.Items) != 1 || resp24.Items[0].KeyRef != "k-lag" || resp24.Items[0].ModelBestSampleCount != 60 || resp24.Items[0].BenchmarkLowSample {
		t.Fatalf("expected k-lag benchmarked against k-prime (60), got %+v", resp24.Items)
	}

	// Model B in 24h: NO key reaches 50 floor -> fallback to highest-sample key (30 reqs) with benchmark_low_sample=true.
	lowSampleBuckets := []OpportunityBucket{
		{
			BucketAt: slot, Kind: OpportunityKindCacheTruth,
			ModelRef: "claude-opus-4-6", ProviderRef: "prov-small", ProviderName: "Small",
			KeyRef: "k-small", KeyName: "small-hi", TriggerCode: "CACHE_AUDIT",
			Requests: 12, Attempts: 12, TheoreticalCacheTokens: 1_200_000, ActualCacheTokens: 1_140_000, CacheGapTokens: 60_000,
		},
		{
			BucketAt: slot, Kind: OpportunityKindCacheTruth,
			ModelRef: "claude-opus-4-6", ProviderRef: "prov-main", ProviderName: "Main",
			KeyRef: "k-main", KeyName: "main-30", TriggerCode: "CACHE_AUDIT",
			Requests: 30, Attempts: 30, TheoreticalCacheTokens: 3_000_000, ActualCacheTokens: 2_550_000, CacheGapTokens: 450_000,
		},
	}
	respLow24 := BuildOpportunities(lowSampleBuckets, "24h", "all", now)
	if len(respLow24.CacheMatrix) != 1 {
		t.Fatalf("expected 1 model, got %d", len(respLow24.CacheMatrix))
	}
	if !respLow24.CacheMatrix[0].BenchmarkLowSample || respLow24.CacheMatrix[0].BestSampleCount != 30 || respLow24.CacheMatrix[0].BestCacheHitRatio != 0.85 {
		t.Fatalf("expected fallback to highest-sample key (30 reqs, 85%%) with benchmark_low_sample=true, got %+v", respLow24.CacheMatrix[0])
	}

	// Same buckets under 6h (floor=15) -> k-main (30 >= 15) qualifies with benchmark_low_sample=false!
	resp6h := BuildOpportunities(lowSampleBuckets, "6h", "all", now)
	if resp6h.CacheMatrix[0].BenchmarkLowSample || resp6h.CacheMatrix[0].BestSampleCount != 30 {
		t.Fatalf("expected 6h floor=15 to qualify k-main (30), got %+v", resp6h.CacheMatrix[0])
	}

	// Same buckets under 1h (floor=10) -> k-small (12 >= 10, 95%) qualifies over k-main (85%)!
	resp1h := BuildOpportunities(lowSampleBuckets, "1h", "all", now)
	if resp1h.CacheMatrix[0].BenchmarkLowSample || resp1h.CacheMatrix[0].BestSampleCount != 12 || resp1h.CacheMatrix[0].BestCacheHitRatio != 0.95 {
		t.Fatalf("expected 1h floor=10 to qualify k-small (12, 95%%), got %+v", resp1h.CacheMatrix[0])
	}
}

func TestBuildOpportunitiesMarginInversionMidstreamAndCompanionViews(t *testing.T) {
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	slot := now.Add(-10 * time.Minute)

	buckets := []OpportunityBucket{
		{
			BucketAt: slot, Kind: OpportunityKindDeliveredCostAnchor,
			ModelRef: "_all", ProviderRef: "_all", ProviderName: "_all", KeyRef: "_all", KeyName: "_all",
			TriggerCode: "PRIMARY_DELIVERED", Requests: 300, Attempts: 340, AffectedUsers: 15,
			FailoverRequests: 20, WastedWaitMs: 420_000, DeliveredCostUnits: Units("1000000000000"), UserPaidCostUnits: Units("1300000000000"),
		},
		// Benchmark key (healthy, no subsidy)
		{
			BucketAt: slot, Kind: OpportunityKindCacheTruth,
			ModelRef: "gpt-5.4", ProviderRef: "prov-mdkj", ProviderName: "mdkj",
			KeyRef: "k-mdkj", KeyName: "mdkj-prime", TriggerCode: "CACHE_AUDIT",
			Requests: 100, Attempts: 100, TheoreticalCacheTokens: 10_000_000, ActualCacheTokens: 9_300_000, CacheGapTokens: 700_000,
			UserBilledCacheTokens: 9_300_000, GuaranteeAppliedRequests: 0,
			DeliveredCostUnits: Units("400000000000"), PlatformCostUnits: ZeroUnits, UserPaidCostUnits: Units("500000000000"),
		},
		// Margin-inverted guarantee key: actual 49.3%, user billed 90.9%, subsidy $25 > user paid $20 -> margin_inverted=true
		{
			BucketAt: slot, Kind: OpportunityKindCacheTruth,
			ModelRef: "gpt-5.4", ProviderRef: "prov-cm", ProviderName: "聪明API",
			KeyRef: "k-cm", KeyName: "聪明·保底90缓", TriggerCode: "CACHE_AUDIT",
			Requests: 80, Attempts: 80, AffectedUsers: 12, SevereTearRequests: 15, SumTTFTMs: 320_000,
			TheoreticalCacheTokens: 10_000_000, ActualCacheTokens: 4_930_000, CacheGapTokens: 5_070_000,
			UserBilledCacheTokens: 9_090_000, GuaranteeAppliedRequests: 64,
			DeliveredCostUnits: Units("450000000000"), // $45 supplier
			PlatformCostUnits:  Units("250000000000"), // $25 subsidy
			UserPaidCostUnits:  Units("200000000000"), // $20 user paid
		},
		// Moderate subsidy key (NOT margin inverted: $1 subsidy on $10 user paid = 10% < 50%)
		{
			BucketAt: slot, Kind: OpportunityKindCacheTruth,
			ModelRef: "gpt-5.4", ProviderRef: "prov-hjm", ProviderName: "哈基米",
			KeyRef: "k-hjm", KeyName: "hjm-01", TriggerCode: "CACHE_AUDIT",
			Requests: 60, Attempts: 60, TheoreticalCacheTokens: 6_000_000, ActualCacheTokens: 4_800_000, CacheGapTokens: 1_200_000,
			UserBilledCacheTokens: 5_100_000, GuaranteeAppliedRequests: 6,
			DeliveredCostUnits: Units("80000000000"), PlatformCostUnits: Units("10000000000"), UserPaidCostUnits: Units("100000000000"),
		},
		// Second model on prov-cm (gives prov-cm 2 distinct models -> appears in provider_cross_model!)
		{
			BucketAt: slot, Kind: OpportunityKindRejectedPingpong,
			ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-cm", ProviderName: "聪明API",
			KeyRef: "k-cm-c", KeyName: "聪明·Claude", TriggerCode: "400_UPSTREAM_REJECTED",
			Requests: 12, Attempts: 12, AffectedUsers: 5, WastedWaitMs: 48_000, MaxWaitMs: 5_200,
		},
		// Midstream retry on prov-hjm second model (gives prov-hjm 2 distinct models too!)
		{
			BucketAt: slot, Kind: OpportunityKindMidstreamRetry,
			ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-hjm", ProviderName: "哈基米",
			KeyRef: "k-hjm-c", KeyName: "hjm-claude", TriggerCode: "midstream_retry",
			Requests: 6, Attempts: 7, AffectedUsers: 4, WastedWaitMs: 91_000, MaxWaitMs: 18_500,
		},
		// Client protocol rows
		{
			BucketAt: slot, Kind: OpportunityKindClientProtocol,
			ModelRef: "cl_opencode", ProviderRef: "openai_chat->anthropic", ProviderName: "openai_chat->anthropic",
			KeyRef: "converted", KeyName: "converted", TriggerCode: "CLIENT_PROTO",
			Requests: 50, Attempts: 4, AffectedUsers: 6, FailoverRequests: 2, SevereTearRequests: 5,
			WastedWaitMs: 25_000, MaxWaitMs: 95_000, SumTTFTMs: 120_000,
			TheoreticalCacheTokens: 2_000_000, ActualCacheTokens: 1_160_000, CacheGapTokens: 840_000,
			UserPaidCostUnits: Units("35000000000"),
		},
		// Failover pair row
		{
			BucketAt: slot, Kind: OpportunityKindFailoverPair,
			ModelRef: "gpt-5.4", ProviderRef: "prov-mdkj->prov-hjm", ProviderName: "mdkj → 哈基米",
			KeyRef: "RESOURCE_NOT_FOUND", KeyName: "hjm-01", TriggerCode: "FAILOVER_PAIR",
			Requests: 14, Attempts: 14, AffectedUsers: 5, WastedWaitMs: 177_800, MaxWaitMs: 14_500,
			TheoreticalCacheTokens: 2_000_000, ActualCacheTokens: 200_000, CacheGapTokens: 1_800_000,
		},
	}

	resp := BuildOpportunities(buckets, "24h", "all", now)

	// Summary additive fields
	if resp.Summary.TotalCacheSubsidyUSD != 26.0 {
		t.Fatalf("expected total_cache_subsidy_usd=26.0, got %v", resp.Summary.TotalCacheSubsidyUSD)
	}
	if resp.Summary.MarginInvertedKeysCount != 1 {
		t.Fatalf("expected margin_inverted_keys_count=1, got %d", resp.Summary.MarginInvertedKeysCount)
	}
	if resp.Summary.MidstreamRetryCount != 7 {
		t.Fatalf("expected midstream_retry_count=7, got %d", resp.Summary.MidstreamRetryCount)
	}
	if resp.Summary.FailoverPairsCount != 1 {
		t.Fatalf("expected failover_pairs_count=1, got %d", resp.Summary.FailoverPairsCount)
	}

	// Cache matrix margin inversion & subsidy
	cm := resp.CacheMatrix[0]
	if cm.TotalSubsidyUSD != 26.0 {
		t.Fatalf("expected model total_subsidy_usd=26.0, got %v", cm.TotalSubsidyUSD)
	}
	var cmKeyRow *CacheTruthKeyRow
	for i := range cm.Keys {
		if cm.Keys[i].KeyRef == "k-cm" {
			cmKeyRow = &cm.Keys[i]
		}
		if cm.Keys[i].KeyRef == "k-hjm" && cm.Keys[i].MarginInverted {
			t.Fatalf("k-hjm (10%% subsidy/user_paid) should NOT be margin_inverted")
		}
	}
	if cmKeyRow == nil || !cmKeyRow.MarginInverted || cmKeyRow.UserBilledCacheRatio != 0.909 ||
		cmKeyRow.GuaranteeAppliedRequests != 64 || cmKeyRow.GuaranteeAppliedRatio != 0.8 ||
		cmKeyRow.PlatformSubsidyUSD != 25.0 || cmKeyRow.SupplierCostUSD != 45.0 || cmKeyRow.UserPaidUSD != 20.0 {
		t.Fatalf("unexpected margin-inverted key row: %+v", cmKeyRow)
	}

	// Midstream retry item & exact prescription
	var midItem, cacheItem *OpportunityItem
	for i := range resp.Items {
		if resp.Items[i].Kind == OpportunityKindMidstreamRetry {
			midItem = &resp.Items[i]
		}
		if resp.Items[i].Kind == OpportunityKindCacheTruth && resp.Items[i].KeyRef == "k-cm" {
			cacheItem = &resp.Items[i]
		}
	}
	if midItem == nil || midItem.TaxType != "wait" ||
		midItem.Prescription != "流中重试无网关调参旋钮，建议下调该密钥权重或联系上游核查长流断连" {
		t.Fatalf("unexpected midstream_retry item: %+v", midItem)
	}
	if cacheItem == nil || !cacheItem.MarginInverted || cacheItem.PlatformSubsidyUSD != 25.0 || !strings.Contains(cacheItem.QuantifiedBill, "毛利倒挂") {
		t.Fatalf("unexpected margin-inverted cache_truth item: %+v", cacheItem)
	}

	// Client protocols
	if len(resp.ClientProtocols) != 1 || resp.ClientProtocols[0].ClientID != "cl_opencode" ||
		!resp.ClientProtocols[0].Converted || resp.ClientProtocols[0].InProtocol != "openai_chat" ||
		resp.ClientProtocols[0].OutProtocol != "anthropic" || resp.ClientProtocols[0].FailureRatio != 0.08 ||
		resp.ClientProtocols[0].AvgTTFBMs != 500 || resp.ClientProtocols[0].AvgTTFTMs != 2400 ||
		resp.ClientProtocols[0].CacheHitRatio != 0.58 || resp.ClientProtocols[0].UserPaidUSD != 3.5 {
		t.Fatalf("unexpected client_protocols: %+v", resp.ClientProtocols)
	}

	// Failover pairs
	if len(resp.FailoverPairs) != 1 || resp.FailoverPairs[0].PairLabel != "mdkj → 哈基米" ||
		resp.FailoverPairs[0].PrimaryFailureClass != "RESOURCE_NOT_FOUND" || resp.FailoverPairs[0].AvgWaitMs != 12700 ||
		resp.FailoverPairs[0].CacheHitRatio != 0.10 {
		t.Fatalf("unexpected failover_pairs: %+v", resp.FailoverPairs)
	}

	// Provider cross-model (>= 2 distinct models): prov-cm & prov-hjm present, prov-mdkj absent
	if len(resp.ProviderCrossModel) != 2 {
		t.Fatalf("expected 2 cross-model providers, got %+v", resp.ProviderCrossModel)
	}
	for _, p := range resp.ProviderCrossModel {
		if p.AffectedModelsCount < 2 {
			t.Fatalf("expected >=2 models on cross-model row: %+v", p)
		}
	}

	// Margin inversion threshold boundary checks
	if isMarginInverted(0.05, 0.0) {
		t.Fatalf("subsidy=0.05 must NOT trigger margin_inverted (>0.05 required)")
	}
	if !isMarginInverted(0.06, 0.0) {
		t.Fatalf("subsidy=0.06 with userPaid=0 MUST trigger margin_inverted")
	}
	if !isMarginInverted(0.50, 1.00) {
		t.Fatalf("subsidy/userPaid == 0.50 MUST trigger margin_inverted")
	}
	if isMarginInverted(0.49, 1.00) {
		t.Fatalf("subsidy/userPaid == 0.49 must NOT trigger margin_inverted")
	}
}

func TestBuildLocalP0InsightsAndVIPDegradationGate(t *testing.T) {
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	slot1 := now.Add(-20 * time.Minute)
	slot2 := now.Add(-10 * time.Minute)

	// V1-only buckets -> returns (nil, false)
	v1Only := []OpportunityBucket{
		{BucketAt: slot1, Kind: OpportunityKindCacheTruth, ModelRef: "gpt-5.4", ProviderRef: "p1", Requests: 10},
	}
	if ins, ok := BuildLocalP0Insights(v1Only, now, time.Hour); ok || ins != nil {
		t.Fatalf("expected (nil, false) for v1-only buckets, got ok=%v ins=%+v", ok, ins)
	}

	buckets := []OpportunityBucket{
		{
			BucketAt: slot1, Kind: OpportunityKindDeliveredCostAnchor,
			Requests: 100, Attempts: 118, FailoverRequests: 10,
			DeliveredCostUnits: Units("500000000000"), UserPaidCostUnits: Units("700000000000"),
		},
		{
			BucketAt: slot1, Kind: OpportunityKindClientProtocol,
			ModelRef: "cl_codex", ProviderRef: "openai_responses->openai_responses", KeyRef: "native",
			Requests: 80, Attempts: 2, FailoverRequests: 1,
			WastedWaitMs: 32_000, MaxWaitMs: 96_000, SumTTFTMs: 128_000,
			TheoreticalCacheTokens: 4_000_000, ActualCacheTokens: 3_600_000, CacheGapTokens: 400_000,
			UserPaidCostUnits: Units("500000000000"),
		},
		{
			BucketAt: slot2, Kind: OpportunityKindClientProtocol,
			ModelRef: "cl_opencode", ProviderRef: "openai_chat->anthropic", KeyRef: "converted",
			Requests: 20, Attempts: 2, FailoverRequests: 1,
			WastedWaitMs: 12_000, MaxWaitMs: 40_000, SumTTFTMs: 52_000,
			TheoreticalCacheTokens: 1_000_000, ActualCacheTokens: 600_000, CacheGapTokens: 400_000,
			UserPaidCostUnits: Units("200000000000"),
		},
		{
			BucketAt: slot1, Kind: OpportunityKindCacheTruth,
			ModelRef: "gpt-5.4", ProviderRef: "prov-a", ProviderName: "Pool A", KeyRef: "k1",
			Requests: 50, Attempts: 50, FailoverRequests: 5,
			TheoreticalCacheTokens: 5_000_000, ActualCacheTokens: 4_200_000, CacheGapTokens: 800_000, FailoverGapTokens: 300_000,
			DeliveredCostUnits: Units("400000000000"),
		},
		{
			BucketAt: slot1, Kind: OpportunityKindHedgeSunkCost,
			ModelRef: "gpt-5.4", ProviderRef: "prov-hjm", ProviderName: "哈基米", KeyRef: "k2", TriggerCode: "HEDGE_LOST",
			Requests: 8, Attempts: 8, SunkCostUnits: Units("40000000000"),
		},
		// VIP 1: degraded by failure_ratio >= 0.05 (3/40 = 7.5%)
		{
			BucketAt: slot1, Kind: OpportunityKindVIP5m,
			ModelRef: "u_vip1", ProviderRef: "org_1", ProviderName: "cl_codex", KeyRef: "gpt-5.4",
			KeyName: "sess_fail_1", TriggerCode: "req_fail_1",
			Requests: 40, Attempts: 3, FailoverRequests: 0, SevereTearRequests: 0,
			SumTTFTMs: 80_000, MaxWaitMs: 5_000, UserPaidCostUnits: Units("300000000000"),
		},
		// VIP 2: degraded by interrupted >= 2 (0 failures, 2 interrupted)
		{
			BucketAt: slot2, Kind: OpportunityKindVIP5m,
			ModelRef: "u_vip2", ProviderRef: "org_2", ProviderName: "cl_claude_code", KeyRef: "claude-sonnet-4-6",
			KeyName: "sess_intr_2", TriggerCode: "req_intr_2",
			Requests: 50, Attempts: 0, FailoverRequests: 2, SevereTearRequests: 0,
			SumTTFTMs: 100_000, MaxWaitMs: 6_000, UserPaidCostUnits: Units("200000000000"),
		},
		// VIP 3: degraded by slow_30s_ratio >= 0.20 (4/20 = 20%, 0 failures, 0 interrupted)
		{
			BucketAt: slot2, Kind: OpportunityKindVIP5m,
			ModelRef: "u_vip3", ProviderRef: "org_3", ProviderName: "cl_opencode", KeyRef: "glm-5",
			Requests: 20, Attempts: 0, FailoverRequests: 0, SevereTearRequests: 4,
			SumTTFTMs: 240_000, MaxWaitMs: 36_000, UserPaidCostUnits: Units("100000000000"),
		},
		// VIP 4: thinking model user with 18s avg TTFT (0 slow>=30s, 1% failure, 1 interrupted) -> HEALTHY!
		{
			BucketAt: slot2, Kind: OpportunityKindVIP5m,
			ModelRef: "u_vip4", ProviderRef: "org_4", ProviderName: "cl_codex", KeyRef: "gpt-5.4",
			Requests: 100, Attempts: 1, FailoverRequests: 1, SevereTearRequests: 0,
			SumTTFTMs: 1_800_000, MaxWaitMs: 22_000, UserPaidCostUnits: Units("100000000000"),
		},
	}

	ins, ok := BuildLocalP0Insights(buckets, now, time.Hour)
	if !ok || ins == nil {
		t.Fatalf("expected valid local P0Insights")
	}

	if ins.FanoutTax.LLMRequests != 100 || ins.FanoutTax.HedgeLostAttempts != 8 || ins.FanoutTax.TotalClientCredits != "70.00" {
		t.Fatalf("unexpected local FanoutTax: %+v", ins.FanoutTax)
	}
	if len(ins.FanoutTax.TopCostLeaks) != 1 || ins.FanoutTax.TopCostLeaks[0].ProviderRef != "prov-hjm" || ins.FanoutTax.TopCostLeaks[0].UndeliveredSupplierCredits != "4.00" {
		t.Fatalf("unexpected TopCostLeaks: %+v", ins.FanoutTax.TopCostLeaks)
	}
	if ins.CacheTearing.CacheGapTokens != 800_000 || ins.CacheTearing.ConvertedRatio != 0.2 || ins.CacheTearing.ConvertedGapTokens != 400_000 {
		t.Fatalf("unexpected CacheTearing: %+v", ins.CacheTearing)
	}
	if ins.SilentDegradation.TotalLLMRequests != 100 || ins.SilentDegradation.AvgTTFBMs != 440 || ins.SilentDegradation.AvgPrefillQueueMs != 1360 {
		t.Fatalf("unexpected SilentDegradation: %+v", ins.SilentDegradation)
	}
	if len(ins.SilentDegradation.TopClients) != 2 || len(ins.SilentDegradation.ProtocolConversions) != 1 {
		t.Fatalf("unexpected TopClients/ProtocolConversions: %+v", ins.SilentDegradation)
	}
	if ins.VIPImpact.DegradedVIPCount != 3 || len(ins.VIPImpact.VIPs) != 4 {
		t.Fatalf("expected 3 degraded VIPs (fail/intr/slow30s) and 1 healthy thinking-model VIP, got count=%d vips=%+v", ins.VIPImpact.DegradedVIPCount, ins.VIPImpact.VIPs)
	}
	// Degraded spend = (30 + 20 + 10) / 70 = 0.8571
	if math.Abs(ins.VIPImpact.RevenueAtRiskRatio-0.8571) > 0.001 {
		t.Fatalf("expected revenue_at_risk_ratio ~0.8571, got %v", ins.VIPImpact.RevenueAtRiskRatio)
	}
	if ins.VIPImpact.VIPs[0].VIPRef != "VIP-01" || ins.VIPImpact.VIPs[0].LatestFailedSessionID != "sess_fail_1" {
		t.Fatalf("unexpected VIP-01: %+v", ins.VIPImpact.VIPs[0])
	}
}

func TestEvaluateTuningImpactVerdictsAndCollectingGate(t *testing.T) {
	applied := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

	cpWait := TuningCheckpoint{
		ID: "tune_1", AppliedAt: applied, ScopeKind: TuningScopeKeyModel,
		OpportunityKind: OpportunityKindRejectedPingpong,
		ModelRef: "gpt-5.4", ProviderRef: "prov-mdkj", KeyRef: "k-promo", TriggerCode: "404_RESOURCE_NOT_FOUND",
		ActionLabel: "移除无效模型映射",
	}
	beforeWait := []OpportunityBucket{
		{
			BucketAt: applied.Add(-2 * time.Hour), Kind: OpportunityKindRejectedPingpong,
			ModelRef: "gpt-5.4", ProviderRef: "prov-mdkj", KeyRef: "k-promo", TriggerCode: "404_RESOURCE_NOT_FOUND",
			Requests: 20, Attempts: 20, WastedWaitMs: 240_000, // 120s/hr over 2h
		},
	}

	// 1. Collecting when afterHours < 0.25
	impCollect := EvaluateTuningImpact(cpWait, beforeWait, beforeWait, 2.0, 0.15)
	if impCollect.Verdict != TuningVerdictCollecting || !strings.Contains(impCollect.SummaryText, "采集中") {
		t.Fatalf("expected collecting verdict for <15m afterHours, got %+v", impCollect)
	}

	// 2. Improved when wait drops to 0 (while store has non-matching live traffic)
	afterWaitZero := []OpportunityBucket{
		{BucketAt: applied.Add(30 * time.Minute), Kind: OpportunityKindDeliveredCostAnchor, Requests: 100},
	}
	impImproved := EvaluateTuningImpact(cpWait, beforeWait, afterWaitZero, 2.0, 2.0)
	if impImproved.Verdict != TuningVerdictImproved || impImproved.WaitDeltaPct != -100.0 || !strings.Contains(impImproved.SummaryText, "已见效") {
		t.Fatalf("expected improved verdict (-100%% wait), got %+v", impImproved)
	}

	// 3. Regressed when wait jumps +50%
	afterWaitWorse := []OpportunityBucket{
		{
			BucketAt: applied.Add(time.Hour), Kind: OpportunityKindRejectedPingpong,
			ModelRef: "gpt-5.4", ProviderRef: "prov-mdkj", KeyRef: "k-promo", TriggerCode: "404_RESOURCE_NOT_FOUND",
			Requests: 30, Attempts: 30, WastedWaitMs: 360_000, // 180s/hr over 2h -> +50%
		},
	}
	impRegressed := EvaluateTuningImpact(cpWait, beforeWait, afterWaitWorse, 2.0, 2.0)
	if impRegressed.Verdict != TuningVerdictRegressed || impRegressed.WaitDeltaPct != 50.0 {
		t.Fatalf("expected regressed verdict (+50%% wait), got %+v", impRegressed)
	}

	// 4. Cache truth improvement (+20pp cache hit and -80% subsidy)
	cpCache := TuningCheckpoint{
		ID: "tune_2", AppliedAt: applied, ScopeKind: TuningScopeKeyModel,
		OpportunityKind: OpportunityKindCacheTruth,
		ModelRef: "gpt-5.4", ProviderRef: "prov-cm", KeyRef: "k-cm", ActionLabel: "下调低缓密钥权重",
	}
	beforeCache := []OpportunityBucket{
		{
			BucketAt: applied.Add(-2 * time.Hour), Kind: OpportunityKindCacheTruth,
			ModelRef: "gpt-5.4", ProviderRef: "prov-cm", KeyRef: "k-cm",
			Requests: 40, TheoreticalCacheTokens: 4_000_000, ActualCacheTokens: 2_000_000, CacheGapTokens: 2_000_000,
			PlatformCostUnits: Units("100000000000"), // $10 -> $5/hr
		},
	}
	afterCache := []OpportunityBucket{
		{
			BucketAt: applied.Add(time.Hour), Kind: OpportunityKindCacheTruth,
			ModelRef: "gpt-5.4", ProviderRef: "prov-cm", KeyRef: "k-cm",
			Requests: 40, TheoreticalCacheTokens: 4_000_000, ActualCacheTokens: 2_800_000, CacheGapTokens: 1_200_000,
			PlatformCostUnits: Units("20000000000"), // $2 -> $1/hr
		},
	}
	impCache := EvaluateTuningImpact(cpCache, beforeCache, afterCache, 2.0, 2.0)
	if impCache.Verdict != TuningVerdictImproved || impCache.CacheDeltaPP != 20.0 || impCache.CostDeltaPct != -80.0 {
		t.Fatalf("expected improved cache verdict (+20pp, -80%% subsidy), got %+v", impCache)
	}
}
