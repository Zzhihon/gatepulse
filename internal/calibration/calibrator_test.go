package calibration

import (
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
)

func TestCalibrationFiltersFalsePositivesAndOutliers(t *testing.T) {
	now := time.Now().UTC()
	mk := func(id, cycle string, daysAgo int, units string, verdict string) domain.CliffSample {
		return domain.CliffSample{
			ID: id, PoolID: "pool-glm", ProfileVersion: 1, EpisodeID: "ep-" + id,
			CliffStartedAt: now.AddDate(0, 0, -daysAgo),
			ConsumedAmount: domain.Units(units),
			CoverageRatio:  0.99, UnknownCostRatio: 0.01,
			SettledReviewed: true, Verdict: verdict, CycleKey: cycle,
		}
	}
	samples := []domain.CliffSample{
		mk("s1", "c1", 1, "1000000000000", "confirmed_quota"),
		mk("s2", "c2", 2, "1020000000000", "confirmed_quota"),
		mk("s3", "c3", 3, "980000000000", "confirmed_quota"),
		mk("s4", "c4", 5, "1010000000000", "confirmed_quota"),
		mk("s5", "c5", 7, "995000000000", "confirmed_quota"),
		// False positive and upstream outage MUST get zero weight
		mk("fp1", "c6", 1, "200000000000", "false_positive"),
		mk("up1", "c7", 1, "300000000000", "upstream_outage"),
		// Extreme outlier even if confirmed MUST be excluded by MAD
		mk("out1", "c8", 4, "9000000000000", "confirmed_quota"),
	}

	b := ComputeBaseline("pool-glm", 1, "supplier_cost", samples, nil, now)
	if b.Confidence != domain.BaselineMedium {
		t.Fatalf("expected medium confidence with 5 valid samples, got %s (count=%d)", b.Confidence, b.SampleCount)
	}
	if b.SampleCount != 5 {
		t.Fatalf("expected 5 kept samples, got %d (excluded=%+v)", b.SampleCount, b.ExcludedReasons)
	}
	if b.ExcludedReasons["fp1"] != "verdict_not_confirmed_quota" {
		t.Fatalf("expected false_positive excluded, got %+v", b.ExcludedReasons)
	}
	if b.ExcludedReasons["out1"] != "mad_outlier" {
		t.Fatalf("expected outlier excluded by MAD, got %+v", b.ExcludedReasons)
	}
	// Ceiling should be ~100 credits (1e12 units)
	ratio := domain.RatioUnits(b.Ceiling, domain.Units("1000000000000"))
	if ratio < 0.98 || ratio > 1.03 {
		t.Fatalf("expected ceiling near 1e12, got %s (ratio=%.3f)", b.Ceiling, ratio)
	}
}

func TestCalibrationQuarantinesSuddenShiftUntil3Cycles(t *testing.T) {
	now := time.Now().UTC()
	prev := &domain.QuotaBaseline{
		PoolID: "pool-glm", ProfileVersion: 1, Version: 2,
		Ceiling: domain.Units("1000000000000"), Confidence: domain.BaselineMedium, SampleCount: 5,
	}
	// Only 1 new high sample (+60%) shouldn't immediately override trusted ceiling
	samples := []domain.CliffSample{
		{ID: "n1", PoolID: "pool-glm", ProfileVersion: 1, EpisodeID: "e1", CliffStartedAt: now.Add(-2 * time.Hour), ConsumedAmount: domain.Units("1600000000000"), CoverageRatio: 1, SettledReviewed: true, Verdict: "confirmed_quota", CycleKey: "d1"},
		{ID: "n2", PoolID: "pool-glm", ProfileVersion: 1, EpisodeID: "e2", CliffStartedAt: now.Add(-26 * time.Hour), ConsumedAmount: domain.Units("1620000000000"), CoverageRatio: 1, SettledReviewed: true, Verdict: "confirmed_quota", CycleKey: "d2"},
		{ID: "o1", PoolID: "pool-glm", ProfileVersion: 1, EpisodeID: "e3", CliffStartedAt: now.AddDate(0, 0, -10), ConsumedAmount: domain.Units("1000000000000"), CoverageRatio: 1, SettledReviewed: true, Verdict: "confirmed_quota", CycleKey: "d3"},
	}
	b := ComputeBaseline("pool-glm", 1, "supplier_cost", samples, prev, now)
	if !b.Quarantined {
		t.Fatalf("expected >20%% jump with <3 supporting cycles to be quarantined: %+v", b)
	}
	if b.Ceiling != prev.Ceiling {
		t.Fatalf("expected quarantined baseline to preserve previous ceiling %s, got %s", prev.Ceiling, b.Ceiling)
	}
}
