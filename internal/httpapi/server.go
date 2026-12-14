package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zzhihon/gatepulse/internal/collector"
	"github.com/Zzhihon/gatepulse/internal/config"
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
		cfg:       cfg,
		store:     st,
		runner:    runner,
		explainer: explainer,
		auth:      newAuthenticator(cfg.Auth),
		webFS:     webFS,
		sourceID:  sourceID,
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
	if publicHandler != nil {
		mux.Handle("GET /api/public/", publicHandler)
		mux.Handle("GET /status", publicHandler)
		mux.Handle("GET /status/", publicHandler)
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
	lastOK, lastErr, stale := s.runner.Status()

	phenomena, _ := s.store.ListPhenomena(ctx, true, 100)
	var hotFeed, supplyFeed, singleUserFeed, resolvedFeed []domain.Phenomenon
	for _, p := range phenomena {
		if p.Lifecycle == domain.LifecycleResolved {
			resolvedFeed = append(resolvedFeed, p)
			continue
		}
		if p.SingleUserLoop || p.Cause == domain.CauseCallerQuotaOrBilling {
			singleUserFeed = append(singleUserFeed, p)
			continue
		}
		hotFeed = append(hotFeed, p)
		if p.EntityKind == "provider" || p.FailoverRescue || p.Cause.Family() == "quota_supply" {
			supplyFeed = append(supplyFeed, p)
		}
	}
	sort.Slice(supplyFeed, func(i, j int) bool { return supplyFeed[i].SupplyRisk > supplyFeed[j].SupplyRisk })

	// Build 5m Model × Provider matrix
	attBuckets, _ := s.store.ListTrafficBuckets1m(ctx, s.sourceID, domain.GrainAttemptModelProvider, now.Add(-6*time.Minute), now.Add(time.Minute))
	reqBuckets, _ := s.store.ListTrafficBuckets1m(ctx, s.sourceID, domain.GrainRequestModel, now.Add(-6*time.Minute), now.Add(time.Minute))
	supplySnap, _ := s.store.LatestSupplySnapshot(ctx, s.sourceID)

	provMeta := make(map[string]domain.SupplyKeyState)
	if supplySnap != nil {
		for _, k := range supplySnap.Keys {
			if _, exists := provMeta[k.ProviderRef]; !exists || k.ActiveSuppressionReason != "" || k.UpstreamBalancePausedAt != nil {
				provMeta[k.ProviderRef] = k
			}
		}
	}

	type mpKey struct{ m, p string }
	agg := make(map[mpKey]*domain.TrafficBucket)
	for _, b := range attBuckets {
		k := mpKey{m: b.ModelRef, p: b.ProviderRef}
		dst := agg[k]
		if dst == nil {
			cp := b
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
		}
	}
	var matrix []matrixRow
	for k, b := range agg {
		meta := provMeta[k.p]
		pName := meta.ProviderName
		if pName == "" {
			pName = k.p
		}
		keyState := "active"
		if meta.ActiveSuppressionReason != "" {
			keyState = "suppressed:" + meta.ActiveSuppressionReason
		} else if meta.UpstreamBalancePausedAt != nil {
			keyState = "balance_paused"
		}
		balDisp := "未知/无余额接口"
		if meta.BalanceStatus == "ok" {
			if meta.BalanceUnlimited {
				balDisp = "不限额"
			} else if meta.BalanceAmount != "" {
				balDisp = meta.BalanceAmount + " " + meta.BalanceUnit
			}
		}
		matrix = append(matrix, matrixRow{
			ModelRef:        k.m,
			ProviderRef:     k.p,
			ProviderName:    pName,
			Eligible:        b.Eligible,
			Succeeded:       b.Succeeded,
			Failed:          b.Failed,
			FailureRatio:    b.FailureRatio(),
			AffectedUsers:   b.AffectedUsers,
			RescuedRatio:    b.RescuedRatio(),
			P95LatencyMs:    domain.EstimatePercentileMs(b.LatencyHistogram, 0.95),
			SupplierCredits: b.SupplierCostUnits.FormatCredits(2),
			ActiveKeyState:  keyState,
			BalanceDisplay:  balDisp,
		})
	}
	sort.Slice(matrix, func(i, j int) bool {
		if matrix[i].FailureRatio != matrix[j].FailureRatio {
			return matrix[i].FailureRatio > matrix[j].FailureRatio
		}
		return matrix[i].Eligible > matrix[j].Eligible
	})

	// Request-level KPI totals
	var totalReq, totalFail, totalRescued int64
	for _, b := range reqBuckets {
		totalReq += b.Eligible
		totalFail += b.Failed
		totalRescued += b.Rescued
	}

	topUsers, _ := s.store.ListLatestUserErrors(ctx, 20)
	profiles, _ := s.store.ListSubscriptionProfiles(ctx)
	baselines, _ := s.store.ListQuotaBaselines(ctx)
	catalog, _ := s.store.ListPublicCatalog(ctx)
	banners, _ := s.store.ListActiveBanners(ctx, now)
	overrides, _ := s.store.ListActiveOverrides(ctx, now)

	writeJSON(w, http.StatusOK, map[string]any{
		"generated_at":     now,
		"source_id":        s.sourceID,
		"gateway_type":     s.cfg.Gateway.Type,
		"last_poll_ok_at":  lastOK,
		"last_error":       lastErr,
		"data_stale":       stale,
		"kpis": map[string]any{
			"requests_5m":        totalReq,
			"failed_5m":          totalFail,
			"rescued_5m":         totalRescued,
			"active_phenomena":   len(hotFeed),
			"supply_risks":       len(supplyFeed),
			"single_user_loops":  len(singleUserFeed),
		},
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
		"public_snapshot":  s.runner.LatestPublicSnapshot(),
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
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(list)})
}

func (s *Server) handleGetPhenomenon(w http.ResponseWriter, r *http.Request, _ string) {
	id := r.PathValue("id")
	p, err := s.store.GetPhenomenon(r.Context(), id)
	if err != nil || p == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "phenomenon not found"})
		return
	}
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
