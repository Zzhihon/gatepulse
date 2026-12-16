package domain

import (
	"math"
	"strings"
	"time"
)

// Window represents a half-open UTC interval [From, To).
type Window struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// EntityRef uniquely identifies an observed entity within a gateway source.
type EntityRef struct {
	SourceID string `json:"source_id"`
	Kind     string `json:"kind"` // model | provider | provider_key | subscription_pool | proxy
	ID       string `json:"id"`
}

// Grain identifies the exact aggregation level of a TrafficBucket.
// Counts MUST NEVER be summed across different grains.
type Grain string

const (
	GrainRequestModel         Grain = "request_model"
	GrainRequestModelProvider Grain = "request_model_provider"
	GrainAttemptModelProvider Grain = "attempt_model_provider"
	GrainAttemptModelKey      Grain = "attempt_model_key"
)

// LatencyBucketBoundsMs defines fixed upper-bound buckets (ms) for TTFT/latency histograms.
// Final slot is +Inf.
var LatencyBucketBoundsMs = []int{100, 250, 500, 1000, 2500, 5000, 10000, 30000, 60000}

// TrafficBucket stores one normalized time-bucket of telemetry for a single grain & dimension tuple.
type TrafficBucket struct {
	SourceID    string    `json:"source_id"`
	BucketAt    time.Time `json:"bucket_at"`
	Grain       Grain     `json:"grain"`
	OrgRef      string    `json:"org_ref"`
	ModelRef    string    `json:"model_ref"`
	ProviderRef string    `json:"provider_ref"`
	KeyRef      string    `json:"key_ref"`
	Revision    int64     `json:"revision"`

	// Core health & volume (health_outcome IN ('success','failure') only in eligible)
	Eligible            int64 `json:"eligible"`
	Succeeded           int64 `json:"succeeded"`
	Failed              int64 `json:"failed"`
	Excluded            int64 `json:"excluded"`
	UnknownHealth       int64 `json:"unknown_health"`
	AffectedUsers       int64 `json:"affected_users"`
	AffectedOrgs        int64 `json:"affected_orgs"`
	LargestUserFailures int64 `json:"largest_user_failures"`

	// Failure breakdown
	AuthFailed         int64 `json:"auth_failed"`
	PaymentFailed      int64 `json:"payment_failed"`
	UpstreamLimited    int64 `json:"upstream_limited"`
	LocalSupplyLimited int64 `json:"local_supply_limited"`
	LocalCallerLimited int64 `json:"local_caller_limited"`
	Upstream5xx        int64 `json:"upstream_5xx"`
	TransportFailed    int64 `json:"transport_failed"`
	TimedOut           int64 `json:"timed_out"`
	Interrupted        int64 `json:"interrupted"`
	EmptyOutput        int64 `json:"empty_output"`
	FallbackCount      int64 `json:"fallback_count"`

	// Failover / rescue metrics (request-level linkage; excludes hedge_lost)
	AttemptFaultRequests int64 `json:"attempt_fault_requests"` // A: distinct requests with >=1 provider attempt failure
	Rescued              int64 `json:"rescued"`                // R: subset of A that ultimately succeeded
	Exhausted            int64 `json:"exhausted"`              // all attempts failed

	// Exact consumption metrics (strings for credit units, never float64)
	InputTokens             int64 `json:"input_tokens"`
	OutputTokens            int64 `json:"output_tokens"`
	ClientCostUnits         Units `json:"client_cost_units"`
	SupplierCostUnits       Units `json:"supplier_cost_units"`
	FailedSupplierCostUnits Units `json:"failed_supplier_cost_units"`
	UnknownCostCount        int64 `json:"unknown_cost_count"`

	// Cache efficiency & output speed metrics (additive; zero-safe for traffic_v1)
	CacheReadTokens        int64 `json:"cache_read_tokens"`
	CacheWriteTokens       int64 `json:"cache_write_tokens"`
	CacheTheoreticalTokens int64 `json:"cache_theoretical_tokens"`
	TPSMilliSum            int64 `json:"tps_milli_sum"`
	TPSCount               int64 `json:"tps_count"`

	// Fixed-bucket histograms (len == len(LatencyBucketBoundsMs)+1)
	TTFTHistogram    []int64 `json:"ttft_histogram"`
	LatencyHistogram []int64 `json:"latency_histogram"`
}

// FailureRatio returns Failed / Eligible (0 when Eligible == 0).
func (b TrafficBucket) FailureRatio() float64 {
	if b.Eligible <= 0 {
		return 0
	}
	return float64(b.Failed) / float64(b.Eligible)
}

// DominantUserShare returns LargestUserFailures / Failed (or 1.0 when exactly 1 user is affected).
func (b TrafficBucket) DominantUserShare() float64 {
	if b.Failed <= 0 {
		return 0
	}
	if b.AffectedUsers == 1 {
		return 1.0
	}
	share := float64(b.LargestUserFailures) / float64(b.Failed)
	if share > 1.0 {
		return 1.0
	}
	if share < 0 {
		return 0
	}
	return share
}

// HasCacheData reports whether the bucket contains prompt-cache telemetry (traffic_v2).
func (b TrafficBucket) HasCacheData() bool {
	return b.CacheTheoreticalTokens > 0 || b.CacheReadTokens > 0 || b.CacheWriteTokens > 0
}

// RescuedRatio returns Rescued / AttemptFaultRequests.
func (b TrafficBucket) RescuedRatio() float64 {
	if b.AttemptFaultRequests <= 0 {
		return 0
	}
	return float64(b.Rescued) / float64(b.AttemptFaultRequests)
}

// CacheHitRatio returns prompt cache hit ratio clamped to [0, 1].
// Follows CCHP's canonical cache_read_tokens / cache_theoretical_tokens contract when available.
func (b TrafficBucket) CacheHitRatio() float64 {
	if b.CacheTheoreticalTokens > 0 {
		r := float64(b.CacheReadTokens) / float64(b.CacheTheoreticalTokens)
		if r > 1 {
			return 1
		}
		if r < 0 {
			return 0
		}
		return r
	}
	denom := b.CacheReadTokens + b.InputTokens + b.CacheWriteTokens
	if b.CacheReadTokens > 0 && denom > 0 {
		r := float64(b.CacheReadTokens) / float64(denom)
		if r > 1 {
			return 1
		}
		return r
	}
	return 0
}

// AvgTPS returns weighted average output tokens per second (0 when no speed samples).
func (b TrafficBucket) AvgTPS() float64 {
	if b.TPSCount <= 0 || b.TPSMilliSum <= 0 {
		return 0
	}
	return float64(b.TPSMilliSum) / float64(b.TPSCount) / 1000.0
}

// EstimatePercentileMs estimates the p-th percentile (0..1) from a fixed latency histogram
// using smooth linear interpolation within the target bucket (matching histogram_quantile).
// Results are guaranteed monotonic in p (p50 <= p95) and safely guarded at the open-ended
// top bucket (>60000ms).
func EstimatePercentileMs(hist []int64, p float64) int {
	var total int64
	for _, c := range hist {
		if c > 0 {
			total += c
		}
	}
	if total == 0 {
		return 0
	}
	if p < 0 {
		p = 0
	} else if p > 1 {
		p = 1
	}
	rank := float64(total) * p
	maxBound := LatencyBucketBoundsMs[len(LatencyBucketBoundsMs)-1]

	var prev int64
	for i, c := range hist {
		if c <= 0 {
			continue
		}
		acc := prev + c
		if float64(acc) >= rank {
			// Guard open-ended top bucket (>60000ms): no finite upper bound exists, so cap at maxBound.
			if i >= len(LatencyBucketBoundsMs) {
				return maxBound
			}
			lower := 0.0
			if i > 0 {
				lower = float64(LatencyBucketBoundsMs[i-1])
			}
			upper := float64(LatencyBucketBoundsMs[i])
			frac := (rank - float64(prev)) / float64(c)
			if frac < 0 {
				frac = 0
			} else if frac > 1 {
				frac = 1
			}
			est := int(math.Round(lower + frac*(upper-lower)))
			if p > 0 && est < 1 {
				est = 1
			}
			return est
		}
		prev = acc
	}
	return maxBound
}

// UserErrorEntry represents one anonymized top-N user error/quota bucket row (zero PII).
type UserErrorEntry struct {
	BucketAt             time.Time  `json:"bucket_at"`
	Rank                 int        `json:"rank"`
	UserRef              string     `json:"user_ref"` // Ephemeral U01..U20 by default (zero PII)
	OrgRef               string     `json:"org_ref"`
	ModelRef             string     `json:"model_ref"`
	Requests             int64      `json:"requests"`
	Failed               int64      `json:"failed"`
	FailureRatio         float64    `json:"failure_ratio"`
	LocalQuotaCount      int64      `json:"local_quota_count"`
	UpstreamQuotaCount   int64      `json:"upstream_quota_count"`
	BillingRejectedCount int64      `json:"billing_rejected_count"`
	ForbiddenCount       int64      `json:"forbidden_count"`
	QuotaScopeType       string     `json:"quota_scope_type,omitempty"`
	QuotaMetric          string     `json:"quota_metric,omitempty"`
	QuotaWindowKind      string     `json:"quota_window_kind,omitempty"`
	QuotaResetAt         *time.Time `json:"quota_reset_at,omitempty"`
	CostUnits            Units      `json:"cost_units"`
	DominantError        string     `json:"dominant_error"`
}

// SupplyKeyState captures non-secret operational state of one provider key from CCHP supply_v1.
type SupplyKeyState struct {
	OrgRef                   string     `json:"org_ref"`
	ProviderRef              string     `json:"provider_ref"`
	ProviderName             string     `json:"provider_name"`
	ProviderEnabled          bool       `json:"provider_enabled"`
	KeyRef                   string     `json:"key_ref"`
	KeyName                  string     `json:"key_name"`
	Status                   string     `json:"status"` // active | disabled | revoked
	Priority                 int        `json:"priority"`
	Weight                   int        `json:"weight"`
	CostMultiplierPPM        int64      `json:"cost_multiplier_ppm"`
	UpstreamType             string     `json:"upstream_type"`
	UpstreamBalancePausedAt  *time.Time `json:"upstream_balance_paused_at,omitempty"`
	BalanceStatus            string     `json:"balance_status,omitempty"` // ok | unsupported | error | unknown
	BalanceUnlimited         bool       `json:"balance_unlimited"`
	BalanceAmount            string     `json:"balance_amount,omitempty"` // decimal string if valid
	BalanceUnit              string     `json:"balance_unit,omitempty"`   // USD | credits | etc.
	BalanceCheckedAt         *time.Time `json:"balance_checked_at,omitempty"`
	QuotaWindowExceeded      bool       `json:"quota_window_exceeded,omitempty"`
	QuotaWindowLabel         string     `json:"quota_window_label,omitempty"`
	QuotaWindowResetsAt      *time.Time `json:"quota_window_resets_at,omitempty"`
	ProbeCooldownUntil       *time.Time `json:"probe_cooldown_until,omitempty"` // probe cooldown != routing disable
	ActiveSuppressionReason  string     `json:"active_suppression_reason,omitempty"`
	ActiveSuppressionExpires *time.Time `json:"active_suppression_expires,omitempty"`
	ProviderGroupIDs         []string   `json:"provider_group_ids,omitempty"`
}

// SupplyQuotaPolicy captures a non-secret provider-side quota_policies configuration row.
type SupplyQuotaPolicy struct {
	OrgRef        string `json:"org_ref"`
	ScopeType     string `json:"scope_type"` // provider | provider_key | provider_group
	ScopeID       string `json:"scope_id"`
	LimitsJSON    string `json:"limits_json"`
	WindowJSON    string `json:"window_policy_json"`
	EffectiveFrom string `json:"effective_since,omitempty"`
}

// SupplyProvider captures non-secret provider-level directory metadata from CCHP supply_v1,
// ensuring providers with zero active keys or only revoked keys still resolve human-readable names.
type SupplyProvider struct {
	OrgRef          string `json:"org_ref,omitempty"`
	ProviderRef     string `json:"provider_ref"`
	ProviderName    string `json:"provider_name"`
	ProviderEnabled bool   `json:"provider_enabled"`
}

// SupplySnapshot is the point-in-time non-secret supply snapshot from a gateway.
type SupplySnapshot struct {
	SourceID      string              `json:"source_id"`
	CollectedAt   time.Time           `json:"collected_at"`
	Providers     []SupplyProvider    `json:"providers,omitempty"`
	Keys          []SupplyKeyState    `json:"keys"`
	QuotaPolicies []SupplyQuotaPolicy `json:"quota_policies"`
}

// ProviderNameMap returns provider_ref -> trimmed provider_name across both provider directory
// rows and key rows so keyless or disabled providers never degrade to raw UUIDs.
func (s *SupplySnapshot) ProviderNameMap() map[string]string {
	out := make(map[string]string)
	if s == nil {
		return out
	}
	for _, p := range s.Providers {
		if name := strings.TrimSpace(p.ProviderName); p.ProviderRef != "" && name != "" {
			out[p.ProviderRef] = name
		}
	}
	for _, k := range s.Keys {
		if name := strings.TrimSpace(k.ProviderName); k.ProviderRef != "" && name != "" {
			out[k.ProviderRef] = name
		}
	}
	return out
}

// ErrorSignature is a strictly sanitized error template count (never raw upstream body).
type ErrorSignature struct {
	ProviderRef string `json:"provider_ref"`
	ModelRef    string `json:"model_ref"`
	Signature   string `json:"signature"`
	HTTPStatus  int    `json:"http_status"`
	ErrorKind   string `json:"error_kind"`
	Count       int64  `json:"count"`
	Sample      string `json:"sample"` // Predefined sanitized template only
}

// MetricEvidence holds optional Prometheus/VictoriaMetrics supplementary signals.
type MetricEvidence struct {
	Available             bool    `json:"available"`
	ProxyAttempts         int64   `json:"proxy_attempts"`
	ProxyFaultRatio       float64 `json:"proxy_fault_ratio"`
	ProxyAffectedCount    int     `json:"proxy_affected_providers"`
	DirectAttempts        int64   `json:"direct_attempts"`
	DirectFaultRatio      float64 `json:"direct_fault_ratio"`
	RateLimitCooldowns5m  int64   `json:"rate_limit_cooldowns_5m"`
	AuthCooldowns5m       int64   `json:"auth_cooldowns_5m"`
	JournalLagSeconds     float64 `json:"journal_lag_seconds"`
	GlobalRescuedRate5m   float64          `json:"global_rescued_rate_5m"`
	GlobalExhaustedRate5m float64          `json:"global_exhausted_rate_5m"`
	ExhaustedBurst2m      int64            `json:"exhausted_burst_2m,omitempty"`
	CooldownBurst3m       int64            `json:"cooldown_burst_3m,omitempty"`
	CooldownsByProvider   map[string]int64 `json:"cooldowns_by_provider,omitempty"`
	FastFaultsByProvider  map[string]int64 `json:"fast_faults_by_provider,omitempty"`
}

// LogEvidenceKind enumerates strictly predefined safe log queries (no arbitrary LogQL).
type LogEvidenceKind string

const (
	LogKindProxyFailure    LogEvidenceKind = "proxy_failure"
	LogKindUpstreamFailure LogEvidenceKind = "upstream_failure"
	LogKindGateway5xx      LogEvidenceKind = "gateway_5xx"
)

// LogEvidence is a strictly whitelisted, sanitized summary returned by LogsAdapter.
type LogEvidence struct {
	Kind        LogEvidenceKind `json:"kind"`
	ProviderRef string          `json:"provider_ref,omitempty"`
	ModelRef    string          `json:"model_ref,omitempty"`
	FailureKind string          `json:"failure_kind,omitempty"`
	StatusCode  int             `json:"status_code,omitempty"`
	Count       int64           `json:"count"`
	FirstSeenAt time.Time       `json:"first_seen_at"`
	LastSeenAt  time.Time       `json:"last_seen_at"`
}

// Impact5mRow captures exact 5-minute deduplicated user & organization impact across one scope
// (platform, family, request_model, or attempt_model_provider). Strictly zero PII (counts only).
type Impact5mRow struct {
	Scope               string `json:"scope"` // platform | family | request_model | attempt_model_provider
	Family              string `json:"family,omitempty"`
	ModelRef            string `json:"model_ref,omitempty"`
	ProviderRef         string `json:"provider_ref,omitempty"`
	ActiveUsers         int64  `json:"active_users"`
	ActiveOrgs          int64  `json:"active_orgs"`
	TouchedUsers        int64  `json:"touched_users"`         // distinct users hitting >=1 failure (incl. failover-rescued)
	UnrescuedUsers      int64  `json:"unrescued_users"`       // distinct users whose final request failed (user-visible)
	UnrescuedOrgs       int64  `json:"unrescued_orgs"`
	LargestUserFailures int64  `json:"largest_user_failures"` // max failures borne by one user across the full 5m window
	TotalFailures       int64  `json:"total_failures"`
	FaultRequests       int64  `json:"fault_requests"`
	RescuedRequests     int64  `json:"rescued_requests"`
}

// ModelProviderKey indexes exact 5m attempt-level impact rows by (model_ref, provider_ref).
type ModelProviderKey struct {
	ModelRef    string
	ProviderRef string
}

// Impact5mIndex provides O(1) lookup over exact 5-minute deduplicated user impact rows.
type Impact5mIndex struct {
	Available       bool
	Platform        *Impact5mRow
	ByFamily        map[string]Impact5mRow
	ByModel         map[string]Impact5mRow
	ByModelProvider map[ModelProviderKey]Impact5mRow
}

// BuildImpact5mIndex builds a fast lookup index from raw Impact5mRow slices.
func BuildImpact5mIndex(rows []Impact5mRow) Impact5mIndex {
	idx := Impact5mIndex{
		Available:       len(rows) > 0,
		ByFamily:        make(map[string]Impact5mRow),
		ByModel:         make(map[string]Impact5mRow),
		ByModelProvider: make(map[ModelProviderKey]Impact5mRow),
	}
	for _, r := range rows {
		cp := r
		switch strings.TrimSpace(r.Scope) {
		case "platform":
			idx.Platform = &cp
		case "family":
			if fam := CanonicalModelFamily(r.Family); fam != "" {
				cp.Family = fam
				idx.ByFamily[fam] = cp
			}
		case "request_model":
			if r.ModelRef != "" {
				idx.ByModel[r.ModelRef] = cp
			}
		case "attempt_model_provider":
			if r.ModelRef != "" && r.ProviderRef != "" {
				idx.ByModelProvider[ModelProviderKey{ModelRef: r.ModelRef, ProviderRef: r.ProviderRef}] = cp
			}
		}
	}
	return idx
}
