package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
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
