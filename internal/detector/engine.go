package detector

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
)

// EvalInput bundles one evaluation cycle's normalized facts from all active adapters and store state.
type EvalInput struct {
	Now            time.Time
	SourceID       string
	ReqModel1m     []domain.TrafficBucket // last 5m per-minute request_model buckets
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
}

// EvalOutput holds updated phenomena, timeline events, and newly detected cliff candidates.
type EvalOutput struct {
	Phenomena    []domain.Phenomenon
	Events       []domain.PhenomenonEvent
	CliffSamples []domain.CliffSample
}

// Evaluate runs the deterministic phenomenon state machine and 6-cause classifier.
func Evaluate(in EvalInput) EvalOutput {
	now := in.Now.UTC()
	var out EvalOutput
	seenFP := make(map[string]bool)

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
	modelPeers := make(map[string]map[string]*aggBucket) // model -> provider -> 5m agg
	provModels := make(map[string]map[string]*aggBucket) // provider -> model -> 5m agg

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

	// Build 5m request_model aggregates for user experience & single-user detection
	reqModel5m := make(map[string]*aggBucket)
	for _, b := range in.ReqModel1m {
		if !b.BucketAt.Before(now5mCut) {
			addBucketStr(reqModel5m, b.ModelRef, b)
		}
	}

	// Index error summaries by (provider, model)
	errByMP := make(map[mpKey][]domain.ErrorSignature)
	for _, es := range in.ErrorSummary {
		k := mpKey{model: es.ModelRef, prov: es.ProviderRef}
		errByMP[k] = append(errByMP[k], es)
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
			p, evs := transitionPhenomenon(
				in, seenFP, "model", model, model, model, "", "", "",
				domain.CauseModelSupply, domain.ConfidenceSuspected, 85, rm, nil, evItems, nil, now,
			)
			if p != nil {
				out.Phenomena = append(out.Phenomena, *p)
				out.Events = append(out.Events, evs...)
			}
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
		p, evs := transitionPhenomenon(
			in, seenFP, "proxy", "egress-proxy", "出站代理链路", "", "", "", "",
			domain.CauseProxyEgress, conf, 85, synth, nil, evItems, nil, now,
		)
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
		// Use attempt-level stats for supply fault; cross-reference request-level UX for penetration
		p, evs := transitionPhenomenon(
			in, seenFP, "provider", k.prov, display, k.model, k.prov, firstKeyRef(provKeys), poolID,
			cause, conf, score, cur, reqAgg, evItems, errByMP[k], now,
		)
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
		// Require meaningful single-user storm volume (>= 15 failures in 5m AND >= 10% failure ratio,
		// OR an extreme burst >= 50 failures) so healthy 1-2% background errors never clutter the feed.
		if rm.failed < 15 || (rm.failureRatio() < 0.10 && rm.failed < 50) {
			continue
		}
		domShare := rm.dominantUserShare()
		if rm.affectedUsers == 1 || domShare >= 0.80 {
			evDetail := fmt.Sprintf("受影响用户 %d 人，最大单用户占失败 %.0f%%（%d/%d 次）", rm.affectedUsers, domShare*100, rm.largestUserFail, rm.failed)
			if rm.affectedUsers == 1 && rm.largestUserFail <= 0 {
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
			p, evs := transitionPhenomenon(
				in, seenFP, "model", model, model, model, "", "", "",
				cause, domain.ConfidenceObserved, 70, rm, rm, evItems, nil, now,
			)
			if p != nil {
				out.Phenomena = append(out.Phenomena, *p)
				out.Events = append(out.Events, evs...)
			}
		}
	}

	// --- Pass 5: Resolve active phenomena that have stayed healthy ---
	for fp, active := range in.ExistingActive {
		if seenFP[fp] {
			continue
		}
		// Check recovery hysteresis: need traffic or confirmed supply recovery (no auto-resolve on blind/missing data).
		hasSample := false
		healthy := false
		if active.EntityKind == "provider" && active.ModelRef != "" {
			if cur := mpNow[mpKey{model: active.ModelRef, prov: active.ProviderRef}]; cur != nil && cur.eligible >= 10 {
				hasSample = true
				healthy = cur.failureRatio() <= 0.05
			} else if active.ConfirmedFact {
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
				healthy = rm.failureRatio() <= 0.05
			}
		}

		if !hasSample {
			continue
		}
		updated := active
		updated.UpdatedAt = now
		if healthy {
			updated.ConsecutiveHealthy++
			updated.ConsecutiveAbnormal = 0
			need := 5
			if updated.Lifecycle == domain.LifecycleEmerging {
				need = 3
			}
			if updated.ConsecutiveHealthy >= need {
				updated.Lifecycle = domain.LifecycleResolved
				t := now
				updated.ResolvedAt = &t
				out.Events = append(out.Events, domain.PhenomenonEvent{
					ID:           fmt.Sprintf("ev_%s_res_%d", updated.ID, now.Unix()),
					PhenomenonID: updated.ID,
					EpisodeID:    updated.EpisodeID,
					Timestamp:    now,
					Kind:         "resolved",
					Summary:      fmt.Sprintf("连续 %d 个有效窗口恢复正常（失败率 ≤ 5%%），自动归档为已恢复", need),
				})
			}
			out.Phenomena = append(out.Phenomena, updated)
		}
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
	for _, k := range provKeys {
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
		// Fresh (<=15m), finite, status=="ok" balance <= 0
		if k.BalanceStatus == "ok" && !k.BalanceUnlimited && k.BalanceCheckedAt != nil && now.Sub(*k.BalanceCheckedAt) <= 15*time.Minute {
			if isZeroOrNegDecimal(k.BalanceAmount) {
				ev = append(ev, domain.EvidenceItem{Code: "db_zero_balance", Title: "上游余额核实归零", Detail: fmt.Sprintf("密钥 %s 最新余额 %s %s（%s 核实）", k.KeyName, k.BalanceAmount, k.BalanceUnit, k.BalanceCheckedAt.Format("15:04")), Passed: true, Points: 95})
				return domain.CauseBalanceZero, domain.ConfidenceConfirmed, 95, ev, false
			}
		}
	}

	if cur.localSupplyLim >= 5 && cur.failed > 0 && float64(cur.localSupplyLim)/float64(cur.failed) >= 0.60 {
		ev = append(ev, domain.EvidenceItem{Code: "local_supply_quota", Title: "命中网关配置的供应商侧本地限额", Detail: fmt.Sprintf("窗口内 %d 次触发 provider/provider_key 级 local_quota", cur.localSupplyLim), Passed: true, Points: 95})
		return domain.CauseLocalSupplyCredit, domain.ConfidenceConfirmed, 95, ev, false
	}

	// Minimum anomaly gate before running heuristic inference
	if cur.eligible < 10 || cur.failed < 3 || cur.failureRatio() < 0.15 {
		return "", "", 0, nil, false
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

	p95 := domain.EstimatePercentileMs(cur.latencyHist, 0.95)
	if p95 >= 30000 || (cur.eligible >= 10 && float64(cur.interrupted+cur.emptyOutput)/float64(cur.eligible) >= 0.15) {
		ev = append(ev, domain.EvidenceItem{Code: "latency_or_stream", Title: "延迟/断流/空回复劣化", Detail: fmt.Sprintf("P95 耗时 %dms，流中断 %d 次，空回复 %d 次", p95, cur.interrupted, cur.emptyOutput), Passed: true, Points: 60})
		return domain.CauseLatencyDegradation, domain.ConfidenceObserved, 60, ev, false
	}

	return "", "", 0, nil, false
}

func transitionPhenomenon(
	in EvalInput,
	seenFP map[string]bool,
	entityKind, entityRef, display, modelRef, provRef, keyRef, poolID string,
	cause domain.CauseClass,
	conf domain.Confidence,
	causeScore int,
	primary *aggBucket,
	reqUX *aggBucket,
	evItems []domain.EvidenceItem,
	sigs []domain.ErrorSignature,
	now time.Time,
) (*domain.Phenomenon, []domain.PhenomenonEvent) {
	fp := domain.PhenomenonFingerprint(in.SourceID, entityKind, entityRef, modelRef, cause.Family())
	seenFP[fp] = true

	// Compute user impact metrics
	N := primary.eligible
	F := primary.failed
	U := primary.affectedUsers
	O := primary.affectedOrgs
	D := primary.dominantUserShare()
	p := primary.failureRatio()
	A := primary.attemptFaultReqs
	R := primary.rescued
	if A == 0 && entityKind == "provider" {
		A = F
	}
	q := 0.0
	if A > 0 {
		q = float64(R) / float64(A)
	}
	p95TTFT := domain.EstimatePercentileMs(primary.ttftHist, 0.95)
	if reqUX != nil {
		if reqUX.ttftHist != nil {
			p95TTFT = domain.EstimatePercentileMs(reqUX.ttftHist, 0.95)
		}
		if U == 0 {
			U = reqUX.affectedUsers
		}
		if O == 0 {
			O = reqUX.affectedOrgs
		}
	}
	if U == 1 && F > 0 {
		D = 1.0
	}

	singleUser := U == 1 || D >= 0.80 || cause == domain.CauseSingleUserLoop
	rescuedHeavy := A >= 10 && q >= 0.80

	// Check existing active or recently resolved (30m reopen window)
	var ph domain.Phenomenon
	var events []domain.PhenomenonEvent
	isNew := false

	if existing, ok := in.ExistingActive[fp]; ok {
		ph = existing
		ph.ConsecutiveAbnormal++
		ph.ConsecutiveHealthy = 0
	} else if recent, ok := in.RecentResolved[fp]; ok && recent.ResolvedAt != nil && now.Sub(*recent.ResolvedAt) <= 30*time.Minute {
		ph = recent
		ph.EpisodeID = fmt.Sprintf("ep_%s_%d", fp[:8], now.Unix())
		ph.Lifecycle = domain.LifecycleEmerging
		ph.ResolvedAt = nil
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

	// State transitions (emerging -> degraded)
	prevState := ph.Lifecycle
	fastDegraded := N >= 30 && F >= 15 && p >= 0.60 && U >= 5 && D <= 0.50
	normalDegraded := ph.ConsecutiveAbnormal >= 2 && N >= 30 && F >= 8 && p >= 0.20 && U >= 3
	rescuedDegraded := A >= 10 && U >= 3 && q >= 0.80 && p >= 0.40
	confirmedSupply := conf == domain.ConfidenceConfirmed && cause.Family() == "quota_supply"

	if ph.Lifecycle == domain.LifecycleEmerging && (fastDegraded || normalDegraded || rescuedDegraded || confirmedSupply) {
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
	ph.Cause = cause
	ph.Confidence = conf
	ph.CauseScore = causeScore
	ph.HotScore = math.Round(hot*10) / 10
	ph.SupplyRisk = math.Round(supplyRisk*10) / 10
	ph.SingleUserLoop = singleUser
	ph.FailoverRescue = rescuedHeavy
	ph.ConfirmedFact = confirmedSupply
	ph.Silenced = isSilenced(in.Silences, entityKind, entityRef, modelRef, provRef, now)
	ph.EligibleRequests = N
	ph.FailedRequests = F
	ph.FailureRatio = math.Round(p*1000) / 1000
	ph.AffectedUsers = U
	ph.AffectedOrgs = O
	ph.DominantUserShare = math.Round(D*1000) / 1000
	ph.RescuedRatio = math.Round(q*1000) / 1000
	ph.P95TTFTMs = p95TTFT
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
	} else if prevState != ph.Lifecycle && ph.Lifecycle == domain.LifecycleDegraded {
		events = append(events, domain.PhenomenonEvent{
			ID: fmt.Sprintf("ev_%s_deg_%d", ph.ID, now.Unix()), PhenomenonID: ph.ID, EpisodeID: ph.EpisodeID,
			Timestamp: now, Kind: "escalated", Summary: "异常持续满足受损门槛，升级为 degraded", Evidence: evItems,
		})
	}

	return &ph, events
}

func buildHeadline(p domain.Phenomenon) string {
	causeLabel := p.Cause.LabelZH()
	switch {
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
		return fmt.Sprintf("[已救回 %.0f%%] %s · %s（用户基本无感，供给侧持续受损）", p.RescuedRatio*100, p.EntityDisplay, causeLabel)
	default:
		if p.AffectedUsers <= 0 {
			return fmt.Sprintf("[供给异常] %s · %s（失败率 %.1f%%）", p.EntityDisplay, causeLabel, p.FailureRatio*100)
		}
		return fmt.Sprintf("[穿透 %d 人] %s · %s（失败率 %.1f%%）", p.AffectedUsers, p.EntityDisplay, causeLabel, p.FailureRatio*100)
	}
}

func buildSummary(p domain.Phenomenon) string {
	if p.AffectedUsers <= 0 && p.AffectedOrgs <= 0 {
		return fmt.Sprintf("近 5 分钟有效请求 %d 次，失败 %d 次（%.1f%%），暂未归属到具体用户；判定：%s（置信度：%s，证据分 %d/100）。",
			p.EligibleRequests, p.FailedRequests, p.FailureRatio*100, p.Cause.LabelZH(), p.Confidence.LabelZH(), p.CauseScore)
	}
	if p.AffectedUsers <= 0 {
		return fmt.Sprintf("近 5 分钟有效请求 %d 次，失败 %d 次（%.1f%%），波及 %d 个组织（暂未归属到具体用户）；判定：%s（置信度：%s，证据分 %d/100）。",
			p.EligibleRequests, p.FailedRequests, p.FailureRatio*100, p.AffectedOrgs, p.Cause.LabelZH(), p.Confidence.LabelZH(), p.CauseScore)
	}
	return fmt.Sprintf("近 5 分钟有效请求 %d 次，失败 %d 次（%.1f%%），波及 %d 个独立用户 / %d 个组织；判定：%s（置信度：%s，证据分 %d/100）。",
		p.EligibleRequests, p.FailedRequests, p.FailureRatio*100, p.AffectedUsers, p.AffectedOrgs, p.Cause.LabelZH(), p.Confidence.LabelZH(), p.CauseScore)
}

// buildSanitizedPublicDraft generates a ready-to-copy user announcement with ZERO provider/key/balance/user-count leaks.
func buildSanitizedPublicDraft(p domain.Phenomenon) string {
	model := p.ModelRef
	if model == "" {
		model = "部分模型服务"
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

func hasActiveSupplyCondition(keys []domain.SupplyKeyState, now time.Time) bool {
	for _, k := range keys {
		if k.ActiveSuppressionReason != "" || k.UpstreamBalancePausedAt != nil {
			return true
		}
		if k.BalanceStatus == "ok" && !k.BalanceUnlimited && k.BalanceCheckedAt != nil && now.Sub(*k.BalanceCheckedAt) <= 15*time.Minute && isZeroOrNegDecimal(k.BalanceAmount) {
			return true
		}
	}
	return false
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
