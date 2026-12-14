package projection

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
)

func TestSingleUserLoopNeverTurnsPublicStatusRed(t *testing.T) {
	cfg := config.Default().PublicStatus
	snapPath := filepath.Join(t.TempDir(), "public-status.json")
	b := NewBuilder(cfg, snapPath)
	now := time.Now().UTC()
	cat := []domain.PublicModelCatalogEntry{{Slug: "gpt-5-2", Name: "GPT-5.2", ModelRef: "gpt-5.2", Enabled: true}}

	// Establish operational baseline
	_, _ = b.BuildAndPublish(BuildInput{
		Now: now, LastPollOKAt: now, Catalog: cat,
		ReqModel5m: map[string]domain.TrafficBucket{
			"gpt-5.2": {Eligible: 100, Succeeded: 99, Failed: 1, AffectedUsers: 1},
		},
	})

	// Massive failure rate (90%), but single user (U=1, D=1.0) for 5 consecutive minutes -> MUST remain operational!
	for i := 1; i <= 5; i++ {
		snap, err := b.BuildAndPublish(BuildInput{
			Now: now.Add(time.Duration(i) * time.Minute), LastPollOKAt: now.Add(time.Duration(i) * time.Minute), Catalog: cat,
			ReqModel5m: map[string]domain.TrafficBucket{
				"gpt-5.2": {Eligible: 100, Succeeded: 10, Failed: 90, AffectedUsers: 1, LargestUserFailures: 90},
			},
		})
		if err != nil {
			t.Fatalf("BuildAndPublish: %v", err)
		}
		if snap.Models[0].State != domain.PublicOperational {
			t.Fatalf("single user storm turned /status into %s on tick %d", snap.Models[0].State, i)
		}
	}
	// Cold start during an active single-user loop (45/48 failures from U01, remaining 42/45 healthy)
	// MUST resolve cleanly to operational rather than stalling in unknown.
	coldBuilder := NewBuilder(cfg, "")
	coldSnap, _ := coldBuilder.BuildAndPublish(BuildInput{
		Now: now, LastPollOKAt: now, Catalog: cat,
		ReqModel5m: map[string]domain.TrafficBucket{
			"gpt-5.2": {Eligible: 180, Succeeded: 133, Failed: 47, AffectedUsers: 1, LargestUserFailures: 45},
		},
	})
	if coldSnap.Models[0].State != domain.PublicOperational {
		t.Fatalf("expected cold-start single-user loop to resolve to operational, got %s", coldSnap.Models[0].State)
	}
}

func TestMultiUserOutageTransitionsWithHysteresisAndOverridePriority(t *testing.T) {
	cfg := config.Default().PublicStatus
	b := NewBuilder(cfg, "")
	now := time.Now().UTC()
	cat := []domain.PublicModelCatalogEntry{{Slug: "glm-5", Name: "GLM-5", ModelRef: "glm-5", Enabled: true}}

	// Tick 1: 1st outage minute -> not yet outage (requires 2 consecutive)
	s1, _ := b.BuildAndPublish(BuildInput{
		Now: now, LastPollOKAt: now, Catalog: cat,
		ReqModel5m: map[string]domain.TrafficBucket{
			"glm-5": {Eligible: 80, Succeeded: 10, Failed: 70, AffectedUsers: 12, LargestUserFailures: 8},
		},
	})
	if s1.Models[0].State == domain.PublicOutage {
		t.Fatalf("should require 2 consecutive minutes before turning outage")
	}

	// Tick 2: 2nd consecutive minute -> outage!
	s2, _ := b.BuildAndPublish(BuildInput{
		Now: now.Add(time.Minute), LastPollOKAt: now.Add(time.Minute), Catalog: cat,
		ReqModel5m: map[string]domain.TrafficBucket{
			"glm-5": {Eligible: 80, Succeeded: 10, Failed: 70, AffectedUsers: 12, LargestUserFailures: 8},
		},
	})
	if s2.Models[0].State != domain.PublicOutage {
		t.Fatalf("expected outage on 2nd consecutive minute, got %s", s2.Models[0].State)
	}

	// Active maintenance banner overrides automatic state
	s3, _ := b.BuildAndPublish(BuildInput{
		Now: now.Add(2 * time.Minute), LastPollOKAt: now.Add(2 * time.Minute), Catalog: cat,
		ReqModel5m: map[string]domain.TrafficBucket{
			"glm-5": {Eligible: 80, Succeeded: 10, Failed: 70, AffectedUsers: 12, LargestUserFailures: 8},
		},
		Banners: []domain.PublicBanner{
			{ID: "bn1", Title: "维护中", Kind: "maintenance", StartsAt: now, EndsAt: now.Add(time.Hour)},
		},
	})
	if s3.Models[0].State != domain.PublicMaintenance {
		t.Fatalf("maintenance banner must override outage, got %s", s3.Models[0].State)
	}
}
