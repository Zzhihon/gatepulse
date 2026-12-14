export type Lifecycle = 'emerging' | 'degraded' | 'resolved';
export type Confidence = 'observed' | 'suspected' | 'confirmed';
export type PrevalenceLevel = 'widespread' | 'frequent' | 'localized' | 'isolated';
export type ImpactDomain = 'experience' | 'latency' | 'quota' | 'cost' | 'auth' | 'cache';
export type ModelHealthStatus = 'healthy' | 'degraded' | 'critical';
export type KlineRange = '15m' | '1h' | '6h' | '24h' | '7d' | '14d' | '30d';
export type KlineMetric = 'failure' | 'latency' | 'cache';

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

export interface AffectedKeySummary {
  key_ref: string;
  key_name: string;
  eligible: number;
  failed: number;
  failure_ratio: number;
  auth_failed: number;
  upstream_limited: number;
  upstream_5xx: number;
  key_state: string;
  balance_display: string;
}

export interface PeerProviderSummary {
  provider_ref: string;
  provider_name: string;
  eligible: number;
  failed: number;
  failure_ratio: number;
  rescued_ratio: number;
  is_current: boolean;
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
  llm_explanation?: string;
  opened_at: string;
  updated_at: string;
  resolved_at?: string;
  // Enriched read-time context
  provider_name?: string;
  duration_seconds: number;
  baseline_failure_ratio: number;
  p95_latency_ms: number;
  supplier_credits?: string;
  active_key_state?: string;
  balance_display?: string;
  affected_keys?: AffectedKeySummary[];
  peer_providers?: PeerProviderSummary[];
  prevalence_level?: PrevalenceLevel | string;
  prevalence_score?: number;
  impact_domain?: ImpactDomain | string;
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

export interface ModelHealthRow {
  model_ref: string;
  eligible: number;
  failed: number;
  success_ratio: number;
  p50_ttft_ms: number;
  p95_ttft_ms: number;
  p95_latency_ms: number;
  cache_hit_ratio: number;
  has_cache_data?: boolean;
  has_ttft_data?: boolean;
  avg_tps: number;
  interrupted_ratio: number;
  empty_output_ratio: number;
  client_credits: string;
  supplier_credits: string;
  wasted_fail_credits: string;
  rescued: number;
  affected_users: number;
  active_issue_count: number;
  status: ModelHealthStatus | string;
}

export interface BusinessSparklines {
  timestamps: string[];
  cache_hit: (number | null)[];
  p95_ttft_ms: (number | null)[];
  success_ratio: (number | null)[];
  requests?: (number | null)[];
}

export interface ProviderHealthRow {
  provider_ref: string;
  provider_name: string;
  eligible: number;
  failed: number;
  success_ratio: number;
  rescued: number;
  p95_latency_ms: number;
  supplier_credits: string;
  active_issue_count: number;
  affected_users: number;
  active_key_state: string;
  balance_display: string;
  status: ModelHealthStatus | string;
}

export interface BusinessHealth {
  cache_hit_ratio: number;
  cache_hit_baseline_ratio: number;
  has_cache_data?: boolean;
  has_ttft_data?: boolean;
  p50_ttft_ms: number;
  p95_ttft_ms: number;
  p95_latency_ms: number;
  avg_tps: number;
  success_ratio: number;
  success_baseline_ratio: number;
  rescued_count_5m: number;
  interrupted_ratio: number;
  empty_output_ratio: number;
  client_credits_5m: string;
  supplier_credits_5m: string;
  wasted_fail_credits_5m: string;
  affected_users_5m: number;
  model_health_grid: ModelHealthRow[];
  sparklines?: BusinessSparklines;
  provider_health_grid?: ProviderHealthRow[];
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
  business_health?: BusinessHealth;
  ranked_issues?: Phenomenon[];
  hot_feed: Phenomenon[];
  supply_feed: Phenomenon[];
  single_user_feed: Phenomenon[];
  resolved_feed: Phenomenon[];
  matrix: MatrixRow[];
}

export interface KlineCandle {
  ts: string;
  open: number;
  high: number;
  low: number;
  close: number;
  requests: number;
  failed: number;
  affected_users: number;
  rescued: number;
  supplier_credits: string;
  p95_ms: number;
  cache_hit_ratio: number;
  has_cache_data?: boolean;
  auth_failed: number;
  upstream_limited: number;
  upstream_5xx: number;
  interrupted: number;
  empty_output: number;
  wasted_fail_credits: string;
}

export interface KlineResponse {
  model: string;
  provider: string;
  provider_name: string;
  range: KlineRange;
  metric: KlineMetric;
  interval_seconds: number;
  from: string;
  to: string;
  baseline?: number;
  has_cache_data?: boolean;
  candles: KlineCandle[];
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
