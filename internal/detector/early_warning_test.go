package detector

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
)

func TestModelFamilyNormalization(t *testing.T) {
	cases := map[string]string{
		"gpt-5.4":                   "GPT",
		"GPT-5.2":                   "GPT",
		"gpt4o-mini":                "GPT",
		"openai/o3-mini":            "GPT",
		"o1-preview":                "GPT",
		"o4-mini":                   "GPT",
		"chatgpt-4o-latest":         "GPT",
		"gpt-5.3-codex":             "GPT",
		"codex-mini-latest":         "GPT",
		"claude-sonnet-4-6":         "Claude",
		"claude-opus-4-1":           "Claude",
		"gemini-2.5-pro":            "Gemini",
		"gemma-3-27b":               "Gemini",
		"deepseek-v4.1-flash-1017":  "DeepSeek",
		"kimi-k2":                   "Kimi",
		"moonshot-v1-8k":            "Kimi",
		"glm-5":                     "GLM",
		"chatglm-4":                 "GLM",
		"minimax-m2":                "MiniMax",
		"abab6.5s-chat":             "MiniMax",
		"qwen3-coder":               "Qwen",
		"qwq-32b":                   "Qwen",
		"llama-3.3-70b":             "",
		"unknown":                   "",
		"":                          "",
	}
	for model, want := range cases {
		if got := domain.ModelFamily(model); got != want {
			t.Errorf("ModelFamily(%q) = %q, want %q", model, got, want)
		}
	}
}

// TestGPTMeltdown20261215Replay verifies all 5 detection fixes uncovered during the
// 2026-12-15 17:36-18:06 GPT meltdown:
// 1. 1-2 active users hitting 聪明 TIMEOUT + routex 403 are NOT misclassified as single_user_loop.
// 2. P95 TTFT jumping from ~10s baseline to 35s with only 8% failure rate fires CauseLatencyDegradation + CauseFamilyPrecursor (Yellow).
// 3. error_code=20002 (exhausted=18) fires CausePoolExhausted + CauseFamilyOutage (Red, escalating the same family episode).
// 4. Unassigned gateway 503/restarting rejections also trigger CausePoolExhausted.
// 5. Stale 28h zombies auto-retire with quiet_retired after 15m of silence (while still-suppressed confirmed keys stay active),
//    and family phenomena recover cleanly on traffic-verified healing.
func TestGPTMeltdown20261215Replay(t *testing.T) {
	baseTS := time.Date(2026, 12, 15, 17, 36, 0, 0, time.UTC)
	histBase10s := []int64{0, 0, 0, 0, 0, 20, 80, 0, 0, 0} // P95 = 9688ms (~10s)
	histSpike35s := []int64{0, 0, 0, 0, 0, 0, 20, 74, 6, 0} // P95 = 35000ms (35s, 3.6x slope)

	supply := &domain.SupplySnapshot{
		SourceID:    "cchp-prod",
		CollectedAt: baseTS,
		Providers: []domain.SupplyProvider{
			{ProviderRef: "prov-cm", ProviderName: "聪明API", ProviderEnabled: true},
			{ProviderRef: "prov-routex", ProviderName: "routex", ProviderEnabled: true},
			{ProviderRef: "prov-backup", ProviderName: "备用官方", ProviderEnabled: true},
		},
		Keys: []domain.SupplyKeyState{
			{ProviderRef: "prov-cm", ProviderName: "聪明API", ProviderEnabled: true, KeyRef: "k-cm-1", KeyName: "聪明-gpt-01", Status: "active"},
			{ProviderRef: "prov-routex", ProviderName: "routex", ProviderEnabled: true, KeyRef: "k-rx-1", KeyName: "routex-gpt-01", Status: "active"},
			{ProviderRef: "prov-backup", ProviderName: "备用官方", ProviderEnabled: true, KeyRef: "k-bk-1", KeyName: "backup-gpt-01", Status: "active"},
		},
	}

	// Build 25m healthy baseline [17:06, 17:31) with P95 TTFT ~10s and ~2% error rate
	var baseReq, baseAtt []domain.TrafficBucket
	for m := 30; m >= 6; m-- {
		ts := baseTS.Add(-time.Duration(m) * time.Minute)
		baseReq = append(baseReq, domain.TrafficBucket{
			SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "all",
			Eligible: 20, Succeeded: 20, Failed: 0,
			TTFTHistogram: histBase10s, LatencyHistogram: histBase10s,
		})
		baseAtt = append(baseAtt,
			domain.TrafficBucket{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-cm",
				Eligible: 10, Succeeded: 10, Failed: 0,
				TTFTHistogram: histBase10s, LatencyHistogram: histBase10s,
			},
			domain.TrafficBucket{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-routex",
				Eligible: 10, Succeeded: 10, Failed: 0,
				TTFTHistogram: histBase10s, LatencyHistogram: histBase10s,
			},
		)
	}

	// --- Step 1 (17:36): Early Yellow Precursor — P95 TTFT jumps 10s -> 35s with only 8% failure rate! ---
	reqYellow := append([]domain.TrafficBucket(nil), baseReq...)
	attYellow := append([]domain.TrafficBucket(nil), baseAtt...)
	reqYellow = append(reqYellow, domain.TrafficBucket{
		SourceID: "cchp-prod", BucketAt: baseTS.Add(-1 * time.Minute), Grain: domain.GrainRequestModel,
		OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "all",
		Eligible: 50, Succeeded: 46, Failed: 4, // 8% failure rate (< 15% old hard gate!)
		AffectedUsers: 2, AffectedOrgs: 1, TimedOut: 4,
		TTFTHistogram: histSpike35s, LatencyHistogram: histSpike35s,
	})
	attYellow = append(attYellow,
		domain.TrafficBucket{
			SourceID: "cchp-prod", BucketAt: baseTS.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-cm",
			Eligible: 25, Succeeded: 23, Failed: 2, // 8% failure rate, 35s P95 TTFT
			AffectedUsers: 2, AffectedOrgs: 1, TimedOut: 2,
			TTFTHistogram: histSpike35s, LatencyHistogram: histSpike35s,
		},
		domain.TrafficBucket{
			SourceID: "cchp-prod", BucketAt: baseTS.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-routex",
			Eligible: 25, Succeeded: 23, Failed: 2,
			AffectedUsers: 1, AffectedOrgs: 1,
			TTFTHistogram: histBase10s, LatencyHistogram: histBase10s,
		},
	)

	// Also seed a stale 28h zombie + a genuinely suppressed confirmed key to test Pass 5 zombie auto-retirement!
	zombieFP := domain.PhenomenonFingerprint("cchp-prod", "provider", "prov-dead", "glm-5", "upstream_availability")
	zombie := domain.Phenomenon{
		ID: "ph_zombie_28h", Fingerprint: zombieFP, EpisodeID: "ep_zombie_28h", SourceID: "cchp-prod",
		EntityKind: "provider", EntityRef: "prov-dead", EntityDisplay: "glm-5 @ dead-prov",
		ModelRef: "glm-5", ProviderRef: "prov-dead",
		Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseProviderOutage, Confidence: domain.ConfidenceSuspected,
		FailedRequests: 12, FailureRatio: 0.50,
		OpenedAt: baseTS.Add(-28 * time.Hour), UpdatedAt: baseTS.Add(-28 * time.Hour),
	}
	suppressedFP := domain.PhenomenonFingerprint("cchp-prod", "provider", "prov-paused", "claude-sonnet-4-6", "quota_supply")
	pausedAt := baseTS.Add(-2 * time.Hour)
	supply.Keys = append(supply.Keys, domain.SupplyKeyState{
		ProviderRef: "prov-paused", ProviderName: "PausedProv", ProviderEnabled: true,
		KeyRef: "k-paused", KeyName: "paused-01", Status: "active",
		UpstreamBalancePausedAt: &pausedAt, ActiveSuppressionReason: "balance_exhausted",
	})
	suppressedActive := domain.Phenomenon{
		ID: "ph_suppressed_keep", Fingerprint: suppressedFP, EpisodeID: "ep_suppressed_keep", SourceID: "cchp-prod",
		EntityKind: "provider", EntityRef: "prov-paused", EntityDisplay: "claude-sonnet-4-6 @ PausedProv",
		ModelRef: "claude-sonnet-4-6", ProviderRef: "prov-paused",
		Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseBalancePaused, Confidence: domain.ConfidenceConfirmed,
		ConfirmedFact: true,
		OpenedAt:      baseTS.Add(-2 * time.Hour), UpdatedAt: baseTS.Add(-2 * time.Hour),
	}

	outYellow := Evaluate(EvalInput{
		Now:           baseTS,
		SourceID:      "cchp-prod",
		ReqModel1m:    reqYellow,
		AttemptProv1m: attYellow,
		Supply:        supply,
		ExistingActive: map[string]domain.Phenomenon{
			zombieFP:     zombie,
			suppressedFP: suppressedActive,
		},
	})

	var foundLatPrecursor, foundFamPrecursor, foundZombieRetired bool
	var famPhenom domain.Phenomenon
	for _, p := range outYellow.Phenomena {
		switch {
		case p.EntityKind == "provider" && p.ProviderRef == "prov-cm":
			if p.Cause != domain.CauseLatencyDegradation {
				t.Fatalf("expected CauseLatencyDegradation on prov-cm at 8%% fail / 35s TTFT, got %s", p.Cause)
			}
			if p.SingleUserLoop {
				t.Fatalf("latency precursor must not be marked SingleUserLoop")
			}
			if p.P95TTFTMs < 25000 {
				t.Fatalf("expected P95TTFTMs >= 25000, got %d", p.P95TTFTMs)
			}
			foundLatPrecursor = true
		case p.EntityKind == "family" && p.EntityRef == "GPT":
			if p.Cause != domain.CauseFamilyPrecursor || !p.IsPrecursor || p.Lifecycle != domain.LifecycleEmerging {
				t.Fatalf("expected Yellow CauseFamilyPrecursor (emerging, is_precursor=true) for GPT, got %+v", p)
			}
			if p.Family != "GPT" || p.ModelRef != "" {
				t.Fatalf("unexpected family fields: family=%q model=%q", p.Family, p.ModelRef)
			}
			if strings.Contains(p.PublicDraft, "聪明") || strings.Contains(p.PublicDraft, "routex") {
				t.Fatalf("PublicDraft leaked internal provider name: %q", p.PublicDraft)
			}
			foundFamPrecursor = true
			famPhenom = p
		case p.ID == "ph_zombie_28h":
			if p.Lifecycle != domain.LifecycleResolved || p.ResolutionKind != "quiet_retired" || p.ResolvedAt == nil {
				t.Fatalf("expected 28h zombie auto-retired with quiet_retired, got %+v", p)
			}
			foundZombieRetired = true
		case p.ID == "ph_suppressed_keep":
			if p.Lifecycle == domain.LifecycleResolved {
				t.Fatalf("genuinely suppressed confirmed supply phenomenon must remain active, got %+v", p)
			}
		}
	}
	if !foundLatPrecursor || !foundFamPrecursor || !foundZombieRetired {
		t.Fatalf("missing yellow/zombie outcomes: lat=%v fam=%v zombie=%v", foundLatPrecursor, foundFamPrecursor, foundZombieRetired)
	}
	if len(outYellow.FamilyHealth) == 0 || outYellow.FamilyHealth[0].Family != "GPT" || outYellow.FamilyHealth[0].Status != "precursor" || outYellow.FamilyHealth[0].TTFTSlopeRatio < 2.2 {
		t.Fatalf("unexpected FamilyHealth at 17:36: %+v", outYellow.FamilyHealth)
	}

	// Verify quiet_retired event summary marker
	var foundQRetEvent bool
	for _, ev := range outYellow.Events {
		if ev.PhenomenonID == "ph_zombie_28h" && ev.Kind == "resolved" && strings.Contains(ev.Summary, "[quiet_retired]") {
			foundQRetEvent = true
		}
	}
	if !foundQRetEvent {
		t.Fatalf("expected [quiet_retired] resolved event for ph_zombie_28h, got %+v", outYellow.Events)
	}

	// --- Step 2 (17:38): 1-2 active users hitting 聪明 TIMEOUT + routex 403 must NOT become single_user_loop ---
	t1738 := baseTS.Add(2 * time.Minute)
	req1738 := append([]domain.TrafficBucket(nil), baseReq...)
	req1738 = append(req1738, domain.TrafficBucket{
		SourceID: "cchp-prod", BucketAt: t1738.Add(-1 * time.Minute), Grain: domain.GrainRequestModel,
		OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "all",
		Eligible: 30, Succeeded: 10, Failed: 20,
		AffectedUsers: 1, AffectedOrgs: 1, LargestUserFailures: 20,
		TimedOut: 12, AuthFailed: 8,
		TTFTHistogram: histSpike35s, LatencyHistogram: histSpike35s,
	})
	att1738 := append([]domain.TrafficBucket(nil), baseAtt...)
	att1738 = append(att1738,
		domain.TrafficBucket{
			SourceID: "cchp-prod", BucketAt: t1738.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-cm",
			Eligible: 16, Succeeded: 4, Failed: 12,
			AffectedUsers: 1, AffectedOrgs: 1, TimedOut: 12,
			TTFTHistogram: histSpike35s, LatencyHistogram: histSpike35s,
		},
		domain.TrafficBucket{
			SourceID: "cchp-prod", BucketAt: t1738.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-routex",
			Eligible: 14, Succeeded: 6, Failed: 8,
			AffectedUsers: 2, AffectedOrgs: 1, AuthFailed: 8,
		},
		domain.TrafficBucket{
			SourceID: "cchp-prod", BucketAt: t1738.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-backup",
			Eligible: 25, Succeeded: 25, Failed: 0,
		},
	)
	out1738 := Evaluate(EvalInput{
		Now:           t1738,
		SourceID:      "cchp-prod",
		ReqModel1m:    req1738,
		AttemptProv1m: att1738,
		Supply:        supply,
	})
	for _, p := range out1738.Phenomena {
		if p.SingleUserLoop || p.Cause == domain.CauseSingleUserLoop {
			t.Fatalf("1-2 users hitting 聪明 TIMEOUT + routex 403 MUST NOT be misclassified as single_user_loop: %+v", p)
		}
	}

	// Verify 2nd consecutive abnormal tick escalates supply-dominated 1-user provider fault to LifecycleDegraded
	active1738 := make(map[string]domain.Phenomenon)
	for _, p := range out1738.Phenomena {
		active1738[p.Fingerprint] = p
	}
	out1739 := Evaluate(EvalInput{
		Now:            t1738.Add(time.Minute),
		SourceID:       "cchp-prod",
		ReqModel1m:     req1738,
		AttemptProv1m:  att1738,
		Supply:         supply,
		ExistingActive: active1738,
	})
	var cmDegraded bool
	for _, p := range out1739.Phenomena {
		if p.ProviderRef == "prov-cm" && p.Lifecycle == domain.LifecycleDegraded && !p.SingleUserLoop {
			cmDegraded = true
		}
	}
	if !cmDegraded {
		t.Fatalf("expected prov-cm supply-dominated fault (F=12, p=75%%, consec=2, U=1) to escalate to LifecycleDegraded")
	}

	// --- Step 3 (17:40): error_code=20002 (exhausted=18) -> CausePoolExhausted + CauseFamilyOutage (Red!) ---
	t1740 := baseTS.Add(4 * time.Minute)
	reqRed := append([]domain.TrafficBucket(nil), baseReq...)
	reqRed = append(reqRed, domain.TrafficBucket{
		SourceID: "cchp-prod", BucketAt: t1740.Add(-1 * time.Minute), Grain: domain.GrainRequestModel,
		OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "all",
		Eligible: 30, Succeeded: 8, Failed: 22, Exhausted: 18,
		AffectedUsers: 4, AffectedOrgs: 2, TimedOut: 12, AuthFailed: 10,
		TTFTHistogram: histSpike35s, LatencyHistogram: histSpike35s,
	})
	attRed := append([]domain.TrafficBucket(nil), baseAtt...)
	attRed = append(attRed,
		domain.TrafficBucket{
			SourceID: "cchp-prod", BucketAt: t1740.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-cm",
			Eligible: 16, Succeeded: 2, Failed: 14, AffectedUsers: 3, TimedOut: 14,
		},
		domain.TrafficBucket{
			SourceID: "cchp-prod", BucketAt: t1740.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-routex",
			Eligible: 14, Succeeded: 2, Failed: 12, AffectedUsers: 3, AuthFailed: 12,
		},
		domain.TrafficBucket{
			SourceID: "cchp-prod", BucketAt: t1740.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-backup",
			Eligible: 10, Succeeded: 9, Failed: 1, AffectedUsers: 1,
		},
	)

	outRed := Evaluate(EvalInput{
		Now:           t1740,
		SourceID:      "cchp-prod",
		ReqModel1m:    reqRed,
		AttemptProv1m: attRed,
		Supply:        supply,
		ExistingActive: map[string]domain.Phenomenon{
			famPhenom.Fingerprint: famPhenom,
		},
	})

	var foundPoolExh, foundFamOutage bool
	var escalatedFam domain.Phenomenon
	for _, p := range outRed.Phenomena {
		switch {
		case p.EntityKind == "model" && p.ModelRef == "gpt-5.4" && p.Cause == domain.CausePoolExhausted:
			if p.Confidence != domain.ConfidenceConfirmed || p.CauseScore != 95 || p.Lifecycle != domain.LifecycleDegraded {
				t.Fatalf("unexpected CausePoolExhausted phenomenon: %+v", p)
			}
			if strings.Contains(p.PublicDraft, "聪明") || strings.Contains(p.PublicDraft, "routex") {
				t.Fatalf("CausePoolExhausted PublicDraft leaked provider name: %q", p.PublicDraft)
			}
			foundPoolExh = true
		case p.EntityKind == "family" && p.EntityRef == "GPT":
			if p.Cause != domain.CauseFamilyOutage || p.Lifecycle != domain.LifecycleDegraded || p.IsPrecursor || p.CauseScore != 90 {
				t.Fatalf("expected Red CauseFamilyOutage escalated in place, got %+v", p)
			}
			if p.ID != famPhenom.ID || p.EpisodeID != famPhenom.EpisodeID {
				t.Fatalf("family escalation must preserve ID & EpisodeID: got %s/%s want %s/%s", p.ID, p.EpisodeID, famPhenom.ID, famPhenom.EpisodeID)
			}
			if strings.Contains(p.PublicDraft, "聪明") || strings.Contains(p.PublicDraft, "routex") || strings.Contains(p.PublicDraft, "4 人") {
				t.Fatalf("CauseFamilyOutage PublicDraft leaked sensitive detail: %q", p.PublicDraft)
			}
			foundFamOutage = true
			escalatedFam = p
		}
	}
	if !foundPoolExh || !foundFamOutage {
		t.Fatalf("missing red outcomes: pool_exhausted=%v family_outage=%v", foundPoolExh, foundFamOutage)
	}

	// --- Step 3B: Unassigned gateway 503/restarting (no provider attempts, non-caller failures) -> CausePoolExhausted (suspected, 80) ---
	out503 := Evaluate(EvalInput{
		Now:      t1740,
		SourceID: "cchp-prod",
		ReqModel1m: []domain.TrafficBucket{
			{
				SourceID: "cchp-prod", BucketAt: t1740.Add(-1 * time.Minute), Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "gpt-5.2", ProviderRef: "all",
				Eligible: 40, Succeeded: 24, Failed: 16, AffectedUsers: 1,
			},
		},
	})
	var found503 bool
	for _, p := range out503.Phenomena {
		if p.Cause == domain.CauseSingleUserLoop {
			t.Fatalf("unassigned 503 burst must NOT be misclassified as single_user_loop: %+v", p)
		}
		if p.EntityKind == "model" && p.ModelRef == "gpt-5.2" && p.Cause == domain.CausePoolExhausted {
			if p.Confidence != domain.ConfidenceSuspected || p.CauseScore != 80 || p.Lifecycle != domain.LifecycleDegraded {
				t.Fatalf("unexpected unassigned 503 CausePoolExhausted: %+v", p)
			}
			found503 = true
		}
	}
	if !found503 {
		t.Fatalf("expected CausePoolExhausted on unassigned 503 rejections")
	}

	// --- Step 4 (18:01): Recovery across 5 healthy windows resolves GPT family phenomenon with ResolutionKind="recovered" ---
	curFam := escalatedFam
	tRec := baseTS.Add(25 * time.Minute)
	for step := 0; step < 5; step++ {
		ts := tRec.Add(time.Duration(step) * time.Minute)
		outRec := Evaluate(EvalInput{
			Now:      ts,
			SourceID: "cchp-prod",
			ReqModel1m: []domain.TrafficBucket{
				{
					SourceID: "cchp-prod", BucketAt: ts.Add(-1 * time.Minute), Grain: domain.GrainRequestModel,
					OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "all",
					Eligible: 40, Succeeded: 39, Failed: 1, Exhausted: 0,
					TTFTHistogram: histBase10s, LatencyHistogram: histBase10s,
				},
			},
			AttemptProv1m: []domain.TrafficBucket{
				{SourceID: "cchp-prod", BucketAt: ts.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider, OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-cm", Eligible: 20, Succeeded: 20},
				{SourceID: "cchp-prod", BucketAt: ts.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider, OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-routex", Eligible: 20, Succeeded: 19, Failed: 1},
			},
			Supply:         supply,
			ExistingActive: map[string]domain.Phenomenon{curFam.Fingerprint: curFam},
		})
		if len(outRec.Phenomena) != 1 {
			t.Fatalf("recovery step %d expected 1 updated family phenomenon, got %d: %+v", step, len(outRec.Phenomena), outRec.Phenomena)
		}
		curFam = outRec.Phenomena[0]
		if step < 4 && curFam.Lifecycle == domain.LifecycleResolved {
			t.Fatalf("family resolved prematurely on step %d (need 5 healthy windows)", step)
		}
	}
	if curFam.Lifecycle != domain.LifecycleResolved || curFam.ResolutionKind != "recovered" || curFam.ResolvedAt == nil {
		t.Fatalf("expected GPT family resolved with ResolutionKind=recovered after 5 healthy windows, got %+v", curFam)
	}

	// Verify formatting helpers produce crisp Chinese labels for all new causes
	for _, c := range []domain.CauseClass{domain.CausePoolExhausted, domain.CauseFamilyPrecursor, domain.CauseFamilyOutage} {
		if c.LabelZH() == "" || c.LabelZH() == "未归类异常" || c.Family() == "unknown" {
			t.Fatalf("cause %q missing label/family: label=%q family=%q", c, c.LabelZH(), c.Family())
		}
	}
	_ = fmt.Sprintf("verified %s", curFam.ID)
}

func TestNoFalseAlarmOnZeroFailureLowTrafficOrBackupPausedKey(t *testing.T) {
	now := time.Date(2026, 12, 15, 13, 13, 0, 0, time.UTC)
	pausedAt := now.Add(-1 * time.Hour)
	histSteady50s := []int64{0, 0, 0, 0, 0, 0, 0, 20, 75, 5} // steady ~50s thinking latency

	supply := &domain.SupplySnapshot{
		SourceID: "cchp-prod", CollectedAt: now,
		Keys: []domain.SupplyKeyState{
			// Provider 1: 1 healthy active key + 1 paused backup key
			{ProviderRef: "prov-a", ProviderName: "A", ProviderEnabled: true, KeyRef: "ka-1", Status: "active"},
			{ProviderRef: "prov-a", ProviderName: "A", ProviderEnabled: true, KeyRef: "ka-2", Status: "active", UpstreamBalancePausedAt: &pausedAt},
			// Provider 2: 1 healthy active key + 1 disabled suppressed key
			{ProviderRef: "prov-b", ProviderName: "B", ProviderEnabled: true, KeyRef: "kb-1", Status: "active"},
			{ProviderRef: "prov-b", ProviderName: "B", ProviderEnabled: true, KeyRef: "kb-2", Status: "disabled", ActiveSuppressionReason: "quota_exhausted"},
		},
	}

	var reqs []domain.TrafficBucket
	var atts []domain.TrafficBucket
	// 25m baseline with steady 50s thinking latency
	for m := 30; m >= 6; m-- {
		ts := now.Add(-time.Duration(m) * time.Minute)
		reqs = append(reqs,
			domain.TrafficBucket{SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainRequestModel, ModelRef: "gemini-3.1-pro", Eligible: 10, Succeeded: 10, TTFTHistogram: histSteady50s, LatencyHistogram: histSteady50s},
			domain.TrafficBucket{SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainRequestModel, ModelRef: "claude-opus-4-6", Eligible: 10, Succeeded: 10, TTFTHistogram: histSteady50s, LatencyHistogram: histSteady50s},
		)
	}
	// Current 5m: Gemini 8 reqs 0 failures, Claude 30 reqs 0 failures (steady 50s latency)
	reqs = append(reqs,
		domain.TrafficBucket{SourceID: "cchp-prod", BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainRequestModel, ModelRef: "gemini-3.1-pro", Eligible: 8, Succeeded: 8, Failed: 0, TTFTHistogram: histSteady50s, LatencyHistogram: histSteady50s},
		domain.TrafficBucket{SourceID: "cchp-prod", BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainRequestModel, ModelRef: "claude-opus-4-6", Eligible: 30, Succeeded: 30, Failed: 0, TTFTHistogram: histSteady50s, LatencyHistogram: histSteady50s},
	)
	atts = append(atts,
		domain.TrafficBucket{SourceID: "cchp-prod", BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider, ModelRef: "gemini-3.1-pro", ProviderRef: "prov-a", Eligible: 4, Succeeded: 4, Failed: 0, TTFTHistogram: histSteady50s, LatencyHistogram: histSteady50s},
		domain.TrafficBucket{SourceID: "cchp-prod", BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider, ModelRef: "gemini-3.1-pro", ProviderRef: "prov-b", Eligible: 4, Succeeded: 4, Failed: 0, TTFTHistogram: histSteady50s, LatencyHistogram: histSteady50s},
		domain.TrafficBucket{SourceID: "cchp-prod", BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider, ModelRef: "claude-opus-4-6", ProviderRef: "prov-a", Eligible: 15, Succeeded: 15, Failed: 0, TTFTHistogram: histSteady50s, LatencyHistogram: histSteady50s},
		domain.TrafficBucket{SourceID: "cchp-prod", BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider, ModelRef: "claude-opus-4-6", ProviderRef: "prov-b", Eligible: 15, Succeeded: 15, Failed: 0, TTFTHistogram: histSteady50s, LatencyHistogram: histSteady50s},
	)

	out := Evaluate(EvalInput{
		Now:           now,
		SourceID:      "cchp-prod",
		ReqModel1m:    reqs,
		AttemptProv1m: atts,
		Supply:        supply,
	})

	for _, f := range out.FamilyHealth {
		if f.Status != "healthy" || f.DegradedProviders != 0 {
			t.Fatalf("expected 0%%-failure family %s to stay healthy with 0 degraded providers, got %+v", f.Family, f)
		}
	}
	for _, p := range out.Phenomena {
		if p.EntityKind == "family" {
			t.Fatalf("expected ZERO family phenomena for 0%%-failure traffic, got %+v", p)
		}
	}
}

func TestEntityUniqueConsolidationMinimaxQuotaAndDualImpact(t *testing.T) {
	now := time.Date(2026, 12, 16, 8, 40, 0, 0, time.UTC)
	checkedAt := now.Add(-1 * time.Minute)
	resetsAt := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	supply := &domain.SupplySnapshot{
		SourceID:    "cchp-prod",
		CollectedAt: now,
		Providers: []domain.SupplyProvider{
			{ProviderRef: "prov-minimax", ProviderName: "Minimax", ProviderEnabled: true},
			{ProviderRef: "prov-ohmygpt", ProviderName: "ohmygpt", ProviderEnabled: true},
			{ProviderRef: "prov-hjm", ProviderName: "哈基米", ProviderEnabled: true},
		},
		Keys: []domain.SupplyKeyState{
			{
				ProviderRef: "prov-minimax", ProviderName: "Minimax", ProviderEnabled: true,
				KeyRef: "k-mm", KeyName: "Minimax", Status: "active",
				BalanceStatus: "ok", BalanceAmount: "0", BalanceUnit: "%",
				BalanceCheckedAt: &checkedAt, QuotaWindowExceeded: true,
				QuotaWindowLabel: "5h", QuotaWindowResetsAt: &resetsAt,
			},
			{ProviderRef: "prov-ohmygpt", ProviderName: "ohmygpt", ProviderEnabled: true, KeyRef: "k-omg", KeyName: "omg", Status: "active"},
			{ProviderRef: "prov-hjm", ProviderName: "哈基米", ProviderEnabled: true, KeyRef: "k-hjm", KeyName: "hjm", Status: "active"},
		},
	}

	// Seed 3 legacy duplicate active phenomena on the exact same (deepseek-v4.1-flash-1214, Minimax)
	// matching the production zombie-split bug (#2 quota_supply, #4 upstream_availability, #8 degradation).
	fpQuota := domain.PhenomenonFingerprint("cchp-prod", "provider", "prov-minimax", "deepseek-v4.1-flash-1214", "quota_supply")
	fpOutage := domain.PhenomenonFingerprint("cchp-prod", "provider", "prov-minimax", "deepseek-v4.1-flash-1214", "upstream_availability")
	fpLat := domain.PhenomenonFingerprint("cchp-prod", "provider", "prov-minimax", "deepseek-v4.1-flash-1214", "degradation")
	fpFam := domain.PhenomenonFingerprint("cchp-prod", "family", "DeepSeek", "", "family_health")

	existing := map[string]domain.Phenomenon{
		fpQuota: {
			ID: "ph_mm_quota", Fingerprint: fpQuota, EpisodeID: "ep_mm_q", SourceID: "cchp-prod",
			EntityKind: "provider", EntityRef: "prov-minimax", ModelRef: "deepseek-v4.1-flash-1214", ProviderRef: "prov-minimax",
			Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseBalanceZero, Confidence: domain.ConfidenceConfirmed,
			ConfirmedFact: true, EligibleRequests: 20, FailedRequests: 20, FailureRatio: 1.0, AffectedUsers: 2,
			OpenedAt: now.Add(-6 * time.Hour), UpdatedAt: now.Add(-1 * time.Minute),
		},
		fpOutage: {
			ID: "ph_mm_outage", Fingerprint: fpOutage, EpisodeID: "ep_mm_o", SourceID: "cchp-prod",
			EntityKind: "provider", EntityRef: "prov-minimax", ModelRef: "deepseek-v4.1-flash-1214", ProviderRef: "prov-minimax",
			Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseProviderOutage, Confidence: domain.ConfidenceSuspected,
			EligibleRequests: 16, FailedRequests: 16, FailureRatio: 1.0, AffectedUsers: 1,
			OpenedAt: now.Add(-5*time.Hour - 54*time.Minute), UpdatedAt: now.Add(-5 * time.Hour),
		},
		fpLat: {
			ID: "ph_mm_lat", Fingerprint: fpLat, EpisodeID: "ep_mm_l", SourceID: "cchp-prod",
			EntityKind: "provider", EntityRef: "prov-minimax", ModelRef: "deepseek-v4.1-flash-1214", ProviderRef: "prov-minimax",
			Lifecycle: domain.LifecycleEmerging, Cause: domain.CauseLatencyDegradation, Confidence: domain.ConfidenceObserved,
			EligibleRequests: 123, FailedRequests: 19, FailureRatio: 0.154, AffectedUsers: 1,
			OpenedAt: now.Add(-91 * time.Minute), UpdatedAt: now.Add(-90 * time.Minute),
		},
		fpFam: {
			ID: "ph_ds_fam", Fingerprint: fpFam, EpisodeID: "ep_ds_fam", SourceID: "cchp-prod",
			EntityKind: "family", EntityRef: "DeepSeek", Family: "DeepSeek",
			Lifecycle: domain.LifecycleEmerging, Cause: domain.CauseFamilyPrecursor, IsPrecursor: true,
			ConsecutiveHealthy: 2, EligibleRequests: 69, FailedRequests: 0, FailureRatio: 0,
			OpenedAt: now.Add(-6 * time.Hour), UpdatedAt: now.Add(-1 * time.Minute),
		},
	}

	// 30m warm standby traffic on 哈基米 + current 5m traffic on ohmygpt (healthy) & Minimax (16/16 failed, 4/4 rescued)
	atts := []domain.TrafficBucket{
		{
			SourceID: "cchp-prod", BucketAt: now.Add(-12 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1214", ProviderRef: "prov-hjm",
			Eligible: 60, Succeeded: 60, Failed: 0,
		},
		{
			SourceID: "cchp-prod", BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1214", ProviderRef: "prov-ohmygpt",
			Eligible: 53, Succeeded: 53, Failed: 0,
		},
		{
			SourceID: "cchp-prod", BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1214", ProviderRef: "prov-minimax",
			Eligible: 16, Succeeded: 0, Failed: 16, AffectedUsers: 1,
			AttemptFaultRequests: 4, Rescued: 4, UpstreamLimited: 16,
		},
	}
	reqs := []domain.TrafficBucket{
		{
			SourceID: "cchp-prod", BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainRequestModel,
			OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1214", ProviderRef: "all",
			Eligible: 69, Succeeded: 69, Failed: 0,
		},
	}
	impact5m := []domain.Impact5mRow{
		{Scope: "family", Family: "DeepSeek", ActiveUsers: 4, TouchedUsers: 0, UnrescuedUsers: 0},
		{Scope: "request_model", Family: "DeepSeek", ModelRef: "deepseek-v4.1-flash-1214", ActiveUsers: 4, TouchedUsers: 0, UnrescuedUsers: 0},
		{Scope: "attempt_model_provider", ModelRef: "deepseek-v4.1-flash-1214", ProviderRef: "prov-minimax", ActiveUsers: 1, TouchedUsers: 1, UnrescuedUsers: 0, LargestUserFailures: 16, TotalFailures: 16, FaultRequests: 4, RescuedRequests: 4},
	}

	out := Evaluate(EvalInput{
		Now:            now,
		SourceID:       "cchp-prod",
		ReqModel1m:     reqs,
		AttemptProv1m:  atts,
		Supply:         supply,
		ExistingActive: existing,
		Impact5m:       impact5m,
	})

	var activeMM []domain.Phenomenon
	var supersededMM int
	var resolvedDSFam bool
	for _, p := range out.Phenomena {
		if p.ProviderRef == "prov-minimax" && p.ModelRef == "deepseek-v4.1-flash-1214" {
			if p.Lifecycle == domain.LifecycleResolved {
				if p.ResolutionKind != "superseded" {
					t.Fatalf("expected duplicate Minimax phenomenon resolved as superseded, got %+v", p)
				}
				supersededMM++
			} else {
				activeMM = append(activeMM, p)
			}
		}
		if p.EntityKind == "family" && p.EntityRef == "DeepSeek" && p.Lifecycle == domain.LifecycleResolved {
			resolvedDSFam = true
		}
	}
	if len(activeMM) != 1 || supersededMM != 2 {
		t.Fatalf("expected 1 consolidated active Minimax phenomenon + 2 superseded duplicates, got active=%d superseded=%d", len(activeMM), supersededMM)
	}
	mm := activeMM[0]
	if mm.Cause != domain.CauseQuotaConfirmed || mm.QuotaWindowLabel != "5h" || mm.QuotaResetsAt == nil {
		t.Fatalf("expected Minimax reclassified as CauseQuotaConfirmed (5h window), got cause=%s label=%q reset=%v", mm.Cause, mm.QuotaWindowLabel, mm.QuotaResetsAt)
	}
	if !mm.FailoverRescue || mm.UserVisibleAffectedUsers != 0 || mm.AttemptAffectedUsers != 1 || mm.AffectedUsers != 0 || mm.ActiveUsers5m != 4 || !mm.HasExactImpact {
		t.Fatalf("expected rescued dual-impact metrics (visible=0, attempt=1, active=4, rescued=true), got %+v", mm)
	}
	var sawCauseUpdated bool
	for _, ev := range out.Events {
		if ev.PhenomenonID == mm.ID && ev.Kind == "cause_updated" {
			sawCauseUpdated = true
		}
	}
	if !sawCauseUpdated {
		t.Fatalf("expected cause_updated timeline event when CauseBalanceZero evolved to CauseQuotaConfirmed, events=%+v", out.Events)
	}
	if !resolvedDSFam {
		t.Fatalf("expected 0-failure DeepSeek family precursor with warm healthy standbys to resolve cleanly in Pass 5")
	}
	for _, f := range out.FamilyHealth {
		if f.Family == "DeepSeek" && f.Status != "healthy" {
			t.Fatalf("expected DeepSeek FamilyHealth=healthy when warm standby keeps >=2 healthy providers and 0 req failures, got %+v", f)
		}
	}
}

func TestPass5RefreshesMetricsInHysteresisBand(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	fp := domain.PhenomenonEntityFingerprint("cchp-prod", "provider", "prov-x", "gpt-6.3-astra", domain.CauseProviderOutage)
	existing := map[string]domain.Phenomenon{
		fp: {
			ID: "ph_hyst", Fingerprint: fp, EpisodeID: "ep_hyst", SourceID: "cchp-prod",
			EntityKind: "provider", EntityRef: "prov-x", ModelRef: "gpt-6.3-astra", ProviderRef: "prov-x",
			Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseProviderOutage, Confidence: domain.ConfidenceSuspected,
			EligibleRequests: 20, FailedRequests: 20, FailureRatio: 1.0, AffectedUsers: 5,
			OpenedAt: now.Add(-30 * time.Minute), UpdatedAt: now.Add(-20 * time.Minute),
		},
	}
	// Live 5m traffic dropped to 12/100 (12%): below 15% trigger gate, above 5% recovery threshold.
	out := Evaluate(EvalInput{
		Now:      now,
		SourceID: "cchp-prod",
		AttemptProv1m: []domain.TrafficBucket{
			{
				SourceID: "cchp-prod", BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-6.3-astra", ProviderRef: "prov-x",
				Eligible: 100, Succeeded: 88, Failed: 12, AffectedUsers: 2,
				AttemptFaultRequests: 10, Rescued: 5,
			},
		},
		ExistingActive: existing,
		Impact5m: []domain.Impact5mRow{
			{Scope: "attempt_model_provider", ModelRef: "gpt-6.3-astra", ProviderRef: "prov-x", ActiveUsers: 6, TouchedUsers: 3, UnrescuedUsers: 2, FaultRequests: 10, RescuedRequests: 5},
		},
	})
	if len(out.Phenomena) != 1 {
		t.Fatalf("expected 1 refreshed phenomenon in hysteresis band, got %d", len(out.Phenomena))
	}
	got := out.Phenomena[0]
	if got.EligibleRequests != 100 || got.FailedRequests != 12 || got.UserVisibleAffectedUsers != 2 || got.AttemptAffectedUsers != 3 {
		t.Fatalf("expected Pass 5 to refresh live 5m metrics (12/100, visible=2, attempt=3), got %+v", got)
	}
}
