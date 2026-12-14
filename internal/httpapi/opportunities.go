package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
)

const (
	waterfallCacheTTL        = 60 * time.Second
	waterfallCacheMaxEntries = 256
	waterfallMaxLookback     = 35 * 24 * time.Hour
	waterfallMaxFutureSkew   = 5 * time.Minute
	stageTimingsCacheTTL     = 60 * time.Second
)

type cachedWaterfall struct {
	resp      domain.RequestWaterfallResponse
	expiresAt time.Time
}

type cachedStageTimings struct {
	resp      domain.StageTimingsBreakdown
	expiresAt time.Time
}

func isValidOpportunityKind(kind string) bool {
	switch strings.TrimSpace(kind) {
	case "", "all",
		domain.OpportunityKindCacheTruth,
		domain.OpportunityKindTimeoutSwitch,
		domain.OpportunityKindRejectedPingpong,
		domain.OpportunityKindSerialRetryWait,
		domain.OpportunityKindMidstreamRetry,
		domain.OpportunityKindHedgeSunkCost:
		return true
	default:
		return false
	}
}

// handleOpportunities serves GET /api/opportunities?window=1h|6h|24h|7d&kind=...
// strictly from the local opportunity_5m store (zero live PG roundtrips).
func (s *Server) handleOpportunities(w http.ResponseWriter, r *http.Request, _ string) {
	ctx := r.Context()
	q := r.URL.Query()

	winParam := strings.TrimSpace(q.Get("window"))
	if winParam == "" {
		winParam = "24h"
	}
	var dur time.Duration
	switch winParam {
	case "1h":
		dur = time.Hour
	case "6h":
		dur = 6 * time.Hour
	case "24h":
		dur = 24 * time.Hour
	case "7d":
		dur = 7 * 24 * time.Hour
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported window (want 1h, 6h, 24h, or 7d)"})
		return
	}

	kindParam := strings.TrimSpace(q.Get("kind"))
	if !isValidOpportunityKind(kindParam) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported opportunity kind"})
		return
	}

	now := time.Now().UTC()
	var buckets []domain.OpportunityBucket
	if s.store != nil {
		loaded, err := s.store.ListOpportunityBuckets5m(ctx, s.sourceID, now.Add(-dur), now.Add(5*time.Minute))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		buckets = loaded
	}

	if len(buckets) > 0 && s.store != nil {
		s.enrichOpportunityBuckets(ctx, buckets)
	}

	resp := domain.BuildOpportunities(buckets, winParam, kindParam, now)
	resp.Supported = (s.runner != nil && s.runner.SupportsOpportunities()) || len(buckets) > 0
	resp.Items = nonNilSlice(resp.Items)
	resp.CacheMatrix = nonNilSlice(resp.CacheMatrix)
	for i := range resp.CacheMatrix {
		resp.CacheMatrix[i].Keys = nonNilSlice(resp.CacheMatrix[i].Keys)
	}
	resp.ClientProtocols = nonNilSlice(resp.ClientProtocols)
	resp.FailoverPairs = nonNilSlice(resp.FailoverPairs)
	resp.ProviderCrossModel = nonNilSlice(resp.ProviderCrossModel)
	resp.StageTimings = s.getStageTimings(ctx, winParam, now)
	resp.StageTimings.Stages = nonNilSlice(resp.StageTimings.Stages)

	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) getStageTimings(ctx context.Context, window string, now time.Time) domain.StageTimingsBreakdown {
	s.stageTimingsMu.Lock()
	if s.stageTimingsCache != nil {
		if entry, ok := s.stageTimingsCache[window]; ok && now.Before(entry.expiresAt) {
			cached := entry.resp
			s.stageTimingsMu.Unlock()
			return cached
		}
	}
	s.stageTimingsMu.Unlock()

	res := domain.StageTimingsBreakdown{
		Available: false,
		Window:    window,
		Stages:    []domain.StageTimingEntry{},
	}
	if s.runner != nil {
		res = s.runner.StageTimings(ctx, window)
	}
	if res.Stages == nil {
		res.Stages = []domain.StageTimingEntry{}
	}

	s.stageTimingsMu.Lock()
	if s.stageTimingsCache == nil {
		s.stageTimingsCache = make(map[string]cachedStageTimings)
	}
	s.stageTimingsCache[window] = cachedStageTimings{
		resp:      res,
		expiresAt: time.Now().UTC().Add(stageTimingsCacheTTL),
	}
	s.stageTimingsMu.Unlock()
	return res
}

// handleOpportunityTrend serves GET /api/opportunities/trend?kind=...&model=...&provider=...&key=...&trigger=...&range=6h|24h|7d
// strictly from the local opportunity_5m store.
func (s *Server) handleOpportunityTrend(w http.ResponseWriter, r *http.Request, _ string) {
	ctx := r.Context()
	q := r.URL.Query()

	rangeParam := strings.TrimSpace(q.Get("range"))
	if rangeParam == "" {
		rangeParam = "24h"
	}
	var lookback time.Duration
	switch rangeParam {
	case "6h":
		lookback = 6 * time.Hour
	case "24h":
		lookback = 24 * time.Hour
	case "7d":
		lookback = 7 * 24 * time.Hour
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported range (want 6h, 24h, or 7d)"})
		return
	}

	kind := strings.TrimSpace(q.Get("kind"))
	if !isValidOpportunityKind(kind) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported opportunity kind"})
		return
	}
	model := strings.TrimSpace(q.Get("model"))
	provider := strings.TrimSpace(q.Get("provider"))
	key := strings.TrimSpace(q.Get("key"))
	trigger := strings.TrimSpace(q.Get("trigger"))

	now := time.Now().UTC()
	var buckets []domain.OpportunityBucket
	if s.store != nil {
		loaded, err := s.store.ListOpportunityBuckets5m(ctx, s.sourceID, now.Add(-lookback), now.Add(5*time.Minute))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		buckets = loaded
	}

	resp, err := domain.BuildOpportunityTrend(buckets, kind, model, provider, key, trigger, rangeParam, now)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	resp.Supported = (s.runner != nil && s.runner.SupportsOpportunities()) || len(buckets) > 0
	resp.Points = nonNilSlice(resp.Points)

	writeJSON(w, http.StatusOK, resp)
}

// handleRequestAttempts serves GET /api/requests/{requestId}/attempts?started_at=RFC3339
// with a 60s in-memory TTL cache and max-2 concurrent PG semaphore to protect gatepulse_reader.
func (s *Server) handleRequestAttempts(w http.ResponseWriter, r *http.Request, _ string) {
	ctx := r.Context()
	requestID := strings.TrimSpace(r.PathValue("requestId"))
	if requestID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "requestId is required"})
		return
	}

	now := time.Now().UTC()
	var startedAt time.Time
	rawStartedAt := strings.TrimSpace(r.URL.Query().Get("started_at"))
	if rawStartedAt == "" {
		// Fallback to a tight recent partition window [now-15m, now+1h50m) when callers omit started_at.
		startedAt = now.Add(-10 * time.Minute).Truncate(time.Minute)
	} else {
		parsed, err := time.Parse(time.RFC3339Nano, rawStartedAt)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid started_at timestamp (want RFC3339)"})
			return
		}
		startedAt = parsed.UTC()
	}

	if startedAt.Before(now.Add(-waterfallMaxLookback)) || startedAt.After(now.Add(waterfallMaxFutureSkew)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "started_at out of allowed 35-day query range"})
		return
	}

	cacheKey := requestID + "|" + startedAt.Format(time.RFC3339)
	if cached, ok := s.getCachedWaterfall(cacheKey, now); ok {
		writeJSON(w, http.StatusOK, cached)
		return
	}

	if s.runner == nil {
		writeJSON(w, http.StatusOK, domain.RequestWaterfallResponse{
			Supported: false,
			RequestID: requestID,
			Attempts:  []domain.RequestAttemptItem{},
		})
		return
	}

	sem := s.waterfallSemaphore()
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		writeJSON(w, http.StatusRequestTimeout, map[string]string{"error": "request canceled waiting for database slot"})
		return
	}

	// Re-check cache after acquiring semaphore so concurrent clicks on the same request_id deduplicate.
	if cached, ok := s.getCachedWaterfall(cacheKey, time.Now().UTC()); ok {
		writeJSON(w, http.StatusOK, cached)
		return
	}

	wf, supported, err := s.runner.RequestWaterfall(ctx, requestID, startedAt)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if !supported || wf == nil {
		writeJSON(w, http.StatusOK, domain.RequestWaterfallResponse{
			Supported: false,
			RequestID: requestID,
			Attempts:  []domain.RequestAttemptItem{},
		})
		return
	}

	if wf.GatewayDetailURL == "" && s.cfg.Gateway.DetailURLTemplate != "" {
		wf.GatewayDetailURL = domain.BuildGatewayDetailURL(s.cfg.Gateway.DetailURLTemplate, requestID)
	}
	wf.Attempts = nonNilSlice(wf.Attempts)
	if len(wf.Attempts) > 0 && s.store != nil {
		s.enrichWaterfallAttempts(ctx, wf.Attempts)
	}

	s.putCachedWaterfall(cacheKey, *wf, time.Now().UTC())
	writeJSON(w, http.StatusOK, wf)
}

func (s *Server) waterfallSemaphore() chan struct{} {
	s.waterfallMu.Lock()
	defer s.waterfallMu.Unlock()
	if s.waterfallSem == nil {
		s.waterfallSem = make(chan struct{}, 2)
	}
	return s.waterfallSem
}

func (s *Server) getCachedWaterfall(key string, now time.Time) (domain.RequestWaterfallResponse, bool) {
	s.waterfallMu.Lock()
	defer s.waterfallMu.Unlock()
	if s.waterfallCache == nil {
		return domain.RequestWaterfallResponse{}, false
	}
	entry, ok := s.waterfallCache[key]
	if !ok || !now.Before(entry.expiresAt) {
		return domain.RequestWaterfallResponse{}, false
	}
	return entry.resp, true
}

func (s *Server) putCachedWaterfall(key string, resp domain.RequestWaterfallResponse, now time.Time) {
	s.waterfallMu.Lock()
	defer s.waterfallMu.Unlock()
	if s.waterfallCache == nil {
		s.waterfallCache = make(map[string]cachedWaterfall)
	}
	if len(s.waterfallCache) >= waterfallCacheMaxEntries {
		for k, v := range s.waterfallCache {
			if !now.Before(v.expiresAt) {
				delete(s.waterfallCache, k)
			}
		}
		// If still full after pruning expired entries, clear oldest slot(s) conservatively.
		if len(s.waterfallCache) >= waterfallCacheMaxEntries {
			for k := range s.waterfallCache {
				delete(s.waterfallCache, k)
				if len(s.waterfallCache) < waterfallCacheMaxEntries/2 {
					break
				}
			}
		}
	}
	s.waterfallCache[key] = cachedWaterfall{
		resp:      resp,
		expiresAt: now.Add(waterfallCacheTTL),
	}
}

func (s *Server) enrichOpportunityBuckets(ctx context.Context, buckets []domain.OpportunityBucket) {
	supplySnap, err := s.store.LatestSupplySnapshot(ctx, s.sourceID)
	if err != nil || supplySnap == nil {
		return
	}
	provNames := supplySnap.ProviderNameMap()
	keyMeta := make(map[string]domain.SupplyKeyState, len(supplySnap.Keys))
	for _, k := range supplySnap.Keys {
		if k.KeyRef != "" {
			keyMeta[k.KeyRef] = k
		}
	}
	for i := range buckets {
		switch buckets[i].Kind {
		case domain.OpportunityKindDeliveredCostAnchor,
			domain.OpportunityKindClientProtocol,
			domain.OpportunityKindVIP5m:
			continue
		case domain.OpportunityKindFailoverPair:
			if parts := strings.SplitN(buckets[i].ProviderRef, "->", 2); len(parts) == 2 {
				fromRef, toRef := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
				fromName := resolveProviderName(fromRef, provNames)
				toName := resolveProviderName(toRef, provNames)
				if buckets[i].ProviderName == "" || buckets[i].ProviderName == buckets[i].ProviderRef ||
					strings.Contains(buckets[i].ProviderName, fromRef) || strings.Contains(buckets[i].ProviderName, toRef) {
					buckets[i].ProviderName = fromName + " → " + toName
				}
			}
			continue
		}
		if buckets[i].ProviderRef != "" && (buckets[i].ProviderName == "" || buckets[i].ProviderName == buckets[i].ProviderRef) {
			buckets[i].ProviderName = resolveProviderName(buckets[i].ProviderRef, provNames)
		}
		if buckets[i].KeyRef != "" && (buckets[i].KeyName == "" || buckets[i].KeyName == buckets[i].KeyRef) {
			buckets[i].KeyName = resolveKeyName(buckets[i].KeyRef, keyMeta)
		}
	}
}

func (s *Server) enrichWaterfallAttempts(ctx context.Context, attempts []domain.RequestAttemptItem) {
	supplySnap, err := s.store.LatestSupplySnapshot(ctx, s.sourceID)
	if err != nil || supplySnap == nil {
		return
	}
	provNames := supplySnap.ProviderNameMap()
	keyMeta := make(map[string]domain.SupplyKeyState, len(supplySnap.Keys))
	for _, k := range supplySnap.Keys {
		if k.KeyRef != "" {
			keyMeta[k.KeyRef] = k
		}
	}
	for i := range attempts {
		if attempts[i].ProviderRef != "" && (attempts[i].ProviderName == "" || attempts[i].ProviderName == attempts[i].ProviderRef) {
			attempts[i].ProviderName = resolveProviderName(attempts[i].ProviderRef, provNames)
		}
		if attempts[i].KeyRef != "" && (attempts[i].KeyName == "" || attempts[i].KeyName == attempts[i].KeyRef) {
			attempts[i].KeyName = resolveKeyName(attempts[i].KeyRef, keyMeta)
		}
	}
}
