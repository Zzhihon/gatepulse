package projection

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
)

type modelGuardState struct {
	state            domain.PublicState
	since            time.Time
	consecDegraded   int
	consecOutage     int
	consecRecoverDeg int
	consecRecoverOp  int
	lastGoodTraffic  time.Time
}

// Builder computes the strictly sanitized PublicSnapshot with anti-flap hysteresis
// and atomic filesystem publishing so --role=public never touches private storage.
type Builder struct {
	cfg       config.PublicStatusConfig
	mu        sync.Mutex
	guards    map[string]*modelGuardState
	snapPath  string
	lastSnap  *domain.PublicSnapshot
}

func NewBuilder(cfg config.PublicStatusConfig, snapshotPath string) *Builder {
	return &Builder{
		cfg:      cfg,
		guards:   make(map[string]*modelGuardState),
		snapPath: snapshotPath,
	}
}

// BuildInput contains strictly client-UX (request_model) data plus operator catalog/overrides/banners.
// Provider details, balances, raw errors, and user identities are NEVER accepted here.
type BuildInput struct {
	Now           time.Time
	LastPollOKAt  time.Time
	Catalog       []domain.PublicModelCatalogEntry
	ReqModel5m    map[string]domain.TrafficBucket // model_ref -> latest 5m client-UX aggregate
	HistoryBySlug map[string][]domain.TimeCell    // slug -> sanitized 24h cells
	Overrides     []domain.StatusOverride
	Banners       []domain.PublicBanner
}

// BuildAndPublish computes a fresh PublicSnapshot, updates in-memory state, and atomically writes snapshotPath.
func (b *Builder) BuildAndPublish(in BuildInput) (domain.PublicSnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := in.Now.UTC()
	staleSecs := now.Sub(in.LastPollOKAt).Seconds()
	freezeAuto := !in.LastPollOKAt.IsZero() && staleSecs > 180
	forceUnknown := in.LastPollOKAt.IsZero() || staleSecs > 600

	overrideBySlug := make(map[string]domain.StatusOverride)
	for _, ov := range in.Overrides {
		if !now.Before(ov.StartsAt) && now.Before(ov.EndsAt) {
			overrideBySlug[ov.ModelSlug] = ov
		}
	}

	var activeBanners []domain.PublicBanner
	hasGlobalMaintenance := false
	for _, bn := range in.Banners {
		if !now.Before(bn.StartsAt) && now.Before(bn.EndsAt) {
			activeBanners = append(activeBanners, bn)
			if bn.Kind == "maintenance" {
				hasGlobalMaintenance = true
			}
		}
	}

	models := make([]domain.PublicModel, 0, len(in.Catalog))
	overall := domain.PublicOperational

	for _, cat := range in.Catalog {
		if !cat.Enabled {
			continue
		}
		st := b.evaluateModel(now, cat, in.ReqModel5m[cat.ModelRef], overrideBySlug[cat.Slug], hasGlobalMaintenance, freezeAuto, forceUnknown)
		hist := in.HistoryBySlug[cat.Slug]
		if len(hist) == 0 {
			hist = defaultHistoryCells(now, st.state)
		}
		models = append(models, domain.PublicModel{
			Slug:      cat.Slug,
			Name:      cat.Name,
			Group:     cat.Group,
			State:     st.state,
			Since:     st.since,
			UpdatedAt: now,
			History:   hist,
		})
		overall = worsePublicState(overall, st.state)
	}
	if len(models) == 0 {
		overall = domain.PublicUnknown
	}

	snap := domain.PublicSnapshot{
		Version:      1,
		SiteTitle:    b.cfg.SiteTitle,
		SiteSubtitle: b.cfg.SiteSubtitle,
		GeneratedAt:  now,
		ValidUntil:   now.Add(5 * time.Minute),
		Overall:      overall,
		Models:       models,
		Banners:      activeBanners,
	}
	// Deterministic revision hash over content (excluding GeneratedAt/ValidUntil/Revision)
	revBody, _ := json.Marshal(struct {
		Overall domain.PublicState    `json:"o"`
		Models  []domain.PublicModel  `json:"m"`
		Banners []domain.PublicBanner `json:"b"`
	}{Overall: snap.Overall, Models: snap.Models, Banners: snap.Banners})
	h := sha256.Sum256(revBody)
	snap.Revision = "sha256-" + hex.EncodeToString(h[:12])
	b.lastSnap = &snap

	if b.snapPath != "" {
		if err := WriteSnapshotAtomic(b.snapPath, snap); err != nil {
			return snap, err
		}
	}
	return snap, nil
}

func (b *Builder) evaluateModel(
	now time.Time,
	cat domain.PublicModelCatalogEntry,
	bucket domain.TrafficBucket,
	override domain.StatusOverride,
	globalMaintenance, freezeAuto, forceUnknown bool,
) *modelGuardState {
	g := b.guards[cat.Slug]
	if g == nil {
		g = &modelGuardState{state: domain.PublicUnknown, since: now}
		b.guards[cat.Slug] = g
	}

	// Priority 1: Active maintenance override/banner
	if globalMaintenance {
		return &modelGuardState{state: domain.PublicMaintenance, since: now}
	}
	if override.ID != "" {
		return &modelGuardState{state: override.State, since: override.StartsAt}
	}
	if b.cfg.PublishMode == "manual_only" {
		if g.state == domain.PublicUnknown {
			g.state = domain.PublicOperational
		}
		return g
	}
	if forceUnknown {
		g.state = domain.PublicUnknown
		g.since = now
		return g
	}
	if freezeAuto {
		return g
	}

	// Low traffic guard: <20 eligible requests -> keep trusted state max 15m, then unknown
	if bucket.Eligible < 20 {
		if !g.lastGoodTraffic.IsZero() && now.Sub(g.lastGoodTraffic) <= 15*time.Minute {
			return g
		}
		g.state = domain.PublicUnknown
		return g
	}
	g.lastGoodTraffic = now

	p := bucket.FailureRatio()
	U := bucket.AffectedUsers
	D := bucket.DominantUserShare()
	F := bucket.Failed
	N := bucket.Eligible

	// Effective failure ratio for operational cold-start/recovery checks when failures are concentrated in 1 user.
	pEff := p
	if (U == 1 || D >= 0.80) && bucket.LargestUserFailures > 0 && N-bucket.LargestUserFailures >= 20 {
		otherFail := F - bucket.LargestUserFailures
		if otherFail < 0 {
			otherFail = 0
		}
		pEff = float64(otherFail) / float64(N-bucket.LargestUserFailures)
	}

	// Hard anti-single-user invariant: single-user errors NEVER turn /status red or degraded!
	isMultiUserOutage := N >= 40 && F >= 20 && U >= 5 && p >= b.cfg.OutageMinErrorRatio && D <= 0.50
	isMultiUserDegraded := N >= 30 && F >= 6 && U >= int64(b.cfg.DegradeMinUsers) && p >= b.cfg.DegradeMinErrorRatio && D <= 0.60

	if isMultiUserOutage {
		g.consecOutage++
		g.consecDegraded++
		g.consecRecoverDeg = 0
		g.consecRecoverOp = 0
	} else if isMultiUserDegraded {
		g.consecOutage = 0
		g.consecDegraded++
		g.consecRecoverOp = 0
		if pEff < 0.30 {
			g.consecRecoverDeg++
		} else {
			g.consecRecoverDeg = 0
		}
	} else {
		g.consecOutage = 0
		g.consecDegraded = 0
		if pEff < 0.30 {
			g.consecRecoverDeg++
		} else {
			g.consecRecoverDeg = 0
		}
		if pEff < 0.05 {
			g.consecRecoverOp++
		} else {
			g.consecRecoverOp = 0
		}
	}

	minHold := b.cfg.DegradeHoldConsec
	if minHold < 1 {
		minHold = 2
	}
	recHold := b.cfg.RecoverHoldConsec
	if recHold < 1 {
		recHold = 5
	}

	prev := g.state
	switch g.state {
	case domain.PublicUnknown:
		if g.consecOutage >= minHold {
			g.state = domain.PublicOutage
		} else if g.consecDegraded >= minHold {
			g.state = domain.PublicDegraded
		} else if pEff < 0.05 {
			g.state = domain.PublicOperational
		}
	case domain.PublicOperational:
		if g.consecOutage >= minHold {
			g.state = domain.PublicOutage
		} else if g.consecDegraded >= minHold {
			g.state = domain.PublicDegraded
		}
	case domain.PublicDegraded:
		if g.consecOutage >= minHold {
			g.state = domain.PublicOutage
		} else if g.consecRecoverOp >= recHold && now.Sub(g.since) >= 5*time.Minute {
			g.state = domain.PublicOperational
		}
	case domain.PublicOutage:
		if g.consecRecoverOp >= recHold && now.Sub(g.since) >= 5*time.Minute {
			g.state = domain.PublicOperational
		} else if g.consecRecoverDeg >= 3 && now.Sub(g.since) >= 5*time.Minute {
			g.state = domain.PublicDegraded
		}
	}
	if g.state != prev {
		g.since = now
	}
	return g
}

func worsePublicState(a, b domain.PublicState) domain.PublicState {
	rank := func(s domain.PublicState) int {
		switch s {
		case domain.PublicOutage:
			return 4
		case domain.PublicDegraded:
			return 3
		case domain.PublicMaintenance:
			return 2
		case domain.PublicUnknown:
			return 1
		default:
			return 0
		}
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

func defaultHistoryCells(now time.Time, current domain.PublicState) []domain.TimeCell {
	cells := make([]domain.TimeCell, 24)
	for i := 0; i < 24; i++ {
		t := now.Add(-time.Duration(23-i) * time.Hour)
		st := domain.PublicOperational
		if i == 23 {
			st = current
		}
		cells[i] = domain.TimeCell{
			Label: t.Format("15:00"),
			State: st,
		}
	}
	return cells
}

// WriteSnapshotAtomic writes a PublicSnapshot via temp-file + fsync + atomic rename.
func WriteSnapshotAtomic(path string, snap domain.PublicSnapshot) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir public snapshot dir: %w", err)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
