package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

// Lifecycle models the state of a live observed phenomenon.
type Lifecycle string

const (
	LifecycleEmerging Lifecycle = "emerging"
	LifecycleDegraded Lifecycle = "degraded"
	LifecycleResolved Lifecycle = "resolved"
)

// CauseClass enumerates deterministic root-cause categories.
type CauseClass string

const (
	CauseQuotaConfirmed       CauseClass = "confirmed_quota_exhaustion"
	CauseBalancePaused        CauseClass = "confirmed_balance_paused"
	CauseBalanceZero          CauseClass = "confirmed_zero_balance"
	CauseLocalSupplyCredit    CauseClass = "confirmed_local_supply_credit_limit"
	CauseLocalSupplyCapacity  CauseClass = "local_supply_capacity_limit"
	CauseSuspectedQuota       CauseClass = "suspected_subscription_exhaustion"
	CausePossibleQuota        CauseClass = "possible_quota_pressure"
	CauseModelSupply          CauseClass = "model_supply_incident"
	CauseProviderOutage       CauseClass = "provider_outage"
	CauseProxyEgress          CauseClass = "proxy_egress_failure"
	CauseAuthFailure          CauseClass = "upstream_auth_failure"
	CauseLatencyDegradation   CauseClass = "latency_or_stream_degradation"
	CauseCallerQuotaOrBilling CauseClass = "caller_quota_or_billing"
	CauseSingleUserLoop       CauseClass = "single_user_loop"
	CauseUnknown              CauseClass = "unknown"
)

// CauseFamily groups closely related causes so a single phenomenon's fingerprint stays stable.
func (c CauseClass) Family() string {
	switch c {
	case CauseQuotaConfirmed, CauseBalancePaused, CauseBalanceZero,
		CauseLocalSupplyCredit, CauseLocalSupplyCapacity,
		CauseSuspectedQuota, CausePossibleQuota:
		return "quota_supply"
	case CauseModelSupply, CauseProviderOutage:
		return "upstream_availability"
	case CauseProxyEgress:
		return "egress"
	case CauseAuthFailure:
		return "auth"
	case CauseLatencyDegradation:
		return "degradation"
	case CauseCallerQuotaOrBilling:
		return "caller_limit"
	case CauseSingleUserLoop:
		return "single_user"
	default:
		return "unknown"
	}
}

// Confidence tracks evidence certainty. Inference alone caps at ConfidenceSuspected.
type Confidence string

const (
	ConfidenceObserved  Confidence = "observed"
	ConfidenceSuspected Confidence = "suspected"
	ConfidenceConfirmed Confidence = "confirmed"
)

// EvidenceItem explains one deterministic check contributing to a phenomenon's classification.
type EvidenceItem struct {
	Code    string  `json:"code"`
	Title   string  `json:"title"`
	Detail  string  `json:"detail"`
	Points  int     `json:"points,omitempty"`
	Passed  bool    `json:"passed"`
	MetricV float64 `json:"metric_value,omitempty"`
}

// ExternalSignal is the frozen Phase-2 contract for untrusted external intelligence (e.g. TG clusters).
// External signals may add at most +10 advisory confidence points and NEVER trigger public status changes
// or enter quota calibration baselines.
type ExternalSignal struct {
	EntityKind string    `json:"entity_kind"`
	EntityID   string    `json:"entity_id"`
	Window     Window    `json:"window"`
	SourceKind string    `json:"source_kind"` // telegram_cluster | status_page | github_issue
	ClusterRef string    `json:"cluster_ref"` // Opaque random ID (non-reversible)
	Topic      string    `json:"topic"`       // Fixed enum: outage | slow | quota | auth | regression
	Mentions   int       `json:"mentions"`
	Authors    int       `json:"authors"`
	Confidence int       `json:"confidence"` // 0..100
	ObservedAt time.Time `json:"observed_at"`
}

// Phenomenon represents one tracked, stateful anomaly episode surfaced on the radar.
type Phenomenon struct {
	ID            string     `json:"id"`
	Fingerprint   string     `json:"fingerprint"`
	EpisodeID     string     `json:"episode_id"`
	SourceID      string     `json:"source_id"`
	EntityKind    string     `json:"entity_kind"` // model | provider | provider_key | subscription_pool | proxy
	EntityRef     string     `json:"entity_ref"`
	EntityDisplay string     `json:"entity_display"`
	ModelRef      string     `json:"model_ref,omitempty"`
	ProviderRef   string     `json:"provider_ref,omitempty"`
	KeyRef        string     `json:"key_ref,omitempty"`
	PoolID        string     `json:"pool_id,omitempty"`

	Lifecycle  Lifecycle  `json:"lifecycle"`
	Cause      CauseClass `json:"cause"`
	Confidence Confidence `json:"confidence"`
	CauseScore int        `json:"cause_score"` // 0..100 deterministic cause score
	HotScore   float64    `json:"hot_score"`   // 0..100 user-impact ranking score
	SupplyRisk float64    `json:"supply_risk"` // 0..100 supply-side ranking score (surfaces rescued faults)

	// Flags separating user-impact vs failover-rescued vs single-user storm
	SingleUserLoop bool `json:"single_user_loop"`
	FailoverRescue bool `json:"failover_rescued"`
	ConfirmedFact  bool `json:"confirmed_fact"`
	Silenced       bool `json:"silenced"`

	// Latest 5m window metrics
	EligibleRequests    int64   `json:"eligible_requests"`
	FailedRequests      int64   `json:"failed_requests"`
	FailureRatio        float64 `json:"failure_ratio"`
	AffectedUsers       int64   `json:"affected_users"`
	AffectedOrgs        int64   `json:"affected_orgs"`
	DominantUserShare   float64 `json:"dominant_user_share"`
	RescuedRatio        float64 `json:"rescued_ratio"`
	P95TTFTMs           int     `json:"p95_ttft_ms"`
	ConsecutiveAbnormal int     `json:"consecutive_abnormal"`
	ConsecutiveHealthy  int     `json:"consecutive_healthy"`

	Headline        string           `json:"headline"`
	Summary         string           `json:"summary"`
	PublicDraft     string           `json:"public_draft"`
	Evidence        []EvidenceItem   `json:"evidence"`
	ErrorSignatures []ErrorSignature `json:"error_signatures,omitempty"`
	ExternalSignals []ExternalSignal `json:"external_signals"` // Phase-2 reserved slot (always [] in Phase 1)

	LinkedIncidentURL string     `json:"linked_incident_url,omitempty"`
	LLMExplanation    string     `json:"llm_explanation,omitempty"`
	LLMExplainedAt    *time.Time `json:"llm_explained_at,omitempty"`
	LatestVerdict     string     `json:"latest_verdict,omitempty"`

	OpenedAt   time.Time  `json:"opened_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
}

// PhenomenonFingerprint computes the deterministic identity hash (excludes volatile counts/timestamps/text).
func PhenomenonFingerprint(sourceID, entityKind, entityRef, modelRef, causeFamily string) string {
	raw := fmt.Sprintf("%s|%s|%s|%s|%s", sourceID, entityKind, entityRef, modelRef, causeFamily)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:16])
}

// PhenomenonEvent records one immutable timeline transition or evidence update.
type PhenomenonEvent struct {
	ID           string         `json:"id"`
	PhenomenonID string         `json:"phenomenon_id"`
	EpisodeID    string         `json:"episode_id"`
	Timestamp    time.Time      `json:"ts"`
	Kind         string         `json:"kind"` // opened | escalated | cause_updated | feedback | resolved | reopened | llm_explained
	Summary      string         `json:"summary"`
	Evidence     []EvidenceItem `json:"evidence,omitempty"`
}

// FeedbackVerdict represents operator verification on an episode.
type FeedbackVerdict string

const (
	VerdictConfirmedQuota FeedbackVerdict = "confirmed_quota"
	VerdictUpstreamOutage FeedbackVerdict = "upstream_outage"
	VerdictProxyFailure   FeedbackVerdict = "proxy_failure"
	VerdictAuthFailure    FeedbackVerdict = "auth_failure"
	VerdictFalsePositive  FeedbackVerdict = "false_positive"
	VerdictRevoked        FeedbackVerdict = "revoked"
)

// VerificationFeedback records an audited operator verdict used to calibrate quota baselines.
type VerificationFeedback struct {
	ID           string          `json:"id"`
	PhenomenonID string          `json:"phenomenon_id"`
	EpisodeID    string          `json:"episode_id"`
	Revision     int             `json:"revision"`
	Verdict      FeedbackVerdict `json:"verdict"`
	Note         string          `json:"note,omitempty"`
	ActorRef     string          `json:"actor_ref"`
	CreatedAt    time.Time       `json:"created_at"`
}
