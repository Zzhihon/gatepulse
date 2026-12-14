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
)

// OpportunityBucket matches the 23 columns returned by pulse_read.opportunity_5m_v1
// (plus SourceID for multi-source local store scoping).
type OpportunityBucket struct {
	SourceID               string    `json:"source_id,omitempty"`
	BucketAt               time.Time `json:"bucket_at"`
	Kind                   string    `json:"kind"`
	ModelRef               string    `json:"model_ref"`
	ProviderRef            string    `json:"provider_ref"`
	ProviderName           string    `json:"provider_name"`
	KeyRef                 string    `json:"key_ref"`
	KeyName                string    `json:"key_name"`
	TriggerCode            string    `json:"trigger_code"`
	Requests               int64     `json:"requests"`
	Attempts               int64     `json:"attempts"`
	AffectedUsers          int64     `json:"affected_users"`
	FailoverRequests       int64     `json:"failover_requests"`
	SevereTearRequests     int64     `json:"severe_tear_requests"`
	WastedWaitMs           int64     `json:"wasted_wait_ms"`
	MaxWaitMs              int64     `json:"max_wait_ms"`
	SumTTFTMs              int64     `json:"sum_ttft_ms"`
	TheoreticalCacheTokens int64     `json:"theoretical_cache_tokens"`
	ActualCacheTokens      int64     `json:"actual_cache_tokens"`
	CacheGapTokens         int64     `json:"cache_gap_tokens"`
	FailoverGapTokens      int64     `json:"failover_gap_tokens"`
	SunkCostUnits          Units     `json:"sunk_cost_units"`
	PlatformCostUnits      Units     `json:"platform_cost_units"`
	DeliveredCostUnits     Units     `json:"delivered_cost_units"`
}

// OpportunitySummary aggregates the three top-level recoverable-ledger metrics across a window.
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
}

// OpportunityItem represents one scored, actionable efficiency or cache-truth opportunity.
type OpportunityItem struct {
	ID                     string  `json:"id"`
	Kind                   string  `json:"kind"`
	TaxType                string  `json:"tax_type"` // wait | cache | cost
	Severity               string  `json:"severity"` // high | medium | low
	Score                  float64 `json:"score"`    // 0..100
	ModelRef               string  `json:"model_ref"`
	ProviderRef            string  `json:"provider_ref"`
	ProviderName           string  `json:"provider_name"`
	KeyRef                 string  `json:"key_ref"`
	KeyName                string  `json:"key_name"`
	TriggerCode            string  `json:"trigger_code"`
	TriggerLabel           string  `json:"trigger_label"`
	Requests               int64   `json:"requests"`
	Attempts               int64   `json:"attempts"`
	AffectedUsers          int64   `json:"affected_users"`
	FailoverRequests       int64   `json:"failover_requests"`
	SevereTearRequests     int64   `json:"severe_tear_requests"`
	WastedWaitMs           int64   `json:"wasted_wait_ms"`
	AvgWaitMs              int64   `json:"avg_wait_ms"`
	MaxWaitMs              int64   `json:"max_wait_ms"`
	AvgTTFTMs              int64   `json:"avg_ttft_ms"`
	TheoreticalCacheTokens int64   `json:"theoretical_cache_tokens"`
	ActualCacheTokens      int64   `json:"actual_cache_tokens"`
	CacheGapTokens         int64   `json:"cache_gap_tokens"`
	FailoverGapTokens      int64   `json:"failover_gap_tokens"`
	CacheHitRatio          float64 `json:"cache_hit_ratio"`
	ModelBestCacheRatio    float64 `json:"model_best_cache_ratio"`
	ModelBestKeyLabel      string  `json:"model_best_key_label"`
	CacheGapPP             float64 `json:"cache_gap_pp"`
	SunkCostUSD            float64 `json:"sunk_cost_usd"`
	PlatformCostUSD        float64 `json:"platform_cost_usd"`
	Headline               string  `json:"headline"`
	QuantifiedBill         string  `json:"quantified_bill"`
	Prescription           string  `json:"prescription"`
	TradeoffNote           string  `json:"tradeoff_note"`
}

// CacheTruthKeyRow ranks one provider key's measured cache hit ratio against its model's best peer.
type CacheTruthKeyRow struct {
	ProviderRef        string  `json:"provider_ref"`
	ProviderName       string  `json:"provider_name"`
	KeyRef             string  `json:"key_ref"`
	KeyName            string  `json:"key_name"`
	Requests           int64   `json:"requests"`
	CacheHitRatio      float64 `json:"cache_hit_ratio"`
	CacheGapTokens     int64   `json:"cache_gap_tokens"`
	FailoverRequests   int64   `json:"failover_requests"`
	SevereTearRequests int64   `json:"severe_tear_requests"`
	AvgTTFTMs          int64   `json:"avg_ttft_ms"`
	DeltaFromBestPP    float64 `json:"delta_from_best_pp"`
}

// CacheTruthModelRow summarizes per-model peer cache spread across all active keys.
type CacheTruthModelRow struct {
	ModelRef           string             `json:"model_ref"`
	BestCacheHitRatio  float64            `json:"best_cache_hit_ratio"`
	WorstCacheHitRatio float64            `json:"worst_cache_hit_ratio"`
	SpreadPP           float64            `json:"spread_pp"`
	TotalGapTokens     int64              `json:"total_gap_tokens"`
	Keys               []CacheTruthKeyRow `json:"keys"`
}

// OpportunitiesResponse is the payload for GET /api/opportunities.
type OpportunitiesResponse struct {
	Supported           bool                 `json:"supported"`
	Window              string               `json:"window"`
	GeneratedAt         time.Time            `json:"generated_at"`
	BucketCoverageHours float64              `json:"bucket_coverage_hours"`
	Summary             OpportunitySummary   `json:"summary"`
	Items               []OpportunityItem    `json:"items"`
	CacheMatrix         []CacheTruthModelRow `json:"cache_matrix"`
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
	kind                   string
	modelRef               string
	providerRef            string
	providerName           string
	keyRef                 string
	keyName                string
	triggerCode            string
	requests               int64
	attempts               int64
	affectedUsers          int64
	failoverRequests       int64
	severeTearRequests     int64
	wastedWaitMs           int64
	maxWaitMs              int64
	sumTTFTMs              int64
	theoreticalCacheTokens int64
	actualCacheTokens      int64
	cacheGapTokens         int64
	failoverGapTokens      int64
	sunkCostUnits          Units
	platformCostUnits      Units
	deliveredCostUnits     Units
}

type cachePeerBench struct {
	bestRatio float64
	bestLabel string
	hasPeer   bool
}

// BuildOpportunities aggregates 5-minute OpportunityBuckets into a scored executive
// ledger summary, peer-benchmarked cache matrix, and boss-facing Chinese narrative items.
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
		totCacheGap            int64
		totFailoverGap         int64
		totTheoCache           int64
		totActualCache         int64
		totSevereTear          int64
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

		switch b.Kind {
		case OpportunityKindCacheTruth:
			totTheoCache += maxInt640(b.TheoreticalCacheTokens)
			totActualCache += maxInt640(b.ActualCacheTokens)
			totCacheGap += maxInt640(b.CacheGapTokens)
			totFailoverGap += maxInt640(b.FailoverGapTokens)
			totSevereTear += maxInt640(b.SevereTearRequests)
			cacheDeliveredUnits = AddUnits(cacheDeliveredUnits, b.DeliveredCostUnits)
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
	}

	// Build model-best cache peer benchmarks and CacheMatrix from cache_truth groups.
	cacheByModel := make(map[string][]*oppAgg)
	for _, g := range groups {
		if g.kind == OpportunityKindCacheTruth && g.theoreticalCacheTokens > 0 {
			cacheByModel[g.modelRef] = append(cacheByModel[g.modelRef], g)
		}
	}

	peerBench := make(map[string]cachePeerBench, len(cacheByModel))
	cacheMatrix := make([]CacheTruthModelRow, 0, len(cacheByModel))
	lowCacheKeysCount := 0

	for modelRef, list := range cacheByModel {
		best := selectBestCachePeer(list)
		bestRatio := calcOppCacheRatio(best.actualCacheTokens, best.theoreticalCacheTokens)
		bestLabel := formatPeerKeyLabel(fallbackLabel(best.providerName, best.providerRef), fallbackLabel(best.keyName, best.keyRef))
		peerBench[modelRef] = cachePeerBench{
			bestRatio: bestRatio,
			bestLabel: bestLabel,
			hasPeer:   len(list) > 1,
		}

		worstRatio := bestRatio
		var modelTotalGap int64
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
				(len(list) == 1 && ratio < 0.72 && g.cacheGapTokens >= 1_000_000 && g.requests >= 5) {
				lowCacheKeysCount++
			}
			keyRows = append(keyRows, CacheTruthKeyRow{
				ProviderRef:        g.providerRef,
				ProviderName:       fallbackLabel(g.providerName, g.providerRef),
				KeyRef:             g.keyRef,
				KeyName:            fallbackLabel(g.keyName, g.keyRef),
				Requests:           g.requests,
				CacheHitRatio:      ratio,
				CacheGapTokens:     g.cacheGapTokens,
				FailoverRequests:   g.failoverRequests,
				SevereTearRequests: g.severeTearRequests,
				AvgTTFTMs:          avgTTFT,
				DeltaFromBestPP:    deltaPP,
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

	// Build scored OpportunityItems across all groups.
	items := make([]OpportunityItem, 0, len(groups))
	for _, g := range groups {
		item, ok := buildOpportunityItem(g, peerBench[g.modelRef])
		if !ok {
			continue
		}
		if kindFilter != "" && item.Kind != kindFilter {
			continue
		}
		items = append(items, item)
	}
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
		},
		Items:       items,
		CacheMatrix: cacheMatrix,
	}
}

func selectBestCachePeer(list []*oppAgg) *oppAgg {
	var bestQualified *oppAgg
	var bestAny *oppAgg
	better := func(cand, cur *oppAgg) bool {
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
	for _, g := range list {
		if better(g, bestAny) {
			bestAny = g
		}
		if g.requests >= 5 && g.theoreticalCacheTokens >= 100_000 {
			if better(g, bestQualified) {
				bestQualified = g
			}
		}
	}
	if bestQualified != nil {
		return bestQualified
	}
	return bestAny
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
		gapPP := round1(math.Max(0, (bench.bestRatio-ratio)*100.0))

		isPeerLagging := bench.hasPeer && gapPP >= 8.0 && g.cacheGapTokens >= 200_000 && g.requests >= 3
		isSevereTear := g.severeTearRequests >= 2 && g.cacheGapTokens >= 500_000
		isStandaloneLow := !bench.hasPeer && ratio < 0.72 && g.cacheGapTokens >= 1_000_000 && g.requests >= 5
		if !isPeerLagging && !isSevereTear && !isStandaloneLow {
			return OpportunityItem{}, false
		}

		item.TaxType = "cache"
		item.CacheHitRatio = ratio
		item.ModelBestCacheRatio = bench.bestRatio
		item.ModelBestKeyLabel = bench.bestLabel
		item.CacheGapPP = gapPP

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
		item.Score = clampScore(score)
		item.Severity = scoreSeverity(item.Score)

		if isFailoverTearing {
			if gapPP >= 5.0 {
				item.TriggerLabel = fmt.Sprintf("切换失缓 -%.1fpp", gapPP)
			} else {
				item.TriggerLabel = "故障切换失缓"
			}
			item.Headline = fmt.Sprintf("%s @ %s · %s：故障切换引发缓存撕裂（切换失缓占 %.0f%%）", g.modelRef, provName, keyName, failoverGapShare*100)
			if bench.hasPeer && bench.bestLabel != "" {
				item.QuantifiedBill = fmt.Sprintf(
					"窗口内 %d 次长上下文交付中有 %d 次来自切换/重试，实测缓存 %.1f%%（同模型最优 %s 达 %.1f%%），总缺口 %s tokens，其中故障切换直接造成 %s tokens 失缓。",
					g.requests, g.failoverRequests, ratio*100, bench.bestLabel, bench.bestRatio*100,
					formatTokensCN(g.cacheGapTokens), formatTokensCN(g.failoverGapTokens),
				)
				item.Prescription = fmt.Sprintf(
					"先消除主路频繁切流根因（减少超时与 4xx 乒乓），稳定会话粘性后再核验 %s · %s 的真实缓存表现，并与同模型最优通道 %s 对照。",
					provName, keyName, bench.bestLabel,
				)
			} else {
				item.QuantifiedBill = fmt.Sprintf(
					"窗口内 %d 次长上下文交付中有 %d 次来自切换/重试，实测缓存 %.1f%%，总缺口 %s tokens（切换造成 %s tokens 失缓，严重撕裂 %d 次）。",
					g.requests, g.failoverRequests, ratio*100,
					formatTokensCN(g.cacheGapTokens), formatTokensCN(g.failoverGapTokens), g.severeTearRequests,
				)
				item.Prescription = fmt.Sprintf("先消除主路频繁切流根因，稳定会话粘性以保护 %s · %s 的长上下文缓存前缀。", provName, keyName)
			}
			item.TradeoffNote = "减少无效切换可显著保住大上下文前缀缓存，但主路出现真故障时单次等待时间可能拉长，需配合健康探测及时摘除异常通道。"
		} else {
			if bench.hasPeer && gapPP >= 5.0 {
				item.TriggerLabel = fmt.Sprintf("低缓通道 -%.1fpp", gapPP)
				item.Headline = fmt.Sprintf("%s @ %s · %s：该密钥实测缓存显著低于同模型最优通道（%.1f%% vs %.1f%%）", g.modelRef, provName, keyName, ratio*100, bench.bestRatio*100)
				item.QuantifiedBill = fmt.Sprintf(
					"窗口内 %d 次长上下文交付，实测缓存 %.1f%%（同模型最优 %s 达 %.1f%%，落后 %.1fpp），累计未命中缺口 %s tokens（严重撕裂 %d 次，均首字 %s）。",
					g.requests, ratio*100, bench.bestLabel, bench.bestRatio*100, gapPP,
					formatTokensCN(g.cacheGapTokens), g.severeTearRequests, formatMsCN(avgTTFTMs),
				)
				item.Prescription = fmt.Sprintf(
					"核查 %s · %s 上游是否透传 prompt cache 或协议转换是否改写前缀；若属上游渠道原生低缓，建议下调权重并将长上下文流量倾斜至最优通道 %s。",
					provName, keyName, bench.bestLabel,
				)
			} else {
				item.TriggerLabel = fmt.Sprintf("缓存偏低 %.1f%%", ratio*100)
				item.Headline = fmt.Sprintf("%s @ %s · %s：该密钥实测缓存显著低于预期（%.1f%%）", g.modelRef, provName, keyName, ratio*100)
				item.QuantifiedBill = fmt.Sprintf(
					"窗口内 %d 次长上下文交付，实测缓存 %.1f%%，累计未命中缺口 %s tokens（严重撕裂 %d 次，均首字 %s）。",
					g.requests, ratio*100, formatTokensCN(g.cacheGapTokens), g.severeTearRequests, formatMsCN(avgTTFTMs),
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
		if b.Kind == OpportunityKindDeliveredCostAnchor {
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
