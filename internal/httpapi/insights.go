package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
)

const (
	insightsCacheTTL    = 60 * time.Second
	sessionsMaxWindow   = 7 * 24 * time.Hour
	sessionsMaxLookback = 34 * 24 * time.Hour
)

type sessionsResponse struct {
	Supported bool                   `json:"supported"`
	Mode      string                 `json:"mode,omitempty"`
	Kind      string                 `json:"kind,omitempty"`
	Model     string                 `json:"model"`
	Provider  string                 `json:"provider"`
	Key       string                 `json:"key,omitempty"`
	Sort      string                 `json:"sort,omitempty"`
	From      time.Time              `json:"from"`
	To        time.Time              `json:"to"`
	Items     []domain.SessionSample `json:"items"`
}

type insightsResponse struct {
	Supported         bool                            `json:"supported"`
	Window            string                          `json:"window"`
	GeneratedAt       time.Time                       `json:"generated_at"`
	DataSource        string                          `json:"data_source,omitempty"`
	FanoutTax         domain.FanoutTaxInsight         `json:"fanout_tax"`
	CacheTearing      domain.CacheTearingInsight      `json:"cache_tearing"`
	SilentDegradation domain.SilentDegradationInsight `json:"silent_degradation"`
	VIPImpact         domain.VIPImpactInsight         `json:"vip_impact"`
}

type cachedP0Insights struct {
	resp      insightsResponse
	expiresAt time.Time
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request, _ string) {
	ctx := r.Context()
	now := time.Now().UTC()
	q := r.URL.Query()

	model := strings.TrimSpace(q.Get("model"))
	provider := strings.TrimSpace(q.Get("provider"))
	mode := strings.TrimSpace(q.Get("mode"))
	kind := strings.TrimSpace(q.Get("kind"))
	key := strings.TrimSpace(q.Get("key"))
	sortBy := strings.TrimSpace(q.Get("sort"))

	switch mode {
	case "", "fault", "opportunity":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported mode (want fault or opportunity)"})
		return
	}
	if mode == "opportunity" {
		if !isValidOpportunityKind(kind) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported opportunity kind"})
			return
		}
		if sortBy == "" {
			sortBy = "recent"
		}
		switch sortBy {
		case "recent", "waste", "cache_gap", "cost":
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported sort (want recent, waste, cache_gap, or cost)"})
			return
		}
	}

	limit := 20
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		v, err := strconv.Atoi(rawLimit)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid limit (want integer)"})
			return
		}
		limit = v
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 30 {
		limit = 30
	}

	to := now
	if rawTo := strings.TrimSpace(q.Get("to")); rawTo != "" {
		parsed, err := time.Parse(time.RFC3339Nano, rawTo)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid to timestamp (want RFC3339)"})
			return
		}
		to = parsed.UTC()
	}

	from := to.Add(-2 * time.Hour)
	if rawFrom := strings.TrimSpace(q.Get("from")); rawFrom != "" {
		parsed, err := time.Parse(time.RFC3339Nano, rawFrom)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid from timestamp (want RFC3339)"})
			return
		}
		from = parsed.UTC()
	}

	if !to.After(from) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "to must be after from"})
		return
	}

	// Clamp to <= 7d and inside the gateway's valid read window [now-34d, now].
	if to.After(now) {
		to = now
	}
	if to.Sub(from) > sessionsMaxWindow {
		from = to.Add(-sessionsMaxWindow)
	}
	earliest := now.Add(-sessionsMaxLookback)
	if from.Before(earliest) {
		from = earliest
	}

	if s.runner == nil {
		writeJSON(w, http.StatusOK, sessionsResponse{
			Supported: false,
			Mode:      mode,
			Kind:      kind,
			Model:     model,
			Provider:  provider,
			Key:       key,
			Sort:      sortBy,
			From:      from,
			To:        to,
			Items:     []domain.SessionSample{},
		})
		return
	}

	if !to.After(from) {
		writeJSON(w, http.StatusOK, sessionsResponse{
			Supported: s.runner.SupportsSessionSamples(),
			Mode:      mode,
			Kind:      kind,
			Model:     model,
			Provider:  provider,
			Key:       key,
			Sort:      sortBy,
			From:      from,
			To:        to,
			Items:     []domain.SessionSample{},
		})
		return
	}

	var (
		items     []domain.SessionSample
		supported bool
		err       error
	)
	if mode == "opportunity" {
		items, supported, err = s.runner.SampleOpportunitySessions(ctx, domain.Window{From: from, To: to}, kind, model, provider, key, sortBy, limit)
	} else {
		items, supported, err = s.runner.SampleSessions(ctx, domain.Window{From: from, To: to}, model, provider, limit)
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if len(items) > 0 && s.store != nil {
		provNames := s.providerNameMap(ctx)
		for i := range items {
			if items[i].ProviderRef != "" && (items[i].ProviderName == "" || items[i].ProviderName == items[i].ProviderRef) {
				if name := resolveProviderName(items[i].ProviderRef, provNames); name != "" {
					items[i].ProviderName = name
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, sessionsResponse{
		Supported: supported,
		Mode:      mode,
		Kind:      kind,
		Model:     model,
		Provider:  provider,
		Key:       key,
		Sort:      sortBy,
		From:      from,
		To:        to,
		Items:     nonNilSlice(items),
	})
}

func (s *Server) handleInsights(w http.ResponseWriter, r *http.Request, _ string) {
	ctx := r.Context()
	winParam := strings.TrimSpace(r.URL.Query().Get("window"))
	if winParam == "" {
		winParam = "1h"
	}

	var dur time.Duration
	switch winParam {
	case "1h":
		dur = time.Hour
	case "24h":
		dur = 24 * time.Hour
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported window (want 1h or 24h)"})
		return
	}

	now := time.Now().UTC()

	s.insightsMu.Lock()
	if s.insightsCache != nil {
		if entry, ok := s.insightsCache[winParam]; ok && now.Before(entry.expiresAt) {
			cached := entry.resp
			s.insightsMu.Unlock()
			writeJSON(w, http.StatusOK, cached)
			return
		}
	}
	s.insightsMu.Unlock()

	var (
		ins        *domain.P0Insights
		supported  bool
		dataSource string
		err        error
	)

	// Prefer 100% local calculation from stored v2 opportunity_5m buckets (0ms on production PG).
	if s.store != nil {
		if buckets, listErr := s.store.ListOpportunityBuckets5m(ctx, s.sourceID, now.Add(-dur), now.Add(5*time.Minute)); listErr == nil && len(buckets) > 0 {
			s.enrichOpportunityBuckets(ctx, buckets)
			if localIns, ok := domain.BuildLocalP0Insights(buckets, now, dur); ok && localIns != nil {
				ins = localIns
				supported = true
				dataSource = "local_5m_buckets"
			}
		}
	}

	// Cleanly fall back to live pulse_read.p0_insights_v1 when local v2 buckets are not yet present.
	if !supported && s.runner != nil {
		ins, supported, err = s.runner.P0Insights(ctx, domain.Window{From: now.Add(-dur), To: now})
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		if supported {
			dataSource = "live_pg"
		}
	}

	var data domain.P0Insights
	if ins != nil {
		data = *ins
	}
	data.Normalize()

	if supported && s.store != nil {
		provNames := s.providerNameMap(ctx)
		for i := range data.FanoutTax.TopCostLeaks {
			ref := data.FanoutTax.TopCostLeaks[i].ProviderRef
			if ref != "" && (data.FanoutTax.TopCostLeaks[i].ProviderName == "" || data.FanoutTax.TopCostLeaks[i].ProviderName == ref) {
				if name := resolveProviderName(ref, provNames); name != "" {
					data.FanoutTax.TopCostLeaks[i].ProviderName = name
				}
			}
		}
		for i := range data.CacheTearing.TopTearingProviders {
			ref := data.CacheTearing.TopTearingProviders[i].ProviderRef
			if ref != "" && (data.CacheTearing.TopTearingProviders[i].ProviderName == "" || data.CacheTearing.TopTearingProviders[i].ProviderName == ref) {
				if name := resolveProviderName(ref, provNames); name != "" {
					data.CacheTearing.TopTearingProviders[i].ProviderName = name
				}
			}
		}
	}

	resp := insightsResponse{
		Supported:         supported,
		Window:            winParam,
		GeneratedAt:       now,
		DataSource:        dataSource,
		FanoutTax:         data.FanoutTax,
		CacheTearing:      data.CacheTearing,
		SilentDegradation: data.SilentDegradation,
		VIPImpact:         data.VIPImpact,
	}

	s.insightsMu.Lock()
	if s.insightsCache == nil {
		s.insightsCache = make(map[string]cachedP0Insights)
	}
	s.insightsCache[winParam] = cachedP0Insights{
		resp:      resp,
		expiresAt: now.Add(insightsCacheTTL),
	}
	s.insightsMu.Unlock()

	writeJSON(w, http.StatusOK, resp)
}
