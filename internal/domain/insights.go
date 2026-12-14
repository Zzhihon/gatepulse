package domain

import (
	"math"
	"strings"
	"time"
)

// SessionSample represents one anonymized anomalous/noteworthy request sample returned
// by pulse_read.sample_sessions_v1 for on-demand sessionId / request_id drilldown.
type SessionSample struct {
	StartedAt        time.Time `json:"started_at"`
	RequestID        string    `json:"request_id"`
	ClientSessionID  string    `json:"client_session_id"`
	ClientID         string    `json:"client_id"`
	ModelRef         string    `json:"model_ref"`
	FinalModel       string    `json:"final_model"`
	ProviderRef      string    `json:"provider_ref"`
	ProviderName     string    `json:"provider_name"`
	Status           string    `json:"status"`
	HTTPStatus       int       `json:"http_status"`
	ErrorCategory    string    `json:"error_category"`
	TTFTMs           int       `json:"ttft_ms"`
	DurationMs       int       `json:"duration_ms"`
	AttemptCount     int       `json:"attempt_count"`
	ReasoningTokens  int64     `json:"reasoning_tokens"`
	CacheHitRatioPPM int       `json:"cache_hit_ratio_ppm"`
	CostCredits      string    `json:"cost_credits"`
	UserRef          string    `json:"user_ref"`
	WastedWaitMs     int       `json:"wasted_wait_ms,omitempty"`
	CacheGapTokens   int64     `json:"cache_gap_tokens,omitempty"`
	SunkCostUSD      float64   `json:"sunk_cost_usd,omitempty"`
	KeyName          string    `json:"key_name,omitempty"`
	AttemptTotal     int       `json:"attempt_total,omitempty"`
}

// P0Insights aggregates the four multi-perspective executive insight cards from
// pulse_read.p0_insights_v1 (fanout tax, cache tearing, silent degradation, VIP impact).
type P0Insights struct {
	FanoutTax         FanoutTaxInsight         `json:"fanout_tax"`
	CacheTearing      CacheTearingInsight      `json:"cache_tearing"`
	SilentDegradation SilentDegradationInsight `json:"silent_degradation"`
	VIPImpact         VIPImpactInsight         `json:"vip_impact"`
}

type FanoutCostLeak struct {
	ProviderRef                  string `json:"provider_ref"`
	ProviderName                 string `json:"provider_name"`
	TotalAttempts                int64  `json:"total_attempts"`
	UndeliveredAttempts          int64  `json:"undelivered_attempts"`
	HedgeLostAttempts            int64  `json:"hedge_lost_attempts"`
	UndeliveredSupplierCostUnits string `json:"undelivered_supplier_cost_units"`
	UndeliveredSupplierCredits   string `json:"undelivered_supplier_credits"`
}

type FanoutTaxInsight struct {
	LLMRequests                  int64            `json:"llm_requests"`
	TotalAttempts                int64            `json:"total_attempts"`
	AmplificationRatio           float64          `json:"amplification_ratio"`
	PrimaryAttempts              int64            `json:"primary_attempts"`
	FailoverAttempts             int64            `json:"failover_attempts"`
	HedgeAttempts                int64            `json:"hedge_attempts"`
	HedgeLostAttempts            int64            `json:"hedge_lost_attempts"`
	RetryAttempts                int64            `json:"retry_attempts"`
	DeliveredRatio               float64          `json:"delivered_ratio"`
	UndeliveredAttempts          int64            `json:"undelivered_attempts"`
	TotalSupplierCostUnits       string           `json:"total_supplier_cost_units"`
	TotalSupplierCredits         string           `json:"total_supplier_credits"`
	UndeliveredSupplierCostUnits string           `json:"undelivered_supplier_cost_units"`
	UndeliveredSupplierCredits   string           `json:"undelivered_supplier_credits"`
	HedgeLostSupplierCostUnits   string           `json:"hedge_lost_supplier_cost_units"`
	HedgeLostSupplierCredits     string           `json:"hedge_lost_supplier_credits"`
	TotalClientCostUnits         string           `json:"total_client_cost_units"`
	TotalClientCredits           string           `json:"total_client_credits"`
	FallbackBillingRatio         float64          `json:"fallback_billing_ratio"`
	TopCostLeaks                 []FanoutCostLeak `json:"top_cost_leaks"`
}

type CacheTearingProvider struct {
	ProviderRef            string  `json:"provider_ref"`
	ProviderName           string  `json:"provider_name"`
	Attempts               int64   `json:"attempts"`
	CacheGapTokens         int64   `json:"cache_gap_tokens"`
	TheoreticalCacheTokens int64   `json:"theoretical_cache_tokens"`
	GapRatio               float64 `json:"gap_ratio"`
	AffinityMatchedRatio   float64 `json:"affinity_matched_ratio"`
}

type CacheTearingInsight struct {
	TheoreticalCacheTokens int64                  `json:"theoretical_cache_tokens"`
	ActualCacheTokens      int64                  `json:"actual_cache_tokens"`
	CacheGapTokens         int64                  `json:"cache_gap_tokens"`
	GapRatio               float64                `json:"gap_ratio"`
	AffinityMatchedRatio   float64                `json:"affinity_matched_ratio"`
	ConvertedRatio         float64                `json:"converted_ratio"`
	AffinityMissGapTokens  int64                  `json:"affinity_miss_gap_tokens"`
	ConvertedGapTokens     int64                  `json:"converted_gap_tokens"`
	CacheWrite5mTokens     int64                  `json:"cache_write_5m_tokens"`
	TopTearingProviders    []CacheTearingProvider `json:"top_tearing_providers"`
}

type ModelRemapEntry struct {
	RequestedModel string `json:"requested_model"`
	FinalModel     string `json:"final_model"`
	Count          int64  `json:"count"`
}

type ClientExperienceEntry struct {
	ClientID         string  `json:"client_id"`
	Requests         int64   `json:"requests"`
	SuccessRatio     float64 `json:"success_ratio"`
	InterruptedRatio float64 `json:"interrupted_ratio"`
	AvgTTFTMs        float64 `json:"avg_ttft_ms"`
}

type ProtocolConversionEntry struct {
	InProtocol   string  `json:"in_protocol"`
	OutProtocol  string  `json:"out_protocol"`
	Requests     int64   `json:"requests"`
	FailureRatio float64 `json:"failure_ratio"`
}

type SilentDegradationInsight struct {
	TotalLLMRequests          int64                     `json:"total_llm_requests"`
	ModelRemapCount           int64                     `json:"model_remap_count"`
	ModelRemapRatio           float64                   `json:"model_remap_ratio"`
	EffortDowngradeCount      int64                     `json:"effort_downgrade_count"`
	EffortDowngradeRatio      float64                   `json:"effort_downgrade_ratio"`
	ReasoningHeavyCount       int64                     `json:"reasoning_heavy_count"`
	ReasoningHeavyRatio       float64                   `json:"reasoning_heavy_ratio"`
	AvgReasoningToOutputRatio float64                   `json:"avg_reasoning_to_output_ratio"`
	AvgTTFBMs                 float64                   `json:"avg_ttfb_ms"`
	AvgPrefillQueueMs         float64                   `json:"avg_prefill_queue_ms"`
	TopRemaps                 []ModelRemapEntry         `json:"top_remaps"`
	TopClients                []ClientExperienceEntry   `json:"top_clients"`
	ProtocolConversions       []ProtocolConversionEntry `json:"protocol_conversions"`
}

type VIPImpactEntry struct {
	Rank                  int     `json:"rank"`
	VIPRef                string  `json:"vip_ref"`
	OrgRef                string  `json:"org_ref"`
	TopClientID           string  `json:"top_client_id"`
	TopModel              string  `json:"top_model"`
	Requests              int64   `json:"requests"`
	Failed                int64   `json:"failed"`
	FailureRatio          float64 `json:"failure_ratio"`
	Interrupted           int64   `json:"interrupted"`
	CostUnits             string  `json:"cost_units"`
	CostCredits           string  `json:"cost_credits"`
	P95TTFTMs             float64 `json:"p95_ttft_ms"`
	LatestFailedSessionID string  `json:"latest_failed_session_id"`
	LatestFailedRequestID string  `json:"latest_failed_request_id"`
}

type VIPImpactInsight struct {
	TotalClientCostUnits string           `json:"total_client_cost_units"`
	TotalClientCredits   string           `json:"total_client_credits"`
	TopVIPCostShare      float64          `json:"top_vip_cost_share"`
	RevenueAtRiskRatio   float64          `json:"revenue_at_risk_ratio"`
	DegradedVIPCount     int              `json:"degraded_vip_count"`
	VIPs                 []VIPImpactEntry `json:"vips"`
}

// FormatUnitsCredits converts a raw base-10 credit-units string (1 credit = 10^10 units)
// into a 2-decimal credit display string. Empty or invalid values safely render as "0.00".
func FormatUnitsCredits(raw string) string {
	u, err := ParseUnits(raw)
	if err != nil {
		return ZeroUnits.FormatCredits(2)
	}
	return u.FormatCredits(2)
}

func normalizeUnitsString(raw string) string {
	u, err := ParseUnits(raw)
	if err != nil {
		return string(ZeroUnits)
	}
	return string(u)
}

func sanitizeFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

// Normalize fills formatted *_credits fields from raw *_cost_units strings, replaces nil
// slices with empty slices, and sanitizes non-finite floats so JSON responses stay clean.
func (ins *P0Insights) Normalize() {
	if ins == nil {
		return
	}

	ft := &ins.FanoutTax
	ft.AmplificationRatio = sanitizeFloat(ft.AmplificationRatio)
	ft.DeliveredRatio = sanitizeFloat(ft.DeliveredRatio)
	ft.FallbackBillingRatio = sanitizeFloat(ft.FallbackBillingRatio)
	ft.TotalSupplierCostUnits = normalizeUnitsString(ft.TotalSupplierCostUnits)
	ft.TotalSupplierCredits = FormatUnitsCredits(ft.TotalSupplierCostUnits)
	ft.UndeliveredSupplierCostUnits = normalizeUnitsString(ft.UndeliveredSupplierCostUnits)
	ft.UndeliveredSupplierCredits = FormatUnitsCredits(ft.UndeliveredSupplierCostUnits)
	ft.HedgeLostSupplierCostUnits = normalizeUnitsString(ft.HedgeLostSupplierCostUnits)
	ft.HedgeLostSupplierCredits = FormatUnitsCredits(ft.HedgeLostSupplierCostUnits)
	ft.TotalClientCostUnits = normalizeUnitsString(ft.TotalClientCostUnits)
	ft.TotalClientCredits = FormatUnitsCredits(ft.TotalClientCostUnits)
	if ft.TopCostLeaks == nil {
		ft.TopCostLeaks = []FanoutCostLeak{}
	}
	for i := range ft.TopCostLeaks {
		ft.TopCostLeaks[i].UndeliveredSupplierCostUnits = normalizeUnitsString(ft.TopCostLeaks[i].UndeliveredSupplierCostUnits)
		ft.TopCostLeaks[i].UndeliveredSupplierCredits = FormatUnitsCredits(ft.TopCostLeaks[i].UndeliveredSupplierCostUnits)
	}

	ct := &ins.CacheTearing
	ct.GapRatio = sanitizeFloat(ct.GapRatio)
	ct.AffinityMatchedRatio = sanitizeFloat(ct.AffinityMatchedRatio)
	ct.ConvertedRatio = sanitizeFloat(ct.ConvertedRatio)
	if ct.TopTearingProviders == nil {
		ct.TopTearingProviders = []CacheTearingProvider{}
	}
	for i := range ct.TopTearingProviders {
		ct.TopTearingProviders[i].GapRatio = sanitizeFloat(ct.TopTearingProviders[i].GapRatio)
		ct.TopTearingProviders[i].AffinityMatchedRatio = sanitizeFloat(ct.TopTearingProviders[i].AffinityMatchedRatio)
	}

	sd := &ins.SilentDegradation
	sd.ModelRemapRatio = sanitizeFloat(sd.ModelRemapRatio)
	sd.EffortDowngradeRatio = sanitizeFloat(sd.EffortDowngradeRatio)
	sd.ReasoningHeavyRatio = sanitizeFloat(sd.ReasoningHeavyRatio)
	sd.AvgReasoningToOutputRatio = sanitizeFloat(sd.AvgReasoningToOutputRatio)
	sd.AvgTTFBMs = sanitizeFloat(sd.AvgTTFBMs)
	sd.AvgPrefillQueueMs = sanitizeFloat(sd.AvgPrefillQueueMs)
	if sd.TopRemaps == nil {
		sd.TopRemaps = []ModelRemapEntry{}
	}
	if sd.TopClients == nil {
		sd.TopClients = []ClientExperienceEntry{}
	}
	for i := range sd.TopClients {
		sd.TopClients[i].SuccessRatio = sanitizeFloat(sd.TopClients[i].SuccessRatio)
		sd.TopClients[i].InterruptedRatio = sanitizeFloat(sd.TopClients[i].InterruptedRatio)
		sd.TopClients[i].AvgTTFTMs = sanitizeFloat(sd.TopClients[i].AvgTTFTMs)
	}
	if sd.ProtocolConversions == nil {
		sd.ProtocolConversions = []ProtocolConversionEntry{}
	}
	for i := range sd.ProtocolConversions {
		sd.ProtocolConversions[i].FailureRatio = sanitizeFloat(sd.ProtocolConversions[i].FailureRatio)
	}

	vp := &ins.VIPImpact
	vp.TopVIPCostShare = sanitizeFloat(vp.TopVIPCostShare)
	vp.RevenueAtRiskRatio = sanitizeFloat(vp.RevenueAtRiskRatio)
	vp.TotalClientCostUnits = normalizeUnitsString(vp.TotalClientCostUnits)
	vp.TotalClientCredits = FormatUnitsCredits(vp.TotalClientCostUnits)
	if vp.VIPs == nil {
		vp.VIPs = []VIPImpactEntry{}
	}
	for i := range vp.VIPs {
		vp.VIPs[i].FailureRatio = sanitizeFloat(vp.VIPs[i].FailureRatio)
		vp.VIPs[i].P95TTFTMs = sanitizeFloat(vp.VIPs[i].P95TTFTMs)
		vp.VIPs[i].CostUnits = normalizeUnitsString(vp.VIPs[i].CostUnits)
		vp.VIPs[i].CostCredits = FormatUnitsCredits(vp.VIPs[i].CostUnits)
		vp.VIPs[i].LatestFailedSessionID = strings.TrimSpace(vp.VIPs[i].LatestFailedSessionID)
		vp.VIPs[i].LatestFailedRequestID = strings.TrimSpace(vp.VIPs[i].LatestFailedRequestID)
	}
}
