package detector

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/adapters/demo"
	"github.com/Zzhihon/gatepulse/internal/domain"
)

func TestDetectorClassifiesSubscriptionCliffRescuedSupplyAndSingleUserLoop(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)
	adapter := demo.New("demo-cchp")

	buckets, err := adapter.Traffic(ctx, domain.Window{From: now.Add(-35 * time.Minute), To: now})
	if err != nil {
		t.Fatalf("demo Traffic: %v", err)
	}
	supply, _ := adapter.Supply(ctx)
	sigs, _ := adapter.ErrorSummary(ctx, domain.Window{From: now.Add(-5 * time.Minute), To: now})

	var req1m, attProv1m, attKey1m []domain.TrafficBucket
	for _, b := range buckets {
		switch b.Grain {
		case domain.GrainRequestModel:
			req1m = append(req1m, b)
		case domain.GrainAttemptModelProvider:
			attProv1m = append(attProv1m, b)
		case domain.GrainAttemptModelKey:
			attKey1m = append(attKey1m, b)
		}
	}

	profiles := map[string]domain.SubscriptionProfile{
		"pool-zhipu": {
			ID: "sp1", PoolID: "pool-zhipu", DisplayName: "智谱 Coding Plan",
			ProviderRef: "prov-zhipu-coding", BillingMode: "subscription",
			WindowKind: "rolling", WindowSeconds: 18000, ResetRule: "5h_rolling",
			Consumption: "supplier_cost", ManualCeiling: domain.Units("1000000000000"), Version: 1,
		},
	}
	baselines := map[string]domain.QuotaBaseline{
		"pool-zhipu": {
			PoolID: "pool-zhipu", ProfileVersion: 1, Version: 1,
			Ceiling: domain.Units("1000000000000"), Confidence: domain.BaselineHigh, SampleCount: 9,
		},
	}

	res := Evaluate(EvalInput{
		Now:           now,
		SourceID:      "demo-cchp",
		ReqModel1m:    req1m,
		AttemptProv1m: attProv1m,
		AttemptKey1m:  attKey1m,
		RollingPoolUse: map[string]domain.Units{
			"pool-zhipu": domain.Units("980000000000"),
		},
		Supply:       &supply,
		ErrorSummary: sigs,
		Profiles:     profiles,
		Baselines:    baselines,
	})

	var foundGLMQuota, foundClaudeRescued, foundGPTSingle bool
	var glmHot, gptHot float64
	for _, p := range res.Phenomena {
		switch {
		case p.ProviderRef == "prov-zhipu-coding" && p.ModelRef == "glm-5":
			if p.Cause != domain.CauseSuspectedQuota || p.Confidence != domain.ConfidenceSuspected {
				t.Fatalf("expected GLM suspected_subscription_exhaustion (suspected), got %s (%s) score=%d ev=%+v", p.Cause, p.Confidence, p.CauseScore, p.Evidence)
			}
			foundGLMQuota = true
			glmHot = p.HotScore
		case p.ProviderRef == "prov-anthropic-pool-a":
			if !p.FailoverRescue || p.Confidence != domain.ConfidenceConfirmed {
				t.Fatalf("expected Claude pool-a failover_rescued confirmed supply fault, got %+v", p)
			}
			foundClaudeRescued = true
		case p.ModelRef == "gpt-5.2" && p.SingleUserLoop:
			foundGPTSingle = true
			gptHot = p.HotScore
		case p.ModelRef == "deepseek-v4":
			t.Fatalf("healthy deepseek-v4 (1%% background error) must not emit phenomenon, got %+v", p)
		}
	}
	if !foundGLMQuota || !foundClaudeRescued || !foundGPTSingle {
		t.Fatalf("missing expected scenarios: glm=%v claude=%v gpt=%v (total=%d)", foundGLMQuota, foundClaudeRescued, foundGPTSingle, len(res.Phenomena))
	}
	if gptHot >= glmHot {
		t.Fatalf("single-user loop hot score (%.1f) must be demoted below multi-user GLM cliff (%.1f)", gptHot, glmHot)
	}
}

func TestDominantUserShareSingleUserWithoutLargestUserFailures(t *testing.T) {
	b := &aggBucket{
		eligible:        21,
		failed:          9,
		affectedUsers:   1,
		largestUserFail: 0,
	}
	if got := b.dominantUserShare(); got != 1.0 {
		t.Fatalf("expected dominantUserShare()=1.0 for 1 affected user when largestUserFail=0, got %v", got)
	}

	// Zero failures still returns 0
	bZero := &aggBucket{eligible: 21, failed: 0, affectedUsers: 1, largestUserFail: 0}
	if got := bZero.dominantUserShare(); got != 0 {
		t.Fatalf("expected dominantUserShare()=0 when failed=0, got %v", got)
	}

	// End-to-end Evaluate check on attempt_model_provider bucket with AuthFailed=9 (supply-dominated):
	// DominantUserShare is still 1.0 and UUID falls back to #7a3f1b2c, while SingleUserLoop is FALSE
	// so upstream 401/403 faults hitting 1 active user are never misclassified as single-user loops.
	now := time.Now().UTC().Truncate(time.Minute)
	provUUID := "7a3f1b2c-1234-5678-9abc-def012345678"
	res := Evaluate(EvalInput{
		Now:      now,
		SourceID: "cchp-prod",
		AttemptProv1m: []domain.TrafficBucket{
			{
				SourceID: "cchp-prod", BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "deepseek-v4.1-flash-1017", ProviderRef: provUUID,
				Eligible: 11, Succeeded: 2, Failed: 9,
				AffectedUsers: 1, AffectedOrgs: 1, LargestUserFailures: 0,
				AuthFailed: 9,
			},
		},
	})
	if len(res.Phenomena) != 1 {
		t.Fatalf("expected 1 phenomenon, got %d", len(res.Phenomena))
	}
	p := res.Phenomena[0]
	if p.SingleUserLoop {
		t.Fatalf("supply-dominated AuthFailed=9 must NOT be misclassified as SingleUserLoop, got %+v", p)
	}
	if p.DominantUserShare != 1.0 {
		t.Fatalf("expected DominantUserShare=1.0, got %v", p.DominantUserShare)
	}
	if strings.Contains(p.EntityDisplay, provUUID) || !strings.Contains(p.EntityDisplay, "#7a3f1b2c") {
		t.Fatalf("expected UUID fallback '#7a3f1b2c' when supply lacks provider name, got %q", p.EntityDisplay)
	}

	// Non-supply 1-user loop (LocalCallerLimited) with LargestUserFailures=0 MUST still report SingleUserLoop=true & 100%
	resCaller := Evaluate(EvalInput{
		Now:      now,
		SourceID: "cchp-prod",
		ReqModel1m: []domain.TrafficBucket{
			{
				SourceID: "cchp-prod", BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "gpt-5.2", ProviderRef: "all",
				Eligible: 25, Succeeded: 5, Failed: 20,
				AffectedUsers: 1, AffectedOrgs: 1, LargestUserFailures: 0,
				LocalCallerLimited: 20,
			},
		},
	})
	if len(resCaller.Phenomena) != 1 {
		t.Fatalf("expected 1 caller-loop phenomenon, got %d: %+v", len(resCaller.Phenomena), resCaller.Phenomena)
	}
	pc := resCaller.Phenomena[0]
	if !pc.SingleUserLoop || pc.DominantUserShare != 1.0 || !strings.Contains(pc.Headline, "仅 1 人，占比 100%") {
		t.Fatalf("expected caller-limited single-user loop with 100%% headline, got %+v", pc)
	}
}

func TestZeroAffectedUsersAndKeylessProviderDirectory(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute)
	provUUID := "01a1cdd4-1234-5678-9abc-def012345678"

	// Provider has 0 active keys in Supply.Keys, but IS listed in Supply.Providers,
	// and attempt_model_provider has affected_users=0 (unattributed failures).
	res := Evaluate(EvalInput{
		Now:      now,
		SourceID: "cchp-prod",
		Supply: &domain.SupplySnapshot{
			SourceID:    "cchp-prod",
			CollectedAt: now,
			Providers: []domain.SupplyProvider{
				{ProviderRef: provUUID, ProviderName: "智元 API", ProviderEnabled: true},
			},
		},
		AttemptProv1m: []domain.TrafficBucket{
			{
				SourceID: "cchp-prod", BucketAt: now.Add(-1 * time.Minute), Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gemini-4-argon-high", ProviderRef: provUUID,
				Eligible: 20, Succeeded: 5, Failed: 15,
				AffectedUsers: 0, AffectedOrgs: 0, LargestUserFailures: 0,
				Upstream5xx: 15,
			},
		},
	})
	if len(res.Phenomena) != 1 {
		t.Fatalf("expected 1 phenomenon, got %d", len(res.Phenomena))
	}
	p := res.Phenomena[0]
	if p.EntityDisplay != "gemini-4-argon-high @ 智元 API" {
		t.Fatalf("expected keyless provider directory name '智元 API', got %q", p.EntityDisplay)
	}
	if strings.Contains(p.Headline, "穿透 0 人") || strings.Contains(p.Headline, "仅 0 人") || strings.Contains(p.Headline, "占比 0%") {
		t.Fatalf("headline must never print 0-user or 0%% share artifacts: %q", p.Headline)
	}
	if !strings.HasPrefix(p.Headline, "[供给异常]") {
		t.Fatalf("expected [供给异常] prefix when affected_users==0, got %q", p.Headline)
	}
	if strings.Contains(p.Summary, "波及 0 个独立用户") {
		t.Fatalf("summary must not print '波及 0 个独立用户': %q", p.Summary)
	}

	// Directly verify buildHeadline guards for SingleUserLoop with 0 users or 1 user
	hZero := buildHeadline(domain.Phenomenon{
		EntityDisplay:  "glm-5",
		Cause:          domain.CauseSingleUserLoop,
		SingleUserLoop: true,
		AffectedUsers:  0,
		FailedRequests: 20,
		FailureRatio:   0.5,
	})
	if strings.Contains(hZero, "仅 0 人") || strings.Contains(hZero, "占比 0%") {
		t.Fatalf("single-user headline with 0 users must not print '仅 0 人' or '占比 0%%': %q", hZero)
	}
	hOne := buildHeadline(domain.Phenomenon{
		EntityDisplay:     "glm-5 @ mdkj",
		Cause:             domain.CauseAuthFailure,
		SingleUserLoop:    true,
		AffectedUsers:     1,
		FailedRequests:    9,
		DominantUserShare: 0,
	})
	if !strings.Contains(hOne, "仅 1 人，占比 100%") {
		t.Fatalf("single-user headline with affected_users=1 & failed>0 must print 100%%, got %q", hOne)
	}
}
