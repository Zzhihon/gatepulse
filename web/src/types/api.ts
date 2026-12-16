export type Lifecycle = 'emerging' | 'degraded' | 'resolved';
export type Confidence = 'observed' | 'suspected' | 'confirmed';
export type PrevalenceLevel = 'widespread' | 'frequent' | 'localized' | 'isolated' | 'rescued';
export type ImpactTier = 'penetrating' | 'rescued';
export type ImpactDomain = 'experience' | 'latency' | 'quota' | 'cost' | 'auth' | 'cache';
export type ModelHealthStatus = 'healthy' | 'degraded' | 'critical';
export type KlineRange = '15m' | '1h' | '6h' | '24h' | '7d' | '14d' | '30d';
export type KlineMetric = 'failure' | 'latency' | 'cache' | 'rpm';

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
  user_visible_affected_users?: number;
  attempt_affected_users?: number;
  active_users_5m?: number;
  has_exact_impact?: boolean;
  dominant_user_share: number;
  rescued_ratio: number;
  p95_ttft_ms: number;
  quota_window_label?: string;
  quota_resets_at?: string;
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
  impact_tier?: ImpactTier | string;
  impact_domain?: ImpactDomain | string;
  family?: string;
  is_precursor?: boolean;
  resolution_kind?: 'recovered' | 'quiet_retired' | 'superseded' | string;
}

export type FamilyHealthStatus = 'healthy' | 'precursor' | 'degraded' | 'outage';

export interface FamilyHealthRow {
  family: string;
  status: FamilyHealthStatus | string;
  models: string[];
  active_providers: number;
  healthy_providers: number;
  degraded_providers: number;
  elasticity_ratio: number;
  eligible_5m: number;
  rpm_5m?: number;
  failed_5m: number;
  exhausted_5m: number;
  failure_ratio_5m: number;
  affected_users_5m: number;
  p50_ttft_ms: number;
  p95_ttft_ms: number;
  baseline_p95_ttft_ms: number;
  ttft_slope_ratio: number;
  cooldown_transitions_3m: number;
  active_phenomenon_id?: string;
  precursor_reasons: string[];
}

export interface RecentShock {
  id: string;
  entity_kind: string;
  entity_ref: string;
  entity_display: string;
  family?: string;
  model_ref?: string;
  provider_ref?: string;
  cause: string;
  cause_label: string;
  headline: string;
  severity: 'warning' | 'critical' | string;
  opened_at: string;
  resolved_at: string;
  duration_seconds: number;
  minutes_ago: number;
  peak_failure_ratio: number;
  failed_requests: number;
  affected_users: number;
  p95_ttft_ms: number;
  resolution_kind: 'recovered' | 'quiet_retired' | string;
  public_draft: string;
}

export interface EarlyWarningStatus {
  telegram_enabled: boolean;
  fast_metrics_available: boolean;
  exhausted_burst_2m: number;
  cooldown_burst_3m: number;
  active_precursors: number;
  active_criticals: number;
  recent_shocks_count: number;
  last_push_at?: string;
  last_push_status?: string;
}

export interface PhenomenonDetailResponse {
  phenomenon: Phenomenon;
  events?: unknown[];
  feedback?: unknown[];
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
  rpm?: number;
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
  rpm?: (number | null)[];
}

export interface ProviderHealthRow {
  provider_ref: string;
  provider_name: string;
  eligible: number;
  rpm?: number;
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
  rpm_5m?: number;
  rpm_baseline?: number;
  rpm_peak_5m?: number;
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
  family_health?: FamilyHealthRow[];
  recent_shocks?: RecentShock[];
  early_warning?: EarlyWarningStatus;
}

export interface KlineCandle {
  ts: string;
  open: number;
  high: number;
  low: number;
  close: number;
  requests: number;
  rpm?: number;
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
  family?: string;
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

export interface SessionSample {
  started_at: string;
  request_id: string;
  client_session_id: string;
  client_id: string;
  model_ref: string;
  final_model: string;
  provider_ref: string;
  provider_name: string;
  status: string;
  http_status: number;
  error_category: string;
  ttft_ms: number;
  duration_ms: number;
  attempt_count: number;
  reasoning_tokens: number;
  cache_hit_ratio_ppm: number;
  cost_credits: string;
  user_ref: string;
  wasted_wait_ms?: number;
  cache_gap_tokens?: number;
  sunk_cost_usd?: number;
  key_name?: string;
  attempt_total?: number;
}

export type SessionMode = 'fault' | 'opportunity';
export type SessionSort = 'recent' | 'waste' | 'cache_gap' | 'cost';

export type OpportunityWindow = '1h' | '6h' | '24h' | '7d';
export type OpportunityTrendRange = '6h' | '24h' | '7d';
export type OpportunityKind =
  | 'cache_truth'
  | 'timeout_switch'
  | 'rejected_pingpong'
  | 'serial_retry_wait'
  | 'hedge_sunk_cost'
  | 'midstream_retry';
export type OpportunityTaxType = 'wait' | 'cache' | 'cost';
export type OpportunitySeverity = 'high' | 'medium' | 'low';

export interface OpportunitySummary {
  recoverable_wait_ms: number;
  affected_200_requests: number;
  affected_users: number;
  timeout_switch_wait_ms: number;
  timeout_switch_requests: number;
  pingpong_4xx_wait_ms: number;
  pingpong_4xx_attempts: number;
  cache_gap_tokens: number;
  failover_cache_gap_tokens: number;
  theoretical_cache_tokens: number;
  actual_cache_tokens: number;
  weighted_cache_hit_ratio: number;
  low_cache_keys_count: number;
  severe_tear_requests: number;
  hedge_sunk_cost_usd: number;
  hedge_platform_cost_usd: number;
  hedge_lost_attempts: number;
  delivered_primary_cost_usd: number;
  hedge_cost_share: number;
  total_cache_subsidy_usd?: number;
  margin_inverted_keys_count?: number;
  midstream_retry_count?: number;
  failover_pairs_count?: number;
}

export interface OpportunityItem {
  id: string;
  kind: OpportunityKind;
  tax_type: OpportunityTaxType;
  severity: OpportunitySeverity;
  score: number;
  model_ref: string;
  provider_ref: string;
  provider_name: string;
  key_ref: string;
  key_name: string;
  trigger_code: string;
  trigger_label: string;
  requests: number;
  attempts: number;
  affected_users: number;
  failover_requests: number;
  severe_tear_requests: number;
  wasted_wait_ms: number;
  avg_wait_ms: number;
  max_wait_ms: number;
  avg_ttft_ms: number;
  theoretical_cache_tokens: number;
  actual_cache_tokens: number;
  cache_gap_tokens: number;
  failover_gap_tokens: number;
  cache_hit_ratio: number;
  model_best_cache_ratio: number;
  model_best_key_label: string;
  cache_gap_pp: number;
  sunk_cost_usd: number;
  platform_cost_usd: number;
  headline: string;
  quantified_bill: string;
  prescription: string;
  tradeoff_note: string;
  user_billed_cache_ratio?: number;
  guarantee_applied_requests?: number;
  guarantee_applied_ratio?: number;
  platform_subsidy_usd?: number;
  supplier_cost_usd?: number;
  user_paid_usd?: number;
  margin_inverted?: boolean;
  model_best_sample_count?: number;
  benchmark_low_sample?: boolean;
}

export interface CacheTruthKeyRow {
  provider_ref: string;
  provider_name: string;
  key_ref: string;
  key_name: string;
  requests: number;
  cache_hit_ratio: number;
  cache_gap_tokens: number;
  failover_requests: number;
  severe_tear_requests: number;
  avg_ttft_ms: number;
  delta_from_best_pp: number;
  user_billed_cache_ratio?: number;
  guarantee_applied_requests?: number;
  guarantee_applied_ratio?: number;
  supplier_cost_usd?: number;
  platform_subsidy_usd?: number;
  user_paid_usd?: number;
  margin_inverted?: boolean;
}

export interface CacheTruthModelRow {
  model_ref: string;
  best_cache_hit_ratio: number;
  worst_cache_hit_ratio: number;
  spread_pp: number;
  total_gap_tokens: number;
  best_sample_count?: number;
  benchmark_low_sample?: boolean;
  total_subsidy_usd?: number;
  keys: CacheTruthKeyRow[];
}

export interface ClientProtocolRow {
  client_id: string;
  in_protocol: string;
  out_protocol: string;
  converted: boolean;
  requests: number;
  rpm?: number;
  failed: number;
  interrupted: number;
  failure_ratio: number;
  interrupted_ratio: number;
  avg_ttft_ms: number;
  avg_ttfb_ms: number;
  cache_hit_ratio: number;
  has_cache_data: boolean;
  cache_gap_tokens: number;
  severe_tear_requests: number;
  user_paid_usd: number;
}

export interface FailoverPairRow {
  model_ref: string;
  from_provider: string;
  to_provider: string;
  pair_label: string;
  primary_failure_class: string;
  to_key_name: string;
  requests: number;
  affected_users: number;
  wasted_wait_ms: number;
  avg_wait_ms: number;
  max_wait_ms: number;
  cache_hit_ratio: number;
  has_cache_data: boolean;
  cache_gap_tokens: number;
}

export interface ProviderCrossModelRow {
  provider_ref: string;
  provider_name: string;
  affected_models_count: number;
  models: string[];
  total_wasted_wait_ms: number;
  total_cache_gap_tokens: number;
  total_sunk_cost_usd: number;
  total_subsidy_usd: number;
  opportunity_count: number;
  dominant_issue: string;
}

export type StageTimingGroup = 'client' | 'gateway' | 'upstream';

export interface StageTimingEntry {
  stage: string;
  label: string;
  group: StageTimingGroup;
  p50_ms: number;
  p95_ms: number;
}

export interface StageTimingsBreakdown {
  available: boolean;
  window: string;
  stages: StageTimingEntry[];
}

export interface OpportunitiesResponse {
  supported: boolean;
  window: OpportunityWindow;
  generated_at: string;
  bucket_coverage_hours: number;
  summary: OpportunitySummary;
  items: OpportunityItem[];
  cache_matrix: CacheTruthModelRow[];
  client_protocols?: ClientProtocolRow[];
  failover_pairs?: FailoverPairRow[];
  provider_cross_model?: ProviderCrossModelRow[];
  stage_timings?: StageTimingsBreakdown;
}

export type TuningWindow = '24h' | '7d';
export type TuningScopeKind = 'key_model' | 'provider_model' | 'provider' | 'model' | 'global';
export type TuningVerdict = 'improved' | 'regressed' | 'neutral' | 'collecting';

export interface TuningMetricSnapshot {
  requests_per_hr: number;
  wasted_wait_ms_per_hr: number;
  cache_hit_ratio: number;
  has_cache_data: boolean;
  cache_gap_tokens_per_hr: number;
  sunk_cost_usd_per_hr: number;
  subsidy_usd_per_hr: number;
}

export interface TuningImpactComparison {
  verdict: TuningVerdict;
  before_hours: number;
  after_hours: number;
  before: TuningMetricSnapshot;
  after: TuningMetricSnapshot;
  wait_delta_pct: number;
  cache_delta_pp: number;
  cost_delta_pct: number;
  summary_text: string;
}

export interface TuningCheckpointView {
  id: string;
  created_at: string;
  applied_at: string;
  actor: string;
  scope_kind: TuningScopeKind;
  opportunity_kind: string;
  model_ref: string;
  provider_ref: string;
  provider_name: string;
  key_ref: string;
  key_name: string;
  trigger_code: string;
  action_label: string;
  note: string;
  impact: TuningImpactComparison;
}

export interface TuningListResponse {
  window: TuningWindow;
  items: TuningCheckpointView[];
}

export interface CreateTuningPayload {
  scope_kind: TuningScopeKind;
  opportunity_kind: string;
  model_ref?: string;
  provider_ref?: string;
  provider_name?: string;
  key_ref?: string;
  key_name?: string;
  trigger_code?: string;
  action_label: string;
  note?: string;
  applied_at?: string;
}

export interface OpportunityTrendPoint {
  ts: string;
  end_ts: string;
  requests: number;
  attempts: number;
  wasted_wait_ms: number;
  cache_hit_ratio: number;
  has_cache_data: boolean;
  cache_gap_tokens: number;
  failover_gap_tokens: number;
  sunk_cost_usd: number;
  avg_ttft_ms: number;
}

export interface OpportunityTrendResponse {
  supported: boolean;
  kind: string;
  range: string;
  interval_seconds: number;
  model_ref: string;
  provider_ref: string;
  key_ref: string;
  trigger_code: string;
  points: OpportunityTrendPoint[];
}

export interface RequestAttemptItem {
  attempt_no: number;
  attempt_index: number;
  attempt_kind: string;
  provider_ref: string;
  provider_name: string;
  key_ref: string;
  key_name: string;
  endpoint_name: string;
  result: string;
  failure_class: string;
  http_status: number;
  upstream_error_kind: string;
  completion_status: string;
  health_outcome: string;
  next_action: string;
  route_reason: string;
  started_at: string;
  offset_ms: number;
  latency_ms: number;
  upstream_ttft_ms: number;
  tps: number;
  delivered_to_user: boolean;
  bill_to_user: boolean;
  theoretical_cache_tokens: number;
  actual_cache_tokens: number;
  cache_gap_tokens: number;
  cache_hit_ratio: number;
  supplier_cost_usd: number;
  platform_cost_usd: number;
}

export interface RequestWaterfallResponse {
  supported: boolean;
  request_id: string;
  client_session_id: string;
  client_id: string;
  requested_model: string;
  final_model: string;
  status: string;
  http_status: number;
  user_ref: string;
  started_at: string;
  completed_at: string;
  duration_ms: number;
  ttft_ms: number;
  ttfb_ms: number;
  pre_attempt_ms: number;
  prior_attempts_wait_ms: number;
  winning_attempt_ms: number;
  cache_read_tokens: number;
  cache_theoretical_tokens: number;
  cache_hit_ratio: number;
  cache_gap_tokens: number;
  client_cost_usd: number;
  total_supplier_cost_usd: number;
  sunk_supplier_cost_usd: number;
  gateway_detail_url: string;
  attempts: RequestAttemptItem[];
}

export interface SessionsResponse {
  supported: boolean;
  model: string;
  provider: string;
  from: string;
  to: string;
  items: SessionSample[];
}

export type InsightsWindow = '1h' | '24h';

export interface FanoutCostLeak {
  provider_ref: string;
  provider_name: string;
  total_attempts: number;
  undelivered_attempts: number;
  hedge_lost_attempts: number;
  undelivered_supplier_cost_units?: string;
  undelivered_supplier_credits?: string;
}

export interface FanoutTaxInsight {
  llm_requests: number;
  total_attempts: number;
  amplification_ratio: number;
  primary_attempts: number;
  failover_attempts: number;
  hedge_attempts: number;
  hedge_lost_attempts: number;
  retry_attempts: number;
  delivered_ratio: number;
  undelivered_attempts: number;
  total_supplier_cost_units?: string;
  undelivered_supplier_cost_units?: string;
  hedge_lost_supplier_cost_units?: string;
  total_client_cost_units?: string;
  total_supplier_credits?: string;
  undelivered_supplier_credits?: string;
  hedge_lost_supplier_credits?: string;
  total_client_credits?: string;
  fallback_billing_ratio: number;
  top_cost_leaks: FanoutCostLeak[];
}

export interface CacheTearingProvider {
  provider_ref: string;
  provider_name: string;
  attempts: number;
  cache_gap_tokens: number;
  theoretical_cache_tokens: number;
  gap_ratio: number;
  affinity_matched_ratio: number;
}

export interface CacheTearingInsight {
  theoretical_cache_tokens: number;
  actual_cache_tokens: number;
  cache_gap_tokens: number;
  gap_ratio: number;
  affinity_matched_ratio: number;
  converted_ratio: number;
  affinity_miss_gap_tokens: number;
  converted_gap_tokens: number;
  cache_write_5m_tokens: number;
  top_tearing_providers: CacheTearingProvider[];
}

export interface ModelRemapItem {
  requested_model: string;
  final_model: string;
  count: number;
}

export interface ClientExperienceItem {
  client_id: string;
  requests: number;
  success_ratio: number;
  interrupted_ratio: number;
  avg_ttft_ms: number;
}

export interface ProtocolConversionItem {
  in_protocol: string;
  out_protocol: string;
  requests: number;
  failure_ratio: number;
}

export interface SilentDegradationInsight {
  total_llm_requests: number;
  model_remap_count: number;
  model_remap_ratio: number;
  effort_downgrade_count: number;
  effort_downgrade_ratio: number;
  reasoning_heavy_count: number;
  reasoning_heavy_ratio: number;
  avg_reasoning_to_output_ratio: number;
  avg_ttfb_ms: number;
  avg_prefill_queue_ms: number;
  top_remaps: ModelRemapItem[];
  top_clients: ClientExperienceItem[];
  protocol_conversions: ProtocolConversionItem[];
}

export interface VIPCustomerImpact {
  rank: number;
  vip_ref: string;
  org_ref: string;
  top_client_id: string;
  top_model: string;
  requests: number;
  rpm?: number;
  failed: number;
  failure_ratio: number;
  interrupted: number;
  cost_units?: string;
  cost_credits?: string;
  p95_ttft_ms: number;
  latest_failed_session_id: string;
  latest_failed_request_id: string;
}

export interface VIPImpactInsight {
  total_client_cost_units?: string;
  total_client_credits?: string;
  top_vip_cost_share: number;
  revenue_at_risk_ratio: number;
  degraded_vip_count: number;
  vips: VIPCustomerImpact[];
}

export interface P0InsightsResponse {
  supported: boolean;
  window: InsightsWindow;
  generated_at: string;
  data_source?: 'local_5m_buckets' | 'live_pg';
  fanout_tax?: FanoutTaxInsight | null;
  cache_tearing?: CacheTearingInsight | null;
  silent_degradation?: SilentDegradationInsight | null;
  vip_impact?: VIPImpactInsight | null;
}
