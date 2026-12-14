package explain

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
)

func TestCandidateModelsAvoidsFailingFamily(t *testing.T) {
	got := candidateModels("glm-5-turbo", []string{"kimi-k2.5", "MiniMax-M2.5-highspeed", "glm-5"}, "glm-5")
	want := []string{"kimi-k2.5", "MiniMax-M2.5-highspeed", "glm-5-turbo", "glm-5"}
	if len(got) != len(want) {
		t.Fatalf("len mismatch: got=%v want=%v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order mismatch at %d: got=%v want=%v", i, got, want)
		}
	}

	// Explaining Claude should keep primary glm-5-turbo first
	gotClaude := candidateModels("glm-5-turbo", []string{"kimi-k2.5"}, "claude-sonnet-4-6")
	if gotClaude[0] != "glm-5-turbo" || gotClaude[1] != "kimi-k2.5" {
		t.Fatalf("unexpected order for non-glm model: %v", gotClaude)
	}
}

func TestExtractJSONPayloadHandlesThinkingAndFences(t *testing.T) {
	raw := "<think>reasoning here</think>\n```json\n{\"summary\":\"ok\",\"likely_mechanism\":\"quota\"}\n```"
	got := extractJSONPayload(raw)
	var m map[string]string
	if err := json.Unmarshal([]byte(got), &m); err != nil {
		t.Fatalf("failed to parse cleaned json %q: %v", got, err)
	}
	if m["summary"] != "ok" || m["likely_mechanism"] != "quota" {
		t.Fatalf("unexpected parsed fields: %+v", m)
	}
}

func TestExplainAvoidsFailingFamilyAndFallsBackOn429(t *testing.T) {
	var mu sync.Mutex
	var called []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		called = append(called, req.Model)
		mu.Unlock()

		// Simulate kimi-k2.5 being temporarily 429 rate-limited, while MiniMax succeeds with fenced JSON
		if req.Model == "kimi-k2.5" {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"type":"rate_limit_error"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": "```json\n{\"summary\":\"GLM 订阅池疑似耗尽\",\"likely_mechanism\":\"多用户集中报错且同模型备用渠道正常\",\"suggested_checks\":[\"核对订阅账单\"],\"public_notice_hint\":\"GLM-5 服务当前受影响，正在处理中。\"}\n```",
					},
				},
			},
			"usage": map[string]int{"total_tokens": 180},
		})
	}))
	defer srv.Close()

	exp := New(config.LLMConfig{
		Enabled:          true,
		BaseURL:          srv.URL,
		APIKey:           "test-key",
		Model:            "glm-5-turbo",
		FallbackModels:   []string{"kimi-k2.5", "MiniMax-M2.5-highspeed"},
		DailyTokenBudget: 10000,
		MaxTokens:        1600,
		Timeout:          5 * time.Second,
	})

	out, err := exp.Explain(context.Background(), ports.ExplanationInput{
		Phenomenon: domain.Phenomenon{
			ModelRef:   "glm-5",
			Cause:      domain.CauseSuspectedQuota,
			CauseScore: 85,
			Headline:   "glm-5 疑似订阅额度打满",
		},
	})
	if err != nil {
		t.Fatalf("Explain returned error: %v", err)
	}
	if out.Model != "MiniMax-M2.5-highspeed" {
		t.Fatalf("expected failover to MiniMax-M2.5-highspeed, got %s (calls=%v)", out.Model, called)
	}
	if len(called) != 2 || called[0] != "kimi-k2.5" || called[1] != "MiniMax-M2.5-highspeed" {
		t.Fatalf("expected self-avoidance order [kimi-k2.5, MiniMax-M2.5-highspeed], got %v", called)
	}
	if out.Summary != "GLM 订阅池疑似耗尽" || out.TokensUsed != 180 {
		t.Fatalf("unexpected explanation output: %+v", out)
	}
}

func TestExplainGracefullyFallsBackToDeterministicWhenAllFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	exp := New(config.LLMConfig{
		Enabled:        true,
		BaseURL:        srv.URL,
		APIKey:         "test-key",
		Model:          "glm-5-turbo",
		FallbackModels: []string{"kimi-k2.5"},
		Timeout:        3 * time.Second,
	})

	out, err := exp.Explain(context.Background(), ports.ExplanationInput{
		Phenomenon: domain.Phenomenon{
			ModelRef:    "glm-5",
			Cause:       domain.CauseSuspectedQuota,
			CauseScore:  85,
			Headline:    "glm-5 异常",
			Summary:     "多用户失败率 80%",
			PublicDraft: "GLM-5 服务当前出现波动，正在排查中。",
		},
	})
	if err != nil {
		t.Fatalf("expected graceful fallback, got error: %v", err)
	}
	if out.Summary == "" || out.PublicNoticeHint == "" {
		t.Fatalf("fallback output incomplete: %+v", out)
	}
}
