package collector

import (
	"context"
	"log/slog"
	"math/rand"
	"sync"
	"sync/atomic"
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

	mu              sync.RWMutex
	runCtx          context.Context
	lastPollOKAt    time.Time
	lastError       string
	consecFails     int
	lastSnap           *domain.PublicSnapshot
	lastFastMetrics    domain.MetricEvidence
	lastImpact5m       []domain.Impact5mRow
	lastPushByKey      map[string]pushRecord
	recentFiringPushes []time.Time
	subscribers        map[chan string]struct{}

	backfillMu    sync.Mutex
	backfillState BackfillStatus

	oppWarmupStarted atomic.Bool
}

type pushRecord struct {
	episodeID string
	tier      string // "warning" | "critical"
	sentAt    time.Time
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
		cfg:           cfg,
		gateway:       gw,
		metrics:       met,
		logs:          lgs,
		store:         st,
		publisher:     pub,
		dispatcher:    disp,
		logger:        logger,
		lastPushByKey: make(map[string]pushRecord),
		subscribers:   make(map[chan string]struct{}),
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
	r.warmupOpportunities24h(ctx, 0)
	if cps, err := r.store.ListTuningCheckpoints(ctx, r.gateway.ID(), 1); err == nil && len(cps) == 0 {
		appliedAt := time.Now().UTC().Add(-6 * time.Hour).Truncate(5 * time.Minute)
		_ = r.store.CreateTuningCheckpoint(ctx, domain.TuningCheckpoint{
			ID:              "tune_demo_mdkj404",
			SourceID:        r.gateway.ID(),
			CreatedAt:       appliedAt,
			AppliedAt:       appliedAt,
			Actor:           "demo-ops",
			ScopeKind:       domain.TuningScopeKeyModel,
			OpportunityKind: domain.OpportunityKindRejectedPingpong,
			ModelRef:        "gpt-5.4",
			ProviderRef:     "prov-mdkj",
			ProviderName:    "mdkj",
			KeyRef:          "key-mdkj-promo",
			KeyName:         "ChatGPT【不降智特惠】",
			TriggerCode:     "404_RESOURCE_NOT_FOUND",
			ActionLabel:     "移除无效模型映射",
			Note:            "已从特惠通道摘除不支持的 gpt-5.4 映射，自动对比前后 404 串行乒乓空等变化",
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

// LatestFastMetrics returns the latest VictoriaMetrics/Prometheus fast precursor snapshot
// cached on the most recent poll cycle (safe copy, zero extra VM queries per page load).
func (r *Runner) LatestFastMetrics() domain.MetricEvidence {
	if r == nil {
		return domain.MetricEvidence{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return cloneMetricEvidence(r.lastFastMetrics)
}

// LatestImpact5m returns the latest exact 5-minute deduplicated user/org impact rows
// cached on the most recent poll cycle (safe copy, zero extra PG queries per page load).
func (r *Runner) LatestImpact5m() []domain.Impact5mRow {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.lastImpact5m) == 0 {
		return nil
	}
	cp := make([]domain.Impact5mRow, len(r.lastImpact5m))
	copy(cp, r.lastImpact5m)
	return cp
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

type opportunityAvailability interface {
	OpportunityAvailable() bool
}

type opportunityV2Capability interface {
	OpportunityV2Capable() bool
}

// StageTimings queries optional gateway stage duration histograms (body_read vs gateway internal
// overhead vs prior_attempts) from the configured MetricsAdapter (or GatewayAdapter in demo mode).
func (r *Runner) StageTimings(ctx context.Context, window string) domain.StageTimingsBreakdown {
	empty := domain.StageTimingsBreakdown{
		Available: false,
		Window:    window,
		Stages:    []domain.StageTimingEntry{},
	}
	if r == nil {
		return empty
	}
	if r.metrics != nil {
		if st, ok := r.metrics.(ports.StageTimingsAdapter); ok {
			if res, err := st.StageTimings(ctx, window); err == nil && res.Available {
				if res.Stages == nil {
					res.Stages = []domain.StageTimingEntry{}
				}
				return res
			}
		}
	}
	if r.gateway != nil {
		if st, ok := r.gateway.(ports.StageTimingsAdapter); ok {
			if res, err := st.StageTimings(ctx, window); err == nil && res.Available {
				if res.Stages == nil {
					res.Stages = []domain.StageTimingEntry{}
				}
				return res
			}
		}
	}
	return empty
}

// SupportsOpportunities reports whether the configured gateway adapter supports
// opportunity & cache-truth 5m buckets.
func (r *Runner) SupportsOpportunities() bool {
	if r == nil || r.gateway == nil {
		return false
	}
	if _, ok := r.gateway.(ports.OpportunityAdapter); !ok {
		return false
	}
	if av, ok := r.gateway.(opportunityAvailability); ok {
		return av.OpportunityAvailable()
	}
	return true
}

// RequestWaterfall fetches an on-demand single-request attempt waterfall from the gateway adapter.
// A nil response with nil error indicates the backing database does not expose request_attempts_v1 yet.
func (r *Runner) RequestWaterfall(ctx context.Context, requestID string, startedAt time.Time) (*domain.RequestWaterfallResponse, bool, error) {
	if r == nil || r.gateway == nil {
		return nil, false, nil
	}
	wfAdapter, ok := r.gateway.(ports.RequestWaterfallAdapter)
	if !ok {
		return nil, false, nil
	}
	res, err := wfAdapter.RequestAttempts(ctx, requestID, startedAt)
	if err != nil {
		return nil, true, err
	}
	if res == nil {
		return nil, false, nil
	}
	if res.Attempts == nil {
		res.Attempts = []domain.RequestAttemptItem{}
	}
	return res, true, nil
}

// SampleOpportunitySessions queries on-demand opportunity-focused request samples from the gateway adapter.
// A nil slice with nil error indicates the backing database does not expose sample_opportunity_sessions_v1 yet.
func (r *Runner) SampleOpportunitySessions(
	ctx context.Context,
	w domain.Window,
	kind, model, provider, key, sortBy string,
	limit int,
) ([]domain.SessionSample, bool, error) {
	if r == nil || r.gateway == nil {
		return nil, false, nil
	}
	sampler, ok := r.gateway.(ports.OpportunitySessionSampleAdapter)
	if !ok {
		return nil, false, nil
	}
	items, err := sampler.SampleOpportunitySessions(ctx, w, kind, model, provider, key, sortBy, limit)
	if err != nil {
		return nil, true, err
	}
	if items == nil {
		return nil, false, nil
	}
	return items, true, nil
}

// warmupOpportunities24h gently seeds trailing 24h of opportunity_5m buckets in 48 x 30m chunks
// (each chunk stays <300ms on production PG, well under the 2s statement_timeout) whenever
// the local store currently holds fewer than 20h (< 240 distinct 5m slots) of data, OR when
// upgrading an existing 24h v1 store to v2 (lacking client_protocol / vip_5m rows).
func (r *Runner) warmupOpportunities24h(ctx context.Context, chunkSpacing time.Duration) {
	if r == nil || r.gateway == nil || r.store == nil {
		return
	}
	oppAdapter, ok := r.gateway.(ports.OpportunityAdapter)
	if !ok {
		return
	}
	if !r.oppWarmupStarted.CompareAndSwap(false, true) {
		return
	}

	now := time.Now().UTC()
	end := now.Truncate(5 * time.Minute)
	start := end.Add(-24 * time.Hour)
	srcID := r.gateway.ID()

	v2UpgradeMode := false
	existing, err := r.store.ListOpportunityBuckets5m(ctx, srcID, start, end.Add(5*time.Minute))
	if err == nil {
		slots := make(map[int64]struct{})
		hasV2Kinds := false
		for _, b := range existing {
			slots[b.BucketAt.UTC().Truncate(5*time.Minute).Unix()] = struct{}{}
			if b.Kind == domain.OpportunityKindClientProtocol || b.Kind == domain.OpportunityKindVIP5m {
				hasV2Kinds = true
			}
		}
		if len(slots) >= 240 { // >= 20h of 5m buckets already present
			if hasV2Kinds {
				return
			}
			v2Cap, ok := r.gateway.(opportunityV2Capability)
			if !ok || !v2Cap.OpportunityV2Capable() {
				return
			}
			v2UpgradeMode = true
		}
	}

	const (
		chunkDur   = 30 * time.Minute
		chunkCount = 48
	)
	var totalRows int
	// Newest-first so 1h / 6h / 24h rankings populate progressively right away.
	for i := 0; i < chunkCount; i++ {
		if ctx.Err() != nil {
			return
		}
		chTo := end.Add(-time.Duration(i) * chunkDur)
		chFrom := chTo.Add(-chunkDur)

		buckets, err := oppAdapter.Opportunity5m(ctx, domain.Window{From: chFrom, To: chTo})
		if err != nil {
			r.logger.Warn("opportunity 24h warmup chunk failed", "from", chFrom, "to", chTo, "err", err)
			if v2UpgradeMode && i == 0 {
				return
			}
		} else if buckets == nil {
			// Undefined function on older DB: stop warmup quietly without spamming errors.
			return
		} else {
			if len(buckets) > 0 {
				if upErr := r.store.UpsertOpportunityBuckets5m(ctx, buckets); upErr != nil {
					r.logger.Warn("opportunity 24h warmup store upsert failed", "from", chFrom, "to", chTo, "err", upErr)
				} else {
					totalRows += len(buckets)
				}
			}
			if v2UpgradeMode && i == 0 && !containsOpportunityV2Kinds(buckets) {
				// Probe chunk returned only v1 kinds (DB has not installed opportunity_5m_v2 yet):
				// stop after 1 probe to avoid 47 redundant v1 queries.
				return
			}
		}

		if i < chunkCount-1 && chunkSpacing > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(chunkSpacing):
			}
		}
	}
	if totalRows > 0 {
		r.logger.Info("opportunity 24h warmup completed", "source_id", srcID, "rows", totalRows, "v2_upgrade", v2UpgradeMode)
		r.broadcast("tick")
	}
}

func containsOpportunityV2Kinds(buckets []domain.OpportunityBucket) bool {
	for _, b := range buckets {
		switch b.Kind {
		case domain.OpportunityKindClientProtocol,
			domain.OpportunityKindVIP5m,
			domain.OpportunityKindFailoverPair,
			domain.OpportunityKindMidstreamRetry:
			return true
		}
	}
	return false
}

// Run starts the blocking polling loop until ctx is cancelled.
func (r *Runner) Run(ctx context.Context) {
	r.mu.Lock()
	r.runCtx = ctx
	r.mu.Unlock()
	// Immediate initial bootstrap cycle (2 back-to-back ticks in demo mode so hysteresis settles for preview)
	if r.cfg.Gateway.Type == "demo" {
		r.warmupOpportunities24h(ctx, 0)
	} else {
		go r.repairRecent5mFrom1m(ctx)
		go r.warmupOpportunities24h(ctx, 150*time.Millisecond)
	}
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

	// Materialize completed 5m buckets idempotently from persisted telemetry_1m rows so partial hotWin
	// slices never overwrite a completed 5m slot down to a single trailing minute.
	rollupTo := now.Truncate(5 * time.Minute)
	rollupFrom := now.Add(-10 * time.Minute).Truncate(5 * time.Minute)
	if r.cfg.Gateway.Type == "demo" {
		rollupFrom = now.Add(-35 * time.Minute).Truncate(5 * time.Minute)
	}
	r.rollup5mWindow(ctx, rollupFrom, rollupTo)

	// Poll trailing 15m opportunity & cache-truth 5m buckets (aligned to 5m start so older 5m slots stay complete
	// and late-settling hedge_lost costs get updated idempotently).
	if oppAdapter, ok := r.gateway.(ports.OpportunityAdapter); ok {
		oppFrom := now.Add(-15 * time.Minute).Truncate(5 * time.Minute)
		if oppBuckets, oppErr := oppAdapter.Opportunity5m(ctx, domain.Window{From: oppFrom, To: now}); oppErr != nil {
			r.logger.Warn("gateway opportunity_5m poll failed", "source_id", r.gateway.ID(), "err", oppErr)
		} else if len(oppBuckets) > 0 {
			if upErr := r.store.UpsertOpportunityBuckets5m(ctx, oppBuckets); upErr != nil {
				r.logger.Warn("store upsert opportunity_5m failed", "source_id", r.gateway.ID(), "err", upErr)
			}
		}
	}

	if topUsers, err := r.gateway.TopUsers(ctx, domain.Window{From: now.Add(-5 * time.Minute), To: now}); err == nil {
		_ = r.store.ReplaceUserErrors(ctx, now, topUsers)
	}

	var impact5m []domain.Impact5mRow
	if impactAdapter, ok := r.gateway.(ports.Impact5mAdapter); ok {
		if rows, impErr := impactAdapter.Impact5m(ctx, domain.Window{From: now.Add(-5 * time.Minute), To: now}); impErr != nil {
			r.logger.Debug("gateway impact_5m poll failed; using 1m fallback", "source_id", r.gateway.ID(), "err", impErr)
		} else {
			impact5m = rows
		}
	}
	r.mu.Lock()
	if len(impact5m) > 0 {
		cp := make([]domain.Impact5mRow, len(impact5m))
		copy(cp, impact5m)
		r.lastImpact5m = cp
	} else {
		r.lastImpact5m = nil
	}
	r.mu.Unlock()

	var supplySnap *domain.SupplySnapshot
	if sup, err := r.gateway.Supply(ctx); err == nil {
		_ = r.store.SaveSupplySnapshot(ctx, sup)
		supplySnap = &sup
	} else {
		r.logger.Warn("gateway supply snapshot failed; falling back to cached snapshot", "source_id", r.gateway.ID(), "err", err)
		supplySnap, _ = r.store.LatestSupplySnapshot(ctx, r.gateway.ID())
	}

	// Read last 35m buckets from store for cliff, model/family TTFT slope, & baseline comparison
	srcID := r.gateway.ID()
	reqModel1m, _ := r.store.ListTrafficBuckets1m(ctx, srcID, domain.GrainRequestModel, now.Add(-35*time.Minute), now)
	attProv1m, _ := r.store.ListTrafficBuckets1m(ctx, srcID, domain.GrainAttemptModelProvider, now.Add(-35*time.Minute), now)
	attKey1m, _ := r.store.ListTrafficBuckets1m(ctx, srcID, domain.GrainAttemptModelKey, now.Add(-35*time.Minute), now)

	// Always query lightweight VictoriaMetrics/Prometheus fast precursors when configured,
	// even before PG 5m failure ratios cross 15%.
	var fastEv domain.MetricEvidence
	if r.metrics != nil {
		if fp, ok := r.metrics.(ports.FastPrecursorAdapter); ok {
			if ev, err := fp.FastPrecursors(ctx); err == nil {
				fastEv = ev
			} else {
				r.logger.Debug("metrics fast precursors query failed", "err", err)
			}
		}
	}
	r.mu.Lock()
	r.lastFastMetrics = cloneMetricEvidence(fastEv)
	r.mu.Unlock()

	// Anomaly-triggered error summary + optional Metrics & Loki supplementary evidence
	now5mCut := now.Add(-5 * time.Minute)
	hasAnyAnomaly := fastEv.ExhaustedBurst2m >= 3 || fastEv.CooldownBurst3m >= 4
	if !hasAnyAnomaly {
		for _, b := range attProv1m {
			if !b.BucketAt.Before(now5mCut) && b.Eligible >= 10 &&
				(b.FailureRatio() >= 0.15 || domain.EstimatePercentileMs(b.LatencyHistogram, 0.95) >= 25000) {
				hasAnyAnomaly = true
				break
			}
		}
	}
	if !hasAnyAnomaly {
		for _, b := range reqModel1m {
			if !b.BucketAt.Before(now5mCut) && (b.Exhausted >= 3 ||
				(b.Eligible >= 10 && b.FailureRatio() >= 0.10) ||
				domain.EstimatePercentileMs(b.TTFTHistogram, 0.95) >= 25000) {
				hasAnyAnomaly = true
				break
			}
		}
	}
	var errSummary []domain.ErrorSignature
	metricEv := fastEv
	var logEv []domain.LogEvidence
	if hasAnyAnomaly {
		errSummary, _ = r.gateway.ErrorSummary(ctx, domain.Window{From: now5mCut, To: now})
		if r.metrics != nil {
			if fullEv, err := r.metrics.Evidence(ctx, domain.EntityRef{SourceID: srcID, Kind: "proxy"}, domain.Window{From: now5mCut, To: now}); err == nil {
				fullEv.ExhaustedBurst2m = fastEv.ExhaustedBurst2m
				fullEv.CooldownBurst3m = fastEv.CooldownBurst3m
				fullEv.CooldownsByProvider = fastEv.CooldownsByProvider
				fullEv.FastFaultsByProvider = fastEv.FastFaultsByProvider
				fullEv.Available = fullEv.Available || fastEv.Available
				metricEv = fullEv
			}
		}
		if r.logs != nil && metricEv.ProxyFaultRatio >= 0.40 {
			logEv, _ = r.logs.Evidence(ctx, domain.EntityRef{SourceID: srcID, Kind: "proxy"}, domain.Window{From: now5mCut, To: now}, []domain.LogEvidenceKind{domain.LogKindProxyFailure})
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
		Impact5m:       impact5m,
	})

	// Persist all updated phenomena first, tracking active families for family-first push dedup
	activeFamilies := make(map[string]bool)
	for _, p := range existingActive {
		if p.EntityKind == "family" && p.EntityRef != "" {
			activeFamilies[p.EntityRef] = true
		}
	}
	persisted := make([]domain.Phenomenon, 0, len(evalOut.Phenomena))
	for _, p := range evalOut.Phenomena {
		if err := r.store.UpsertPhenomenon(ctx, p); err != nil {
			r.logger.Warn("upsert phenomenon failed", "id", p.ID, "err", err)
			continue
		}
		if p.EntityKind == "family" && p.EntityRef != "" {
			activeFamilies[p.EntityRef] = p.Lifecycle != domain.LifecycleResolved
		}
		persisted = append(persisted, p)
	}

	// Process family phenomena before child model/provider phenomena so family-first dedup is deterministic
	if r.dispatcher != nil && len(r.dispatcher.Channels()) > 0 {
		for _, p := range persisted {
			if p.EntityKind == "family" {
				r.enqueuePushIfEligible(ctx, p, activeFamilies, now)
			}
		}
		for _, p := range persisted {
			if p.EntityKind != "family" {
				r.enqueuePushIfEligible(ctx, p, activeFamilies, now)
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
	cut5m := now.Add(-5 * time.Minute)
	if reqModel1m == nil {
		reqModel1m, _ = r.store.ListTrafficBuckets1m(ctx, r.gateway.ID(), domain.GrainRequestModel, cut5m, now)
	}
	aggByModel := make(map[string]domain.TrafficBucket)
	for _, b := range reqModel1m {
		if b.BucketAt.Before(cut5m) {
			continue
		}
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

var allTrafficGrains = []domain.Grain{
	domain.GrainRequestModel,
	domain.GrainRequestModelProvider,
	domain.GrainAttemptModelProvider,
	domain.GrainAttemptModelKey,
}

// repairRecent5mFrom1m heals completed 5m rollup buckets within the 48h telemetry_1m retention window
// on startup (idempotent upsert from authoritative persisted 1m rows).
func (r *Runner) repairRecent5mFrom1m(ctx context.Context) {
	now := time.Now().UTC()
	end := now.Truncate(5 * time.Minute)
	start := now.Add(-46 * time.Hour).Truncate(5 * time.Minute)
	var total int
	for cur := start; cur.Before(end); cur = cur.Add(6 * time.Hour) {
		if ctx.Err() != nil {
			return
		}
		chunkEnd := cur.Add(6 * time.Hour)
		if chunkEnd.After(end) {
			chunkEnd = end
		}
		total += r.rollup5mWindow(ctx, cur, chunkEnd)
	}
	if total > 0 {
		r.logger.Info("repaired recent telemetry_5m rollups from telemetry_1m", "source_id", r.gateway.ID(), "rows", total)
		r.broadcast("tick")
	}
}

// rollup5mWindow aggregates persisted 1m buckets across all grains for completed 5m slots in [from, to)
// and upserts them into telemetry_5m.
func (r *Runner) rollup5mWindow(ctx context.Context, from, to time.Time) int {
	from = from.UTC().Truncate(5 * time.Minute)
	to = to.UTC().Truncate(5 * time.Minute)
	if !from.Before(to) {
		return 0
	}
	srcID := r.gateway.ID()
	var written int
	for _, grain := range allTrafficGrains {
		b1m, err := r.store.ListTrafficBuckets1m(ctx, srcID, grain, from, to)
		if err != nil {
			r.logger.Warn("rollup5m list 1m buckets failed", "grain", grain, "err", err)
			continue
		}
		if len(b1m) == 0 {
			continue
		}
		written += r.rollup5mBuckets(ctx, b1m, from, to)
	}
	return written
}

func (r *Runner) rollup5mBuckets(ctx context.Context, buckets []domain.TrafficBucket, from, to time.Time) int {
	type key struct {
		slot  int64
		grain domain.Grain
		org   string
		model string
		prov  string
		kref  string
	}
	agg := make(map[key]*domain.TrafficBucket)
	for _, b := range buckets {
		ts := b.BucketAt.UTC()
		if ts.Before(from) || !ts.Before(to) {
			continue
		}
		slot5m := ts.Truncate(5 * time.Minute)
		k := key{slot: slot5m.Unix(), grain: b.Grain, org: b.OrgRef, model: b.ModelRef, prov: b.ProviderRef, kref: b.KeyRef}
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
		dst.FallbackCount += b.FallbackCount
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
		return 0
	}
	out := make([]domain.TrafficBucket, 0, len(agg))
	for _, v := range agg {
		out = append(out, *v)
	}
	if err := r.store.UpsertTrafficBuckets5m(ctx, out); err != nil {
		r.logger.Warn("rollup5m upsert failed", "rows", len(out), "err", err)
		return 0
	}
	return len(out)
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

func (r *Runner) enqueuePushIfEligible(ctx context.Context, p domain.Phenomenon, activeFamilies map[string]bool, now time.Time) {
	if r.dispatcher == nil || p.Silenced || p.SingleUserLoop || p.Cause == domain.CauseCallerQuotaOrBilling {
		return
	}
	channels := r.dispatcher.Channels()
	if len(channels) == 0 {
		return
	}

	// Anti-zombie rule: on LifecycleResolved, ONLY send resolved (seq=3) to channels where a firing
	// notification for this episode_id was actually delivered (sent / degraded).
	// Never send a bogus recovery message for duplicate phenomena merged via "superseded".
	if p.Lifecycle == domain.LifecycleResolved {
		if p.ResolutionKind == "superseded" {
			for _, ch := range channels {
				_ = r.store.DropStaleFiringOutbox(ctx, p.EpisodeID, ch, 3)
			}
			return
		}
		for _, ch := range channels {
			_ = r.store.DropStaleFiringOutbox(ctx, p.EpisodeID, ch, 3)
			hasFired, err := r.store.HasOutboxForEpisode(ctx, p.EpisodeID, ch, []string{"sent", "degraded"})
			if err == nil && hasFired {
				_ = r.dispatcher.EnqueueAt(ctx, p, 3, "resolved", "resolved", r.cfg.Server.PublicBaseURL, []string{ch}, now)
			}
		}
		return
	}

	cooldownMin := r.cfg.Notify.CooldownMinutes
	if cooldownMin <= 0 {
		cooldownMin = 30
	}
	cooldown := time.Duration(cooldownMin) * time.Minute

	// Family-first dedup: suppress child model/provider pushes when the parent family is active
	// or fired within cooldown, unless the child is a confirmed active balance/quota stop with real traffic.
	isConfirmedAccountFact := p.Confidence == domain.ConfidenceConfirmed &&
		(p.Cause == domain.CauseBalanceZero || p.Cause == domain.CauseBalancePaused || p.Cause == domain.CauseQuotaConfirmed)
	if p.EntityKind != "family" {
		fam := p.Family
		if fam == "" && p.ModelRef != "" {
			fam = domain.ModelFamily(p.ModelRef)
		}
		if fam != "" && !isConfirmedAccountFact {
			if activeFamilies[fam] || r.withinCooldown("family:"+fam, now, cooldown) {
				return
			}
		}
	}

	minUsers := int64(r.cfg.Notify.MinAffectedUsers)
	if minUsers < 1 {
		minUsers = 3
	}
	earlyUsers := minUsers - 1
	if earlyUsers < 2 {
		earlyUsers = 2
	}

	// Never buzz operator phone for failover-rescued single-channel glitches where users were protected.
	if p.FailoverRescue && p.EntityKind != "family" && !isConfirmedAccountFact {
		return
	}

	hasConfirmedSlopeJump := false
	for _, ev := range p.Evidence {
		if (ev.Code == "family_ttft_slope" || ev.Code == "latency_ttft_slope") && ev.Passed && ev.MetricV >= 3.0 {
			hasConfirmedSlopeJump = true
			break
		}
	}

	// High-impact Red Critical gate: ONLY genuine multi-user user-facing outages or large-scale pool exhaustion.
	isRed := (p.Cause == domain.CauseFamilyOutage && p.FailedRequests >= 12 && p.FailureRatio >= 0.25 &&
		(p.AffectedUsers >= minUsers || (p.FailedRequests >= 30 && p.FailureRatio >= 0.40))) ||
		(p.Cause == domain.CausePoolExhausted &&
			((p.AffectedUsers >= earlyUsers && p.FailedRequests >= 10) || (p.FailedRequests >= 25 && p.FailureRatio >= 0.40))) ||
		(p.Cause == domain.CauseModelSupply && p.FailedRequests >= 12 && p.AffectedUsers >= minUsers) ||
		p.Cause == domain.CauseProxyEgress ||
		(!p.FailoverRescue && p.Lifecycle == domain.LifecycleDegraded &&
			p.AffectedUsers >= minUsers && p.FailedRequests >= 15 && p.FailureRatio >= 0.40)

	// High-signal Yellow Precursor gate:
	// - Family-level precursors ONLY (never noisy standalone provider blips), requiring meaningful active
	//   traffic (>=30 reqs), 3 consecutive abnormal minutes (eliminates 1-2m jitter), and either
	//   multi-user failure pressure (>=2 users, >=8 failed, >=12%) or a >=3.0x TTFT jump (>=30s).
	// - Confirmed balance/quota stop on an actively-used provider (downgraded to Yellow unless Red user impact),
	//   with a >=60m cooldown so ops sees it once without repeated nagging.
	isFamilyYellow := p.EntityKind == "family" &&
		p.Cause == domain.CauseFamilyPrecursor &&
		p.EligibleRequests >= 30 &&
		p.ConsecutiveAbnormal >= 3 &&
		((p.AffectedUsers >= earlyUsers && p.FailedRequests >= 8 && p.FailureRatio >= 0.12) ||
			(hasConfirmedSlopeJump && p.P95TTFTMs >= 30000))

	isConfirmedSupplyYellow := isConfirmedAccountFact && (p.EligibleRequests >= 10 || p.FailedRequests >= 5)

	isYellow := r.cfg.Notify.PushPrecursors && !isRed && (isFamilyYellow || isConfirmedSupplyYellow)

	if !isRed && !isYellow {
		return
	}

	prev, hasPrev := r.getLastPush(p.Fingerprint)

	// Global hourly firing budget prevents alert fatigue during multi-provider storms.
	// Red criticals get +2 emergency headroom over max_pushes_per_hour; resolved notifications are never capped.
	maxPerHour := r.cfg.Notify.MaxPushesPerHour
	if maxPerHour <= 0 {
		maxPerHour = 4
	}

	// Fixed deterministic outbox sequence per episode:
	//   seq=1: Yellow precursor, seq=2: Red critical, seq=3: Green resolved.
	if isRed {
		if hasPrev && prev.episodeID == p.EpisodeID && prev.tier == "critical" {
			return
		}
		escalatingFromYellow := hasPrev && prev.episodeID == p.EpisodeID && prev.tier == "warning"
		if !escalatingFromYellow && hasPrev && prev.tier == "critical" && now.Sub(prev.sentAt) < cooldown {
			return
		}
		if r.recentFiringCount(now) >= maxPerHour+2 {
			return
		}
		if err := r.dispatcher.EnqueueAt(ctx, p, 2, "firing", "critical", r.cfg.Server.PublicBaseURL, channels, now); err == nil {
			r.recordPush(p, "critical", now)
		}
		return
	}

	// Yellow precursor push: once per episode (seq=1), never after Red already fired, respects cooldown & hourly cap
	if hasPrev && prev.episodeID == p.EpisodeID {
		return
	}
	if episodeAlreadyFired, _ := r.store.HasOutboxForEpisode(ctx, p.EpisodeID, "", []string{"pending", "sent", "degraded"}); episodeAlreadyFired {
		return
	}
	effectiveCooldown := cooldown
	if isConfirmedSupplyYellow && effectiveCooldown < 60*time.Minute {
		effectiveCooldown = 60 * time.Minute
	}
	if hasPrev && now.Sub(prev.sentAt) < effectiveCooldown {
		return
	}
	if r.recentFiringCount(now) >= maxPerHour {
		return
	}
	if err := r.dispatcher.EnqueueAt(ctx, p, 1, "firing", "precursor", r.cfg.Server.PublicBaseURL, channels, now); err == nil {
		r.recordPush(p, "warning", now)
	}
}

func (r *Runner) getLastPush(key string) (pushRecord, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rec, ok := r.lastPushByKey[key]
	return rec, ok
}

func (r *Runner) withinCooldown(key string, now time.Time, cooldown time.Duration) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rec, ok := r.lastPushByKey[key]
	if !ok {
		return false
	}
	return now.Sub(rec.sentAt) < cooldown
}

func (r *Runner) recentFiringCount(now time.Time) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cutoff := now.Add(-time.Hour)
	count := 0
	for _, ts := range r.recentFiringPushes {
		if !ts.Before(cutoff) {
			count++
		}
	}
	return count
}

func (r *Runner) recordPush(p domain.Phenomenon, tier string, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lastPushByKey == nil {
		r.lastPushByKey = make(map[string]pushRecord)
	}
	rec := pushRecord{episodeID: p.EpisodeID, tier: tier, sentAt: now}
	r.lastPushByKey[p.Fingerprint] = rec
	if p.EntityKind == "family" && p.EntityRef != "" {
		r.lastPushByKey["family:"+p.EntityRef] = rec
	}
	cutoff := now.Add(-time.Hour)
	kept := r.recentFiringPushes[:0]
	for _, ts := range r.recentFiringPushes {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	r.recentFiringPushes = append(kept, now)
}

func cloneMetricEvidence(in domain.MetricEvidence) domain.MetricEvidence {
	cp := in
	if len(in.CooldownsByProvider) > 0 {
		cp.CooldownsByProvider = make(map[string]int64, len(in.CooldownsByProvider))
		for k, v := range in.CooldownsByProvider {
			cp.CooldownsByProvider[k] = v
		}
	}
	if len(in.FastFaultsByProvider) > 0 {
		cp.FastFaultsByProvider = make(map[string]int64, len(in.FastFaultsByProvider))
		for k, v := range in.FastFaultsByProvider {
			cp.FastFaultsByProvider[k] = v
		}
	}
	return cp
}
