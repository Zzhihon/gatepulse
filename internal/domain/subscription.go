package domain

import "time"

// SubscriptionProfile describes an operator-annotated (or default single-key) subscription pool.
type SubscriptionProfile struct {
	ID            string    `json:"id"`
	PoolID        string    `json:"pool_id"`
	DisplayName   string    `json:"display_name"`
	ProviderRef   string    `json:"provider_ref"`
	BillingMode   string    `json:"billing_mode"` // subscription | payg | mixed
	WindowKind    string    `json:"window_kind"`  // rolling | fixed | anchored
	WindowSeconds int64     `json:"window_seconds"`
	Timezone      string    `json:"timezone"` // e.g. Asia/Shanghai, UTC
	ResetRule     string    `json:"reset_rule"` // e.g. "00:00" or "5h_rolling"
	Consumption   string    `json:"consumption"` // supplier_cost | client_cost | requests | tokens
	ManualCeiling Units     `json:"manual_ceiling,omitempty"` // Optional operator-provided reference ceiling
	MemberKeys    []string  `json:"member_keys"`
	Notes         string    `json:"notes,omitempty"`
	Version       int64     `json:"version"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// CliffSample captures one historical quota cliff event for 30-day robust baseline calibration.
type CliffSample struct {
	ID                string    `json:"id"`
	PoolID            string    `json:"pool_id"`
	ProfileVersion    int64     `json:"profile_version"`
	EpisodeID         string    `json:"episode_id"`
	CliffStartedAt    time.Time `json:"cliff_started_at"`
	RecoveredAt       *time.Time `json:"recovered_at,omitempty"`
	ConsumptionMetric string    `json:"consumption_metric"`
	ConsumedAmount    Units     `json:"consumed_amount"`
	CoverageRatio     float64   `json:"coverage_ratio"`
	UnknownCostRatio  float64   `json:"unknown_cost_ratio"`
	HasConcurrentPeer bool      `json:"has_concurrent_fault"` // true if proxy/auth/wide outage overlapped
	SettledReviewed   bool      `json:"settled_reviewed"`
	Verdict           string    `json:"verdict"` // "" | confirmed_quota | upstream_outage | false_positive | revoked
	CycleKey          string    `json:"cycle_key"` // ensures at most 1 sample per billing cycle
	CreatedAt         time.Time `json:"created_at"`
}

// BaselineConfidence classifies calibrated baseline maturity by valid sample count.
type BaselineConfidence string

const (
	BaselineColdStart  BaselineConfidence = "cold_start" // 0..2 samples
	BaselineLow        BaselineConfidence = "low"        // 3..4 samples (hint only)
	BaselineMedium     BaselineConfidence = "medium"     // >=5 samples (eligible for scoring)
	BaselineHigh       BaselineConfidence = "high"       // >=8 samples & MAD/m <= 15%
)

// QuotaBaseline stores the latest robust empirical ceiling computed from confirmed cliff samples.
type QuotaBaseline struct {
	PoolID            string             `json:"pool_id"`
	ProfileVersion    int64              `json:"profile_version"`
	Version           int64              `json:"version"`
	ConsumptionMetric string             `json:"consumption_metric"`
	Ceiling           Units              `json:"ceiling"`
	Median            Units              `json:"median"`
	MAD               Units              `json:"mad"`
	SampleCount       int                `json:"sample_count"`
	Confidence        BaselineConfidence `json:"confidence"`
	Quarantined       bool               `json:"quarantined"`
	QuarantineCount   int                `json:"quarantine_count"`
	SampleIDs         []string           `json:"sample_ids"`
	ExcludedReasons   map[string]string  `json:"excluded_reasons,omitempty"`
	AlgorithmVersion  string             `json:"algorithm_version"`
	ComputedAt        time.Time          `json:"computed_at"`
}

// WatchlistEntry defines an operator-watched model or provider with custom alert thresholds.
type WatchlistEntry struct {
	ID               string    `json:"id"`
	EntityKind       string    `json:"entity_kind"` // model | provider | subscription_pool
	EntityRef        string    `json:"entity_ref"`
	DisplayName      string    `json:"display_name"`
	NotifyOnDegraded bool      `json:"notify_on_degraded"`
	MinAffectedUsers int       `json:"min_affected_users"`
	MinFailureRatio  float64   `json:"min_failure_ratio"`
	CreatedAt        time.Time `json:"created_at"`
}

// SilenceRule suppresses alerts/highlights for a matching entity until EndsAt.
type SilenceRule struct {
	ID         string    `json:"id"`
	EntityKind string    `json:"entity_kind"`
	EntityRef  string    `json:"entity_ref"`
	Reason     string    `json:"reason"`
	ActorRef   string    `json:"actor_ref"`
	StartsAt   time.Time `json:"starts_at"`
	EndsAt     time.Time `json:"ends_at"`
}

// AuditLog records every operator mutation in the console.
type AuditLog struct {
	ID        string    `json:"id"`
	Timestamp time.Time `json:"ts"`
	ActorRef  string    `json:"actor_ref"`
	Action    string    `json:"action"`
	TargetRef string    `json:"target_ref"`
	Detail    string    `json:"detail"`
	DiffHash  string    `json:"diff_hash"`
}
