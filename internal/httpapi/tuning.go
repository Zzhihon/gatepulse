package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zzhihon/gatepulse/internal/domain"
)

const (
	tuningMaxLookback   = 35 * 24 * time.Hour
	tuningMaxFutureSkew = 24 * time.Hour
)

// handleListTuning serves GET /api/tuning?window=24h|7d, computing live before/after
// impact comparisons for each stored operator tuning checkpoint strictly from local buckets.
func (s *Server) handleListTuning(w http.ResponseWriter, r *http.Request, _ string) {
	ctx := r.Context()
	winParam := strings.TrimSpace(r.URL.Query().Get("window"))
	if winParam == "" {
		winParam = "24h"
	}
	var winDur time.Duration
	switch winParam {
	case "24h":
		winDur = 24 * time.Hour
	case "7d":
		winDur = 7 * 24 * time.Hour
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported window (want 24h or 7d)"})
		return
	}

	if s.store == nil {
		writeJSON(w, http.StatusOK, domain.TuningListResponse{
			Window: winParam,
			Items:  []domain.TuningCheckpointView{},
		})
		return
	}

	checkpoints, err := s.store.ListTuningCheckpoints(ctx, s.sourceID, 100)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if len(checkpoints) == 0 {
		writeJSON(w, http.StatusOK, domain.TuningListResponse{
			Window: winParam,
			Items:  []domain.TuningCheckpointView{},
		})
		return
	}

	now := time.Now().UTC()
	earliest := now
	for _, cp := range checkpoints {
		bf := cp.AppliedAt.UTC().Add(-winDur)
		if bf.Before(earliest) {
			earliest = bf
		}
	}
	minAllowed := now.Add(-tuningMaxLookback)
	if earliest.Before(minAllowed) {
		earliest = minAllowed
	}

	buckets, err := s.store.ListOpportunityBuckets5m(ctx, s.sourceID, earliest, now.Add(5*time.Minute))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	views := make([]domain.TuningCheckpointView, 0, len(checkpoints))
	for _, cp := range checkpoints {
		impact := evaluateCheckpointFromStore(cp, buckets, winDur, now)
		views = append(views, cp.ToView(impact))
	}

	writeJSON(w, http.StatusOK, domain.TuningListResponse{
		Window: winParam,
		Items:  views,
	})
}

// handleCreateTuning serves POST /api/tuning, persisting a new operator tuning checkpoint
// and returning HTTP 201 with its initial TuningCheckpointView.
func (s *Server) handleCreateTuning(w http.ResponseWriter, r *http.Request, actor string) {
	ctx := r.Context()
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store unavailable"})
		return
	}

	var body struct {
		ScopeKind       string `json:"scope_kind"`
		OpportunityKind string `json:"opportunity_kind"`
		ModelRef        string `json:"model_ref"`
		ProviderRef     string `json:"provider_ref"`
		ProviderName    string `json:"provider_name"`
		KeyRef          string `json:"key_ref"`
		KeyName         string `json:"key_name"`
		TriggerCode     string `json:"trigger_code"`
		ActionLabel     string `json:"action_label"`
		Note            string `json:"note"`
		AppliedAt       string `json:"applied_at"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}

	actionLabel := strings.TrimSpace(body.ActionLabel)
	if actionLabel == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "action_label is required"})
		return
	}
	if len([]rune(actionLabel)) > 200 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "action_label too long (max 200 chars)"})
		return
	}
	note := strings.TrimSpace(body.Note)
	if len([]rune(note)) > 1000 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "note too long (max 1000 chars)"})
		return
	}

	modelRef := strings.TrimSpace(body.ModelRef)
	provRef := strings.TrimSpace(body.ProviderRef)
	provName := strings.TrimSpace(body.ProviderName)
	keyRef := strings.TrimSpace(body.KeyRef)
	keyName := strings.TrimSpace(body.KeyName)
	trigCode := strings.TrimSpace(body.TriggerCode)
	oppKind := strings.TrimSpace(body.OpportunityKind)
	if oppKind == "all" {
		oppKind = ""
	}
	if !isValidOpportunityKind(oppKind) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported opportunity_kind"})
		return
	}

	scopeKind := strings.TrimSpace(body.ScopeKind)
	if scopeKind == "" {
		switch {
		case keyRef != "":
			scopeKind = domain.TuningScopeKeyModel
		case provRef != "" && modelRef != "":
			scopeKind = domain.TuningScopeProviderModel
		case provRef != "":
			scopeKind = domain.TuningScopeProvider
		case modelRef != "":
			scopeKind = domain.TuningScopeModel
		default:
			scopeKind = domain.TuningScopeGlobal
		}
	}
	if !domain.IsValidTuningScopeKind(scopeKind) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported scope_kind (want key_model, provider_model, provider, model, or global)"})
		return
	}

	now := time.Now().UTC()
	appliedAt := now
	if rawApplied := strings.TrimSpace(body.AppliedAt); rawApplied != "" {
		parsed, err := time.Parse(time.RFC3339Nano, rawApplied)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid applied_at timestamp (want RFC3339)"})
			return
		}
		appliedAt = parsed.UTC()
		if appliedAt.Before(now.Add(-tuningMaxLookback)) || appliedAt.After(now.Add(tuningMaxFutureSkew)) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "applied_at out of allowed range"})
			return
		}
	}

	if provRef != "" || keyRef != "" {
		provName, keyName = s.resolveTuningEntityNames(ctx, provRef, provName, keyRef, keyName)
	}
	if strings.TrimSpace(actor) == "" {
		actor = "operator"
	}

	cp := domain.TuningCheckpoint{
		ID:              "tune_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12],
		SourceID:        s.sourceID,
		CreatedAt:       now,
		AppliedAt:       appliedAt,
		Actor:           actor,
		ScopeKind:       scopeKind,
		OpportunityKind: oppKind,
		ModelRef:        modelRef,
		ProviderRef:     provRef,
		ProviderName:    provName,
		KeyRef:          keyRef,
		KeyName:         keyName,
		TriggerCode:     trigCode,
		ActionLabel:     actionLabel,
		Note:            note,
	}

	if err := s.store.CreateTuningCheckpoint(ctx, cp); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r, actor, "tuning.create", cp.ID, actionLabel)

	const defaultWin = 24 * time.Hour
	beforeFrom := appliedAt.Add(-defaultWin)
	buckets, _ := s.store.ListOpportunityBuckets5m(ctx, s.sourceID, beforeFrom, now.Add(5*time.Minute))
	impact := evaluateCheckpointFromStore(cp, buckets, defaultWin, now)

	writeJSON(w, http.StatusCreated, cp.ToView(impact))
}

// handleDeleteTuning serves DELETE /api/tuning/{id}.
func (s *Server) handleDeleteTuning(w http.ResponseWriter, r *http.Request, actor string) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id is required"})
		return
	}
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store unavailable"})
		return
	}
	if err := s.store.DeleteTuningCheckpoint(r.Context(), id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r, actor, "tuning.delete", id, "deleted tuning checkpoint")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) resolveTuningEntityNames(ctx context.Context, provRef, provName, keyRef, keyName string) (string, string) {
	needProv := provRef != "" && (provName == "" || provName == provRef)
	needKey := keyRef != "" && (keyName == "" || keyName == keyRef)
	if !needProv && !needKey {
		return provName, keyName
	}
	supplySnap, err := s.store.LatestSupplySnapshot(ctx, s.sourceID)
	if err != nil || supplySnap == nil {
		return provName, keyName
	}
	if needProv {
		provName = resolveProviderName(provRef, supplySnap.ProviderNameMap())
	}
	if needKey {
		keyMeta := make(map[string]domain.SupplyKeyState, len(supplySnap.Keys))
		for _, k := range supplySnap.Keys {
			if k.KeyRef != "" {
				keyMeta[k.KeyRef] = k
			}
		}
		keyName = resolveKeyName(keyRef, keyMeta)
	}
	return provName, keyName
}

func evaluateCheckpointFromStore(cp domain.TuningCheckpoint, allBuckets []domain.OpportunityBucket, winDur time.Duration, now time.Time) domain.TuningImpactComparison {
	appliedAt := cp.AppliedAt.UTC()
	beforeFrom := appliedAt.Add(-winDur)
	afterTo := appliedAt.Add(winDur)
	if afterTo.After(now) {
		afterTo = now
	}

	beforeBuckets := make([]domain.OpportunityBucket, 0)
	afterBuckets := make([]domain.OpportunityBucket, 0)
	var minBeforeTS time.Time
	beforeSlots := make(map[int64]struct{})

	for _, b := range allBuckets {
		ts := b.BucketAt.UTC()
		if !ts.Before(beforeFrom) && ts.Before(appliedAt) {
			beforeBuckets = append(beforeBuckets, b)
			slot := ts.Truncate(5 * time.Minute)
			beforeSlots[slot.Unix()] = struct{}{}
			if minBeforeTS.IsZero() || slot.Before(minBeforeTS) {
				minBeforeTS = slot
			}
		} else if !ts.Before(appliedAt) && ts.Before(afterTo) {
			afterBuckets = append(afterBuckets, b)
		}
	}

	beforeHours := 0.0
	if len(beforeSlots) > 0 {
		spanHours := appliedAt.Sub(minBeforeTS).Hours()
		slotHours := float64(len(beforeSlots)) * 5.0 / 60.0
		if spanHours < slotHours {
			spanHours = slotHours
		}
		beforeHours = math.Min(winDur.Hours(), spanHours)
	}
	afterHours := math.Max(0, afterTo.Sub(appliedAt).Hours())

	return domain.EvaluateTuningImpact(cp, beforeBuckets, afterBuckets, beforeHours, afterHours)
}
