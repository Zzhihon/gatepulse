package domain

import (
	"fmt"
	"math"
	"sort"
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

// BuildLocalP0Insights constructs P0Insights 100% locally from stored v2 opportunity_5m buckets
// (client_protocol, vip_5m, hedge_sunk_cost, cache_truth, delivered_cost_anchor, and retry kinds)
// so /api/insights executes with zero live PG queries once opportunity_5m_v2 is active.
// Returns (nil, false) if no v2 buckets (client_protocol or vip_5m) exist in the input.
func BuildLocalP0Insights(buckets []OpportunityBucket, now time.Time, winDur time.Duration) (*P0Insights, bool) {
	if len(buckets) == 0 {
		return nil, false
	}
	var winFrom, winTo time.Time
	if !now.IsZero() && winDur > 0 {
		winFrom = now.UTC().Add(-winDur)
		winTo = now.UTC().Add(5 * time.Minute)
	}

	hasV2 := false
	for _, b := range buckets {
		if !winFrom.IsZero() && !b.BucketAt.IsZero() {
			ts := b.BucketAt.UTC()
			if ts.Before(winFrom) || !ts.Before(winTo) {
				continue
			}
		}
		if b.Kind == OpportunityKindClientProtocol || b.Kind == OpportunityKindVIP5m {
			hasV2 = true
			break
		}
	}
	if !hasV2 {
		return nil, false
	}

	type leakAcc struct {
		providerRef          string
		providerName         string
		totalAttempts        int64
		undeliveredAttempts  int64
		hedgeLostAttempts    int64
		undeliveredCostUnits Units
	}
	leaksByProv := make(map[string]*leakAcc)
	getLeak := func(ref, name string) *leakAcc {
		r := strings.TrimSpace(ref)
		if r == "" || r == "_all" {
			return nil
		}
		acc := leaksByProv[r]
		if acc == nil {
			acc = &leakAcc{
				providerRef:          r,
				providerName:         fallbackLabel(name, r),
				undeliveredCostUnits: ZeroUnits,
			}
			leaksByProv[r] = acc
		} else if (acc.providerName == "" || acc.providerName == r) && strings.TrimSpace(name) != "" {
			acc.providerName = strings.TrimSpace(name)
		}
		return acc
	}

	type tearProvAcc struct {
		providerRef   string
		providerName  string
		attempts      int64
		failoverReqs  int64
		requests      int64
		theoCache     int64
		cacheGap      int64
	}
	tearByProv := make(map[string]*tearProvAcc)

	type clientAcc struct {
		clientID    string
		requests    int64
		failed      int64
		interrupted int64
		sumTTFTMs   int64
	}
	clientsByID := make(map[string]*clientAcc)

	type convKey struct{ inP, outP string }
	type convAcc struct {
		inProto  string
		outProto string
		requests int64
		failed   int64
	}
	convsByPair := make(map[convKey]*convAcc)

	type vipKey struct{ userHash, orgHash string }
	type vipAcc struct {
		userHash      string
		orgHash       string
		clientCounts  map[string]int64
		modelCounts   map[string]int64
		requests      int64
		failed        int64
		interrupted   int64
		slow30s       int64
		sumTTFTMs     int64
		maxTTFTMs     int64
		bucketAvgTTFT []float64
		costUnits     Units
		latestFailAt  time.Time
		latestSessID  string
		latestReqID   string
	}
	vipsByKey := make(map[vipKey]*vipAcc)

	var (
		clientProtoReqs       int64
		clientProtoTTFBMs     int64
		clientProtoPrefillMs  int64
		clientProtoUserUnits  = ZeroUnits
		convertedReqs         int64
		convertedGapTokens    int64

		anchorReqs            int64
		anchorAttempts        int64
		anchorFailoverReqs    int64
		anchorDeliveredUnits  = ZeroUnits
		anchorUserPaidUnits   = ZeroUnits

		retryFailAttempts     int64
		retrySunkUnits        = ZeroUnits
		hedgeLostAttempts     int64
		hedgeLostSunkUnits    = ZeroUnits

		totCacheTheo          int64
		totCacheActual        int64
		totCacheGap           int64
		totCacheFailoverGap   int64
		totCacheReqs          int64
		totCacheFailoverReqs  int64
		cacheDeliveredUnits   = ZeroUnits
	)

	for _, b := range buckets {
		if !winFrom.IsZero() && !b.BucketAt.IsZero() {
			ts := b.BucketAt.UTC()
			if ts.Before(winFrom) || !ts.Before(winTo) {
				continue
			}
		}

		switch b.Kind {
		case OpportunityKindDeliveredCostAnchor:
			anchorReqs += maxInt640(b.Requests)
			anchorAttempts += maxInt640(b.Attempts)
			anchorFailoverReqs += maxInt640(b.FailoverRequests)
			anchorDeliveredUnits = AddUnits(anchorDeliveredUnits, b.DeliveredCostUnits)
			anchorUserPaidUnits = AddUnits(anchorUserPaidUnits, b.UserPaidCostUnits)

		case OpportunityKindClientProtocol:
			reqs := maxInt640(b.Requests)
			failed := maxInt640(b.Attempts)
			intr := maxInt640(b.FailoverRequests)
			clientProtoReqs += reqs
			clientProtoTTFBMs += maxInt640(b.WastedWaitMs)
			clientProtoPrefillMs += maxInt640(b.MaxWaitMs)
			clientProtoUserUnits = AddUnits(clientProtoUserUnits, b.UserPaidCostUnits)

			cid := strings.TrimSpace(b.ModelRef)
			if cid == "" {
				cid = "unknown"
			}
			ca := clientsByID[cid]
			if ca == nil {
				ca = &clientAcc{clientID: cid}
				clientsByID[cid] = ca
			}
			ca.requests += reqs
			ca.failed += failed
			ca.interrupted += intr
			ca.sumTTFTMs += maxInt640(b.SumTTFTMs)

			inP, outP := splitArrowPair(b.ProviderRef, "->")
			convFlag := strings.EqualFold(strings.TrimSpace(b.KeyRef), "converted") || (strings.TrimSpace(b.KeyRef) == "" && inP != "" && outP != "" && inP != outP)
			if convFlag {
				convertedReqs += reqs
				convertedGapTokens += maxInt640(b.CacheGapTokens)
				if inP != "" && outP != "" {
					ck := convKey{inP: inP, outP: outP}
					cv := convsByPair[ck]
					if cv == nil {
						cv = &convAcc{inProto: inP, outProto: outP}
						convsByPair[ck] = cv
					}
					cv.requests += reqs
					cv.failed += failed
				}
			}

		case OpportunityKindCacheTruth:
			reqs := maxInt640(b.Requests)
			atts := maxInt640(b.Attempts)
			if atts == 0 {
				atts = reqs
			}
			totCacheTheo += maxInt640(b.TheoreticalCacheTokens)
			totCacheActual += maxInt640(b.ActualCacheTokens)
			totCacheGap += maxInt640(b.CacheGapTokens)
			totCacheFailoverGap += maxInt640(b.FailoverGapTokens)
			totCacheReqs += reqs
			totCacheFailoverReqs += maxInt640(b.FailoverRequests)
			cacheDeliveredUnits = AddUnits(cacheDeliveredUnits, b.DeliveredCostUnits)

			if acc := getLeak(b.ProviderRef, b.ProviderName); acc != nil {
				acc.totalAttempts += atts
			}
			pref := strings.TrimSpace(b.ProviderRef)
			if pref != "" && pref != "_all" {
				tp := tearByProv[pref]
				if tp == nil {
					tp = &tearProvAcc{
						providerRef:  pref,
						providerName: fallbackLabel(b.ProviderName, pref),
					}
					tearByProv[pref] = tp
				} else if (tp.providerName == "" || tp.providerName == pref) && strings.TrimSpace(b.ProviderName) != "" {
					tp.providerName = strings.TrimSpace(b.ProviderName)
				}
				tp.attempts += atts
				tp.requests += reqs
				tp.failoverReqs += maxInt640(b.FailoverRequests)
				tp.theoCache += maxInt640(b.TheoreticalCacheTokens)
				tp.cacheGap += maxInt640(b.CacheGapTokens)
			}

		case OpportunityKindTimeoutSwitch, OpportunityKindRejectedPingpong, OpportunityKindSerialRetryWait, OpportunityKindMidstreamRetry:
			atts := maxInt640(b.Attempts)
			if atts == 0 {
				atts = maxInt640(b.Requests)
			}
			retryFailAttempts += atts
			retrySunkUnits = AddUnits(retrySunkUnits, b.SunkCostUnits)
			if acc := getLeak(b.ProviderRef, b.ProviderName); acc != nil {
				acc.totalAttempts += atts
				acc.undeliveredAttempts += atts
				acc.undeliveredCostUnits = AddUnits(acc.undeliveredCostUnits, b.SunkCostUnits)
			}

		case OpportunityKindHedgeSunkCost:
			atts := maxInt640(b.Attempts)
			if atts == 0 {
				atts = maxInt640(b.Requests)
			}
			hedgeLostAttempts += atts
			hedgeLostSunkUnits = AddUnits(hedgeLostSunkUnits, b.SunkCostUnits)
			if acc := getLeak(b.ProviderRef, b.ProviderName); acc != nil {
				acc.totalAttempts += atts
				acc.undeliveredAttempts += atts
				acc.hedgeLostAttempts += atts
				acc.undeliveredCostUnits = AddUnits(acc.undeliveredCostUnits, b.SunkCostUnits)
			}

		case OpportunityKindVIP5m:
			uh := strings.TrimSpace(b.ModelRef)
			oh := strings.TrimSpace(b.ProviderRef)
			if uh == "" {
				continue
			}
			vk := vipKey{userHash: uh, orgHash: oh}
			va := vipsByKey[vk]
			if va == nil {
				va = &vipAcc{
					userHash:     uh,
					orgHash:      oh,
					clientCounts: make(map[string]int64),
					modelCounts:  make(map[string]int64),
					costUnits:    ZeroUnits,
				}
				vipsByKey[vk] = va
			}
			reqs := maxInt640(b.Requests)
			va.requests += reqs
			va.failed += maxInt640(b.Attempts)
			va.interrupted += maxInt640(b.FailoverRequests)
			va.slow30s += maxInt640(b.SevereTearRequests)
			va.sumTTFTMs += maxInt640(b.SumTTFTMs)
			if b.MaxWaitMs > va.maxTTFTMs {
				va.maxTTFTMs = b.MaxWaitMs
			}
			if reqs > 0 && b.SumTTFTMs > 0 {
				va.bucketAvgTTFT = append(va.bucketAvgTTFT, float64(b.SumTTFTMs)/float64(reqs))
			}
			va.costUnits = AddUnits(va.costUnits, b.UserPaidCostUnits)
			if cid := strings.TrimSpace(b.ProviderName); cid != "" {
				w := reqs
				if w < 1 {
					w = 1
				}
				va.clientCounts[cid] += w
			}
			if mod := strings.TrimSpace(b.KeyRef); mod != "" {
				w := reqs
				if w < 1 {
					w = 1
				}
				va.modelCounts[mod] += w
			}
			reqID := strings.TrimSpace(b.TriggerCode)
			sessID := strings.TrimSpace(b.KeyName)
			if reqID != "" || sessID != "" {
				bTS := b.BucketAt.UTC()
				if va.latestReqID == "" || bTS.After(va.latestFailAt) || (bTS.Equal(va.latestFailAt) && va.latestSessID == "" && sessID != "") {
					va.latestFailAt = bTS
					va.latestReqID = reqID
					va.latestSessID = sessID
				}
			}
		}
	}

	// 1. Assemble FanoutTax
	llmReqs := clientProtoReqs
	if llmReqs == 0 {
		llmReqs = anchorReqs
	}
	undeliveredAttempts := retryFailAttempts + hedgeLostAttempts
	totalAttempts := llmReqs + undeliveredAttempts
	if anchorAttempts+hedgeLostAttempts > totalAttempts {
		totalAttempts = anchorAttempts + hedgeLostAttempts
	}
	failoverAttempts := anchorFailoverReqs
	if failoverAttempts == 0 {
		failoverAttempts = retryFailAttempts
	}
	ampRatio := 0.0
	if llmReqs > 0 {
		ampRatio = round2(float64(totalAttempts) / float64(llmReqs))
	}
	deliveredRatio := 0.0
	if totalAttempts > 0 {
		deliveredRatio = roundRatio4(math.Min(1.0, float64(llmReqs)/float64(totalAttempts)))
	}
	fallbackBillingRatio := 0.0
	if llmReqs > 0 {
		fallbackBillingRatio = roundRatio4(math.Min(1.0, float64(failoverAttempts)/float64(llmReqs)))
	}

	deliveredSupUnits := anchorDeliveredUnits
	if CompareUnits(deliveredSupUnits, ZeroUnits) <= 0 {
		deliveredSupUnits = cacheDeliveredUnits
	}
	undeliveredSupUnits := AddUnits(retrySunkUnits, hedgeLostSunkUnits)
	totalSupUnits := AddUnits(deliveredSupUnits, undeliveredSupUnits)

	totalClientUnits := clientProtoUserUnits
	if CompareUnits(anchorUserPaidUnits, totalClientUnits) > 0 {
		totalClientUnits = anchorUserPaidUnits
	}

	leaks := make([]FanoutCostLeak, 0, len(leaksByProv))
	for _, acc := range leaksByProv {
		if acc.undeliveredAttempts <= 0 && CompareUnits(acc.undeliveredCostUnits, ZeroUnits) <= 0 {
			continue
		}
		leaks = append(leaks, FanoutCostLeak{
			ProviderRef:                  acc.providerRef,
			ProviderName:                 acc.providerName,
			TotalAttempts:                acc.totalAttempts,
			UndeliveredAttempts:          acc.undeliveredAttempts,
			HedgeLostAttempts:            acc.hedgeLostAttempts,
			UndeliveredSupplierCostUnits: string(acc.undeliveredCostUnits),
		})
	}
	sort.Slice(leaks, func(i, j int) bool {
		ui, _ := ParseUnits(leaks[i].UndeliveredSupplierCostUnits)
		uj, _ := ParseUnits(leaks[j].UndeliveredSupplierCostUnits)
		if cmp := CompareUnits(ui, uj); cmp != 0 {
			return cmp > 0
		}
		if leaks[i].UndeliveredAttempts != leaks[j].UndeliveredAttempts {
			return leaks[i].UndeliveredAttempts > leaks[j].UndeliveredAttempts
		}
		return leaks[i].ProviderRef < leaks[j].ProviderRef
	})
	if len(leaks) > 5 {
		leaks = leaks[:5]
	}

	// 2. Assemble CacheTearing
	cacheGapRatio := 0.0
	if totCacheTheo > 0 {
		cacheGapRatio = roundRatio4(math.Min(1.0, float64(totCacheGap)/float64(totCacheTheo)))
	}
	affinityMatchedRatio := 0.0
	if totCacheReqs > 0 {
		affinityMatchedRatio = roundRatio4(math.Max(0, 1.0-float64(totCacheFailoverReqs)/float64(totCacheReqs)))
	}
	convertedRatio := 0.0
	if clientProtoReqs > 0 {
		convertedRatio = roundRatio4(math.Min(1.0, float64(convertedReqs)/float64(clientProtoReqs)))
	}
	tearProvs := make([]CacheTearingProvider, 0, len(tearByProv))
	for _, tp := range tearByProv {
		if tp.cacheGap <= 0 && tp.theoCache <= 0 {
			continue
		}
		gr := 0.0
		if tp.theoCache > 0 {
			gr = roundRatio4(math.Min(1.0, float64(tp.cacheGap)/float64(tp.theoCache)))
		}
		aff := 0.0
		if tp.requests > 0 {
			aff = roundRatio4(math.Max(0, 1.0-float64(tp.failoverReqs)/float64(tp.requests)))
		}
		tearProvs = append(tearProvs, CacheTearingProvider{
			ProviderRef:            tp.providerRef,
			ProviderName:           tp.providerName,
			Attempts:               tp.attempts,
			CacheGapTokens:         tp.cacheGap,
			TheoreticalCacheTokens: tp.theoCache,
			GapRatio:               gr,
			AffinityMatchedRatio:   aff,
		})
	}
	sort.Slice(tearProvs, func(i, j int) bool {
		if tearProvs[i].CacheGapTokens != tearProvs[j].CacheGapTokens {
			return tearProvs[i].CacheGapTokens > tearProvs[j].CacheGapTokens
		}
		return tearProvs[i].ProviderRef < tearProvs[j].ProviderRef
	})
	if len(tearProvs) > 5 {
		tearProvs = tearProvs[:5]
	}

	// 3. Assemble SilentDegradation
	avgTTFBMs := 0.0
	avgPrefillMs := 0.0
	if clientProtoReqs > 0 {
		avgTTFBMs = round1(float64(clientProtoTTFBMs) / float64(clientProtoReqs))
		avgPrefillMs = round1(float64(clientProtoPrefillMs) / float64(clientProtoReqs))
	}
	topClients := make([]ClientExperienceEntry, 0, len(clientsByID))
	for _, ca := range clientsByID {
		if ca.requests <= 0 {
			continue
		}
		succ := ca.requests - ca.failed
		if succ < 0 {
			succ = 0
		}
		topClients = append(topClients, ClientExperienceEntry{
			ClientID:         ca.clientID,
			Requests:         ca.requests,
			SuccessRatio:     roundRatio4(float64(succ) / float64(ca.requests)),
			InterruptedRatio: roundRatio4(math.Min(1.0, float64(ca.interrupted)/float64(ca.requests))),
			AvgTTFTMs:        round1(float64(ca.sumTTFTMs) / float64(ca.requests)),
		})
	}
	sort.Slice(topClients, func(i, j int) bool {
		if topClients[i].Requests != topClients[j].Requests {
			return topClients[i].Requests > topClients[j].Requests
		}
		return topClients[i].ClientID < topClients[j].ClientID
	})
	if len(topClients) > 6 {
		topClients = topClients[:6]
	}

	protoConvs := make([]ProtocolConversionEntry, 0, len(convsByPair))
	for _, cv := range convsByPair {
		if cv.requests <= 0 {
			continue
		}
		protoConvs = append(protoConvs, ProtocolConversionEntry{
			InProtocol:   cv.inProto,
			OutProtocol:  cv.outProto,
			Requests:     cv.requests,
			FailureRatio: roundRatio4(math.Min(1.0, float64(cv.failed)/float64(cv.requests))),
		})
	}
	sort.Slice(protoConvs, func(i, j int) bool {
		if protoConvs[i].Requests != protoConvs[j].Requests {
			return protoConvs[i].Requests > protoConvs[j].Requests
		}
		if protoConvs[i].InProtocol != protoConvs[j].InProtocol {
			return protoConvs[i].InProtocol < protoConvs[j].InProtocol
		}
		return protoConvs[i].OutProtocol < protoConvs[j].OutProtocol
	})
	if len(protoConvs) > 5 {
		protoConvs = protoConvs[:5]
	}

	// 4. Assemble VIPImpact with improved VIP degradation gate:
	//    failure_ratio >= 0.05 || interrupted >= 2 || slow_30s_ratio >= 0.20
	vipList := make([]*vipAcc, 0, len(vipsByKey))
	allVIPCostUnits := ZeroUnits
	for _, va := range vipsByKey {
		allVIPCostUnits = AddUnits(allVIPCostUnits, va.costUnits)
		vipList = append(vipList, va)
	}
	if CompareUnits(allVIPCostUnits, totalClientUnits) > 0 {
		totalClientUnits = allVIPCostUnits
	}
	sort.Slice(vipList, func(i, j int) bool {
		if cmp := CompareUnits(vipList[i].costUnits, vipList[j].costUnits); cmp != 0 {
			return cmp > 0
		}
		if vipList[i].requests != vipList[j].requests {
			return vipList[i].requests > vipList[j].requests
		}
		return vipList[i].userHash < vipList[j].userHash
	})
	if len(vipList) > 12 {
		vipList = vipList[:12]
	}

	topVIPCostUnits := ZeroUnits
	degradedVIPCostUnits := ZeroUnits
	degradedVIPCount := 0
	vipEntries := make([]VIPImpactEntry, 0, len(vipList))

	for idx, va := range vipList {
		rank := idx + 1
		failRatio := 0.0
		slow30sRatio := 0.0
		p95TTFT := 0.0
		if va.requests > 0 {
			failRatio = roundRatio4(math.Min(1.0, float64(va.failed)/float64(va.requests)))
			slow30sRatio = float64(va.slow30s) / float64(va.requests)
			avgTTFT := float64(va.sumTTFTMs) / float64(va.requests)
			p95TTFT = avgTTFT
			if len(va.bucketAvgTTFT) >= 2 {
				sort.Float64s(va.bucketAvgTTFT)
				pIdx := int(math.Ceil(0.95*float64(len(va.bucketAvgTTFT)))) - 1
				if pIdx < 0 {
					pIdx = 0
				}
				if pIdx >= len(va.bucketAvgTTFT) {
					pIdx = len(va.bucketAvgTTFT) - 1
				}
				if va.bucketAvgTTFT[pIdx] > p95TTFT {
					p95TTFT = va.bucketAvgTTFT[pIdx]
				}
			}
			p95TTFT = round1(p95TTFT)
		}

		isDegraded := failRatio >= 0.05 || va.interrupted >= 2 || slow30sRatio >= 0.20
		topVIPCostUnits = AddUnits(topVIPCostUnits, va.costUnits)
		if isDegraded {
			degradedVIPCount++
			degradedVIPCostUnits = AddUnits(degradedVIPCostUnits, va.costUnits)
		}

		vipEntries = append(vipEntries, VIPImpactEntry{
			Rank:                  rank,
			VIPRef:                fmt.Sprintf("VIP-%02d", rank),
			OrgRef:                va.orgHash,
			TopClientID:           dominantCountKey(va.clientCounts),
			TopModel:              dominantCountKey(va.modelCounts),
			Requests:              va.requests,
			Failed:                va.failed,
			FailureRatio:          failRatio,
			Interrupted:           va.interrupted,
			CostUnits:             string(va.costUnits),
			P95TTFTMs:             p95TTFT,
			LatestFailedSessionID: va.latestSessID,
			LatestFailedRequestID: va.latestReqID,
		})
	}

	topVIPShare := roundRatio4(math.Min(1.0, RatioUnits(topVIPCostUnits, totalClientUnits)))
	revAtRisk := roundRatio4(math.Min(1.0, RatioUnits(degradedVIPCostUnits, totalClientUnits)))

	ins := &P0Insights{
		FanoutTax: FanoutTaxInsight{
			LLMRequests:                  llmReqs,
			TotalAttempts:                totalAttempts,
			AmplificationRatio:           ampRatio,
			PrimaryAttempts:              llmReqs,
			FailoverAttempts:             failoverAttempts,
			HedgeAttempts:                hedgeLostAttempts,
			HedgeLostAttempts:            hedgeLostAttempts,
			RetryAttempts:                retryFailAttempts,
			DeliveredRatio:               deliveredRatio,
			UndeliveredAttempts:          undeliveredAttempts,
			TotalSupplierCostUnits:       string(totalSupUnits),
			UndeliveredSupplierCostUnits: string(undeliveredSupUnits),
			HedgeLostSupplierCostUnits:   string(hedgeLostSunkUnits),
			TotalClientCostUnits:         string(totalClientUnits),
			FallbackBillingRatio:         fallbackBillingRatio,
			TopCostLeaks:                 leaks,
		},
		CacheTearing: CacheTearingInsight{
			TheoreticalCacheTokens: totCacheTheo,
			ActualCacheTokens:      totCacheActual,
			CacheGapTokens:         totCacheGap,
			GapRatio:               cacheGapRatio,
			AffinityMatchedRatio:   affinityMatchedRatio,
			ConvertedRatio:         convertedRatio,
			AffinityMissGapTokens:  totCacheFailoverGap,
			ConvertedGapTokens:     convertedGapTokens,
			TopTearingProviders:    tearProvs,
		},
		SilentDegradation: SilentDegradationInsight{
			TotalLLMRequests:    clientProtoReqs,
			AvgTTFBMs:           avgTTFBMs,
			AvgPrefillQueueMs:   avgPrefillMs,
			TopRemaps:           []ModelRemapEntry{},
			TopClients:          topClients,
			ProtocolConversions: protoConvs,
		},
		VIPImpact: VIPImpactInsight{
			TotalClientCostUnits: string(totalClientUnits),
			TopVIPCostShare:      topVIPShare,
			RevenueAtRiskRatio:   revAtRisk,
			DegradedVIPCount:     degradedVIPCount,
			VIPs:                 vipEntries,
		},
	}
	ins.Normalize()
	return ins, true
}

func dominantCountKey(m map[string]int64) string {
	var bestKey string
	var bestVal int64
	for k, v := range m {
		if v > bestVal || (v == bestVal && (bestKey == "" || k < bestKey)) {
			bestKey = k
			bestVal = v
		}
	}
	return bestKey
}
