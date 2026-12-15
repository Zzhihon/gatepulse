package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/notify"
	"github.com/Zzhihon/gatepulse/internal/ports"
	"github.com/Zzhihon/gatepulse/internal/store/sqlite"
)

type scriptedGateway struct {
	id      string
	mu      sync.Mutex
	traffic func(w domain.Window) []domain.TrafficBucket
	supply  domain.SupplySnapshot
}

func (g *scriptedGateway) ID() string { return g.id }
func (g *scriptedGateway) Capabilities(context.Context) (ports.Capabilities, error) {
	return ports.Capabilities{RequestHealth: true, AttemptHealth: true, DistinctUsers: true}, nil
}
func (g *scriptedGateway) Traffic(_ context.Context, w domain.Window) ([]domain.TrafficBucket, error) {
	g.mu.Lock()
	fn := g.traffic
	g.mu.Unlock()
	if fn == nil {
		return nil, nil
	}
	return fn(w), nil
}
func (g *scriptedGateway) TopUsers(context.Context, domain.Window) ([]domain.UserErrorEntry, error) {
	return nil, nil
}
func (g *scriptedGateway) Supply(context.Context) (domain.SupplySnapshot, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.supply, nil
}
func (g *scriptedGateway) ErrorSummary(context.Context, domain.Window) ([]domain.ErrorSignature, error) {
	return nil, nil
}

type scriptedFastMetrics struct {
	mu sync.Mutex
	ev domain.MetricEvidence
}

func (m *scriptedFastMetrics) Evidence(context.Context, domain.EntityRef, domain.Window) (domain.MetricEvidence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ev, nil
}

func (m *scriptedFastMetrics) FastPrecursors(context.Context) (domain.MetricEvidence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ev, nil
}

// TestTwoTierTelegramLifecycleAntiZombieAndFamilyDedup validates:
// 1. Retiring 43 stale 28h zombies sends ZERO resolved notifications.
// 2. Yellow precursor (17:36) -> Red escalation (17:40, bypassing 15m cooldown) -> Green resolved (18:01)
//    lifecycle delivers exact Chinese plain-text Telegram messages with sanitized PublicDraft on Red.
// 3. Family-first dedup suppresses child provider/model spam for the same family.
// 4. Per-key cooldown suppresses duplicate Yellow alerts within 15m.
func TestTwoTierTelegramLifecycleAntiZombieAndFamilyDedup(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ew.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Mock Telegram Bot API
	var tgMu sync.Mutex
	var tgMessages []string
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			ChatID string `json:"chat_id"`
			Text   string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		tgMu.Lock()
		tgMessages = append(tgMessages, payload.Text)
		tgMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer tgSrv.Close()

	t1736 := time.Date(2026, 12, 15, 17, 36, 0, 0, time.UTC)
	histBase10s := []int64{0, 0, 0, 0, 0, 20, 80, 0, 0, 0}  // ~9.7s
	histSpike35s := []int64{0, 0, 0, 0, 0, 0, 20, 74, 6, 0} // 35.0s

	// Seed 43 stale 28h zombies with ZERO prior outbox rows
	for i := 0; i < 43; i++ {
		fp := domain.PhenomenonFingerprint("cchp-prod", "provider", fmt.Sprintf("prov-stale-%02d", i), "glm-5", "upstream_availability")
		if err := st.UpsertPhenomenon(ctx, domain.Phenomenon{
			ID: fmt.Sprintf("ph_zombie_%02d", i), Fingerprint: fp, EpisodeID: fmt.Sprintf("ep_zombie_%02d", i),
			SourceID: "cchp-prod", EntityKind: "provider", EntityRef: fmt.Sprintf("prov-stale-%02d", i),
			EntityDisplay: fmt.Sprintf("glm-5 @ stale-%02d", i), ModelRef: "glm-5", ProviderRef: fmt.Sprintf("prov-stale-%02d", i),
			Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseProviderOutage, Confidence: domain.ConfidenceSuspected,
			AffectedUsers: 5, FailedRequests: 25, FailureRatio: 0.60,
			OpenedAt: t1736.Add(-28 * time.Hour), UpdatedAt: t1736.Add(-28 * time.Hour),
		}); err != nil {
			t.Fatalf("seed zombie %d: %v", i, err)
		}
	}

	// Seed 25m healthy baseline [17:06, 17:31) in store so 35m TTFT baseline is present immediately
	var baseBuckets []domain.TrafficBucket
	for m := 30; m >= 6; m-- {
		ts := t1736.Add(-time.Duration(m) * time.Minute)
		baseBuckets = append(baseBuckets,
			domain.TrafficBucket{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "all",
				Eligible: 25, Succeeded: 25, Failed: 0,
				TTFTHistogram: histBase10s, LatencyHistogram: histBase10s,
			},
			domain.TrafficBucket{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-cm",
				Eligible: 12, Succeeded: 12, Failed: 0,
				TTFTHistogram: histBase10s, LatencyHistogram: histBase10s,
			},
			domain.TrafficBucket{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-routex",
				Eligible: 13, Succeeded: 13, Failed: 0,
				TTFTHistogram: histBase10s, LatencyHistogram: histBase10s,
			},
		)
	}
	if err := st.UpsertTrafficBuckets1m(ctx, baseBuckets); err != nil {
		t.Fatalf("seed baseline buckets: %v", err)
	}

	gw := &scriptedGateway{
		id: "cchp-prod",
		supply: domain.SupplySnapshot{
			SourceID: "cchp-prod", CollectedAt: t1736,
			Providers: []domain.SupplyProvider{
				{ProviderRef: "prov-cm", ProviderName: "聪明API", ProviderEnabled: true},
				{ProviderRef: "prov-routex", ProviderName: "routex", ProviderEnabled: true},
			},
			Keys: []domain.SupplyKeyState{
				{ProviderRef: "prov-cm", ProviderName: "聪明API", ProviderEnabled: true, KeyRef: "k-cm", KeyName: "cm-01", Status: "active"},
				{ProviderRef: "prov-routex", ProviderName: "routex", ProviderEnabled: true, KeyRef: "k-rx", KeyName: "rx-01", Status: "active"},
			},
		},
	}
	met := &scriptedFastMetrics{}

	cfg := config.Default()
	cfg.Gateway.Type = "cchp"
	cfg.PublicStatus.Enabled = false
	cfg.Server.PublicBaseURL = "https://pulse.example.test"
	cfg.Notify.CooldownMinutes = 15
	cfg.Notify.MinAffectedUsers = 3
	cfg.Notify.PushPrecursors = true
	cfg.Notify.Telegram = config.TelegramConfig{
		Enabled:  true,
		BotToken: "test-bot-token",
		ChatID:   "-100999",
		APIBase:  tgSrv.URL,
	}

	tgNotifier := notify.NewTelegramNotifier(cfg.Notify.Telegram)
	disp := notify.NewDispatcher(st, tgNotifier)
	runner := NewRunner(cfg, gw, met, nil, st, nil, disp, nil)

	// --- Phase A (17:36): Healthy traffic -> retires all 43 zombies with ZERO Telegram messages ---
	gw.traffic = func(w domain.Window) []domain.TrafficBucket {
		ts := w.To.Add(-time.Minute)
		return []domain.TrafficBucket{
			{SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "all", Eligible: 30, Succeeded: 30, TTFTHistogram: histBase10s, LatencyHistogram: histBase10s},
			{SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider, OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-cm", Eligible: 15, Succeeded: 15, TTFTHistogram: histBase10s, LatencyHistogram: histBase10s},
			{SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider, OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-routex", Eligible: 15, Succeeded: 15, TTFTHistogram: histBase10s, LatencyHistogram: histBase10s},
		}
	}
	met.ev = domain.MetricEvidence{Available: true}
	runner.RunOnce(ctx, t1736)

	tgMu.Lock()
	if len(tgMessages) != 0 {
		t.Fatalf("retiring 43 never-fired zombies MUST send ZERO Telegram messages, got %d: %v", len(tgMessages), tgMessages)
	}
	tgMu.Unlock()

	activeAfterRetire, _ := st.ListPhenomena(ctx, false, 100)
	if len(activeAfterRetire) != 0 {
		t.Fatalf("expected all 43 stale zombies retired on first tick, still active=%d", len(activeAfterRetire))
	}

	// --- Phase B (17:37 & 17:38): Yellow Precursor (TTFT 35s + 8% fail + VM cooldowns) ---
	// Both GPT family precursor AND prov-cm latency precursor trigger; family-first dedup MUST send ONLY 1 Yellow message!
	t1737 := t1736.Add(time.Minute)
	gw.traffic = func(w domain.Window) []domain.TrafficBucket {
		ts := w.To.Add(-time.Minute)
		return []domain.TrafficBucket{
			{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "all",
				Eligible: 50, Succeeded: 43, Failed: 7, AffectedUsers: 2, TimedOut: 7,
				TTFTHistogram: histSpike35s, LatencyHistogram: histSpike35s,
			},
			{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-cm",
				Eligible: 25, Succeeded: 20, Failed: 5, AffectedUsers: 2, TimedOut: 5,
				TTFTHistogram: histSpike35s, LatencyHistogram: histSpike35s,
			},
			{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-routex",
				Eligible: 25, Succeeded: 23, Failed: 2, AffectedUsers: 1,
				TTFTHistogram: histBase10s, LatencyHistogram: histBase10s,
			},
		}
	}
	met.ev = domain.MetricEvidence{
		Available:       true,
		CooldownBurst3m: 5,
		CooldownsByProvider: map[string]int64{
			"prov-cm":     3,
			"prov-routex": 2,
		},
	}
	runner.RunOnce(ctx, t1737)
	runner.RunOnce(ctx, t1737.Add(time.Minute))
	// Ticks 1-2 are below 3-minute sustained hold: must NOT push yet (eliminates 1-2m transient jitter)
	tgMu.Lock()
	if len(tgMessages) != 0 {
		t.Fatalf("expected 3-tick anti-jitter hold to suppress 1-2 tick Yellow push, got %d: %v", len(tgMessages), tgMessages)
	}
	tgMu.Unlock()

	// Sustained across tick 3 (ConsecutiveAbnormal == 3): MUST fire exactly 1 Yellow message!
	runner.RunOnce(ctx, t1737.Add(2*time.Minute))
	// Repeat 1 minute later (still Yellow): MUST NOT spam a duplicate Yellow message!
	runner.RunOnce(ctx, t1737.Add(3*time.Minute))

	tgMu.Lock()
	if len(tgMessages) != 1 {
		t.Fatalf("expected exactly 1 Yellow precursor message (family-first dedup + once per episode), got %d: %v", len(tgMessages), tgMessages)
	}
	yellowMsg := tgMessages[0]
	tgMu.Unlock()
	if !strings.Contains(yellowMsg, "🟡 [GatePulse 早鸟预警 · 先兆]") || !strings.Contains(yellowMsg, "GPT 全系") || !strings.Contains(yellowMsg, "https://pulse.example.test/?phenomenon=") {
		t.Fatalf("unexpected Yellow Telegram message format: %q", yellowMsg)
	}
	if !runner.LatestFastMetrics().Available || runner.LatestFastMetrics().CooldownBurst3m != 5 {
		t.Fatalf("expected LatestFastMetrics cached on runner, got %+v", runner.LatestFastMetrics())
	}

	// --- Phase C (17:40 — only 3m later, inside 15m cooldown!): Escalation to Red (20002 exhausted=18) ---
	// Escalation Yellow -> Red MUST bypass cooldown and suppress child gpt-5.4 / prov-cm / prov-routex pushes!
	t1740 := t1736.Add(5 * time.Minute)
	gw.traffic = func(w domain.Window) []domain.TrafficBucket {
		ts := w.To.Add(-time.Minute)
		return []domain.TrafficBucket{
			{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "all",
				Eligible: 30, Succeeded: 8, Failed: 22, Exhausted: 18,
				AffectedUsers: 4, AffectedOrgs: 2, TimedOut: 12, AuthFailed: 10,
				TTFTHistogram: histSpike35s, LatencyHistogram: histSpike35s,
			},
			{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-cm",
				Eligible: 16, Succeeded: 2, Failed: 14, AffectedUsers: 3, TimedOut: 14,
			},
			{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-routex",
				Eligible: 14, Succeeded: 2, Failed: 12, AffectedUsers: 3, AuthFailed: 12,
			},
		}
	}
	met.ev = domain.MetricEvidence{
		Available:        true,
		ExhaustedBurst2m: 18,
		CooldownBurst3m:  7,
		CooldownsByProvider: map[string]int64{
			"prov-cm":     4,
			"prov-routex": 3,
		},
	}
	runner.RunOnce(ctx, t1740)
	// Next minute still Red -> MUST NOT duplicate Red message
	runner.RunOnce(ctx, t1740.Add(time.Minute))

	tgMu.Lock()
	if len(tgMessages) != 2 {
		t.Fatalf("expected exactly 2 Telegram messages after Yellow->Red escalation (family dedup suppressing child spam), got %d: %v", len(tgMessages), tgMessages)
	}
	redMsg := tgMessages[1]
	tgMu.Unlock()
	if !strings.Contains(redMsg, "🔴 [GatePulse 穿透告警 · 影响用户]") ||
		!strings.Contains(redMsg, "📋 可直接转发群公告（已脱敏）：") ||
		!strings.Contains(redMsg, "GPT 系列模型") {
		t.Fatalf("unexpected Red Telegram message format: %q", redMsg)
	}
	if strings.Contains(redMsg, "聪明API") || strings.Contains(redMsg, "routex") {
		t.Fatalf("Red family Telegram message should not leak internal provider names in public draft: %q", redMsg)
	}

	// --- Phase D (17:46..17:56): Traffic recovers cleanly across 5 healthy windows -> sends Green Resolved! ---
	gw.traffic = func(w domain.Window) []domain.TrafficBucket {
		ts := w.To.Add(-time.Minute)
		return []domain.TrafficBucket{
			{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "all",
				Eligible: 40, Succeeded: 40, Failed: 0, Exhausted: 0,
				TTFTHistogram: histBase10s, LatencyHistogram: histBase10s,
			},
			{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-cm",
				Eligible: 20, Succeeded: 20, Failed: 0,
				TTFTHistogram: histBase10s, LatencyHistogram: histBase10s,
			},
			{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-routex",
				Eligible: 20, Succeeded: 20, Failed: 0,
				TTFTHistogram: histBase10s, LatencyHistogram: histBase10s,
			},
		}
	}
	met.ev = domain.MetricEvidence{Available: true}
	// Run enough 1m ticks past the 5m sliding window so 5 consecutive healthy windows complete recovery
	tRecStart := t1740.Add(6 * time.Minute)
	for i := 0; i < 6; i++ {
		runner.RunOnce(ctx, tRecStart.Add(time.Duration(i)*time.Minute))
	}

	tgMu.Lock()
	if len(tgMessages) != 3 {
		t.Fatalf("expected exactly 3 Telegram messages (Yellow -> Red -> Resolved), got %d: %v", len(tgMessages), tgMessages)
	}
	resolvedMsg := tgMessages[2]
	tgMu.Unlock()
	if !strings.Contains(resolvedMsg, "✅ [GatePulse 已恢复]") ||
		!strings.Contains(resolvedMsg, "持续约 ") ||
		!strings.Contains(resolvedMsg, "查看复盘: https://pulse.example.test/?phenomenon=") {
		t.Fatalf("unexpected Resolved Telegram message format: %q", resolvedMsg)
	}

	// Verify LastSentOutbox recorded the latest Telegram push cleanly
	lastSent, err := st.LastSentOutbox(ctx, "telegram")
	if err != nil || lastSent == nil || lastSent.Sequence != 3 || lastSent.Status != "sent" {
		t.Fatalf("expected LastSentOutbox seq=3 sent, got %+v err=%v", lastSent, err)
	}

	// --- Phase E: Cooldown verification — a brand-new Yellow precursor within 15m of last push MUST be suppressed ---
	tFlap := tRecStart.Add(7 * time.Minute) // still inside 15m cooldown from 17:40 Red push!
	gw.traffic = func(w domain.Window) []domain.TrafficBucket {
		ts := w.To.Add(-time.Minute)
		return []domain.TrafficBucket{
			{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainRequestModel,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "all",
				Eligible: 40, Succeeded: 37, Failed: 3, AffectedUsers: 2, TimedOut: 3,
				TTFTHistogram: histSpike35s, LatencyHistogram: histSpike35s,
			},
			{
				SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider,
				OrgRef: "all", ModelRef: "gpt-5.4", ProviderRef: "prov-cm",
				Eligible: 20, Succeeded: 18, Failed: 2,
				TTFTHistogram: histSpike35s, LatencyHistogram: histSpike35s,
			},
		}
	}
	runner.RunOnce(ctx, tFlap)
	tgMu.Lock()
	if len(tgMessages) != 3 {
		t.Fatalf("expected cooldown to suppress rapid Yellow re-fire within 15m, got %d messages: %v", len(tgMessages), tgMessages)
	}
	tgMu.Unlock()

	// --- Phase F: Confirmed child balance/quota fact with active traffic pushes concise Yellow (not scary Red outage) ---
	tConfirmed := tFlap.Add(time.Minute)
	balChecked := tConfirmed.Add(-time.Minute)
	gw.mu.Lock()
	gw.supply.Keys = append(gw.supply.Keys, domain.SupplyKeyState{
		ProviderRef: "prov-cm", ProviderName: "聪明API", ProviderEnabled: true,
		KeyRef: "k-cm-zero", KeyName: "cm-zero-01", Status: "active",
		BalanceStatus: "ok", BalanceAmount: "0.00", BalanceUnit: "USD", BalanceCheckedAt: &balChecked,
		ActiveSuppressionReason: "balance_exhausted",
	})
	gw.mu.Unlock()
	runner.RunOnce(ctx, tConfirmed)
	tgMu.Lock()
	if len(tgMessages) != 4 || !strings.Contains(tgMessages[3], "余额耗尽") || !strings.Contains(tgMessages[3], "🟡") {
		t.Fatalf("expected confirmed child balance_exhausted to push concise Yellow warning, got %d messages: %v", len(tgMessages), tgMessages)
	}
	tgMu.Unlock()
}

// TestAntiOverloadPushGates validates that low-impact noise (1-user blips, failover-rescued channels,
// standalone provider latency, and storms exceeding max_pushes_per_hour) never overload Telegram.
func TestAntiOverloadPushGates(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "overload.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	var tgMu sync.Mutex
	var tgMessages []string
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		tgMu.Lock()
		tgMessages = append(tgMessages, payload.Text)
		tgMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer tgSrv.Close()

	cfg := config.Default()
	cfg.Gateway.Type = "cchp"
	cfg.PublicStatus.Enabled = false
	cfg.Notify.CooldownMinutes = 30
	cfg.Notify.MinAffectedUsers = 3
	cfg.Notify.MaxPushesPerHour = 2
	cfg.Notify.PushPrecursors = true
	cfg.Notify.Telegram = config.TelegramConfig{Enabled: true, BotToken: "tok", ChatID: "-100", APIBase: tgSrv.URL}

	disp := notify.NewDispatcher(st, notify.NewTelegramNotifier(cfg.Notify.Telegram))
	runner := NewRunner(cfg, &scriptedGateway{id: "cchp-prod"}, nil, nil, st, nil, disp, nil)
	now := time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC)

	// 1. Single-user 15-failure blip -> MUST NOT push
	runner.enqueuePushIfEligible(ctx, domain.Phenomenon{
		ID: "p1", Fingerprint: "fp1", EpisodeID: "ep1", EntityKind: "provider", EntityRef: "prov-1",
		ModelRef: "gpt-6.3", Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseProviderOutage,
		EligibleRequests: 25, FailedRequests: 15, FailureRatio: 0.60, AffectedUsers: 1,
		ConsecutiveAbnormal: 4, OpenedAt: now, UpdatedAt: now,
	}, map[string]bool{}, now)

	// 2. Failover-rescued provider outage (users protected) -> MUST NOT push
	runner.enqueuePushIfEligible(ctx, domain.Phenomenon{
		ID: "p2", Fingerprint: "fp2", EpisodeID: "ep2", EntityKind: "provider", EntityRef: "prov-2",
		ModelRef: "gpt-6.3", Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseProviderOutage,
		FailoverRescue: true, RescuedRatio: 0.95,
		EligibleRequests: 40, FailedRequests: 30, FailureRatio: 0.75, AffectedUsers: 5,
		ConsecutiveAbnormal: 4, OpenedAt: now, UpdatedAt: now,
	}, map[string]bool{}, now)

	// 3. Standalone provider latency spike -> MUST NOT push
	runner.enqueuePushIfEligible(ctx, domain.Phenomenon{
		ID: "p3", Fingerprint: "fp3", EpisodeID: "ep3", EntityKind: "provider", EntityRef: "prov-3",
		ModelRef: "gpt-6.3", Lifecycle: domain.LifecycleEmerging, Cause: domain.CauseLatencyDegradation,
		EligibleRequests: 40, FailedRequests: 2, FailureRatio: 0.05, AffectedUsers: 3, P95TTFTMs: 45000,
		Evidence: []domain.EvidenceItem{{Code: "latency_ttft_slope", Passed: true, MetricV: 3.5}},
		ConsecutiveAbnormal: 4, OpenedAt: now, UpdatedAt: now,
	}, map[string]bool{}, now)

	disp.FlushDue(ctx, now)
	tgMu.Lock()
	if len(tgMessages) != 0 {
		t.Fatalf("expected 0 Telegram pushes for single-user / rescued / standalone latency noise, got %d: %v", len(tgMessages), tgMessages)
	}
	tgMu.Unlock()

	// 4. Global hourly cap (MaxPushesPerHour=2): 3 distinct family Yellow precursors -> only first 2 fire!
	for i, fam := range []string{"GPT", "Claude", "Gemini"} {
		runner.enqueuePushIfEligible(ctx, domain.Phenomenon{
			ID: fmt.Sprintf("pf_%d", i), Fingerprint: fmt.Sprintf("fpf_%d", i), EpisodeID: fmt.Sprintf("epf_%d", i),
			EntityKind: "family", EntityRef: fam, EntityDisplay: fam + " 全系", Family: fam,
			Lifecycle: domain.LifecycleEmerging, Cause: domain.CauseFamilyPrecursor,
			EligibleRequests: 50, FailedRequests: 10, FailureRatio: 0.20, AffectedUsers: 3,
			ConsecutiveAbnormal: 3, OpenedAt: now, UpdatedAt: now,
		}, map[string]bool{}, now)
	}
	disp.FlushDue(ctx, now)
	tgMu.Lock()
	if len(tgMessages) != 2 {
		t.Fatalf("expected global hourly cap (2/hr) to limit Yellow firing pushes to 2, got %d: %v", len(tgMessages), tgMessages)
	}
	tgMu.Unlock()

	// Resolved for epf_0 MUST still be allowed even when hourly firing cap is full!
	resAt := now.Add(5 * time.Minute)
	runner.enqueuePushIfEligible(ctx, domain.Phenomenon{
		ID: "pf_0", Fingerprint: "fpf_0", EpisodeID: "epf_0",
		EntityKind: "family", EntityRef: "GPT", EntityDisplay: "GPT 全系", Family: "GPT",
		Lifecycle: domain.LifecycleResolved, Cause: domain.CauseFamilyPrecursor,
		OpenedAt: now, UpdatedAt: resAt, ResolvedAt: &resAt,
	}, map[string]bool{}, resAt)
	disp.FlushDue(ctx, resAt)
	tgMu.Lock()
	if len(tgMessages) != 3 || !strings.Contains(tgMessages[2], "✅") {
		t.Fatalf("expected Resolved notification to bypass hourly firing cap, got %d: %v", len(tgMessages), tgMessages)
	}
	tgMu.Unlock()
}

// TestDefaultPushPrecursorsDisabledOnlySendsRedAndResolved verifies that by default
// (PushPrecursors=false), Yellow precursors (e.g. GLM 0%-fail P95 37.5s TTFT jump or
// balance warnings) stay dashboard-only and NEVER buzz Telegram, while true Red
// user-impacting outages still deliver Red + Resolved.
func TestDefaultPushPrecursorsDisabledOnlySendsRedAndResolved(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "red_only.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	var tgMu sync.Mutex
	var tgMessages []string
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		tgMu.Lock()
		tgMessages = append(tgMessages, payload.Text)
		tgMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer tgSrv.Close()

	cfg := config.Default() // PushPrecursors defaults to false
	if cfg.Notify.PushPrecursors {
		t.Fatalf("expected Notify.PushPrecursors default to be false")
	}
	cfg.Gateway.Type = "cchp"
	cfg.PublicStatus.Enabled = false
	cfg.Notify.Telegram = config.TelegramConfig{Enabled: true, BotToken: "tok", ChatID: "-100", APIBase: tgSrv.URL}

	disp := notify.NewDispatcher(st, notify.NewTelegramNotifier(cfg.Notify.Telegram))
	runner := NewRunner(cfg, &scriptedGateway{id: "cchp-prod"}, nil, nil, st, nil, disp, nil)
	now := time.Date(2026, 12, 15, 15, 39, 0, 0, time.UTC)

	// 1. Yellow GLM TTFT spike (0% fail, 37.5s, 4.2x) -> MUST NOT push
	runner.enqueuePushIfEligible(ctx, domain.Phenomenon{
		ID: "py1", Fingerprint: "fpy1", EpisodeID: "epy1",
		EntityKind: "family", EntityRef: "GLM", EntityDisplay: "GLM 全系", Family: "GLM",
		Lifecycle: domain.LifecycleEmerging, Cause: domain.CauseFamilyPrecursor,
		EligibleRequests: 30, FailedRequests: 0, FailureRatio: 0, P95TTFTMs: 37500,
		Evidence: []domain.EvidenceItem{{Code: "family_ttft_slope", Passed: true, MetricV: 4.2}},
		ConsecutiveAbnormal: 4, OpenedAt: now, UpdatedAt: now,
	}, map[string]bool{}, now)

	// 2. Yellow family failure precursor -> MUST NOT push
	runner.enqueuePushIfEligible(ctx, domain.Phenomenon{
		ID: "py2", Fingerprint: "fpy2", EpisodeID: "epy2",
		EntityKind: "family", EntityRef: "GPT", EntityDisplay: "GPT 全系", Family: "GPT",
		Lifecycle: domain.LifecycleEmerging, Cause: domain.CauseFamilyPrecursor,
		EligibleRequests: 60, FailedRequests: 10, FailureRatio: 0.167, AffectedUsers: 3,
		ConsecutiveAbnormal: 4, OpenedAt: now, UpdatedAt: now,
	}, map[string]bool{}, now)

	disp.FlushDue(ctx, now)
	tgMu.Lock()
	if len(tgMessages) != 0 {
		t.Fatalf("expected ZERO Yellow Telegram pushes when PushPrecursors=false, got %d: %v", len(tgMessages), tgMessages)
	}
	tgMu.Unlock()

	// 3. Real Red Critical family outage -> MUST push Red + Resolved
	runner.enqueuePushIfEligible(ctx, domain.Phenomenon{
		ID: "pr1", Fingerprint: "fpr1", EpisodeID: "epr1",
		EntityKind: "family", EntityRef: "GPT", EntityDisplay: "GPT 全系", Family: "GPT",
		Lifecycle: domain.LifecycleDegraded, Cause: domain.CauseFamilyOutage,
		EligibleRequests: 80, FailedRequests: 42, FailureRatio: 0.525, AffectedUsers: 5,
		ConsecutiveAbnormal: 2, OpenedAt: now, UpdatedAt: now,
		PublicDraft: "【服务状态同步】监测到 GPT 系列模型存在上游波动。",
	}, map[string]bool{"GPT": true}, now)
	disp.FlushDue(ctx, now)

	resAt := now.Add(6 * time.Minute)
	runner.enqueuePushIfEligible(ctx, domain.Phenomenon{
		ID: "pr1", Fingerprint: "fpr1", EpisodeID: "epr1",
		EntityKind: "family", EntityRef: "GPT", EntityDisplay: "GPT 全系", Family: "GPT",
		Lifecycle: domain.LifecycleResolved, Cause: domain.CauseFamilyOutage,
		OpenedAt: now, UpdatedAt: resAt, ResolvedAt: &resAt,
	}, map[string]bool{}, resAt)
	disp.FlushDue(ctx, resAt)

	tgMu.Lock()
	defer tgMu.Unlock()
	if len(tgMessages) != 2 || !strings.Contains(tgMessages[0], "🔴") || !strings.Contains(tgMessages[1], "✅") {
		t.Fatalf("expected exactly Red + Resolved pushes, got %d: %v", len(tgMessages), tgMessages)
	}
}

// TestZeroFailureLowTrafficNoTelegramPush reproduces the 2026-12-15 21:10-21:13 live false alarms
// (Gemini 0/4 & 0/8 with 60s thinking latency, Claude 0/14 with a paused backup key) and verifies
// GatePulse emits ZERO Telegram notifications.
func TestZeroFailureLowTrafficNoTelegramPush(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "no_fp.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	var tgMu sync.Mutex
	var tgMessages []string
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		tgMu.Lock()
		tgMessages = append(tgMessages, payload.Text)
		tgMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer tgSrv.Close()

	now := time.Date(2026, 12, 15, 13, 13, 0, 0, time.UTC)
	pausedAt := now.Add(-2 * time.Hour)
	histThinking60s := []int64{0, 0, 0, 0, 0, 0, 0, 10, 70, 20} // ~50-60s normal thinking latency

	gw := &scriptedGateway{
		id: "cchp-prod",
		supply: domain.SupplySnapshot{
			SourceID: "cchp-prod", CollectedAt: now,
			Keys: []domain.SupplyKeyState{
				// Each provider has 1 healthy active key + 1 paused backup key
				{ProviderRef: "prov-g1", ProviderName: "gem-1", ProviderEnabled: true, KeyRef: "kg1-ok", Status: "active"},
				{ProviderRef: "prov-g1", ProviderName: "gem-1", ProviderEnabled: true, KeyRef: "kg1-bak", Status: "active", UpstreamBalancePausedAt: &pausedAt},
				{ProviderRef: "prov-g2", ProviderName: "gem-2", ProviderEnabled: true, KeyRef: "kg2-ok", Status: "active"},
				{ProviderRef: "prov-g2", ProviderName: "gem-2", ProviderEnabled: true, KeyRef: "kg2-bak", Status: "disabled", ActiveSuppressionReason: "quota_exhausted"},
			},
		},
		traffic: func(w domain.Window) []domain.TrafficBucket {
			ts := w.To.Add(-time.Minute)
			return []domain.TrafficBucket{
				{SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainRequestModel, OrgRef: "all", ModelRef: "gemini-3.1-pro", ProviderRef: "all", Eligible: 4, Succeeded: 4, Failed: 0, TTFTHistogram: histThinking60s, LatencyHistogram: histThinking60s},
				{SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider, OrgRef: "all", ModelRef: "gemini-3.1-pro", ProviderRef: "prov-g1", Eligible: 2, Succeeded: 2, Failed: 0, TTFTHistogram: histThinking60s, LatencyHistogram: histThinking60s},
				{SourceID: "cchp-prod", BucketAt: ts, Grain: domain.GrainAttemptModelProvider, OrgRef: "all", ModelRef: "gemini-3.1-pro", ProviderRef: "prov-g2", Eligible: 2, Succeeded: 2, Failed: 0, TTFTHistogram: histThinking60s, LatencyHistogram: histThinking60s},
			}
		},
	}

	cfg := config.Default()
	cfg.Gateway.Type = "cchp"
	cfg.PublicStatus.Enabled = false
	cfg.Notify.Telegram = config.TelegramConfig{Enabled: true, BotToken: "tok", ChatID: "-100", APIBase: tgSrv.URL}
	disp := notify.NewDispatcher(st, notify.NewTelegramNotifier(cfg.Notify.Telegram))
	runner := NewRunner(cfg, gw, nil, nil, st, nil, disp, nil)

	for i := 0; i < 3; i++ {
		runner.RunOnce(ctx, now.Add(time.Duration(i)*time.Minute))
	}

	tgMu.Lock()
	defer tgMu.Unlock()
	if len(tgMessages) != 0 {
		t.Fatalf("expected ZERO Telegram alerts for 0%%-failure Gemini/backup-paused scenario, got %d: %v", len(tgMessages), tgMessages)
	}
}
