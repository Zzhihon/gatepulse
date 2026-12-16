package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Zzhihon/gatepulse/internal/collector"
	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/detector"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
)

// Server exposes the internal authenticated operator console API, SSE stream, and React UI.
type Server struct {
	cfg       config.Config
	store     ports.Store
	runner    *collector.Runner
	explainer ports.Explainer
	auth      *authenticator
	webFS     fs.FS
	sourceID  string

	insightsMu    sync.Mutex
	insightsCache map[string]cachedP0Insights

	waterfallMu    sync.Mutex
	waterfallCache map[string]cachedWaterfall
	waterfallSem   chan struct{}

	stageTimingsMu    sync.Mutex
	stageTimingsCache map[string]cachedStageTimings
}

func New(
	cfg config.Config,
	st ports.Store,
	runner *collector.Runner,
	explainer ports.Explainer,
	webFS fs.FS,
	sourceID string,
) *Server {
	return &Server{
		cfg:           cfg,
		store:         st,
		runner:        runner,
		explainer:     explainer,
		auth:          newAuthenticator(cfg.Auth),
		webFS:         webFS,
		sourceID:       sourceID,
		insightsCache:     make(map[string]cachedP0Insights),
		waterfallCache:    make(map[string]cachedWaterfall),
		waterfallSem:      make(chan struct{}, 2),
		stageTimingsCache: make(map[string]cachedStageTimings),
	}
}

// Handler mounts all internal API endpoints (and optionally delegates `/status` + `/api/public/*` when publicHandler != nil in --role=all mode).
func (s *Server) Handler(publicHandler http.Handler) http.Handler {
	mux := http.NewServeMux()

	// Health probes
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "role": "internal"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		lastOK, lastErr, stale := s.runner.Status()
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           !stale,
			"last_poll_ok": lastOK,
			"last_error":   lastErr,
			"data_stale":   stale,
		})
	})

	// Auth endpoints
	mux.HandleFunc("GET /api/auth/me", s.handleMe)
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)

	// Authenticated internal APIs
	mux.HandleFunc("GET /api/overview", s.requireAuth(s.handleOverview))
	mux.HandleFunc("GET /api/kline", s.requireAuth(s.handleKline))
	mux.HandleFunc("GET /api/sessions", s.requireAuth(s.handleSessions))
	mux.HandleFunc("GET /api/insights", s.requireAuth(s.handleInsights))
	mux.HandleFunc("GET /api/opportunities", s.requireAuth(s.handleOpportunities))
	mux.HandleFunc("GET /api/opportunities/trend", s.requireAuth(s.handleOpportunityTrend))
	mux.HandleFunc("GET /api/tuning", s.requireAuth(s.handleListTuning))
	mux.HandleFunc("POST /api/tuning", s.requireAuth(s.handleCreateTuning))
	mux.HandleFunc("DELETE /api/tuning/{id}", s.requireAuth(s.handleDeleteTuning))
	mux.HandleFunc("GET /api/requests/{requestId}/attempts", s.requireAuth(s.handleRequestAttempts))
	mux.HandleFunc("GET /api/backfill", s.requireAuth(s.handleGetBackfill))
	mux.HandleFunc("POST /api/backfill", s.requireAuth(s.handleStartBackfill))
	mux.HandleFunc("GET /api/phenomena", s.requireAuth(s.handleListPhenomena))
	mux.HandleFunc("GET /api/phenomena/{id}", s.requireAuth(s.handleGetPhenomenon))
	mux.HandleFunc("POST /api/phenomena/{id}/feedback", s.requireAuth(s.handleFeedback))
	mux.HandleFunc("POST /api/phenomena/{id}/explain", s.requireAuth(s.handleExplain))
	mux.HandleFunc("GET /api/events", s.requireAuth(s.handleSSE))

	mux.HandleFunc("GET /api/profiles", s.requireAuth(s.handleListProfiles))
	mux.HandleFunc("POST /api/profiles", s.requireAuth(s.handleUpsertProfile))
	mux.HandleFunc("DELETE /api/profiles/{poolId}", s.requireAuth(s.handleDeleteProfile))
	mux.HandleFunc("GET /api/baselines", s.requireAuth(s.handleListBaselines))

	mux.HandleFunc("GET /api/watchlists", s.requireAuth(s.handleListWatchlists))
	mux.HandleFunc("POST /api/watchlists", s.requireAuth(s.handleUpsertWatchlist))
	mux.HandleFunc("DELETE /api/watchlists/{id}", s.requireAuth(s.handleDeleteWatchlist))

	mux.HandleFunc("GET /api/silences", s.requireAuth(s.handleListSilences))
	mux.HandleFunc("POST /api/silences", s.requireAuth(s.handleCreateSilence))
	mux.HandleFunc("DELETE /api/silences/{id}", s.requireAuth(s.handleDeleteSilence))

	mux.HandleFunc("GET /api/public-admin/catalog", s.requireAuth(s.handleListCatalog))
	mux.HandleFunc("POST /api/public-admin/catalog", s.requireAuth(s.handleUpsertCatalog))
	mux.HandleFunc("DELETE /api/public-admin/catalog/{slug}", s.requireAuth(s.handleDeleteCatalog))

	mux.HandleFunc("GET /api/public-admin/overrides", s.requireAuth(s.handleListOverrides))
	mux.HandleFunc("POST /api/public-admin/overrides", s.requireAuth(s.handleCreateOverride))
	mux.HandleFunc("DELETE /api/public-admin/overrides/{id}", s.requireAuth(s.handleDeleteOverride))

	mux.HandleFunc("GET /api/public-admin/banners", s.requireAuth(s.handleListBanners))
	mux.HandleFunc("POST /api/public-admin/banners", s.requireAuth(s.handleUpsertBanner))
	mux.HandleFunc("DELETE /api/public-admin/banners/{id}", s.requireAuth(s.handleDeleteBanner))

	mux.HandleFunc("GET /api/audit", s.requireAuth(s.handleListAudit))

	// Optional combined-mode delegation for single-container quickstart (--role=all)
	if publicHandler != nil && s.cfg.PublicStatus.Enabled {
		mux.Handle("GET /api/public/", publicHandler)
		mux.Handle("GET /status", publicHandler)
		mux.Handle("GET /status/", publicHandler)
	} else if !s.cfg.PublicStatus.Enabled {
		mux.HandleFunc("GET /status", http.NotFound)
		mux.HandleFunc("GET /status/", http.NotFound)
		mux.HandleFunc("GET /api/public/", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "public status disabled"})
		})
	}

	mux.HandleFunc("GET /assets/", s.handleStaticAsset)
	mux.HandleFunc("GET /", s.handleSPA)
	return mux
}

func (s *Server) requireAuth(fn func(w http.ResponseWriter, r *http.Request, actor string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := s.auth.Actor(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		fn(w, r, actor)
	}
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.auth.Actor(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": ok,
		"actor":         actor,
		"auth_mode":     s.cfg.Auth.Mode,
		"gateway_type":  s.cfg.Gateway.Type,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if !s.auth.VerifyCredentials(body.Username, body.Password) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid credentials"})
		return
	}
	s.auth.IssueCookie(w, body.Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "actor": body.Username})
}

func (s *Server) handleLogout(w http.ResponseWriter, _ *http.Request) {
	s.auth.ClearCookie(w)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type matrixRow struct {
	ModelRef         string  `json:"model_ref"`
	ProviderRef      string  `json:"provider_ref"`
	ProviderName     string  `json:"provider_name"`
	Eligible         int64   `json:"eligible"`
	Succeeded        int64   `json:"succeeded"`
	Failed           int64   `json:"failed"`
	FailureRatio     float64 `json:"failure_ratio"`
	AffectedUsers    int64   `json:"affected_users"`
	RescuedRatio     float64 `json:"rescued_ratio"`
	P95LatencyMs     int     `json:"p95_latency_ms"`
	SupplierCredits  string  `json:"supplier_credits"`
	ActiveKeyState   string  `json:"active_key_state"`
	BalanceDisplay   string  `json:"balance_display"`
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request, _ string) {
	ctx := r.Context()
	now := time.Now().UTC()
	var lastOK time.Time
	var lastErr string
	var stale bool
	var pubSnap *domain.PublicSnapshot
	var fastMetrics domain.MetricEvidence
	var impact5m []domain.Impact5mRow
	if s.runner != nil {
		lastOK, lastErr, stale = s.runner.Status()
		pubSnap = s.runner.LatestPublicSnapshot()
		fastMetrics = s.runner.LatestFastMetrics()
		impact5m = s.runner.LatestImpact5m()
	}
	impactIdx := domain.BuildImpact5mIndex(impact5m)

	now5mCut := now.Add(-6 * time.Minute)
	baseStartCut := now.Add(-36 * time.Minute)

	phenomena, _ := s.store.ListPhenomena(ctx, true, 200)
	// Fetch 35m attempt_model_provider & request_model buckets once: [now-36m, now-6m) for 30m baseline, [now-6m, now+1m) for 5m live metrics.
	attProvBuckets, _ := s.store.ListTrafficBuckets1m(ctx, s.sourceID, domain.GrainAttemptModelProvider, baseStartCut, now.Add(time.Minute))
	attKeyBuckets, _ := s.store.ListTrafficBuckets1m(ctx, s.sourceID, domain.GrainAttemptModelKey, now5mCut, now.Add(time.Minute))
	reqBuckets35m, _ := s.store.ListTrafficBuckets1m(ctx, s.sourceID, domain.GrainRequestModel, baseStartCut, now.Add(time.Minute))
	reqBuckets5m6h, _ := s.store.ListTrafficBuckets5m(ctx, s.sourceID, domain.GrainRequestModel, now.Add(-6*time.Hour), now.Add(time.Minute))
	supplySnap, _ := s.store.LatestSupplySnapshot(ctx, s.sourceID)

	provMeta := make(map[string]domain.SupplyKeyState)
	provNames := supplySnap.ProviderNameMap()
	provDir := make(map[string]domain.SupplyProvider)
	provKeys := make(map[string][]domain.SupplyKeyState)
	keyMeta := make(map[string]domain.SupplyKeyState)
	if supplySnap != nil {
		for _, p := range supplySnap.Providers {
			if p.ProviderRef != "" {
				provDir[p.ProviderRef] = p
			}
		}
		for _, k := range supplySnap.Keys {
			if k.KeyRef != "" {
				keyMeta[k.KeyRef] = k
			}
			provKeys[k.ProviderRef] = append(provKeys[k.ProviderRef], k)
			if _, exists := provMeta[k.ProviderRef]; !exists || k.ActiveSuppressionReason != "" || k.UpstreamBalancePausedAt != nil {
				provMeta[k.ProviderRef] = k
			}
		}
	}

	type mpKey struct{ m, p string }
	type ratioAcc struct{ eligible, failed int64 }

	agg := make(map[mpKey]*domain.TrafficBucket)
	baseAgg := make(map[mpKey]*ratioAcc)
	baseModelAgg := make(map[string]*ratioAcc)
	for _, b := range attProvBuckets {
		k := mpKey{m: b.ModelRef, p: b.ProviderRef}
		if b.BucketAt.Before(now5mCut) {
			ba := baseAgg[k]
			if ba == nil {
				ba = &ratioAcc{}
				baseAgg[k] = ba
			}
			ba.eligible += b.Eligible
			ba.failed += b.Failed

			bm := baseModelAgg[b.ModelRef]
			if bm == nil {
				bm = &ratioAcc{}
				baseModelAgg[b.ModelRef] = bm
			}
			bm.eligible += b.Eligible
			bm.failed += b.Failed
			continue
		}
		dst := agg[k]
		if dst == nil {
			cp := b
			if len(b.LatencyHistogram) > 0 {
				cp.LatencyHistogram = append([]int64(nil), b.LatencyHistogram...)
			}
			agg[k] = &cp
		} else {
			dst.Eligible += b.Eligible
			dst.Succeeded += b.Succeeded
			dst.Failed += b.Failed
			if b.AffectedUsers > dst.AffectedUsers {
				dst.AffectedUsers = b.AffectedUsers
			}
			dst.AttemptFaultRequests += b.AttemptFaultRequests
			dst.Rescued += b.Rescued
			dst.SupplierCostUnits = domain.AddUnits(dst.SupplierCostUnits, b.SupplierCostUnits)
			dst.LatencyHistogram = mergeLatencyHist(dst.LatencyHistogram, b.LatencyHistogram)
		}
	}

	var matrix []matrixRow
	for k, b := range agg {
		meta := provMeta[k.p]
		affUsers := b.AffectedUsers
		if exP, ok := impactIdx.ByModelProvider[domain.ModelProviderKey{ModelRef: k.m, ProviderRef: k.p}]; ok {
			affUsers = exP.UnrescuedUsers
		}
		matrix = append(matrix, matrixRow{
			ModelRef:        k.m,
			ProviderRef:     k.p,
			ProviderName:    resolveProviderName(k.p, provNames),
			Eligible:        b.Eligible,
			Succeeded:       b.Succeeded,
			Failed:          b.Failed,
			FailureRatio:    b.FailureRatio(),
			AffectedUsers:   affUsers,
			RescuedRatio:    b.RescuedRatio(),
			P95LatencyMs:    domain.EstimatePercentileMs(b.LatencyHistogram, 0.95),
			SupplierCredits: b.SupplierCostUnits.FormatCredits(2),
			ActiveKeyState:  formatProviderKeyState(k.p, provMeta, provDir),
			BalanceDisplay:  formatBalanceDisplay(meta),
		})
	}
	sort.Slice(matrix, func(i, j int) bool {
		if matrix[i].FailureRatio != matrix[j].FailureRatio {
			return matrix[i].FailureRatio > matrix[j].FailureRatio
		}
		if matrix[i].Eligible != matrix[j].Eligible {
			return matrix[i].Eligible > matrix[j].Eligible
		}
		if matrix[i].ModelRef != matrix[j].ModelRef {
			return matrix[i].ModelRef < matrix[j].ModelRef
		}
		return matrix[i].ProviderRef < matrix[j].ProviderRef
	})

	matrixByMP := make(map[mpKey]matrixRow, len(matrix))
	matrixByModel := make(map[string][]matrixRow)
	for _, row := range matrix {
		matrixByMP[mpKey{m: row.ModelRef, p: row.ProviderRef}] = row
		matrixByModel[row.ModelRef] = append(matrixByModel[row.ModelRef], row)
	}

	// Aggregate 5m attempt_model_key buckets for per-key breakdown on phenomena
	type mpkKey struct{ m, p, k string }
	keyAgg := make(map[mpkKey]*domain.TrafficBucket)
	for _, b := range attKeyBuckets {
		if b.KeyRef == "" {
			continue
		}
		kk := mpkKey{m: b.ModelRef, p: b.ProviderRef, k: b.KeyRef}
		dst := keyAgg[kk]
		if dst == nil {
			cp := b
			keyAgg[kk] = &cp
		} else {
			dst.Eligible += b.Eligible
			dst.Succeeded += b.Succeeded
			dst.Failed += b.Failed
			dst.AuthFailed += b.AuthFailed
			dst.UpstreamLimited += b.UpstreamLimited
			dst.Upstream5xx += b.Upstream5xx
		}
	}
	keysByMP := make(map[mpKey][]*domain.TrafficBucket)
	keysByModel := make(map[string][]*domain.TrafficBucket)
	for kk, b := range keyAgg {
		mp := mpKey{m: kk.m, p: kk.p}
		keysByMP[mp] = append(keysByMP[mp], b)
		keysByModel[kk.m] = append(keysByModel[kk.m], b)
	}

	enrichPhenomenon := func(p domain.Phenomenon) domain.Phenomenon {
		rewriteProviderDisplay(&p, provNames)

		endTime := now
		if p.Lifecycle == domain.LifecycleResolved && p.ResolvedAt != nil {
			endTime = *p.ResolvedAt
		}
		dur := int64(endTime.Sub(p.OpenedAt).Seconds())
		if dur < 0 {
			dur = 0
		}
		p.DurationSeconds = dur

		if p.ModelRef != "" && p.ProviderRef != "" {
			if ba := baseAgg[mpKey{m: p.ModelRef, p: p.ProviderRef}]; ba != nil && ba.eligible > 0 {
				p.BaselineFailureRatio = roundRatio4(float64(ba.failed) / float64(ba.eligible))
			}
		} else if p.ModelRef != "" {
			if bm := baseModelAgg[p.ModelRef]; bm != nil && bm.eligible > 0 {
				p.BaselineFailureRatio = roundRatio4(float64(bm.failed) / float64(bm.eligible))
			}
		}

		if p.ModelRef != "" && p.ProviderRef != "" {
			if mr, ok := matrixByMP[mpKey{m: p.ModelRef, p: p.ProviderRef}]; ok {
				p.P95LatencyMs = mr.P95LatencyMs
				p.SupplierCredits = mr.SupplierCredits
				p.ActiveKeyState = mr.ActiveKeyState
				p.BalanceDisplay = mr.BalanceDisplay
			} else if meta, ok := provMeta[p.ProviderRef]; ok {
				p.ActiveKeyState = formatKeyState(meta)
				p.BalanceDisplay = formatBalanceDisplay(meta)
			}
		} else if p.ProviderRef != "" {
			if meta, ok := provMeta[p.ProviderRef]; ok {
				p.ActiveKeyState = formatKeyState(meta)
				p.BalanceDisplay = formatBalanceDisplay(meta)
			}
		}

		// Build affected_keys (sorted by failed DESC, top 5)
		var candidates []*domain.TrafficBucket
		switch {
		case p.ModelRef != "" && p.ProviderRef != "":
			candidates = keysByMP[mpKey{m: p.ModelRef, p: p.ProviderRef}]
		case p.ProviderRef != "":
			byKey := make(map[string]*domain.TrafficBucket)
			for kk, b := range keyAgg {
				if kk.p != p.ProviderRef {
					continue
				}
				dst := byKey[kk.k]
				if dst == nil {
					cp := *b
					byKey[kk.k] = &cp
				} else {
					dst.Eligible += b.Eligible
					dst.Succeeded += b.Succeeded
					dst.Failed += b.Failed
					dst.AuthFailed += b.AuthFailed
					dst.UpstreamLimited += b.UpstreamLimited
					dst.Upstream5xx += b.Upstream5xx
				}
			}
			for _, b := range byKey {
				candidates = append(candidates, b)
			}
		case p.ModelRef != "":
			candidates = keysByModel[p.ModelRef]
		}

		var affected []domain.AffectedKeySummary
		seenKeys := make(map[string]bool)
		appendKeySummary := func(b *domain.TrafficBucket) {
			if seenKeys[b.KeyRef] {
				return
			}
			seenKeys[b.KeyRef] = true
			meta := keyMeta[b.KeyRef]
			affected = append(affected, domain.AffectedKeySummary{
				KeyRef:          b.KeyRef,
				KeyName:         resolveKeyName(b.KeyRef, keyMeta),
				Eligible:        b.Eligible,
				Failed:          b.Failed,
				FailureRatio:    roundRatio4(b.FailureRatio()),
				AuthFailed:      b.AuthFailed,
				UpstreamLimited: b.UpstreamLimited,
				Upstream5xx:     b.Upstream5xx,
				KeyState:        formatKeyState(meta),
				BalanceDisplay:  formatBalanceDisplay(meta),
			})
		}
		for _, b := range candidates {
			meta := keyMeta[b.KeyRef]
			if b.Failed > 0 || meta.ActiveSuppressionReason != "" || meta.UpstreamBalancePausedAt != nil {
				appendKeySummary(b)
			}
		}
		// Include suppressed or balance-paused provider keys even when 5m traffic dropped to zero
		if p.ProviderRef != "" {
			for _, k := range provKeys[p.ProviderRef] {
				if seenKeys[k.KeyRef] {
					continue
				}
				if k.ActiveSuppressionReason != "" || k.UpstreamBalancePausedAt != nil {
					seenKeys[k.KeyRef] = true
					affected = append(affected, domain.AffectedKeySummary{
						KeyRef:         k.KeyRef,
						KeyName:        resolveKeyName(k.KeyRef, keyMeta),
						KeyState:       formatKeyState(k),
						BalanceDisplay: formatBalanceDisplay(k),
					})
				}
			}
		}
		// Fallback for non-failure anomalies (e.g., pure latency degradation)
		if len(affected) == 0 && len(candidates) > 0 {
			for _, b := range candidates {
				appendKeySummary(b)
			}
		}
		sort.Slice(affected, func(i, j int) bool {
			if affected[i].Failed != affected[j].Failed {
				return affected[i].Failed > affected[j].Failed
			}
			if affected[i].FailureRatio != affected[j].FailureRatio {
				return affected[i].FailureRatio > affected[j].FailureRatio
			}
			if affected[i].Eligible != affected[j].Eligible {
				return affected[i].Eligible > affected[j].Eligible
			}
			return affected[i].KeyRef < affected[j].KeyRef
		})
		if len(affected) > 5 {
			affected = affected[:5]
		}
		p.AffectedKeys = nonNilSlice(affected)

		// Build peer_providers from matrix rows serving the same model_ref
		var peers []domain.PeerProviderSummary
		if p.ModelRef != "" {
			for _, row := range matrixByModel[p.ModelRef] {
				peers = append(peers, domain.PeerProviderSummary{
					ProviderRef:  row.ProviderRef,
					ProviderName: row.ProviderName,
					Eligible:     row.Eligible,
					Failed:       row.Failed,
					FailureRatio: row.FailureRatio,
					RescuedRatio: row.RescuedRatio,
					IsCurrent:    p.ProviderRef != "" && row.ProviderRef == p.ProviderRef,
				})
			}
			sort.Slice(peers, func(i, j int) bool {
				if peers[i].IsCurrent != peers[j].IsCurrent {
					return peers[i].IsCurrent
				}
				if peers[i].FailureRatio != peers[j].FailureRatio {
					return peers[i].FailureRatio > peers[j].FailureRatio
				}
				if peers[i].Eligible != peers[j].Eligible {
					return peers[i].Eligible > peers[j].Eligible
				}
				return peers[i].ProviderRef < peers[j].ProviderRef
			})
		}
		p.PeerProviders = nonNilSlice(peers)
		if p.Lifecycle != domain.LifecycleResolved {
			if p.ActiveUsers5m == 0 && impactIdx.Available {
				if p.EntityKind == "family" {
					if exF, ok := impactIdx.ByFamily[p.EntityRef]; ok {
						p.ActiveUsers5m = exF.ActiveUsers
					}
				} else if p.ModelRef != "" {
					if exM, ok := impactIdx.ByModel[p.ModelRef]; ok {
						p.ActiveUsers5m = exM.ActiveUsers
					}
				}
			}
			p.PrevalenceLevel, p.PrevalenceScore, p.ImpactDomain = classifyPrevalence(p)
			p.ImpactTier = classifyImpactTier(p)
		}
		return p
	}

	var activeEnriched, hotFeed, supplyFeed, singleUserFeed, resolvedFeed []domain.Phenomenon
	for _, raw := range phenomena {
		p := enrichPhenomenon(raw)
		if p.Lifecycle == domain.LifecycleResolved {
			if p.ResolutionKind == "superseded" {
				continue
			}
			resolvedFeed = append(resolvedFeed, p)
			continue
		}
		activeEnriched = append(activeEnriched, p)
		if p.SingleUserLoop || p.Cause == domain.CauseCallerQuotaOrBilling {
			singleUserFeed = append(singleUserFeed, p)
			continue
		}
		if p.FailoverRescue || p.ImpactTier == "rescued" {
			supplyFeed = append(supplyFeed, p)
			continue
		}
		hotFeed = append(hotFeed, p)
		if p.EntityKind == "provider" || p.Cause.Family() == "quota_supply" {
			supplyFeed = append(supplyFeed, p)
		}
	}
	sort.Slice(supplyFeed, func(i, j int) bool { return supplyFeed[i].SupplyRisk > supplyFeed[j].SupplyRisk })
	rankedIssues := buildRankedIssues(activeEnriched)
	businessHealth := buildBusinessHealth(reqBuckets35m, attProvBuckets, rankedIssues, now5mCut, impact5m)
	businessHealth.ProviderHealthGrid = buildProviderHealthGrid(attProvBuckets, rankedIssues, provNames, provMeta, provDir, now5mCut)
	businessHealth.Sparklines = buildBusinessSparklines(reqBuckets5m6h, reqBuckets35m, attProvBuckets, now)

	familyHealth := detector.ComputeFamilyHealth(now, reqBuckets35m, attProvBuckets, supplySnap, fastMetrics, rankedIssues, impact5m)
	recentShocks := buildRecentShocks(resolvedFeed, now)
	earlyWarning := s.buildEarlyWarningStatus(ctx, rankedIssues, recentShocks, fastMetrics)

	// Request-level KPI totals (5m window)
	var totalReq, totalFail, totalRescued int64
	for _, b := range reqBuckets35m {
		if b.BucketAt.Before(now5mCut) {
			continue
		}
		totalReq += b.Eligible
		totalFail += b.Failed
		totalRescued += b.Rescued
	}
	if totalRescued == 0 && businessHealth.RescuedCount5m > 0 {
		totalRescued = businessHealth.RescuedCount5m
	}

	topUsers, _ := s.store.ListLatestUserErrors(ctx, 20)
	profiles, _ := s.store.ListSubscriptionProfiles(ctx)
	baselines, _ := s.store.ListQuotaBaselines(ctx)
	catalog, _ := s.store.ListPublicCatalog(ctx)
	banners, _ := s.store.ListActiveBanners(ctx, now)
	overrides, _ := s.store.ListActiveOverrides(ctx, now)

	writeJSON(w, http.StatusOK, map[string]any{
		"generated_at":          now,
		"source_id":             s.sourceID,
		"gateway_type":          s.cfg.Gateway.Type,
		"public_status_enabled": s.cfg.PublicStatus.Enabled,
		"last_poll_ok_at":       lastOK,
		"last_error":            lastErr,
		"data_stale":            stale,
		"kpis": map[string]any{
			"requests_5m":       totalReq,
			"failed_5m":         totalFail,
			"rescued_5m":        totalRescued,
			"active_phenomena":  len(hotFeed),
			"supply_risks":      len(supplyFeed),
			"single_user_loops": len(singleUserFeed),
		},
		"business_health":  businessHealth,
		"family_health":    nonNilSlice(familyHealth),
		"recent_shocks":    nonNilSlice(recentShocks),
		"early_warning":    earlyWarning,
		"ranked_issues":    nonNilSlice(rankedIssues),
		"hot_feed":         nonNilSlice(hotFeed),
		"supply_feed":      nonNilSlice(supplyFeed),
		"single_user_feed": nonNilSlice(singleUserFeed),
		"resolved_feed":    nonNilSlice(resolvedFeed),
		"matrix":           nonNilSlice(matrix),
		"top_users":        nonNilSlice(topUsers),
		"supply_snapshot":  supplySnap,
		"profiles":         nonNilSlice(profiles),
		"baselines":        nonNilSlice(baselines),
		"public_catalog":   nonNilSlice(catalog),
		"public_banners":   nonNilSlice(banners),
		"public_overrides": nonNilSlice(overrides),
		"public_snapshot":  pubSnap,
		"links":            s.cfg.Links,
	})
}

func (s *Server) handleListPhenomena(w http.ResponseWriter, r *http.Request, _ string) {
	inc := r.URL.Query().Get("include_resolved") == "true"
	list, err := s.store.ListPhenomena(r.Context(), inc, 100)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	provNames := s.providerNameMap(r.Context())
	for i := range list {
		rewriteProviderDisplay(&list[i], provNames)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(list)})
}

func (s *Server) handleGetPhenomenon(w http.ResponseWriter, r *http.Request, _ string) {
	id := r.PathValue("id")
	p, err := s.store.GetPhenomenon(r.Context(), id)
	if err != nil || p == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "phenomenon not found"})
		return
	}
	rewriteProviderDisplay(p, s.providerNameMap(r.Context()))
	events, _ := s.store.ListPhenomenonEvents(r.Context(), id, 50)
	feedback, _ := s.store.ListFeedback(r.Context(), id)
	writeJSON(w, http.StatusOK, map[string]any{
		"phenomenon": p,
		"events":     nonNilSlice(events),
		"feedback":   nonNilSlice(feedback),
	})
}

func (s *Server) handleFeedback(w http.ResponseWriter, r *http.Request, actor string) {
	id := r.PathValue("id")
	p, err := s.store.GetPhenomenon(r.Context(), id)
	if err != nil || p == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "phenomenon not found"})
		return
	}
	var req struct {
		Verdict domain.FeedbackVerdict `json:"verdict"`
		Note    string                 `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	switch req.Verdict {
	case domain.VerdictConfirmedQuota, domain.VerdictUpstreamOutage, domain.VerdictProxyFailure,
		domain.VerdictAuthFailure, domain.VerdictFalsePositive, domain.VerdictRevoked:
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported verdict"})
		return
	}

	now := time.Now().UTC()
	fb := domain.VerificationFeedback{
		ID:           "fb_" + uuid.NewString()[:8],
		PhenomenonID: p.ID,
		EpisodeID:    p.EpisodeID,
		Verdict:      req.Verdict,
		Note:         strings.TrimSpace(req.Note),
		ActorRef:     actor,
		CreatedAt:    now,
	}
	if err := s.store.RecordFeedback(r.Context(), fb); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.store.UpdateCliffSampleVerdict(r.Context(), p.EpisodeID, string(req.Verdict))

	p.LatestVerdict = string(req.Verdict)
	if req.Verdict == domain.VerdictConfirmedQuota {
		p.Confidence = domain.ConfidenceConfirmed
		p.Cause = domain.CauseQuotaConfirmed
	}
	p.UpdatedAt = now
	_ = s.store.UpsertPhenomenon(r.Context(), *p)
	_ = s.store.AppendPhenomenonEvent(r.Context(), domain.PhenomenonEvent{
		ID: "ev_" + uuid.NewString()[:8], PhenomenonID: p.ID, EpisodeID: p.EpisodeID,
		Timestamp: now, Kind: "feedback",
		Summary: fmt.Sprintf("操作者 %s 核实为 %s（%s）", actor, req.Verdict, fb.Note),
	})

	var baseline *domain.QuotaBaseline
	if p.PoolID != "" {
		baseline, _ = s.runner.RecomputePoolBaseline(r.Context(), p.PoolID)
	}
	s.audit(r, actor, "phenomenon.feedback", p.ID, fmt.Sprintf("verdict=%s", req.Verdict))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "phenomenon": p, "baseline": baseline})
}

func (s *Server) handleExplain(w http.ResponseWriter, r *http.Request, actor string) {
	id := r.PathValue("id")
	p, err := s.store.GetPhenomenon(r.Context(), id)
	if err != nil || p == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "phenomenon not found"})
		return
	}
	if s.explainer == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "explainer unavailable"})
		return
	}
	rewriteProviderDisplay(p, s.providerNameMap(r.Context()))
	var prof *domain.SubscriptionProfile
	var bl *domain.QuotaBaseline
	if p.PoolID != "" {
		prof, _ = s.store.GetSubscriptionProfile(r.Context(), p.PoolID)
		if prof != nil {
			bl, _ = s.store.LatestQuotaBaseline(r.Context(), p.PoolID, prof.Version)
		}
	}
	exp, err := s.explainer.Explain(r.Context(), ports.ExplanationInput{
		Phenomenon: *p,
		Profile:    prof,
		Baseline:   bl,
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	now := time.Now().UTC()
	p.LLMExplanation = exp.Summary + "\n" + exp.LikelyMechanism
	p.LLMExplainedAt = &now
	_ = s.store.UpsertPhenomenon(r.Context(), *p)
	s.audit(r, actor, "phenomenon.explain", p.ID, "model="+exp.Model)
	writeJSON(w, http.StatusOK, exp)
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request, _ string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsub := s.runner.SubscribeSSE()
	defer unsub()

	_, _ = fmt.Fprintf(w, "event: ready\ndata: {\"ok\":true}\n\n")
	flusher.Flush()

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			_, _ = fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		case ev := <-ch:
			_, _ = fmt.Fprintf(w, "event: %s\ndata: {\"ts\":%d}\n\n", ev, time.Now().UTC().Unix())
			flusher.Flush()
		}
	}
}

func (s *Server) handleListProfiles(w http.ResponseWriter, r *http.Request, _ string) {
	items, _ := s.store.ListSubscriptionProfiles(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(items)})
}

func (s *Server) handleUpsertProfile(w http.ResponseWriter, r *http.Request, actor string) {
	var p domain.SubscriptionProfile
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if strings.TrimSpace(p.PoolID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "pool_id is required"})
		return
	}
	if p.ID == "" {
		p.ID = "sp_" + uuid.NewString()[:8]
	}
	if existing, _ := s.store.GetSubscriptionProfile(r.Context(), p.PoolID); existing != nil {
		p.Version = existing.Version + 1
	} else if p.Version <= 0 {
		p.Version = 1
	}
	if err := s.store.UpsertSubscriptionProfile(r.Context(), p); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r, actor, "profile.upsert", p.PoolID, fmt.Sprintf("v=%d mode=%s", p.Version, p.BillingMode))
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleDeleteProfile(w http.ResponseWriter, r *http.Request, actor string) {
	poolID := r.PathValue("poolId")
	_ = s.store.DeleteSubscriptionProfile(r.Context(), poolID)
	s.audit(r, actor, "profile.delete", poolID, "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListBaselines(w http.ResponseWriter, r *http.Request, _ string) {
	items, _ := s.store.ListQuotaBaselines(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(items)})
}

func (s *Server) handleListWatchlists(w http.ResponseWriter, r *http.Request, _ string) {
	items, _ := s.store.ListWatchlists(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(items)})
}

func (s *Server) handleUpsertWatchlist(w http.ResponseWriter, r *http.Request, actor string) {
	var item domain.WatchlistEntry
	if err := json.NewDecoder(r.Body).Decode(&item); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if item.ID == "" {
		item.ID = "wl_" + uuid.NewString()[:8]
	}
	item.CreatedAt = time.Now().UTC()
	if err := s.store.UpsertWatchlist(r.Context(), item); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r, actor, "watchlist.upsert", item.EntityKind+":"+item.EntityRef, "")
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleDeleteWatchlist(w http.ResponseWriter, r *http.Request, actor string) {
	id := r.PathValue("id")
	_ = s.store.DeleteWatchlist(r.Context(), id)
	s.audit(r, actor, "watchlist.delete", id, "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListSilences(w http.ResponseWriter, r *http.Request, _ string) {
	items, _ := s.store.ListActiveSilences(r.Context(), time.Now().UTC())
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(items)})
}

func (s *Server) handleCreateSilence(w http.ResponseWriter, r *http.Request, actor string) {
	var sr domain.SilenceRule
	if err := json.NewDecoder(r.Body).Decode(&sr); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if sr.ID == "" {
		sr.ID = "sil_" + uuid.NewString()[:8]
	}
	if sr.StartsAt.IsZero() {
		sr.StartsAt = time.Now().UTC()
	}
	if !sr.EndsAt.After(sr.StartsAt) {
		sr.EndsAt = sr.StartsAt.Add(2 * time.Hour)
	}
	sr.ActorRef = actor
	if err := s.store.CreateSilence(r.Context(), sr); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r, actor, "silence.create", sr.EntityKind+":"+sr.EntityRef, sr.Reason)
	writeJSON(w, http.StatusOK, sr)
}

func (s *Server) handleDeleteSilence(w http.ResponseWriter, r *http.Request, actor string) {
	id := r.PathValue("id")
	_ = s.store.DeleteSilence(r.Context(), id)
	s.audit(r, actor, "silence.delete", id, "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListCatalog(w http.ResponseWriter, r *http.Request, _ string) {
	items, _ := s.store.ListPublicCatalog(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(items)})
}

func (s *Server) handleUpsertCatalog(w http.ResponseWriter, r *http.Request, actor string) {
	var e domain.PublicModelCatalogEntry
	if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if e.Slug == "" || e.ModelRef == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "slug and model_ref are required"})
		return
	}
	if err := s.store.UpsertPublicCatalog(r.Context(), e); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.runner.PublishPublicStatus(r.Context(), time.Now().UTC(), nil)
	s.audit(r, actor, "public_catalog.upsert", e.Slug, e.ModelRef)
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) handleDeleteCatalog(w http.ResponseWriter, r *http.Request, actor string) {
	slug := r.PathValue("slug")
	_ = s.store.DeletePublicCatalog(r.Context(), slug)
	_ = s.runner.PublishPublicStatus(r.Context(), time.Now().UTC(), nil)
	s.audit(r, actor, "public_catalog.delete", slug, "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListOverrides(w http.ResponseWriter, r *http.Request, _ string) {
	items, _ := s.store.ListActiveOverrides(r.Context(), time.Now().UTC())
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(items)})
}

func (s *Server) handleCreateOverride(w http.ResponseWriter, r *http.Request, actor string) {
	var ov domain.StatusOverride
	if err := json.NewDecoder(r.Body).Decode(&ov); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if ov.ID == "" {
		ov.ID = "ov_" + uuid.NewString()[:8]
	}
	if ov.StartsAt.IsZero() {
		ov.StartsAt = time.Now().UTC()
	}
	ov.ActorRef = actor
	if err := s.store.CreateStatusOverride(r.Context(), ov); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.runner.PublishPublicStatus(r.Context(), time.Now().UTC(), nil)
	s.audit(r, actor, "status_override.create", ov.ModelSlug, string(ov.State))
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) handleDeleteOverride(w http.ResponseWriter, r *http.Request, actor string) {
	id := r.PathValue("id")
	_ = s.store.DeleteStatusOverride(r.Context(), id)
	_ = s.runner.PublishPublicStatus(r.Context(), time.Now().UTC(), nil)
	s.audit(r, actor, "status_override.delete", id, "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListBanners(w http.ResponseWriter, r *http.Request, _ string) {
	items, _ := s.store.ListActiveBanners(r.Context(), time.Now().UTC())
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(items)})
}

func (s *Server) handleUpsertBanner(w http.ResponseWriter, r *http.Request, actor string) {
	var b domain.PublicBanner
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if b.ID == "" {
		b.ID = "bn_" + uuid.NewString()[:8]
	}
	if b.StartsAt.IsZero() {
		b.StartsAt = time.Now().UTC()
	}
	if !b.EndsAt.After(b.StartsAt) {
		b.EndsAt = b.StartsAt.Add(4 * time.Hour)
	}
	if err := s.store.UpsertBanner(r.Context(), b); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.runner.PublishPublicStatus(r.Context(), time.Now().UTC(), nil)
	s.audit(r, actor, "status_banner.upsert", b.ID, b.Title)
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) handleDeleteBanner(w http.ResponseWriter, r *http.Request, actor string) {
	id := r.PathValue("id")
	_ = s.store.DeleteBanner(r.Context(), id)
	_ = s.runner.PublishPublicStatus(r.Context(), time.Now().UTC(), nil)
	s.audit(r, actor, "status_banner.delete", id, "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListAudit(w http.ResponseWriter, r *http.Request, _ string) {
	items, _ := s.store.ListAuditLogs(r.Context(), 100)
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(items)})
}

func (s *Server) handleStaticAsset(w http.ResponseWriter, r *http.Request) {
	if s.webFS == nil {
		http.NotFound(w, r)
		return
	}
	clean := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if !strings.HasPrefix(clean, "assets/") {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.FileServer(http.FS(s.webFS)).ServeHTTP(w, r)
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if s.webFS == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body><h1>GatePulse</h1><p>Frontend not built yet. Run <code>make build-web</code>.</p></body></html>`))
		return
	}
	raw, err := fs.ReadFile(s.webFS, "index.html")
	if err != nil {
		http.Error(w, "console ui not built", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(raw)
}

func (s *Server) audit(r *http.Request, actor, action, target, detail string) {
	h := sha256.Sum256([]byte(actor + "|" + action + "|" + target + "|" + detail))
	_ = s.store.AppendAuditLog(r.Context(), domain.AuditLog{
		ID:        "aud_" + uuid.NewString()[:8],
		Timestamp: time.Now().UTC(),
		ActorRef:  actor,
		Action:    action,
		TargetRef: target,
		Detail:    detail,
		DiffHash:  hex.EncodeToString(h[:8]),
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func (s *Server) providerNameMap(ctx context.Context) map[string]string {
	supplySnap, err := s.store.LatestSupplySnapshot(ctx, s.sourceID)
	if err != nil || supplySnap == nil {
		return make(map[string]string)
	}
	return supplySnap.ProviderNameMap()
}

func normalizePhenomenonPresentation(p *domain.Phenomenon) {
	if p == nil {
		return
	}
	if p.Family == "" {
		if p.EntityKind == "family" {
			p.Family = p.EntityRef
		} else if p.ModelRef != "" {
			p.Family = domain.ModelFamily(p.ModelRef)
		}
	}
	if !p.IsPrecursor {
		p.IsPrecursor = p.Cause == domain.CauseFamilyPrecursor ||
			(p.Cause == domain.CauseLatencyDegradation && p.Lifecycle == domain.LifecycleEmerging)
	}
	if p.Lifecycle == domain.LifecycleResolved && p.ResolutionKind == "" {
		if strings.Contains(p.Summary, "[superseded]") {
			p.ResolutionKind = "superseded"
		} else if strings.Contains(p.Summary, "[quiet_retired]") {
			p.ResolutionKind = "quiet_retired"
		} else {
			p.ResolutionKind = "recovered"
		}
	}
	if !p.HasExactImpact && p.UserVisibleAffectedUsers == 0 && p.AffectedUsers > 0 && !(p.EntityKind == "provider" && p.FailoverRescue && p.RescuedRatio >= 0.99) {
		p.UserVisibleAffectedUsers = p.AffectedUsers
	}
	if p.AffectedUsers == 1 && p.FailedRequests > 0 {
		p.DominantUserShare = 1.0
	}
	if p.Headline != "" {
		if strings.Contains(p.Headline, "（仅 1 人，占比 0%）") {
			if p.FailedRequests > 0 {
				p.Headline = strings.ReplaceAll(p.Headline, "（仅 1 人，占比 0%）", "（仅 1 人，占比 100%）")
			} else {
				p.Headline = strings.ReplaceAll(p.Headline, "（仅 1 人，占比 0%）", "（仅 1 人）")
			}
		}
		if strings.Contains(p.Headline, "（仅 0 人，占比 0%）") {
			repl := ""
			if p.FailedRequests > 0 {
				repl = fmt.Sprintf("（失败率 %.1f%%）", p.FailureRatio*100)
			}
			p.Headline = strings.ReplaceAll(p.Headline, "（仅 0 人，占比 0%）", repl)
		}
		if strings.HasPrefix(p.Headline, "[穿透 0 人] ") {
			p.Headline = "[供给异常] " + strings.TrimPrefix(p.Headline, "[穿透 0 人] ")
		}
	}
	if p.Summary != "" && p.AffectedUsers <= 0 && strings.Contains(p.Summary, "波及 0 个独立用户 / 0 个组织") {
		p.Summary = strings.ReplaceAll(p.Summary, "波及 0 个独立用户 / 0 个组织", "暂未归属到具体用户")
	}
}

func rewriteProviderDisplay(p *domain.Phenomenon, provNames map[string]string) {
	if p == nil {
		return
	}
	normalizePhenomenonPresentation(p)
	ref := p.ProviderRef
	if ref == "" && p.EntityKind == "provider" {
		ref = p.EntityRef
	}
	if ref == "" {
		return
	}
	pName := resolveProviderName(ref, provNames)
	p.ProviderName = pName
	replaceAll := func(oldVal, newVal string) {
		if oldVal == "" || newVal == "" || oldVal == newVal {
			return
		}
		p.EntityDisplay = strings.ReplaceAll(p.EntityDisplay, oldVal, newVal)
		p.Headline = strings.ReplaceAll(p.Headline, oldVal, newVal)
		p.Summary = strings.ReplaceAll(p.Summary, oldVal, newVal)
	}
	replaceAll(ref, pName)
	if p.EntityKind == "provider" && p.EntityRef != "" && p.EntityRef != ref {
		replaceAll(p.EntityRef, pName)
	}
	if realName := strings.TrimSpace(provNames[ref]); realName != "" {
		if shortTag := shortUUIDTag(ref); shortTag != "" {
			replaceAll(shortTag, realName)
		}
	}
	if p.EntityDisplay == "" && p.ModelRef != "" && pName != "" {
		p.EntityDisplay = fmt.Sprintf("%s @ %s", p.ModelRef, pName)
	}
}

func shortUUIDTag(ref string) string {
	if _, err := uuid.Parse(ref); err == nil && len(ref) >= 8 {
		return "#" + ref[:8]
	}
	return ""
}

func resolveProviderName(provRef string, provNames map[string]string) string {
	if provRef == "" {
		return ""
	}
	if name := strings.TrimSpace(provNames[provRef]); name != "" {
		return name
	}
	if short := shortUUIDTag(provRef); short != "" {
		return short
	}
	return provRef
}

func resolveKeyName(keyRef string, keyMeta map[string]domain.SupplyKeyState) string {
	if keyRef == "" {
		return ""
	}
	if meta, ok := keyMeta[keyRef]; ok {
		if name := strings.TrimSpace(meta.KeyName); name != "" {
			return name
		}
	}
	if short := shortUUIDTag(keyRef); short != "" {
		return short
	}
	return keyRef
}

func formatProviderKeyState(provRef string, provMeta map[string]domain.SupplyKeyState, provDir map[string]domain.SupplyProvider) string {
	if meta, ok := provMeta[provRef]; ok {
		return formatKeyState(meta)
	}
	if dir, ok := provDir[provRef]; ok {
		if !dir.ProviderEnabled {
			return "disabled"
		}
		return "no_active_key"
	}
	return "unknown"
}

func formatKeyState(meta domain.SupplyKeyState) string {
	if meta.ActiveSuppressionReason != "" {
		return "suppressed:" + meta.ActiveSuppressionReason
	}
	if meta.UpstreamBalancePausedAt != nil {
		return "balance_paused"
	}
	if meta.Status != "" {
		return meta.Status
	}
	return "active"
}

func formatBalanceDisplay(meta domain.SupplyKeyState) string {
	if meta.BalanceStatus == "ok" {
		if meta.BalanceUnlimited {
			return "不限额"
		}
		if meta.QuotaWindowExceeded {
			win := strings.TrimSpace(meta.QuotaWindowLabel)
			if win == "" {
				win = "周期"
			}
			return win + " 额度已满"
		}
		if meta.BalanceAmount != "" {
			if meta.BalanceUnit != "" {
				return meta.BalanceAmount + " " + meta.BalanceUnit
			}
			return meta.BalanceAmount
		}
	}
	return "未知/无余额接口"
}

func mergeLatencyHist(dst, src []int64) []int64 {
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

func roundRatio4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func (s *Server) handleGetBackfill(w http.ResponseWriter, _ *http.Request, _ string) {
	if s.runner == nil {
		writeJSON(w, http.StatusOK, collector.BackfillStatus{Supported: false})
		return
	}
	writeJSON(w, http.StatusOK, s.runner.BackfillStatus())
}

func (s *Server) handleStartBackfill(w http.ResponseWriter, r *http.Request, _ string) {
	if s.runner == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": collector.ErrBackfillUnsupported.Error()})
		return
	}
	opts := collector.BackfillOptions{
		Days:         14,
		ChunkMinutes: 30,
		SleepMs:      150,
		PurgeUnknown: true,
	}
	if r.Body != nil && r.ContentLength != 0 {
		var req struct {
			Days         *int  `json:"days"`
			ChunkMinutes *int  `json:"chunk_minutes"`
			SleepMs      *int  `json:"sleep_ms"`
			PurgeUnknown *bool `json:"purge_unknown"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		if req.Days != nil {
			opts.Days = *req.Days
		}
		if req.ChunkMinutes != nil {
			opts.ChunkMinutes = *req.ChunkMinutes
		}
		if req.SleepMs != nil {
			opts.SleepMs = *req.SleepMs
		}
		if req.PurgeUnknown != nil {
			opts.PurgeUnknown = *req.PurgeUnknown
		}
	}
	st, err := s.runner.StartBackfill(opts)
	if err != nil {
		switch {
		case strings.Contains(err.Error(), "already running"):
			writeJSON(w, http.StatusConflict, st)
		case strings.Contains(err.Error(), "does not support"):
			writeJSON(w, http.StatusNotImplemented, map[string]string{"error": err.Error()})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		return
	}
	writeJSON(w, http.StatusAccepted, st)
}

func buildRecentShocks(resolvedFeed []domain.Phenomenon, now time.Time) []domain.RecentShock {
	const (
		shockWindow = 45 * time.Minute
		dedupWindow = 15 * time.Minute
		maxShocks   = 5
	)

	isEligible := func(p domain.Phenomenon) bool {
		if p.Lifecycle != domain.LifecycleResolved || p.ResolvedAt == nil {
			return false
		}
		age := now.Sub(*p.ResolvedAt)
		if age > shockWindow || age < -2*time.Minute {
			return false
		}
		if p.SingleUserLoop || p.Cause == domain.CauseCallerQuotaOrBilling {
			return false
		}
		if p.ResolutionKind == "superseded" {
			return false
		}
		if p.ResolutionKind == "quiet_retired" && (p.DurationSeconds > 3600 || p.FailedRequests < 5) {
			return false
		}
		return p.EntityKind == "family" ||
			p.EntityKind == "model" ||
			p.Cause == domain.CausePoolExhausted ||
			p.Cause == domain.CauseFamilyOutage ||
			p.Cause == domain.CauseFamilyPrecursor ||
			p.Cause == domain.CauseModelSupply ||
			p.Cause == domain.CauseProxyEgress ||
			p.ConfirmedFact ||
			(p.FailedRequests >= 8 && p.FailureRatio >= 0.15) ||
			p.P95TTFTMs >= 25000
	}

	// Index qualifying family shocks first so child provider shocks within the same 15m window deduplicate cleanly.
	famShocks := make(map[string][]time.Time)
	qualifying := make([]domain.Phenomenon, 0, len(resolvedFeed))
	for _, p := range resolvedFeed {
		if !isEligible(p) {
			continue
		}
		qualifying = append(qualifying, p)
		if p.EntityKind == "family" && p.EntityRef != "" && p.ResolvedAt != nil {
			famShocks[p.EntityRef] = append(famShocks[p.EntityRef], p.ResolvedAt.UTC())
		}
	}

	coveredByFamily := func(fam string, resolvedAt time.Time) bool {
		if fam == "" {
			return false
		}
		for _, fRes := range famShocks[fam] {
			diff := resolvedAt.Sub(fRes)
			if diff < 0 {
				diff = -diff
			}
			if diff <= dedupWindow {
				return true
			}
		}
		return false
	}

	shocks := make([]domain.RecentShock, 0, len(qualifying))
	for _, p := range qualifying {
		resAt := p.ResolvedAt.UTC()
		fam := p.Family
		if fam == "" && p.EntityKind == "family" {
			fam = p.EntityRef
		} else if fam == "" && p.ModelRef != "" {
			fam = domain.ModelFamily(p.ModelRef)
		}
		if p.EntityKind == "provider" && coveredByFamily(fam, resAt) {
			continue
		}

		severity := "warning"
		if p.Cause == domain.CauseFamilyOutage ||
			p.Cause == domain.CausePoolExhausted ||
			p.Cause == domain.CauseModelSupply ||
			p.Cause == domain.CauseProxyEgress ||
			p.ConfirmedFact ||
			(p.FailureRatio >= 0.25 && p.FailedRequests >= 10) {
			severity = "critical"
		}

		minsAgo := int(math.Round(now.Sub(resAt).Minutes()))
		if minsAgo < 0 {
			minsAgo = 0
		}
		resKind := p.ResolutionKind
		if resKind == "" {
			resKind = "recovered"
		}
		durSec := p.DurationSeconds
		if durSec <= 0 && resAt.After(p.OpenedAt) {
			durSec = int64(resAt.Sub(p.OpenedAt).Seconds())
		}

		shocks = append(shocks, domain.RecentShock{
			ID:               p.ID,
			EntityKind:       p.EntityKind,
			EntityRef:        p.EntityRef,
			EntityDisplay:    p.EntityDisplay,
			Family:           fam,
			ModelRef:         p.ModelRef,
			ProviderRef:      p.ProviderRef,
			Cause:            string(p.Cause),
			CauseLabel:       p.Cause.LabelZH(),
			Headline:         p.Headline,
			Severity:         severity,
			OpenedAt:         p.OpenedAt.UTC(),
			ResolvedAt:       resAt,
			DurationSeconds:  durSec,
			MinutesAgo:       minsAgo,
			PeakFailureRatio: p.FailureRatio,
			FailedRequests:   p.FailedRequests,
			AffectedUsers:    p.AffectedUsers,
			P95TTFTMs:        p.P95TTFTMs,
			ResolutionKind:   resKind,
			PublicDraft:      p.PublicDraft,
		})
	}

	sort.Slice(shocks, func(i, j int) bool {
		if (shocks[i].Severity == "critical") != (shocks[j].Severity == "critical") {
			return shocks[i].Severity == "critical"
		}
		if (shocks[i].EntityKind == "family") != (shocks[j].EntityKind == "family") {
			return shocks[i].EntityKind == "family"
		}
		if !shocks[i].ResolvedAt.Equal(shocks[j].ResolvedAt) {
			return shocks[i].ResolvedAt.After(shocks[j].ResolvedAt)
		}
		return shocks[i].ID < shocks[j].ID
	})
	if len(shocks) > maxShocks {
		shocks = shocks[:maxShocks]
	}
	return nonNilSlice(shocks)
}

func (s *Server) buildEarlyWarningStatus(
	ctx context.Context,
	activeEnriched []domain.Phenomenon,
	recentShocks []domain.RecentShock,
	fastMetrics domain.MetricEvidence,
) domain.EarlyWarningStatus {
	var precursors, criticals int
	for _, p := range activeEnriched {
		if p.Lifecycle == domain.LifecycleResolved || p.SingleUserLoop || p.Cause == domain.CauseCallerQuotaOrBilling {
			continue
		}
		if p.IsPrecursor || p.Cause == domain.CauseFamilyPrecursor ||
			(p.Cause == domain.CauseLatencyDegradation && p.Lifecycle == domain.LifecycleEmerging) {
			precursors++
			continue
		}
		if p.Lifecycle == domain.LifecycleDegraded ||
			p.Cause == domain.CauseFamilyOutage ||
			p.Cause == domain.CausePoolExhausted ||
			p.Cause == domain.CauseModelSupply ||
			p.Cause == domain.CauseProxyEgress ||
			p.ConfirmedFact {
			criticals++
		}
	}

	st := domain.EarlyWarningStatus{
		TelegramEnabled: s.cfg.Notify.Telegram.Enabled &&
			strings.TrimSpace(s.cfg.Notify.Telegram.BotToken) != "" &&
			strings.TrimSpace(s.cfg.Notify.Telegram.ChatID) != "",
		FastMetricsAvailable: fastMetrics.Available,
		ExhaustedBurst2m:     fastMetrics.ExhaustedBurst2m,
		CooldownBurst3m:      fastMetrics.CooldownBurst3m,
		ActivePrecursors:     precursors,
		ActiveCriticals:      criticals,
		RecentShocksCount:    len(recentShocks),
	}

	if s.store != nil {
		lastItem, err := s.store.LastSentOutbox(ctx, "telegram")
		if err == nil && lastItem == nil {
			lastItem, err = s.store.LastSentOutbox(ctx, "")
		}
		if err == nil && lastItem != nil {
			ts := lastItem.NextAttempt
			if ts.IsZero() {
				ts = lastItem.CreatedAt
			}
			tsUTC := ts.UTC()
			st.LastPushAt = &tsUTC
			st.LastPushStatus = lastItem.Status
		}
	}
	return st
}
