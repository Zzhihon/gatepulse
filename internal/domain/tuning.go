package domain

import (
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	TuningScopeKeyModel      = "key_model"
	TuningScopeProviderModel = "provider_model"
	TuningScopeProvider      = "provider"
	TuningScopeModel         = "model"
	TuningScopeGlobal        = "global"
)

const (
	TuningVerdictImproved   = "improved"
	TuningVerdictRegressed  = "regressed"
	TuningVerdictNeutral    = "neutral"
	TuningVerdictCollecting = "collecting"
)

// TuningCheckpoint records an operator tuning action anchored to an AppliedAt timestamp
// so GatePulse can automatically compare before/after opportunity metrics across 24h / 7d.
type TuningCheckpoint struct {
	ID              string    `json:"id"`
	SourceID        string    `json:"source_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	AppliedAt       time.Time `json:"applied_at"`
	Actor           string    `json:"actor"`
	ScopeKind       string    `json:"scope_kind"` // key_model | provider_model | provider | model | global
	OpportunityKind string    `json:"opportunity_kind"`
	ModelRef        string    `json:"model_ref"`
	ProviderRef     string    `json:"provider_ref"`
	ProviderName    string    `json:"provider_name"`
	KeyRef          string    `json:"key_ref"`
	KeyName         string    `json:"key_name"`
	TriggerCode     string    `json:"trigger_code"`
	ActionLabel     string    `json:"action_label"`
	Note            string    `json:"note"`
}

// TuningMetricSnapshot summarizes hourly-normalized efficiency metrics for either the
// pre-tuning baseline window or the post-tuning observation window.
type TuningMetricSnapshot struct {
	RequestsPerHr       float64 `json:"requests_per_hr"`
	WastedWaitMsPerHr   float64 `json:"wasted_wait_ms_per_hr"`
	CacheHitRatio       float64 `json:"cache_hit_ratio"`
	HasCacheData        bool    `json:"has_cache_data"`
	CacheGapTokensPerHr float64 `json:"cache_gap_tokens_per_hr"`
	SunkCostUSDPerHr    float64 `json:"sunk_cost_usd_per_hr"`
	SubsidyUSDPerHr     float64 `json:"subsidy_usd_per_hr"`
}

// TuningImpactComparison captures the before/after delta and verdict for one TuningCheckpoint.
type TuningImpactComparison struct {
	Verdict      string               `json:"verdict"` // improved | regressed | neutral | collecting
	BeforeHours  float64              `json:"before_hours"`
	AfterHours   float64              `json:"after_hours"`
	Before       TuningMetricSnapshot `json:"before"`
	After        TuningMetricSnapshot `json:"after"`
	WaitDeltaPct float64              `json:"wait_delta_pct"`
	CacheDeltaPP float64              `json:"cache_delta_pp"`
	CostDeltaPct float64              `json:"cost_delta_pct"`
	SummaryText  string               `json:"summary_text"`
}

// TuningCheckpointView combines a stored TuningCheckpoint with its live computed Impact.
type TuningCheckpointView struct {
	ID              string                 `json:"id"`
	CreatedAt       time.Time              `json:"created_at"`
	AppliedAt       time.Time              `json:"applied_at"`
	Actor           string                 `json:"actor"`
	ScopeKind       string                 `json:"scope_kind"`
	OpportunityKind string                 `json:"opportunity_kind"`
	ModelRef        string                 `json:"model_ref"`
	ProviderRef     string                 `json:"provider_ref"`
	ProviderName    string                 `json:"provider_name"`
	KeyRef          string                 `json:"key_ref"`
	KeyName         string                 `json:"key_name"`
	TriggerCode     string                 `json:"trigger_code"`
	ActionLabel     string                 `json:"action_label"`
	Note            string                 `json:"note"`
	Impact          TuningImpactComparison `json:"impact"`
}

// TuningListResponse is the payload for GET /api/tuning?window=24h|7d.
type TuningListResponse struct {
	Window string                 `json:"window"`
	Items  []TuningCheckpointView `json:"items"`
}

// IsValidTuningScopeKind validates supported tuning checkpoint scope kinds.
func IsValidTuningScopeKind(scope string) bool {
	switch strings.TrimSpace(scope) {
	case TuningScopeKeyModel, TuningScopeProviderModel, TuningScopeProvider, TuningScopeModel, TuningScopeGlobal:
		return true
	default:
		return false
	}
}

// ToView converts a TuningCheckpoint and evaluated impact into an API view object.
func (cp TuningCheckpoint) ToView(impact TuningImpactComparison) TuningCheckpointView {
	return TuningCheckpointView{
		ID:              cp.ID,
		CreatedAt:       cp.CreatedAt.UTC(),
		AppliedAt:       cp.AppliedAt.UTC(),
		Actor:           cp.Actor,
		ScopeKind:       cp.ScopeKind,
		OpportunityKind: cp.OpportunityKind,
		ModelRef:        cp.ModelRef,
		ProviderRef:     cp.ProviderRef,
		ProviderName:    fallbackLabel(cp.ProviderName, cp.ProviderRef),
		KeyRef:          cp.KeyRef,
		KeyName:         fallbackLabel(cp.KeyName, cp.KeyRef),
		TriggerCode:     cp.TriggerCode,
		ActionLabel:     cp.ActionLabel,
		Note:            cp.Note,
		Impact:          impact,
	}
}

type tuningAggTotals struct {
	matchedBuckets int
	requests       int64
	attempts       int64
	wastedWaitMs   int64
	theoCache      int64
	actualCache    int64
	cacheGap       int64
	sunkUnits      Units
	subsidyUnits   Units
}

func matchesTuningCheckpoint(cp TuningCheckpoint, b OpportunityBucket) bool {
	if isNonOpportunityMetaKind(b.Kind) {
		return false
	}
	oppKind := strings.TrimSpace(cp.OpportunityKind)
	if oppKind != "" && oppKind != "all" && b.Kind != oppKind {
		return false
	}

	modelRef := strings.TrimSpace(cp.ModelRef)
	provRef := strings.TrimSpace(cp.ProviderRef)
	keyRef := strings.TrimSpace(cp.KeyRef)

	switch strings.TrimSpace(cp.ScopeKind) {
	case TuningScopeKeyModel:
		if modelRef != "" && b.ModelRef != modelRef {
			return false
		}
		if provRef != "" && b.ProviderRef != provRef {
			return false
		}
		if keyRef != "" && b.KeyRef != keyRef {
			return false
		}
	case TuningScopeProviderModel:
		if modelRef != "" && b.ModelRef != modelRef {
			return false
		}
		if provRef != "" && b.ProviderRef != provRef {
			return false
		}
	case TuningScopeProvider:
		if provRef != "" && b.ProviderRef != provRef {
			return false
		}
	case TuningScopeModel:
		if modelRef != "" && b.ModelRef != modelRef {
			return false
		}
	case TuningScopeGlobal, "":
		// Global scope matches all opportunity buckets (optionally narrowed by opportunity_kind).
	default:
		return false
	}

	trig := strings.TrimSpace(cp.TriggerCode)
	if trig != "" && trig != "CACHE_AUDIT" && oppKind != OpportunityKindCacheTruth && b.TriggerCode != trig {
		return false
	}
	return true
}

func aggregateTuningBuckets(cp TuningCheckpoint, buckets []OpportunityBucket, hours float64) (TuningMetricSnapshot, tuningAggTotals) {
	tot := tuningAggTotals{
		sunkUnits:    ZeroUnits,
		subsidyUnits: ZeroUnits,
	}
	for _, b := range buckets {
		if !matchesTuningCheckpoint(cp, b) {
			continue
		}
		tot.matchedBuckets++
		tot.requests += maxInt640(b.Requests)
		tot.attempts += maxInt640(b.Attempts)
		if b.Kind != OpportunityKindCacheTruth {
			tot.wastedWaitMs += maxInt640(b.WastedWaitMs)
		}
		if b.Kind == OpportunityKindCacheTruth {
			tot.theoCache += maxInt640(b.TheoreticalCacheTokens)
			tot.actualCache += maxInt640(b.ActualCacheTokens)
			tot.cacheGap += maxInt640(b.CacheGapTokens)
			tot.subsidyUnits = AddUnits(tot.subsidyUnits, b.PlatformCostUnits)
		}
		if b.Kind == OpportunityKindHedgeSunkCost {
			tot.sunkUnits = AddUnits(tot.sunkUnits, b.SunkCostUnits)
		}
	}

	snap := TuningMetricSnapshot{
		HasCacheData: tot.theoCache > 0,
	}
	if tot.theoCache > 0 {
		snap.CacheHitRatio = calcOppCacheRatio(tot.actualCache, tot.theoCache)
	}
	if hours > 0 {
		snap.RequestsPerHr = round2(float64(tot.requests) / hours)
		snap.WastedWaitMsPerHr = round1(float64(tot.wastedWaitMs) / hours)
		snap.CacheGapTokensPerHr = round1(float64(tot.cacheGap) / hours)
		snap.SunkCostUSDPerHr = roundUSD6(UnitsToUSD(string(tot.sunkUnits)) / hours)
		snap.SubsidyUSDPerHr = roundUSD6(UnitsToUSD(string(tot.subsidyUnits)) / hours)
	}
	return snap, tot
}

func pctDelta(before, after float64) float64 {
	if before > 0 {
		return round1(((after - before) / before) * 100.0)
	}
	if after > 0 {
		return 100.0
	}
	return 0
}

// EvaluateTuningImpact compares hourly-normalized before and after metrics around a
// TuningCheckpoint, emitting a clear verdict and Chinese summary narrative.
func EvaluateTuningImpact(
	cp TuningCheckpoint,
	beforeBuckets, afterBuckets []OpportunityBucket,
	beforeHours, afterHours float64,
) TuningImpactComparison {
	if beforeHours < 0 || math.IsNaN(beforeHours) || math.IsInf(beforeHours, 0) {
		beforeHours = 0
	}
	if afterHours < 0 || math.IsNaN(afterHours) || math.IsInf(afterHours, 0) {
		afterHours = 0
	}

	beforeSnap, beforeTot := aggregateTuningBuckets(cp, beforeBuckets, beforeHours)
	afterSnap, afterTot := aggregateTuningBuckets(cp, afterBuckets, afterHours)

	waitDeltaPct := pctDelta(beforeSnap.WastedWaitMsPerHr, afterSnap.WastedWaitMsPerHr)
	cacheDeltaPP := 0.0
	if beforeSnap.HasCacheData && afterSnap.HasCacheData {
		cacheDeltaPP = round1((afterSnap.CacheHitRatio - beforeSnap.CacheHitRatio) * 100.0)
	}
	beforeCostPerHr := beforeSnap.SunkCostUSDPerHr + beforeSnap.SubsidyUSDPerHr
	afterCostPerHr := afterSnap.SunkCostUSDPerHr + afterSnap.SubsidyUSDPerHr
	costDeltaPct := pctDelta(beforeCostPerHr, afterCostPerHr)

	res := TuningImpactComparison{
		Verdict:      TuningVerdictCollecting,
		BeforeHours:  round2(beforeHours),
		AfterHours:   round2(afterHours),
		Before:       beforeSnap,
		After:        afterSnap,
		WaitDeltaPct: waitDeltaPct,
		CacheDeltaPP: cacheDeltaPP,
		CostDeltaPct: costDeltaPct,
	}

	// Gate 1: Require at least 15 minutes (0.25h) of post-tuning observation and live store coverage.
	if afterHours < 0.25 || len(afterBuckets) == 0 {
		mins := int(math.Round(afterHours * 60))
		if mins < 1 {
			res.SummaryText = "调优刚记录，正在等待后续 5 分钟桶入库后自动对比前后效果。"
		} else {
			res.SummaryText = fmt.Sprintf("调优生效仅 %d 分钟，样本仍在采集中（满 15 分钟后自动出验效结论）。", mins)
		}
		return res
	}

	// Gate 2: Require baseline signal before tuning to avoid fabricating improvements out of nothing.
	hasBeforeSignal := beforeHours > 0 && (beforeTot.matchedBuckets > 0 || beforeTot.requests > 0 || beforeTot.wastedWaitMs > 0 || beforeCostPerHr > 0)
	if !hasBeforeSignal {
		res.Verdict = TuningVerdictCollecting
		res.SummaryText = "调优前窗口内缺少该维度的基线样本，暂无法评估前后变化。"
		return res
	}

	oppKind := strings.TrimSpace(cp.OpportunityKind)
	switch oppKind {
	case OpportunityKindTimeoutSwitch, OpportunityKindRejectedPingpong, OpportunityKindSerialRetryWait, OpportunityKindMidstreamRetry:
		if waitDeltaPct <= -15.0 {
			res.Verdict = TuningVerdictImproved
			res.SummaryText = fmt.Sprintf("每小时空等由 %s 降至 %s（%+.1f%%），调优已见效。",
				formatWaitCN(int64(math.Round(beforeSnap.WastedWaitMsPerHr))),
				formatWaitCN(int64(math.Round(afterSnap.WastedWaitMsPerHr))),
				waitDeltaPct,
			)
		} else if waitDeltaPct >= 15.0 {
			res.Verdict = TuningVerdictRegressed
			res.SummaryText = fmt.Sprintf("每小时空等由 %s 升至 %s（%+.1f%%），空等恶化建议复核配置。",
				formatWaitCN(int64(math.Round(beforeSnap.WastedWaitMsPerHr))),
				formatWaitCN(int64(math.Round(afterSnap.WastedWaitMsPerHr))),
				waitDeltaPct,
			)
		} else {
			res.Verdict = TuningVerdictNeutral
			res.SummaryText = fmt.Sprintf("每小时空等 %s → %s（%+.1f%%），变化幅度有限，建议继续观察。",
				formatWaitCN(int64(math.Round(beforeSnap.WastedWaitMsPerHr))),
				formatWaitCN(int64(math.Round(afterSnap.WastedWaitMsPerHr))),
				waitDeltaPct,
			)
		}

	case OpportunityKindCacheTruth:
		if !afterSnap.HasCacheData {
			// If traffic was intentionally drained off a low-cache key and >=30m elapsed with live store traffic.
			if afterHours >= 0.5 && len(afterBuckets) > 0 {
				res.Verdict = TuningVerdictImproved
				res.SummaryText = fmt.Sprintf("调优后该低缓通道未再产生失缓流量（原每小时缺口 %s tokens，补贴 $%.2f/h 已清零）。",
					formatTokensCN(int64(math.Round(beforeSnap.CacheGapTokensPerHr))),
					beforeSnap.SubsidyUSDPerHr,
				)
			} else {
				res.Verdict = TuningVerdictCollecting
				res.SummaryText = "调优后暂未采到足够的长上下文缓存样本，继续观察中。"
			}
			return res
		}
		if afterTot.requests < 3 && afterHours < 1.0 {
			res.Verdict = TuningVerdictCollecting
			res.SummaryText = fmt.Sprintf("调优后仅采到 %d 次长上下文样本，样本偏少，继续采集中。", afterTot.requests)
			return res
		}
		cacheImproved := cacheDeltaPP >= 3.0
		cacheRegressed := cacheDeltaPP <= -3.0
		subsidyImproved := beforeSnap.SubsidyUSDPerHr > 0.05 && costDeltaPct <= -20.0
		subsidyRegressed := afterSnap.SubsidyUSDPerHr > 0.05 && costDeltaPct >= 20.0

		if (cacheImproved && !subsidyRegressed) || (subsidyImproved && !cacheRegressed) {
			res.Verdict = TuningVerdictImproved
		} else if cacheRegressed || subsidyRegressed {
			res.Verdict = TuningVerdictRegressed
		} else {
			res.Verdict = TuningVerdictNeutral
		}
		if beforeSnap.SubsidyUSDPerHr > 0.05 || afterSnap.SubsidyUSDPerHr > 0.05 {
			res.SummaryText = fmt.Sprintf("实测缓存 %.1f%% → %.1f%%（%+.1fpp），保底补贴 $%.2f/h → $%.2f/h（%+.1f%%）。",
				beforeSnap.CacheHitRatio*100, afterSnap.CacheHitRatio*100, cacheDeltaPP,
				beforeSnap.SubsidyUSDPerHr, afterSnap.SubsidyUSDPerHr, costDeltaPct,
			)
		} else {
			res.SummaryText = fmt.Sprintf("实测缓存 %.1f%% → %.1f%%（%+.1fpp），每小时缺口 %s → %s tokens。",
				beforeSnap.CacheHitRatio*100, afterSnap.CacheHitRatio*100, cacheDeltaPP,
				formatTokensCN(int64(math.Round(beforeSnap.CacheGapTokensPerHr))),
				formatTokensCN(int64(math.Round(afterSnap.CacheGapTokensPerHr))),
			)
		}

	case OpportunityKindHedgeSunkCost:
		if costDeltaPct <= -15.0 {
			res.Verdict = TuningVerdictImproved
			res.SummaryText = fmt.Sprintf("每小时对冲沉没成本由 $%.2f 降至 $%.2f（%+.1f%%），成本已压降。",
				beforeSnap.SunkCostUSDPerHr, afterSnap.SunkCostUSDPerHr, costDeltaPct,
			)
		} else if costDeltaPct >= 15.0 {
			res.Verdict = TuningVerdictRegressed
			res.SummaryText = fmt.Sprintf("每小时对冲沉没成本由 $%.2f 升至 $%.2f（%+.1f%%），建议放宽对冲等待或收紧并发路数。",
				beforeSnap.SunkCostUSDPerHr, afterSnap.SunkCostUSDPerHr, costDeltaPct,
			)
		} else {
			res.Verdict = TuningVerdictNeutral
			res.SummaryText = fmt.Sprintf("每小时对冲沉没成本 $%.2f → $%.2f（%+.1f%%），整体持平。",
				beforeSnap.SunkCostUSDPerHr, afterSnap.SunkCostUSDPerHr, costDeltaPct,
			)
		}

	default:
		// Combined global / multi-kind evaluation across wait, cache, and cost dimensions.
		score := 0
		if beforeSnap.WastedWaitMsPerHr > 0 {
			if waitDeltaPct <= -15.0 {
				score++
			} else if waitDeltaPct >= 15.0 {
				score--
			}
		}
		if beforeSnap.HasCacheData && afterSnap.HasCacheData {
			if cacheDeltaPP >= 3.0 {
				score++
			} else if cacheDeltaPP <= -3.0 {
				score--
			}
		}
		if beforeCostPerHr > 0.05 || afterCostPerHr > 0.05 {
			if costDeltaPct <= -15.0 {
				score++
			} else if costDeltaPct >= 15.0 {
				score--
			}
		}
		switch {
		case score > 0:
			res.Verdict = TuningVerdictImproved
		case score < 0:
			res.Verdict = TuningVerdictRegressed
		default:
			res.Verdict = TuningVerdictNeutral
		}
		parts := make([]string, 0, 3)
		if beforeSnap.WastedWaitMsPerHr > 0 || afterSnap.WastedWaitMsPerHr > 0 {
			parts = append(parts, fmt.Sprintf("空等 %+.1f%%", waitDeltaPct))
		}
		if beforeSnap.HasCacheData && afterSnap.HasCacheData {
			parts = append(parts, fmt.Sprintf("缓存 %+.1fpp", cacheDeltaPP))
		}
		if beforeCostPerHr > 0.05 || afterCostPerHr > 0.05 {
			parts = append(parts, fmt.Sprintf("沉没/补贴 %+.1f%%", costDeltaPct))
		}
		if len(parts) == 0 {
			res.SummaryText = "前后指标整体持平，暂未观察到显著波动。"
		} else {
			res.SummaryText = fmt.Sprintf("综合对比（前 %.1fh vs 后 %.1fh）：%s。", beforeHours, afterHours, strings.Join(parts, "，"))
		}
	}

	return res
}
