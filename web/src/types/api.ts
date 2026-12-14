export type Lifecycle = 'emerging' | 'degraded' | 'resolved';
export type Confidence = 'observed' | 'suspected' | 'confirmed';
export type PublicState = 'operational' | 'degraded' | 'outage' | 'maintenance' | 'unknown';

export interface EvidenceItem {
  code: string;
  title: string;
  detail: string;
  points?: number;
  passed: boolean;
  metric_value?: number;
}

export interface ErrorSignature {
  provider_ref: string;
  model_ref: string;
  signature: string;
  http_status: number;
  error_kind: string;
  count: number;
  sample: string;
}

export interface ExternalSignal {
  entity_kind: string;
  entity_id: string;
  source_kind: string;
  topic: string;
  mentions: number;
  authors: number;
  confidence: number;
  observed_at: string;
}

export interface Phenomenon {
  id: string;
  fingerprint: string;
  episode_id: string;
  source_id: string;
  entity_kind: string;
  entity_ref: string;
  entity_display: string;
  model_ref?: string;
  provider_ref?: string;
  key_ref?: string;
  pool_id?: string;
  lifecycle: Lifecycle;
  cause: string;
  confidence: Confidence;
  cause_score: number;
  hot_score: number;
  supply_risk: number;
  single_user_loop: boolean;
  failover_rescued: boolean;
  confirmed_fact: boolean;
  silenced: boolean;
  eligible_requests: number;
  failed_requests: number;
  failure_ratio: number;
  affected_users: number;
  affected_orgs: number;
  dominant_user_share: number;
  rescued_ratio: number;
  p95_ttft_ms: number;
  headline: string;
  summary: string;
  public_draft: string;
  evidence: EvidenceItem[];
  error_signatures?: ErrorSignature[];
  external_signals: ExternalSignal[];
  llm_explanation?: string;
  latest_verdict?: string;
  opened_at: string;
  updated_at: string;
  resolved_at?: string;
}

export interface MatrixRow {
  model_ref: string;
  provider_ref: string;
  provider_name: string;
  eligible: number;
  succeeded: number;
  failed: number;
  failure_ratio: number;
  affected_users: number;
  rescued_ratio: number;
  p95_latency_ms: number;
  supplier_credits: string;
  active_key_state: string;
  balance_display: string;
}

export interface UserErrorEntry {
  bucket_at: string;
  rank: number;
  user_ref: string;
  org_ref: string;
  model_ref: string;
  requests: number;
  failed: number;
  failure_ratio: number;
  local_quota_count: number;
  upstream_quota_count: number;
  billing_rejected_count: number;
  forbidden_count: number;
  quota_scope_type?: string;
  quota_metric?: string;
  quota_window_kind?: string;
  quota_reset_at?: string;
  cost_units: string;
  dominant_error: string;
}

export interface SubscriptionProfile {
  id: string;
  pool_id: string;
  display_name: string;
  provider_ref: string;
  billing_mode: string;
  window_kind: string;
  window_seconds: number;
  timezone: string;
  reset_rule: string;
  consumption: string;
  manual_ceiling?: string;
  member_keys: string[];
  notes?: string;
  version: number;
  updated_at: string;
}

export interface QuotaBaseline {
  pool_id: string;
  profile_version: number;
  version: number;
  consumption_metric: string;
  ceiling: string;
  median: string;
  mad: string;
  sample_count: number;
  confidence: string;
  quarantined: boolean;
  quarantine_count: number;
  computed_at: string;
}

export interface TimeCell {
  label: string;
  state: PublicState;
}

export interface PublicModel {
  slug: string;
  name: string;
  group?: string;
  state: PublicState;
  since: string;
  updated_at: string;
  history: TimeCell[];
}

export interface PublicBanner {
  id: string;
  title: string;
  message: string;
  kind: 'info' | 'warning' | 'maintenance';
  starts_at: string;
  ends_at: string;
}

export interface PublicSnapshot {
  version: number;
  revision: string;
  site_title: string;
  site_subtitle: string;
  generated_at: string;
  valid_until: string;
  overall: PublicState;
  models: PublicModel[];
  banners?: PublicBanner[];
}

export interface PublicModelCatalogEntry {
  slug: string;
  name: string;
  group: string;
  model_ref: string;
  enabled: boolean;
  sort_order: number;
}

export interface StatusOverride {
  id: string;
  model_slug: string;
  state: PublicState;
  reason: string;
  actor_ref: string;
  starts_at: string;
  ends_at: string;
}

export interface AuditLog {
  id: string;
  ts: string;
  actor_ref: string;
  action: string;
  target_ref: string;
  detail: string;
  diff_hash: string;
}

export interface OverviewResponse {
  generated_at: string;
  source_id: string;
  gateway_type: string;
  last_poll_ok_at: string;
  last_error: string;
  data_stale: boolean;
  kpis: {
    requests_5m: number;
    failed_5m: number;
    rescued_5m: number;
    active_phenomena: number;
    supply_risks: number;
    single_user_loops: number;
  };
  hot_feed: Phenomenon[];
  supply_feed: Phenomenon[];
  single_user_feed: Phenomenon[];
  resolved_feed: Phenomenon[];
  matrix: MatrixRow[];
  top_users: UserErrorEntry[];
  profiles: SubscriptionProfile[];
  baselines: QuotaBaseline[];
  public_catalog: PublicModelCatalogEntry[];
  public_banners: PublicBanner[];
  public_overrides: StatusOverride[];
  public_snapshot?: PublicSnapshot;
  links?: {
    srenautix_url?: string;
    grafana_url?: string;
  };
}

export interface ExplanationResponse {
  summary: string;
  likely_mechanism: string;
  suggested_checks: string[];
  public_notice_hint: string;
  tokens_used: number;
  model: string;
  generated_at: string;
}
