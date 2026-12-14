package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
)

// BuildNotification creates a strictly SreNautix-compatible Notification from a Phenomenon.
// Identity invariants:
// - labels + starts_at (truncated to whole seconds) remain identical between firing and resolved.
// - status is strictly "firing" or "resolved".
func BuildNotification(p domain.Phenomenon, seq int, status string, baseURL string) ports.Notification {
	st := "firing"
	if status == "resolved" {
		st = "resolved"
	}
	severity := "warning"
	if p.AffectedUsers >= 5 && p.FailureRatio >= 0.50 {
		severity = "critical"
	}
	alertName := "GatePulseProviderDegraded"
	switch p.Cause {
	case domain.CauseSuspectedQuota, domain.CauseQuotaConfirmed, domain.CauseBalanceZero, domain.CauseBalancePaused:
		alertName = "GatePulseQuotaExhausted"
	case domain.CauseModelSupply:
		alertName = "GatePulseModelSupplyIncident"
	case domain.CauseProxyEgress:
		alertName = "GatePulseProxyEgressFailure"
	case domain.CauseAuthFailure:
		alertName = "GatePulseUpstreamAuthFailure"
	}

	startsAt := p.OpenedAt.UTC().Truncate(time.Second)
	var endsAt *time.Time
	if st == "resolved" {
		t := time.Now().UTC().Truncate(time.Second)
		if p.ResolvedAt != nil {
			t = p.ResolvedAt.UTC().Truncate(time.Second)
		}
		endsAt = &t
	}

	labels := map[string]string{
		"source":      "gatepulse",
		"gateway_id":  p.SourceID,
		"entity_kind": p.EntityKind,
		"entity_id":   p.EntityRef,
		"model":       p.ModelRef,
		"cause_group": p.Cause.Family(),
	}
	annotations := map[string]string{
		"summary":        p.Headline,
		"description":    p.Summary,
		"classification": string(p.Cause),
		"confidence":     string(p.Confidence),
		"cause_score":    fmt.Sprintf("%d", p.CauseScore),
		"affected_users": fmt.Sprintf("%d", p.AffectedUsers),
		"rescued_ratio":  fmt.Sprintf("%.2f", p.RescuedRatio),
		"phenomenon_id":  p.ID,
	}
	genURL := strings.TrimRight(baseURL, "/") + "/?phenomenon=" + p.ID
	if baseURL == "" {
		genURL = ""
	}
	return ports.Notification{
		OutboxID:      fmt.Sprintf("ob_%s_%d", p.EpisodeID, seq),
		PhenomenonID:  p.ID,
		EpisodeID:     p.EpisodeID,
		Sequence:      seq,
		Status:        st,
		AlertName:     alertName,
		Severity:      severity,
		StartsAt:      startsAt,
		EndsAt:        endsAt,
		Labels:        labels,
		Annotations:   annotations,
		GeneratorURL:  genURL,
		Headline:      p.Headline,
		Summary:       p.Summary,
		AffectedUsers: p.AffectedUsers,
		FailureRatio:  p.FailureRatio,
	}
}

// SreNautixNotifier posts standard generic-webhook payloads to SreNautix (/v1/ingest/<source>).
type SreNautixNotifier struct {
	cfg    config.SreNautixConfig
	client *http.Client
}

func NewSreNautixNotifier(cfg config.SreNautixConfig) *SreNautixNotifier {
	return &SreNautixNotifier{
		cfg:    cfg,
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

func (n *SreNautixNotifier) Channel() string { return "srenautix" }

type sreNautixPayload struct {
	Alerts []sreNautixAlert `json:"alerts"`
}

type sreNautixAlert struct {
	AlertName    string            `json:"alertname"`
	Status       string            `json:"status"`
	StartsAt     string            `json:"starts_at"`
	EndsAt       *string           `json:"ends_at"`
	Severity     string            `json:"severity"`
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	GeneratorURL string            `json:"generator_url,omitempty"`
}

func (n *SreNautixNotifier) Send(ctx context.Context, msg ports.Notification) (ports.DeliveryReceipt, error) {
	if !n.cfg.Enabled || strings.TrimSpace(n.cfg.WebhookURL) == "" {
		return ports.DeliveryReceipt{StatusCode: 200}, nil
	}
	var ends *string
	if msg.EndsAt != nil {
		s := msg.EndsAt.UTC().Format(time.RFC3339)
		ends = &s
	}
	payload := sreNautixPayload{
		Alerts: []sreNautixAlert{{
			AlertName:    msg.AlertName,
			Status:       msg.Status,
			StartsAt:     msg.StartsAt.UTC().Format(time.RFC3339),
			EndsAt:       ends,
			Severity:     msg.Severity,
			Labels:       msg.Labels,
			Annotations:  msg.Annotations,
			GeneratorURL: msg.GeneratorURL,
		}},
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.cfg.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return ports.DeliveryReceipt{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if n.cfg.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+n.cfg.BearerToken)
	}
	resp, err := n.client.Do(req)
	if err != nil {
		return ports.DeliveryReceipt{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	rec := ports.DeliveryReceipt{StatusCode: resp.StatusCode, Message: string(raw)}
	var parsed struct {
		Accepted int  `json:"accepted"`
		Dropped  int  `json:"dropped"`
		Degraded bool `json:"degraded"`
	}
	_ = json.Unmarshal(raw, &parsed)
	rec.Accepted = parsed.Accepted
	rec.Dropped = parsed.Dropped
	rec.Degraded = parsed.Degraded || resp.StatusCode == http.StatusAccepted

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		return rec, fmt.Errorf("srenautix webhook http %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return rec, nil
}

// TelegramNotifier sends concise alert briefs to an operator Telegram chat.
type TelegramNotifier struct {
	cfg    config.TelegramConfig
	client *http.Client
}

func NewTelegramNotifier(cfg config.TelegramConfig) *TelegramNotifier {
	return &TelegramNotifier{cfg: cfg, client: &http.Client{Timeout: 10 * time.Second}}
}

func (n *TelegramNotifier) Channel() string { return "telegram" }

func (n *TelegramNotifier) Send(ctx context.Context, msg ports.Notification) (ports.DeliveryReceipt, error) {
	if !n.cfg.Enabled || n.cfg.BotToken == "" || n.cfg.ChatID == "" {
		return ports.DeliveryReceipt{StatusCode: 200}, nil
	}
	icon := "🔴"
	if msg.Status == "resolved" {
		icon = "✅"
	} else if msg.Severity == "warning" {
		icon = "🟠"
	}
	text := fmt.Sprintf("%s [GatePulse · %s]\n%s\n\n%s", icon, strings.ToUpper(msg.Status), msg.Headline, msg.Summary)
	if msg.GeneratorURL != "" {
		text += "\n\n查看详情: " + msg.GeneratorURL
	}
	body, _ := json.Marshal(map[string]any{
		"chat_id":                  n.cfg.ChatID,
		"text":                     text,
		"disable_web_page_preview": true,
	})
	apiBase := strings.TrimRight(n.cfg.APIBase, "/")
	if apiBase == "" {
		apiBase = "https://api.telegram.org"
	}
	u := fmt.Sprintf("%s/bot%s/sendMessage", apiBase, n.cfg.BotToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return ports.DeliveryReceipt{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.client.Do(req)
	if err != nil {
		return ports.DeliveryReceipt{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return ports.DeliveryReceipt{StatusCode: resp.StatusCode}, fmt.Errorf("telegram http %d: %s", resp.StatusCode, string(b))
	}
	return ports.DeliveryReceipt{StatusCode: resp.StatusCode, Accepted: 1}, nil
}

// GenericWebhookNotifier delivers JSON notifications to Feishu/DingTalk/custom webhooks.
type GenericWebhookNotifier struct {
	cfg    config.WebhookConfig
	client *http.Client
}

func NewGenericWebhookNotifier(cfg config.WebhookConfig) *GenericWebhookNotifier {
	return &GenericWebhookNotifier{cfg: cfg, client: &http.Client{Timeout: 10 * time.Second}}
}

func (n *GenericWebhookNotifier) Channel() string { return "webhook" }

func (n *GenericWebhookNotifier) Send(ctx context.Context, msg ports.Notification) (ports.DeliveryReceipt, error) {
	if !n.cfg.Enabled || n.cfg.URL == "" {
		return ports.DeliveryReceipt{StatusCode: 200}, nil
	}
	body, _ := json.Marshal(msg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return ports.DeliveryReceipt{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if n.cfg.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+n.cfg.BearerToken)
	}
	for k, v := range n.cfg.Headers {
		req.Header.Set(k, v)
	}
	resp, err := n.client.Do(req)
	if err != nil {
		return ports.DeliveryReceipt{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return ports.DeliveryReceipt{StatusCode: resp.StatusCode}, fmt.Errorf("webhook http %d", resp.StatusCode)
	}
	return ports.DeliveryReceipt{StatusCode: resp.StatusCode, Accepted: 1}, nil
}

// Dispatcher processes the ordered per-episode notification outbox safely.
type Dispatcher struct {
	store     ports.Store
	notifiers map[string]ports.Notifier
}

func NewDispatcher(store ports.Store, notifiers ...ports.Notifier) *Dispatcher {
	m := make(map[string]ports.Notifier)
	for _, n := range notifiers {
		if n != nil {
			m[n.Channel()] = n
		}
	}
	return &Dispatcher{store: store, notifiers: m}
}

func (d *Dispatcher) Enqueue(ctx context.Context, p domain.Phenomenon, seq int, status, baseURL string) error {
	msg := BuildNotification(p, seq, status, baseURL)
	raw, _ := json.Marshal(msg)
	now := time.Now().UTC()
	for ch := range d.notifiers {
		if status == "resolved" {
			// Prevent stale firing retries from reopening a resolved episode in SreNautix.
			_ = d.store.DropStaleFiringOutbox(ctx, p.EpisodeID, ch, seq)
		}
		if err := d.store.EnqueueOutbox(ctx, ports.OutboxItem{
			ID:          fmt.Sprintf("%s_%s_%d", p.EpisodeID, ch, seq),
			EpisodeID:   p.EpisodeID,
			Channel:     ch,
			Sequence:    seq,
			Status:      "pending",
			PayloadJSON: string(raw),
			NextAttempt: now,
			CreatedAt:   now,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (d *Dispatcher) FlushDue(ctx context.Context, now time.Time) {
	items, err := d.store.ListDueOutbox(ctx, now, 30)
	if err != nil {
		return
	}
	blocked := make(map[string]bool) // strict per-(episode, channel) ordering
	for _, it := range items {
		key := it.EpisodeID + "|" + it.Channel
		if blocked[key] {
			continue
		}
		n, ok := d.notifiers[it.Channel]
		if !ok {
			_ = d.store.MarkOutboxResult(ctx, it.ID, "dropped", "channel disabled", now)
			continue
		}
		var msg ports.Notification
		if err := json.Unmarshal([]byte(it.PayloadJSON), &msg); err != nil {
			_ = d.store.MarkOutboxResult(ctx, it.ID, "failed", "corrupt payload", now)
			continue
		}
		rec, err := n.Send(ctx, msg)
		if err != nil {
			blocked[key] = true
			status := "pending"
			if it.Attempts >= 4 {
				status = "failed"
			}
			backoff := time.Duration(1<<min(it.Attempts, 4)) * 30 * time.Second
			_ = d.store.MarkOutboxResult(ctx, it.ID, status, err.Error(), now.Add(backoff))
			continue
		}
		st := "sent"
		if rec.Degraded {
			st = "degraded"
		}
		_ = d.store.MarkOutboxResult(ctx, it.ID, st, rec.Message, now)
	}
}
