package detector

import (
	"context"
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
