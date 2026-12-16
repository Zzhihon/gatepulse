package detector

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
)

// EvalInput bundles one evaluation cycle's normalized facts from all active adapters and store state.
type EvalInput struct {
	Now            time.Time
	SourceID       string
	ReqModel1m     []domain.TrafficBucket // last 35m per-minute request_model buckets (5m live + 30m baseline)
	AttemptProv1m  []domain.TrafficBucket // last 35m per-minute attempt_model_provider buckets
	AttemptKey1m   []domain.TrafficBucket // last 35m per-minute attempt_model_key buckets
	RollingPoolUse map[string]domain.Units
	Supply         *domain.SupplySnapshot
	ErrorSummary   []domain.ErrorSignature
	Metrics        domain.MetricEvidence
	LogEvidence    []domain.LogEvidence
	Profiles       map[string]domain.SubscriptionProfile // pool_id -> profile
	Baselines      map[string]domain.QuotaBaseline       // pool_id -> latest baseline
	Silences       []domain.SilenceRule
	ExistingActive map[string]domain.Phenomenon // fingerprint -> active phenomenon
	RecentResolved map[string]domain.Phenomenon // fingerprint -> resolved within 30m
	Impact5m       []domain.Impact5mRow         // optional exact 5m deduplicated user/org impact
}

// EvalOutput holds updated phenomena, timeline events, newly detected cliff candidates,
// and live model-family supply elasticity rollups.
type EvalOutput struct {
	Phenomena    []domain.Phenomenon
	Events       []domain.PhenomenonEvent
	CliffSamples []domain.CliffSample
	FamilyHealth []domain.FamilyHealthRow
}

// Evaluate runs the deterministic phenomenon state machine and 6-cause classifier.
func Evaluate(in EvalInput) EvalOutput {
	now := in.Now.UTC()
	var out EvalOutput
	seenFP := make(map[string]bool)
	handledActiveIDs := make(map[string]bool)
	impactIdx := domain.BuildImpact5mIndex(in.Impact5m)

	// Index existing active phenomena by canonical entity slot so legacy multi-cause-family
	// duplicates on the same entity (e.g. quota_supply + upstream_availability + degradation on
	// the same provider x model) consolidate cleanly into a single live phenomenon.
	activeBySlot := indexActiveByEntitySlot(in.ExistingActive)

	// Index supply keys and provider names (including providers with 0 active keys)
	keysByProvider := make(map[string][]domain.SupplyKeyState)
	provNameByRef := in.Supply.ProviderNameMap()
	if in.Supply != nil {
		for _, k := range in.Supply.Keys {
			keysByProvider[k.ProviderRef] = append(keysByProvider[k.ProviderRef], k)
		}
	}

	// Build 5m & 30m baseline aggregates for attempt_model_provider
	type mpKey struct{ model, prov string }
	now5mCut := now.Add(-5 * time.Minute)
	baseStartCut := now.Add(-35 * time.Minute)

	mpNow := make(map[mpKey]*aggBucket)
	mpBase := make(map[mpKey]*aggBucket)
	mpEarlyBase := make(map[mpKey]*aggBucket) // [t-35m, t-15m) resists self-contamination during 6-15m ongoing cliffs
	earlyEndCut := now.Add(-15 * time.Minute)
	modelPeers := make(map[string]map[string]*aggBucket)     // model -> provider -> 5m agg
	modelPeersBase := make(map[string]map[string]*aggBucket) // model -> provider -> 30m agg (warm standby awareness)
	provModels := make(map[string]map[string]*aggBucket)     // provider -> model -> 5m agg

	for _, b := range in.AttemptProv1m {
		k := mpKey{model: b.ModelRef, prov: b.ProviderRef}
		if !b.BucketAt.Before(now5mCut) {
			addBucket(mpNow, k, b)
			if modelPeers[b.ModelRef] == nil {
				modelPeers[b.ModelRef] = make(map[string]*aggBucket)
			}
			addBucketStr(modelPeers[b.ModelRef], b.ProviderRef, b)
			if provModels[b.ProviderRef] == nil {
				provModels[b.ProviderRef] = make(map[string]*aggBucket)
			}
			addBucketStr(provModels[b.ProviderRef], b.ModelRef, b)
		} else if !b.BucketAt.Before(baseStartCut) {
			addBucket(mpBase, k, b)
			if modelPeersBase[b.ModelRef] == nil {
				modelPeersBase[b.ModelRef] = make(map[string]*aggBucket)
			}
			addBucketStr(modelPeersBase[b.ModelRef], b.ProviderRef, b)
			if b.BucketAt.Before(earlyEndCut) {
				addBucket(mpEarlyBase, k, b)
			}
		}
	}

	// Also index attempt_model_key 5m sibling models per provider
	for _, b := range in.AttemptKey1m {
		if !b.BucketAt.Before(now5mCut) {
			if provModels[b.ProviderRef] == nil {
				provModels[b.ProviderRef] = make(map[string]*aggBucket)
			}
			addBucketStr(provModels[b.ProviderRef], b.ModelRef, b)
		}
	}

	// Build 5m & 30m baseline request_model aggregates for UX, TTFT slope, pool exhaustion, and family health
	reqModel5m := make(map[string]*aggBucket)
	reqModelBase := make(map[string]*aggBucket)
	reqModelEarlyBase := make(map[string]*aggBucket)
	for _, b := range in.ReqModel1m {
		if !b.BucketAt.Before(now5mCut) {
			addBucketStr(reqModel5m, b.ModelRef, b)
		} else if !b.BucketAt.Before(baseStartCut) {
			addBucketStr(reqModelBase, b.ModelRef, b)
			if b.BucketAt.Before(earlyEndCut) {
				addBucketStr(reqModelEarlyBase, b.ModelRef, b)
			}
		}
	}

	// Index error summaries by (provider, model)
	errByMP := make(map[mpKey][]domain.ErrorSignature)
	for _, es := range in.ErrorSummary {
		k := mpKey{model: es.ModelRef, prov: es.ProviderRef}
		errByMP[k] = append(errByMP[k], es)
	}

	// --- Pass 0: Model-family health & supply elasticity (early warning + outage) ---
	familyHealth, familyAgg5m := computeFamilyHealthFromAgg(
		now, reqModel5m, reqModelBase, reqModelEarlyBase, modelPeers, modelPeersBase, keysByProvider, in.Metrics, impactIdx, nil,
	)
	out.FamilyHealth = familyHealth
	familyHealthByName := make(map[string]domain.FamilyHealthRow, len(familyHealth))
	for idx := range out.FamilyHealth {
		f := out.FamilyHealth[idx]
		familyHealthByName[f.Family] = f

		isFamilyOutage := (f.Eligible5m >= 15 && f.FailureRatio5m >= 0.20 && f.Failed5m >= 8) ||
			f.Exhausted5m >= 5 ||
			(f.Eligible5m >= 15 && f.ActiveProviders >= 2 && f.DegradedProviders >= 2 && f.ElasticityRatio <= 0.40 && (f.Failed5m >= 5 || f.Status == "outage"))
		// Zero-failure single-channel elasticity precursors stay on the top FamilyHealthStrip;
		// only emit a family leaderboard phenomenon when real request-level failure, 20002,
		// multi-channel degradation, or family-wide TTFT slope jump occurs.
		hasFamilyLeaderboardSignal := familyHasLeaderboardPrecursorSignal(f)
		isFamilyPrecursor := !isFamilyOutage && f.Status == "precursor" && f.Eligible5m >= 15 && hasFamilyLeaderboardSignal

		if !isFamilyOutage && !isFamilyPrecursor {
			continue
		}

		famAgg := familyAgg5m[f.Family]
		if famAgg == nil {
			famAgg = &aggBucket{supplierCost: domain.ZeroUnits}
		}
		// Build a clean family-level primary bucket using non-caller failures so caller quotas never pollute family severity
		primaryFam := *famAgg
		primaryFam.eligible = f.Eligible5m
		primaryFam.failed = f.Failed5m
		primaryFam.exhausted = f.Exhausted5m
		primaryFam.affectedUsers = f.AffectedUsers5m
		primaryFam.localCallerLim = 0

		cause := domain.CauseFamilyPrecursor
		conf := domain.ConfidenceObserved
		score := 68
		if isFamilyOutage {
			cause = domain.CauseFamilyOutage
			conf = domain.ConfidenceSuspected
			if f.Exhausted5m >= 5 {
				conf = domain.ConfidenceConfirmed
			}
			score = 90
		}

		evItems := buildFamilyEvidence(f, isFamilyOutage)
		p, superseded, evs := transitionPhenomenon(
			in, seenFP, handledActiveIDs, activeBySlot, impactIdx, nil,
			"family", f.Family, f.Family+" 全系", "", "", "", "",
			cause, conf, score, &primaryFam, nil, evItems, nil, now,
		)
		out.Phenomena = append(out.Phenomena, superseded...)
		if p != nil {
			p.Family = f.Family
			p.IsPrecursor = cause == domain.CauseFamilyPrecursor
			if f.P95TTFTMs > 0 {
				p.P95TTFTMs = f.P95TTFTMs
				p.Headline = buildHeadline(*p)
				p.Summary = buildSummary(*p)
			}
			out.FamilyHealth[idx].ActivePhenomenonID = p.ID
			familyHealthByName[f.Family] = out.FamilyHealth[idx]
			out.Phenomena = append(out.Phenomena, *p)
			out.Events = append(out.Events, evs...)
		}
	}

	// --- Pass 1: Model-wide supply incidents (Cause C) ---
	modelWideIncident := make(map[string]bool)
	for model, peers := range modelPeers {
		var totalElig, failingElig int64
		failingProvs := 0
		var totalFaults, upstreamLike int64
		for _, agg := range peers {
			totalElig += agg.eligible
			if agg.eligible >= 10 && agg.failureRatio() >= 0.40 {
				failingProvs++
				failingElig += agg.eligible
				totalFaults += agg.failed
				upstreamLike += agg.upstream5xx + agg.timedOut + agg.interrupted + agg.transportFailed
			}
		}
		if failingProvs >= 2 && totalElig > 0 && float64(failingElig)/float64(totalElig) >= 0.60 &&
			totalFaults > 0 && float64(upstreamLike)/float64(totalFaults) >= 0.60 {
			modelWideIncident[model] = true
			rm := reqModel5m[model]
			if rm == nil {
				rm = &aggBucket{eligible: totalElig, failed: totalFaults, affectedUsers: 3}
			}
			evItems := []domain.EvidenceItem{
				{Code: "multi_provider_fault", Title: "多供应商同步故障", Detail: fmt.Sprintf("%d 个独立供应商同时高失败，覆盖该模型 %.0f%% 流量", failingProvs, 100*float64(failingElig)/float64(totalElig)), Passed: true, Points: 60},
				{Code: "upstream_5xx_or_timeout", Title: "错误以 5xx/超时为主", Detail: fmt.Sprintf("占失败比例 %.0f%%", 100*float64(upstreamLike)/float64(totalFaults)), Passed: true, Points: 30},
			}
			p, superseded, evs := transitionPhenomenon(
				in, seenFP, handledActiveIDs, activeBySlot, impactIdx, nil,
				"model", model, model, model, "", "", "",
				domain.CauseModelSupply, domain.ConfidenceSuspected, 85, rm, nil, evItems, nil, now,
			)
			out.Phenomena = append(out.Phenomena, superseded...)
			if p != nil {
				out.Phenomena = append(out.Phenomena, *p)
				out.Events = append(out.Events, evs...)
			}
		}
	}

	// --- Pass 1B: Gateway Pool Exhaustion (20002 / unassigned 503 restarting) ---
	poolExhaustedModels := make(map[string]bool)
	for model, rm := range reqModel5m {
		var attemptProvFailed int64
		for _, pAgg := range modelPeers[model] {
			attemptProvFailed += pAgg.failed
		}
		nonCallerFail := rm.nonCallerFailed()
		nonCallerRatio := 0.0
		if rm.eligible > 0 {
			nonCallerRatio = float64(nonCallerFail) / float64(rm.eligible)
		}

		var conf domain.Confidence
		var score int
		var evItems []domain.EvidenceItem
		switch {
		case rm.exhausted >= 5:
			conf = domain.ConfidenceConfirmed
			score = 95
			uShow := rm.affectedUsers
			if exM, ok := impactIdx.ByModel[model]; ok {
				uShow = exM.UnrescuedUsers
			}
			evItems = []domain.EvidenceItem{
				{
					Code:   "gateway_pool_exhausted_20002",
					Title:  "网关返回 20002 可用候选池耗尽",
					Detail: fmt.Sprintf("近 5 分钟触发 %d 次候选池耗尽（总请求 %d 次，失败 %d 次，波及 %d 人）", rm.exhausted, rm.eligible, rm.failed, uShow),
					Passed: true,
					Points: 95,
				},
			}
		case nonCallerFail >= 8 && nonCallerRatio >= 0.15 && nonCallerFail > attemptProvFailed+4 && float64(nonCallerFail-attemptProvFailed)/float64(nonCallerFail) >= 0.45:
			conf = domain.ConfidenceSuspected
			score = 80
			unassigned := nonCallerFail - attemptProvFailed
			evItems = []domain.EvidenceItem{
				{
					Code:   "gateway_unassigned_503",
					Title:  "大量请求未命中上游即被网关拒绝（503/重启/无候选）",
					Detail: fmt.Sprintf("5m 非调用方限额失败 %d 次，上游尝试仅失败 %d 次，未分配拒绝 %d 次（占比 %.0f%%）", nonCallerFail, attemptProvFailed, unassigned, 100*float64(unassigned)/float64(nonCallerFail)),
					Passed: true,
					Points: 80,
				},
			}
		default:
			continue
		}

		poolExhaustedModels[model] = true
		p, superseded, evs := transitionPhenomenon(
			in, seenFP, handledActiveIDs, activeBySlot, impactIdx, nil,
			"model", model, model, model, "", "", "",
			domain.CausePoolExhausted, conf, score, rm, rm, evItems, nil, now,
		)
		out.Phenomena = append(out.Phenomena, superseded...)
		if p != nil {
			out.Phenomena = append(out.Phenomena, *p)
			out.Events = append(out.Events, evs...)
		}
	}

	// --- Pass 2: Proxy Egress failure (Cause D) ---
	if in.Metrics.Available && in.Metrics.ProxyAttempts >= 30 && in.Metrics.ProxyFaultRatio >= 0.40 &&
		in.Metrics.ProxyAffectedCount >= 2 && (in.Metrics.DirectAttempts < 20 || in.Metrics.DirectFaultRatio <= 0.05) {
		conf := domain.ConfidenceSuspected
		evItems := []domain.EvidenceItem{
			{Code: "proxy_vs_direct", Title: "代理出口失败率显著高于直连", Detail: fmt.Sprintf("proxy 失败率 %.1f%%（%d 供应商受影响）vs direct %.1f%%", in.Metrics.ProxyFaultRatio*100, in.Metrics.ProxyAffectedCount, in.Metrics.DirectFaultRatio*100), Passed: true, Points: 65},
		}
		for _, le := range in.LogEvidence {
			if le.Kind == domain.LogKindProxyFailure && le.Count > 0 {
				conf = domain.ConfidenceConfirmed
				evItems = append(evItems, domain.EvidenceItem{
					Code: "loki_proxy_failure", Title: "Loki 命中代理出口失败日志", Detail: fmt.Sprintf("窗口内命中 %d 次 executor_upstream_proxy_failure（类型: %s）", le.Count, le.FailureKind), Passed: true, Points: 35,
				})
				break
			}
		}
		synth := &aggBucket{eligible: in.Metrics.ProxyAttempts, failed: int64(float64(in.Metrics.ProxyAttempts) * in.Metrics.ProxyFaultRatio), affectedUsers: 5, affectedOrgs: 2}
		p, superseded, evs := transitionPhenomenon(
			in, seenFP, handledActiveIDs, activeBySlot, impactIdx, nil,
			"proxy", "egress-proxy", "出站代理链路", "", "", "", "",
			domain.CauseProxyEgress, conf, 85, synth, nil, evItems, nil, now,
		)
		out.Phenomena = append(out.Phenomena, superseded...)
		if p != nil {
			out.Phenomena = append(out.Phenomena, *p)
			out.Events = append(out.Events, evs...)
		}
	}

	// --- Pass 3: Provider × Model supply & quota phenomena (Causes A, B, C-single, E) ---
	for k, cur := range mpNow {
		if modelWideIncident[k.model] {
			continue
		}
		provKeys := keysByProvider[k.prov]
		base := mpBase[k]
		if eb := mpEarlyBase[k]; eb != nil && eb.eligible >= 60 && (base == nil || eb.failureRatio() < base.failureRatio()) {
			base = eb
		}
		provDisplay := provNameByRef[k.prov]
		if provDisplay == "" {
			provDisplay = shortUUIDFallback(k.prov)
		}
		display := fmt.Sprintf("%s @ %s", k.model, provDisplay)

		// Find matching subscription profile / pool for this provider
		poolID := k.prov
		var prof *domain.SubscriptionProfile
		for _, pr := range in.Profiles {
			if pr.ProviderRef == k.prov {
				copyP := pr
				prof = &copyP
				poolID = pr.PoolID
				break
			}
		}
		var baseline *domain.QuotaBaseline
		if bl, ok := in.Baselines[poolID]; ok {
			copyB := bl
			baseline = &copyB
		}

		cause, conf, score, evItems, isCliff := classifyProviderFault(
			now, k.model, k.prov, cur, base, provKeys, modelPeers[k.model], provModels[k.prov],
			errByMP[k], prof, baseline, in.RollingPoolUse[poolID],
		)
		if cause == "" {
			continue
		}

		reqAgg := reqModel5m[k.model]
		// Use attempt-level stats for supply fault; cross-reference exact 5m impact for dual user attribution
		p, superseded, evs := transitionPhenomenon(
			in, seenFP, handledActiveIDs, activeBySlot, impactIdx, provKeys,
			"provider", k.prov, display, k.model, k.prov, firstKeyRef(provKeys), poolID,
			cause, conf, score, cur, reqAgg, evItems, errByMP[k], now,
		)
		out.Phenomena = append(out.Phenomena, superseded...)
		if p != nil {
			out.Phenomena = append(out.Phenomena, *p)
			out.Events = append(out.Events, evs...)
			if isCliff && p.Lifecycle != domain.LifecycleResolved {
				consumed := in.RollingPoolUse[poolID]
				if consumed == "" || consumed == domain.ZeroUnits {
					consumed = cur.supplierCost
				}
				profVer := int64(1)
				consMetric := "supplier_cost"
				if prof != nil {
					profVer = prof.Version
					if prof.Consumption != "" {
						consMetric = prof.Consumption
					}
				}
				out.CliffSamples = append(out.CliffSamples, domain.CliffSample{
					ID:                fmt.Sprintf("cs_%s_%d", p.EpisodeID, now.Truncate(time.Hour).Unix()),
					PoolID:            poolID,
					ProfileVersion:    profVer,
					EpisodeID:         p.EpisodeID,
					CliffStartedAt:    p.OpenedAt,
					ConsumptionMetric: consMetric,
					ConsumedAmount:    consumed,
					CoverageRatio:     1.0,
					UnknownCostRatio:  cur.unknownCostRatio(),
					HasConcurrentPeer: modelWideIncident[k.model],
					SettledReviewed:   true,
					CycleKey:          now.UTC().Format("2006-01-02"),
					CreatedAt:         now,
				})
			}
		}
	}

	// --- Pass 4: Single-user loop & caller local quota/billing (Cause F) ---
	for model, rm := range reqModel5m {
		if poolExhaustedModels[model] {
			continue
		}
		// Require meaningful single-user storm volume (>= 15 failures in 5m AND >= 10% failure ratio,
		// OR an extreme burst >= 50 failures) so healthy 1-2% background errors never clutter the feed.
		if rm.failed < 15 || (rm.failureRatio() < 0.10 && rm.failed < 50) {
			continue
		}
		// Never blame supply/upstream/pool-exhaustion errors on a single user!
		if rm.supplyFaultCount()*2 >= rm.failed {
			continue
		}
		affUsers := rm.affectedUsers
		largestFail := rm.largestUserFail
		domShare := rm.dominantUserShare()
		if exM, ok := impactIdx.ByModel[model]; ok {
			affUsers = exM.UnrescuedUsers
			largestFail = exM.LargestUserFailures
			if exM.TotalFailures > 0 && largestFail > 0 {
				domShare = float64(largestFail) / float64(exM.TotalFailures)
				if domShare > 1.0 {
					domShare = 1.0
				}
			} else if affUsers == 1 && rm.failed > 0 {
				domShare = 1.0
			}
		}
		if affUsers == 1 || domShare >= 0.80 {
			evDetail := fmt.Sprintf("受影响用户 %d 人，最大单用户占失败 %.0f%%（%d/%d 次）", affUsers, domShare*100, largestFail, rm.failed)
			if affUsers == 1 && largestFail <= 0 {
				evDetail = fmt.Sprintf("受影响用户 1 人，占全部失败 100%%（%d/%d 次）", rm.failed, rm.failed)
			}
			evItems := []domain.EvidenceItem{
				{Code: "single_user_concentration", Title: "失败高度集中于单个用户", Detail: evDetail, Passed: true, Points: 90},
			}
			cause := domain.CauseSingleUserLoop
			if rm.localCallerLim > 0 && float64(rm.localCallerLim)/float64(rm.failed) >= 0.60 {
				cause = domain.CauseCallerQuotaOrBilling
				evItems = append(evItems, domain.EvidenceItem{
					Code: "local_caller_quota", Title: "调用方触发网关本地限额或余额拒绝", Detail: fmt.Sprintf("local_quota 拦截 %d 次（不归因于上游或公共状态）", rm.localCallerLim), Passed: true, Points: 90,
				})
			}
			p, superseded, evs := transitionPhenomenon(
				in, seenFP, handledActiveIDs, activeBySlot, impactIdx, nil,
				"model", model, model, model, "", "", "",
				cause, domain.ConfidenceObserved, 70, rm, rm, evItems, nil, now,
			)
			out.Phenomena = append(out.Phenomena, superseded...)
			if p != nil {
				out.Phenomena = append(out.Phenomena, *p)
				out.Events = append(out.Events, evs...)
			}
		}
	}

	// --- Pass 5: Resolve active phenomena that have stayed healthy, refresh live metrics, or quiet-retire stale zombies ---
	for fp, active := range in.ExistingActive {
		if seenFP[fp] || handledActiveIDs[active.ID] {
			continue
		}
		// Check recovery hysteresis: traffic-verified healing OR confirmed supply recovery OR 15m quiet retirement.
		hasSample := false
		healthy := false
		recoveryNote := ""
		var livePrimary, liveReq *aggBucket
		if active.EntityKind == "family" {
			if fRow, ok := familyHealthByName[active.EntityRef]; ok {
				if fRow.Status == "healthy" && fRow.Failed5m == 0 && fRow.Exhausted5m == 0 {
					hasSample = true
					healthy = true
					recoveryNote = "0 失败且供给恢复健康"
				} else if active.Cause == domain.CauseFamilyPrecursor && !familyHasLeaderboardPrecursorSignal(fRow) && fRow.Failed5m == 0 && fRow.Exhausted5m == 0 {
					hasSample = true
					healthy = true
					recoveryNote = "0 失败且无家族级多通道/时延压力"
				} else if fRow.Eligible5m >= 10 {
					hasSample = true
					healthy = fRow.FailureRatio5m <= 0.08 && fRow.Exhausted5m < 3 && fRow.ElasticityRatio >= 0.70
					recoveryNote = "失败率 ≤ 8% 且供给弹性 ≥ 70%"
				}
				if fa := familyAgg5m[active.EntityRef]; fa != nil {
					cp := *fa
					cp.eligible = fRow.Eligible5m
					cp.failed = fRow.Failed5m
					cp.exhausted = fRow.Exhausted5m
					cp.affectedUsers = fRow.AffectedUsers5m
					cp.localCallerLim = 0
					livePrimary = &cp
				}
			}
		} else if active.EntityKind == "provider" && active.ModelRef != "" {
			if cur := mpNow[mpKey{model: active.ModelRef, prov: active.ProviderRef}]; cur != nil && cur.eligible >= 10 {
				hasSample = true
				livePrimary = cur
				liveReq = reqModel5m[active.ModelRef]
				healthy = cur.failureRatio() <= 0.05
				if active.Cause == domain.CauseLatencyDegradation {
					healthy = healthy && estimateTTFTorLatencyP95(cur) < 25000
				}
			} else if active.ConfirmedFact && active.ProviderRef != "" {
				// Disabled/suppressed keys with 0 traffic recover only when suppression/pause clears.
				stillSuppressed := hasActiveSupplyCondition(keysByProvider[active.ProviderRef], now)
				if !stillSuppressed {
					hasSample = true
					healthy = true
				}
			}
		} else if active.ModelRef != "" {
			if rm := reqModel5m[active.ModelRef]; rm != nil && rm.eligible >= 10 {
				hasSample = true
				livePrimary = rm
				liveReq = rm
				healthy = rm.failureRatio() <= 0.05 && rm.exhausted < 3
			}
		}

		if !hasSample {
			// Keep genuinely suppressed/paused confirmed supply facts active while the key remains paused in DB.
			if active.ConfirmedFact && active.ProviderRef != "" && hasActiveSupplyCondition(keysByProvider[active.ProviderRef], now) {
				continue
			}
			// Auto-retire stale/quiet zombie phenomena after 15 minutes with no new anomalous traffic.
			if now.Sub(active.UpdatedAt) >= 15*time.Minute {
				updated := active
				updated.Lifecycle = domain.LifecycleResolved
				updated.ResolutionKind = "quiet_retired"
				t := now
				updated.ResolvedAt = &t
				updated.UpdatedAt = now
				out.Phenomena = append(out.Phenomena, updated)
				out.Events = append(out.Events, domain.PhenomenonEvent{
					ID:           fmt.Sprintf("ev_%s_qret_%d", updated.ID, now.Unix()),
					PhenomenonID: updated.ID,
					EpisodeID:    updated.EpisodeID,
					Timestamp:    now,
					Kind:         "resolved",
					Summary:      "连续 15 分钟无新增异常流量（路由已切离或流量静默），自动归档为已收敛 [quiet_retired]",
				})
			}
			continue
		}
		updated := active
		updated.UpdatedAt = now
		if livePrimary != nil {
			refreshPhenomenonLiveMetrics(&updated, livePrimary, liveReq, impactIdx, keysByProvider[updated.ProviderRef])
		}
		if healthy {
			updated.ConsecutiveHealthy++
			updated.ConsecutiveAbnormal = 0
			need := 5
			if updated.Lifecycle == domain.LifecycleEmerging {
				need = 3
			}
			if updated.ConsecutiveHealthy >= need {
				updated.Lifecycle = domain.LifecycleResolved
				updated.ResolutionKind = "recovered"
				t := now
				updated.ResolvedAt = &t
				if recoveryNote == "" {
					recoveryNote = "失败率 ≤ 5%"
				}
				out.Events = append(out.Events, domain.PhenomenonEvent{
					ID:           fmt.Sprintf("ev_%s_res_%d", updated.ID, now.Unix()),
					PhenomenonID: updated.ID,
					EpisodeID:    updated.EpisodeID,
					Timestamp:    now,
					Kind:         "resolved",
					Summary:      fmt.Sprintf("连续 %d 个有效窗口恢复正常（%s），自动归档为已恢复", need, recoveryNote),
				})
			}
		} else {
			// Still in hysteresis band (e.g. 5%-15%): keep alive with freshly refreshed 5m metrics
			// instead of leaving stale numbers frozen on the leaderboard.
			updated.ConsecutiveHealthy = 0
		}
		out.Phenomena = append(out.Phenomena, updated)
	}

	return out
}

func classifyProviderFault(
	now time.Time,
	model, prov string,
	cur, base *aggBucket,
	provKeys []domain.SupplyKeyState,
	peers map[string]*aggBucket,
	siblingModels map[string]*aggBucket,
	sigs []domain.ErrorSignature,
	prof *domain.SubscriptionProfile,
	baseline *domain.QuotaBaseline,
	rollingUse domain.Units,
) (domain.CauseClass, domain.Confidence, int, []domain.EvidenceItem, bool) {
	var ev []domain.EvidenceItem

	// --- Priority A: Confirmed supply facts from CCHP DB ---
	// Ignore disabled/revoked keys, and never flag a multi-key provider as down when another active key is
	// serving traffic cleanly (cur.failed < 3) unless ALL active keys are unavailable.
	if allActiveKeysUnavailable(provKeys, now) || cur.failed >= 3 {
		for _, k := range provKeys {
			if k.Status != "" && k.Status != "active" {
				continue
			}
			switch k.ActiveSuppressionReason {
			case "quota_exhausted":
				ev = append(ev, domain.EvidenceItem{Code: "db_suppression_quota", Title: "密钥已被标记 quota_exhausted 临时停用", Detail: fmt.Sprintf("密钥 %s 处于有效抑制期", k.KeyName), Passed: true, Points: 100})
				return domain.CauseQuotaConfirmed, domain.ConfidenceConfirmed, 100, ev, true
			case "balance_exhausted":
				ev = append(ev, domain.EvidenceItem{Code: "db_suppression_balance", Title: "密钥已被标记 balance_exhausted 临时停用", Detail: fmt.Sprintf("密钥 %s 处于有效抑制期", k.KeyName), Passed: true, Points: 100})
				return domain.CauseBalanceZero, domain.ConfidenceConfirmed, 100, ev, false
			case "auth_failed":
				ev = append(ev, domain.EvidenceItem{Code: "db_suppression_auth", Title: "密钥已被标记 auth_failed 临时停用", Detail: fmt.Sprintf("密钥 %s 鉴权抑制生效中", k.KeyName), Passed: true, Points: 100})
				return domain.CauseAuthFailure, domain.ConfidenceConfirmed, 100, ev, false
			}
			if k.UpstreamBalancePausedAt != nil {
				ev = append(ev, domain.EvidenceItem{Code: "db_balance_paused", Title: "上游余额低于阈值，网关已暂停调度", Detail: fmt.Sprintf("密钥 %s 于 %s 触发 upstream_balance_paused_at（余额 %s %s）", k.KeyName, k.UpstreamBalancePausedAt.Format("15:04"), k.BalanceAmount, k.BalanceUnit), Passed: true, Points: 95})
				return domain.CauseBalancePaused, domain.ConfidenceConfirmed, 95, ev, false
			}
			// Rolling/periodic quota window exhausted (e.g. MiniMax 5h quotaWindows[].exceeded or unit=="%" remaining 0)
			if k.BalanceStatus == "ok" && !k.BalanceUnlimited && k.QuotaWindowExceeded &&
				(k.BalanceCheckedAt == nil || now.Sub(*k.BalanceCheckedAt) <= 20*time.Minute) {
				winLabel := strings.TrimSpace(k.QuotaWindowLabel)
				if winLabel == "" {
					winLabel = "周期"
				}
				resetHint := ""
				if k.QuotaWindowResetsAt != nil {
					resetHint = fmt.Sprintf("，预计 %s 重置", k.QuotaWindowResetsAt.In(time.FixedZone("CST", 8*3600)).Format("15:04"))
				}
				ev = append(ev, domain.EvidenceItem{
					Code:   "db_quota_window_exceeded",
					Title:  fmt.Sprintf("上游 %s 周期额度已用尽", winLabel),
					Detail: fmt.Sprintf("密钥 %s 的 %s 周期额度已达 100%%%s", k.KeyName, winLabel, resetHint),
					Passed: true,
					Points: 98,
				})
				return domain.CauseQuotaConfirmed, domain.ConfidenceConfirmed, 98, ev, true
			}
			// Fresh (<=15m), finite, status=="ok" prepaid cash balance <= 0 (never match percentage quota)
			if k.BalanceStatus == "ok" && !k.BalanceUnlimited && strings.TrimSpace(k.BalanceUnit) != "%" && k.BalanceCheckedAt != nil && now.Sub(*k.BalanceCheckedAt) <= 15*time.Minute {
				if isZeroOrNegDecimal(k.BalanceAmount) {
					ev = append(ev, domain.EvidenceItem{Code: "db_zero_balance", Title: "上游余额核实归零", Detail: fmt.Sprintf("密钥 %s 最新余额 %s %s（%s 核实）", k.KeyName, k.BalanceAmount, k.BalanceUnit, k.BalanceCheckedAt.Format("15:04")), Passed: true, Points: 95})
					return domain.CauseBalanceZero, domain.ConfidenceConfirmed, 95, ev, false
				}
			}
		}
	}

	if cur.localSupplyLim >= 5 && cur.failed > 0 && float64(cur.localSupplyLim)/float64(cur.failed) >= 0.60 {
		ev = append(ev, domain.EvidenceItem{Code: "local_supply_quota", Title: "命中网关配置的供应商侧本地限额", Detail: fmt.Sprintf("窗口内 %d 次触发 provider/provider_key 级 local_quota", cur.localSupplyLim), Passed: true, Points: 95})
		return domain.CauseLocalSupplyCredit, domain.ConfidenceConfirmed, 95, ev, false
	}

	// Decoupled early latency-slope & stream-degradation precursor (triggers even when failureRatio < 15%).
	// Requires real slope jump against baseline (so steady reasoning models with 40-50s TTFT never false-alarm).
	checkLatencyPrecursor := func() (domain.CauseClass, domain.Confidence, int, []domain.EvidenceItem, bool) {
		if cur.eligible < 15 {
			return "", "", 0, nil, false
		}
		p95TTFT := estimateTTFTorLatencyP95(cur)
		baseP95 := estimateTTFTorLatencyP95(base)
		streamRatio := float64(cur.interrupted+cur.emptyOutput) / float64(cur.eligible)
		slopeHit := p95TTFT >= 25000 && baseP95 > 0 && float64(p95TTFT) >= float64(baseP95)*2.5
		// Only use absolute >=45s threshold when no baseline exists AND failures/timeouts/interrupts accompany it
		absHit := baseP95 == 0 && p95TTFT >= 45000 && (cur.failed >= 2 || cur.timedOut >= 2 || cur.interrupted >= 2)
		streamHit := cur.eligible >= 15 && (cur.interrupted+cur.emptyOutput) >= 3 && streamRatio >= 0.15
		if !slopeHit && !absHit && !streamHit {
			return "", "", 0, nil, false
		}
		var latEv []domain.EvidenceItem
		if slopeHit {
			ratio := float64(p95TTFT) / float64(baseP95)
			latEv = append(latEv, domain.EvidenceItem{
				Code:    "latency_ttft_slope",
				Title:   "首字/响应 P95 延迟陡升（黄灯先兆）",
				Detail:  fmt.Sprintf("当前 P95 达 %.1fs，较 30m 基线 %.1fs 抬升 %.1f 倍（5m 有效请求 %d 次，失败率 %.1f%%）", float64(p95TTFT)/1000, float64(baseP95)/1000, ratio, cur.eligible, cur.failureRatio()*100),
				Passed:  true,
				Points:  62,
				MetricV: ratio,
			})
		} else if absHit {
			latEv = append(latEv, domain.EvidenceItem{
				Code:   "latency_ttft_high",
				Title:  "首字/响应 P95 延迟严重偏高（黄灯先兆）",
				Detail: fmt.Sprintf("当前 P95 达 %.1fs（≥ 45s 警戒线，5m 有效请求 %d 次，失败率 %.1f%%）", float64(p95TTFT)/1000, cur.eligible, cur.failureRatio()*100),
				Passed: true,
				Points: 62,
			})
		}
		if streamHit {
			latEv = append(latEv, domain.EvidenceItem{
				Code:   "stream_degradation",
				Title:  "流中断/空回复比例升高",
				Detail: fmt.Sprintf("流中断 %d 次 + 空回复 %d 次，占有效请求 %.1f%%", cur.interrupted, cur.emptyOutput, streamRatio*100),
				Passed: true,
				Points: 60,
			})
		}
		return domain.CauseLatencyDegradation, domain.ConfidenceObserved, 62, latEv, false
	}

	// Minimum anomaly gate before running failure-rate heuristic inference;
	// if failure ratio is still low (<15%), check early latency-slope precursor instead of going blind.
	if cur.eligible < 10 || cur.failed < 3 || cur.failureRatio() < 0.15 {
		return checkLatencyPrecursor()
	}

	// --- Priority E: Suspected upstream auth failure (401/403 >= 80%) ---
	if cur.failed >= 5 && float64(cur.authFailed)/float64(cur.failed) >= 0.80 {
		ev = append(ev, domain.EvidenceItem{Code: "upstream_auth_ratio", Title: "上游 401/403 认证失败主导", Detail: fmt.Sprintf("5m 失败 %d 次中 %d 次为 401/403（%.0f%%）", cur.failed, cur.authFailed, 100*float64(cur.authFailed)/float64(cur.failed)), Passed: true, Points: 85})
		return domain.CauseAuthFailure, domain.ConfidenceSuspected, 85, ev, false
	}

	// --- Priority B: Deterministic 7-signal Subscription Plan Quota Exhaustion Scoring (max 100) ---
	score := 0
	pNow := cur.failureRatio()
	pBase := 0.0
	baseN := int64(0)
	if base != nil {
		baseN = base.eligible
		pBase = base.failureRatio()
	}

	// 1. Cliff jump (25 pts)
	isCliff := baseN >= 60 && cur.eligible >= 15 && cur.affectedUsers >= 3 && pBase <= 0.10 && pNow >= 0.60 && (pNow-pBase) >= 0.50
	if isCliff {
		score += 25
		ev = append(ev, domain.EvidenceItem{Code: "cliff_jump", Title: "失败率断崖阶跃突变", Detail: fmt.Sprintf("基线 %.1f%%（%d 次）突增至 %.1f%%（%d 次，波及 %d 人）", pBase*100, baseN, pNow*100, cur.eligible, cur.affectedUsers), Passed: true, Points: 25})
	} else {
		ev = append(ev, domain.EvidenceItem{Code: "cliff_jump", Title: "断崖突变特征", Detail: fmt.Sprintf("当前 %.1f%% vs 基线 %.1f%%（基线样本 %d）", pNow*100, pBase*100, baseN), Passed: false})
	}

	// 2. Consumption proximity to calibrated/manual ceiling (25 pts)
	nearCeiling := false
	var refCeiling domain.Units
	if baseline != nil && (baseline.Confidence == domain.BaselineMedium || baseline.Confidence == domain.BaselineHigh) {
		refCeiling = baseline.Ceiling
	} else if prof != nil && prof.ManualCeiling != "" && prof.ManualCeiling != domain.ZeroUnits {
		refCeiling = prof.ManualCeiling
	}
	if refCeiling != "" && refCeiling != domain.ZeroUnits && rollingUse != "" && rollingUse != domain.ZeroUnits {
		r := domain.RatioUnits(rollingUse, refCeiling)
		if r >= 0.85 && r <= 1.25 {
			nearCeiling = true
			score += 25
			ev = append(ev, domain.EvidenceItem{Code: "ceiling_proximity", Title: "周期消耗逼近历史/参考额度上限", Detail: fmt.Sprintf("本周期已消耗达参考上限 %.0f%%", r*100), Passed: true, Points: 25, MetricV: r})
		}
	}

	// 3. Peer providers for same model are healthy (15 pts)
	healthyPeers := 0
	for pRef, pAgg := range peers {
		if pRef == prov {
			continue
		}
		if pAgg.eligible >= 10 && pAgg.failureRatio() <= 0.10 {
			healthyPeers++
		}
	}
	if healthyPeers >= 2 {
		score += 15
		ev = append(ev, domain.EvidenceItem{Code: "peers_healthy", Title: "同模型其他供应商运行正常", Detail: fmt.Sprintf("%d 家同模型对照渠道失败率 ≤ 10%%，排除官方全网宕机", healthyPeers), Passed: true, Points: 15})
	} else if healthyPeers == 1 {
		score += 8
		ev = append(ev, domain.EvidenceItem{Code: "peers_healthy", Title: "存在 1 家健康对照渠道", Detail: "1 家同模型对照渠道正常", Passed: true, Points: 8})
	}

	// 4. Sibling models on same provider/pool failing simultaneously (10 pts)
	failingSiblings := 0
	for mRef, mAgg := range siblingModels {
		if mAgg.eligible >= 8 && mAgg.failureRatio() >= 0.50 {
			_ = mRef
			failingSiblings++
		}
	}
	if failingSiblings >= 2 {
		score += 10
		ev = append(ev, domain.EvidenceItem{Code: "sibling_models_blast", Title: "同池多个模型同步故障", Detail: fmt.Sprintf("该渠道/池下 %d 个模型同时高失败（≥50%%），符合共享订阅桶特征", failingSiblings), Passed: true, Points: 10})
	}

	// 5. Quota-compatible error signature (10 pts) — includes 429, 402, or 5xx on subscription-annotated pool
	quotaCompatCount := cur.upstreamLimited + cur.paymentFailed
	if prof != nil && prof.BillingMode == "subscription" {
		quotaCompatCount += cur.upstream5xx
	}
	for _, s := range sigs {
		if s.ErrorKind == "rate_limit" || s.ErrorKind == "payment_required" {
			if quotaCompatCount == 0 {
				quotaCompatCount += s.Count
			}
		}
	}
	hasQuotaCompat := cur.failed > 0 && float64(quotaCompatCount)/float64(cur.failed) >= 0.60
	if hasQuotaCompat {
		score += 10
		ev = append(ev, domain.EvidenceItem{Code: "quota_compatible_errors", Title: "错误类型与订阅额度触顶高度吻合", Detail: fmt.Sprintf("429/402/订阅限额类错误占失败 %.0f%%", 100*float64(quotaCompatCount)/float64(cur.failed)), Passed: true, Points: 10})
	}

	// 6. Operator subscription profile annotation (5 pts) + periodic reset hint (10 pts if baseline high)
	hasProfile := prof != nil && prof.BillingMode == "subscription"
	if hasProfile {
		score += 5
		ev = append(ev, domain.EvidenceItem{Code: "subscription_profile", Title: "已标注为订阅计划渠道", Detail: fmt.Sprintf("套餐画像: %s（窗口: %s / %s）", prof.DisplayName, prof.WindowKind, prof.ResetRule), Passed: true, Points: 5})
	}
	hasPeriodicMem := baseline != nil && baseline.Confidence == domain.BaselineHigh
	if hasPeriodicMem {
		score += 10
		ev = append(ev, domain.EvidenceItem{Code: "periodic_recovery_memory", Title: "历史周期恢复规律稳定", Detail: fmt.Sprintf("近 30 天已有 %d 次经核实的周期断崖高置信基线", baseline.SampleCount), Passed: true, Points: 10})
	}

	// Strict gating: inference caps at ConfidenceSuspected!
	if score >= 75 && isCliff && hasQuotaCompat && (nearCeiling || hasPeriodicMem || hasProfile) {
		return domain.CauseSuspectedQuota, domain.ConfidenceSuspected, minInt(score, 100), ev, true
	}
	if score >= 55 && hasQuotaCompat {
		return domain.CausePossibleQuota, domain.ConfidenceSuspected, score, ev, isCliff
	}

	// Fallback: Provider outage or latency/stream degradation
	if cur.failed >= 5 && pNow >= 0.20 {
		ev = append(ev, domain.EvidenceItem{Code: "provider_fault_ratio", Title: "单供应商持续高失败", Detail: fmt.Sprintf("5m 失败率 %.1f%%（%d/%d 次）", pNow*100, cur.failed, cur.eligible), Passed: true, Points: 60})
		return domain.CauseProviderOutage, domain.ConfidenceSuspected, 65, ev, isCliff
	}

	if latCause, latConf, latScore, latEv, latCliff := checkLatencyPrecursor(); latCause != "" {
		return latCause, latConf, latScore, append(ev, latEv...), latCliff
	}

	p95 := domain.EstimatePercentileMs(cur.latencyHist, 0.95)
	if p95 >= 30000 || (cur.eligible >= 10 && float64(cur.interrupted+cur.emptyOutput)/float64(cur.eligible) >= 0.15) {
		ev = append(ev, domain.EvidenceItem{Code: "latency_or_stream", Title: "延迟/断流/空回复劣化", Detail: fmt.Sprintf("P95 耗时 %dms，流中断 %d 次，空回复 %d 次", p95, cur.interrupted, cur.emptyOutput), Passed: true, Points: 60})
		return domain.CauseLatencyDegradation, domain.ConfidenceObserved, 60, ev, false
	}

	return "", "", 0, nil, false
}

type entitySlotKey struct {
	kind, ref, model, scope string
}

func indexActiveByEntitySlot(existing map[string]domain.Phenomenon) map[entitySlotKey][]domain.Phenomenon {
	bySlot := make(map[entitySlotKey][]domain.Phenomenon, len(existing))
	for _, p := range existing {
		slot := entitySlotKey{
			kind:  p.EntityKind,
			ref:   p.EntityRef,
			model: p.ModelRef,
			scope: domain.PhenomenonEntityScope(p.EntityKind, p.Cause),
		}
		bySlot[slot] = append(bySlot[slot], p)
	}
	for slot, list := range bySlot {
		sort.Slice(list, func(i, j int) bool {
			ci := domain.PhenomenonEntityFingerprint(list[i].SourceID, list[i].EntityKind, list[i].EntityRef, list[i].ModelRef, list[i].Cause)
			cj := domain.PhenomenonEntityFingerprint(list[j].SourceID, list[j].EntityKind, list[j].EntityRef, list[j].ModelRef, list[j].Cause)
			if (list[i].Fingerprint == ci) != (list[j].Fingerprint == cj) {
				return list[i].Fingerprint == ci
			}
			if list[i].ConfirmedFact != list[j].ConfirmedFact {
				return list[i].ConfirmedFact
			}
			if (list[i].Lifecycle == domain.LifecycleDegraded) != (list[j].Lifecycle == domain.LifecycleDegraded) {
				return list[i].Lifecycle == domain.LifecycleDegraded
			}
			if !list[i].OpenedAt.Equal(list[j].OpenedAt) {
				return list[i].OpenedAt.Before(list[j].OpenedAt)
			}
			return list[i].ID < list[j].ID
		})
		bySlot[slot] = list
	}
	return bySlot
}

type resolvedImpactMetrics struct {
	eligible        int64
	failed          int64
	failureRatio    float64
	attemptFaultReq int64
	rescuedReqs     int64
	rescuedRatio    float64
	visibleUsers    int64
	visibleOrgs     int64
	attemptUsers    int64
	activeUsers5m   int64
	dominantShare   float64
	hasExactImpact  bool
	p95TTFT         int
	rescuedHeavy    bool
	quotaWinLabel   string
	quotaResetsAt   *time.Time
}

func computeImpactMetrics(
	entityKind, entityRef, modelRef, provRef string,
	primary, reqUX *aggBucket,
	impactIdx domain.Impact5mIndex,
	provKeys []domain.SupplyKeyState,
) resolvedImpactMetrics {
	m := resolvedImpactMetrics{
		eligible:        primary.eligible,
		failed:          primary.failed,
		failureRatio:    primary.failureRatio(),
		attemptFaultReq: primary.attemptFaultReqs,
		rescuedReqs:     primary.rescued,
		visibleUsers:    primary.affectedUsers,
		visibleOrgs:     primary.affectedOrgs,
		attemptUsers:    primary.affectedUsers,
		dominantShare:   primary.dominantUserShare(),
		p95TTFT:         estimateTTFTorLatencyP95(primary),
	}
	if m.attemptFaultReq == 0 && entityKind == "provider" {
		m.attemptFaultReq = m.failed
	}
	if reqUX != nil {
		if reqP95 := domain.EstimatePercentileMs(reqUX.ttftHist, 0.95); reqP95 > 0 {
			m.p95TTFT = reqP95
		}
		// Never borrow model-wide affected_users for a single provider (cross-provider leakage).
		if entityKind != "provider" {
			if m.visibleUsers == 0 {
				m.visibleUsers = reqUX.affectedUsers
				m.attemptUsers = reqUX.affectedUsers
			}
			if m.visibleOrgs == 0 {
				m.visibleOrgs = reqUX.affectedOrgs
			}
		}
	}

	switch entityKind {
	case "provider":
		exactProv, hasProv := impactIdx.ByModelProvider[domain.ModelProviderKey{ModelRef: modelRef, ProviderRef: provRef}]
		exactModel, hasModel := impactIdx.ByModel[modelRef]
		if hasProv {
			m.hasExactImpact = true
			if exactProv.FaultRequests > 0 {
				m.attemptFaultReq = exactProv.FaultRequests
				m.rescuedReqs = exactProv.RescuedRequests
			}
			m.attemptUsers = exactProv.TouchedUsers
			m.visibleUsers = exactProv.UnrescuedUsers
			m.visibleOrgs = exactProv.UnrescuedOrgs
			m.activeUsers5m = exactProv.ActiveUsers
			if hasModel && exactModel.ActiveUsers > m.activeUsers5m {
				m.activeUsers5m = exactModel.ActiveUsers
			}
			if exactProv.TotalFailures > 0 && exactProv.LargestUserFailures > 0 {
				m.dominantShare = float64(exactProv.LargestUserFailures) / float64(exactProv.TotalFailures)
				if m.dominantShare > 1.0 {
					m.dominantShare = 1.0
				}
			} else if m.attemptUsers == 1 && m.failed > 0 {
				m.dominantShare = 1.0
			}
		} else if hasModel && exactModel.ActiveUsers > 0 {
			m.activeUsers5m = exactModel.ActiveUsers
		}
	case "model":
		if exactModel, ok := impactIdx.ByModel[modelRef]; ok {
			m.hasExactImpact = true
			m.visibleUsers = exactModel.UnrescuedUsers
			m.attemptUsers = exactModel.TouchedUsers
			m.visibleOrgs = exactModel.UnrescuedOrgs
			m.activeUsers5m = exactModel.ActiveUsers
			if exactModel.TotalFailures > 0 && exactModel.LargestUserFailures > 0 {
				m.dominantShare = float64(exactModel.LargestUserFailures) / float64(exactModel.TotalFailures)
				if m.dominantShare > 1.0 {
					m.dominantShare = 1.0
				}
			}
		}
	case "family":
		if exactFam, ok := impactIdx.ByFamily[entityRef]; ok {
			m.hasExactImpact = true
			m.visibleUsers = exactFam.UnrescuedUsers
			m.attemptUsers = exactFam.TouchedUsers
			m.visibleOrgs = exactFam.UnrescuedOrgs
			m.activeUsers5m = exactFam.ActiveUsers
			if exactFam.TotalFailures > 0 && exactFam.LargestUserFailures > 0 {
				m.dominantShare = float64(exactFam.LargestUserFailures) / float64(exactFam.TotalFailures)
				if m.dominantShare > 1.0 {
					m.dominantShare = 1.0
				}
			}
		}
	}

	if m.attemptFaultReq > 0 {
		m.rescuedRatio = float64(m.rescuedReqs) / float64(m.attemptFaultReq)
		if m.rescuedRatio > 1.0 {
			m.rescuedRatio = 1.0
		}
	}
	// Even without impact_5m_v1, 100% failover-rescued requests on a provider mean 0 user-visible failures.
	if entityKind == "provider" && !m.hasExactImpact && m.attemptFaultReq >= 1 && m.rescuedRatio >= 0.99 {
		m.visibleUsers = 0
		m.visibleOrgs = 0
	}
	if m.activeUsers5m > 0 && m.visibleUsers > m.activeUsers5m {
		m.activeUsers5m = m.visibleUsers
	}
	if m.visibleUsers == 1 && m.failed > 0 {
		m.dominantShare = 1.0
	}

	m.rescuedHeavy = entityKind == "provider" && ((m.attemptFaultReq >= 10 && m.rescuedRatio >= 0.80) ||
		(m.attemptFaultReq >= 3 && m.rescuedRatio >= 0.85 && (!m.hasExactImpact || m.visibleUsers == 0)) ||
		(m.attemptFaultReq >= 1 && m.rescuedRatio >= 0.99 && (!m.hasExactImpact || m.visibleUsers == 0)))

	for _, k := range provKeys {
		if k.Status != "" && k.Status != "active" {
			continue
		}
		if k.QuotaWindowExceeded {
			m.quotaWinLabel = k.QuotaWindowLabel
			if m.quotaWinLabel == "" {
				m.quotaWinLabel = "周期"
			}
			m.quotaResetsAt = k.QuotaWindowResetsAt
			break
		}
	}
	return m
}

func refreshPhenomenonLiveMetrics(
	ph *domain.Phenomenon,
	primary, reqUX *aggBucket,
	impactIdx domain.Impact5mIndex,
	provKeys []domain.SupplyKeyState,
) {
	if ph == nil || primary == nil {
		return
	}
	im := computeImpactMetrics(ph.EntityKind, ph.EntityRef, ph.ModelRef, ph.ProviderRef, primary, reqUX, impactIdx, provKeys)
	ph.EligibleRequests = im.eligible
	ph.FailedRequests = im.failed
	ph.FailureRatio = math.Round(im.failureRatio*1000) / 1000
	ph.AffectedUsers = im.visibleUsers
	ph.AffectedOrgs = im.visibleOrgs
	ph.UserVisibleAffectedUsers = im.visibleUsers
	ph.AttemptAffectedUsers = im.attemptUsers
	ph.ActiveUsers5m = im.activeUsers5m
	ph.HasExactImpact = im.hasExactImpact
	ph.DominantUserShare = math.Round(im.dominantShare*1000) / 1000
	ph.RescuedRatio = math.Round(im.rescuedRatio*1000) / 1000
	ph.FailoverRescue = im.rescuedHeavy
	ph.P95TTFTMs = im.p95TTFT
	ph.QuotaWindowLabel = im.quotaWinLabel
	ph.QuotaResetsAt = im.quotaResetsAt
	ph.Headline = buildHeadline(*ph)
	ph.Summary = buildSummary(*ph)
}

func transitionPhenomenon(
	in EvalInput,
	seenFP map[string]bool,
	handledActiveIDs map[string]bool,
	activeBySlot map[entitySlotKey][]domain.Phenomenon,
	impactIdx domain.Impact5mIndex,
	provKeys []domain.SupplyKeyState,
	entityKind, entityRef, display, modelRef, provRef, keyRef, poolID string,
	cause domain.CauseClass,
	conf domain.Confidence,
	causeScore int,
	primary *aggBucket,
	reqUX *aggBucket,
	evItems []domain.EvidenceItem,
	sigs []domain.ErrorSignature,
	now time.Time,
) (*domain.Phenomenon, []domain.Phenomenon, []domain.PhenomenonEvent) {
	fp := domain.PhenomenonEntityFingerprint(in.SourceID, entityKind, entityRef, modelRef, cause)
	seenFP[fp] = true

	im := computeImpactMetrics(entityKind, entityRef, modelRef, provRef, primary, reqUX, impactIdx, provKeys)
	N := im.eligible
	F := im.failed
	U := im.visibleUsers
	O := im.visibleOrgs
	D := im.dominantShare
	p := im.failureRatio
	A := im.attemptFaultReq
	q := im.rescuedRatio
	p95TTFT := im.p95TTFT
	rescuedHeavy := im.rescuedHeavy

	confirmedSupply := conf == domain.ConfidenceConfirmed && (cause.Family() == "quota_supply" || cause == domain.CausePoolExhausted || cause == domain.CauseAuthFailure)
	supplyDominated := (primary.failed > 0 && float64(primary.supplyFaultCount())/float64(primary.failed) >= 0.50) ||
		cause == domain.CauseModelSupply ||
		cause == domain.CausePoolExhausted ||
		cause == domain.CauseProxyEgress ||
		cause == domain.CauseFamilyPrecursor ||
		cause == domain.CauseFamilyOutage ||
		confirmedSupply
	singleUser := cause == domain.CauseSingleUserLoop ||
		cause == domain.CauseCallerQuotaOrBilling ||
		(!supplyDominated && (U == 1 || D >= 0.80))

	// Check existing active (canonical fp first, then legacy same-entity slot) or recently resolved (30m reopen window)
	var ph domain.Phenomenon
	var superseded []domain.Phenomenon
	var events []domain.PhenomenonEvent
	isNew := false
	var prevCause domain.CauseClass

	slot := entitySlotKey{
		kind:  entityKind,
		ref:   entityRef,
		model: modelRef,
		scope: domain.PhenomenonEntityScope(entityKind, cause),
	}

	if existing, ok := in.ExistingActive[fp]; ok && !handledActiveIDs[existing.ID] {
		ph = existing
		prevCause = existing.Cause
		handledActiveIDs[existing.ID] = true
		ph.ConsecutiveAbnormal++
		ph.ConsecutiveHealthy = 0
		ph.ResolutionKind = ""
	} else if slotList := activeBySlot[slot]; len(slotList) > 0 {
		for _, cand := range slotList {
			if handledActiveIDs[cand.ID] {
				continue
			}
			ph = cand
			prevCause = cand.Cause
			seenFP[cand.Fingerprint] = true
			handledActiveIDs[cand.ID] = true
			ph.Fingerprint = fp
			ph.ConsecutiveAbnormal++
			ph.ConsecutiveHealthy = 0
			ph.ResolutionKind = ""
			break
		}
	}

	// Supersede any remaining legacy duplicate active phenomena on the exact same entity slot
	for _, dup := range activeBySlot[slot] {
		if handledActiveIDs[dup.ID] {
			continue
		}
		seenFP[dup.Fingerprint] = true
		handledActiveIDs[dup.ID] = true
		resolvedDup := dup
		resolvedDup.Lifecycle = domain.LifecycleResolved
		resolvedDup.ResolutionKind = "superseded"
		t := now
		resolvedDup.ResolvedAt = &t
		resolvedDup.UpdatedAt = now
		superseded = append(superseded, resolvedDup)
		events = append(events, domain.PhenomenonEvent{
			ID:           fmt.Sprintf("ev_%s_sup_%d", resolvedDup.ID, now.Unix()),
			PhenomenonID: resolvedDup.ID,
			EpisodeID:    resolvedDup.EpisodeID,
			Timestamp:    now,
			Kind:         "resolved",
			Summary:      "已合并至同实体主因现象 [superseded]",
		})
	}

	if ph.ID == "" {
		var recent domain.Phenomenon
		var hasRecent bool
		if r, ok := in.RecentResolved[fp]; ok && r.ResolvedAt != nil && now.Sub(*r.ResolvedAt) <= 30*time.Minute {
			recent = r
			hasRecent = true
		} else {
			for _, r := range in.RecentResolved {
				if r.ResolvedAt == nil || now.Sub(*r.ResolvedAt) > 30*time.Minute || r.ResolutionKind == "superseded" {
					continue
				}
				rSlot := entitySlotKey{kind: r.EntityKind, ref: r.EntityRef, model: r.ModelRef, scope: domain.PhenomenonEntityScope(r.EntityKind, r.Cause)}
				if rSlot == slot {
					recent = r
					hasRecent = true
					break
				}
			}
		}
		if hasRecent {
			ph = recent
			ph.Fingerprint = fp
			ph.EpisodeID = fmt.Sprintf("ep_%s_%d", fp[:8], now.Unix())
			ph.Lifecycle = domain.LifecycleEmerging
			ph.ResolvedAt = nil
			ph.ResolutionKind = ""
			ph.ConsecutiveAbnormal = 1
			ph.ConsecutiveHealthy = 0
			events = append(events, domain.PhenomenonEvent{
				ID: fmt.Sprintf("ev_%s_reopen_%d", ph.ID, now.Unix()), PhenomenonID: ph.ID, EpisodeID: ph.EpisodeID,
				Timestamp: now, Kind: "reopened", Summary: "30 分钟内同类异常复发，沿用现象并开启新 Episode", Evidence: evItems,
			})
		} else {
			isNew = true
			ph = domain.Phenomenon{
				ID:                  fmt.Sprintf("ph_%s_%d", fp[:8], now.Unix()),
				Fingerprint:         fp,
				EpisodeID:           fmt.Sprintf("ep_%s_%d", fp[:8], now.Unix()),
				SourceID:            in.SourceID,
				EntityKind:          entityKind,
				EntityRef:           entityRef,
				Lifecycle:           domain.LifecycleEmerging,
				OpenedAt:            now,
				ConsecutiveAbnormal: 1,
				ExternalSignals:     []domain.ExternalSignal{},
			}
		}
	}

	// State transitions (emerging -> degraded)
	prevState := ph.Lifecycle
	fastDegraded := N >= 30 && F >= 15 && p >= 0.60 && U >= 5 && D <= 0.50
	normalDegraded := ph.ConsecutiveAbnormal >= 2 && N >= 30 && F >= 8 && p >= 0.20 && U >= 3
	rescuedDegraded := A >= 10 && im.attemptUsers >= 3 && q >= 0.80 && p >= 0.40
	severeSupplyDegraded := cause == domain.CausePoolExhausted ||
		cause == domain.CauseFamilyOutage ||
		cause == domain.CauseModelSupply ||
		cause == domain.CauseProxyEgress ||
		(supplyDominated && F >= 12 && p >= 0.35 && ph.ConsecutiveAbnormal >= 2)

	if cause != domain.CauseFamilyPrecursor && ph.Lifecycle == domain.LifecycleEmerging &&
		(fastDegraded || normalDegraded || rescuedDegraded || confirmedSupply || severeSupplyDegraded) {
		ph.Lifecycle = domain.LifecycleDegraded
	}

	// Ranking scores [0, 100]
	impact := math.Min(1, float64(F)/30.0)
	penetration := math.Min(1, float64(U)/10.0)
	breadth := math.Min(1, float64(O)/3.0)
	severity := math.Min(1, p/0.50)
	supply := math.Min(1, float64(A)/30.0)

	hot := 30*impact + 25*penetration + 10*breadth + 20*severity + 15*supply
	if singleUser {
		hot *= 0.20
	}
	if rescuedHeavy {
		hot *= 0.55
	}
	if confirmedSupply {
		hot += 10
	}
	if now.Sub(ph.OpenedAt) > 15*time.Minute {
		hot += 5
	}
	hot = clampScore(hot)

	// Dedicated supply risk score keeps failover-rescued supply failures visible in Supply Risk board
	supplyRisk := clampScore(45*severity + 35*supply + 20*math.Min(1, float64(causeScore)/100.0))
	if confirmedSupply {
		supplyRisk = clampScore(supplyRisk + 15)
	}

	ph.EntityDisplay = display
	ph.ModelRef = modelRef
	ph.ProviderRef = provRef
	ph.KeyRef = keyRef
	ph.PoolID = poolID
	if entityKind == "family" {
		ph.Family = entityRef
	} else if modelRef != "" {
		ph.Family = domain.ModelFamily(modelRef)
	}
	ph.Cause = cause
	ph.Confidence = conf
	ph.CauseScore = causeScore
	ph.HotScore = math.Round(hot*10) / 10
	ph.SupplyRisk = math.Round(supplyRisk*10) / 10
	ph.SingleUserLoop = singleUser
	ph.FailoverRescue = rescuedHeavy
	ph.ConfirmedFact = confirmedSupply
	ph.IsPrecursor = cause == domain.CauseFamilyPrecursor || (cause == domain.CauseLatencyDegradation && ph.Lifecycle == domain.LifecycleEmerging)
	ph.Silenced = isSilenced(in.Silences, entityKind, entityRef, modelRef, provRef, now)
	ph.EligibleRequests = N
	ph.FailedRequests = F
	ph.FailureRatio = math.Round(p*1000) / 1000
	ph.AffectedUsers = U
	ph.AffectedOrgs = O
	ph.UserVisibleAffectedUsers = U
	ph.AttemptAffectedUsers = im.attemptUsers
	ph.ActiveUsers5m = im.activeUsers5m
	ph.HasExactImpact = im.hasExactImpact
	ph.DominantUserShare = math.Round(D*1000) / 1000
	ph.RescuedRatio = math.Round(q*1000) / 1000
	ph.P95TTFTMs = p95TTFT
	ph.QuotaWindowLabel = im.quotaWinLabel
	ph.QuotaResetsAt = im.quotaResetsAt
	ph.Evidence = evItems
	ph.ErrorSignatures = sigs
	ph.UpdatedAt = now
	ph.Headline = buildHeadline(ph)
	ph.Summary = buildSummary(ph)
	ph.PublicDraft = buildSanitizedPublicDraft(ph)

	if isNew {
		events = append(events, domain.PhenomenonEvent{
			ID: fmt.Sprintf("ev_%s_open_%d", ph.ID, now.Unix()), PhenomenonID: ph.ID, EpisodeID: ph.EpisodeID,
			Timestamp: now, Kind: "opened", Summary: ph.Headline, Evidence: evItems,
		})
	} else {
		if prevCause != "" && prevCause != cause {
			events = append(events, domain.PhenomenonEvent{
				ID: fmt.Sprintf("ev_%s_cause_%d", ph.ID, now.Unix()), PhenomenonID: ph.ID, EpisodeID: ph.EpisodeID,
				Timestamp: now, Kind: "cause_updated",
				Summary:  fmt.Sprintf("主因更新：%s → %s", prevCause.LabelZH(), cause.LabelZH()),
				Evidence: evItems,
			})
		}
		if prevState != ph.Lifecycle && ph.Lifecycle == domain.LifecycleDegraded {
			events = append(events, domain.PhenomenonEvent{
				ID: fmt.Sprintf("ev_%s_deg_%d", ph.ID, now.Unix()), PhenomenonID: ph.ID, EpisodeID: ph.EpisodeID,
				Timestamp: now, Kind: "escalated", Summary: "异常持续满足受损门槛，升级为 degraded", Evidence: evItems,
			})
		}
	}

	return &ph, superseded, events
}

func buildHeadline(p domain.Phenomenon) string {
	causeLabel := p.Cause.LabelZH()
	if p.Cause == domain.CauseQuotaConfirmed && p.QuotaWindowLabel != "" {
		resetHint := ""
		if p.QuotaResetsAt != nil {
			resetHint = fmt.Sprintf("，%s 重置", p.QuotaResetsAt.In(time.FixedZone("CST", 8*3600)).Format("15:04"))
		}
		causeLabel = fmt.Sprintf("确认：%s 周期额度已用尽%s", p.QuotaWindowLabel, resetHint)
	}
	switch {
	case p.Cause == domain.CauseFamilyPrecursor:
		if p.P95TTFTMs > 0 {
			return fmt.Sprintf("[先兆预警] %s · %s（失败率 %.1f%%，P95 首字 %.1fs）", p.EntityDisplay, causeLabel, p.FailureRatio*100, float64(p.P95TTFTMs)/1000)
		}
		return fmt.Sprintf("[先兆预警] %s · %s（失败率 %.1f%%）", p.EntityDisplay, causeLabel, p.FailureRatio*100)
	case p.Cause == domain.CauseFamilyOutage:
		if p.AffectedUsers > 0 {
			return fmt.Sprintf("[家族波动 · 穿透 %d 人] %s · %s（失败率 %.1f%%）", p.AffectedUsers, p.EntityDisplay, causeLabel, p.FailureRatio*100)
		}
		return fmt.Sprintf("[家族波动] %s · %s（失败率 %.1f%%）", p.EntityDisplay, causeLabel, p.FailureRatio*100)
	case p.Cause == domain.CausePoolExhausted:
		if p.AffectedUsers > 0 {
			return fmt.Sprintf("[候选耗尽 · 穿透 %d 人] %s · %s（失败率 %.1f%%）", p.AffectedUsers, p.EntityDisplay, causeLabel, p.FailureRatio*100)
		}
		return fmt.Sprintf("[候选耗尽] %s · %s（失败率 %.1f%%）", p.EntityDisplay, causeLabel, p.FailureRatio*100)
	case p.Cause == domain.CauseLatencyDegradation && p.Lifecycle == domain.LifecycleEmerging:
		if p.P95TTFTMs > 0 {
			return fmt.Sprintf("[延迟先兆] %s · %s（P95 %.1fs，失败率 %.1f%%）", p.EntityDisplay, causeLabel, float64(p.P95TTFTMs)/1000, p.FailureRatio*100)
		}
		return fmt.Sprintf("[延迟先兆] %s · %s（失败率 %.1f%%）", p.EntityDisplay, causeLabel, p.FailureRatio*100)
	case p.SingleUserLoop:
		if p.AffectedUsers <= 0 {
			return fmt.Sprintf("[单用户高频] %s · %s（失败率 %.1f%%）", p.EntityDisplay, causeLabel, p.FailureRatio*100)
		}
		share := p.DominantUserShare
		if p.AffectedUsers == 1 && p.FailedRequests > 0 {
			share = 1.0
		}
		if share <= 0 {
			return fmt.Sprintf("[单用户高频] %s · %s（仅 %d 人）", p.EntityDisplay, causeLabel, p.AffectedUsers)
		}
		return fmt.Sprintf("[单用户高频] %s · %s（仅 %d 人，占比 %.0f%%）", p.EntityDisplay, causeLabel, p.AffectedUsers, share*100)
	case p.FailoverRescue:
		if p.UserVisibleAffectedUsers == 0 && p.AttemptAffectedUsers > 0 {
			return fmt.Sprintf("[已容灾 %.0f%%] %s · %s（用户侧 0 报错，兜底 %d 人）", p.RescuedRatio*100, p.EntityDisplay, causeLabel, p.AttemptAffectedUsers)
		}
		return fmt.Sprintf("[已救回 %.0f%%] %s · %s（用户基本无感，供给侧持续受损）", p.RescuedRatio*100, p.EntityDisplay, causeLabel)
	default:
		if p.AffectedUsers <= 0 {
			return fmt.Sprintf("[供给异常] %s · %s（失败率 %.1f%%）", p.EntityDisplay, causeLabel, p.FailureRatio*100)
		}
		return fmt.Sprintf("[穿透 %d 人] %s · %s（失败率 %.1f%%）", p.AffectedUsers, p.EntityDisplay, causeLabel, p.FailureRatio*100)
	}
}

func buildSummary(p domain.Phenomenon) string {
	var extra string
	if p.EntityKind == "family" && len(p.Evidence) > 0 {
		parts := make([]string, 0, minInt(2, len(p.Evidence)))
		for _, ev := range p.Evidence {
			if ev.Detail != "" {
				parts = append(parts, ev.Detail)
			}
			if len(parts) >= 2 {
				break
			}
		}
		if len(parts) > 0 {
			extra = " 触发依据：" + strings.Join(parts, "；") + "。"
		}
	}
	if p.EntityKind == "provider" && p.FailoverRescue && p.UserVisibleAffectedUsers == 0 {
		if p.AttemptAffectedUsers > 0 {
			return fmt.Sprintf("近 5 分钟上游尝试 %d 次，失败 %d 次（%.1f%%），已由容灾自动救回（用户侧 0 报错，兜底 %d 人）；判定：%s（置信度：%s，证据分 %d/100）。%s",
				p.EligibleRequests, p.FailedRequests, p.FailureRatio*100, p.AttemptAffectedUsers, p.Cause.LabelZH(), p.Confidence.LabelZH(), p.CauseScore, extra)
		}
		return fmt.Sprintf("近 5 分钟上游尝试 %d 次，失败 %d 次（%.1f%%），已由容灾自动救回（用户侧 0 报错）；判定：%s（置信度：%s，证据分 %d/100）。%s",
			p.EligibleRequests, p.FailedRequests, p.FailureRatio*100, p.Cause.LabelZH(), p.Confidence.LabelZH(), p.CauseScore, extra)
	}
	if p.AffectedUsers <= 0 && p.AffectedOrgs <= 0 {
		return fmt.Sprintf("近 5 分钟有效请求 %d 次，失败 %d 次（%.1f%%），暂未归属到具体用户；判定：%s（置信度：%s，证据分 %d/100）。%s",
			p.EligibleRequests, p.FailedRequests, p.FailureRatio*100, p.Cause.LabelZH(), p.Confidence.LabelZH(), p.CauseScore, extra)
	}
	if p.AffectedUsers <= 0 {
		return fmt.Sprintf("近 5 分钟有效请求 %d 次，失败 %d 次（%.1f%%），波及 %d 个组织（暂未归属到具体用户）；判定：%s（置信度：%s，证据分 %d/100）。%s",
			p.EligibleRequests, p.FailedRequests, p.FailureRatio*100, p.AffectedOrgs, p.Cause.LabelZH(), p.Confidence.LabelZH(), p.CauseScore, extra)
	}
	userScope := fmt.Sprintf("%d 个独立用户", p.AffectedUsers)
	if p.ActiveUsers5m > 0 {
		userScope = fmt.Sprintf("%d/%d 个活跃用户", p.AffectedUsers, p.ActiveUsers5m)
	}
	if p.EntityKind == "provider" && p.AttemptAffectedUsers > p.AffectedUsers {
		userScope += fmt.Sprintf("（另容灾兜底 %d 人）", p.AttemptAffectedUsers-p.AffectedUsers)
	}
	return fmt.Sprintf("近 5 分钟有效请求 %d 次，失败 %d 次（%.1f%%），波及 %s / %d 个组织；判定：%s（置信度：%s，证据分 %d/100）。%s",
		p.EligibleRequests, p.FailedRequests, p.FailureRatio*100, userScope, p.AffectedOrgs, p.Cause.LabelZH(), p.Confidence.LabelZH(), p.CauseScore, extra)
}

// buildSanitizedPublicDraft generates a ready-to-copy user announcement with ZERO provider/key/balance/user-count leaks.
func buildSanitizedPublicDraft(p domain.Phenomenon) string {
	if p.EntityKind == "family" {
		fam := p.EntityRef
		if fam == "" {
			fam = p.Family
		}
		if fam == "" {
			fam = "部分"
		}
		subject := fam + " 系列模型"
		if p.Cause == domain.CauseFamilyPrecursor {
			return fmt.Sprintf("【服务状态同步】监测到 %s 当前上游响应变慢或线路承压，我们已提前介入调度备用通道，整体服务暂可用。如遇响应偏慢可稍候重试或临时切换其他系列模型。", subject)
		}
		return fmt.Sprintf("【服务状态同步】监测到 %s 当前出现较大范围上游响应波动，我们正在紧急扩容与切换可用线路，恢复后将第一时间同步。期间建议优先切换其他系列模型继续使用。", subject)
	}
	model := p.ModelRef
	if model == "" {
		model = "部分模型服务"
	}
	if p.Cause == domain.CausePoolExhausted {
		return fmt.Sprintf("【服务状态同步】监测到 %s 当前上游并发通道紧张，部分请求可能出现暂时不可用，我们正在紧急补充与调度可用线路，恢复后将第一时间同步。期间建议可临时切换其他可用模型。", model)
	}
	if p.FailoverRescue {
		return fmt.Sprintf("【服务状态同步】%s 个别上游线路正在波动，系统已自动切换备用通道，当前整体可用性正常。", model)
	}
	if p.SingleUserLoop || p.Cause == domain.CauseCallerQuotaOrBilling {
		return fmt.Sprintf("【无需对外通告】%s 当前异常集中在单个账号或调用方本地限额，整体服务正常。", model)
	}
	return fmt.Sprintf("【服务状态同步】监测到 %s 当前存在上游响应波动，我们已介入调优并优先调度可用线路，恢复后将第一时间同步。期间建议可临时切换其他可用模型。", model)
}

func causeLabelZH(c domain.CauseClass) string {
	return c.LabelZH()
}

type aggBucket struct {
	eligible         int64
	succeeded        int64
	failed           int64
	affectedUsers    int64
	affectedOrgs     int64
	largestUserFail  int64
	authFailed       int64
	paymentFailed    int64
	upstreamLimited  int64
	localSupplyLim   int64
	localCallerLim   int64
	upstream5xx      int64
	transportFailed  int64
	timedOut         int64
	interrupted      int64
	emptyOutput      int64
	attemptFaultReqs int64
	rescued          int64
	exhausted        int64
	unknownCost      int64
	supplierCost     domain.Units
	ttftHist         []int64
	latencyHist      []int64
	distinctMins     map[int64]struct{}
}

func (a *aggBucket) supplyFaultCount() int64 {
	if a == nil {
		return 0
	}
	return a.timedOut + a.upstream5xx + a.authFailed + a.upstreamLimited +
		a.transportFailed + a.paymentFailed + a.localSupplyLim + a.exhausted
}

func (a *aggBucket) nonCallerFailed() int64 {
	if a == nil {
		return 0
	}
	f := a.failed - a.localCallerLim
	if f < 0 {
		return 0
	}
	return f
}

func (a *aggBucket) failureRatio() float64 {
	if a == nil || a.eligible <= 0 {
		return 0
	}
	return float64(a.failed) / float64(a.eligible)
}

func (a *aggBucket) dominantUserShare() float64 {
	if a == nil || a.failed <= 0 {
		return 0
	}
	if a.affectedUsers == 1 {
		return 1.0
	}
	share := float64(a.largestUserFail) / float64(a.failed)
	if share > 1.0 {
		return 1.0
	}
	if share < 0 {
		return 0
	}
	return share
}

func (a *aggBucket) unknownCostRatio() float64 {
	if a == nil || a.eligible <= 0 {
		return 0
	}
	return float64(a.unknownCost) / float64(a.eligible)
}

func addBucket[K comparable](m map[K]*aggBucket, k K, b domain.TrafficBucket) {
	a := m[k]
	if a == nil {
		a = &aggBucket{supplierCost: domain.ZeroUnits}
		m[k] = a
	}
	mergeInto(a, b)
}

func addBucketStr(m map[string]*aggBucket, k string, b domain.TrafficBucket) {
	addBucket(m, k, b)
}

func mergeInto(a *aggBucket, b domain.TrafficBucket) {
	a.eligible += b.Eligible
	a.succeeded += b.Succeeded
	a.failed += b.Failed
	// Conservative distinct-user floor across 1m buckets when 5m exact bucket isn't yet materialized
	if b.AffectedUsers > a.affectedUsers {
		a.affectedUsers = b.AffectedUsers
	}
	if b.AffectedOrgs > a.affectedOrgs {
		a.affectedOrgs = b.AffectedOrgs
	}
	a.largestUserFail += b.LargestUserFailures
	a.authFailed += b.AuthFailed
	a.paymentFailed += b.PaymentFailed
	a.upstreamLimited += b.UpstreamLimited
	a.localSupplyLim += b.LocalSupplyLimited
	a.localCallerLim += b.LocalCallerLimited
	a.upstream5xx += b.Upstream5xx
	a.transportFailed += b.TransportFailed
	a.timedOut += b.TimedOut
	a.interrupted += b.Interrupted
	a.emptyOutput += b.EmptyOutput
	a.attemptFaultReqs += b.AttemptFaultRequests
	a.rescued += b.Rescued
	a.exhausted += b.Exhausted
	a.unknownCost += b.UnknownCostCount
	a.supplierCost = domain.AddUnits(a.supplierCost, b.SupplierCostUnits)
	a.ttftHist = mergeHist(a.ttftHist, b.TTFTHistogram)
	a.latencyHist = mergeHist(a.latencyHist, b.LatencyHistogram)
	if !b.BucketAt.IsZero() {
		if a.distinctMins == nil {
			a.distinctMins = make(map[int64]struct{})
		}
		a.distinctMins[b.BucketAt.UTC().Truncate(time.Minute).Unix()] = struct{}{}
	}
}

func mergeHist(dst, src []int64) []int64 {
	if len(src) == 0 {
		return dst
	}
	if len(dst) < len(src) {
		n := make([]int64, len(src))
		copy(n, dst)
		dst = n
	}
	for i := range src {
		dst[i] += src[i]
	}
	return dst
}

func isKeyUnavailable(k domain.SupplyKeyState, now time.Time) bool {
	if k.ActiveSuppressionReason != "" || k.UpstreamBalancePausedAt != nil {
		return true
	}
	if k.BalanceStatus == "ok" && !k.BalanceUnlimited {
		if k.QuotaWindowExceeded && (k.BalanceCheckedAt == nil || now.Sub(*k.BalanceCheckedAt) <= 20*time.Minute) {
			return true
		}
		if strings.TrimSpace(k.BalanceUnit) != "%" && k.BalanceCheckedAt != nil && now.Sub(*k.BalanceCheckedAt) <= 15*time.Minute && isZeroOrNegDecimal(k.BalanceAmount) {
			return true
		}
	}
	return false
}

func hasActiveSupplyCondition(keys []domain.SupplyKeyState, now time.Time) bool {
	for _, k := range keys {
		if k.Status != "" && k.Status != "active" {
			continue
		}
		if isKeyUnavailable(k, now) {
			return true
		}
	}
	return false
}

// allActiveKeysUnavailable returns true only when a provider has active keys and EVERY active key is
// suppressed, balance-paused, quota-window-exceeded, or confirmed zero-balance. Prevents a single
// paused backup key from falsely marking an otherwise healthy multi-key provider as degraded.
func allActiveKeysUnavailable(keys []domain.SupplyKeyState, now time.Time) bool {
	activeCount := 0
	unavailCount := 0
	for _, k := range keys {
		if k.Status != "" && k.Status != "active" {
			continue
		}
		activeCount++
		if isKeyUnavailable(k, now) {
			unavailCount++
		}
	}
	return activeCount > 0 && unavailCount == activeCount
}

func isSilenced(rules []domain.SilenceRule, kind, ref, modelRef, provRef string, now time.Time) bool {
	for _, r := range rules {
		if now.Before(r.StartsAt) || !now.Before(r.EndsAt) {
			continue
		}
		if r.EntityKind == kind && r.EntityRef == ref {
			return true
		}
		if r.EntityKind == "model" && r.EntityRef == modelRef {
			return true
		}
		if r.EntityKind == "provider" && r.EntityRef == provRef {
			return true
		}
	}
	return false
}

func isZeroOrNegDecimal(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "-") {
		return true
	}
	for _, r := range s {
		if r >= '1' && r <= '9' {
			return false
		}
	}
	return true
}

func firstKeyRef(keys []domain.SupplyKeyState) string {
	if len(keys) == 0 {
		return ""
	}
	return keys[0].KeyRef
}

func clampScore(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func shortUUIDFallback(ref string) string {
	if len(ref) == 36 && ref[8] == '-' && ref[13] == '-' && ref[18] == '-' && ref[23] == '-' {
		return "#" + ref[:8]
	}
	return ref
}

func estimateTTFTorLatencyP95(a *aggBucket) int {
	if a == nil {
		return 0
	}
	if v := domain.EstimatePercentileMs(a.ttftHist, 0.95); v > 0 {
		return v
	}
	return domain.EstimatePercentileMs(a.latencyHist, 0.95)
}

func estimateTTFTorLatencyP50(a *aggBucket) int {
	if a == nil {
		return 0
	}
	if v := domain.EstimatePercentileMs(a.ttftHist, 0.50); v > 0 {
		return v
	}
	return domain.EstimatePercentileMs(a.latencyHist, 0.50)
}

func familyHasLeaderboardPrecursorSignal(f domain.FamilyHealthRow) bool {
	return (f.Failed5m >= 5 && f.FailureRatio5m >= 0.12) ||
		f.Exhausted5m >= 3 ||
		f.DegradedProviders >= 2 ||
		(f.Eligible5m >= 20 && f.P95TTFTMs >= 25000 && f.BaselineP95TTFTMs > 0 && f.TTFTSlopeRatio >= 2.5)
}

// ComputeFamilyHealth computes sorted model-family supply elasticity, TTFT slope, and early-warning posture
// from raw 1m request_model + attempt_model_provider buckets, supply snapshot, and VictoriaMetrics fast signals.
// Exported so httpapi/server.go and detector.Evaluate share one deterministic calculation.
func ComputeFamilyHealth(
	now time.Time,
	reqModel1m []domain.TrafficBucket,
	attemptProv1m []domain.TrafficBucket,
	supply *domain.SupplySnapshot,
	metrics domain.MetricEvidence,
	activePhenomena []domain.Phenomenon,
	impact5m ...[]domain.Impact5mRow,
) []domain.FamilyHealthRow {
	anchor := now.UTC().Truncate(time.Minute)
	cut5m := anchor.Add(-5 * time.Minute)
	baseStart := cut5m.Add(-30 * time.Minute)
	earlyEnd := cut5m.Add(-10 * time.Minute)

	keysByProvider := make(map[string][]domain.SupplyKeyState)
	if supply != nil {
		for _, k := range supply.Keys {
			keysByProvider[k.ProviderRef] = append(keysByProvider[k.ProviderRef], k)
		}
	}

	reqModel5m := make(map[string]*aggBucket)
	reqModelBase := make(map[string]*aggBucket)
	reqModelEarlyBase := make(map[string]*aggBucket)
	for _, b := range reqModel1m {
		if !b.BucketAt.Before(cut5m) {
			addBucketStr(reqModel5m, b.ModelRef, b)
		} else if !b.BucketAt.Before(baseStart) {
			addBucketStr(reqModelBase, b.ModelRef, b)
			if b.BucketAt.Before(earlyEnd) {
				addBucketStr(reqModelEarlyBase, b.ModelRef, b)
			}
		}
	}

	modelPeers := make(map[string]map[string]*aggBucket)
	modelPeersBase := make(map[string]map[string]*aggBucket)
	for _, b := range attemptProv1m {
		if !b.BucketAt.Before(cut5m) {
			if modelPeers[b.ModelRef] == nil {
				modelPeers[b.ModelRef] = make(map[string]*aggBucket)
			}
			addBucketStr(modelPeers[b.ModelRef], b.ProviderRef, b)
		} else if !b.BucketAt.Before(baseStart) {
			if modelPeersBase[b.ModelRef] == nil {
				modelPeersBase[b.ModelRef] = make(map[string]*aggBucket)
			}
			addBucketStr(modelPeersBase[b.ModelRef], b.ProviderRef, b)
		}
	}

	var impactRows []domain.Impact5mRow
	if len(impact5m) > 0 {
		impactRows = impact5m[0]
	}
	impactIdx := domain.BuildImpact5mIndex(impactRows)
	rows, _ := computeFamilyHealthFromAgg(anchor, reqModel5m, reqModelBase, reqModelEarlyBase, modelPeers, modelPeersBase, keysByProvider, metrics, impactIdx, activePhenomena)
	return rows
}

func computeFamilyHealthFromAgg(
	now time.Time,
	reqModel5m map[string]*aggBucket,
	reqModelBase map[string]*aggBucket,
	reqModelEarlyBase map[string]*aggBucket,
	modelPeers map[string]map[string]*aggBucket,
	modelPeersBase map[string]map[string]*aggBucket,
	keysByProvider map[string][]domain.SupplyKeyState,
	metrics domain.MetricEvidence,
	impactIdx domain.Impact5mIndex,
	activePhenomena []domain.Phenomenon,
) ([]domain.FamilyHealthRow, map[string]*aggBucket) {
	type famAcc struct {
		models        map[string]struct{}
		req5m         *aggBucket
		reqBase       *aggBucket
		reqEarly      *aggBucket
		affectedU     int64
		providers     map[string]*aggBucket
		providersBase map[string]*aggBucket
	}
	byFam := make(map[string]*famAcc)
	getFam := func(fam string) *famAcc {
		a := byFam[fam]
		if a == nil {
			a = &famAcc{
				models:        make(map[string]struct{}),
				req5m:         &aggBucket{supplierCost: domain.ZeroUnits},
				reqBase:       &aggBucket{supplierCost: domain.ZeroUnits},
				reqEarly:      &aggBucket{supplierCost: domain.ZeroUnits},
				providers:     make(map[string]*aggBucket),
				providersBase: make(map[string]*aggBucket),
			}
			byFam[fam] = a
		}
		return a
	}

	for model, rm := range reqModel5m {
		fam := domain.ModelFamily(model)
		if fam == "" || rm.eligible <= 0 {
			continue
		}
		fa := getFam(fam)
		fa.models[model] = struct{}{}
		mergeAggInto(fa.req5m, rm)
		// Fallback without exact impact_5m_v1: take max across failing models instead of summing
		// so the same user hitting two models in one family is never double-counted.
		if rm.nonCallerFailed() > 0 && rm.affectedUsers > fa.affectedU {
			fa.affectedU = rm.affectedUsers
		}
	}
	for model, base := range reqModelBase {
		fam := domain.ModelFamily(model)
		if fam == "" {
			continue
		}
		if fa, ok := byFam[fam]; ok {
			mergeAggInto(fa.reqBase, base)
		}
	}
	for model, eb := range reqModelEarlyBase {
		fam := domain.ModelFamily(model)
		if fam == "" {
			continue
		}
		if fa, ok := byFam[fam]; ok {
			mergeAggInto(fa.reqEarly, eb)
		}
	}
	for model, peers := range modelPeers {
		fam := domain.ModelFamily(model)
		if fam == "" {
			continue
		}
		for provRef, pAgg := range peers {
			if provRef == "" || pAgg.eligible <= 0 {
				continue
			}
			fa := getFam(fam)
			fa.models[model] = struct{}{}
			dst := fa.providers[provRef]
			if dst == nil {
				dst = &aggBucket{supplierCost: domain.ZeroUnits}
				fa.providers[provRef] = dst
			}
			mergeAggInto(dst, pAgg)
		}
	}
	for model, peers := range modelPeersBase {
		fam := domain.ModelFamily(model)
		if fam == "" {
			continue
		}
		fa, ok := byFam[fam]
		if !ok {
			continue
		}
		for provRef, pAgg := range peers {
			if provRef == "" || pAgg.eligible <= 0 {
				continue
			}
			dst := fa.providersBase[provRef]
			if dst == nil {
				dst = &aggBucket{supplierCost: domain.ZeroUnits}
				fa.providersBase[provRef] = dst
			}
			mergeAggInto(dst, pAgg)
		}
	}

	activeFamPh := make(map[string]string)
	for _, p := range activePhenomena {
		if p.Lifecycle == domain.LifecycleResolved {
			continue
		}
		if p.EntityKind == "family" && p.EntityRef != "" {
			activeFamPh[p.EntityRef] = p.ID
			getFam(p.EntityRef)
		}
	}

	rows := make([]domain.FamilyHealthRow, 0, len(byFam))
	agg5mOut := make(map[string]*aggBucket, len(byFam))
	for fam, fa := range byFam {
		models := make([]string, 0, len(fa.models))
		for m := range fa.models {
			models = append(models, m)
		}
		sort.Strings(models)

		elig := fa.req5m.eligible
		failed := fa.req5m.nonCallerFailed()
		exhausted := fa.req5m.exhausted
		failRatio := 0.0
		if elig > 0 {
			failRatio = math.Round((float64(failed)/float64(elig))*10000) / 10000
		}

		affectedUsers := fa.affectedU
		if exactFam, ok := impactIdx.ByFamily[fam]; ok {
			affectedUsers = exactFam.UnrescuedUsers
		}

		p50TTFT := estimateTTFTorLatencyP50(fa.req5m)
		p95TTFT := estimateTTFTorLatencyP95(fa.req5m)
		baseP95 := estimateTTFTorLatencyP95(fa.reqBase)
		if earlyP95 := estimateTTFTorLatencyP95(fa.reqEarly); fa.reqEarly.eligible >= 10 && earlyP95 > 0 && (baseP95 == 0 || earlyP95 < baseP95) {
			baseP95 = earlyP95
		}
		ttftSlope := 0.0
		if baseP95 > 0 && p95TTFT > 0 {
			ttftSlope = math.Round((float64(p95TTFT)/float64(baseP95))*100) / 100
		}

		var activeProv, healthyProv, degradedProv int
		var degradedProvFailed int64
		var cooldown3m int64
		for provRef, pAgg := range fa.providers {
			activeProv++
			cd := metrics.CooldownsByProvider[provRef]
			ff := metrics.FastFaultsByProvider[provRef]
			cooldown3m += cd
			p95Prov := estimateTTFTorLatencyP95(pAgg)
			// Only mark a provider degraded when real traffic is failing, actively cooling down with errors,
			// or ALL active keys are unavailable (and it isn't actively succeeding 100% right now).
			// Never let a single paused backup key or steady reasoning-model TTFT cause a 0%-failure false alarm.
			isDegraded := (pAgg.eligible >= 5 && pAgg.failed >= 3 && pAgg.failureRatio() >= 0.25) ||
				(allActiveKeysUnavailable(keysByProvider[provRef], now) && !(pAgg.eligible >= 3 && pAgg.failed == 0)) ||
				(cd >= 5 && pAgg.failed >= 2) ||
				(ff >= 10 && pAgg.failed >= 3 && pAgg.failureRatio() >= 0.15) ||
				(pAgg.eligible >= 15 && pAgg.failed >= 2 && p95Prov >= 45000 && baseP95 > 0 && float64(p95Prov) >= float64(baseP95)*2.5)
			if isDegraded {
				degradedProv++
				degradedProvFailed += pAgg.failed
			} else {
				healthyProv++
			}
		}
		warmStandbyHealthy := 0
		for provRef, baseAgg := range fa.providersBase {
			if _, in5m := fa.providers[provRef]; in5m {
				continue
			}
			if baseAgg.eligible >= 5 && baseAgg.failureRatio() <= 0.10 && !allActiveKeysUnavailable(keysByProvider[provRef], now) {
				warmStandbyHealthy++
			}
		}
		totalHealthyRedundancy := healthyProv + warmStandbyHealthy
		elasticity := 1.0
		if activeProv > 0 {
			elasticity = math.Round((float64(healthyProv)/float64(activeProv))*10000) / 10000
		}

		// Minimum family traffic gate: never trigger family-level outage/precursor on tiny 4-8 req noise with 0 failures.
		outageFail := elig >= 15 && failRatio >= 0.20 && failed >= 8
		outageExh := exhausted >= 5
		outageElast := elig >= 15 && activeProv >= 2 && degradedProv >= 2 && elasticity <= 0.40 && (failed >= 5 || degradedProvFailed >= 6)

		// Single degraded provider only triggers family elasticity warning when <= 1 healthy provider remains
		// (true single-point-of-failure risk) OR >= 2 providers degrade simultaneously.
		preElast := elig >= 15 && activeProv >= 2 &&
			((degradedProv >= 2 && elasticity <= 0.60 && (failed >= 3 || degradedProvFailed >= 5 || cooldown3m >= 6)) ||
				(degradedProv >= 1 && totalHealthyRedundancy <= 1 && elasticity <= 0.60 && (failed >= 3 || degradedProvFailed >= 5 || cooldown3m >= 6)))
		preTTFT := elig >= 20 && p95TTFT >= 25000 && baseP95 > 0 && ttftSlope >= 2.5
		preFail := elig >= 15 && failRatio >= 0.12 && failed >= 5
		preCool := elig >= 15 && cooldown3m >= 6 && activeProv >= 2 && (failed >= 2 || degradedProvFailed >= 3)

		reasons := make([]string, 0, 4)
		if outageExh {
			reasons = append(reasons, fmt.Sprintf("5m 候选池耗尽 20002 达 %d 次", exhausted))
		}
		if outageFail {
			reasons = append(reasons, fmt.Sprintf("5m 失败率 %.1f%%（%d/%d 次）", failRatio*100, failed, elig))
		} else if preFail {
			reasons = append(reasons, fmt.Sprintf("5m 失败率抬升至 %.1f%%（%d/%d 次）", failRatio*100, failed, elig))
		}
		if outageElast {
			reasons = append(reasons, fmt.Sprintf("可用通道跌至 %d/%d（供给弹性 %.0f%%）", healthyProv, activeProv, elasticity*100))
		} else if preElast {
			reasons = append(reasons, fmt.Sprintf("供给弹性收窄至 %.0f%%（%d/%d 通道受损）", elasticity*100, degradedProv, activeProv))
		}
		if preTTFT {
			reasons = append(reasons, fmt.Sprintf("首字 P95 TTFT 抬升至 %.1fs（基线 %.1fs 的 %.1f 倍）", float64(p95TTFT)/1000, float64(baseP95)/1000, ttftSlope))
		}
		if preCool {
			reasons = append(reasons, fmt.Sprintf("近 3m 触发 %d 次密钥冷却切换（VictoriaMetrics 先兆）", cooldown3m))
		}

		status := "healthy"
		switch {
		case outageExh || outageElast || (elig >= 15 && failRatio >= 0.35 && failed >= 8):
			status = "outage"
		case outageFail:
			status = "degraded"
		case preElast || preTTFT || preFail || preCool:
			status = "precursor"
		}

		famDenom := 5.0
		if fa.req5m != nil && float64(len(fa.req5m.distinctMins)) > famDenom {
			famDenom = float64(len(fa.req5m.distinctMins))
		}

		rows = append(rows, domain.FamilyHealthRow{
			Family:                fam,
			Status:                status,
			Models:                models,
			ActiveProviders:       activeProv,
			HealthyProviders:      healthyProv,
			DegradedProviders:     degradedProv,
			ElasticityRatio:       elasticity,
			Eligible5m:            elig,
			RPM5m:                 math.Round((float64(elig)/famDenom)*10) / 10,
			Failed5m:              failed,
			Exhausted5m:           exhausted,
			FailureRatio5m:        failRatio,
			AffectedUsers5m:       affectedUsers,
			P50TTFTMs:             p50TTFT,
			P95TTFTMs:             p95TTFT,
			BaselineP95TTFTMs:     baseP95,
			TTFTSlopeRatio:        ttftSlope,
			CooldownTransitions3m: cooldown3m,
			ActivePhenomenonID:    activeFamPh[fam],
			PrecursorReasons:      reasons,
		})
		agg5mOut[fam] = fa.req5m
	}

	statusRank := func(st string) int {
		switch st {
		case "outage":
			return 3
		case "degraded":
			return 2
		case "precursor":
			return 1
		default:
			return 0
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if ri, rj := statusRank(rows[i].Status), statusRank(rows[j].Status); ri != rj {
			return ri > rj
		}
		if rows[i].FailureRatio5m != rows[j].FailureRatio5m {
			return rows[i].FailureRatio5m > rows[j].FailureRatio5m
		}
		if rows[i].Eligible5m != rows[j].Eligible5m {
			return rows[i].Eligible5m > rows[j].Eligible5m
		}
		return rows[i].Family < rows[j].Family
	})
	return rows, agg5mOut
}

func buildFamilyEvidence(f domain.FamilyHealthRow, isOutage bool) []domain.EvidenceItem {
	items := make([]domain.EvidenceItem, 0, len(f.PrecursorReasons)+1)
	pts := 35
	if isOutage {
		pts = 50
	}
	for i, reason := range f.PrecursorReasons {
		code := fmt.Sprintf("family_signal_%d", i+1)
		metricV := 0.0
		if strings.Contains(reason, "TTFT") && f.TTFTSlopeRatio > 0 {
			code = "family_ttft_slope"
			metricV = f.TTFTSlopeRatio
		}
		items = append(items, domain.EvidenceItem{
			Code:    code,
			Title:   fmt.Sprintf("%s 全系供给信号", f.Family),
			Detail:  reason,
			Passed:  true,
			Points:  pts,
			MetricV: metricV,
		})
	}
	if len(items) == 0 {
		items = append(items, domain.EvidenceItem{
			Code:   "family_elasticity",
			Title:  fmt.Sprintf("%s 全系供给弹性承压", f.Family),
			Detail: fmt.Sprintf("健康通道 %d/%d（弹性 %.0f%%），5m 失败率 %.1f%%", f.HealthyProviders, f.ActiveProviders, f.ElasticityRatio*100, f.FailureRatio5m*100),
			Passed: true,
			Points: pts,
		})
	}
	return items
}

func mergeAggInto(dst, src *aggBucket) {
	if dst == nil || src == nil {
		return
	}
	dst.eligible += src.eligible
	dst.succeeded += src.succeeded
	dst.failed += src.failed
	if src.affectedUsers > dst.affectedUsers {
		dst.affectedUsers = src.affectedUsers
	}
	if src.affectedOrgs > dst.affectedOrgs {
		dst.affectedOrgs = src.affectedOrgs
	}
	dst.largestUserFail += src.largestUserFail
	dst.authFailed += src.authFailed
	dst.paymentFailed += src.paymentFailed
	dst.upstreamLimited += src.upstreamLimited
	dst.localSupplyLim += src.localSupplyLim
	dst.localCallerLim += src.localCallerLim
	dst.upstream5xx += src.upstream5xx
	dst.transportFailed += src.transportFailed
	dst.timedOut += src.timedOut
	dst.interrupted += src.interrupted
	dst.emptyOutput += src.emptyOutput
	dst.attemptFaultReqs += src.attemptFaultReqs
	dst.rescued += src.rescued
	dst.exhausted += src.exhausted
	dst.unknownCost += src.unknownCost
	dst.supplierCost = domain.AddUnits(dst.supplierCost, src.supplierCost)
	dst.ttftHist = mergeHist(dst.ttftHist, src.ttftHist)
	dst.latencyHist = mergeHist(dst.latencyHist, src.latencyHist)
	if len(src.distinctMins) > 0 {
		if dst.distinctMins == nil {
			dst.distinctMins = make(map[int64]struct{}, len(src.distinctMins))
		}
		for k := range src.distinctMins {
			dst.distinctMins[k] = struct{}{}
		}
	}
}
