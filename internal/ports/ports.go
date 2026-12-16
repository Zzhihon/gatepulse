package ports

import (
	"context"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
)

// Capabilities declares which normalized telemetry dimensions an adapter can provide.
// Missing capabilities MUST return explicit unavailable rather than synthetic zeros.
type Capabilities struct {
	RequestHealth     bool `json:"request_health"`
	AttemptHealth     bool `json:"attempt_health"`
	DistinctUsers     bool `json:"distinct_users"`
	ProviderKeyHealth bool `json:"provider_key_health"`
	SupplierCost      bool `json:"supplier_cost"`
	LocalQuota        bool `json:"local_quota"`
	PublishedBalance  bool `json:"published_balance"`
	Suppressions      bool `json:"suppressions"`
}

// GatewayAdapter is the primary plugin interface for any AI gateway backend (CCHP first; New API/Sub2API future).
type GatewayAdapter interface {
	ID() string
	Capabilities(ctx context.Context) (Capabilities, error)
	Traffic(ctx context.Context, w domain.Window) ([]domain.TrafficBucket, error)
	TopUsers(ctx context.Context, w domain.Window) ([]domain.UserErrorEntry, error)
	Supply(ctx context.Context) (domain.SupplySnapshot, error)
	ErrorSummary(ctx context.Context, w domain.Window) ([]domain.ErrorSignature, error)
}

// HistoricalBackfillAdapter is an optional GatewayAdapter capability for throttled
// historical 5-minute rollup backfill (e.g. CCHP pulse_read.traffic_5m_backfill_v1).
type HistoricalBackfillAdapter interface {
	TrafficBackfill5m(ctx context.Context, w domain.Window) ([]domain.TrafficBucket, error)
}

// SessionSampleAdapter is an optional GatewayAdapter capability for on-demand
// anomalous request sessionId / request_id drilldown (e.g. CCHP pulse_read.sample_sessions_v1).
type SessionSampleAdapter interface {
	SampleSessions(ctx context.Context, w domain.Window, model, provider string, limit int) ([]domain.SessionSample, error)
}

// P0InsightsAdapter is an optional GatewayAdapter capability for multi-perspective
// P0 executive insights (e.g. CCHP pulse_read.p0_insights_v1).
type P0InsightsAdapter interface {
	P0Insights(ctx context.Context, w domain.Window) (*domain.P0Insights, error)
}

// OpportunityAdapter is an optional GatewayAdapter capability for 5-minute
// opportunity & cache-truth telemetry buckets (e.g. CCHP pulse_read.opportunity_5m_v1).
type OpportunityAdapter interface {
	Opportunity5m(ctx context.Context, w domain.Window) ([]domain.OpportunityBucket, error)
}

// RequestWaterfallAdapter is an optional GatewayAdapter capability for on-demand
// single-request attempt waterfall drilldown (e.g. CCHP pulse_read.request_attempts_v1).
type RequestWaterfallAdapter interface {
	RequestAttempts(ctx context.Context, requestID string, startedAt time.Time) (*domain.RequestWaterfallResponse, error)
}

// OpportunitySessionSampleAdapter is an optional GatewayAdapter capability for
// opportunity-focused request sampling (e.g. CCHP pulse_read.sample_opportunity_sessions_v1).
type OpportunitySessionSampleAdapter interface {
	SampleOpportunitySessions(ctx context.Context, w domain.Window, kind, model, provider, key, sortBy string, limit int) ([]domain.SessionSample, error)
}

// Impact5mAdapter is an optional GatewayAdapter capability returning exact 5-minute
// deduplicated user/org impact across platform, family, model, and provider scopes
// (e.g. CCHP pulse_read.impact_5m_v1).
type Impact5mAdapter interface {
	Impact5m(ctx context.Context, w domain.Window) ([]domain.Impact5mRow, error)
}

// OpportunityStore defines persistence for 5-minute opportunity & cache-truth buckets.
type OpportunityStore interface {
	UpsertOpportunityBuckets5m(ctx context.Context, buckets []domain.OpportunityBucket) error
	ListOpportunityBuckets5m(ctx context.Context, sourceID string, from, to time.Time) ([]domain.OpportunityBucket, error)
	LatestOpportunityBucketAt(ctx context.Context, sourceID string) (time.Time, error)
}

// TuningStore defines persistence for operator tuning checkpoints and before/after verification.
type TuningStore interface {
	CreateTuningCheckpoint(ctx context.Context, cp domain.TuningCheckpoint) error
	ListTuningCheckpoints(ctx context.Context, sourceID string, limit int) ([]domain.TuningCheckpoint, error)
	DeleteTuningCheckpoint(ctx context.Context, id string) error
	GetTuningCheckpoint(ctx context.Context, id string) (*domain.TuningCheckpoint, error)
}

// ModelTrafficPurger is an optional Store capability to clear stale polluted rows
// for a given model_ref (e.g. legacy non-LLM "unknown" billing poll rows).
type ModelTrafficPurger interface {
	PurgeModelTraffic(ctx context.Context, sourceID, modelRef string) (int64, error)
}

// MetricsAdapter provides optional VictoriaMetrics/Prometheus supplementary evidence (e.g. proxy egress).
type MetricsAdapter interface {
	Evidence(ctx context.Context, entity domain.EntityRef, w domain.Window) (domain.MetricEvidence, error)
}

// FastPrecursorAdapter is an optional MetricsAdapter capability querying lightweight
// 1m-3m VictoriaMetrics/Prometheus precursor signals on every poll cycle.
type FastPrecursorAdapter interface {
	FastPrecursors(ctx context.Context) (domain.MetricEvidence, error)
}

// StageTimingsAdapter is an optional capability (implemented by Prometheus/VictoriaMetrics or Demo adapters)
// querying gateway request-lifecycle stage duration histograms (body_read, auth, parse, plan, queue_prepare, prior_attempts, etc.).
type StageTimingsAdapter interface {
	StageTimings(ctx context.Context, window string) (domain.StageTimingsBreakdown, error)
}

// LogsAdapter provides optional predefined-kind-only log evidence (never arbitrary LogQL).
type LogsAdapter interface {
	Evidence(ctx context.Context, entity domain.EntityRef, w domain.Window, kinds []domain.LogEvidenceKind) ([]domain.LogEvidence, error)
}

// ExternalSignalAdapter is the frozen Phase-2 extension point (e.g. Telegram community clusters).
type ExternalSignalAdapter interface {
	Signals(ctx context.Context, entity domain.EntityRef, w domain.Window) ([]domain.ExternalSignal, error)
}

// Notification represents one normalized outbound event delivered via ordered outbox.
type Notification struct {
	OutboxID        string            `json:"outbox_id"`
	PhenomenonID    string            `json:"phenomenon_id"`
	EpisodeID       string            `json:"episode_id"`
	Sequence        int               `json:"sequence"`
	Status          string            `json:"status"` // Strictly "firing" or "resolved"
	AlertName       string            `json:"alertname"`
	Severity        string            `json:"severity"` // warning | critical
	StartsAt        time.Time         `json:"starts_at"`
	EndsAt          *time.Time        `json:"ends_at,omitempty"`
	Labels          map[string]string `json:"labels"`
	Annotations     map[string]string `json:"annotations"`
	GeneratorURL    string            `json:"generator_url"`
	Headline        string            `json:"headline"`
	Summary         string            `json:"summary"`
	AffectedUsers   int64             `json:"affected_users"`
	FailureRatio    float64           `json:"failure_ratio"`
}

// DeliveryReceipt captures notifier response semantics (including SreNautix 200 vs 202 degraded).
type DeliveryReceipt struct {
	StatusCode int    `json:"status_code"`
	Degraded   bool   `json:"degraded"`
	Accepted   int    `json:"accepted"`
	Dropped    int    `json:"dropped"`
	Message    string `json:"message,omitempty"`
}

// Notifier delivers a single normalized notification to an external channel.
type Notifier interface {
	Channel() string
	Send(ctx context.Context, n Notification) (DeliveryReceipt, error)
}

// ExplanationInput holds strictly sanitized structured evidence sent to an on-demand LLM explainer.
type ExplanationInput struct {
	Phenomenon     domain.Phenomenon          `json:"phenomenon"`
	Baseline       *domain.QuotaBaseline      `json:"baseline,omitempty"`
	Profile        *domain.SubscriptionProfile `json:"profile,omitempty"`
	MetricEvidence *domain.MetricEvidence     `json:"metric_evidence,omitempty"`
}

// Explanation is the structured read-only output of an on-demand LLM explanation.
type Explanation struct {
	Summary          string    `json:"summary"`
	LikelyMechanism  string    `json:"likely_mechanism"`
	SuggestedChecks  []string  `json:"suggested_checks"`
	PublicNoticeHint string    `json:"public_notice_hint"`
	TokensUsed       int       `json:"tokens_used"`
	Model            string    `json:"model"`
	GeneratedAt      time.Time `json:"generated_at"`
}

// Explainer synthesizes human-readable explanation on demand without mutating any engine state.
type Explainer interface {
	Explain(ctx context.Context, in ExplanationInput) (Explanation, error)
}

// OutboxItem represents one queued notification persisted atomically with phenomenon state updates.
type OutboxItem struct {
	ID           string
	EpisodeID    string
	Channel      string
	Sequence     int
	Status       string // pending | sent | degraded | dropped | failed
	PayloadJSON  string
	Attempts     int
	NextAttempt  time.Time
	LastError    string
	CreatedAt    time.Time
}

// Store defines the dual-dialect (SQLite / PostgreSQL) persistence contract.
type Store interface {
	Close() error
	Migrate(ctx context.Context) error

	// Telemetry buckets (idempotent whole-bucket replacement by key)
	UpsertTrafficBuckets1m(ctx context.Context, buckets []domain.TrafficBucket) error
	ListTrafficBuckets1m(ctx context.Context, sourceID string, grain domain.Grain, from, to time.Time) ([]domain.TrafficBucket, error)
	UpsertTrafficBuckets5m(ctx context.Context, buckets []domain.TrafficBucket) error
	ListTrafficBuckets5m(ctx context.Context, sourceID string, grain domain.Grain, from, to time.Time) ([]domain.TrafficBucket, error)

	// Opportunity & cache-truth 5m buckets
	OpportunityStore

	// Operator tuning checkpoints
	TuningStore

	ReplaceUserErrors(ctx context.Context, bucketAt time.Time, entries []domain.UserErrorEntry) error
	ListLatestUserErrors(ctx context.Context, limit int) ([]domain.UserErrorEntry, error)

	SaveSupplySnapshot(ctx context.Context, snap domain.SupplySnapshot) error
	LatestSupplySnapshot(ctx context.Context, sourceID string) (*domain.SupplySnapshot, error)

	// Phenomena & timeline
	GetActivePhenomenonByFingerprint(ctx context.Context, fingerprint string) (*domain.Phenomenon, error)
	GetRecentResolvedByFingerprint(ctx context.Context, fingerprint string, since time.Time) (*domain.Phenomenon, error)
	GetPhenomenon(ctx context.Context, id string) (*domain.Phenomenon, error)
	UpsertPhenomenon(ctx context.Context, p domain.Phenomenon) error
	ListPhenomena(ctx context.Context, includeResolved bool, limit int) ([]domain.Phenomenon, error)
	AppendPhenomenonEvent(ctx context.Context, ev domain.PhenomenonEvent) error
	ListPhenomenonEvents(ctx context.Context, phenomenonID string, limit int) ([]domain.PhenomenonEvent, error)

	// Subscription profiles, cliff samples, verification feedback, baselines
	UpsertSubscriptionProfile(ctx context.Context, p domain.SubscriptionProfile) error
	ListSubscriptionProfiles(ctx context.Context) ([]domain.SubscriptionProfile, error)
	GetSubscriptionProfile(ctx context.Context, poolID string) (*domain.SubscriptionProfile, error)
	DeleteSubscriptionProfile(ctx context.Context, poolID string) error

	UpsertCliffSample(ctx context.Context, s domain.CliffSample) error
	ListCliffSamples(ctx context.Context, poolID string, profileVersion int64, since time.Time) ([]domain.CliffSample, error)
	UpdateCliffSampleVerdict(ctx context.Context, episodeID string, verdict string) error

	RecordFeedback(ctx context.Context, fb domain.VerificationFeedback) error
	ListFeedback(ctx context.Context, phenomenonID string) ([]domain.VerificationFeedback, error)

	SaveQuotaBaseline(ctx context.Context, b domain.QuotaBaseline) error
	LatestQuotaBaseline(ctx context.Context, poolID string, profileVersion int64) (*domain.QuotaBaseline, error)
	ListQuotaBaselines(ctx context.Context) ([]domain.QuotaBaseline, error)

	// Watchlists, silences, public catalog, overrides, banners
	UpsertWatchlist(ctx context.Context, w domain.WatchlistEntry) error
	ListWatchlists(ctx context.Context) ([]domain.WatchlistEntry, error)
	DeleteWatchlist(ctx context.Context, id string) error

	CreateSilence(ctx context.Context, s domain.SilenceRule) error
	ListActiveSilences(ctx context.Context, now time.Time) ([]domain.SilenceRule, error)
	DeleteSilence(ctx context.Context, id string) error

	UpsertPublicCatalog(ctx context.Context, entry domain.PublicModelCatalogEntry) error
	ListPublicCatalog(ctx context.Context) ([]domain.PublicModelCatalogEntry, error)
	DeletePublicCatalog(ctx context.Context, slug string) error

	CreateStatusOverride(ctx context.Context, ov domain.StatusOverride) error
	ListActiveOverrides(ctx context.Context, now time.Time) ([]domain.StatusOverride, error)
	DeleteStatusOverride(ctx context.Context, id string) error

	UpsertBanner(ctx context.Context, b domain.PublicBanner) error
	ListActiveBanners(ctx context.Context, now time.Time) ([]domain.PublicBanner, error)
	DeleteBanner(ctx context.Context, id string) error

	// Ordered notification outbox
	EnqueueOutbox(ctx context.Context, item OutboxItem) error
	ListDueOutbox(ctx context.Context, now time.Time, limit int) ([]OutboxItem, error)
	MarkOutboxResult(ctx context.Context, id, status, lastErr string, nextAttempt time.Time) error
	DropStaleFiringOutbox(ctx context.Context, episodeID, channel string, resolvedSeq int) error
	HasOutboxForEpisode(ctx context.Context, episodeID, channel string, statuses []string) (bool, error)
	LastSentOutbox(ctx context.Context, channel string) (*OutboxItem, error)

	// Governance audit logs & retention GC
	AppendAuditLog(ctx context.Context, entry domain.AuditLog) error
	ListAuditLogs(ctx context.Context, limit int) ([]domain.AuditLog, error)
	PruneExpired(ctx context.Context, now time.Time, retentionDays int) (int64, error)
}
