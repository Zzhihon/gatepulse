package domain

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestUnitsToUSDAndDetailURL(t *testing.T) {
	if got := UnitsToUSD("10000000000"); math.Abs(got-1.0) > 1e-12 {
		t.Fatalf("expected 1.0 USD, got %v", got)
	}
	if got := UnitsToUSD("683000000000.000"); math.Abs(got-68.3) > 1e-9 {
		t.Fatalf("expected 68.3 USD, got %v", got)
	}
	if got := UnitsToUSD("215000000"); math.Abs(got-0.0215) > 1e-12 {
		t.Fatalf("expected 0.0215 USD, got %v", got)
	}
	if got := UnitsToUSD(""); got != 0 {
		t.Fatalf("expected 0 for empty string, got %v", got)
	}
	if got := UnitsToUSD("not-a-number"); got != 0 {
		t.Fatalf("expected 0 for invalid string, got %v", got)
	}

	if got := BuildGatewayDetailURL("https://ccx.autobits.cc/admin/logs?req={request_id}", "req_abc-123"); got != "https://ccx.autobits.cc/admin/logs?req=req_abc-123" {
		t.Fatalf("unexpected detail url: %q", got)
	}
	if got := BuildGatewayDetailURL("javascript:alert(1)/{request_id}", "req_1"); got != "" {
		t.Fatalf("expected non-http template rejected, got %q", got)
	}
	if got := BuildGatewayDetailURL("", "req_1"); got != "" {
		t.Fatalf("expected empty template to return empty string, got %q", got)
	}
}

func TestBuildOpportunitiesPeerBenchmarkingAndNarratives(t *testing.T) {
	now := time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC)
	slot1 := now.Add(-15 * time.Minute)
	slot2 := now.Add(-10 * time.Minute)

	buckets := []OpportunityBucket{
		// Delivered anchor across 2 x 5m slots (= 10m -> 0.17h coverage)
		{
			BucketAt: slot1, Kind: OpportunityKindDeliveredCostAnchor,
			ModelRef: "_all", ProviderRef: "_all", ProviderName: "_all", KeyRef: "_all", KeyName: "_all",
			TriggerCode: "PRIMARY_DELIVERED", Requests: 200, FailoverRequests: 14, AffectedUsers: 9,
			WastedWaitMs: 1_500_000, DeliveredCostUnits: Units("5000000000000"), // $500
		},
		{
			BucketAt: slot2, Kind: OpportunityKindDeliveredCostAnchor,
			ModelRef: "_all", ProviderRef: "_all", ProviderName: "_all", KeyRef: "_all", KeyName: "_all",
			TriggerCode: "PRIMARY_DELIVERED", Requests: 220, FailoverRequests: 16, AffectedUsers: 12,
			WastedWaitMs: 1_700_000, DeliveredCostUnits: Units("5000000000000"), // +$500 -> $1000
		},
		// Cache truth: gpt-5.4 peer benchmark (mdkj 92.8% vs 聪明 64.9% native low-cache vs 哈基米 74.0% failover tearing)
		{
			BucketAt: slot1, Kind: OpportunityKindCacheTruth,
			ModelRef: "gpt-5.4", ProviderRef: "prov-mdkj", ProviderName: "mdkj",
			KeyRef: "k-mdkj", KeyName: "mdkj-prime", TriggerCode: "CACHE_AUDIT",
			Requests: 100, Attempts: 100, AffectedUsers: 10, SumTTFTMs: 180_000,
			TheoreticalCacheTokens: 10_000_000, ActualCacheTokens: 9_280_000, CacheGapTokens: 720_000, FailoverGapTokens: 20_000,
		},
		{
			BucketAt: slot1, Kind: OpportunityKindCacheTruth,
			ModelRef: "gpt-5.4", ProviderRef: "prov-cm", ProviderName: "聪明API",
			KeyRef: "k-cm", KeyName: "聪明·GPT稳定90缓", TriggerCode: "CACHE_AUDIT",
			Requests: 80, Attempts: 80, AffectedUsers: 8, FailoverRequests: 2, SevereTearRequests: 12, SumTTFTMs: 360_000,
			TheoreticalCacheTokens: 10_000_000, ActualCacheTokens: 6_490_000, CacheGapTokens: 3_510_000, FailoverGapTokens: 150_000,
		},
		{
			BucketAt: slot2, Kind: OpportunityKindCacheTruth,
			ModelRef: "gpt-5.4", ProviderRef: "prov-hjm", ProviderName: "哈基米",
			KeyRef: "k-hjm", KeyName: "GPT-6.3 Astra", TriggerCode: "CACHE_AUDIT",
			Requests: 40, Attempts: 40, AffectedUsers: 6, FailoverRequests: 28, SevereTearRequests: 9, SumTTFTMs: 200_000,
			TheoreticalCacheTokens: 5_000_000, ActualCacheTokens: 3_700_000, CacheGapTokens: 1_300_000, FailoverGapTokens: 980_000,
		},
		// Timeout switch
		{
			BucketAt: slot1, Kind: OpportunityKindTimeoutSwitch,
			ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-anth-a", ProviderName: "Anthropic Pool A",
			KeyRef: "k-anth-a", KeyName: "anth-a-01", TriggerCode: "TIMEOUT",
			Requests: 20, Attempts: 20, AffectedUsers: 7, WastedWaitMs: 1_200_000, MaxWaitMs: 61_000,
		},
		// Rejected pingpong: 404 vs 400
		{
			BucketAt: slot1, Kind: OpportunityKindRejectedPingpong,
			ModelRef: "gpt-5.4", ProviderRef: "prov-mdkj", ProviderName: "mdkj",
			KeyRef: "k-mdkj-404", KeyName: "ChatGPT【不降智特惠】", TriggerCode: "404_RESOURCE_NOT_FOUND",
			Requests: 15, Attempts: 15, AffectedUsers: 5, WastedWaitMs: 190_500, MaxWaitMs: 14_000,
		},
		{
			BucketAt: slot2, Kind: OpportunityKindRejectedPingpong,
			ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-cm", ProviderName: "聪明API",
			KeyRef: "k-cm-400", KeyName: "聪明·Claude", TriggerCode: "400_UPSTREAM_REJECTED",
			Requests: 25, Attempts: 25, AffectedUsers: 6, WastedWaitMs: 95_000, MaxWaitMs: 4_800,
		},
		// Serial retry wait
		{
			BucketAt: slot2, Kind: OpportunityKindSerialRetryWait,
			ModelRef: "glm-5", ProviderRef: "prov-zhipu", ProviderName: "Zhipu Coding Plan",
			KeyRef: "k-zhipu", KeyName: "zhipu-01", TriggerCode: "UPSTREAM_RATE_LIMIT",
			Requests: 18, Attempts: 36, AffectedUsers: 8, WastedWaitMs: 240_000, MaxWaitMs: 12_000,
		},
		// Hedge sunk cost ($50 on $1000 delivered -> 5% share)
		{
			BucketAt: slot2, Kind: OpportunityKindHedgeSunkCost,
			ModelRef: "gpt-5.4", ProviderRef: "prov-hjm", ProviderName: "哈基米",
			KeyRef: "k-hjm", KeyName: "GPT-6.3 Astra", TriggerCode: "HEDGE_LOST",
			Requests: 300, Attempts: 300, AffectedUsers: 11, WastedWaitMs: 2_400_000, MaxWaitMs: 15_000,
			SunkCostUnits: Units("500000000000"), PlatformCostUnits: Units("500000000000"),
		},
	}

	resp := BuildOpportunities(buckets, "24h", "all", now)

	// Coverage: 2 distinct 5m slots -> 10m -> 0.17h
	if resp.BucketCoverageHours != 0.17 {
		t.Fatalf("expected bucket_coverage_hours=0.17, got %v", resp.BucketCoverageHours)
	}
	// Summary checks
	if resp.Summary.RecoverableWaitMs != 3_200_000 || resp.Summary.Affected200Requests != 30 || resp.Summary.AffectedUsers != 12 {
		t.Fatalf("unexpected wait summary: %+v", resp.Summary)
	}
	if resp.Summary.HedgeSunkCostUSD != 50 || resp.Summary.DeliveredPrimaryCostUSD != 1000 || resp.Summary.HedgeCostShare != 0.05 {
		t.Fatalf("unexpected hedge summary: %+v", resp.Summary)
	}
	if resp.Summary.LowCacheKeysCount != 2 {
		t.Fatalf("expected 2 low-cache keys (聪明 & 哈基米), got %d", resp.Summary.LowCacheKeysCount)
	}

	// Cache matrix check: gpt-5.4 spread = 92.8 - 64.9 = 27.9pp
	if len(resp.CacheMatrix) != 1 || resp.CacheMatrix[0].ModelRef != "gpt-5.4" || resp.CacheMatrix[0].SpreadPP != 27.9 {
		t.Fatalf("unexpected cache_matrix: %+v", resp.CacheMatrix)
	}
	if len(resp.CacheMatrix[0].Keys) != 3 || resp.CacheMatrix[0].Keys[0].KeyRef != "k-mdkj" || resp.CacheMatrix[0].Keys[0].DeltaFromBestPP != 0 {
		t.Fatalf("expected mdkj ranked first as best peer, got %+v", resp.CacheMatrix[0].Keys)
	}

	// Verify all 7 non-benchmark items emitted (mdkj best benchmark key must NOT emit as an issue!)
	byKey := make(map[string]OpportunityItem)
	for _, it := range resp.Items {
		byKey[it.Kind+"|"+it.KeyRef+"|"+it.TriggerCode] = it
	}
	if _, leaked := byKey["cache_truth|k-mdkj|CACHE_AUDIT"]; leaked {
		t.Fatalf("healthy benchmark key k-mdkj should not be emitted as an opportunity")
	}

	// 1. Native low-cache narrative
	nativeLow, ok := byKey["cache_truth|k-cm|CACHE_AUDIT"]
	if !ok {
		t.Fatalf("missing native low-cache item for k-cm")
	}
	if nativeLow.CacheGapPP != 27.9 || nativeLow.ModelBestCacheRatio != 0.928 || !strings.Contains(nativeLow.ModelBestKeyLabel, "mdkj") {
		t.Fatalf("unexpected peer benchmark fields on k-cm: %+v", nativeLow)
	}
	if !strings.Contains(nativeLow.Headline, "该密钥实测缓存显著低于同模型最优通道") || !strings.Contains(nativeLow.QuantifiedBill, "mdkj") {
		t.Fatalf("unexpected native low-cache narrative: headline=%q bill=%q", nativeLow.Headline, nativeLow.QuantifiedBill)
	}

	// 2. Failover-induced cache tearing narrative
	tearItem, ok := byKey["cache_truth|k-hjm|CACHE_AUDIT"]
	if !ok {
		t.Fatalf("missing failover cache-tearing item for k-hjm")
	}
	if !strings.Contains(tearItem.Headline, "故障切换引发缓存撕裂") || !strings.Contains(tearItem.Prescription, "mdkj") {
		t.Fatalf("unexpected failover tearing narrative: headline=%q prescription=%q", tearItem.Headline, tearItem.Prescription)
	}

	// 3. Timeout switch narrative: cites first_content_ms, routing.hedge.wait, streaming & same-group precondition + hedge cost tradeoff
	toItem, ok := byKey["timeout_switch|k-anth-a|TIMEOUT"]
	if !ok {
		t.Fatalf("missing timeout_switch item")
	}
	if !strings.Contains(toItem.Prescription, "executor.timeout.first_content_ms") ||
		!strings.Contains(toItem.Prescription, "routing.hedge.wait") ||
		!strings.Contains(toItem.Prescription, "流式") ||
		!strings.Contains(toItem.Prescription, "同分组") ||
		!strings.Contains(toItem.TradeoffNote, "hedge_lost") {
		t.Fatalf("timeout_switch narrative missing required specifics: rx=%q tradeoff=%q", toItem.Prescription, toItem.TradeoffNote)
	}

	// 4. Rejected pingpong 404 vs 400 split
	pp404, ok := byKey["rejected_pingpong|k-mdkj-404|404_RESOURCE_NOT_FOUND"]
	if !ok || !strings.Contains(pp404.Prescription, "移除不支持的") || !strings.Contains(pp404.Prescription, "model mapping") {
		t.Fatalf("unexpected 404 pingpong item: %+v", pp404)
	}
	pp400, ok := byKey["rejected_pingpong|k-cm-400|400_UPSTREAM_REJECTED"]
	if !ok || !strings.Contains(pp400.Prescription, "不会自动惩罚降权") || !strings.Contains(pp400.Prescription, "协议/参数兼容性") {
		t.Fatalf("unexpected 400 pingpong item: %+v", pp400)
	}

	// 5. Serial retry wait cites gateway.retry_policy
	retryItem, ok := byKey["serial_retry_wait|k-zhipu|UPSTREAM_RATE_LIMIT"]
	if !ok || !strings.Contains(retryItem.Prescription, "gateway.retry_policy") {
		t.Fatalf("unexpected serial_retry_wait item: %+v", retryItem)
	}

	// 6. Hedge sunk cost cites routing.hedge.wait, max_concurrent_upstreams, platform_pays_losers + wait-time tradeoff
	hedgeItem, ok := byKey["hedge_sunk_cost|k-hjm|HEDGE_LOST"]
	if !ok ||
		!strings.Contains(hedgeItem.Prescription, "routing.hedge.wait") ||
		!strings.Contains(hedgeItem.Prescription, "max_concurrent_upstreams") ||
		!strings.Contains(hedgeItem.Prescription, "platform_pays_losers") ||
		!strings.Contains(hedgeItem.TradeoffNote, "等待") {
		t.Fatalf("unexpected hedge_sunk_cost item: %+v", hedgeItem)
	}

	// Filtering by kind keeps full-window summary while narrowing items
	filtered := BuildOpportunities(buckets, "24h", OpportunityKindHedgeSunkCost, now)
	if len(filtered.Items) != 1 || filtered.Items[0].Kind != OpportunityKindHedgeSunkCost {
		t.Fatalf("expected only 1 hedge_sunk_cost item when filtered, got %+v", filtered.Items)
	}
	if filtered.Summary.RecoverableWaitMs != resp.Summary.RecoverableWaitMs || len(filtered.CacheMatrix) != 1 {
		t.Fatalf("expected kind filter to preserve full-window summary and cache_matrix")
	}
}

func TestBuildRequestWaterfallSerialFailoverAndParallelHedge(t *testing.T) {
	base := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

	// Case 1: Serial failover matching exact mdkj 12.7s 404 -> 哈基米 15.3s 200 (cache 6.8%) pattern
	t1Start := base.Add(3400 * time.Millisecond)
	t2Start := t1Start.Add(12700 * time.Millisecond)
	t2End := t2Start.Add(15300 * time.Millisecond)
	serialWF := BuildRequestWaterfall("req_mdkj_404", "https://gw.example.com/req/{request_id}", []RawRequestAttemptRow{
		{
			ReqStartedAt: base, ReqCompletedAt: t2End, ReqDurationMs: 31400, ReqTTFTMs: 30200, ReqTTFBMs: 29800,
			ReqStatus: "succeeded", ReqHTTPStatus: 200, RequestedModel: "gpt-5.4", FinalModel: "gpt-5.4",
			ReqCacheReadTokens: 13440, ReqCacheTheoreticalTokens: 197640, ReqCacheHitRatioPPM: 68000,
			ReqCostUnits: "4200000000", UserRef: "u_9f2a1c08",
			AttemptNo: 1, AttemptIndex: 0, AttemptKind: "primary",
			ProviderRef: "prov-mdkj", ProviderName: "mdkj", KeyRef: "k1", KeyName: "ChatGPT【不降智特惠】",
			Result: "failed", FailureClass: "RESOURCE_NOT_FOUND", HTTPStatus: 404,
			AttemptStartedAt: t1Start, LatencyMs: 12700, DeliveredToUser: false, SupplierCostUnits: "0",
		},
		{
			ReqStartedAt: base, ReqCompletedAt: t2End, ReqDurationMs: 31400, ReqTTFTMs: 30200, ReqTTFBMs: 29800,
			ReqStatus: "succeeded", ReqHTTPStatus: 200, RequestedModel: "gpt-5.4", FinalModel: "gpt-5.4",
			ReqCacheReadTokens: 13440, ReqCacheTheoreticalTokens: 197640, ReqCacheHitRatioPPM: 68000,
			ReqCostUnits: "4200000000", UserRef: "u_9f2a1c08",
			AttemptNo: 2, AttemptIndex: 1, AttemptKind: "failover",
			ProviderRef: "prov-hjm", ProviderName: "哈基米", KeyRef: "k2", KeyName: "GPT-6.3 Astra",
			Result: "succeeded", HTTPStatus: 200,
			AttemptStartedAt: t2Start, LatencyMs: 15300, AttemptTTFTMs: 14100, TPSMilli: 54200,
			DeliveredToUser: true, BillToUser: true,
			TheoreticalCacheTokens: 197640, ActualCacheTokens: 13440, CacheGapTokens: 184200,
			SupplierCostUnits: "3480000000", PlatformCostUnits: "3480000000",
		},
	})
	if serialWF.PreAttemptMs != 3400 || serialWF.PriorAttemptsWaitMs != 12700 || serialWF.WinningAttemptMs != 15300 {
		t.Fatalf("unexpected serial waterfall timing: pre=%d prior=%d win=%d", serialWF.PreAttemptMs, serialWF.PriorAttemptsWaitMs, serialWF.WinningAttemptMs)
	}
	if serialWF.CacheHitRatio != 0.068 || serialWF.CacheGapTokens != 184200 {
		t.Fatalf("unexpected serial cache metrics: ratio=%v gap=%d", serialWF.CacheHitRatio, serialWF.CacheGapTokens)
	}
	if serialWF.ClientCostUSD != 0.42 || serialWF.TotalSupplierCostUSD != 0.348 || serialWF.SunkSupplierCostUSD != 0 {
		t.Fatalf("unexpected serial costs: client=%v totalSup=%v sunk=%v", serialWF.ClientCostUSD, serialWF.TotalSupplierCostUSD, serialWF.SunkSupplierCostUSD)
	}
	if serialWF.GatewayDetailURL != "https://gw.example.com/req/req_mdkj_404" || serialWF.Attempts[1].TPS != 54.2 {
		t.Fatalf("unexpected detail url or TPS: url=%q tps=%v", serialWF.GatewayDetailURL, serialWF.Attempts[1].TPS)
	}

	// Case 2: Parallel hedge win (primary started at +100ms and ran 25s as hedge_lost; hedge started at +5100ms and won in 4s)
	hedgeWF := BuildRequestWaterfall("req_hedge_win", "", []RawRequestAttemptRow{
		{
			ReqStartedAt: base, ReqCompletedAt: base.Add(9100 * time.Millisecond), ReqDurationMs: 9100,
			ReqStatus: "succeeded", ReqHTTPStatus: 200, ReqCostUnits: "3000000000",
			AttemptNo: 1, AttemptIndex: 0, AttemptKind: "primary",
			ProviderRef: "p1", ProviderName: "P1", KeyRef: "k1", KeyName: "K1",
			Result: "hedge_lost", HTTPStatus: 200,
			AttemptStartedAt: base.Add(100 * time.Millisecond), LatencyMs: 25000,
			DeliveredToUser: false, SupplierCostUnits: "1850000000", PlatformCostUnits: "1850000000",
		},
		{
			ReqStartedAt: base, ReqCompletedAt: base.Add(9100 * time.Millisecond), ReqDurationMs: 9100,
			ReqStatus: "succeeded", ReqHTTPStatus: 200, ReqCostUnits: "3000000000",
			AttemptNo: 2, AttemptIndex: 1, AttemptKind: "hedge",
			ProviderRef: "p2", ProviderName: "P2", KeyRef: "k2", KeyName: "K2",
			Result: "succeeded", HTTPStatus: 200,
			AttemptStartedAt: base.Add(5100 * time.Millisecond), LatencyMs: 4000,
			DeliveredToUser: true, BillToUser: true, SupplierCostUnits: "2200000000", PlatformCostUnits: "2200000000",
		},
	})
	if hedgeWF.PreAttemptMs != 100 || hedgeWF.PriorAttemptsWaitMs != 5000 || hedgeWF.WinningAttemptMs != 4000 {
		t.Fatalf("unexpected hedge waterfall timing: pre=%d prior=%d win=%d", hedgeWF.PreAttemptMs, hedgeWF.PriorAttemptsWaitMs, hedgeWF.WinningAttemptMs)
	}
	if hedgeWF.TotalSupplierCostUSD != 0.405 || hedgeWF.SunkSupplierCostUSD != 0.185 {
		t.Fatalf("unexpected hedge costs: total=%v sunk=%v", hedgeWF.TotalSupplierCostUSD, hedgeWF.SunkSupplierCostUSD)
	}
}

func TestBuildOpportunityTrendBucketingAndGapFill(t *testing.T) {
	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	buckets := []OpportunityBucket{
		{
			BucketAt: base.Add(5 * time.Minute), Kind: OpportunityKindCacheTruth,
			ModelRef: "gpt-5.4", ProviderRef: "prov-cm", KeyRef: "k-cm", TriggerCode: "CACHE_AUDIT",
			Requests: 10, Attempts: 10, SumTTFTMs: 40_000,
			TheoreticalCacheTokens: 1_000_000, ActualCacheTokens: 650_000, CacheGapTokens: 350_000, FailoverGapTokens: 50_000,
		},
		// Gap in 11:00..12:00 slot intentionally omitted; 12:00 slot present
		{
			BucketAt: base.Add(2*time.Hour + 10*time.Minute), Kind: OpportunityKindCacheTruth,
			ModelRef: "gpt-5.4", ProviderRef: "prov-cm", KeyRef: "k-cm", TriggerCode: "CACHE_AUDIT",
			Requests: 20, Attempts: 20, SumTTFTMs: 60_000,
			TheoreticalCacheTokens: 2_000_000, ActualCacheTokens: 1_400_000, CacheGapTokens: 600_000, FailoverGapTokens: 100_000,
		},
		// Unrelated anchor row must be excluded
		{
			BucketAt: base.Add(5 * time.Minute), Kind: OpportunityKindDeliveredCostAnchor,
			ModelRef: "_all", Requests: 500,
		},
	}

	tr, err := BuildOpportunityTrend(buckets, OpportunityKindCacheTruth, "gpt-5.4", "prov-cm", "k-cm", "", "24h", base.Add(3*time.Hour))
	if err != nil {
		t.Fatalf("BuildOpportunityTrend: %v", err)
	}
	if tr.IntervalSeconds != 3600 || len(tr.Points) != 3 {
		t.Fatalf("expected 3 hourly points (10:00, empty 11:00, 12:00), got interval=%d len=%d", tr.IntervalSeconds, len(tr.Points))
	}
	if !tr.Points[0].HasCacheData || tr.Points[0].CacheHitRatio != 0.65 || tr.Points[0].AvgTTFTMs != 4000 {
		t.Fatalf("unexpected point 0: %+v", tr.Points[0])
	}
	if tr.Points[1].HasCacheData || tr.Points[1].Requests != 0 {
		t.Fatalf("expected empty interior gap point 1 with has_cache_data=false, got %+v", tr.Points[1])
	}
	if !tr.Points[2].HasCacheData || tr.Points[2].CacheHitRatio != 0.70 || tr.Points[2].AvgTTFTMs != 3000 {
		t.Fatalf("unexpected point 2: %+v", tr.Points[2])
	}

	if _, err := BuildOpportunityTrend(buckets, "", "", "", "", "", "99d", base); err == nil {
		t.Fatalf("expected error on unsupported range")
	}
}
