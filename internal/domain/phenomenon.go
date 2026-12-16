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
	CausePoolExhausted        CauseClass = "gateway_pool_exhausted"
	CauseFamilyPrecursor      CauseClass = "family_supply_precursor"
	CauseFamilyOutage         CauseClass = "family_supply_outage"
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
	case CausePoolExhausted:
		return "pool_exhaustion"
	case CauseFamilyPrecursor, CauseFamilyOutage:
		return "family_health"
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

// LabelZH returns a crisp Chinese operator-facing label for this cause class.
func (c CauseClass) LabelZH() string {
	switch c {
	case CauseQuotaConfirmed:
		return "确认：配额耗尽停用"
	case CauseBalancePaused:
		return "确认：上游余额低于阈值暂停"
	case CauseBalanceZero:
		return "确认：上游余额耗尽"
	case CauseLocalSupplyCredit:
		return "确认：触发供应侧本地限额"
	case CauseLocalSupplyCapacity:
		return "确认：触发供应侧并发/RPM 上限"
	case CauseSuspectedQuota:
		return "高疑似：订阅计划额度已打满"
	case CausePossibleQuota:
		return "疑似：订阅额度承压"
	case CauseModelSupply:
		return "疑似：模型多上游大面积异常"
	case CausePoolExhausted:
		return "网关可用候选耗尽（20002 / 503）"
	case CauseFamilyPrecursor:
		return "模型家族供给弹性预警（先兆）"
	case CauseFamilyOutage:
		return "模型家族大面积波动"
	case CauseProviderOutage:
		return "疑似：单供应商上游故障"
	case CauseProxyEgress:
		return "代理出口链路故障"
	case CauseAuthFailure:
		return "上游鉴权失效（401/403）"
	case CauseLatencyDegradation:
		return "延迟/断流/空回复劣化"
	case CauseCallerQuotaOrBilling:
		return "调用方本地限额或余额不足"
	case CauseSingleUserLoop:
		return "单用户脚本高频重试"
	default:
		return "未归类异常"
	}
}

// Confidence tracks evidence certainty. Inference alone caps at ConfidenceSuspected.
type Confidence string

const (
	ConfidenceObserved  Confidence = "observed"
	ConfidenceSuspected Confidence = "suspected"
	ConfidenceConfirmed Confidence = "confirmed"
)

// LabelZH returns a crisp Chinese label for confidence level.
func (c Confidence) LabelZH() string {
	switch c {
	case ConfidenceConfirmed:
		return "已核实"
	case ConfidenceSuspected:
		return "高疑似"
	case ConfidenceObserved:
		return "已观测"
	default:
		return "待确认"
	}
}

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

// AffectedKeySummary captures per-key 5m telemetry and live supply state for a phenomenon.
type AffectedKeySummary struct {
	KeyRef          string  `json:"key_ref"`
	KeyName         string  `json:"key_name"`
	Eligible        int64   `json:"eligible"`
	Failed          int64   `json:"failed"`
	FailureRatio    float64 `json:"failure_ratio"`
	AuthFailed      int64   `json:"auth_failed"`
	UpstreamLimited int64   `json:"upstream_limited"`
	Upstream5xx     int64   `json:"upstream_5xx"`
	KeyState        string  `json:"key_state"`
	BalanceDisplay  string  `json:"balance_display"`
}

// PeerProviderSummary compares all providers in the live matrix serving the same model.
type PeerProviderSummary struct {
	ProviderRef  string  `json:"provider_ref"`
	ProviderName string  `json:"provider_name"`
	Eligible     int64   `json:"eligible"`
	Failed       int64   `json:"failed"`
	FailureRatio float64 `json:"failure_ratio"`
	RescuedRatio float64 `json:"rescued_ratio"`
	IsCurrent    bool    `json:"is_current"`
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
	EligibleRequests         int64      `json:"eligible_requests"`
	FailedRequests           int64      `json:"failed_requests"`
	FailureRatio             float64    `json:"failure_ratio"`
	AffectedUsers            int64      `json:"affected_users"`
	AffectedOrgs             int64      `json:"affected_orgs"`
	UserVisibleAffectedUsers int64      `json:"user_visible_affected_users"`
	AttemptAffectedUsers     int64      `json:"attempt_affected_users,omitempty"`
	ActiveUsers5m            int64      `json:"active_users_5m,omitempty"`
	HasExactImpact           bool       `json:"has_exact_impact,omitempty"`
	DominantUserShare        float64    `json:"dominant_user_share"`
	RescuedRatio             float64    `json:"rescued_ratio"`
	P95TTFTMs                int        `json:"p95_ttft_ms"`
	ConsecutiveAbnormal      int        `json:"consecutive_abnormal"`
	ConsecutiveHealthy       int        `json:"consecutive_healthy"`
	QuotaWindowLabel         string     `json:"quota_window_label,omitempty"`
	QuotaResetsAt            *time.Time `json:"quota_resets_at,omitempty"`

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

	// Live decision context populated on read in /api/overview (zero DB schema change)
	ProviderName         string                `json:"provider_name,omitempty"`
	DurationSeconds      int64                 `json:"duration_seconds"`
	BaselineFailureRatio float64               `json:"baseline_failure_ratio"`
	P95LatencyMs         int                   `json:"p95_latency_ms"`
	SupplierCredits      string                `json:"supplier_credits,omitempty"`
	ActiveKeyState       string                `json:"active_key_state,omitempty"`
	BalanceDisplay       string                `json:"balance_display,omitempty"`
	AffectedKeys         []AffectedKeySummary  `json:"affected_keys"`
	PeerProviders        []PeerProviderSummary `json:"peer_providers"`
	PrevalenceLevel      string                `json:"prevalence_level,omitempty"` // widespread | frequent | localized | isolated | rescued
	PrevalenceScore      float64               `json:"prevalence_score,omitempty"` // 0..100 unified ranking score
	ImpactTier           string                `json:"impact_tier,omitempty"`      // penetrating | rescued
	ImpactDomain         string                `json:"impact_domain,omitempty"`    // experience | latency | quota | cost | auth
	Family               string                `json:"family,omitempty"`
	IsPrecursor          bool                  `json:"is_precursor,omitempty"`
	ResolutionKind       string                `json:"resolution_kind,omitempty"` // recovered | quiet_retired | superseded
}

// PhenomenonEntityScope returns the canonical entity scope key so one entity (e.g. provider x model)
// keeps a single active phenomenon as its root cause evolves (latency -> outage -> quota), while
// model-level phenomena keep caller-side loops/limits distinct from supply/pool-exhaustion outages.
func PhenomenonEntityScope(entityKind string, cause CauseClass) string {
	if entityKind == "model" {
		if cause == CauseSingleUserLoop || cause == CauseCallerQuotaOrBilling {
			return "caller"
		}
		return "supply"
	}
	return "entity"
}

// PhenomenonEntityFingerprint computes the entity-unique deterministic identity hash.
func PhenomenonEntityFingerprint(sourceID, entityKind, entityRef, modelRef string, cause CauseClass) string {
	return PhenomenonFingerprint(sourceID, entityKind, entityRef, modelRef, PhenomenonEntityScope(entityKind, cause))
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
