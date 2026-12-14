package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	OpportunityKindCacheTruth          = "cache_truth"
	OpportunityKindTimeoutSwitch       = "timeout_switch"
	OpportunityKindRejectedPingpong    = "rejected_pingpong"
	OpportunityKindSerialRetryWait     = "serial_retry_wait"
	OpportunityKindHedgeSunkCost       = "hedge_sunk_cost"
	OpportunityKindDeliveredCostAnchor = "delivered_cost_anchor"
	OpportunityKindMidstreamRetry      = "midstream_retry"
	OpportunityKindClientProtocol      = "client_protocol"
	OpportunityKindFailoverPair        = "failover_pair"
	OpportunityKindVIP5m               = "vip_5m"
)

// OpportunityBucket matches the 26 columns returned by pulse_read.opportunity_5m_v2
// (cols 1-23 match opportunity_5m_v1; cols 24-26 are additive v2 fields; plus SourceID
// for multi-source local store scoping).
type OpportunityBucket struct {
	SourceID                 string    `json:"source_id,omitempty"`
	BucketAt                 time.Time `json:"bucket_at"`
	Kind                     string    `json:"kind"`
	ModelRef                 string    `json:"model_ref"`
	ProviderRef              string    `json:"provider_ref"`
	ProviderName             string    `json:"provider_name"`
	KeyRef                   string    `json:"key_ref"`
	KeyName                  string    `json:"key_name"`
	TriggerCode              string    `json:"trigger_code"`
	Requests                 int64     `json:"requests"`
	Attempts                 int64     `json:"attempts"`
	AffectedUsers            int64     `json:"affected_users"`
	FailoverRequests         int64     `json:"failover_requests"`
	SevereTearRequests       int64     `json:"severe_tear_requests"`
	WastedWaitMs             int64     `json:"wasted_wait_ms"`
	MaxWaitMs                int64     `json:"max_wait_ms"`
	SumTTFTMs                int64     `json:"sum_ttft_ms"`
	TheoreticalCacheTokens   int64     `json:"theoretical_cache_tokens"`
	ActualCacheTokens        int64     `json:"actual_cache_tokens"`
	CacheGapTokens           int64     `json:"cache_gap_tokens"`
	FailoverGapTokens        int64     `json:"failover_gap_tokens"`
	SunkCostUnits            Units     `json:"sunk_cost_units"`
	PlatformCostUnits        Units     `json:"platform_cost_units"`
	DeliveredCostUnits       Units     `json:"delivered_cost_units"`
	UserBilledCacheTokens    int64     `json:"user_billed_cache_tokens"`
	GuaranteeAppliedRequests int64     `json:"guarantee_applied_requests"`
	UserPaidCostUnits        Units     `json:"user_paid_cost_units"`
}

// OpportunitySummary aggregates the top-level recoverable-ledger metrics across a window.
type OpportunitySummary struct {
	RecoverableWaitMs       int64   `json:"recoverable_wait_ms"`
	Affected200Requests     int64   `json:"affected_200_requests"`
	AffectedUsers           int64   `json:"affected_users"`
	TimeoutSwitchWaitMs     int64   `json:"timeout_switch_wait_ms"`
	TimeoutSwitchRequests   int64   `json:"timeout_switch_requests"`
	Pingpong4xxWaitMs       int64   `json:"pingpong_4xx_wait_ms"`
	Pingpong4xxAttempts     int64   `json:"pingpong_4xx_attempts"`
	CacheGapTokens          int64   `json:"cache_gap_tokens"`
	FailoverCacheGapTokens  int64   `json:"failover_cache_gap_tokens"`
	TheoreticalCacheTokens  int64   `json:"theoretical_cache_tokens"`
	ActualCacheTokens       int64   `json:"actual_cache_tokens"`
	WeightedCacheHitRatio   float64 `json:"weighted_cache_hit_ratio"`
	LowCacheKeysCount       int     `json:"low_cache_keys_count"`
	SevereTearRequests      int64   `json:"severe_tear_requests"`
	HedgeSunkCostUSD        float64 `json:"hedge_sunk_cost_usd"`
	HedgePlatformCostUSD    float64 `json:"hedge_platform_cost_usd"`
	HedgeLostAttempts       int64   `json:"hedge_lost_attempts"`
	DeliveredPrimaryCostUSD float64 `json:"delivered_primary_cost_usd"`
	HedgeCostShare          float64 `json:"hedge_cost_share"`
	TotalCacheSubsidyUSD    float64 `json:"total_cache_subsidy_usd"`
	MarginInvertedKeysCount int     `json:"margin_inverted_keys_count"`
	MidstreamRetryCount     int64   `json:"midstream_retry_count"`
	FailoverPairsCount      int     `json:"failover_pairs_count"`
}

// OpportunityItem represents one scored, actionable efficiency or cache-truth opportunity.
type OpportunityItem struct {
	ID                       string  `json:"id"`
	Kind                     string  `json:"kind"`
	TaxType                  string  `json:"tax_type"` // wait | cache | cost
	Severity                 string  `json:"severity"` // high | medium | low
	Score                    float64 `json:"score"`    // 0..100
	ModelRef                 string  `json:"model_ref"`
	ProviderRef              string  `json:"provider_ref"`
	ProviderName             string  `json:"provider_name"`
	KeyRef                   string  `json:"key_ref"`
	KeyName                  string  `json:"key_name"`
	TriggerCode              string  `json:"trigger_code"`
	TriggerLabel             string  `json:"trigger_label"`
	Requests                 int64   `json:"requests"`
	Attempts                 int64   `json:"attempts"`
	AffectedUsers            int64   `json:"affected_users"`
	FailoverRequests         int64   `json:"failover_requests"`
	SevereTearRequests       int64   `json:"severe_tear_requests"`
	WastedWaitMs             int64   `json:"wasted_wait_ms"`
	AvgWaitMs                int64   `json:"avg_wait_ms"`
	MaxWaitMs                int64   `json:"max_wait_ms"`
	AvgTTFTMs                int64   `json:"avg_ttft_ms"`
	TheoreticalCacheTokens   int64   `json:"theoretical_cache_tokens"`
	ActualCacheTokens        int64   `json:"actual_cache_tokens"`
	CacheGapTokens           int64   `json:"cache_gap_tokens"`
	FailoverGapTokens        int64   `json:"failover_gap_tokens"`
	CacheHitRatio            float64 `json:"cache_hit_ratio"`
	ModelBestCacheRatio      float64 `json:"model_best_cache_ratio"`
	ModelBestKeyLabel        string  `json:"model_best_key_label"`
	ModelBestSampleCount     int64   `json:"model_best_sample_count"`
	BenchmarkLowSample       bool    `json:"benchmark_low_sample"`
	CacheGapPP               float64 `json:"cache_gap_pp"`
	UserBilledCacheRatio     float64 `json:"user_billed_cache_ratio"`
	GuaranteeAppliedRequests int64   `json:"guarantee_applied_requests"`
	GuaranteeAppliedRatio    float64 `json:"guarantee_applied_ratio"`
	PlatformSubsidyUSD       float64 `json:"platform_subsidy_usd"`
	SupplierCostUSD          float64 `json:"supplier_cost_usd"`
	UserPaidUSD              float64 `json:"user_paid_usd"`
	MarginInverted           bool    `json:"margin_inverted"`
	SunkCostUSD              float64 `json:"sunk_cost_usd"`
	PlatformCostUSD          float64 `json:"platform_cost_usd"`
	Headline                 string  `json:"headline"`
	QuantifiedBill           string  `json:"quantified_bill"`
	Prescription             string  `json:"prescription"`
	TradeoffNote             string  `json:"tradeoff_note"`
}

// CacheTruthKeyRow ranks one provider key's measured cache hit ratio against its model's best peer.
type CacheTruthKeyRow struct {
	ProviderRef              string  `json:"provider_ref"`
	ProviderName             string  `json:"provider_name"`
	KeyRef                   string  `json:"key_ref"`
	KeyName                  string  `json:"key_name"`
	Requests                 int64   `json:"requests"`
	CacheHitRatio            float64 `json:"cache_hit_ratio"`
	CacheGapTokens           int64   `json:"cache_gap_tokens"`
	FailoverRequests         int64   `json:"failover_requests"`
	SevereTearRequests       int64   `json:"severe_tear_requests"`
	AvgTTFTMs                int64   `json:"avg_ttft_ms"`
	DeltaFromBestPP          float64 `json:"delta_from_best_pp"`
	UserBilledCacheRatio     float64 `json:"user_billed_cache_ratio"`
	GuaranteeAppliedRequests int64   `json:"guarantee_applied_requests"`
	GuaranteeAppliedRatio    float64 `json:"guarantee_applied_ratio"`
	SupplierCostUSD          float64 `json:"supplier_cost_usd"`
	PlatformSubsidyUSD       float64 `json:"platform_subsidy_usd"`
	UserPaidUSD              float64 `json:"user_paid_usd"`
	MarginInverted           bool    `json:"margin_inverted"`
}

// CacheTruthModelRow summarizes per-model peer cache spread across all active keys.
type CacheTruthModelRow struct {
	ModelRef           string             `json:"model_ref"`
	BestCacheHitRatio  float64            `json:"best_cache_hit_ratio"`
	WorstCacheHitRatio float64            `json:"worst_cache_hit_ratio"`
	SpreadPP           float64            `json:"spread_pp"`
	TotalGapTokens     int64              `json:"total_gap_tokens"`
	BestSampleCount    int64              `json:"best_sample_count"`
	BenchmarkLowSample bool               `json:"benchmark_low_sample"`
	TotalSubsidyUSD    float64            `json:"total_subsidy_usd"`
	Keys               []CacheTruthKeyRow `json:"keys"`
}

// ClientProtocolRow summarizes per-IDE-client and protocol-conversion health & cache behavior.
type ClientProtocolRow struct {
	ClientID           string  `json:"client_id"`
	InProtocol         string  `json:"in_protocol"`
	OutProtocol        string  `json:"out_protocol"`
	Converted          bool    `json:"converted"`
	Requests           int64   `json:"requests"`
	Failed             int64   `json:"failed"`
	Interrupted        int64   `json:"interrupted"`
	FailureRatio       float64 `json:"failure_ratio"`
	InterruptedRatio   float64 `json:"interrupted_ratio"`
	AvgTTFTMs          int64   `json:"avg_ttft_ms"`
	AvgTTFBMs          int64   `json:"avg_ttfb_ms"`
	CacheHitRatio      float64 `json:"cache_hit_ratio"`
	HasCacheData       bool    `json:"has_cache_data"`
	CacheGapTokens     int64   `json:"cache_gap_tokens"`
	SevereTearRequests int64   `json:"severe_tear_requests"`
	UserPaidUSD        float64 `json:"user_paid_usd"`
}

// FailoverPairRow summarizes cross-provider failover paths (FromProvider -> ToProvider).
type FailoverPairRow struct {
	ModelRef            string  `json:"model_ref"`
	FromProvider        string  `json:"from_provider"`
	ToProvider          string  `json:"to_provider"`
	PairLabel           string  `json:"pair_label"`
	PrimaryFailureClass string  `json:"primary_failure_class"`
	ToKeyName           string  `json:"to_key_name"`
	Requests            int64   `json:"requests"`
	AffectedUsers       int64   `json:"affected_users"`
	WastedWaitMs        int64   `json:"wasted_wait_ms"`
	AvgWaitMs           int64   `json:"avg_wait_ms"`
	MaxWaitMs           int64   `json:"max_wait_ms"`
	CacheHitRatio       float64 `json:"cache_hit_ratio"`
	HasCacheData        bool    `json:"has_cache_data"`
	CacheGapTokens      int64   `json:"cache_gap_tokens"`
}

// ProviderCrossModelRow highlights providers degraded across >= 2 distinct models in the window.
type ProviderCrossModelRow struct {
	ProviderRef         string   `json:"provider_ref"`
	ProviderName        string   `json:"provider_name"`
	AffectedModelsCount int      `json:"affected_models_count"`
	Models              []string `json:"models"`
	TotalWastedWaitMs   int64    `json:"total_wasted_wait_ms"`
	TotalCacheGapTokens int64    `json:"total_cache_gap_tokens"`
	TotalSunkCostUSD    float64  `json:"total_sunk_cost_usd"`
	TotalSubsidyUSD     float64  `json:"total_subsidy_usd"`
	OpportunityCount    int      `json:"opportunity_count"`
	DominantIssue       string   `json:"dominant_issue"`
}

// StageTimingEntry describes one gateway request-lifecycle stage quantile measurement.
type StageTimingEntry struct {
	Stage string  `json:"stage"`
	Label string  `json:"label"`
	Group string  `json:"group"` // client | gateway | upstream
	P50Ms float64 `json:"p50_ms"`
	P95Ms float64 `json:"p95_ms"`
}

// StageTimingsBreakdown separates client upload latency, internal gateway overhead,
// and upstream/prior-attempt latency sourced from Prometheus/VictoriaMetrics histograms.
type StageTimingsBreakdown struct {
	Available bool               `json:"available"`
	Window    string             `json:"window"`
	Stages    []StageTimingEntry `json:"stages"`
}

// StageTimingSpec defines the canonical stage key, display label, and group classification
// for gateway stage duration histograms (`cchp_gateway_stage_duration_seconds_bucket`).
type StageTimingSpec struct {
	Stage string
	Label string
	Group string // client | gateway | upstream
}

// KnownStageTimingSpecs returns the ordered canonical gateway request-lifecycle stages.
func KnownStageTimingSpecs() []StageTimingSpec {
	return []StageTimingSpec{
		{Stage: "auth", Label: "网关鉴权", Group: "gateway"},
		{Stage: "body_read", Label: "客户端请求体上传", Group: "client"},
		{Stage: "parse", Label: "请求解析", Group: "gateway"},
		{Stage: "plan", Label: "路由规划", Group: "gateway"},
		{Stage: "queue_prepare", Label: "排队与计费准备", Group: "gateway"},
		{Stage: "prior_attempts", Label: "前置失败重试耗时", Group: "upstream"},
		{Stage: "pre_upstream", Label: "发往上游前总耗时", Group: "gateway"},
		{Stage: "first_byte_relay", Label: "上游首字节转发", Group: "upstream"},
	}
}

// OpportunitiesResponse is the payload for GET /api/opportunities.
type OpportunitiesResponse struct {
	Supported           bool                    `json:"supported"`
	Window              string                  `json:"window"`
	GeneratedAt         time.Time               `json:"generated_at"`
	BucketCoverageHours float64                 `json:"bucket_coverage_hours"`
	Summary             OpportunitySummary      `json:"summary"`
	Items               []OpportunityItem       `json:"items"`
	CacheMatrix         []CacheTruthModelRow    `json:"cache_matrix"`
	ClientProtocols     []ClientProtocolRow     `json:"client_protocols"`
	FailoverPairs       []FailoverPairRow       `json:"failover_pairs"`
	ProviderCrossModel  []ProviderCrossModelRow `json:"provider_cross_model"`
	StageTimings        StageTimingsBreakdown   `json:"stage_timings"`
}

// OpportunityTrendPoint is one time-bucketed observation returned by GET /api/opportunities/trend.
type OpportunityTrendPoint struct {
	TS                time.Time `json:"ts"`
	EndTS             time.Time `json:"end_ts"`
	Requests          int64     `json:"requests"`
	Attempts          int64     `json:"attempts"`
	WastedWaitMs      int64     `json:"wasted_wait_ms"`
	CacheHitRatio     float64   `json:"cache_hit_ratio"`
	HasCacheData      bool      `json:"has_cache_data"`
	CacheGapTokens    int64     `json:"cache_gap_tokens"`
	FailoverGapTokens int64     `json:"failover_gap_tokens"`
	SunkCostUSD       float64   `json:"sunk_cost_usd"`
	AvgTTFTMs         int64     `json:"avg_ttft_ms"`
}

// OpportunityTrendResponse is the payload for GET /api/opportunities/trend.
type OpportunityTrendResponse struct {
	Supported       bool                    `json:"supported"`
	Kind            string                  `json:"kind"`
	Range           string                  `json:"range"`
	IntervalSeconds int64                   `json:"interval_seconds"`
	ModelRef        string                  `json:"model_ref"`
	ProviderRef     string                  `json:"provider_ref"`
	KeyRef          string                  `json:"key_ref"`
	TriggerCode     string                  `json:"trigger_code"`
	Points          []OpportunityTrendPoint `json:"points"`
}

// RequestAttemptItem describes a single upstream attempt inside a request waterfall.
type RequestAttemptItem struct {
	AttemptNo              int       `json:"attempt_no"`
	AttemptIndex           int       `json:"attempt_index"`
	AttemptKind            string    `json:"attempt_kind"`
	ProviderRef            string    `json:"provider_ref"`
	ProviderName           string    `json:"provider_name"`
	KeyRef                 string    `json:"key_ref"`
	KeyName                string    `json:"key_name"`
	EndpointName           string    `json:"endpoint_name"`
	Result                 string    `json:"result"`
	FailureClass           string    `json:"failure_class"`
	HTTPStatus             int       `json:"http_status"`
	UpstreamErrorKind      string    `json:"upstream_error_kind"`
	CompletionStatus       string    `json:"completion_status"`
	HealthOutcome          string    `json:"health_outcome"`
	NextAction             string    `json:"next_action"`
	RouteReason            string    `json:"route_reason"`
	StartedAt              time.Time `json:"started_at"`
	OffsetMs               int       `json:"offset_ms"`
	LatencyMs              int       `json:"latency_ms"`
	UpstreamTTFTMs         int       `json:"upstream_ttft_ms"`
	TPS                    float64   `json:"tps"`
	DeliveredToUser        bool      `json:"delivered_to_user"`
	BillToUser             bool      `json:"bill_to_user"`
	TheoreticalCacheTokens int64     `json:"theoretical_cache_tokens"`
	ActualCacheTokens      int64     `json:"actual_cache_tokens"`
	CacheGapTokens         int64     `json:"cache_gap_tokens"`
	CacheHitRatio          float64   `json:"cache_hit_ratio"`
	SupplierCostUSD        float64   `json:"supplier_cost_usd"`
	PlatformCostUSD        float64   `json:"platform_cost_usd"`
}

// RequestWaterfallResponse is the payload for GET /api/requests/{requestId}/attempts.
type RequestWaterfallResponse struct {
	Supported              bool                 `json:"supported"`
	RequestID              string               `json:"request_id"`
	ClientSessionID        string               `json:"client_session_id"`
	ClientID               string               `json:"client_id"`
	RequestedModel         string               `json:"requested_model"`
	FinalModel             string               `json:"final_model"`
	Status                 string               `json:"status"`
	HTTPStatus             int                  `json:"http_status"`
	UserRef                string               `json:"user_ref"`
	StartedAt              time.Time            `json:"started_at"`
	CompletedAt            time.Time            `json:"completed_at"`
	DurationMs             int                  `json:"duration_ms"`
	TTFTMs                 int                  `json:"ttft_ms"`
	TTFBMs                 int                  `json:"ttfb_ms"`
	PreAttemptMs           int                  `json:"pre_attempt_ms"`
	PriorAttemptsWaitMs    int                  `json:"prior_attempts_wait_ms"`
	WinningAttemptMs       int                  `json:"winning_attempt_ms"`
	CacheReadTokens        int64                `json:"cache_read_tokens"`
	CacheTheoreticalTokens int64                `json:"cache_theoretical_tokens"`
	CacheHitRatio          float64              `json:"cache_hit_ratio"`
	CacheGapTokens         int64                `json:"cache_gap_tokens"`
	ClientCostUSD          float64              `json:"client_cost_usd"`
	TotalSupplierCostUSD   float64              `json:"total_supplier_cost_usd"`
	SunkSupplierCostUSD    float64              `json:"sunk_supplier_cost_usd"`
	GatewayDetailURL       string               `json:"gateway_detail_url"`
	Attempts               []RequestAttemptItem `json:"attempts"`
}

// RawRequestAttemptRow mirrors the 46 columns returned by pulse_read.request_attempts_v1.
type RawRequestAttemptRow struct {
	ReqStartedAt              time.Time
	ReqCompletedAt            time.Time
	ReqDurationMs             int
	ReqTTFTMs                 int
	ReqTTFBMs                 int
	ReqStatus                 string
	ReqHTTPStatus             int
	ClientID                  string
	ClientSessionID           string
	RequestedModel            string
	FinalModel                string
	ReqCacheReadTokens        int64
	ReqCacheTheoreticalTokens int64
	ReqCacheHitRatioPPM       int
	ReqCostUnits              string
	UserRef                   string

	AttemptNo              int
	AttemptIndex           int
	AttemptKind            string
	ProviderRef            string
	ProviderName           string
	KeyRef                 string
	KeyName                string
	EndpointName           string
	Result                 string
	FailureClass           string
	HTTPStatus             int
	UpstreamErrorKind      string
	CompletionStatus       string
	HealthOutcome          string
	NextAction             string
	RouteReason            string
	AttemptStartedAt       time.Time
	FirstContentAt         *time.Time
	AttemptFinishedAt      *time.Time
	LatencyMs              int
	AttemptTTFTMs          int
	AttemptTTFBMs          int
	TPSMilli               int
	DeliveredToUser        bool
	BillToUser             bool
	TheoreticalCacheTokens int64
	ActualCacheTokens      int64
	CacheGapTokens         int64
	SupplierCostUnits      string
	PlatformCostUnits      string
}

// BuildGatewayDetailURL substitutes {request_id} in an optional http/https template.
func BuildGatewayDetailURL(tmpl, requestID string) string {
	t := strings.TrimSpace(tmpl)
	rid := strings.TrimSpace(requestID)
	if t == "" || rid == "" {
		return ""
	}
	if !strings.HasPrefix(t, "http://") && !strings.HasPrefix(t, "https://") {
		return ""
	}
	return strings.ReplaceAll(t, "{request_id}", url.PathEscape(rid))
}

// BuildRequestWaterfall computes request-level waterfall timing breakdown, cache gap,
// and supplier/sunk costs from raw pulse_read.request_attempts_v1 rows.
func BuildRequestWaterfall(requestID, detailURLTemplate string, rows []RawRequestAttemptRow) *RequestWaterfallResponse {
	resp := &RequestWaterfallResponse{
		Supported:        true,
		RequestID:        strings.TrimSpace(requestID),
		GatewayDetailURL: BuildGatewayDetailURL(detailURLTemplate, requestID),
		Attempts:         []RequestAttemptItem{},
	}
	if len(rows) == 0 {
		return resp
	}

	first := rows[0]
	resp.ClientSessionID = first.ClientSessionID
	resp.ClientID = first.ClientID
	resp.RequestedModel = first.RequestedModel
	resp.FinalModel = first.FinalModel
	resp.Status = first.ReqStatus
	resp.HTTPStatus = first.ReqHTTPStatus
	resp.UserRef = first.UserRef
	resp.StartedAt = first.ReqStartedAt.UTC()
	resp.CompletedAt = first.ReqCompletedAt.UTC()
	resp.DurationMs = first.ReqDurationMs
	resp.TTFTMs = first.ReqTTFTMs
	resp.TTFBMs = first.ReqTTFBMs
	resp.ClientCostUSD = roundUSD6(UnitsToUSD(first.ReqCostUnits))

	totalSupUnits := ZeroUnits
	sunkSupUnits := ZeroUnits
	attempts := make([]RequestAttemptItem, 0, len(rows))

	winIdx := -1
	fallbackSuccIdx := -1
	for i, r := range rows {
		offsetMs := 0
		if !r.AttemptStartedAt.IsZero() && !resp.StartedAt.IsZero() {
			if diff := int(r.AttemptStartedAt.UTC().Sub(resp.StartedAt).Milliseconds()); diff > 0 {
				offsetMs = diff
			}
		}

		var cacheHit float64
		if r.TheoreticalCacheTokens > 0 {
			actual := r.ActualCacheTokens
			if actual > r.TheoreticalCacheTokens {
				actual = r.TheoreticalCacheTokens
			}
			if actual < 0 {
				actual = 0
			}
			cacheHit = roundRatio4(float64(actual) / float64(r.TheoreticalCacheTokens))
		}

		gap := r.CacheGapTokens
		if gap < 0 {
			gap = 0
		}

		supUnits, _ := ParseUnits(r.SupplierCostUnits)
		platUnits, _ := ParseUnits(r.PlatformCostUnits)
		totalSupUnits = AddUnits(totalSupUnits, supUnits)
		if !r.DeliveredToUser {
			sunkSupUnits = AddUnits(sunkSupUnits, supUnits)
		}

		if r.DeliveredToUser && winIdx < 0 {
			winIdx = i
		}
		if r.Result == "succeeded" {
			fallbackSuccIdx = i
		}

		item := RequestAttemptItem{
			AttemptNo:              r.AttemptNo,
			AttemptIndex:           r.AttemptIndex,
			AttemptKind:            r.AttemptKind,
			ProviderRef:            r.ProviderRef,
			ProviderName:           fallbackLabel(r.ProviderName, r.ProviderRef),
			KeyRef:                 r.KeyRef,
			KeyName:                fallbackLabel(r.KeyName, r.KeyRef),
			EndpointName:           r.EndpointName,
			Result:                 r.Result,
			FailureClass:           r.FailureClass,
			HTTPStatus:             r.HTTPStatus,
			UpstreamErrorKind:      r.UpstreamErrorKind,
			CompletionStatus:       r.CompletionStatus,
			HealthOutcome:          r.HealthOutcome,
			NextAction:             r.NextAction,
			RouteReason:            r.RouteReason,
			StartedAt:              r.AttemptStartedAt.UTC(),
			OffsetMs:               offsetMs,
			LatencyMs:              maxInt0(r.LatencyMs),
			UpstreamTTFTMs:         maxInt0(r.AttemptTTFTMs),
			TPS:                    round2(float64(maxInt0(r.TPSMilli)) / 1000.0),
			DeliveredToUser:        r.DeliveredToUser,
			BillToUser:             r.BillToUser,
			TheoreticalCacheTokens: maxInt640(r.TheoreticalCacheTokens),
			ActualCacheTokens:      maxInt640(r.ActualCacheTokens),
			CacheGapTokens:         gap,
			CacheHitRatio:          cacheHit,
			SupplierCostUSD:        roundUSD6(UnitsToUSD(string(supUnits))),
			PlatformCostUSD:        roundUSD6(UnitsToUSD(string(platUnits))),
		}
		attempts = append(attempts, item)
	}
	resp.Attempts = attempts
	resp.TotalSupplierCostUSD = roundUSD6(UnitsToUSD(string(totalSupUnits)))
	resp.SunkSupplierCostUSD = roundUSD6(UnitsToUSD(string(sunkSupUnits)))

	// Cache metrics at request level (fallback to winning attempt when request-level theoretical is missing).
	resp.CacheReadTokens = maxInt640(first.ReqCacheReadTokens)
	resp.CacheTheoreticalTokens = maxInt640(first.ReqCacheTheoreticalTokens)
	if resp.CacheTheoreticalTokens == 0 && winIdx >= 0 && attempts[winIdx].TheoreticalCacheTokens > 0 {
		resp.CacheTheoreticalTokens = attempts[winIdx].TheoreticalCacheTokens
		resp.CacheReadTokens = attempts[winIdx].ActualCacheTokens
	}
	if resp.CacheTheoreticalTokens > 0 {
		read := resp.CacheReadTokens
		if read > resp.CacheTheoreticalTokens {
			read = resp.CacheTheoreticalTokens
		}
		resp.CacheHitRatio = roundRatio4(float64(read) / float64(resp.CacheTheoreticalTokens))
		resp.CacheGapTokens = maxInt640(resp.CacheTheoreticalTokens - read)
	} else if first.ReqCacheHitRatioPPM > 0 {
		ratio := float64(first.ReqCacheHitRatioPPM) / 1_000_000.0
		if ratio > 1 {
			ratio = 1
		}
		resp.CacheHitRatio = roundRatio4(ratio)
	}

	// Timing breakdown: pre_attempt_ms + prior_attempts_wait_ms + winning_attempt_ms.
	minOffset := attempts[0].OffsetMs
	for _, a := range attempts[1:] {
		if a.OffsetMs < minOffset {
			minOffset = a.OffsetMs
		}
	}
	resp.PreAttemptMs = maxInt0(minOffset)

	if winIdx < 0 && fallbackSuccIdx >= 0 {
		winIdx = fallbackSuccIdx
	}

	if winIdx >= 0 {
		win := attempts[winIdx]
		resp.WinningAttemptMs = win.LatencyMs
		if win.OffsetMs > resp.PreAttemptMs {
			resp.PriorAttemptsWaitMs = win.OffsetMs - resp.PreAttemptMs
		} else {
			var serialPrior int
			for i := 0; i < winIdx; i++ {
				if attempts[i].AttemptKind != "hedge" && !attempts[i].DeliveredToUser {
					serialPrior += attempts[i].LatencyMs
				}
			}
			if resp.DurationMs > 0 {
				capMs := maxInt0(resp.DurationMs - resp.PreAttemptMs - resp.WinningAttemptMs)
				if serialPrior > capMs {
					serialPrior = capMs
				}
			}
			resp.PriorAttemptsWaitMs = serialPrior
		}
	} else {
		var failedSerial int
		for _, a := range attempts {
			if a.AttemptKind != "hedge" {
				failedSerial += a.LatencyMs
			}
		}
		if resp.DurationMs > 0 {
			capMs := maxInt0(resp.DurationMs - resp.PreAttemptMs)
			if failedSerial > capMs {
				failedSerial = capMs
			}
		}
		resp.PriorAttemptsWaitMs = failedSerial
		resp.WinningAttemptMs = 0
	}

	return resp
}

type oppAggKey struct {
	kind    string
	model   string
	prov    string
	key     string
	trigger string
}

type oppAgg struct {
	kind                     string
	modelRef                 string
	providerRef              string
	providerName             string
	keyRef                   string
	keyName                  string
	triggerCode              string
	requests                 int64
	attempts                 int64
	affectedUsers            int64
	failoverRequests         int64
	severeTearRequests       int64
	wastedWaitMs             int64
	maxWaitMs                int64
	sumTTFTMs                int64
	theoreticalCacheTokens   int64
	actualCacheTokens        int64
	cacheGapTokens           int64
	failoverGapTokens        int64
	sunkCostUnits            Units
	platformCostUnits        Units
	deliveredCostUnits       Units
	userBilledCacheTokens    int64
	guaranteeAppliedRequests int64
	userPaidCostUnits        Units
}

type cachePeerBench struct {
	bestRatio       float64
	bestLabel       string
	bestSampleCount int64
	lowSample       bool
	hasPeer         bool
}

func isNonOpportunityMetaKind(kind string) bool {
	switch kind {
	case OpportunityKindDeliveredCostAnchor,
		OpportunityKindClientProtocol,
		OpportunityKindFailoverPair,
		OpportunityKindVIP5m:
		return true
	default:
		return false
	}
}

func cachePeerSampleFloor(windowLabel string) int64 {
	switch strings.TrimSpace(windowLabel) {
	case "1h":
		return 10
	case "6h":
		return 15
	case "24h", "7d":
		return 50
	default:
		return 50
	}
}

func isMarginInverted(platformSubsidyUSD, userPaidUSD float64) bool {
	return platformSubsidyUSD > 0.05 && (platformSubsidyUSD > userPaidUSD || (userPaidUSD > 0 && platformSubsidyUSD/userPaidUSD >= 0.50))
}

func splitArrowPair(raw, sep string) (string, string) {
	parts := strings.SplitN(strings.TrimSpace(raw), sep, 2)
	if len(parts) == 2 {
		return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	}
	v := strings.TrimSpace(raw)
	return v, v
}

// BuildOpportunities aggregates 5-minute OpportunityBuckets into a scored executive
// ledger summary, peer-benchmarked cache matrix, companion multi-granularity views,
// and boss-facing Chinese narrative items.
func BuildOpportunities(buckets []OpportunityBucket, windowLabel, kindFilter string, now time.Time) OpportunitiesResponse {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	kindFilter = strings.TrimSpace(kindFilter)
	if kindFilter == "all" {
		kindFilter = ""
	}

	distinctSlots := make(map[int64]struct{})
	groups := make(map[oppAggKey]*oppAgg)

	type cpKey struct {
		clientID  string
		protoPair string
		convKey   string
	}
	type cpAgg struct {
		clientID    string
		inProto     string
		outProto    string
		converted   bool
		requests    int64
		failed      int64
		interrupted int64
		sumTTFTMs   int64
		sumTTFBMs   int64
		theoCache   int64
		actualCache int64
		cacheGap    int64
		severeTear  int64
		userPaid    Units
	}
	cpGroups := make(map[cpKey]*cpAgg)

	type fpKey struct {
		modelRef string
		provPair string
		failCls  string
	}
	type fpAgg struct {
		modelRef      string
		fromProv      string
		toProv        string
		pairLabel     string
		failClass     string
		toKeyName     string
		toKeyMaxReqs  int64
		requests      int64
		affectedUsers int64
		wastedWaitMs  int64
		maxWaitMs     int64
		theoCache     int64
		actualCache   int64
		cacheGap      int64
	}
	fpGroups := make(map[fpKey]*fpAgg)

	var (
		anchorWastedWaitMs     int64
		anchorFailoverReqs     int64
		anchorAffectedUsers    int64
		anchorDeliveredUnits   = ZeroUnits
		cacheDeliveredUnits    = ZeroUnits
		sumWaitMs              int64
		sumWaitReqs            int64
		maxWaitUsers           int64
		timeoutWaitMs          int64
		timeoutReqs            int64
		pingpongWaitMs         int64
		pingpongAttempts       int64
		midstreamRetryCount    int64
		totCacheGap            int64
		totFailoverGap         int64
		totTheoCache           int64
		totActualCache         int64
		totSevereTear          int64
		totCacheSubsidyUnits   = ZeroUnits
		totHedgeLostAttempts   int64
		totHedgeSunkUnits      = ZeroUnits
		totHedgePlatformUnits  = ZeroUnits
	)

	for _, b := range buckets {
		if !b.BucketAt.IsZero() {
			slot := b.BucketAt.UTC().Truncate(5 * time.Minute).Unix()
			distinctSlots[slot] = struct{}{}
		}

		if b.Kind == OpportunityKindDeliveredCostAnchor {
			anchorWastedWaitMs += maxInt640(b.WastedWaitMs)
			anchorFailoverReqs += maxInt640(b.FailoverRequests)
			if b.AffectedUsers > anchorAffectedUsers {
				anchorAffectedUsers = b.AffectedUsers
			}
			anchorDeliveredUnits = AddUnits(anchorDeliveredUnits, b.DeliveredCostUnits)
			continue
		}

		if b.Kind == OpportunityKindClientProtocol {
			clientID := strings.TrimSpace(b.ModelRef)
			if clientID == "" {
				clientID = "unknown"
			}
			inP, outP := splitArrowPair(b.ProviderRef, "->")
			convKey := strings.ToLower(strings.TrimSpace(b.KeyRef))
			converted := convKey == "converted" || (convKey == "" && inP != "" && outP != "" && inP != outP)
			if convKey == "" {
				if converted {
					convKey = "converted"
				} else {
					convKey = "native"
				}
			}
			ck := cpKey{clientID: clientID, protoPair: inP + "->" + outP, convKey: convKey}
			acc := cpGroups[ck]
			if acc == nil {
				acc = &cpAgg{
					clientID:  clientID,
					inProto:   inP,
					outProto:  outP,
					converted: converted,
					userPaid:  ZeroUnits,
				}
				cpGroups[ck] = acc
			}
			acc.requests += maxInt640(b.Requests)
			acc.failed += maxInt640(b.Attempts)
			acc.interrupted += maxInt640(b.FailoverRequests)
			acc.sumTTFBMs += maxInt640(b.WastedWaitMs)
			acc.sumTTFTMs += maxInt640(b.SumTTFTMs)
			acc.theoCache += maxInt640(b.TheoreticalCacheTokens)
			acc.actualCache += maxInt640(b.ActualCacheTokens)
			acc.cacheGap += maxInt640(b.CacheGapTokens)
			acc.severeTear += maxInt640(b.SevereTearRequests)
			acc.userPaid = AddUnits(acc.userPaid, b.UserPaidCostUnits)
			continue
		}

		if b.Kind == OpportunityKindFailoverPair {
			failCls := strings.TrimSpace(b.KeyRef)
			if failCls == "" {
				failCls = "FAILED"
			}
			fk := fpKey{modelRef: b.ModelRef, provPair: b.ProviderRef, failCls: failCls}
			acc := fpGroups[fk]
			if acc == nil {
				fromRef, toRef := splitArrowPair(b.ProviderRef, "->")
				fromName, toName := fromRef, toRef
				if strings.Contains(b.ProviderName, "→") {
					fromName, toName = splitArrowPair(b.ProviderName, "→")
				} else if strings.Contains(b.ProviderName, "->") {
					fromName, toName = splitArrowPair(b.ProviderName, "->")
				}
				fromLabel := fallbackLabel(fromName, fromRef)
				toLabel := fallbackLabel(toName, toRef)
				pairLabel := fromLabel + " → " + toLabel
				acc = &fpAgg{
					modelRef:  b.ModelRef,
					fromProv:  fromLabel,
					toProv:    toLabel,
					pairLabel: pairLabel,
					failClass: failCls,
				}
				fpGroups[fk] = acc
			}
			if kn := strings.TrimSpace(b.KeyName); kn != "" && (acc.toKeyName == "" || b.Requests > acc.toKeyMaxReqs) {
				acc.toKeyName = kn
				acc.toKeyMaxReqs = b.Requests
			}
			acc.requests += maxInt640(b.Requests)
			if b.AffectedUsers > acc.affectedUsers {
				acc.affectedUsers = b.AffectedUsers
			}
			acc.wastedWaitMs += maxInt640(b.WastedWaitMs)
			if b.MaxWaitMs > acc.maxWaitMs {
				acc.maxWaitMs = b.MaxWaitMs
			}
			acc.theoCache += maxInt640(b.TheoreticalCacheTokens)
			acc.actualCache += maxInt640(b.ActualCacheTokens)
			acc.cacheGap += maxInt640(b.CacheGapTokens)
			continue
		}

		if b.Kind == OpportunityKindVIP5m {
			continue
		}

		switch b.Kind {
		case OpportunityKindCacheTruth:
			totTheoCache += maxInt640(b.TheoreticalCacheTokens)
			totActualCache += maxInt640(b.ActualCacheTokens)
			totCacheGap += maxInt640(b.CacheGapTokens)
			totFailoverGap += maxInt640(b.FailoverGapTokens)
			totSevereTear += maxInt640(b.SevereTearRequests)
			cacheDeliveredUnits = AddUnits(cacheDeliveredUnits, b.DeliveredCostUnits)
			totCacheSubsidyUnits = AddUnits(totCacheSubsidyUnits, b.PlatformCostUnits)
		case OpportunityKindTimeoutSwitch:
			timeoutWaitMs += maxInt640(b.WastedWaitMs)
			timeoutReqs += maxInt640(b.Requests)
			sumWaitMs += maxInt640(b.WastedWaitMs)
			sumWaitReqs += maxInt640(b.Requests)
			if b.AffectedUsers > maxWaitUsers {
				maxWaitUsers = b.AffectedUsers
			}
		case OpportunityKindRejectedPingpong:
			pingpongWaitMs += maxInt640(b.WastedWaitMs)
			pingpongAttempts += maxInt640(b.Attempts)
			sumWaitMs += maxInt640(b.WastedWaitMs)
			sumWaitReqs += maxInt640(b.Requests)
			if b.AffectedUsers > maxWaitUsers {
				maxWaitUsers = b.AffectedUsers
			}
		case OpportunityKindSerialRetryWait:
			sumWaitMs += maxInt640(b.WastedWaitMs)
			sumWaitReqs += maxInt640(b.Requests)
			if b.AffectedUsers > maxWaitUsers {
				maxWaitUsers = b.AffectedUsers
			}
		case OpportunityKindMidstreamRetry:
			cnt := maxInt640(b.Attempts)
			if cnt == 0 {
				cnt = maxInt640(b.Requests)
			}
			midstreamRetryCount += cnt
			sumWaitMs += maxInt640(b.WastedWaitMs)
			sumWaitReqs += maxInt640(b.Requests)
			if b.AffectedUsers > maxWaitUsers {
				maxWaitUsers = b.AffectedUsers
			}
		case OpportunityKindHedgeSunkCost:
			totHedgeLostAttempts += maxInt640(b.Attempts)
			totHedgeSunkUnits = AddUnits(totHedgeSunkUnits, b.SunkCostUnits)
			totHedgePlatformUnits = AddUnits(totHedgePlatformUnits, b.PlatformCostUnits)
		default:
			continue
		}

		trigger := b.TriggerCode
		if b.Kind == OpportunityKindCacheTruth {
			trigger = "CACHE_AUDIT"
		}
		gk := oppAggKey{
			kind:    b.Kind,
			model:   b.ModelRef,
			prov:    b.ProviderRef,
			key:     b.KeyRef,
			trigger: trigger,
		}
		g := groups[gk]
		if g == nil {
			g = &oppAgg{
				kind:               b.Kind,
				modelRef:           b.ModelRef,
				providerRef:        b.ProviderRef,
				providerName:       strings.TrimSpace(b.ProviderName),
				keyRef:             b.KeyRef,
				keyName:            strings.TrimSpace(b.KeyName),
				triggerCode:        trigger,
				sunkCostUnits:      ZeroUnits,
				platformCostUnits:  ZeroUnits,
				deliveredCostUnits: ZeroUnits,
				userPaidCostUnits:  ZeroUnits,
			}
			groups[gk] = g
		}
		if g.providerName == "" && strings.TrimSpace(b.ProviderName) != "" {
			g.providerName = strings.TrimSpace(b.ProviderName)
		}
		if g.keyName == "" && strings.TrimSpace(b.KeyName) != "" {
			g.keyName = strings.TrimSpace(b.KeyName)
		}
		g.requests += maxInt640(b.Requests)
		g.attempts += maxInt640(b.Attempts)
		if b.AffectedUsers > g.affectedUsers {
			g.affectedUsers = b.AffectedUsers
		}
		g.failoverRequests += maxInt640(b.FailoverRequests)
		g.severeTearRequests += maxInt640(b.SevereTearRequests)
		g.wastedWaitMs += maxInt640(b.WastedWaitMs)
		if b.MaxWaitMs > g.maxWaitMs {
			g.maxWaitMs = b.MaxWaitMs
		}
		g.sumTTFTMs += maxInt640(b.SumTTFTMs)
		g.theoreticalCacheTokens += maxInt640(b.TheoreticalCacheTokens)
		g.actualCacheTokens += maxInt640(b.ActualCacheTokens)
		g.cacheGapTokens += maxInt640(b.CacheGapTokens)
		g.failoverGapTokens += maxInt640(b.FailoverGapTokens)
		g.sunkCostUnits = AddUnits(g.sunkCostUnits, b.SunkCostUnits)
		g.platformCostUnits = AddUnits(g.platformCostUnits, b.PlatformCostUnits)
		g.deliveredCostUnits = AddUnits(g.deliveredCostUnits, b.DeliveredCostUnits)
		g.userBilledCacheTokens += maxInt640(b.UserBilledCacheTokens)
		g.guaranteeAppliedRequests += maxInt640(b.GuaranteeAppliedRequests)
		g.userPaidCostUnits = AddUnits(g.userPaidCostUnits, b.UserPaidCostUnits)
	}

	// Build model-best cache peer benchmarks and CacheMatrix from cache_truth groups.
	cacheByModel := make(map[string][]*oppAgg)
	for _, g := range groups {
		if g.kind == OpportunityKindCacheTruth && g.theoreticalCacheTokens > 0 {
			cacheByModel[g.modelRef] = append(cacheByModel[g.modelRef], g)
		}
	}

	minPeerSamples := cachePeerSampleFloor(windowLabel)
	peerBench := make(map[string]cachePeerBench, len(cacheByModel))
	cacheMatrix := make([]CacheTruthModelRow, 0, len(cacheByModel))
	lowCacheKeysCount := 0
	marginInvertedKeysCount := 0

	for modelRef, list := range cacheByModel {
		best, lowSample := selectBestCachePeer(list, minPeerSamples)
		bestRatio := calcOppCacheRatio(best.actualCacheTokens, best.theoreticalCacheTokens)
		bestLabel := formatPeerKeyLabel(fallbackLabel(best.providerName, best.providerRef), fallbackLabel(best.keyName, best.keyRef))
		peerBench[modelRef] = cachePeerBench{
			bestRatio:       bestRatio,
			bestLabel:       bestLabel,
			bestSampleCount: best.requests,
			lowSample:       lowSample,
			hasPeer:         len(list) > 1,
		}

		worstRatio := bestRatio
		var modelTotalGap int64
		modelTotalSubsidyUnits := ZeroUnits
		keyRows := make([]CacheTruthKeyRow, 0, len(list))
		hasQualified := false
		for _, g := range list {
			if g.requests >= 3 {
				hasQualified = true
				break
			}
		}

		for _, g := range list {
			ratio := calcOppCacheRatio(g.actualCacheTokens, g.theoreticalCacheTokens)
			userBilledRatio := calcOppCacheRatio(g.userBilledCacheTokens, g.theoreticalCacheTokens)
			guaranteeRatio := 0.0
			if g.requests > 0 && g.guaranteeAppliedRequests > 0 {
				guaranteeRatio = roundRatio4(math.Min(1.0, float64(g.guaranteeAppliedRequests)/float64(g.requests)))
			}
			supplierUSD := roundUSD6(UnitsToUSD(string(g.deliveredCostUnits)))
			subsidyUSD := roundUSD6(UnitsToUSD(string(g.platformCostUnits)))
			userPaidUSD := roundUSD6(UnitsToUSD(string(g.userPaidCostUnits)))
			inverted := isMarginInverted(subsidyUSD, userPaidUSD)
			if inverted {
				marginInvertedKeysCount++
			}
			modelTotalSubsidyUnits = AddUnits(modelTotalSubsidyUnits, g.platformCostUnits)

			deltaPP := round1(math.Max(0, (bestRatio-ratio)*100.0))
			avgTTFT := int64(0)
			if g.requests > 0 {
				avgTTFT = g.sumTTFTMs / g.requests
			}
			modelTotalGap += g.cacheGapTokens
			if (!hasQualified || g.requests >= 3) && ratio < worstRatio {
				worstRatio = ratio
			}
			if (len(list) > 1 && deltaPP >= 10.0 && g.requests >= 3) ||
				(len(list) == 1 && ratio < 0.72 && g.cacheGapTokens >= 1_000_000 && g.requests >= 5) ||
				inverted {
				lowCacheKeysCount++
			}
			keyRows = append(keyRows, CacheTruthKeyRow{
				ProviderRef:              g.providerRef,
				ProviderName:             fallbackLabel(g.providerName, g.providerRef),
				KeyRef:                   g.keyRef,
				KeyName:                  fallbackLabel(g.keyName, g.keyRef),
				Requests:                 g.requests,
				CacheHitRatio:            ratio,
				CacheGapTokens:           g.cacheGapTokens,
				FailoverRequests:         g.failoverRequests,
				SevereTearRequests:       g.severeTearRequests,
				AvgTTFTMs:                avgTTFT,
				DeltaFromBestPP:          deltaPP,
				UserBilledCacheRatio:     userBilledRatio,
				GuaranteeAppliedRequests: g.guaranteeAppliedRequests,
				GuaranteeAppliedRatio:    guaranteeRatio,
				SupplierCostUSD:          supplierUSD,
				PlatformSubsidyUSD:       subsidyUSD,
				UserPaidUSD:              userPaidUSD,
				MarginInverted:           inverted,
			})
		}
		sort.Slice(keyRows, func(i, j int) bool {
			if keyRows[i].CacheHitRatio != keyRows[j].CacheHitRatio {
				return keyRows[i].CacheHitRatio > keyRows[j].CacheHitRatio
			}
			if keyRows[i].Requests != keyRows[j].Requests {
				return keyRows[i].Requests > keyRows[j].Requests
			}
			return keyRows[i].KeyRef < keyRows[j].KeyRef
		})

		cacheMatrix = append(cacheMatrix, CacheTruthModelRow{
			ModelRef:           modelRef,
			BestCacheHitRatio:  bestRatio,
			WorstCacheHitRatio: worstRatio,
			SpreadPP:           round1(math.Max(0, (bestRatio-worstRatio)*100.0)),
			TotalGapTokens:     modelTotalGap,
			BestSampleCount:    best.requests,
			BenchmarkLowSample: lowSample,
			TotalSubsidyUSD:    roundUSD6(UnitsToUSD(string(modelTotalSubsidyUnits))),
			Keys:               keyRows,
		})
	}
	sort.Slice(cacheMatrix, func(i, j int) bool {
		if cacheMatrix[i].SpreadPP != cacheMatrix[j].SpreadPP {
			return cacheMatrix[i].SpreadPP > cacheMatrix[j].SpreadPP
		}
		if cacheMatrix[i].TotalGapTokens != cacheMatrix[j].TotalGapTokens {
			return cacheMatrix[i].TotalGapTokens > cacheMatrix[j].TotalGapTokens
		}
		return cacheMatrix[i].ModelRef < cacheMatrix[j].ModelRef
	})

	// Build scored OpportunityItems across all groups (keep full slice for provider_cross_model).
	allItems := make([]OpportunityItem, 0, len(groups))
	items := make([]OpportunityItem, 0, len(groups))
	for _, g := range groups {
		item, ok := buildOpportunityItem(g, peerBench[g.modelRef])
		if !ok {
			continue
		}
		allItems = append(allItems, item)
		if kindFilter != "" && item.Kind != kindFilter {
			continue
		}
		items = append(items, item)
	}
	sortOpportunityItems(allItems)
	sortOpportunityItems(items)

	// Build companion views: client_protocols, failover_pairs, provider_cross_model.
	clientProtocols := make([]ClientProtocolRow, 0, len(cpGroups))
	for _, acc := range cpGroups {
		if acc.requests <= 0 {
			continue
		}
		failRatio := roundRatio4(math.Min(1.0, float64(acc.failed)/float64(acc.requests)))
		intrRatio := roundRatio4(math.Min(1.0, float64(acc.interrupted)/float64(acc.requests)))
		clientProtocols = append(clientProtocols, ClientProtocolRow{
			ClientID:           acc.clientID,
			InProtocol:         acc.inProto,
			OutProtocol:        acc.outProto,
			Converted:          acc.converted,
			Requests:           acc.requests,
			Failed:             acc.failed,
			Interrupted:        acc.interrupted,
			FailureRatio:       failRatio,
			InterruptedRatio:   intrRatio,
			AvgTTFTMs:          acc.sumTTFTMs / acc.requests,
			AvgTTFBMs:          acc.sumTTFBMs / acc.requests,
			CacheHitRatio:      calcOppCacheRatio(acc.actualCache, acc.theoCache),
			HasCacheData:       acc.theoCache > 0,
			CacheGapTokens:     acc.cacheGap,
			SevereTearRequests: acc.severeTear,
			UserPaidUSD:        roundUSD6(UnitsToUSD(string(acc.userPaid))),
		})
	}
	sort.Slice(clientProtocols, func(i, j int) bool {
		if clientProtocols[i].Requests != clientProtocols[j].Requests {
			return clientProtocols[i].Requests > clientProtocols[j].Requests
		}
		if clientProtocols[i].ClientID != clientProtocols[j].ClientID {
			return clientProtocols[i].ClientID < clientProtocols[j].ClientID
		}
		if clientProtocols[i].InProtocol != clientProtocols[j].InProtocol {
			return clientProtocols[i].InProtocol < clientProtocols[j].InProtocol
		}
		return clientProtocols[i].OutProtocol < clientProtocols[j].OutProtocol
	})

	failoverPairs := make([]FailoverPairRow, 0, len(fpGroups))
	for _, acc := range fpGroups {
		if acc.requests <= 0 {
			continue
		}
		failoverPairs = append(failoverPairs, FailoverPairRow{
			ModelRef:            acc.modelRef,
			FromProvider:        acc.fromProv,
			ToProvider:          acc.toProv,
			PairLabel:           acc.pairLabel,
			PrimaryFailureClass: acc.failClass,
			ToKeyName:           acc.toKeyName,
			Requests:            acc.requests,
			AffectedUsers:       acc.affectedUsers,
			WastedWaitMs:        acc.wastedWaitMs,
			AvgWaitMs:           acc.wastedWaitMs / acc.requests,
			MaxWaitMs:           acc.maxWaitMs,
			CacheHitRatio:       calcOppCacheRatio(acc.actualCache, acc.theoCache),
			HasCacheData:        acc.theoCache > 0,
			CacheGapTokens:      acc.cacheGap,
		})
	}
	sort.Slice(failoverPairs, func(i, j int) bool {
		if failoverPairs[i].WastedWaitMs != failoverPairs[j].WastedWaitMs {
			return failoverPairs[i].WastedWaitMs > failoverPairs[j].WastedWaitMs
		}
		if failoverPairs[i].Requests != failoverPairs[j].Requests {
			return failoverPairs[i].Requests > failoverPairs[j].Requests
		}
		if failoverPairs[i].ModelRef != failoverPairs[j].ModelRef {
			return failoverPairs[i].ModelRef < failoverPairs[j].ModelRef
		}
		return failoverPairs[i].PairLabel < failoverPairs[j].PairLabel
	})
	if len(failoverPairs) > 25 {
		failoverPairs = failoverPairs[:25]
	}

	providerCrossModel := buildProviderCrossModel(allItems)

	// Assemble top-level OpportunitySummary (always full-window regardless of kindFilter).
	recoverableWait := anchorWastedWaitMs
	if recoverableWait == 0 && sumWaitMs > 0 {
		recoverableWait = sumWaitMs
	}
	affected200 := anchorFailoverReqs
	if affected200 == 0 && sumWaitReqs > 0 {
		affected200 = sumWaitReqs
	}
	affectedUsers := anchorAffectedUsers
	if affectedUsers == 0 && maxWaitUsers > 0 {
		affectedUsers = maxWaitUsers
	}
	deliveredAnchor := anchorDeliveredUnits
	if CompareUnits(deliveredAnchor, ZeroUnits) <= 0 {
		deliveredAnchor = cacheDeliveredUnits
	}

	weightedCache := calcOppCacheRatio(totActualCache, totTheoCache)
	hedgeSunkUSD := roundUSD6(UnitsToUSD(string(totHedgeSunkUnits)))
	hedgePlatformUSD := roundUSD6(UnitsToUSD(string(totHedgePlatformUnits)))
	deliveredPrimaryUSD := roundUSD6(UnitsToUSD(string(deliveredAnchor)))
	hedgeCostShare := roundRatio4(RatioUnits(totHedgeSunkUnits, deliveredAnchor))
	totalCacheSubsidyUSD := roundUSD6(UnitsToUSD(string(totCacheSubsidyUnits)))

	coverageHours := round2(float64(len(distinctSlots)) * 5.0 / 60.0)

	return OpportunitiesResponse{
		Supported:           true,
		Window:              windowLabel,
		GeneratedAt:         now.UTC(),
		BucketCoverageHours: coverageHours,
		Summary: OpportunitySummary{
			RecoverableWaitMs:       recoverableWait,
			Affected200Requests:     affected200,
			AffectedUsers:           affectedUsers,
			TimeoutSwitchWaitMs:     timeoutWaitMs,
			TimeoutSwitchRequests:   timeoutReqs,
			Pingpong4xxWaitMs:       pingpongWaitMs,
			Pingpong4xxAttempts:     pingpongAttempts,
			CacheGapTokens:          totCacheGap,
			FailoverCacheGapTokens:  totFailoverGap,
			TheoreticalCacheTokens:  totTheoCache,
			ActualCacheTokens:       totActualCache,
			WeightedCacheHitRatio:   weightedCache,
			LowCacheKeysCount:       lowCacheKeysCount,
			SevereTearRequests:      totSevereTear,
			HedgeSunkCostUSD:        hedgeSunkUSD,
			HedgePlatformCostUSD:    hedgePlatformUSD,
			HedgeLostAttempts:       totHedgeLostAttempts,
			DeliveredPrimaryCostUSD: deliveredPrimaryUSD,
			HedgeCostShare:          hedgeCostShare,
			TotalCacheSubsidyUSD:    totalCacheSubsidyUSD,
			MarginInvertedKeysCount: marginInvertedKeysCount,
			MidstreamRetryCount:     midstreamRetryCount,
			FailoverPairsCount:      len(failoverPairs),
		},
		Items:              items,
		CacheMatrix:        cacheMatrix,
		ClientProtocols:    clientProtocols,
		FailoverPairs:      failoverPairs,
		ProviderCrossModel: providerCrossModel,
		StageTimings: StageTimingsBreakdown{
			Available: false,
			Window:    windowLabel,
			Stages:    []StageTimingEntry{},
		},
	}
}

func sortOpportunityItems(items []OpportunityItem) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Score != items[j].Score {
			return items[i].Score > items[j].Score
		}
		if items[i].WastedWaitMs != items[j].WastedWaitMs {
			return items[i].WastedWaitMs > items[j].WastedWaitMs
		}
		if items[i].CacheGapTokens != items[j].CacheGapTokens {
			return items[i].CacheGapTokens > items[j].CacheGapTokens
		}
		if items[i].SunkCostUSD != items[j].SunkCostUSD {
			return items[i].SunkCostUSD > items[j].SunkCostUSD
		}
		return items[i].ID < items[j].ID
	})
}

func buildProviderCrossModel(items []OpportunityItem) []ProviderCrossModelRow {
	type provAgg struct {
		providerRef     string
		providerName    string
		models          map[string]struct{}
		wastedWaitMs    int64
		cacheGapTokens  int64
		sunkCostUSD     float64
		subsidyUSD      float64
		oppCount        int
		topScore        float64
		dominantIssue   string
		hasMarginInvert bool
	}
	byProv := make(map[string]*provAgg)
	for _, it := range items {
		pref := strings.TrimSpace(it.ProviderRef)
		if pref == "" || pref == "_all" || pref == "unassigned" {
			continue
		}
		acc := byProv[pref]
		if acc == nil {
			acc = &provAgg{
				providerRef:  pref,
				providerName: fallbackLabel(it.ProviderName, pref),
				models:       make(map[string]struct{}),
			}
			byProv[pref] = acc
		}
		if it.ModelRef != "" && it.ModelRef != "_all" {
			acc.models[it.ModelRef] = struct{}{}
		}
		acc.wastedWaitMs += it.WastedWaitMs
		acc.cacheGapTokens += it.CacheGapTokens
		acc.sunkCostUSD += it.SunkCostUSD
		acc.subsidyUSD += it.PlatformSubsidyUSD
		acc.oppCount++
		if it.MarginInverted {
			acc.hasMarginInvert = true
		}
		if acc.dominantIssue == "" || it.Score > acc.topScore {
			acc.topScore = it.Score
			acc.dominantIssue = formatDominantIssueLabel(it)
		}
	}

	out := make([]ProviderCrossModelRow, 0)
	for _, acc := range byProv {
		if len(acc.models) < 2 {
			continue
		}
		models := make([]string, 0, len(acc.models))
		for m := range acc.models {
			models = append(models, m)
		}
		sort.Strings(models)
		dom := acc.dominantIssue
		if acc.hasMarginInvert && !strings.Contains(dom, "倒挂") {
			dom = "低缓保底倒挂"
		}
		out = append(out, ProviderCrossModelRow{
			ProviderRef:         acc.providerRef,
			ProviderName:        acc.providerName,
			AffectedModelsCount: len(models),
			Models:              models,
			TotalWastedWaitMs:   acc.wastedWaitMs,
			TotalCacheGapTokens: acc.cacheGapTokens,
			TotalSunkCostUSD:    roundUSD6(acc.sunkCostUSD),
			TotalSubsidyUSD:     roundUSD6(acc.subsidyUSD),
			OpportunityCount:    acc.oppCount,
			DominantIssue:       dom,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AffectedModelsCount != out[j].AffectedModelsCount {
			return out[i].AffectedModelsCount > out[j].AffectedModelsCount
		}
		if out[i].OpportunityCount != out[j].OpportunityCount {
			return out[i].OpportunityCount > out[j].OpportunityCount
		}
		if out[i].TotalWastedWaitMs != out[j].TotalWastedWaitMs {
			return out[i].TotalWastedWaitMs > out[j].TotalWastedWaitMs
		}
		ci := out[i].TotalSubsidyUSD + out[i].TotalSunkCostUSD
		cj := out[j].TotalSubsidyUSD + out[j].TotalSunkCostUSD
		if ci != cj {
			return ci > cj
		}
		return out[i].ProviderRef < out[j].ProviderRef
	})
	return out
}

func formatDominantIssueLabel(it OpportunityItem) string {
	switch it.Kind {
	case OpportunityKindCacheTruth:
		if it.MarginInverted {
			return "低缓保底倒挂"
		}
		return "低缓/失缓"
	case OpportunityKindTimeoutSwitch:
		return "超时切换"
	case OpportunityKindRejectedPingpong:
		if it.TriggerCode == "404_RESOURCE_NOT_FOUND" {
			return "404 映射错误"
		}
		return "400 上游乒乓"
	case OpportunityKindSerialRetryWait:
		return "串行重试"
	case OpportunityKindMidstreamRetry:
		return "流中重试"
	case OpportunityKindHedgeSunkCost:
		return "对冲沉没"
	default:
		return it.TriggerLabel
	}
}

func selectBestCachePeer(list []*oppAgg, minSamples int64) (*oppAgg, bool) {
	if minSamples < 1 {
		minSamples = 1
	}
	var bestQualified *oppAgg
	var bestBySample *oppAgg
	betterRatio := func(cand, cur *oppAgg) bool {
		if cur == nil {
			return true
		}
		rc := calcOppCacheRatio(cand.actualCacheTokens, cand.theoreticalCacheTokens)
		rr := calcOppCacheRatio(cur.actualCacheTokens, cur.theoreticalCacheTokens)
		if rc != rr {
			return rc > rr
		}
		if cand.theoreticalCacheTokens != cur.theoreticalCacheTokens {
			return cand.theoreticalCacheTokens > cur.theoreticalCacheTokens
		}
		if cand.requests != cur.requests {
			return cand.requests > cur.requests
		}
		return cand.keyRef < cur.keyRef
	}
	betterSample := func(cand, cur *oppAgg) bool {
		if cur == nil {
			return true
		}
		if cand.requests != cur.requests {
			return cand.requests > cur.requests
		}
		if cand.theoreticalCacheTokens != cur.theoreticalCacheTokens {
			return cand.theoreticalCacheTokens > cur.theoreticalCacheTokens
		}
		rc := calcOppCacheRatio(cand.actualCacheTokens, cand.theoreticalCacheTokens)
		rr := calcOppCacheRatio(cur.actualCacheTokens, cur.theoreticalCacheTokens)
		if rc != rr {
			return rc > rr
		}
		return cand.keyRef < cur.keyRef
	}
	for _, g := range list {
		if betterSample(g, bestBySample) {
			bestBySample = g
		}
		if g.requests >= minSamples {
			if betterRatio(g, bestQualified) {
				bestQualified = g
			}
		}
	}
	if bestQualified != nil {
		return bestQualified, false
	}
	return bestBySample, true
}

func buildOpportunityItem(g *oppAgg, bench cachePeerBench) (OpportunityItem, bool) {
	provName := fallbackLabel(g.providerName, g.providerRef)
	keyName := fallbackLabel(g.keyName, g.keyRef)
	avgWaitMs := int64(0)
	if g.attempts > 0 {
		avgWaitMs = g.wastedWaitMs / g.attempts
	}
	avgTTFTMs := int64(0)
	if g.requests > 0 {
		avgTTFTMs = g.sumTTFTMs / g.requests
	}
	sunkUSD := roundUSD6(UnitsToUSD(string(g.sunkCostUnits)))
	platformUSD := roundUSD6(UnitsToUSD(string(g.platformCostUnits)))

	item := OpportunityItem{
		ID:                     opportunityID(g.kind, g.modelRef, g.providerRef, g.keyRef, g.triggerCode),
		Kind:                   g.kind,
		ModelRef:               g.modelRef,
		ProviderRef:            g.providerRef,
		ProviderName:           provName,
		KeyRef:                 g.keyRef,
		KeyName:                keyName,
		TriggerCode:            g.triggerCode,
		Requests:               g.requests,
		Attempts:               g.attempts,
		AffectedUsers:          g.affectedUsers,
		FailoverRequests:       g.failoverRequests,
		SevereTearRequests:     g.severeTearRequests,
		WastedWaitMs:           g.wastedWaitMs,
		AvgWaitMs:              avgWaitMs,
		MaxWaitMs:              g.maxWaitMs,
		AvgTTFTMs:              avgTTFTMs,
		TheoreticalCacheTokens: g.theoreticalCacheTokens,
		ActualCacheTokens:      g.actualCacheTokens,
		CacheGapTokens:         g.cacheGapTokens,
		FailoverGapTokens:      g.failoverGapTokens,
		SunkCostUSD:            sunkUSD,
		PlatformCostUSD:        platformUSD,
	}

	switch g.kind {
	case OpportunityKindCacheTruth:
		if g.theoreticalCacheTokens <= 0 {
			return OpportunityItem{}, false
		}
		ratio := calcOppCacheRatio(g.actualCacheTokens, g.theoreticalCacheTokens)
		userBilledRatio := calcOppCacheRatio(g.userBilledCacheTokens, g.theoreticalCacheTokens)
		guaranteeRatio := 0.0
		if g.requests > 0 && g.guaranteeAppliedRequests > 0 {
			guaranteeRatio = roundRatio4(math.Min(1.0, float64(g.guaranteeAppliedRequests)/float64(g.requests)))
		}
		supplierUSD := roundUSD6(UnitsToUSD(string(g.deliveredCostUnits)))
		subsidyUSD := roundUSD6(UnitsToUSD(string(g.platformCostUnits)))
		userPaidUSD := roundUSD6(UnitsToUSD(string(g.userPaidCostUnits)))
		inverted := isMarginInverted(subsidyUSD, userPaidUSD)
		gapPP := round1(math.Max(0, (bench.bestRatio-ratio)*100.0))

		isPeerLagging := bench.hasPeer && gapPP >= 8.0 && g.cacheGapTokens >= 200_000 && g.requests >= 3
		isSevereTear := g.severeTearRequests >= 2 && g.cacheGapTokens >= 500_000
		isStandaloneLow := !bench.hasPeer && ratio < 0.72 && g.cacheGapTokens >= 1_000_000 && g.requests >= 5
		if !isPeerLagging && !isSevereTear && !isStandaloneLow && !inverted {
			return OpportunityItem{}, false
		}

		item.TaxType = "cache"
		item.CacheHitRatio = ratio
		item.ModelBestCacheRatio = bench.bestRatio
		item.ModelBestKeyLabel = bench.bestLabel
		item.ModelBestSampleCount = bench.bestSampleCount
		item.BenchmarkLowSample = bench.lowSample
		item.CacheGapPP = gapPP
		item.UserBilledCacheRatio = userBilledRatio
		item.GuaranteeAppliedRequests = g.guaranteeAppliedRequests
		item.GuaranteeAppliedRatio = guaranteeRatio
		item.PlatformSubsidyUSD = subsidyUSD
		item.SupplierCostUSD = supplierUSD
		item.UserPaidUSD = userPaidUSD
		item.MarginInverted = inverted

		failoverGapShare := 0.0
		if g.cacheGapTokens > 0 {
			failoverGapShare = float64(g.failoverGapTokens) / float64(g.cacheGapTokens)
		}
		failoverReqShare := 0.0
		if g.requests > 0 {
			failoverReqShare = float64(g.failoverRequests) / float64(g.requests)
		}
		isFailoverTearing := failoverGapShare >= 0.45 || failoverReqShare >= 0.35

		score := math.Min(45.0, gapPP*1.5) +
			math.Min(35.0, math.Log10(1.0+float64(g.cacheGapTokens)/100_000.0)*14.0) +
			math.Min(15.0, float64(g.severeTearRequests)*0.5) +
			math.Min(5.0, float64(g.affectedUsers)*0.5)
		if inverted {
			score += 12.0
		} else if subsidyUSD >= 1.0 {
			score += math.Min(8.0, math.Log10(1.0+subsidyUSD)*4.0)
		}
		item.Score = clampScore(score)
		item.Severity = scoreSeverity(item.Score)

		subsidySuffix := ""
		if g.guaranteeAppliedRequests > 0 || subsidyUSD > 0.05 {
			if inverted {
				subsidySuffix = fmt.Sprintf("；缓存保底触发 %d 次（保底计费 %.1f%%），平台倒贴补贴 $%.2f 已高于/逼近用户实付 $%.2f【毛利倒挂】",
					g.guaranteeAppliedRequests, userBilledRatio*100, subsidyUSD, userPaidUSD)
			} else {
				subsidySuffix = fmt.Sprintf("；缓存保底触发 %d 次（保底计费 %.1f%%），平台补贴 $%.2f",
					g.guaranteeAppliedRequests, userBilledRatio*100, subsidyUSD)
			}
		}

		if isFailoverTearing {
			if gapPP >= 5.0 {
				item.TriggerLabel = fmt.Sprintf("切换失缓 -%.1fpp", gapPP)
			} else {
				item.TriggerLabel = "故障切换失缓"
			}
			item.Headline = fmt.Sprintf("%s @ %s · %s：故障切换引发缓存撕裂（切换失缓占 %.0f%%）", g.modelRef, provName, keyName, failoverGapShare*100)
			if bench.hasPeer && bench.bestLabel != "" {
				item.QuantifiedBill = fmt.Sprintf(
					"窗口内 %d 次长上下文交付中有 %d 次来自切换/重试，实测缓存 %.1f%%（同模型最优 %s 达 %.1f%%），总缺口 %s tokens，其中故障切换直接造成 %s tokens 失缓%s。",
					g.requests, g.failoverRequests, ratio*100, bench.bestLabel, bench.bestRatio*100,
					formatTokensCN(g.cacheGapTokens), formatTokensCN(g.failoverGapTokens), subsidySuffix,
				)
				item.Prescription = fmt.Sprintf(
					"先消除主路频繁切流根因（减少超时与 4xx 乒乓），稳定会话粘性后再核验 %s · %s 的真实缓存表现，并与同模型最优通道 %s 对照。",
					provName, keyName, bench.bestLabel,
				)
			} else {
				item.QuantifiedBill = fmt.Sprintf(
					"窗口内 %d 次长上下文交付中有 %d 次来自切换/重试，实测缓存 %.1f%%，总缺口 %s tokens（切换造成 %s tokens 失缓，严重撕裂 %d 次）%s。",
					g.requests, g.failoverRequests, ratio*100,
					formatTokensCN(g.cacheGapTokens), formatTokensCN(g.failoverGapTokens), g.severeTearRequests, subsidySuffix,
				)
				item.Prescription = fmt.Sprintf("先消除主路频繁切流根因，稳定会话粘性以保护 %s · %s 的长上下文缓存前缀。", provName, keyName)
			}
			item.TradeoffNote = "减少无效切换可显著保住大上下文前缀缓存，但主路出现真故障时单次等待时间可能拉长，需配合健康探测及时摘除异常通道。"
		} else {
			if bench.hasPeer && gapPP >= 5.0 {
				if inverted {
					item.TriggerLabel = fmt.Sprintf("毛利倒挂 -%.1fpp", gapPP)
				} else {
					item.TriggerLabel = fmt.Sprintf("低缓通道 -%.1fpp", gapPP)
				}
				item.Headline = fmt.Sprintf("%s @ %s · %s：该密钥实测缓存显著低于同模型最优通道（%.1f%% vs %.1f%%）", g.modelRef, provName, keyName, ratio*100, bench.bestRatio*100)
				item.QuantifiedBill = fmt.Sprintf(
					"窗口内 %d 次长上下文交付，实测缓存 %.1f%%（同模型最优 %s 达 %.1f%%，落后 %.1fpp），累计未命中缺口 %s tokens（严重撕裂 %d 次，均首字 %s）%s。",
					g.requests, ratio*100, bench.bestLabel, bench.bestRatio*100, gapPP,
					formatTokensCN(g.cacheGapTokens), g.severeTearRequests, formatMsCN(avgTTFTMs), subsidySuffix,
				)
				item.Prescription = fmt.Sprintf(
					"核查 %s · %s 上游是否透传 prompt cache 或协议转换是否改写前缀；若属上游渠道原生低缓，建议下调权重并将长上下文流量倾斜至最优通道 %s。",
					provName, keyName, bench.bestLabel,
				)
			} else {
				if inverted {
					item.TriggerLabel = fmt.Sprintf("保底倒挂 %.1f%%", ratio*100)
				} else {
					item.TriggerLabel = fmt.Sprintf("缓存偏低 %.1f%%", ratio*100)
				}
				item.Headline = fmt.Sprintf("%s @ %s · %s：该密钥实测缓存显著低于预期（%.1f%%）", g.modelRef, provName, keyName, ratio*100)
				item.QuantifiedBill = fmt.Sprintf(
					"窗口内 %d 次长上下文交付，实测缓存 %.1f%%，累计未命中缺口 %s tokens（严重撕裂 %d 次，均首字 %s）%s。",
					g.requests, ratio*100, formatTokensCN(g.cacheGapTokens), g.severeTearRequests, formatMsCN(avgTTFTMs), subsidySuffix,
				)
				item.Prescription = fmt.Sprintf("核查 %s · %s 上游是否支持并正确透传 prompt cache，检查协议转换或系统提示词是否破坏前缀命中。", provName, keyName)
			}
			item.TradeoffNote = "将流量从低缓密钥切往高缓通道可立即压降重复预填充费用与首字延迟，但需确认目标高缓通道的并发与额度余量，避免引发 429 限流。"
		}
		return item, true

	case OpportunityKindTimeoutSwitch:
		if g.wastedWaitMs < 5_000 || g.attempts < 1 {
			return OpportunityItem{}, false
		}
		item.TaxType = "wait"
		avgSec := avgWaitMs / 1000
		if avgSec < 1 {
			avgSec = 1
		}
		item.TriggerLabel = fmt.Sprintf("TIMEOUT %ds", avgSec)
		waitMin := float64(g.wastedWaitMs) / 60_000.0
		score := math.Min(55.0, math.Log10(1.0+waitMin*2.0)*32.0) +
			math.Min(25.0, (float64(avgWaitMs)/60_000.0)*25.0) +
			math.Min(15.0, float64(g.requests)*0.4) +
			math.Min(5.0, float64(g.affectedUsers)*0.5)
		item.Score = clampScore(score)
		item.Severity = scoreSeverity(item.Score)
		item.Headline = fmt.Sprintf("%s @ %s · %s：上游慢超时拖累 200-OK 串行空等（均等 %s）", g.modelRef, provName, keyName, formatMsCN(avgWaitMs))
		item.QuantifiedBill = fmt.Sprintf(
			"%d 次最终成功请求先在该密钥上超时失败 %d 次，累计白等 %s（均等 %s，单次最长 %s，波及 %d 名用户）。",
			g.requests, g.attempts, formatWaitCN(g.wastedWaitMs), formatMsCN(avgWaitMs), formatMsCN(g.maxWaitMs), g.affectedUsers,
		)
		item.Prescription = fmt.Sprintf(
			"收紧 %s · %s 的 executor.timeout.first_content_ms（首字超时阈值）；在满足「流式请求且同分组存在健康备用通道」前提下，可启用或前移 routing.hedge.wait 对冲发包以缩短长尾空等。",
			provName, keyName,
		)
		item.TradeoffNote = "前提与权衡：routing.hedge.wait 仅在流式请求且同分组有可用备选通道时生效；收紧 first_content_ms 或前移对冲可大幅削减用户等待税，但会增加对冲落败（hedge_lost）的上游重复计费成本，需结合对冲沉没账单联动评估。"
		return item, true

	case OpportunityKindRejectedPingpong:
		if g.attempts < 1 || (g.wastedWaitMs < 2_000 && g.attempts < 3) {
			return OpportunityItem{}, false
		}
		item.TaxType = "wait"
		waitMin := float64(g.wastedWaitMs) / 60_000.0
		score := math.Min(50.0, math.Log10(1.0+waitMin*3.0)*30.0) +
			math.Min(30.0, math.Log10(1.0+float64(g.attempts))*15.0) +
			math.Min(10.0, (float64(avgWaitMs)/15_000.0)*10.0) +
			math.Min(10.0, float64(g.affectedUsers)*1.0)
		item.Score = clampScore(score)
		item.Severity = scoreSeverity(item.Score)

		if g.triggerCode == "404_RESOURCE_NOT_FOUND" {
			item.TriggerLabel = "404 映射错误"
			item.Headline = fmt.Sprintf("%s @ %s · %s：404 模型不支持导致串行乒乓空等（均等 %s）", g.modelRef, provName, keyName, formatMsCN(avgWaitMs))
			item.QuantifiedBill = fmt.Sprintf(
				"%d 次最终成功请求先命中该密钥 404 失败 %d 次，单次平均白等 %s，累计浪费 %s（波及 %d 名用户）。",
				g.requests, g.attempts, formatMsCN(avgWaitMs), formatWaitCN(g.wastedWaitMs), g.affectedUsers,
			)
			item.Prescription = fmt.Sprintf(
				"立即从密钥 %s · %s 移除不支持的 %s 模型映射（model mapping），阻止请求先在此通道白等 %s 后再 failover。",
				provName, keyName, g.modelRef, formatMsCN(avgWaitMs),
			)
			item.TradeoffNote = "摘除无效模型映射几乎零副作用，可直接归零此类串行空等并保护后续通道缓存命中；操作前只需确认同分组仍有其他健康密钥承接该模型。"
		} else {
			item.TriggerLabel = "400 上游乒乓"
			item.Headline = fmt.Sprintf("%s @ %s · %s：400 拒收被救回但不自动降权，持续制造乒乓空等", g.modelRef, provName, keyName)
			item.QuantifiedBill = fmt.Sprintf(
				"%d 次最终成功请求先在该密钥触发 400 拒收 %d 次，累计串行白等 %s（均等 %s，波及 %d 名用户）。",
				g.requests, g.attempts, formatWaitCN(g.wastedWaitMs), formatMsCN(avgWaitMs), g.affectedUsers,
			)
			item.Prescription = fmt.Sprintf(
				"网关对已被其他通道救回的 400 上游拒收不会自动惩罚降权该密钥；请核查 %s · %s 的协议/参数兼容性（如 tools、thinking、reasoning 字段），或移除该密钥上的 %s 模型映射。",
				provName, keyName, g.modelRef,
			)
			item.TradeoffNote = "若 400 由特定客户端扩展参数与上游不兼容引起，移除模型映射会小幅缩小该模型的供给池宽度，但可彻底消除每轮请求先碰壁再切换的隐性延迟。"
		}
		return item, true

	case OpportunityKindSerialRetryWait:
		if g.wastedWaitMs < 5_000 || g.attempts < 2 {
			return OpportunityItem{}, false
		}
		item.TaxType = "wait"
		item.TriggerLabel = formatSerialRetryTrigger(g.triggerCode)
		waitMin := float64(g.wastedWaitMs) / 60_000.0
		score := math.Min(55.0, math.Log10(1.0+waitMin*2.0)*30.0) +
			math.Min(25.0, math.Log10(1.0+float64(g.attempts))*13.0) +
			math.Min(10.0, (float64(avgWaitMs)/20_000.0)*10.0) +
			math.Min(10.0, float64(g.affectedUsers)*1.0)
		item.Score = clampScore(score)
		item.Severity = scoreSeverity(item.Score)
		item.Headline = fmt.Sprintf("%s @ %s · %s：%s 引发串行重试空等", g.modelRef, provName, keyName, item.TriggerLabel)
		item.QuantifiedBill = fmt.Sprintf(
			"%d 次最终成功请求先经历 %d 次失败切换，累计串行白等 %s（均等 %s，最长 %s，波及 %d 名用户）。",
			g.requests, g.attempts, formatWaitCN(g.wastedWaitMs), formatMsCN(avgWaitMs), formatMsCN(g.maxWaitMs), g.affectedUsers,
		)
		item.Prescription = fmt.Sprintf(
			"审视 gateway.retry_policy 的最大重试次数与退避等待上限，并排查 %s · %s 触发 %s 的根因（限流、过载或熔断恢复期），必要时下调该通道优先级。",
			provName, keyName, g.triggerCode,
		)
		item.TradeoffNote = "收紧 gateway.retry_policy 重试次数与退避可压缩长尾等待，但在全池抖动期间可能略微抬升终端报错率，需在可用率与尾延迟间权衡。"
		return item, true

	case OpportunityKindMidstreamRetry:
		if g.attempts < 1 {
			return OpportunityItem{}, false
		}
		item.TaxType = "wait"
		if g.triggerCode == "midstream_backup_failed" {
			item.TriggerLabel = "流中备路失败"
		} else {
			item.TriggerLabel = "流中重试"
		}
		waitMin := float64(g.wastedWaitMs) / 60_000.0
		score := math.Min(45.0, math.Log10(1.0+waitMin*3.0)*28.0) +
			math.Min(35.0, math.Log10(1.0+float64(g.attempts)*2.0)*20.0) +
			math.Min(10.0, (float64(avgWaitMs)/20_000.0)*10.0) +
			math.Min(10.0, float64(g.affectedUsers)*1.5)
		item.Score = clampScore(score)
		item.Severity = scoreSeverity(item.Score)
		item.Headline = fmt.Sprintf("%s @ %s · %s：流式输出中途断连触发%s（%d 次，均耗 %s）", g.modelRef, provName, keyName, item.TriggerLabel, g.attempts, formatMsCN(avgWaitMs))
		item.QuantifiedBill = fmt.Sprintf(
			"窗口内 %d 次请求在流式响应中途发生 %s %d 次，累计浪费 %s（单次最长 %s，波及 %d 名用户）。",
			g.requests, item.TriggerLabel, g.attempts, formatWaitCN(g.wastedWaitMs), formatMsCN(g.maxWaitMs), g.affectedUsers,
		)
		item.Prescription = "流中重试无网关调参旋钮，建议下调该密钥权重或联系上游核查长流断连"
		item.TradeoffNote = "流中断连发生在首字已下发后，重连会导致输出中断或体验割裂；下调高断连密钥权重可压降长流中断率，同时需留意同分组健康密钥的并发余量。"
		return item, true

	case OpportunityKindHedgeSunkCost:
		if sunkUSD < 0.05 && g.attempts < 5 {
			return OpportunityItem{}, false
		}
		item.TaxType = "cost"
		if g.triggerCode == "PRIMARY_HEDGE_LOST" {
			item.TriggerLabel = "主路被对冲淘汰"
		} else {
			item.TriggerLabel = "对冲副路落败"
		}
		score := math.Min(60.0, math.Log10(1.0+sunkUSD*2.0)*28.0) +
			math.Min(25.0, math.Log10(1.0+float64(g.attempts))*8.0) +
			math.Min(15.0, float64(g.affectedUsers)*1.0)
		item.Score = clampScore(score)
		item.Severity = scoreSeverity(item.Score)
		item.Headline = fmt.Sprintf("%s @ %s · %s：对冲落败产生上游沉没成本（$%.2f）", g.modelRef, provName, keyName, sunkUSD)
		item.QuantifiedBill = fmt.Sprintf(
			"窗口内发生 %d 次 %s（涉及 %d 次请求），产生未交付上游沉没成本 $%.2f（平台侧承担 $%.2f），落败尝试累计消耗等待 %s。",
			g.attempts, item.TriggerLabel, g.requests, sunkUSD, platformUSD, formatWaitCN(g.wastedWaitMs),
		)
		item.Prescription = fmt.Sprintf(
			"针对 %s @ %s · %s 适当放宽 routing.hedge.wait 触发等待时间、收紧 max_concurrent_upstreams 并发路数，并核查 platform_pays_losers 配置是否对高价模型过度承担落败成本。",
			g.modelRef, provName, keyName,
		)
		item.TradeoffNote = "等待与成本双端杠杆：拉大 routing.hedge.wait 或减少 max_concurrent_upstreams 可直接压降对冲沉没账单，但主路偶发慢响应时用户 P95 首字等待会相应上升，建议优先保留慢尾通道对冲、延后稳定通道对冲。"
		return item, true
	}

	return OpportunityItem{}, false
}

// BuildOpportunityTrend buckets stored 5-minute OpportunityBuckets into 30m/1h/6h trend points.
func BuildOpportunityTrend(
	buckets []OpportunityBucket,
	kind, modelRef, providerRef, keyRef, triggerCode, rangeLabel string,
	now time.Time,
) (OpportunityTrendResponse, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var interval time.Duration
	switch rangeLabel {
	case "6h":
		interval = 30 * time.Minute
	case "24h":
		interval = time.Hour
	case "7d":
		interval = 6 * time.Hour
	default:
		return OpportunityTrendResponse{}, fmt.Errorf("unsupported range %q (want 6h, 24h, or 7d)", rangeLabel)
	}

	kind = strings.TrimSpace(kind)
	if kind == "all" {
		kind = ""
	}
	modelRef = strings.TrimSpace(modelRef)
	providerRef = strings.TrimSpace(providerRef)
	keyRef = strings.TrimSpace(keyRef)
	triggerCode = strings.TrimSpace(triggerCode)

	type slotAcc struct {
		requests   int64
		attempts   int64
		wastedWait int64
		theoCache  int64
		actual     int64
		cacheGap   int64
		failGap    int64
		sunkUnits  Units
		sumTTFT    int64
		ttftReqs   int64
	}
	bySlot := make(map[int64]*slotAcc)
	var minSlot, maxSlot time.Time

	for _, b := range buckets {
		if isNonOpportunityMetaKind(b.Kind) {
			continue
		}
		if kind != "" && b.Kind != kind {
			continue
		}
		if modelRef != "" && b.ModelRef != modelRef {
			continue
		}
		if providerRef != "" && b.ProviderRef != providerRef {
			continue
		}
		if keyRef != "" && b.KeyRef != keyRef {
			continue
		}
		if triggerCode != "" && b.TriggerCode != triggerCode {
			continue
		}

		slotStart := b.BucketAt.UTC().Truncate(interval)
		if minSlot.IsZero() || slotStart.Before(minSlot) {
			minSlot = slotStart
		}
		if maxSlot.IsZero() || slotStart.After(maxSlot) {
			maxSlot = slotStart
		}
		key := slotStart.Unix()
		acc := bySlot[key]
		if acc == nil {
			acc = &slotAcc{sunkUnits: ZeroUnits}
			bySlot[key] = acc
		}
		acc.requests += maxInt640(b.Requests)
		acc.attempts += maxInt640(b.Attempts)
		acc.wastedWait += maxInt640(b.WastedWaitMs)
		acc.theoCache += maxInt640(b.TheoreticalCacheTokens)
		acc.actual += maxInt640(b.ActualCacheTokens)
		acc.cacheGap += maxInt640(b.CacheGapTokens)
		acc.failGap += maxInt640(b.FailoverGapTokens)
		acc.sunkUnits = AddUnits(acc.sunkUnits, b.SunkCostUnits)
		if b.SumTTFTMs > 0 && b.Requests > 0 {
			acc.sumTTFT += b.SumTTFTMs
			acc.ttftReqs += b.Requests
		}
	}

	points := make([]OpportunityTrendPoint, 0)
	if !minSlot.IsZero() {
		for cursor := minSlot; !cursor.After(maxSlot); cursor = cursor.Add(interval) {
			acc := bySlot[cursor.Unix()]
			pt := OpportunityTrendPoint{
				TS:    cursor,
				EndTS: cursor.Add(interval),
			}
			if acc != nil {
				pt.Requests = acc.requests
				pt.Attempts = acc.attempts
				pt.WastedWaitMs = acc.wastedWait
				pt.HasCacheData = acc.theoCache > 0
				if acc.theoCache > 0 {
					pt.CacheHitRatio = calcOppCacheRatio(acc.actual, acc.theoCache)
				}
				pt.CacheGapTokens = acc.cacheGap
				pt.FailoverGapTokens = acc.failGap
				pt.SunkCostUSD = roundUSD6(UnitsToUSD(string(acc.sunkUnits)))
				if acc.ttftReqs > 0 {
					pt.AvgTTFTMs = acc.sumTTFT / acc.ttftReqs
				}
			}
			points = append(points, pt)
		}
	}

	return OpportunityTrendResponse{
		Supported:       true,
		Kind:            kind,
		Range:           rangeLabel,
		IntervalSeconds: int64(interval.Seconds()),
		ModelRef:        modelRef,
		ProviderRef:     providerRef,
		KeyRef:          keyRef,
		TriggerCode:     triggerCode,
		Points:          points,
	}, nil
}

func opportunityID(kind, model, prov, key, trigger string) string {
	sum := sha256.Sum256([]byte(kind + "|" + model + "|" + prov + "|" + key + "|" + trigger))
	return "opp_" + hex.EncodeToString(sum[:6])
}

func calcOppCacheRatio(actual, theoretical int64) float64 {
	if theoretical <= 0 {
		return 0
	}
	if actual < 0 {
		return 0
	}
	if actual > theoretical {
		actual = theoretical
	}
	return roundRatio4(float64(actual) / float64(theoretical))
}

func formatPeerKeyLabel(providerName, keyName string) string {
	p := strings.TrimSpace(providerName)
	k := strings.TrimSpace(keyName)
	if p == "" {
		return k
	}
	if k == "" || k == p {
		return p
	}
	return p + " · " + k
}

func formatSerialRetryTrigger(code string) string {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "UPSTREAM_RATE_LIMIT", "RATE_LIMIT":
		return "429 串行重排"
	case "PROVIDER_ERROR", "UPSTREAM_5XX":
		return "5xx 故障切换"
	case "TRANSPORT_FAILURE", "NETWORK_ERROR":
		return "连接异常重连"
	case "OVERLOADED":
		return "过载串行切换"
	case "", "OTHER_FAIL":
		return "串行失败切换"
	default:
		return code + " 串行切换"
	}
}

func formatWaitCN(ms int64) string {
	if ms >= 3_600_000 {
		return fmt.Sprintf("%.2f 小时", float64(ms)/3_600_000.0)
	}
	if ms >= 60_000 {
		return fmt.Sprintf("%.1f 分钟", float64(ms)/60_000.0)
	}
	if ms >= 1_000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1_000.0)
	}
	return fmt.Sprintf("%dms", ms)
}

func formatMsCN(ms int64) string {
	if ms >= 1_000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1_000.0)
	}
	return fmt.Sprintf("%dms", ms)
}

func formatTokensCN(n int64) string {
	if n >= 1_000_000_000 {
		return fmt.Sprintf("%.2fB", float64(n)/1e9)
	}
	if n >= 1_000_000 {
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	}
	if n >= 1_000 {
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	}
	return fmt.Sprintf("%d", n)
}

func fallbackLabel(name, ref string) string {
	if s := strings.TrimSpace(name); s != "" {
		return s
	}
	return strings.TrimSpace(ref)
}

func clampScore(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return round1(v)
}

func scoreSeverity(score float64) string {
	switch {
	case score >= 70:
		return "high"
	case score >= 40:
		return "medium"
	default:
		return "low"
	}
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func roundRatio4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func roundUSD6(v float64) float64 {
	return math.Round(v*1_000_000) / 1_000_000
}

func maxInt0(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

func maxInt640(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}
