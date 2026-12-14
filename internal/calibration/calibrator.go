package calibration

import (
	"math"
	"math/big"
	"sort"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
)

const AlgorithmVersion = "mad-decay-v1"

// ComputeBaseline calculates a contamination-resistant empirical quota ceiling from 30-day cliff samples.
// Rules:
// - Only samples with verdict == "confirmed_quota", coverage >= 0.95, unknown_cost <= 0.05,
//   !has_concurrent_fault, settled_reviewed == true, and deduplicated by cycle_key are admitted.
// - upstream_outage, false_positive, revoked, and unverified samples receive weight 0.
// - Outliers beyond 3 * max(1.4826*MAD, 0.05*median) are excluded.
// - Remaining samples use 14-day half-life exponential decay weighted median.
// - Deviation > 20% from previous trusted baseline enters quarantine until 3 independent cycles confirm.
func ComputeBaseline(
	poolID string,
	profileVersion int64,
	consumptionMetric string,
	samples []domain.CliffSample,
	prev *domain.QuotaBaseline,
	now time.Time,
) domain.QuotaBaseline {
	now = now.UTC()
	cutoff := now.AddDate(0, 0, -30)
	excluded := make(map[string]string)
	seenCycle := make(map[string]bool)

	type admitted struct {
		sample domain.CliffSample
		val    float64
		weight float64
	}
	var valid []admitted

	// Sort newest first so cycle deduplication keeps the latest reviewed sample in a cycle.
	sorted := append([]domain.CliffSample(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].CliffStartedAt.After(sorted[j].CliffStartedAt)
	})

	for _, s := range sorted {
		if s.CliffStartedAt.Before(cutoff) {
			excluded[s.ID] = "older_than_30d"
			continue
		}
		if s.Verdict != string(domain.VerdictConfirmedQuota) {
			excluded[s.ID] = "verdict_not_confirmed_quota"
			continue
		}
		if s.CoverageRatio < 0.95 {
			excluded[s.ID] = "low_coverage"
			continue
		}
		if s.UnknownCostRatio > 0.05 {
			excluded[s.ID] = "high_unknown_cost"
			continue
		}
		if s.HasConcurrentPeer {
			excluded[s.ID] = "concurrent_external_fault"
			continue
		}
		if !s.SettledReviewed {
			excluded[s.ID] = "settlement_unreviewed"
			continue
		}
		if s.CycleKey != "" {
			if seenCycle[s.CycleKey] {
				excluded[s.ID] = "duplicate_billing_cycle"
				continue
			}
			seenCycle[s.CycleKey] = true
		}
		vBig := s.ConsumedAmount.BigInt()
		if vBig.Sign() <= 0 {
			excluded[s.ID] = "non_positive_amount"
			continue
		}
		fVal, _ := new(big.Float).SetInt(vBig).Float64()
		ageDays := now.Sub(s.CliffStartedAt).Hours() / 24.0
		if ageDays < 0 {
			ageDays = 0
		}
		w := math.Pow(2, -ageDays/14.0)
		valid = append(valid, admitted{sample: s, val: fVal, weight: w})
	}

	nextVersion := int64(1)
	if prev != nil && prev.ProfileVersion == profileVersion {
		nextVersion = prev.Version + 1
	}

	res := domain.QuotaBaseline{
		PoolID:            poolID,
		ProfileVersion:    profileVersion,
		Version:           nextVersion,
		ConsumptionMetric: consumptionMetric,
		Ceiling:           domain.ZeroUnits,
		Median:            domain.ZeroUnits,
		MAD:               domain.ZeroUnits,
		SampleCount:       len(valid),
		Confidence:        domain.BaselineColdStart,
		ExcludedReasons:   excluded,
		AlgorithmVersion:  AlgorithmVersion,
		ComputedAt:        now,
	}

	if len(valid) == 0 {
		return res
	}

	rawVals := make([]float64, len(valid))
	for i, a := range valid {
		rawVals[i] = a.val
	}
	med := median(rawVals)
	absDevs := make([]float64, len(valid))
	for i, v := range rawVals {
		absDevs[i] = math.Abs(v - med)
	}
	mad := median(absDevs)
	scale := math.Max(1.4826*mad, 0.05*med)

	// Filter outliers beyond 3 * scale
	var kept []admitted
	for _, a := range valid {
		if math.Abs(a.val-med) <= 3.0*scale {
			kept = append(kept, a)
		} else {
			excluded[a.sample.ID] = "mad_outlier"
		}
	}
	if len(kept) == 0 {
		kept = valid
	}

	keptVals := make([]float64, len(kept))
	keptWeights := make([]float64, len(kept))
	sampleIDs := make([]string, len(kept))
	for i, k := range kept {
		keptVals[i] = k.val
		keptWeights[i] = k.weight
		sampleIDs[i] = k.sample.ID
	}

	wMed := weightedMedian(keptVals, keptWeights)
	res.SampleCount = len(kept)
	res.SampleIDs = sampleIDs
	res.Median = floatToUnits(med)
	res.MAD = floatToUnits(mad)
	res.Ceiling = floatToUnits(wMed)

	switch {
	case len(kept) >= 8 && med > 0 && (mad/med) <= 0.15:
		res.Confidence = domain.BaselineHigh
	case len(kept) >= 5:
		res.Confidence = domain.BaselineMedium
	case len(kept) >= 3:
		res.Confidence = domain.BaselineLow
	default:
		res.Confidence = domain.BaselineColdStart
	}

	// Quarantine gate: prevent abrupt >20% baseline jumps unless 3 independent cycles support the shift.
	if prev != nil && prev.ProfileVersion == profileVersion && prev.Confidence != domain.BaselineColdStart {
		prevF, _ := new(big.Float).SetInt(prev.Ceiling.BigInt()).Float64()
		if prevF > 0 && math.Abs(wMed-prevF)/prevF > 0.20 {
			// Count how many of the latest 3 kept samples agree with the shifted regime (within 15% of wMed)
			supporting := 0
			for i := 0; i < len(kept) && i < 3; i++ {
				if math.Abs(kept[i].val-wMed)/wMed <= 0.15 {
					supporting++
				}
			}
			if supporting < 3 {
				res.Quarantined = true
				res.QuarantineCount = supporting
				// Retain previous trusted ceiling while shift is quarantined
				res.Ceiling = prev.Ceiling
				res.Confidence = prev.Confidence
			}
		}
	}

	return res
}

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	cp := append([]float64(nil), xs...)
	sort.Float64s(cp)
	n := len(cp)
	if n%2 == 1 {
		return cp[n/2]
	}
	return (cp[n/2-1] + cp[n/2]) / 2.0
}

func weightedMedian(vals, weights []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	type pair struct{ v, w float64 }
	ps := make([]pair, len(vals))
	var totalW float64
	for i := range vals {
		ps[i] = pair{v: vals[i], w: weights[i]}
		totalW += weights[i]
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].v < ps[j].v })
	half := totalW / 2.0
	var acc float64
	for _, p := range ps {
		acc += p.w
		if acc >= half {
			return p.v
		}
	}
	return ps[len(ps)-1].v
}

func floatToUnits(v float64) domain.Units {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return domain.ZeroUnits
	}
	rounded := math.Round(v)
	bi, _ := new(big.Float).SetFloat64(rounded).Int(nil)
	if bi == nil {
		return domain.ZeroUnits
	}
	return domain.Units(bi.String())
}
