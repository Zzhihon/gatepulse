package httpapi

import (
	"context"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
)

type modelHealthRow struct {
	ModelRef          string  `json:"model_ref"`
	Eligible          int64   `json:"eligible"`
	RPM               float64 `json:"rpm"`
	Failed            int64   `json:"failed"`
	SuccessRatio      float64 `json:"success_ratio"`
	P50TTFTMs         int     `json:"p50_ttft_ms"`
	P95TTFTMs         int     `json:"p95_ttft_ms"`
	P95LatencyMs      int     `json:"p95_latency_ms"`
	CacheHitRatio     float64 `json:"cache_hit_ratio"`
	HasCacheData      bool    `json:"has_cache_data"`
	HasTTFTData       bool    `json:"has_ttft_data"`
	AvgTPS            float64 `json:"avg_tps"`
	InterruptedRatio  float64 `json:"interrupted_ratio"`
	EmptyOutputRatio  float64 `json:"empty_output_ratio"`
	ClientCredits     string  `json:"client_credits"`
	SupplierCredits   string  `json:"supplier_credits"`
	WastedFailCredits string  `json:"wasted_fail_credits"`
	Rescued           int64   `json:"rescued"`
	AffectedUsers     int64   `json:"affected_users"`
	ActiveIssueCount  int     `json:"active_issue_count"`
	Status            string  `json:"status"` // healthy | degraded | critical
}

type providerHealthRow struct {
	ProviderRef      string  `json:"provider_ref"`
	ProviderName     string  `json:"provider_name"`
	Eligible         int64   `json:"eligible"`
	RPM              float64 `json:"rpm"`
	Failed           int64   `json:"failed"`
	SuccessRatio     float64 `json:"success_ratio"`
	Rescued          int64   `json:"rescued"`
	P95LatencyMs     int     `json:"p95_latency_ms"`
	SupplierCredits  string  `json:"supplier_credits"`
	ActiveIssueCount int     `json:"active_issue_count"`
	AffectedUsers    int64   `json:"affected_users"`
	ActiveKeyState   string  `json:"active_key_state"`
	BalanceDisplay   string  `json:"balance_display"`
	Status           string  `json:"status"` // healthy | degraded | critical
}

type businessSparklines struct {
	Timestamps   []time.Time `json:"timestamps"`
	CacheHit     []*float64  `json:"cache_hit"`
	P95TTFTMs    []*int      `json:"p95_ttft_ms"`
	SuccessRatio []float64   `json:"success_ratio"`
	Requests     []int64     `json:"requests"`
	RPM          []float64   `json:"rpm"`
}

type businessHealthSummary struct {
	CacheHitRatio         float64             `json:"cache_hit_ratio"`
	CacheHitBaselineRatio float64             `json:"cache_hit_baseline_ratio"`
	HasCacheData          bool                `json:"has_cache_data"`
	HasTTFTData           bool                `json:"has_ttft_data"`
	P50TTFTMs             int                 `json:"p50_ttft_ms"`
	P95TTFTMs             int                 `json:"p95_ttft_ms"`
	P95LatencyMs          int                 `json:"p95_latency_ms"`
	AvgTPS                float64             `json:"avg_tps"`
	RPM5m                 float64             `json:"rpm_5m"`
	RPMBaseline           float64             `json:"rpm_baseline"`
	RPMPeak5m             float64             `json:"rpm_peak_5m"`
	SuccessRatio          float64             `json:"success_ratio"`
	SuccessBaselineRatio  float64             `json:"success_baseline_ratio"`
	RescuedCount5m        int64               `json:"rescued_count_5m"`
	InterruptedRatio      float64             `json:"interrupted_ratio"`
	EmptyOutputRatio      float64             `json:"empty_output_ratio"`
	ClientCredits5m       string              `json:"client_credits_5m"`
	SupplierCredits5m     string              `json:"supplier_credits_5m"`
	WastedFailCredits5m   string              `json:"wasted_fail_credits_5m"`
	AffectedUsers5m       int64               `json:"affected_users_5m"`
	ModelHealthGrid       []modelHealthRow    `json:"model_health_grid"`
	ProviderHealthGrid    []providerHealthRow `json:"provider_health_grid"`
	Sparklines            businessSparklines  `json:"sparklines"`
}

type klineCandle struct {
	TS                time.Time `json:"ts"`
	Open              float64   `json:"open"`
	High              float64   `json:"high"`
	Low               float64   `json:"low"`
	Close             float64   `json:"close"`
	Requests          int64     `json:"requests"`
	RPM               float64   `json:"rpm"`
	Failed            int64     `json:"failed"`
	AffectedUsers     int64     `json:"affected_users"`
	Rescued           int64     `json:"rescued"`
	SupplierCredits   string    `json:"supplier_credits"`
	P95Ms             int       `json:"p95_ms"`
	CacheHitRatio     float64   `json:"cache_hit_ratio"`
	HasCacheData      bool      `json:"has_cache_data"`
	AuthFailed        int64     `json:"auth_failed"`
	UpstreamLimited   int64     `json:"upstream_limited"`
	Upstream5xx       int64     `json:"upstream_5xx"`
	Interrupted       int64     `json:"interrupted"`
	EmptyOutput       int64     `json:"empty_output"`
	WastedFailCredits string    `json:"wasted_fail_credits"`
}

func buildBusinessHealth(
	reqBuckets35m []domain.TrafficBucket,
	attProvBuckets35m []domain.TrafficBucket,
	activePhenomena []domain.Phenomenon,
	now5mCut time.Time,
	impact5m ...[]domain.Impact5mRow,
) businessHealthSummary {
	var impactRows []domain.Impact5mRow
	if len(impact5m) > 0 {
		impactRows = impact5m[0]
	}
	impactIdx := domain.BuildImpact5mIndex(impactRows)
	type modelAcc struct {
		reqElig, reqSucc, reqFail, reqIntr, reqEmpty, reqRescued int64
		reqUsers                                                 int64
		cacheRead, cacheWrite, cacheTheo, inputTok               int64
		tpsMilliSum, tpsCount                                    int64
		clientUnits                                              domain.Units
		ttftHist, reqLatHist                                     []int64

		attElig, attSucc, attFail, attEmpty, attRescued int64
		attUsers                                        int64
		supUnits, failSupUnits                          domain.Units
		attLatHist                                      []int64
	}
	getAcc := func(m map[string]*modelAcc, model string) *modelAcc {
		a := m[model]
		if a == nil {
			a = &modelAcc{
				clientUnits:  domain.ZeroUnits,
				supUnits:     domain.ZeroUnits,
				failSupUnits: domain.ZeroUnits,
			}
			m[model] = a
		}
		return a
	}

	perModel := make(map[string]*modelAcc)
	reqPerMin5m := make(map[int64]int64)
	attPerMin5m := make(map[int64]int64)
	reqBaseMins := make(map[int64]struct{})
	attBaseMins := make(map[int64]struct{})
	var reqBaseElig, reqBaseSucc int64
	var reqBaseCacheRead, reqBaseCacheWrite, reqBaseCacheTheo, reqBaseInput int64

	for _, b := range reqBuckets35m {
		minKey := b.BucketAt.UTC().Truncate(time.Minute).Unix()
		if b.BucketAt.Before(now5mCut) {
			reqBaseElig += b.Eligible
			reqBaseSucc += b.Succeeded
			reqBaseMins[minKey] = struct{}{}
			if b.HasCacheData() {
				reqBaseCacheRead += b.CacheReadTokens
				reqBaseCacheWrite += b.CacheWriteTokens
				reqBaseCacheTheo += b.CacheTheoreticalTokens
				reqBaseInput += b.InputTokens
			}
			continue
		}
		reqPerMin5m[minKey] += b.Eligible
		a := getAcc(perModel, b.ModelRef)
		a.reqElig += b.Eligible
		a.reqSucc += b.Succeeded
		a.reqFail += b.Failed
		a.reqIntr += b.Interrupted
		a.reqEmpty += b.EmptyOutput
		a.reqRescued += b.Rescued
		if b.AffectedUsers > a.reqUsers {
			a.reqUsers = b.AffectedUsers
		}
		a.cacheRead += b.CacheReadTokens
		a.cacheWrite += b.CacheWriteTokens
		a.cacheTheo += b.CacheTheoreticalTokens
		a.inputTok += b.InputTokens
		a.tpsMilliSum += b.TPSMilliSum
		a.tpsCount += b.TPSCount
		a.clientUnits = domain.AddUnits(a.clientUnits, b.ClientCostUnits)
		a.ttftHist = mergeLatencyHist(a.ttftHist, b.TTFTHistogram)
		a.reqLatHist = mergeLatencyHist(a.reqLatHist, b.LatencyHistogram)
	}

	var attBaseElig, attBaseSucc int64
	for _, b := range attProvBuckets35m {
		minKey := b.BucketAt.UTC().Truncate(time.Minute).Unix()
		if b.BucketAt.Before(now5mCut) {
			attBaseElig += b.Eligible
			attBaseSucc += b.Succeeded
			attBaseMins[minKey] = struct{}{}
			continue
		}
		attPerMin5m[minKey] += b.Eligible
		a := getAcc(perModel, b.ModelRef)
		a.attElig += b.Eligible
		a.attSucc += b.Succeeded
		a.attFail += b.Failed
		a.attEmpty += b.EmptyOutput
		a.attRescued += b.Rescued
		if b.AffectedUsers > a.attUsers {
			a.attUsers = b.AffectedUsers
		}
		a.supUnits = domain.AddUnits(a.supUnits, b.SupplierCostUnits)
		a.failSupUnits = domain.AddUnits(a.failSupUnits, b.FailedSupplierCostUnits)
		a.attLatHist = mergeLatencyHist(a.attLatHist, b.LatencyHistogram)
	}

	issueCountByModel := make(map[string]int)
	for _, p := range activePhenomena {
		if p.Lifecycle == domain.LifecycleResolved || p.ModelRef == "" {
			continue
		}
		issueCountByModel[p.ModelRef]++
	}

	var (
		totReqElig, totReqSucc, totReqIntr, totReqEmpty, totReqRescued int64
		totAttElig, totAttSucc, totAttEmpty, totAttRescued             int64
		totCacheRead, totCacheWrite, totCacheTheo, totInput            int64
		totTPSMilli, totTPSCount                                       int64
		totAffectedUsers                                               int64
		totTTFT, totReqLat, totAttLat                                  []int64
	)
	totClientUnits := domain.ZeroUnits
	totSupUnits := domain.ZeroUnits
	totFailSupUnits := domain.ZeroUnits

	rpmDenom5m := 5.0
	if len(reqPerMin5m) > 5 {
		rpmDenom5m = float64(len(reqPerMin5m))
	} else if len(reqPerMin5m) == 0 && len(attPerMin5m) > 5 {
		rpmDenom5m = float64(len(attPerMin5m))
	}

	grid := make([]modelHealthRow, 0, len(perModel))
	for model, a := range perModel {
		totReqElig += a.reqElig
		totReqSucc += a.reqSucc
		totReqIntr += a.reqIntr
		totReqEmpty += a.reqEmpty
		totReqRescued += a.reqRescued
		totAttElig += a.attElig
		totAttSucc += a.attSucc
		totAttEmpty += a.attEmpty
		totAttRescued += a.attRescued
		totCacheRead += a.cacheRead
		totCacheWrite += a.cacheWrite
		totCacheTheo += a.cacheTheo
		totInput += a.inputTok
		totTPSMilli += a.tpsMilliSum
		totTPSCount += a.tpsCount
		totClientUnits = domain.AddUnits(totClientUnits, a.clientUnits)
		totSupUnits = domain.AddUnits(totSupUnits, a.supUnits)
		totFailSupUnits = domain.AddUnits(totFailSupUnits, a.failSupUnits)
		totTTFT = mergeLatencyHist(totTTFT, a.ttftHist)
		totReqLat = mergeLatencyHist(totReqLat, a.reqLatHist)
		totAttLat = mergeLatencyHist(totAttLat, a.attLatHist)

		elig, succ, fail := a.reqElig, a.reqSucc, a.reqFail
		users := a.reqUsers
		if elig == 0 && a.attElig > 0 {
			elig, succ, fail = a.attElig, a.attSucc, a.attFail
			users = a.attUsers
		}
		if exactM, ok := impactIdx.ByModel[model]; ok {
			users = exactM.UnrescuedUsers
		}
		if users > totAffectedUsers {
			totAffectedUsers = users
		}

		succRatio := 0.0
		if elig > 0 {
			succRatio = roundRatio4(float64(succ) / float64(elig))
		}
		intrRatio := 0.0
		if a.reqElig > 0 {
			intrRatio = roundRatio4(float64(a.reqIntr) / float64(a.reqElig))
		}
		emptyRatio := 0.0
		if a.reqEmpty > 0 && a.reqElig > 0 {
			emptyRatio = roundRatio4(float64(a.reqEmpty) / float64(a.reqElig))
		} else if a.attEmpty > 0 && a.attElig > 0 {
			emptyRatio = roundRatio4(float64(a.attEmpty) / float64(a.attElig))
		}

		rescued := a.reqRescued
		if rescued == 0 && a.attRescued > 0 {
			rescued = a.attRescued
		}

		p95Lat := domain.EstimatePercentileMs(a.reqLatHist, 0.95)
		if p95Lat == 0 {
			p95Lat = domain.EstimatePercentileMs(a.attLatHist, 0.95)
		}
		cacheRatio := roundRatio4(calcCacheHitRatio(a.cacheRead, a.cacheWrite, a.cacheTheo, a.inputTok))
		avgTPS := round1(calcAvgTPS(a.tpsMilliSum, a.tpsCount))
		issues := issueCountByModel[model]

		status := "healthy"
		if elig >= 10 && succRatio < 0.85 {
			status = "critical"
		} else if issues > 0 || (elig >= 10 && succRatio < 0.97) || (a.cacheTheo > 0 && cacheRatio < 0.50) || p95Lat >= 15000 {
			status = "degraded"
		}

		grid = append(grid, modelHealthRow{
			ModelRef:          model,
			Eligible:          elig,
			RPM:               round1(float64(elig) / rpmDenom5m),
			Failed:            fail,
			SuccessRatio:      succRatio,
			P50TTFTMs:         domain.EstimatePercentileMs(a.ttftHist, 0.50),
			P95TTFTMs:         domain.EstimatePercentileMs(a.ttftHist, 0.95),
			P95LatencyMs:      p95Lat,
			CacheHitRatio:     cacheRatio,
			HasCacheData:      a.cacheTheo > 0 || a.cacheRead > 0 || a.cacheWrite > 0,
			HasTTFTData:       histHasSamples(a.ttftHist),
			AvgTPS:            avgTPS,
			InterruptedRatio:  intrRatio,
			EmptyOutputRatio:  emptyRatio,
			ClientCredits:     a.clientUnits.FormatCredits(2),
			SupplierCredits:   a.supUnits.FormatCredits(2),
			WastedFailCredits: a.failSupUnits.FormatCredits(2),
			Rescued:           rescued,
			AffectedUsers:     users,
			ActiveIssueCount:  issues,
			Status:            status,
		})
	}
	sort.Slice(grid, func(i, j int) bool {
		if grid[i].ActiveIssueCount != grid[j].ActiveIssueCount {
			return grid[i].ActiveIssueCount > grid[j].ActiveIssueCount
		}
		if grid[i].SuccessRatio != grid[j].SuccessRatio {
			return grid[i].SuccessRatio < grid[j].SuccessRatio
		}
		if grid[i].Eligible != grid[j].Eligible {
			return grid[i].Eligible > grid[j].Eligible
		}
		return grid[i].ModelRef < grid[j].ModelRef
	})

	successRatio := 0.0
	if totReqElig > 0 {
		successRatio = roundRatio4(float64(totReqSucc) / float64(totReqElig))
	} else if totAttElig > 0 {
		successRatio = roundRatio4(float64(totAttSucc) / float64(totAttElig))
	}
	successBaseline := 0.0
	if reqBaseElig > 0 {
		successBaseline = roundRatio4(float64(reqBaseSucc) / float64(reqBaseElig))
	} else if attBaseElig > 0 {
		successBaseline = roundRatio4(float64(attBaseSucc) / float64(attBaseElig))
	}

	rescued5m := totReqRescued
	if rescued5m == 0 && totAttRescued > 0 {
		rescued5m = totAttRescued
	}

	intrRatio := 0.0
	if totReqElig > 0 {
		intrRatio = roundRatio4(float64(totReqIntr) / float64(totReqElig))
	}
	emptyRatio := 0.0
	if totReqEmpty > 0 && totReqElig > 0 {
		emptyRatio = roundRatio4(float64(totReqEmpty) / float64(totReqElig))
	} else if totAttEmpty > 0 && totAttElig > 0 {
		emptyRatio = roundRatio4(float64(totAttEmpty) / float64(totAttElig))
	}

	p95Latency := domain.EstimatePercentileMs(totReqLat, 0.95)
	if p95Latency == 0 {
		p95Latency = domain.EstimatePercentileMs(totAttLat, 0.95)
	}

	rpmElig5m := totReqElig
	peakMinMap := reqPerMin5m
	if rpmElig5m == 0 && totAttElig > 0 {
		rpmElig5m = totAttElig
		peakMinMap = attPerMin5m
	}
	rpmWindowDenom := 5.0
	if float64(len(peakMinMap)) > rpmWindowDenom {
		rpmWindowDenom = float64(len(peakMinMap))
	}
	rpm5m := round1(float64(rpmElig5m) / rpmWindowDenom)
	rpmBaseElig := reqBaseElig
	baseMins := reqBaseMins
	if rpmBaseElig == 0 && attBaseElig > 0 {
		rpmBaseElig = attBaseElig
		baseMins = attBaseMins
	}
	baseDenom := 30.0
	if len(baseMins) > 0 {
		baseDenom = float64(len(baseMins))
	}
	rpmBaseline := round1(float64(rpmBaseElig) / baseDenom)
	var peak1m int64
	for _, cnt := range peakMinMap {
		if cnt > peak1m {
			peak1m = cnt
		}
	}
	rpmPeak5m := round1(float64(peak1m))

	if impactIdx.Platform != nil {
		totAffectedUsers = impactIdx.Platform.TouchedUsers
	}

	return businessHealthSummary{
		CacheHitRatio:         roundRatio4(calcCacheHitRatio(totCacheRead, totCacheWrite, totCacheTheo, totInput)),
		CacheHitBaselineRatio: roundRatio4(calcCacheHitRatio(reqBaseCacheRead, reqBaseCacheWrite, reqBaseCacheTheo, reqBaseInput)),
		HasCacheData:          totCacheTheo > 0 || totCacheRead > 0 || totCacheWrite > 0,
		HasTTFTData:           histHasSamples(totTTFT),
		P50TTFTMs:             domain.EstimatePercentileMs(totTTFT, 0.50),
		P95TTFTMs:             domain.EstimatePercentileMs(totTTFT, 0.95),
		P95LatencyMs:          p95Latency,
		AvgTPS:                round1(calcAvgTPS(totTPSMilli, totTPSCount)),
		RPM5m:                 rpm5m,
		RPMBaseline:           rpmBaseline,
		RPMPeak5m:             rpmPeak5m,
		SuccessRatio:          successRatio,
		SuccessBaselineRatio:  successBaseline,
		RescuedCount5m:        rescued5m,
		InterruptedRatio:      intrRatio,
		EmptyOutputRatio:      emptyRatio,
		ClientCredits5m:       totClientUnits.FormatCredits(2),
		SupplierCredits5m:     totSupUnits.FormatCredits(2),
		WastedFailCredits5m:   totFailSupUnits.FormatCredits(2),
		AffectedUsers5m:       totAffectedUsers,
		ModelHealthGrid:       nonNilSlice(grid),
		ProviderHealthGrid:    []providerHealthRow{},
		Sparklines:            emptyBusinessSparklines(),
	}
}

func emptyBusinessSparklines() businessSparklines {
	return businessSparklines{
		Timestamps:   []time.Time{},
		CacheHit:     []*float64{},
		P95TTFTMs:    []*int{},
		SuccessRatio: []float64{},
		Requests:     []int64{},
		RPM:          []float64{},
	}
}

func buildBusinessSparklines(
	reqBuckets5m6h []domain.TrafficBucket,
	reqBuckets35m []domain.TrafficBucket,
	attProvBuckets35m []domain.TrafficBucket,
	now time.Time,
) businessSparklines {
	res := emptyBusinessSparklines()

	// Prefer 5m buckets when history extends beyond the 35m 1m window (or when 1m is empty),
	// appending strictly newer 1m tail buckets so the rightmost point stays live without double-counting.
	cutoff35m := now.Add(-36 * time.Minute)
	use5m := false
	if len(reqBuckets5m6h) > 0 {
		if len(reqBuckets35m) == 0 {
			use5m = true
		} else {
			for _, b := range reqBuckets5m6h {
				if b.BucketAt.Before(cutoff35m) {
					use5m = true
					break
				}
			}
		}
	}

	type taggedBucket struct {
		b       domain.TrafficBucket
		spanMin float64
	}
	var source []taggedBucket
	var slotInterval time.Duration
	if use5m {
		source = make([]taggedBucket, 0, len(reqBuckets5m6h)+len(reqBuckets35m))
		var latest5m time.Time
		slots5m := make(map[int64]struct{})
		for _, b := range reqBuckets5m6h {
			ts := b.BucketAt.UTC()
			if ts.After(latest5m) {
				latest5m = ts
			}
			slots5m[ts.Truncate(5*time.Minute).Unix()] = struct{}{}
			source = append(source, taggedBucket{b: b, spanMin: 5.0})
		}
		tailFrom := latest5m.Add(5 * time.Minute)
		for _, b := range reqBuckets35m {
			if !b.BucketAt.UTC().Before(tailFrom) {
				slots5m[b.BucketAt.UTC().Truncate(5*time.Minute).Unix()] = struct{}{}
				source = append(source, taggedBucket{b: b, spanMin: 1.0})
			}
		}
		if len(slots5m) > 24 {
			slotInterval = 15 * time.Minute
		} else {
			slotInterval = 5 * time.Minute
		}
	} else if len(reqBuckets35m) > 0 {
		source = make([]taggedBucket, 0, len(reqBuckets35m))
		for _, b := range reqBuckets35m {
			source = append(source, taggedBucket{b: b, spanMin: 1.0})
		}
		slotInterval = time.Minute
	} else if len(attProvBuckets35m) > 0 {
		source = make([]taggedBucket, 0, len(attProvBuckets35m))
		for _, b := range attProvBuckets35m {
			source = append(source, taggedBucket{b: b, spanMin: 1.0})
		}
		slotInterval = time.Minute
	} else {
		return res
	}

	type slotAcc struct {
		agg        *domain.TrafficBucket
		subSpans   map[int64]float64
	}
	bySlot := make(map[int64]*slotAcc)
	for _, tb := range source {
		b := tb.b
		slotTS := b.BucketAt.UTC().Truncate(slotInterval)
		slotKey := slotTS.Unix()
		sa := bySlot[slotKey]
		if sa == nil {
			cp := b
			cp.BucketAt = slotTS
			if len(b.TTFTHistogram) > 0 {
				cp.TTFTHistogram = append([]int64(nil), b.TTFTHistogram...)
			}
			if len(b.LatencyHistogram) > 0 {
				cp.LatencyHistogram = append([]int64(nil), b.LatencyHistogram...)
			}
			sa = &slotAcc{
				agg:      &cp,
				subSpans: map[int64]float64{b.BucketAt.UTC().Unix(): tb.spanMin},
			}
			bySlot[slotKey] = sa
		} else {
			mergeTrafficBucketInto(sa.agg, b)
			subKey := b.BucketAt.UTC().Unix()
			if tb.spanMin > sa.subSpans[subKey] {
				sa.subSpans[subKey] = tb.spanMin
			}
		}
	}

	slotList := make([]*slotAcc, 0, len(bySlot))
	for _, sa := range bySlot {
		if sa.agg.Eligible <= 0 {
			continue
		}
		slotList = append(slotList, sa)
	}
	sort.Slice(slotList, func(i, j int) bool {
		return slotList[i].agg.BucketAt.Before(slotList[j].agg.BucketAt)
	})
	if len(slotList) > 24 {
		slotList = slotList[len(slotList)-24:]
	}

	res.Timestamps = make([]time.Time, 0, len(slotList))
	res.CacheHit = make([]*float64, 0, len(slotList))
	res.P95TTFTMs = make([]*int, 0, len(slotList))
	res.SuccessRatio = make([]float64, 0, len(slotList))
	res.Requests = make([]int64, 0, len(slotList))
	res.RPM = make([]float64, 0, len(slotList))

	slotFullMin := slotInterval.Minutes()
	for _, sa := range slotList {
		agg := sa.agg
		res.Timestamps = append(res.Timestamps, agg.BucketAt.UTC())
		if agg.HasCacheData() {
			v := finiteFloat(roundRatio4(agg.CacheHitRatio()))
			res.CacheHit = append(res.CacheHit, &v)
		} else {
			res.CacheHit = append(res.CacheHit, nil)
		}
		if histHasSamples(agg.TTFTHistogram) {
			v := domain.EstimatePercentileMs(agg.TTFTHistogram, 0.95)
			res.P95TTFTMs = append(res.P95TTFTMs, &v)
		} else {
			res.P95TTFTMs = append(res.P95TTFTMs, nil)
		}
		succRatio := finiteFloat(roundRatio4(float64(agg.Succeeded) / float64(agg.Eligible)))
		res.SuccessRatio = append(res.SuccessRatio, succRatio)
		res.Requests = append(res.Requests, agg.Eligible)

		denomMin := slotFullMin
		if agg.BucketAt.Add(slotInterval).After(now) {
			var covered float64
			for _, sp := range sa.subSpans {
				covered += sp
			}
			elapsed := now.Sub(agg.BucketAt).Minutes()
			if elapsed > covered {
				covered = elapsed
			}
			if covered < 1.0 {
				covered = 1.0
			}
			if covered < denomMin {
				denomMin = covered
			}
		}
		res.RPM = append(res.RPM, round1(float64(agg.Eligible)/denomMin))
	}
	return res
}

func buildProviderHealthGrid(
	attProvBuckets35m []domain.TrafficBucket,
	activePhenomena []domain.Phenomenon,
	provNames map[string]string,
	provMeta map[string]domain.SupplyKeyState,
	provDir map[string]domain.SupplyProvider,
	now5mCut time.Time,
) []providerHealthRow {
	type provAcc struct {
		eligible, succeeded, failed, rescued int64
		affectedUsers                        int64
		supUnits                             domain.Units
		latHist                              []int64
	}
	perProv := make(map[string]*provAcc)
	getAcc := func(ref string) *provAcc {
		a := perProv[ref]
		if a == nil {
			a = &provAcc{supUnits: domain.ZeroUnits}
			perProv[ref] = a
		}
		return a
	}

	provMins := make(map[int64]struct{})
	for _, b := range attProvBuckets35m {
		if b.BucketAt.Before(now5mCut) || b.ProviderRef == "" {
			continue
		}
		provMins[b.BucketAt.UTC().Truncate(time.Minute).Unix()] = struct{}{}
		a := getAcc(b.ProviderRef)
		a.eligible += b.Eligible
		a.succeeded += b.Succeeded
		a.failed += b.Failed
		a.rescued += b.Rescued
		if b.AffectedUsers > a.affectedUsers {
			a.affectedUsers = b.AffectedUsers
		}
		a.supUnits = domain.AddUnits(a.supUnits, b.SupplierCostUnits)
		a.latHist = mergeLatencyHist(a.latHist, b.LatencyHistogram)
	}

	issueCountByProv := make(map[string]int)
	for _, p := range activePhenomena {
		if p.Lifecycle == domain.LifecycleResolved {
			continue
		}
		ref := p.ProviderRef
		if ref == "" && p.EntityKind == "provider" {
			ref = p.EntityRef
		}
		if ref == "" {
			continue
		}
		issueCountByProv[ref]++
		if _, exists := perProv[ref]; !exists {
			getAcc(ref)
		}
	}

	provDenom := 5.0
	if float64(len(provMins)) > provDenom {
		provDenom = float64(len(provMins))
	}
	grid := make([]providerHealthRow, 0, len(perProv))
	for ref, a := range perProv {
		succRatio := 0.0
		if a.eligible > 0 {
			succRatio = roundRatio4(float64(a.succeeded) / float64(a.eligible))
		}
		p95Lat := domain.EstimatePercentileMs(a.latHist, 0.95)
		issues := issueCountByProv[ref]
		meta := provMeta[ref]
		keyState := formatProviderKeyState(ref, provMeta, provDir)

		isSuppressedOrPaused := strings.HasPrefix(keyState, "suppressed:") || keyState == "balance_paused"
		status := "healthy"
		if (a.eligible >= 10 && succRatio < 0.85) || isSuppressedOrPaused {
			status = "critical"
		} else if issues > 0 || (a.eligible >= 10 && succRatio < 0.97) || p95Lat >= 15000 || keyState == "disabled" {
			status = "degraded"
		}

		grid = append(grid, providerHealthRow{
			ProviderRef:      ref,
			ProviderName:     resolveProviderName(ref, provNames),
			Eligible:         a.eligible,
			RPM:              round1(float64(a.eligible) / provDenom),
			Failed:           a.failed,
			SuccessRatio:     succRatio,
			Rescued:          a.rescued,
			P95LatencyMs:     p95Lat,
			SupplierCredits:  a.supUnits.FormatCredits(2),
			ActiveIssueCount: issues,
			AffectedUsers:    a.affectedUsers,
			ActiveKeyState:   keyState,
			BalanceDisplay:   formatBalanceDisplay(meta),
			Status:           status,
		})
	}

	statusRank := func(st string) int {
		switch st {
		case "critical":
			return 2
		case "degraded":
			return 1
		default:
			return 0
		}
	}
	sort.Slice(grid, func(i, j int) bool {
		if ri, rj := statusRank(grid[i].Status), statusRank(grid[j].Status); ri != rj {
			return ri > rj
		}
		if grid[i].ActiveIssueCount != grid[j].ActiveIssueCount {
			return grid[i].ActiveIssueCount > grid[j].ActiveIssueCount
		}
		hi, hj := grid[i].Eligible > 0, grid[j].Eligible > 0
		if hi != hj {
			return hi
		}
		if hi && grid[i].SuccessRatio != grid[j].SuccessRatio {
			return grid[i].SuccessRatio < grid[j].SuccessRatio
		}
		if grid[i].Eligible != grid[j].Eligible {
			return grid[i].Eligible > grid[j].Eligible
		}
		return grid[i].ProviderRef < grid[j].ProviderRef
	})
	return nonNilSlice(grid)
}

func isSupplyCause(c domain.CauseClass) bool {
	switch c {
	case domain.CauseQuotaConfirmed, domain.CauseBalancePaused, domain.CauseBalanceZero,
		domain.CauseLocalSupplyCredit, domain.CauseLocalSupplyCapacity,
		domain.CauseSuspectedQuota, domain.CausePossibleQuota,
		domain.CauseModelSupply, domain.CausePoolExhausted,
		domain.CauseFamilyPrecursor, domain.CauseFamilyOutage,
		domain.CauseProviderOutage, domain.CauseProxyEgress,
		domain.CauseAuthFailure, domain.CauseLatencyDegradation:
		return true
	default:
		return false
	}
}

func effectiveUserImpact(p domain.Phenomenon) int64 {
	if p.HasExactImpact {
		return p.UserVisibleAffectedUsers
	}
	if p.EntityKind == "provider" && p.FailoverRescue && p.RescuedRatio >= 0.99 {
		return 0
	}
	return p.AffectedUsers
}

func isRescuedSupplyOnly(p domain.Phenomenon) bool {
	if p.EntityKind != "provider" {
		return false
	}
	if p.HasExactImpact {
		return p.UserVisibleAffectedUsers == 0 &&
			(p.FailoverRescue || p.RescuedRatio >= 0.99 || p.FailedRequests == 0 || (p.ConfirmedFact && p.EligibleRequests == 0))
	}
	return (p.FailoverRescue && (p.RescuedRatio >= 0.95 || p.AffectedUsers == 0)) ||
		(p.ConfirmedFact && p.EligibleRequests == 0 && p.FailedRequests == 0)
}

func classifyImpactTier(p domain.Phenomenon) string {
	if isRescuedSupplyOnly(p) {
		return "rescued"
	}
	return "penetrating"
}

func classifyPrevalence(p domain.Phenomenon) (level string, score float64, impactDomain string) {
	switch p.Cause {
	case domain.CauseLatencyDegradation:
		impactDomain = "latency"
	case domain.CauseQuotaConfirmed, domain.CauseSuspectedQuota, domain.CausePossibleQuota,
		domain.CauseLocalSupplyCredit, domain.CauseLocalSupplyCapacity:
		impactDomain = "quota"
	case domain.CauseBalanceZero, domain.CauseBalancePaused:
		impactDomain = "cost"
	case domain.CauseAuthFailure:
		impactDomain = "auth"
	default:
		impactDomain = "experience"
	}

	if isRescuedSupplyOnly(p) {
		level = "rescued"
		raw := math.Max(14.0, math.Min(42.0, p.SupplyRisk*0.42))
		if p.ConfirmedFact {
			raw = math.Min(44.0, raw+4.0)
		}
		return level, round1(raw), impactDomain
	}

	u := effectiveUserImpact(p)

	// Structural supply faults remain visible as "localized" even at 1 user (they indicate real
	// channel/pool breakage, not a user script bug), while never being inflated to "widespread".
	isStructuralSupplyFault := p.EntityKind == "family" ||
		p.Cause == domain.CausePoolExhausted ||
		p.Cause == domain.CauseModelSupply ||
		p.Cause == domain.CauseProxyEgress ||
		p.Cause == domain.CauseFamilyOutage ||
		p.Cause == domain.CauseFamilyPrecursor ||
		p.ConfirmedFact ||
		(isSupplyCause(p.Cause) && p.FailedRequests >= 10 && p.FailureRatio >= 0.30)

	isIsolated := p.SingleUserLoop ||
		p.Cause == domain.CauseCallerQuotaOrBilling ||
		(!isStructuralSupplyFault && u <= 1)

	switch {
	case isIsolated:
		level = "isolated"
	case (!p.FailoverRescue || p.HasExactImpact) && (u >= 10 ||
		(u >= 5 && (p.FailureRatio >= 0.40 ||
			p.Cause == domain.CauseModelSupply ||
			p.Cause == domain.CauseProxyEgress ||
			p.Cause == domain.CausePoolExhausted ||
			p.Cause == domain.CauseFamilyOutage)) ||
		(p.Cause == domain.CauseProxyEgress && p.AffectedOrgs >= 2)):
		level = "widespread"
	case (u >= 3 && p.DominantUserShare < 0.80) ||
		(u >= 2 && (p.Cause == domain.CausePoolExhausted ||
			p.Cause == domain.CauseFamilyOutage ||
			p.Cause == domain.CauseModelSupply ||
			p.FailureRatio >= 0.50)):
		level = "frequent"
	default:
		level = "localized"
	}

	base := p.HotScore
	if p.FailoverRescue {
		base = math.Max(p.HotScore, p.SupplyRisk*0.60)
	}
	if p.Cause == domain.CauseFamilyOutage || p.Cause == domain.CausePoolExhausted {
		switch {
		case u >= 5:
			base = math.Max(base, 82.0)
		case u >= 3:
			base = math.Max(base, 72.0)
		case u == 2:
			base = math.Max(base, 60.0)
		default:
			base = math.Max(base, 46.0)
		}
	} else if p.Cause == domain.CauseFamilyPrecursor {
		base = math.Max(base, 54.0)
	}
	userBoost := math.Min(24.0, float64(u)*2.2)
	raw := base*0.78 + userBoost
	if isIsolated {
		raw = math.Min(raw, 25.0)
	}
	if raw < 0 {
		raw = 0
	}
	if raw > 100 {
		raw = 100
	}
	score = round1(raw)
	return level, score, impactDomain
}

func buildRankedIssues(active []domain.Phenomenon) []domain.Phenomenon {
	type entityKey struct{ kind, ref, model, scope string }
	byEntity := make(map[entityKey]domain.Phenomenon, len(active))
	seen := make(map[string]bool, len(active))

	preferOver := func(cand, cur domain.Phenomenon) bool {
		if cand.ConfirmedFact != cur.ConfirmedFact {
			return cand.ConfirmedFact
		}
		if (cand.Lifecycle == domain.LifecycleDegraded) != (cur.Lifecycle == domain.LifecycleDegraded) {
			return cand.Lifecycle == domain.LifecycleDegraded
		}
		if !cand.UpdatedAt.Equal(cur.UpdatedAt) {
			return cand.UpdatedAt.After(cur.UpdatedAt)
		}
		return cand.PrevalenceScore > cur.PrevalenceScore
	}

	for _, p := range active {
		if p.Lifecycle == domain.LifecycleResolved || seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		if p.PrevalenceLevel == "" {
			p.PrevalenceLevel, p.PrevalenceScore, p.ImpactDomain = classifyPrevalence(p)
		}
		if p.ImpactTier == "" {
			p.ImpactTier = classifyImpactTier(p)
		}
		ek := entityKey{
			kind:  p.EntityKind,
			ref:   p.EntityRef,
			model: p.ModelRef,
			scope: domain.PhenomenonEntityScope(p.EntityKind, p.Cause),
		}
		if cur, exists := byEntity[ek]; !exists || preferOver(p, cur) {
			byEntity[ek] = p
		}
	}

	ranked := make([]domain.Phenomenon, 0, len(byEntity))
	for _, p := range byEntity {
		ranked = append(ranked, p)
	}
	sort.Slice(ranked, func(i, j int) bool {
		pi := ranked[i].ImpactTier != "rescued"
		pj := ranked[j].ImpactTier != "rescued"
		if pi != pj {
			return pi
		}
		if ranked[i].PrevalenceScore != ranked[j].PrevalenceScore {
			return ranked[i].PrevalenceScore > ranked[j].PrevalenceScore
		}
		ui, uj := effectiveUserImpact(ranked[i]), effectiveUserImpact(ranked[j])
		if ui != uj {
			return ui > uj
		}
		if ranked[i].FailedRequests != ranked[j].FailedRequests {
			return ranked[i].FailedRequests > ranked[j].FailedRequests
		}
		return ranked[i].ID < ranked[j].ID
	})
	return nonNilSlice(ranked)
}

func (s *Server) handleKline(w http.ResponseWriter, r *http.Request, _ string) {
	ctx := r.Context()
	now := time.Now().UTC()

	model := strings.TrimSpace(r.URL.Query().Get("model"))
	family := domain.CanonicalModelFamily(r.URL.Query().Get("family"))
	provider := strings.TrimSpace(r.URL.Query().Get("provider"))
	rangeParam := strings.TrimSpace(r.URL.Query().Get("range"))
	if rangeParam == "" {
		rangeParam = "24h"
	}
	metric := strings.TrimSpace(r.URL.Query().Get("metric"))
	if metric == "" {
		metric = "failure"
	}

	var lookback, interval time.Duration
	var prefer5m bool
	switch rangeParam {
	case "15m":
		lookback = 15 * time.Minute
		interval = time.Minute
	case "1h":
		lookback = time.Hour
		interval = 5 * time.Minute
	case "6h":
		lookback = 6 * time.Hour
		interval = 15 * time.Minute
	case "24h":
		lookback = 24 * time.Hour
		interval = time.Hour
		prefer5m = true
	case "7d":
		lookback = 7 * 24 * time.Hour
		interval = 6 * time.Hour
		prefer5m = true
	case "14d":
		lookback = 14 * 24 * time.Hour
		interval = 12 * time.Hour
		prefer5m = true
	case "30d":
		lookback = 30 * 24 * time.Hour
		interval = 24 * time.Hour
		prefer5m = true
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported range (want 15m, 1h, 6h, 24h, 7d, 14d, or 30d)"})
		return
	}

	switch metric {
	case "failure", "latency", "cache", "rpm":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported metric (want failure, latency, cache, or rpm)"})
		return
	}

	from := now.Add(-lookback)
	to := now.Add(time.Minute)

	// Select primary grain and optional supplementary grain without ever double-counting across grains.
	var primaryGrain, suppGrain domain.Grain
	if provider != "" {
		if metric == "cache" {
			primaryGrain = domain.GrainRequestModelProvider
			suppGrain = domain.GrainAttemptModelProvider
		} else {
			primaryGrain = domain.GrainAttemptModelProvider
			suppGrain = domain.GrainRequestModelProvider
		}
	} else {
		primaryGrain = domain.GrainRequestModel
		suppGrain = domain.GrainAttemptModelProvider
	}

	primaryRaw, primary5mCutoff := s.loadKlineBuckets(ctx, primaryGrain, from, to, prefer5m)
	primaryBuckets := filterBuckets(primaryRaw, model, provider, family)
	usedFallbackGrain := false
	if len(primaryBuckets) == 0 && suppGrain != "" {
		suppPrimaryRaw, suppCutoff := s.loadKlineBuckets(ctx, suppGrain, from, to, prefer5m)
		primaryBuckets = filterBuckets(suppPrimaryRaw, model, provider, family)
		primary5mCutoff = suppCutoff
		usedFallbackGrain = true
	}

	var suppBuckets []domain.TrafficBucket
	if !usedFallbackGrain && suppGrain != "" {
		suppRaw, _ := s.loadKlineBuckets(ctx, suppGrain, from, to, prefer5m)
		suppBuckets = filterBuckets(suppRaw, model, provider, family)
	}

	candles := buildKlineCandles(primaryBuckets, suppBuckets, interval, metric, primaryGrain, usedFallbackGrain, primary5mCutoff, now)
	baseline := computeKlineBaseline(candles, metric)
	hasCacheData := bucketsHaveCacheData(primaryBuckets) || bucketsHaveCacheData(suppBuckets)

	provName := ""
	if provider != "" {
		provName = resolveProviderName(provider, s.providerNameMap(ctx))
	}

	respModel := model
	if respModel == "" && family != "" {
		respModel = "family:" + family
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"model":            respModel,
		"family":           family,
		"provider":         provider,
		"provider_name":    provName,
		"range":            rangeParam,
		"metric":           metric,
		"interval_seconds": int64(interval.Seconds()),
		"from":             from,
		"to":               now,
		"baseline":         baseline,
		"has_cache_data":   hasCacheData,
		"candles":          nonNilSlice(candles),
	})
}

// loadKlineBuckets loads buckets and returns tailFrom: any bucket with BucketAt < tailFrom is a 5m bucket
// (span 5m); any bucket with BucketAt >= tailFrom (or when tailFrom.IsZero()) is a 1m bucket (span 1m).
func (s *Server) loadKlineBuckets(ctx context.Context, grain domain.Grain, from, to time.Time, prefer5m bool) ([]domain.TrafficBucket, time.Time) {
	if prefer5m {
		b5, _ := s.store.ListTrafficBuckets5m(ctx, s.sourceID, grain, from, to)
		if len(b5) > 0 {
			// Append strictly newer 1m buckets past the latest 5m slot so the newest candle stays live without double-counting.
			latest5m := b5[len(b5)-1].BucketAt.UTC()
			tailFrom := latest5m.Add(5 * time.Minute)
			if tailFrom.Before(to) {
				b1Tail, _ := s.store.ListTrafficBuckets1m(ctx, s.sourceID, grain, tailFrom, to)
				if len(b1Tail) > 0 {
					b5 = append(b5, b1Tail...)
				}
			}
			return b5, tailFrom
		}
		b1, _ := s.store.ListTrafficBuckets1m(ctx, s.sourceID, grain, from, to)
		return b1, time.Time{}
	}
	b1, _ := s.store.ListTrafficBuckets1m(ctx, s.sourceID, grain, from, to)
	if len(b1) > 0 {
		return b1, time.Time{}
	}
	b5, _ := s.store.ListTrafficBuckets5m(ctx, s.sourceID, grain, from, to)
	if len(b5) > 0 {
		latest5m := b5[len(b5)-1].BucketAt.UTC()
		return b5, latest5m.Add(5 * time.Minute)
	}
	return b5, time.Time{}
}

func filterBuckets(buckets []domain.TrafficBucket, model, provider, family string) []domain.TrafficBucket {
	if model == "" && provider == "" && family == "" {
		return buckets
	}
	wantFam := strings.ToLower(strings.TrimSpace(family))
	out := make([]domain.TrafficBucket, 0, len(buckets))
	for _, b := range buckets {
		if model != "" && b.ModelRef != model {
			continue
		}
		if provider != "" && b.ProviderRef != provider {
			continue
		}
		if wantFam != "" && strings.ToLower(domain.ModelFamily(b.ModelRef)) != wantFam {
			continue
		}
		out = append(out, b)
	}
	return out
}

func buildKlineCandles(
	primary []domain.TrafficBucket,
	supp []domain.TrafficBucket,
	interval time.Duration,
	metric string,
	primaryGrain domain.Grain,
	usedFallback bool,
	fiveMinCutoff time.Time,
	now time.Time,
) []klineCandle {
	if len(primary) == 0 {
		return []klineCandle{}
	}

	subSpanMin := func(ts time.Time) float64 {
		if !fiveMinCutoff.IsZero() && ts.UTC().Before(fiveMinCutoff) {
			return 5.0
		}
		return 1.0
	}

	type subPoint struct {
		ts      time.Time
		spanMin float64
		b       domain.TrafficBucket
	}

	// Fold rows sharing the exact sub-bucket timestamp first (needed when model=="" or provider=="").
	bySubTS := make(map[int64]*domain.TrafficBucket)
	for _, b := range primary {
		tsKey := b.BucketAt.UTC().Unix()
		dst := bySubTS[tsKey]
		if dst == nil {
			cp := b
			if len(b.TTFTHistogram) > 0 {
				cp.TTFTHistogram = append([]int64(nil), b.TTFTHistogram...)
			}
			if len(b.LatencyHistogram) > 0 {
				cp.LatencyHistogram = append([]int64(nil), b.LatencyHistogram...)
			}
			bySubTS[tsKey] = &cp
		} else {
			mergeTrafficBucketInto(dst, b)
		}
	}

	subs := make([]subPoint, 0, len(bySubTS))
	for _, b := range bySubTS {
		ts := b.BucketAt.UTC()
		subs = append(subs, subPoint{ts: ts, spanMin: subSpanMin(ts), b: *b})
	}
	sort.Slice(subs, func(i, j int) bool { return subs[i].ts.Before(subs[j].ts) })

	// Index supplementary grain per candle slot (for supplier credits, rescued count, cache hit, or latency fallback).
	suppBySlot := make(map[int64]*domain.TrafficBucket)
	for _, b := range supp {
		slotKey := b.BucketAt.UTC().Truncate(interval).Unix()
		dst := suppBySlot[slotKey]
		if dst == nil {
			cp := b
			if len(b.TTFTHistogram) > 0 {
				cp.TTFTHistogram = append([]int64(nil), b.TTFTHistogram...)
			}
			if len(b.LatencyHistogram) > 0 {
				cp.LatencyHistogram = append([]int64(nil), b.LatencyHistogram...)
			}
			suppBySlot[slotKey] = &cp
		} else {
			mergeTrafficBucketInto(dst, b)
		}
	}

	// Also build supplementary sub-points for latency fallback when metric=="latency" on request_model without dur histogram.
	suppSubByTS := make(map[int64]*domain.TrafficBucket)
	if metric == "latency" && !usedFallback && len(supp) > 0 {
		for _, b := range supp {
			tsKey := b.BucketAt.UTC().Unix()
			dst := suppSubByTS[tsKey]
			if dst == nil {
				cp := b
				if len(b.LatencyHistogram) > 0 {
					cp.LatencyHistogram = append([]int64(nil), b.LatencyHistogram...)
				}
				suppSubByTS[tsKey] = &cp
			} else {
				dst.LatencyHistogram = mergeLatencyHist(dst.LatencyHistogram, b.LatencyHistogram)
			}
		}
	}

	type candleAcc struct {
		slotTS     time.Time
		coveredMin float64
		hasVal     bool
		open       float64
		high       float64
		low        float64
		close      float64
		agg        domain.TrafficBucket
	}

	slots := make(map[int64]*candleAcc)
	for _, sp := range subs {
		slotTS := sp.ts.Truncate(interval)
		slotKey := slotTS.Unix()
		ca := slots[slotKey]
		if ca == nil {
			ca = &candleAcc{
				slotTS: slotTS,
				agg: domain.TrafficBucket{
					ClientCostUnits:         domain.ZeroUnits,
					SupplierCostUnits:       domain.ZeroUnits,
					FailedSupplierCostUnits: domain.ZeroUnits,
				},
			}
			slots[slotKey] = ca
		}

		var val float64
		recordVal := true
		switch metric {
		case "failure":
			val = roundRatio4(sp.b.FailureRatio())
		case "latency":
			p95 := domain.EstimatePercentileMs(sp.b.LatencyHistogram, 0.95)
			if p95 == 0 {
				if sb := suppSubByTS[sp.ts.Unix()]; sb != nil {
					p95 = domain.EstimatePercentileMs(sb.LatencyHistogram, 0.95)
				}
			}
			if p95 == 0 {
				p95 = domain.EstimatePercentileMs(sp.b.TTFTHistogram, 0.95)
			}
			val = float64(p95)
		case "cache":
			if !sp.b.HasCacheData() {
				recordVal = false
			} else {
				val = roundRatio4(sp.b.CacheHitRatio())
			}
		case "rpm":
			val = round1(float64(sp.b.Eligible) / sp.spanMin)
		}

		ca.coveredMin += sp.spanMin

		if recordVal {
			if !ca.hasVal {
				ca.hasVal = true
				ca.open = val
				ca.high = val
				ca.low = val
				ca.close = val
			} else {
				if val > ca.high {
					ca.high = val
				}
				if val < ca.low {
					ca.low = val
				}
				ca.close = val
			}
		}
		mergeTrafficBucketInto(&ca.agg, sp.b)
	}

	out := make([]klineCandle, 0, len(slots))
	for slotKey, ca := range slots {
		sb := suppBySlot[slotKey]

		rescued := ca.agg.Rescued
		supUnits := ca.agg.SupplierCostUnits
		failSupUnits := ca.agg.FailedSupplierCostUnits
		emptyOut := ca.agg.EmptyOutput
		p95Ms := domain.EstimatePercentileMs(ca.agg.LatencyHistogram, 0.95)
		cacheHit := ca.agg.CacheHitRatio()
		candleHasCache := ca.agg.HasCacheData()

		if sb != nil {
			if rescued == 0 && sb.Rescued > 0 {
				rescued = sb.Rescued
			}
			if (primaryGrain == domain.GrainRequestModel || primaryGrain == domain.GrainRequestModelProvider) && !usedFallback {
				supUnits = sb.SupplierCostUnits
				failSupUnits = sb.FailedSupplierCostUnits
			} else if supUnits == "" || supUnits == domain.ZeroUnits {
				supUnits = sb.SupplierCostUnits
				failSupUnits = sb.FailedSupplierCostUnits
			}
			if emptyOut == 0 && sb.EmptyOutput > 0 {
				emptyOut = sb.EmptyOutput
			}
			if p95Ms == 0 {
				p95Ms = domain.EstimatePercentileMs(sb.LatencyHistogram, 0.95)
			}
			if !candleHasCache && sb.HasCacheData() {
				cacheHit = sb.CacheHitRatio()
				candleHasCache = true
			}
		}
		if p95Ms == 0 {
			p95Ms = domain.EstimatePercentileMs(ca.agg.TTFTHistogram, 0.95)
		}
		if metric == "cache" && !ca.hasVal && candleHasCache {
			v := finiteFloat(roundRatio4(cacheHit))
			ca.open, ca.high, ca.low, ca.close = v, v, v, v
			ca.hasVal = true
		}
		denomMin := interval.Minutes()
		if ca.slotTS.Add(interval).After(now) {
			covered := ca.coveredMin
			elapsed := now.Sub(ca.slotTS).Minutes()
			if elapsed > covered {
				covered = elapsed
			}
			if covered < 1.0 {
				covered = 1.0
			}
			if covered < denomMin {
				denomMin = covered
			}
		}
		if denomMin < 1.0 {
			denomMin = 1.0
		}
		slotRPM := round1(float64(ca.agg.Eligible) / denomMin)

		if interval >= time.Hour || metric == "rpm" {
			var aggClose float64
			hasAgg := false
			switch metric {
			case "failure":
				aggClose = finiteFloat(roundRatio4(ca.agg.FailureRatio()))
				hasAgg = true
			case "cache":
				if candleHasCache {
					aggClose = finiteFloat(roundRatio4(cacheHit))
					hasAgg = true
				}
			case "latency":
				aggClose = finiteFloat(float64(p95Ms))
				hasAgg = true
			case "rpm":
				aggClose = slotRPM
				hasAgg = true
			}
			if hasAgg {
				if !ca.hasVal {
					ca.open, ca.high, ca.low, ca.close = aggClose, aggClose, aggClose, aggClose
					ca.hasVal = true
				} else {
					ca.close = aggClose
					if ca.close < ca.low {
						ca.low = ca.close
					}
					if ca.close > ca.high {
						ca.high = ca.close
					}
				}
			}
		}

		out = append(out, klineCandle{
			TS:                ca.slotTS,
			Open:              finiteFloat(ca.open),
			High:              finiteFloat(ca.high),
			Low:               finiteFloat(ca.low),
			Close:             finiteFloat(ca.close),
			Requests:          ca.agg.Eligible,
			RPM:               slotRPM,
			Failed:            ca.agg.Failed,
			AffectedUsers:     ca.agg.AffectedUsers,
			Rescued:           rescued,
			SupplierCredits:   supUnits.FormatCredits(2),
			P95Ms:             p95Ms,
			CacheHitRatio:     finiteFloat(roundRatio4(cacheHit)),
			HasCacheData:      candleHasCache,
			AuthFailed:        ca.agg.AuthFailed,
			UpstreamLimited:   ca.agg.UpstreamLimited,
			Upstream5xx:       ca.agg.Upstream5xx,
			Interrupted:       ca.agg.Interrupted,
			EmptyOutput:       emptyOut,
			WastedFailCredits: failSupUnits.FormatCredits(2),
		})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].TS.Before(out[j].TS) })
	return out
}

func mergeTrafficBucketInto(dst *domain.TrafficBucket, src domain.TrafficBucket) {
	dst.Eligible += src.Eligible
	dst.Succeeded += src.Succeeded
	dst.Failed += src.Failed
	dst.Excluded += src.Excluded
	dst.UnknownHealth += src.UnknownHealth
	if src.AffectedUsers > dst.AffectedUsers {
		dst.AffectedUsers = src.AffectedUsers
	}
	if src.AffectedOrgs > dst.AffectedOrgs {
		dst.AffectedOrgs = src.AffectedOrgs
	}
	dst.LargestUserFailures += src.LargestUserFailures
	dst.AuthFailed += src.AuthFailed
	dst.PaymentFailed += src.PaymentFailed
	dst.UpstreamLimited += src.UpstreamLimited
	dst.LocalSupplyLimited += src.LocalSupplyLimited
	dst.LocalCallerLimited += src.LocalCallerLimited
	dst.Upstream5xx += src.Upstream5xx
	dst.TransportFailed += src.TransportFailed
	dst.TimedOut += src.TimedOut
	dst.Interrupted += src.Interrupted
	dst.EmptyOutput += src.EmptyOutput
	dst.FallbackCount += src.FallbackCount
	dst.AttemptFaultRequests += src.AttemptFaultRequests
	dst.Rescued += src.Rescued
	dst.Exhausted += src.Exhausted
	dst.InputTokens += src.InputTokens
	dst.OutputTokens += src.OutputTokens
	dst.ClientCostUnits = domain.AddUnits(dst.ClientCostUnits, src.ClientCostUnits)
	dst.SupplierCostUnits = domain.AddUnits(dst.SupplierCostUnits, src.SupplierCostUnits)
	dst.FailedSupplierCostUnits = domain.AddUnits(dst.FailedSupplierCostUnits, src.FailedSupplierCostUnits)
	dst.UnknownCostCount += src.UnknownCostCount
	dst.CacheReadTokens += src.CacheReadTokens
	dst.CacheWriteTokens += src.CacheWriteTokens
	dst.CacheTheoreticalTokens += src.CacheTheoreticalTokens
	dst.TPSMilliSum += src.TPSMilliSum
	dst.TPSCount += src.TPSCount
	dst.TTFTHistogram = mergeLatencyHist(dst.TTFTHistogram, src.TTFTHistogram)
	dst.LatencyHistogram = mergeLatencyHist(dst.LatencyHistogram, src.LatencyHistogram)
}

func calcCacheHitRatio(readTok, writeTok, theoTok, inputTok int64) float64 {
	if theoTok > 0 {
		r := float64(readTok) / float64(theoTok)
		if r > 1 {
			return 1
		}
		if r < 0 {
			return 0
		}
		return r
	}
	denom := readTok + inputTok + writeTok
	if readTok > 0 && denom > 0 {
		r := float64(readTok) / float64(denom)
		if r > 1 {
			return 1
		}
		return r
	}
	return 0
}

func calcAvgTPS(tpsMilliSum, tpsCount int64) float64 {
	if tpsCount <= 0 || tpsMilliSum <= 0 {
		return 0
	}
	return float64(tpsMilliSum) / float64(tpsCount) / 1000.0
}

func round1(v float64) float64 {
	return finiteFloat(math.Round(v*10) / 10)
}

func finiteFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func histHasSamples(hist []int64) bool {
	for _, c := range hist {
		if c > 0 {
			return true
		}
	}
	return false
}

func bucketsHaveCacheData(buckets []domain.TrafficBucket) bool {
	for _, b := range buckets {
		if b.HasCacheData() {
			return true
		}
	}
	return false
}

func computeKlineBaseline(candles []klineCandle, metric string) float64 {
	if len(candles) == 0 {
		return 0
	}
	vals := make([]float64, 0, len(candles))
	for _, c := range candles {
		if metric == "cache" && !c.HasCacheData {
			continue
		}
		vals = append(vals, finiteFloat(c.Close))
	}
	if len(vals) == 0 {
		return 0
	}
	sort.Float64s(vals)
	mid := len(vals) / 2
	var med float64
	if len(vals)%2 == 1 {
		med = vals[mid]
	} else {
		med = (vals[mid-1] + vals[mid]) / 2.0
	}
	if metric == "latency" {
		return finiteFloat(math.Round(med))
	}
	if metric == "rpm" {
		return round1(med)
	}
	return finiteFloat(roundRatio4(med))
}
