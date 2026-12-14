package collector

import (
	"context"
	"log/slog"
	"math/rand"
	"sync"
	"time"

	"github.com/Zzhihon/gatepulse/internal/calibration"
	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/detector"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/notify"
	"github.com/Zzhihon/gatepulse/internal/ports"
	"github.com/Zzhihon/gatepulse/internal/projection"
)

// Runner coordinates periodic 60s ingestion, 1m->5m rollup, deterministic detection,
// baseline calibration, atomic public snapshot publishing, outbox delivery, and retention GC.
type Runner struct {
	cfg        config.Config
	gateway    ports.GatewayAdapter
	metrics    ports.MetricsAdapter
	logs       ports.LogsAdapter
	store      ports.Store
	publisher  *projection.Builder
	dispatcher *notify.Dispatcher
	logger     *slog.Logger

	mu           sync.RWMutex
	runCtx       context.Context
	lastPollOKAt time.Time
	lastError    string
	consecFails  int
	lastSnap     *domain.PublicSnapshot
	subscribers  map[chan string]struct{}

	backfillMu    sync.Mutex
	backfillState BackfillStatus
}

func NewRunner(
	cfg config.Config,
	gw ports.GatewayAdapter,
	met ports.MetricsAdapter,
	lgs ports.LogsAdapter,
	st ports.Store,
	pub *projection.Builder,
	disp *notify.Dispatcher,
	logger *slog.Logger,
) *Runner {
	if logger == nil {
		logger = slog.Default()
	}
	return &Runner{
		cfg:         cfg,
		gateway:     gw,
		metrics:     met,
		logs:        lgs,
		store:       st,
		publisher:   pub,
		dispatcher:  disp,
		logger:      logger,
		subscribers: make(map[chan string]struct{}),
	}
}

// SeedDefaults populates helpful initial public catalog & subscription profile entries
// on an empty store when running with the built-in demo adapter.
func (r *Runner) SeedDefaults(ctx context.Context) error {
	if r.cfg.Gateway.Type != "demo" {
		return nil
	}
	cat, err := r.store.ListPublicCatalog(ctx)
	if err == nil && len(cat) == 0 {
		defaults := []domain.PublicModelCatalogEntry{
			{Slug: "glm-5", Name: "GLM-5", Group: "Zhipu", ModelRef: "glm-5", Enabled: true, SortOrder: 1},
			{Slug: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6", Group: "Anthropic", ModelRef: "claude-sonnet-4-6", Enabled: true, SortOrder: 2},
			{Slug: "gpt-5-2", Name: "GPT-5.2", Group: "OpenAI", ModelRef: "gpt-5.2", Enabled: true, SortOrder: 3},
			{Slug: "deepseek-v4", Name: "DeepSeek V4", Group: "DeepSeek", ModelRef: "deepseek-v4", Enabled: true, SortOrder: 4},
		}
		for _, c := range defaults {
			_ = r.store.UpsertPublicCatalog(ctx, c)
		}
	}
	profs, err := r.store.ListSubscriptionProfiles(ctx)
	if err == nil && len(profs) == 0 {
		_ = r.store.UpsertSubscriptionProfile(ctx, domain.SubscriptionProfile{
			ID:            "sp-zhipu-coding",
			PoolID:        "pool-zhipu-coding",
			DisplayName:   "智谱 GLM Coding Plan",
			ProviderRef:   "prov-zhipu-coding",
			BillingMode:   "subscription",
			WindowKind:    "rolling",
			WindowSeconds: 18000,
			Timezone:      "Asia/Shanghai",
			ResetRule:     "5h 滚动窗口",
			Consumption:   "supplier_cost",
			ManualCeiling: domain.Units("1450000000000"), // 145 credits / 5h reference
			MemberKeys:    []string{"key-zhipu-sub-01"},
			Notes:         "Coding Plan 订阅池；打满后常表现为连续 429/500 阶跃断崖",
			Version:       1,
		})
	}
	return nil
}

// SubscribeSSE registers a channel notified on every completed poll cycle.
func (r *Runner) SubscribeSSE() (chan string, func()) {
	ch := make(chan string, 4)
	r.mu.Lock()
	r.subscribers[ch] = struct{}{}
	r.mu.Unlock()
	return ch, func() {
		r.mu.Lock()
		delete(r.subscribers, ch)
		close(ch)
		r.mu.Unlock()
	}
}

func (r *Runner) broadcast(event string) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for ch := range r.subscribers {
		select {
		case ch <- event:
		default:
		}
	}
}

// Status returns collector freshness and error telemetry for health endpoints.
func (r *Runner) Status() (lastOK time.Time, lastErr string, stale bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.lastPollOKAt, r.lastError, r.consecFails >= 3
}

// LatestPublicSnapshot returns the latest sanitized snapshot built by internal runner.
func (r *Runner) LatestPublicSnapshot() *domain.PublicSnapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.lastSnap
}

// SupportsSessionSamples reports whether the configured gateway adapter supports session drilldown.
func (r *Runner) SupportsSessionSamples() bool {
	if r == nil || r.gateway == nil {
		return false
	}
	_, ok := r.gateway.(ports.SessionSampleAdapter)
	return ok
}

// SampleSessions queries optional on-demand anomalous request samples from the gateway adapter.
func (r *Runner) SampleSessions(ctx context.Context, w domain.Window, model, provider string, limit int) ([]domain.SessionSample, bool, error) {
	if r == nil || r.gateway == nil {
		return nil, false, nil
	}
	sampler, ok := r.gateway.(ports.SessionSampleAdapter)
	if !ok {
		return nil, false, nil
	}
	items, err := sampler.SampleSessions(ctx, w, model, provider, limit)
	if err != nil {
		return nil, true, err
	}
	if items == nil {
		items = []domain.SessionSample{}
	}
	return items, true, nil
}

// P0Insights queries optional multi-perspective executive insights from the gateway adapter.
// A nil result with nil error means the backing database does not expose p0_insights_v1 yet.
func (r *Runner) P0Insights(ctx context.Context, w domain.Window) (*domain.P0Insights, bool, error) {
	if r == nil || r.gateway == nil {
		return nil, false, nil
	}
	provider, ok := r.gateway.(ports.P0InsightsAdapter)
	if !ok {
		return nil, false, nil
	}
	ins, err := provider.P0Insights(ctx, w)
	if err != nil {
		return nil, true, err
	}
	if ins == nil {
		return nil, false, nil
	}
	ins.Normalize()
	return ins, true, nil
}

// Run starts the blocking polling loop until ctx is cancelled.
func (r *Runner) Run(ctx context.Context) {
	r.mu.Lock()
	r.runCtx = ctx
	r.mu.Unlock()
	// Immediate initial bootstrap cycle (2 back-to-back ticks in demo mode so hysteresis settles for preview)
	r.RunOnce(ctx, time.Now().UTC())
	if r.cfg.Gateway.Type == "demo" {
		r.RunOnce(ctx, time.Now().UTC().Add(time.Minute))
	}

	baseInterval := r.cfg.Engine.PollInterval
	if baseInterval < 10*time.Second {
		baseInterval = 60 * time.Second
	}
	gcTicker := time.NewTicker(10 * time.Minute)
	defer gcTicker.Stop()

	for {
		r.mu.RLock()
		fails := r.consecFails
		r.mu.RUnlock()

		wait := baseInterval + time.Duration(rand.Intn(5000))*time.Millisecond
		if fails >= 3 {
			wait = 5 * time.Minute
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-gcTicker.C:
			if pruned, err := r.store.PruneExpired(ctx, time.Now().UTC(), r.cfg.Storage.RetentionDays); err != nil {
				r.logger.Warn("retention prune error", "err", err)
			} else if pruned > 0 {
				r.logger.Info("retention pruned expired rows", "rows", pruned)
			}
		case <-timer.C:
			r.RunOnce(ctx, time.Now().UTC())
		}
	}
}

// RunOnce executes a single deterministic poll -> store -> detect -> calibrate -> publish -> notify cycle.
func (r *Runner) RunOnce(ctx context.Context, now time.Time) {
	now = now.UTC().Truncate(time.Minute)
	hotWin := domain.Window{From: now.Add(-5 * time.Minute), To: now}
	if r.cfg.Gateway.Type == "demo" {
		// Seed 35m baseline window in demo mode so cliff detection works immediately
		hotWin = domain.Window{From: now.Add(-35 * time.Minute), To: now}
	}

	buckets, err := r.gateway.Traffic(ctx, hotWin)
	if err != nil {
		r.recordPollError(err)
		return
	}
	if err := r.store.UpsertTrafficBuckets1m(ctx, buckets); err != nil {
		r.recordPollError(err)
		return
	}

	// Materialize 5m bucket rollup idempotently
	r.rollup5m(ctx, buckets, now.Add(-5*time.Minute).Truncate(5*time.Minute))

	if topUsers, err := r.gateway.TopUsers(ctx, domain.Window{From: now.Add(-5 * time.Minute), To: now}); err == nil {
		_ = r.store.ReplaceUserErrors(ctx, now, topUsers)
	}

	var supplySnap *domain.SupplySnapshot
	if sup, err := r.gateway.Supply(ctx); err == nil {
		_ = r.store.SaveSupplySnapshot(ctx, sup)
		supplySnap = &sup
	} else {
		r.logger.Warn("gateway supply snapshot failed; falling back to cached snapshot", "source_id", r.gateway.ID(), "err", err)
		supplySnap, _ = r.store.LatestSupplySnapshot(ctx, r.gateway.ID())
	}

	// Read last 35m buckets from store for cliff & baseline comparison
	srcID := r.gateway.ID()
	reqModel1m, _ := r.store.ListTrafficBuckets1m(ctx, srcID, domain.GrainRequestModel, now.Add(-5*time.Minute), now)
	attProv1m, _ := r.store.ListTrafficBuckets1m(ctx, srcID, domain.GrainAttemptModelProvider, now.Add(-35*time.Minute), now)
	attKey1m, _ := r.store.ListTrafficBuckets1m(ctx, srcID, domain.GrainAttemptModelKey, now.Add(-35*time.Minute), now)

	// Anomaly-triggered error summary + optional Metrics & Loki supplementary evidence
	hasAnyAnomaly := false
	for _, b := range attProv1m {
		if !b.BucketAt.Before(now.Add(-5*time.Minute)) && b.Eligible >= 10 && b.FailureRatio() >= 0.15 {
			hasAnyAnomaly = true
			break
		}
	}
	var errSummary []domain.ErrorSignature
	var metricEv domain.MetricEvidence
	var logEv []domain.LogEvidence
	if hasAnyAnomaly {
		errSummary, _ = r.gateway.ErrorSummary(ctx, domain.Window{From: now.Add(-5 * time.Minute), To: now})
		if r.metrics != nil {
			metricEv, _ = r.metrics.Evidence(ctx, domain.EntityRef{SourceID: srcID, Kind: "proxy"}, domain.Window{From: now.Add(-5 * time.Minute), To: now})
		}
		if r.logs != nil && metricEv.ProxyFaultRatio >= 0.40 {
			logEv, _ = r.logs.Evidence(ctx, domain.EntityRef{SourceID: srcID, Kind: "proxy"}, domain.Window{From: now.Add(-5 * time.Minute), To: now}, []domain.LogEvidenceKind{domain.LogKindProxyFailure})
		}
	}

	// Load profiles, baselines, silences, existing active & recently resolved phenomena
	profilesList, _ := r.store.ListSubscriptionProfiles(ctx)
	profilesMap := make(map[string]domain.SubscriptionProfile)
	rollingUse := make(map[string]domain.Units)
	for _, pr := range profilesList {
		profilesMap[pr.PoolID] = pr
		winSec := pr.WindowSeconds
		if winSec <= 0 {
			winSec = 18000
		}
		// Compute rolling pool consumption from stored 5m + 1m attempt_model_provider buckets
		rollingUse[pr.PoolID] = r.computePoolConsumption(ctx, srcID, pr, now.Add(-time.Duration(winSec)*time.Second), now)
	}
	baselinesList, _ := r.store.ListQuotaBaselines(ctx)
	baselinesMap := make(map[string]domain.QuotaBaseline)
	for _, bl := range baselinesList {
		baselinesMap[bl.PoolID] = bl
	}
	silences, _ := r.store.ListActiveSilences(ctx, now)

	allPh, _ := r.store.ListPhenomena(ctx, true, 200)
	existingActive := make(map[string]domain.Phenomenon)
	recentResolved := make(map[string]domain.Phenomenon)
	for _, p := range allPh {
		if p.Lifecycle == domain.LifecycleEmerging || p.Lifecycle == domain.LifecycleDegraded {
			existingActive[p.Fingerprint] = p
		} else if p.ResolvedAt != nil && now.Sub(*p.ResolvedAt) <= 30*time.Minute {
			recentResolved[p.Fingerprint] = p
		}
	}

	evalOut := detector.Evaluate(detector.EvalInput{
		Now:            now,
		SourceID:       srcID,
		ReqModel1m:     reqModel1m,
		AttemptProv1m:  attProv1m,
		AttemptKey1m:   attKey1m,
		RollingPoolUse: rollingUse,
		Supply:         supplySnap,
		ErrorSummary:   errSummary,
		Metrics:        metricEv,
		LogEvidence:    logEv,
		Profiles:       profilesMap,
		Baselines:      baselinesMap,
		Silences:       silences,
		ExistingActive: existingActive,
		RecentResolved: recentResolved,
	})

	for _, p := range evalOut.Phenomena {
		prev, hadPrev := existingActive[p.Fingerprint]
		if err := r.store.UpsertPhenomenon(ctx, p); err != nil {
			r.logger.Warn("upsert phenomenon failed", "id", p.ID, "err", err)
			continue
		}
		// Enqueue ordered notification on degraded penetration or recovery
		if r.dispatcher != nil && !p.Silenced && !p.SingleUserLoop {
			shouldFire := p.Lifecycle == domain.LifecycleDegraded &&
				p.AffectedUsers >= int64(r.cfg.Notify.MinAffectedUsers) &&
				(!hadPrev || prev.Lifecycle != domain.LifecycleDegraded)
			shouldResolve := p.Lifecycle == domain.LifecycleResolved && hadPrev && prev.Lifecycle == domain.LifecycleDegraded
			if shouldFire {
				_ = r.dispatcher.Enqueue(ctx, p, 1, "firing", r.cfg.Server.PublicBaseURL)
			} else if shouldResolve {
				_ = r.dispatcher.Enqueue(ctx, p, 2, "resolved", r.cfg.Server.PublicBaseURL)
			}
		}
	}
	for _, ev := range evalOut.Events {
		_ = r.store.AppendPhenomenonEvent(ctx, ev)
	}
	for _, cs := range evalOut.CliffSamples {
		_ = r.store.UpsertCliffSample(ctx, cs)
	}

	// Flush pending ordered notifications
	if r.dispatcher != nil {
		r.dispatcher.FlushDue(ctx, now)
	}

	// Build & atomically publish physically isolated PublicSnapshot
	r.mu.Lock()
	r.lastPollOKAt = now
	r.lastError = ""
	r.consecFails = 0
	r.mu.Unlock()

	if err := r.PublishPublicStatus(ctx, now, reqModel1m); err != nil {
		r.logger.Warn("publish public snapshot failed", "err", err)
	}
	r.broadcast("tick")
}

// PublishPublicStatus recomputes and atomically writes the sanitized public snapshot.
func (r *Runner) PublishPublicStatus(ctx context.Context, now time.Time, reqModel1m []domain.TrafficBucket) error {
	if r.publisher == nil || !r.cfg.PublicStatus.Enabled {
		return nil
	}
	if reqModel1m == nil {
		reqModel1m, _ = r.store.ListTrafficBuckets1m(ctx, r.gateway.ID(), domain.GrainRequestModel, now.Add(-5*time.Minute), now)
	}
	aggByModel := make(map[string]domain.TrafficBucket)
	for _, b := range reqModel1m {
		cur := aggByModel[b.ModelRef]
		cur.ModelRef = b.ModelRef
		cur.Eligible += b.Eligible
		cur.Succeeded += b.Succeeded
		cur.Failed += b.Failed
		if b.AffectedUsers > cur.AffectedUsers {
			cur.AffectedUsers = b.AffectedUsers
		}
		cur.LargestUserFailures += b.LargestUserFailures
		aggByModel[b.ModelRef] = cur
	}
	catalog, _ := r.store.ListPublicCatalog(ctx)
	overrides, _ := r.store.ListActiveOverrides(ctx, now)
	banners, _ := r.store.ListActiveBanners(ctx, now)

	r.mu.RLock()
	lastOK := r.lastPollOKAt
	r.mu.RUnlock()

	snap, err := r.publisher.BuildAndPublish(projection.BuildInput{
		Now:          now,
		LastPollOKAt: lastOK,
		Catalog:      catalog,
		ReqModel5m:   aggByModel,
		Overrides:    overrides,
		Banners:      banners,
	})
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.lastSnap = &snap
	r.mu.Unlock()
	return nil
}

// RecomputePoolBaseline recalculates a pool's 30-day empirical quota ceiling from raw cliff samples.
func (r *Runner) RecomputePoolBaseline(ctx context.Context, poolID string) (*domain.QuotaBaseline, error) {
	prof, err := r.store.GetSubscriptionProfile(ctx, poolID)
	if err != nil {
		return nil, err
	}
	profVer := int64(1)
	consMetric := "supplier_cost"
	if prof != nil {
		profVer = prof.Version
		if prof.Consumption != "" {
			consMetric = prof.Consumption
		}
	}
	now := time.Now().UTC()
	samples, err := r.store.ListCliffSamples(ctx, poolID, profVer, now.AddDate(0, 0, -30))
	if err != nil {
		return nil, err
	}
	prev, _ := r.store.LatestQuotaBaseline(ctx, poolID, profVer)
	bl := calibration.ComputeBaseline(poolID, profVer, consMetric, samples, prev, now)
	if err := r.store.SaveQuotaBaseline(ctx, bl); err != nil {
		return nil, err
	}
	return &bl, nil
}

func (r *Runner) computePoolConsumption(ctx context.Context, srcID string, pr domain.SubscriptionProfile, from, to time.Time) domain.Units {
	buckets, err := r.store.ListTrafficBuckets5m(ctx, srcID, domain.GrainAttemptModelProvider, from, to)
	if err != nil || len(buckets) == 0 {
		buckets, _ = r.store.ListTrafficBuckets1m(ctx, srcID, domain.GrainAttemptModelProvider, from, to)
	}
	sum := domain.ZeroUnits
	for _, b := range buckets {
		if b.ProviderRef != pr.ProviderRef {
			continue
		}
		sum = domain.AddUnits(sum, b.SupplierCostUnits)
	}
	// In demo mode, scale synthetic 35m spend to simulate a 5h rolling window approaching ceiling
	if r.cfg.Gateway.Type == "demo" && pr.ProviderRef == "prov-zhipu-coding" {
		return domain.Units("1380000000000") // 138 / 145 credits (~95% of 5h ceiling)
	}
	return sum
}

func (r *Runner) rollup5m(ctx context.Context, buckets []domain.TrafficBucket, slot5m time.Time) {
	type key struct {
		grain domain.Grain
		org   string
		model string
		prov  string
		kref  string
	}
	agg := make(map[key]*domain.TrafficBucket)
	for _, b := range buckets {
		if b.BucketAt.Before(slot5m) || !b.BucketAt.Before(slot5m.Add(5*time.Minute)) {
			continue
		}
		k := key{grain: b.Grain, org: b.OrgRef, model: b.ModelRef, prov: b.ProviderRef, kref: b.KeyRef}
		dst := agg[k]
		if dst == nil {
			cp := b
			cp.BucketAt = slot5m
			if len(b.TTFTHistogram) > 0 {
				cp.TTFTHistogram = append([]int64(nil), b.TTFTHistogram...)
			}
			if len(b.LatencyHistogram) > 0 {
				cp.LatencyHistogram = append([]int64(nil), b.LatencyHistogram...)
			}
			agg[k] = &cp
			continue
		}
		dst.Eligible += b.Eligible
		dst.Succeeded += b.Succeeded
		dst.Failed += b.Failed
		dst.Excluded += b.Excluded
		dst.UnknownHealth += b.UnknownHealth
		if b.AffectedUsers > dst.AffectedUsers {
			dst.AffectedUsers = b.AffectedUsers
		}
		if b.AffectedOrgs > dst.AffectedOrgs {
			dst.AffectedOrgs = b.AffectedOrgs
		}
		dst.LargestUserFailures += b.LargestUserFailures
		dst.AuthFailed += b.AuthFailed
		dst.PaymentFailed += b.PaymentFailed
		dst.UpstreamLimited += b.UpstreamLimited
		dst.LocalSupplyLimited += b.LocalSupplyLimited
		dst.LocalCallerLimited += b.LocalCallerLimited
		dst.Upstream5xx += b.Upstream5xx
		dst.TransportFailed += b.TransportFailed
		dst.TimedOut += b.TimedOut
		dst.Interrupted += b.Interrupted
		dst.EmptyOutput += b.EmptyOutput
		dst.AttemptFaultRequests += b.AttemptFaultRequests
		dst.Rescued += b.Rescued
		dst.Exhausted += b.Exhausted
		dst.InputTokens += b.InputTokens
		dst.OutputTokens += b.OutputTokens
		dst.ClientCostUnits = domain.AddUnits(dst.ClientCostUnits, b.ClientCostUnits)
		dst.SupplierCostUnits = domain.AddUnits(dst.SupplierCostUnits, b.SupplierCostUnits)
		dst.FailedSupplierCostUnits = domain.AddUnits(dst.FailedSupplierCostUnits, b.FailedSupplierCostUnits)
		dst.UnknownCostCount += b.UnknownCostCount
		dst.CacheReadTokens += b.CacheReadTokens
		dst.CacheWriteTokens += b.CacheWriteTokens
		dst.CacheTheoreticalTokens += b.CacheTheoreticalTokens
		dst.TPSMilliSum += b.TPSMilliSum
		dst.TPSCount += b.TPSCount
		dst.TTFTHistogram = mergeHistSlice(dst.TTFTHistogram, b.TTFTHistogram)
		dst.LatencyHistogram = mergeHistSlice(dst.LatencyHistogram, b.LatencyHistogram)
	}
	if len(agg) == 0 {
		return
	}
	out := make([]domain.TrafficBucket, 0, len(agg))
	for _, v := range agg {
		out = append(out, *v)
	}
	_ = r.store.UpsertTrafficBuckets5m(ctx, out)
}

func mergeHistSlice(dst, src []int64) []int64 {
	if len(src) == 0 {
		return dst
	}
	if len(dst) < len(src) {
		grown := make([]int64, len(src))
		copy(grown, dst)
		dst = grown
	}
	for i := range src {
		dst[i] += src[i]
	}
	return dst
}

func (r *Runner) recordPollError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastError = err.Error()
	r.consecFails++
	r.logger.Warn("gateway poll failed", "consecutive_failures", r.consecFails, "err", err)
}
