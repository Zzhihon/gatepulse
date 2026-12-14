import { useMemo, useState } from 'react';
import {
  ArrowRightLeft,
  Cpu,
  Gauge,
  Layers,
} from 'lucide-react';
import type {
  ClientProtocolRow,
  FailoverPairRow,
  OpportunityWindow,
  ProviderCrossModelRow,
  StageTimingEntry,
  StageTimingGroup,
  StageTimingsBreakdown,
} from '../types/api';
import {
  cleanProviderDisplay,
  formatLatencyMs,
  formatOpportunityKindLabel,
  formatPct,
  formatTokensShort,
  formatUSD,
  formatWaitDuration,
  isRawUUID,
} from '../utils/format';

interface TrafficClientsPanelProps {
  window: OpportunityWindow;
  failoverPairs: FailoverPairRow[];
  clientProtocols: ClientProtocolRow[];
  providerCrossModel: ProviderCrossModelRow[];
  stageTimings?: StageTimingsBreakdown;
}

const CORE_ADDITIVE_STAGES = new Set([
  'body_read',
  'auth',
  'parse',
  'plan',
  'queue_prepare',
  'prior_attempts',
]);

function stageGroupInfo(group: StageTimingGroup): { label: string; cls: string; dotCls: string } {
  switch (group) {
    case 'client':
      return { label: '客户端上传', cls: 'badge-cobalt', dotCls: 'st-dot-client' };
    case 'gateway':
      return { label: '网关内部', cls: 'badge-ok', dotCls: 'st-dot-gateway' };
    case 'upstream':
    default:
      return { label: '前序尝试', cls: 'badge-warn', dotCls: 'st-dot-upstream' };
  }
}

function stageDisplayLabel(entry: StageTimingEntry): string {
  if (entry.label && entry.label.trim()) return entry.label;
  switch (entry.stage) {
    case 'body_read':
      return '请求体上传 (body_read)';
    case 'auth':
      return '鉴权校验 (auth)';
    case 'parse':
      return '协议解析 (parse)';
    case 'plan':
      return '路由规划 (plan)';
    case 'queue_prepare':
      return '排队与计费准备 (queue_prepare)';
    case 'prior_attempts':
      return '前序失败重试 (prior_attempts)';
    case 'pre_upstream':
      return '发往上游前总耗时 (pre_upstream)';
    case 'first_byte_relay':
      return '首字节回传 (first_byte_relay)';
    default:
      return entry.stage;
  }
}

function failureClassBadge(cls?: string): { label: string; badgeCls: 'crit' | 'warn' | 'neutral' } {
  const s = (cls ?? '').toUpperCase();
  if (!s) return { label: '失败切流', badgeCls: 'warn' };
  if (s.includes('TIMEOUT')) return { label: '超时切流', badgeCls: 'crit' };
  if (s.includes('400') || s.includes('REJECT')) return { label: '400 拒收', badgeCls: 'warn' };
  if (s.includes('404') || s.includes('NOT_FOUND')) return { label: '404 映射', badgeCls: 'crit' };
  if (s.includes('429') || s.includes('RATE')) return { label: '429 限流', badgeCls: 'warn' };
  if (s.includes('5XX') || s.includes('500') || s.includes('502') || s.includes('503')) {
    return { label: '5xx 报错', badgeCls: 'crit' };
  }
  return { label: cls || '失败切流', badgeCls: 'warn' };
}

export function TrafficClientsPanel({
  window: oppWin,
  failoverPairs,
  clientProtocols,
  providerCrossModel,
  stageTimings,
}: TrafficClientsPanelProps) {
  const [stagePctMode, setStagePctMode] = useState<'p95' | 'p50'>('p95');

  const stageSummary = useMemo(() => {
    if (!stageTimings?.available || !stageTimings.stages?.length) return null;
    const stages = stageTimings.stages;
    const additive = stages.filter((s) => CORE_ADDITIVE_STAGES.has(s.stage));
    const barSource = additive.length > 0 ? additive : stages;

    const getVal = (s: StageTimingEntry) =>
      Math.max(0, stagePctMode === 'p95' ? s.p95_ms : s.p50_ms);

    let clientMs = 0;
    let gatewayMs = 0;
    let upstreamMs = 0;
    for (const s of barSource) {
      const v = getVal(s);
      if (s.group === 'client') clientMs += v;
      else if (s.group === 'gateway') gatewayMs += v;
      else upstreamMs += v;
    }
    const total = Math.max(0.001, clientMs + gatewayMs + upstreamMs);
    const maxStageMs = Math.max(1, ...stages.map((s) => Math.max(s.p95_ms, s.p50_ms, 0)));

    return {
      clientMs,
      gatewayMs,
      upstreamMs,
      totalMs: clientMs + gatewayMs + upstreamMs,
      clientPct: (clientMs / total) * 100,
      gatewayPct: (gatewayMs / total) * 100,
      upstreamPct: (upstreamMs / total) * 100,
      maxStageMs,
      stages,
    };
  }, [stageTimings, stagePctMode]);

  return (
    <div className="mg-panel">
      {/* Section 1: Failover Pair A -> B Loss Ranking */}
      <div className="mg-section">
        <div className="mg-section-head">
          <div className="mg-section-title-group">
            <ArrowRightLeft size={13} className="text-amber" />
            <span className="mg-section-title">切流链路 A → B 损耗排行</span>
            <span className="badge badge-neutral mono">{failoverPairs.length} 条</span>
          </div>
          <span className="mg-section-sub">近 {oppWin} 跨供应商切流空等与接盘缓存撕裂</span>
        </div>

        {failoverPairs.length === 0 ? (
          <div className="mg-empty">当前窗口暂无跨供应商切流损耗链路。</div>
        ) : (
          <div className="mg-list">
            {failoverPairs.slice(0, 12).map((pair, idx) => {
              const pairLabel =
                pair.pair_label?.trim() ||
                `${cleanProviderDisplay('', pair.from_provider)} → ${cleanProviderDisplay('', pair.to_provider)}`;
              const failTag = failureClassBadge(pair.primary_failure_class);
              const keyLabel =
                pair.to_key_name && !isRawUUID(pair.to_key_name) ? pair.to_key_name : '';
              const waitCls =
                pair.avg_wait_ms >= 8000 || pair.wasted_wait_ms >= 600_000
                  ? 'text-crit'
                  : 'text-warn';
              const cacheCls =
                pair.cache_hit_ratio < 0.5
                  ? 'text-crit'
                  : pair.cache_hit_ratio < 0.78
                    ? 'text-warn'
                    : 'text-ok';

              return (
                <div
                  key={`${pair.model_ref}-${pair.from_provider}-${pair.to_provider}-${pair.primary_failure_class}-${idx}`}
                  className="mg-pair-row"
                >
                  <span className={`lb-rank ${idx < 2 ? 'top-warn' : ''}`}>#{idx + 1}</span>
                  <div className="mg-pair-main">
                    <div className="mg-pair-top">
                      <span className="mg-pair-label" title={pairLabel}>
                        {pairLabel}
                      </span>
                      <span className="badge badge-neutral mono mg-mini-pill" title={pair.model_ref}>
                        {pair.model_ref}
                      </span>
                      <span className={`badge badge-${failTag.badgeCls} mono mg-mini-pill`}>
                        {failTag.label}
                      </span>
                    </div>
                    <div className="mg-pair-sub mono">
                      <span>波及 {pair.affected_users} 人</span>
                      {keyLabel && <span>· 接盘密钥 {keyLabel}</span>}
                      {pair.max_wait_ms > 0 && (
                        <span>· 峰值 {formatWaitDuration(pair.max_wait_ms)}</span>
                      )}
                    </div>
                  </div>
                  <div className="mg-pair-metrics mono">
                    <div className={`mg-pair-primary ${waitCls}`}>
                      {pair.requests.toLocaleString()} 次 · 均等 {formatWaitDuration(pair.avg_wait_ms)}
                    </div>
                    <div className="mg-pair-meta">
                      累计 {formatWaitDuration(pair.wasted_wait_ms)}
                      {pair.has_cache_data && (
                        <>
                          {' · 缓存 '}
                          <span className={cacheCls}>{formatPct(pair.cache_hit_ratio, 1)}</span>
                          {pair.cache_gap_tokens > 0 && (
                            <span> (缺 {formatTokensShort(pair.cache_gap_tokens)})</span>
                          )}
                        </>
                      )}
                    </div>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* Section 2: IDE Client × Protocol Conversion Matrix */}
      <div className="mg-section">
        <div className="mg-section-head">
          <div className="mg-section-title-group">
            <Cpu size={13} className="text-cobalt" />
            <span className="mg-section-title">IDE 客户端 × 协议转换</span>
            <span className="badge badge-neutral mono">{clientProtocols.length} 组</span>
          </div>
          <span className="mg-section-sub">区分原生协议与跨协议转换对缓存、首字与中断的影响</span>
        </div>

        {clientProtocols.length === 0 ? (
          <div className="mg-empty">当前窗口暂无 IDE 客户端与协议转换聚合数据。</div>
        ) : (
          <div className="mg-table-wrap">
            <table className="mg-table">
              <thead>
                <tr>
                  <th>客户端 · 协议路径</th>
                  <th className="num">请求量</th>
                  <th className="num">缓存命中</th>
                  <th className="num">均 TTFT</th>
                  <th className="num">失败 / 中断</th>
                </tr>
              </thead>
              <tbody>
                {clientProtocols.slice(0, 14).map((cp, idx) => {
                  const protoPath = `${cp.in_protocol || 'unknown'} → ${cp.out_protocol || cp.in_protocol || 'unknown'}`;
                  const cacheCls = !cp.has_cache_data
                    ? 'text-muted'
                    : cp.cache_hit_ratio < 0.55
                      ? 'text-crit'
                      : cp.cache_hit_ratio < 0.78
                        ? 'text-warn'
                        : 'text-ok';
                  const failCls =
                    cp.failure_ratio >= 0.05
                      ? 'text-crit'
                      : cp.failure_ratio >= 0.015
                        ? 'text-warn'
                        : 'text-ok';
                  const intrCls = cp.interrupted_ratio >= 0.04 ? 'text-warn' : 'text-muted';

                  return (
                    <tr
                      key={`${cp.client_id}-${cp.in_protocol}-${cp.out_protocol}-${cp.converted}-${idx}`}
                    >
                      <td>
                        <div className="mg-cp-cell">
                          <div className="mg-cp-head">
                            <span className="mg-cp-client" title={cp.client_id}>
                              {cp.client_id || 'unknown'}
                            </span>
                            {cp.converted ? (
                              <span className="badge badge-cobalt mg-mini-pill">协议转换</span>
                            ) : (
                              <span className="badge badge-neutral mg-mini-pill">原生直通</span>
                            )}
                          </div>
                          <div className="mg-cp-proto mono" title={protoPath}>
                            {protoPath}
                          </div>
                        </div>
                      </td>
                      <td className="num mono">
                        <div className="mg-cell-main">{cp.requests.toLocaleString()}</div>
                        {cp.user_paid_usd > 0 && (
                          <div className="mg-cell-sub">{formatUSD(cp.user_paid_usd)}</div>
                        )}
                      </td>
                      <td className="num mono">
                        <div className={`mg-cell-main ${cacheCls}`}>
                          {cp.has_cache_data ? formatPct(cp.cache_hit_ratio, 1) : '—'}
                        </div>
                        {cp.has_cache_data && (
                          <div className="mg-cell-sub">
                            {cp.severe_tear_requests > 0
                              ? `撕裂 ${cp.severe_tear_requests}`
                              : cp.cache_gap_tokens > 0
                                ? `缺 ${formatTokensShort(cp.cache_gap_tokens)}`
                                : '平稳'}
                          </div>
                        )}
                      </td>
                      <td className="num mono">
                        <div className="mg-cell-main">{formatLatencyMs(cp.avg_ttft_ms)}</div>
                        {cp.avg_ttfb_ms > 0 && (
                          <div className="mg-cell-sub">TTFB {formatLatencyMs(cp.avg_ttfb_ms)}</div>
                        )}
                      </td>
                      <td className="num mono">
                        <div className={`mg-cell-main ${failCls}`}>
                          {formatPct(cp.failure_ratio, 1)}
                        </div>
                        <div className={`mg-cell-sub ${intrCls}`}>
                          中断 {formatPct(cp.interrupted_ratio, 1)}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {/* Section 3: Cross-Model Degraded Providers */}
      <div className="mg-section">
        <div className="mg-section-head">
          <div className="mg-section-title-group">
            <Layers size={13} className="text-crit" />
            <span className="mg-section-title">跨模型劣质供应商</span>
            <span className="badge badge-neutral mono">{providerCrossModel.length} 家</span>
          </div>
          <span className="mg-section-sub">在 2 个及以上模型同时出现显著效能损耗的上游渠道</span>
        </div>

        {providerCrossModel.length === 0 ? (
          <div className="mg-empty">当前窗口未发现跨多模型同时劣化的供应商。</div>
        ) : (
          <div className="mg-cross-grid">
            {providerCrossModel.map((prov) => {
              const name = cleanProviderDisplay(prov.provider_name, prov.provider_ref);
              const domLabel = formatOpportunityKindLabel(prov.dominant_issue);
              return (
                <div key={prov.provider_ref || name} className="mg-cross-card">
                  <div className="mg-cross-head">
                    <span className="mg-cross-name" title={name}>
                      {name}
                    </span>
                    <div className="mg-cross-badges">
                      <span className="badge badge-crit mono mg-mini-pill">
                        跨 {prov.affected_models_count} 模型
                      </span>
                      <span className="badge badge-warn mg-mini-pill">{domLabel}</span>
                    </div>
                  </div>

                  {prov.models && prov.models.length > 0 && (
                    <div className="mg-cross-models mono">
                      {prov.models.slice(0, 6).map((m) => (
                        <span key={m} className="mg-model-chip" title={m}>
                          {m}
                        </span>
                      ))}
                      {prov.models.length > 6 && (
                        <span className="mg-model-chip">+{prov.models.length - 6}</span>
                      )}
                    </div>
                  )}

                  <div className="mg-cross-metrics mono">
                    {prov.total_wasted_wait_ms > 0 && (
                      <span>
                        空等 <strong className="text-warn">{formatWaitDuration(prov.total_wasted_wait_ms)}</strong>
                      </span>
                    )}
                    {prov.total_cache_gap_tokens > 0 && (
                      <span>
                        失缓 <strong>{formatTokensShort(prov.total_cache_gap_tokens)}</strong>
                      </span>
                    )}
                    {prov.total_subsidy_usd > 0 && (
                      <span>
                        补贴 <strong className="text-crit">{formatUSD(prov.total_subsidy_usd)}</strong>
                      </span>
                    )}
                    {prov.total_sunk_cost_usd > 0 && (
                      <span>
                        沉没 <strong className="text-cobalt">{formatUSD(prov.total_sunk_cost_usd)}</strong>
                      </span>
                    )}
                    <span className="text-muted">{prov.opportunity_count} 项优化</span>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* Section 4: Pre-Attempt Stage Timings (Client Upload vs Gateway Internal vs Prior Attempts) */}
      {stageSummary && (
        <div className="mg-section">
          <div className="mg-section-head">
            <div className="mg-section-title-group">
              <Gauge size={13} className="text-ok" />
              <span className="mg-section-title">前置耗时分段（客户端上传 vs 网关内部）</span>
              <span className="badge badge-neutral mono">
                {stageTimings?.window || oppWin}
              </span>
            </div>

            <div className="seg-group seg-compact" role="group" aria-label="耗时分位数切换">
              <button
                type="button"
                className={`seg-btn ${stagePctMode === 'p95' ? 'active' : ''}`}
                onClick={() => setStagePctMode('p95')}
              >
                P95
              </button>
              <button
                type="button"
                className={`seg-btn ${stagePctMode === 'p50' ? 'active' : ''}`}
                onClick={() => setStagePctMode('p50')}
              >
                P50
              </button>
            </div>
          </div>

          {/* Stacked Group Comparison Bar */}
          <div className="st-overview">
            <div className="st-stacked-bar" aria-label="前置耗时构成对比条">
              {stageSummary.clientMs > 0 && (
                <div
                  className="st-seg st-seg-client"
                  style={{ width: `${Math.max(2, stageSummary.clientPct).toFixed(1)}%` }}
                  title={`客户端上传 (body_read): ${formatLatencyMs(stageSummary.clientMs)}`}
                />
              )}
              {stageSummary.gatewayMs > 0 && (
                <div
                  className="st-seg st-seg-gateway"
                  style={{ width: `${Math.max(2, stageSummary.gatewayPct).toFixed(1)}%` }}
                  title={`网关内部 (auth/parse/plan/queue_prepare): ${formatLatencyMs(stageSummary.gatewayMs)}`}
                />
              )}
              {stageSummary.upstreamMs > 0 && (
                <div
                  className="st-seg st-seg-upstream"
                  style={{ width: `${Math.max(2, stageSummary.upstreamPct).toFixed(1)}%` }}
                  title={`前序尝试 (prior_attempts): ${formatLatencyMs(stageSummary.upstreamMs)}`}
                />
              )}
            </div>

            <div className="st-legend mono">
              <span>
                <i className="leg-dot st-dot-client" />
                客户端上传 {formatLatencyMs(stageSummary.clientMs)} (
                {Math.round(stageSummary.clientPct)}%)
              </span>
              <span>
                <i className="leg-dot st-dot-gateway" />
                网关内部 {formatLatencyMs(stageSummary.gatewayMs)} (
                {Math.round(stageSummary.gatewayPct)}%)
              </span>
              <span>
                <i className="leg-dot st-dot-upstream" />
                前序尝试 {formatLatencyMs(stageSummary.upstreamMs)} (
                {Math.round(stageSummary.upstreamPct)}%)
              </span>
            </div>
          </div>

          {/* Detailed Per-Stage P50 & P95 Bars */}
          <div className="st-stage-list">
            {stageSummary.stages.map((s) => {
              const g = stageGroupInfo(s.group);
              const focusMs = stagePctMode === 'p95' ? s.p95_ms : s.p50_ms;
              const widthPct = Math.max(
                focusMs > 0 ? 3 : 0,
                Math.min(100, (focusMs / stageSummary.maxStageMs) * 100),
              );
              const barCls =
                s.group === 'client'
                  ? 'st-seg-client'
                  : s.group === 'gateway'
                    ? 'st-seg-gateway'
                    : 'st-seg-upstream';

              return (
                <div key={s.stage} className="st-stage-row">
                  <div className="st-stage-label" title={stageDisplayLabel(s)}>
                    <span className={`badge ${g.cls} mg-mini-pill`}>{g.label}</span>
                    <span className="st-stage-name">{stageDisplayLabel(s)}</span>
                  </div>
                  <div className="st-bar-track">
                    <div className={`st-bar-fill ${barCls}`} style={{ width: `${widthPct.toFixed(1)}%` }} />
                  </div>
                  <div className="st-stage-vals mono">
                    <span className={stagePctMode === 'p50' ? 'st-val-focus' : 'text-muted'}>
                      P50 {formatLatencyMs(s.p50_ms)}
                    </span>
                    <span className="text-muted">·</span>
                    <span className={stagePctMode === 'p95' ? 'st-val-focus' : 'text-muted'}>
                      P95 {formatLatencyMs(s.p95_ms)}
                    </span>
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
}
