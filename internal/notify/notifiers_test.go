package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
)

func TestSreNautixWebhookMaintainsStableIdentityAndHandles202Degraded(t *testing.T) {
	var received []sreNautixPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var p sreNautixPayload
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		received = append(received, p)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":1,"dropped":0,"degraded":true}`))
	}))
	defer srv.Close()

	notifier := NewSreNautixNotifier(config.SreNautixConfig{
		Enabled: true, WebhookURL: srv.URL, BearerToken: "tok-123",
	})
	opened := time.Date(2026, 12, 14, 4, 0, 0, 500_000_000, time.UTC)
	resolved := opened.Add(15 * time.Minute)
	p := domain.Phenomenon{
		ID: "ph_1", EpisodeID: "ep_1", SourceID: "cchp-prod",
		EntityKind: "provider", EntityRef: "prov-glm", ModelRef: "glm-5",
		Cause: domain.CauseSuspectedQuota, Confidence: domain.ConfidenceSuspected,
		AffectedUsers: 12, FailureRatio: 0.88, OpenedAt: opened, ResolvedAt: &resolved,
	}

	firing := BuildNotification(p, 1, "firing", "https://pulse.example")
	rec, err := notifier.Send(context.Background(), firing)
	if err != nil || !rec.Degraded || rec.StatusCode != 202 {
		t.Fatalf("unexpected firing receipt: %+v err=%v", rec, err)
	}
	resMsg := BuildNotification(p, 2, "resolved", "https://pulse.example")
	if _, err := notifier.Send(context.Background(), resMsg); err != nil {
		t.Fatalf("resolved send failed: %v", err)
	}

	if len(received) != 2 {
		t.Fatalf("expected 2 payloads, got %d", len(received))
	}
	a1, a2 := received[0].Alerts[0], received[1].Alerts[0]
	if a1.StartsAt != a2.StartsAt {
		t.Fatalf("starts_at drifted between firing (%s) and resolved (%s)", a1.StartsAt, a2.StartsAt)
	}
	if a1.Status != "firing" || a2.Status != "resolved" {
		t.Fatalf("expected strictly firing/resolved, got %q / %q", a1.Status, a2.Status)
	}
	if a1.Labels["entity_id"] != a2.Labels["entity_id"] || a1.Labels["model"] != a2.Labels["model"] {
		t.Fatalf("labels changed between firing and resolved: %+v vs %+v", a1.Labels, a2.Labels)
	}
}

func TestTelegramTwoTierPlainTextFormattingAndFamilyIdentityStability(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ChatID string `json:"chat_id"`
			Text   string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		sent = append(sent, body.Text)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	tg := NewTelegramNotifier(config.TelegramConfig{
		Enabled: true, BotToken: "tok", ChatID: "-1001", APIBase: srv.URL,
	})
	opened := time.Date(2026, 12, 15, 17, 36, 0, 0, time.UTC)
	resolved := opened.Add(25 * time.Minute)

	pre := domain.Phenomenon{
		ID: "ph_gpt", EpisodeID: "ep_gpt", SourceID: "cchp-prod",
		EntityKind: "family", EntityRef: "GPT", EntityDisplay: "GPT 全系", Family: "GPT",
		Cause: domain.CauseFamilyPrecursor, Confidence: domain.ConfidenceObserved,
		Headline: "[先兆预警] GPT 全系 · 模型家族供给弹性预警（先兆）",
		Summary:  "近 5 分钟 P95 TTFT 抬升至 35.0s。",
		OpenedAt: opened, UpdatedAt: opened, P95TTFTMs: 35000,
	}
	crit := pre
	crit.Cause = domain.CauseFamilyOutage
	crit.Confidence = domain.ConfidenceConfirmed
	crit.Headline = "[家族波动 · 穿透 6 人] GPT 全系 · 模型家族大面积波动（失败率 63.3%）"
	crit.Summary = "近 5 分钟候选池耗尽 18 次。"
	crit.PublicDraft = "【服务状态同步】监测到 GPT 系列模型当前出现较大范围上游响应波动，我们正在紧急扩容与切换可用线路。"
	crit.UpdatedAt = opened.Add(4 * time.Minute)

	res := crit
	res.Lifecycle = domain.LifecycleResolved
	res.ResolutionKind = "recovered"
	res.ResolvedAt = &resolved
	res.UpdatedAt = resolved

	n1 := BuildNotificationWithTier(pre, 1, "firing", "precursor", "https://pulse.example")
	n2 := BuildNotificationWithTier(crit, 2, "firing", "critical", "https://pulse.example")
	n3 := BuildNotificationWithTier(res, 3, "resolved", "resolved", "https://pulse.example")

	// SreNautix identity invariant across Yellow -> Red -> Resolved: alertname + labels + starts_at stay identical!
	if n1.AlertName != n2.AlertName || n2.AlertName != n3.AlertName || n1.AlertName != "GatePulseFamilyHealth" {
		t.Fatalf("alertname drifted across Yellow/Red/Resolved: %q / %q / %q", n1.AlertName, n2.AlertName, n3.AlertName)
	}
	if n1.Labels["cause_group"] != n2.Labels["cause_group"] || n1.Labels["family"] != "GPT" || n3.Labels["family"] != "GPT" {
		t.Fatalf("labels drifted across Yellow/Red/Resolved: %+v vs %+v vs %+v", n1.Labels, n2.Labels, n3.Labels)
	}
	if !n1.StartsAt.Equal(n2.StartsAt) || !n2.StartsAt.Equal(n3.StartsAt) {
		t.Fatalf("starts_at drifted across Yellow/Red/Resolved")
	}

	for _, msg := range []ports.Notification{n1, n2, n3} {
		if _, err := tg.Send(context.Background(), msg); err != nil {
			t.Fatalf("Telegram Send failed: %v", err)
		}
	}
	if len(sent) != 3 {
		t.Fatalf("expected 3 telegram sends, got %d", len(sent))
	}
	if !strings.Contains(sent[0], "🟡 [GatePulse 早鸟预警 · 先兆]") || !strings.Contains(sent[0], "GPT 全系") || !strings.Contains(sent[0], "查看详情: https://pulse.example/?phenomenon=ph_gpt") {
		t.Fatalf("unexpected yellow text: %q", sent[0])
	}
	if !strings.Contains(sent[1], "🔴 [GatePulse 穿透告警 · 影响用户]") || !strings.Contains(sent[1], "📋 可直接转发群公告（已脱敏）：") || !strings.Contains(sent[1], crit.PublicDraft) {
		t.Fatalf("unexpected red text: %q", sent[1])
	}
	if !strings.Contains(sent[2], "✅ [GatePulse 已恢复]") || !strings.Contains(sent[2], "持续约 25 分钟") || !strings.Contains(sent[2], "查看复盘: https://pulse.example/?phenomenon=ph_gpt") {
		t.Fatalf("unexpected resolved text: %q", sent[2])
	}
}
