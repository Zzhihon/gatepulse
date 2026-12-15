package domain

import (
	"strings"
	"time"
)

// ModelFamily maps a raw model reference onto its canonical model-family name
// for supply-elasticity rollups and family-level early warning.
func ModelFamily(modelRef string) string {
	s := strings.ToLower(strings.TrimSpace(modelRef))
	if s == "" {
		return ""
	}
	base := s
	if idx := strings.LastIndex(s, "/"); idx >= 0 && idx+1 < len(s) {
		base = s[idx+1:]
	}
	switch {
	case strings.HasPrefix(base, "claude") || strings.Contains(s, "claude"):
		return "Claude"
	case strings.HasPrefix(base, "gemini") || strings.HasPrefix(base, "gemma") || strings.Contains(s, "gemini") || strings.Contains(s, "gemma"):
		return "Gemini"
	case strings.HasPrefix(base, "deepseek") || strings.Contains(s, "deepseek"):
		return "DeepSeek"
	case strings.HasPrefix(base, "kimi") || strings.HasPrefix(base, "moonshot") || strings.Contains(s, "kimi") || strings.Contains(s, "moonshot"):
		return "Kimi"
	case strings.HasPrefix(base, "glm") || strings.HasPrefix(base, "chatglm") || strings.Contains(s, "glm") || strings.Contains(s, "chatglm"):
		return "GLM"
	case strings.HasPrefix(base, "minimax") || strings.HasPrefix(base, "abab") || strings.Contains(s, "minimax") || strings.Contains(s, "abab"):
		return "MiniMax"
	case strings.HasPrefix(base, "qwen") || strings.HasPrefix(base, "qwq") || strings.Contains(s, "qwen") || strings.Contains(s, "qwq"):
		return "Qwen"
	case strings.HasPrefix(base, "gpt-") || strings.HasPrefix(base, "gpt") || strings.Contains(s, "gpt") ||
		strings.Contains(s, "chatgpt") || strings.Contains(s, "codex") || hasOpenAIOSeries(base):
		return "GPT"
	default:
		return ""
	}
}

// CanonicalModelFamily normalizes a family query parameter (case-insensitive) to its canonical casing.
func CanonicalModelFamily(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	switch strings.ToLower(trimmed) {
	case "gpt":
		return "GPT"
	case "claude":
		return "Claude"
	case "gemini":
		return "Gemini"
	case "deepseek":
		return "DeepSeek"
	case "kimi":
		return "Kimi"
	case "glm":
		return "GLM"
	case "minimax":
		return "MiniMax"
	case "qwen":
		return "Qwen"
	default:
		if fam := ModelFamily(trimmed); fam != "" {
			return fam
		}
		return trimmed
	}
}

func hasOpenAIOSeries(base string) bool {
	for _, p := range []string{"o1", "o3", "o4"} {
		if base == p ||
			strings.HasPrefix(base, p+"-") ||
			strings.HasPrefix(base, p+"_") ||
			strings.HasPrefix(base, p+".") ||
			strings.Contains(base, "-"+p+"-") ||
			strings.HasSuffix(base, "-"+p) {
			return true
		}
	}
	return false
}

// FamilyHealthRow captures live 5m supply elasticity, TTFT slope, and early-warning posture
// across all models belonging to one canonical model family (e.g. GPT, Claude, Gemini).
type FamilyHealthRow struct {
	Family                string   `json:"family"`
	Status                string   `json:"status"` // healthy | precursor | degraded | outage
	Models                []string `json:"models"`
	ActiveProviders       int      `json:"active_providers"`
	HealthyProviders      int      `json:"healthy_providers"`
	DegradedProviders     int      `json:"degraded_providers"`
	ElasticityRatio       float64  `json:"elasticity_ratio"`
	Eligible5m            int64    `json:"eligible_5m"`
	RPM5m                 float64  `json:"rpm_5m"`
	Failed5m              int64    `json:"failed_5m"`
	Exhausted5m           int64    `json:"exhausted_5m"`
	FailureRatio5m        float64  `json:"failure_ratio_5m"`
	AffectedUsers5m       int64    `json:"affected_users_5m"`
	P50TTFTMs             int      `json:"p50_ttft_ms"`
	P95TTFTMs             int      `json:"p95_ttft_ms"`
	BaselineP95TTFTMs     int      `json:"baseline_p95_ttft_ms"`
	TTFTSlopeRatio        float64  `json:"ttft_slope_ratio"`
	CooldownTransitions3m int64    `json:"cooldown_transitions_3m"`
	ActivePhenomenonID    string   `json:"active_phenomenon_id,omitempty"`
	PrecursorReasons      []string `json:"precursor_reasons"`
}

// RecentShock retains a recently recovered significant shock in overview memory (trailing 45m)
// so operators arriving shortly after an incident still see what just happened.
type RecentShock struct {
	ID               string    `json:"id"`
	EntityKind       string    `json:"entity_kind"`
	EntityRef        string    `json:"entity_ref"`
	EntityDisplay    string    `json:"entity_display"`
	Family           string    `json:"family,omitempty"`
	ModelRef         string    `json:"model_ref,omitempty"`
	ProviderRef      string    `json:"provider_ref,omitempty"`
	Cause            string    `json:"cause"`
	CauseLabel       string    `json:"cause_label"`
	Headline         string    `json:"headline"`
	Severity         string    `json:"severity"` // warning | critical
	OpenedAt         time.Time `json:"opened_at"`
	ResolvedAt       time.Time `json:"resolved_at"`
	DurationSeconds  int64     `json:"duration_seconds"`
	MinutesAgo       int       `json:"minutes_ago"`
	PeakFailureRatio float64   `json:"peak_failure_ratio"`
	FailedRequests   int64     `json:"failed_requests"`
	AffectedUsers    int64     `json:"affected_users"`
	P95TTFTMs        int       `json:"p95_ttft_ms"`
	ResolutionKind   string    `json:"resolution_kind"` // recovered | quiet_retired
	PublicDraft      string    `json:"public_draft"`
}

// EarlyWarningStatus summarizes live early-warning push readiness and VictoriaMetrics precursor bursts.
type EarlyWarningStatus struct {
	TelegramEnabled      bool       `json:"telegram_enabled"`
	FastMetricsAvailable bool       `json:"fast_metrics_available"`
	ExhaustedBurst2m     int64      `json:"exhausted_burst_2m"`
	CooldownBurst3m      int64      `json:"cooldown_burst_3m"`
	ActivePrecursors     int        `json:"active_precursors"`
	ActiveCriticals      int        `json:"active_criticals"`
	RecentShocksCount    int        `json:"recent_shocks_count"`
	LastPushAt           *time.Time `json:"last_push_at,omitempty"`
	LastPushStatus       string     `json:"last_push_status,omitempty"`
}
