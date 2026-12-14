import { useEffect, useRef, useState } from 'react';
import {
  Check,
  ChevronRight,
  Copy,
  Cpu,
  Flame,
  Layers,
  RefreshCw,
  ShieldAlert,
} from 'lucide-react';
import { api } from '../api/client';
import type {
  InsightsWindow,
  KlineMetric,
  P0InsightsResponse,
  VIPCustomerImpact,
} from '../types/api';
import {
  abbreviateId,
  copyToClipboard,
  formatLatencyMs,
  formatPct,
  formatTokensCompact,
  isRawUUID,
  resolveInsightCredits,
} from '../utils/format';

interface P0InsightsBandProps {
  refreshTick: number;
  onSelectProvider: (providerRef: string, providerName: string, metric?: KlineMetric) => void;
  onNotify: (msg: string) => void;
}

function cleanProviderName(name?: string, ref?: string): string {
  if (name && !isRawUUID(name)) return name;
  if (ref && !isRawUUID(ref)) return ref;
  return ref ? `渠道(${ref.slice(0, 6)})` : '未知渠道';
}

function isVipDegraded(v: VIPCustomerImpact): boolean {
  const intrRatio = v.requests > 0 ? v.interrupted / v.requests : 0;
  return (
    (v.failed >= 2 && v.failure_ratio >= 0.05) ||
    (v.interrupted >= 2 && intrRatio >= 0.05) ||
    v.p95_ttft_ms >= 15000
  );
}

export function P0InsightsBand({
  refreshTick,
  onSelectProvider,
  onNotify,
}: P0InsightsBandProps) {
  const [win, setWin] = useState<InsightsWindow>('1h');
  const [cacheByWin, setCacheByWin] = useState<Partial<Record<InsightsWindow, P0InsightsResponse>>>({});
  const [loading, setLoading] = useState<boolean>(true);
  const [error, setError] = useState<string>('');
  const [reloadNonce, setReloadNonce] = useState<number>(0);
  const [vipExpanded, setVipExpanded] = useState<boolean>(false);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const copyTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError('');

    api
      .insights(win)
      .then((res) => {
        if (cancelled) return;
        setCacheByWin((prev) => ({ ...prev, [win]: res }));
      })
      .catch((err) => {
        if (cancelled) return;
        setError(err instanceof Error ? err.message : '加载深度洞察失败');
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [win, refreshTick, reloadNonce]);

  const data = cacheByWin[win] ?? null;

  // Gracefully hide when backend reports p0_insights_v1 is not supported
  if (!loading && data && !data.supported) {
    return null;
  }

  const handleCopy = async (value: string, key: string, toastMsg: string) => {
    if (!value) return;
    const ok = await copyToClipboard(value);
    if (ok) {
      setCopiedKey(key);
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = window.setTimeout(() => {
        setCopiedKey((cur) => (cur === key ? null : cur));
      }, 1600);
      onNotify(toastMsg);
    } else {
      onNotify('复制失败，请手动选中复制');
    }
  };

  const fanout = data?.fanout_tax ?? null;
  const cache = data?.cache_tearing ?? null;
  const silent = data?.silent_degradation ?? null;
  const vip = data?.vip_impact ?? null;

  // Card 1: Fanout stacked shares
  const fanoutBar = (() => {
    if (!fanout) return { primary: 100, failover: 0, hedge: 0, retry: 0, total: 0 };
    const total = Math.max(
      1,
      fanout.primary_attempts + fanout.failover_attempts + fanout.hedge_attempts + fanout.retry_attempts,
    );
    return {
      primary: (fanout.primary_attempts / total) * 100,
      failover: (fanout.failover_attempts / total) * 100,
      hedge: (fanout.hedge_attempts / total) * 100,
      retry: (fanout.retry_attempts / total) * 100,
      total: fanout.total_attempts || total,
    };
  })();

  const ampCls =
    (fanout?.amplification_ratio ?? 1) >= 1.8
      ? 'crit'
      : (fanout?.amplification_ratio ?? 1) >= 1.3
        ? 'warn'
        : 'ok';

  // Card 2: Cache tearing shares
  const cacheBar = (() => {
    if (!cache || cache.theoretical_cache_tokens <= 0) {
      return { hit: 100, affinityMiss: 0, convertedOrOther: 0, hasData: false };
    }
    const theo = cache.theoretical_cache_tokens;
    const hitPct = Math.max(0, Math.min(100, (cache.actual_cache_tokens / theo) * 100));
    const remPct = Math.max(0, 100 - hitPct);
    const missTokens = Math.max(0, cache.affinity_miss_gap_tokens);
    const convTokens = Math.max(0, cache.converted_gap_tokens);
    const attrDenom = Math.max(cache.cache_gap_tokens, missTokens + convTokens, 1);
    const affPct = Math.min(remPct, (missTokens / attrDenom) * remPct);
    const otherPct = Math.max(0, remPct - affPct);
    return { hit: hitPct, affinityMiss: affPct, convertedOrOther: otherPct, hasData: true };
  })();

  const cacheGapCls =
    (cache?.gap_ratio ?? 0) >= 0.25 ? 'crit' : (cache?.gap_ratio ?? 0) >= 0.12 ? 'warn' : 'ok';

  // Card 3: Silent degradation + RTT vs Queue split
  const remapCls =
    (silent?.model_remap_ratio ?? 0) >= 0.05
      ? 'crit'
      : (silent?.model_remap_ratio ?? 0) > 0.005
        ? 'warn'
        : 'ok';

  const latSplit = (() => {
    const ttfb = Math.max(0, silent?.avg_ttfb_ms ?? 0);
    const queue = Math.max(0, silent?.avg_prefill_queue_ms ?? 0);
    const sum = ttfb + queue;
    if (sum <= 0) return { ttfbPct: 50, queuePct: 50, hasData: false };
    const ttfbPct = Math.max(8, Math.min(92, (ttfb / sum) * 100));
    return { ttfbPct, queuePct: 100 - ttfbPct, hasData: true };
  })();

  // Card 4: VIP Revenue-at-Risk
  const vipRiskCls =
    (vip?.revenue_at_risk_ratio ?? 0) >= 0.15
      ? 'crit'
      : (vip?.revenue_at_risk_ratio ?? 0) >= 0.05 || (vip?.degraded_vip_count ?? 0) > 0
        ? 'warn'
        : 'ok';

  const allVips = vip?.vips ?? [];
  const visibleVips = vipExpanded ? allVips : allVips.slice(0, 6);

  return (
    <section className="insights-band" aria-label="经营与体验深度洞察">
      <div className="insights-band-head">
        <div className="insights-band-title-wrap">
          <h2 className="insights-band-title">经营与体验深度洞察</h2>
          <span className="insights-band-sub">
            扇出沉没成本 · Prompt 缓存撕裂 · 静默降智与 IDE 体验 · 高价值大客户留存预警
          </span>
        </div>

        <div className="insights-band-controls">
          <div className="seg-group seg-compact" role="tablist" aria-label="洞察时间窗口">
            <button
              type="button"
              role="tab"
              aria-selected={win === '1h'}
              className={`seg-btn ${win === '1h' ? 'active' : ''}`}
              onClick={() => setWin('1h')}
            >
              近 1 小时
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={win === '24h'}
              className={`seg-btn ${win === '24h' ? 'active' : ''}`}
              onClick={() => setWin('24h')}
            >
              近 24 小时
            </button>
          </div>
          {loading && data && (
            <RefreshCw size={12} className="spin-icon text-muted" aria-label="刷新中" />
          )}
        </div>
      </div>

      {!data && loading ? (
        <div className="insights-grid">
          {Array.from({ length: 4 }).map((_, i) => (
            <div key={i} className="panel insight-card insight-skeleton">
              <div className="skel-bar skel-w-md" />
              <div className="skel-bar skel-w-lg" />
              <div className="skel-bar skel-w-full" />
              <div className="skel-bar skel-w-md" />
            </div>
          ))}
        </div>
      ) : !data && error ? (
        <div className="panel insight-error-bar">
          <span className="text-muted">经营深度洞察暂不可用：{error}</span>
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => setReloadNonce((n) => n + 1)}
          >
            <RefreshCw size={12} /> 重试
          </button>
        </div>
      ) : data ? (
        <div className="insights-grid">
          {/* ================= CARD 1: Fanout & Hedge Sunk Tax (Musk) ================= */}
          <article className="panel insight-card">
            <div className="insight-card-head">
              <div className="insight-card-title-group">
                <span className="insight-icon icon-amber" aria-hidden="true">
                  <Flame size={14} />
                </span>
                <div>
                  <h3 className="insight-card-title">冗余扇出与对冲沉没税</h3>
                  <span className="insight-card-tag">马斯克 · 单位请求真实成本</span>
                </div>
              </div>
              <span className={`badge badge-${ampCls} mono insight-hero-badge`}>
                {(fanout?.amplification_ratio ?? 1).toFixed(2)}× 放大
              </span>
            </div>

            <div className="insight-card-body">
              {/* Stacked Primary / Failover / Hedge / Retry bar */}
              <div className="insight-bar-block">
                <div className="insight-bar-label-row">
                  <span>上游尝试构成（{(fanout?.total_attempts ?? 0).toLocaleString()} 次尝试 / {(fanout?.llm_requests ?? 0).toLocaleString()} 次请求）</span>
                  <span className="mono text-muted">
                    交付率 {formatPct(fanout?.delivered_ratio ?? 1, 1)}
                  </span>
                </div>
                <div className="stacked-bar" aria-label="尝试类型占比条">
                  {fanoutBar.primary > 0 && (
                    <div
                      className="stacked-seg seg-primary"
                      style={{ width: `${fanoutBar.primary.toFixed(1)}%` }}
                      title={`Primary: ${fanout?.primary_attempts ?? 0}`}
                    />
                  )}
                  {fanoutBar.failover > 0 && (
                    <div
                      className="stacked-seg seg-failover"
                      style={{ width: `${Math.max(1.5, fanoutBar.failover).toFixed(1)}%` }}
                      title={`Failover: ${fanout?.failover_attempts ?? 0}`}
                    />
                  )}
                  {fanoutBar.hedge > 0 && (
                    <div
                      className="stacked-seg seg-hedge"
                      style={{ width: `${Math.max(1.5, fanoutBar.hedge).toFixed(1)}%` }}
                      title={`Hedge: ${fanout?.hedge_attempts ?? 0}`}
                    />
                  )}
                  {fanoutBar.retry > 0 && (
                    <div
                      className="stacked-seg seg-retry"
                      style={{ width: `${Math.max(1.5, fanoutBar.retry).toFixed(1)}%` }}
                      title={`Retry: ${fanout?.retry_attempts ?? 0}`}
                    />
                  )}
                </div>
                <div className="stacked-legend mono">
                  <span>
                    <i className="leg-dot seg-primary" />
                    Primary {fanoutBar.primary.toFixed(0)}%
                  </span>
                  <span>
                    <i className="leg-dot seg-failover" />
                    Failover {fanoutBar.failover.toFixed(1)}%
                  </span>
                  <span>
                    <i className="leg-dot seg-hedge" />
                    Hedge {fanoutBar.hedge.toFixed(1)}%
                  </span>
                  <span>
                    <i className="leg-dot seg-retry" />
                    Retry {fanoutBar.retry.toFixed(1)}%
                  </span>
                </div>
              </div>

              {/* 3 Compact KPI tiles */}
              <div className="insight-kpi-row">
                <div className="insight-kpi-tile">
                  <div className="insight-kpi-k">未交付上游损耗</div>
                  <div className="insight-kpi-v mono text-crit">
                    {resolveInsightCredits(
                      fanout?.undelivered_supplier_credits,
                      fanout?.undelivered_supplier_cost_units,
                    )}{' '}
                    <span className="insight-unit">Cr</span>
                  </div>
                  <div className="insight-kpi-sub mono">
                    {(fanout?.undelivered_attempts ?? 0).toLocaleString()} 次未交付
                  </div>
                </div>
                <div className="insight-kpi-tile">
                  <div className="insight-kpi-k">对冲损耗</div>
                  <div className="insight-kpi-v mono text-warn">
                    {resolveInsightCredits(
                      fanout?.hedge_lost_supplier_credits,
                      fanout?.hedge_lost_supplier_cost_units,
                    )}{' '}
                    <span className="insight-unit">Cr</span>
                  </div>
                  <div className="insight-kpi-sub mono">
                    {(fanout?.hedge_lost_attempts ?? 0).toLocaleString()} 次竞速弃单
                  </div>
                </div>
                <div className="insight-kpi-tile">
                  <div className="insight-kpi-k">Fallback 估价占比</div>
                  <div className="insight-kpi-v mono">
                    {formatPct(fanout?.fallback_billing_ratio ?? 0, 1)}
                  </div>
                  <div className="insight-kpi-sub mono">
                    上游总计{' '}
                    {resolveInsightCredits(
                      fanout?.total_supplier_credits,
                      fanout?.total_supplier_cost_units,
                    )}{' '}
                    Cr
                  </div>
                </div>
              </div>

              {/* Top Cost Leak Providers */}
              <div className="insight-list-block">
                <div className="insight-list-head">
                  <span>Top 损耗渠道</span>
                  <span className="text-muted">未交付 / 总尝试 · 沉没成本</span>
                </div>
                {(fanout?.top_cost_leaks ?? []).length === 0 ? (
                  <div className="insight-list-empty">当前窗口暂无显著扇出损耗渠道</div>
                ) : (
                  <div className="insight-rank-list">
                    {(fanout?.top_cost_leaks ?? []).slice(0, 4).map((lk) => {
                      const pName = cleanProviderName(lk.provider_name, lk.provider_ref);
                      const leakShare =
                        lk.total_attempts > 0 ? Math.min(1, lk.undelivered_attempts / lk.total_attempts) : 0;
                      const crText = resolveInsightCredits(
                        lk.undelivered_supplier_credits,
                        lk.undelivered_supplier_cost_units,
                      );
                      return (
                        <button
                          key={lk.provider_ref || pName}
                          type="button"
                          className="insight-rank-row is-clickable"
                          onClick={() => onSelectProvider(lk.provider_ref, pName, 'failure')}
                          title={`点击查看 ${pName} 上游趋势`}
                        >
                          <span className="insight-rank-name" title={pName}>
                            {pName}
                          </span>
                          <div className="insight-mini-bar">
                            <div
                              className={`insight-mini-fill ${leakShare >= 0.25 ? 'fill-crit' : 'fill-warn'}`}
                              style={{ width: `${Math.max(4, Math.round(leakShare * 100))}%` }}
                            />
                          </div>
                          <span className="insight-rank-stat mono">
                            {lk.undelivered_attempts}/{lk.total_attempts}
                          </span>
                          <span className="insight-rank-val mono text-warn">
                            {crText} Cr
                            <ChevronRight size={11} className="insight-row-arrow" />
                          </span>
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>
            </div>
          </article>

          {/* ================= CARD 2: Prompt Cache Tearing (Musk x Karpathy) ================= */}
          <article className="panel insight-card">
            <div className="insight-card-head">
              <div className="insight-card-title-group">
                <span className="insight-icon icon-jade" aria-hidden="true">
                  <Layers size={14} />
                </span>
                <div>
                  <h3 className="insight-card-title">Prompt 缓存撕裂归因</h3>
                  <span className="insight-card-tag">马斯克 × Karpathy · 路由粘性与协议漂移</span>
                </div>
              </div>
              <span className={`badge badge-${cacheGapCls} mono insight-hero-badge`}>
                缺口率 {formatPct(cache?.gap_ratio ?? 0, 1)}
              </span>
            </div>

            <div className="insight-card-body">
              {/* 3 Compact KPI tiles */}
              <div className="insight-kpi-row">
                <div className="insight-kpi-tile">
                  <div className="insight-kpi-k">缓存缺口 Token</div>
                  <div className={`insight-kpi-v mono text-${cacheGapCls}`}>
                    {formatTokensCompact(cache?.cache_gap_tokens ?? 0)}
                  </div>
                  <div className="insight-kpi-sub mono">
                    理论可复用 {formatTokensCompact(cache?.theoretical_cache_tokens ?? 0)}
                  </div>
                </div>
                <div className="insight-kpi-tile">
                  <div className="insight-kpi-k">路由粘性命中率</div>
                  <div
                    className={`insight-kpi-v mono ${(cache?.affinity_matched_ratio ?? 1) < 0.7 ? 'text-warn' : 'text-ok'}`}
                  >
                    {formatPct(cache?.affinity_matched_ratio ?? 0, 1)}
                  </div>
                  <div className="insight-kpi-sub mono">
                    粘性丢失 {formatTokensCompact(cache?.affinity_miss_gap_tokens ?? 0)}
                  </div>
                </div>
                <div className="insight-kpi-tile">
                  <div className="insight-kpi-k">协议转换占比</div>
                  <div
                    className={`insight-kpi-v mono ${(cache?.converted_ratio ?? 0) >= 0.25 ? 'text-warn' : ''}`}
                  >
                    {formatPct(cache?.converted_ratio ?? 0, 1)}
                  </div>
                  <div className="insight-kpi-sub mono">
                    转换缺口 {formatTokensCompact(cache?.converted_gap_tokens ?? 0)}
                  </div>
                </div>
              </div>

              {/* Cache utilization bar */}
              <div className="insight-bar-block">
                <div className="insight-bar-label-row">
                  <span>
                    实际复用 {formatTokensCompact(cache?.actual_cache_tokens ?? 0)} Token
                  </span>
                  <span className="mono text-muted">
                    5m 写缓存 {formatTokensCompact(cache?.cache_write_5m_tokens ?? 0)}
                  </span>
                </div>
                <div className="stacked-bar" aria-label="缓存命中与撕裂占比条">
                  {cacheBar.hit > 0 && (
                    <div
                      className="stacked-seg seg-primary"
                      style={{ width: `${cacheBar.hit.toFixed(1)}%` }}
                      title={`实际缓存命中 ${cacheBar.hit.toFixed(1)}%`}
                    />
                  )}
                  {cacheBar.affinityMiss > 0 && (
                    <div
                      className="stacked-seg seg-hedge"
                      style={{ width: `${Math.max(1.5, cacheBar.affinityMiss).toFixed(1)}%` }}
                      title="粘性漂移导致的缓存缺口"
                    />
                  )}
                  {cacheBar.convertedOrOther > 0 && (
                    <div
                      className="stacked-seg seg-retry"
                      style={{ width: `${Math.max(1.5, cacheBar.convertedOrOther).toFixed(1)}%` }}
                      title="协议转换或其他原因导致的缓存缺口"
                    />
                  )}
                </div>
                <div className="stacked-legend mono">
                  <span>
                    <i className="leg-dot seg-primary" />
                    实际命中 {cacheBar.hit.toFixed(1)}%
                  </span>
                  <span>
                    <i className="leg-dot seg-hedge" />
                    粘性漂移 {cacheBar.affinityMiss.toFixed(1)}%
                  </span>
                  <span>
                    <i className="leg-dot seg-retry" />
                    转换/其他 {cacheBar.convertedOrOther.toFixed(1)}%
                  </span>
                </div>
              </div>

              {/* Top Tearing Providers (clickable -> jumps to provider cache trend) */}
              <div className="insight-list-block">
                <div className="insight-list-head">
                  <span>Top 缓存撕裂渠道（点击看趋势）</span>
                  <span className="text-muted">缺口量 / 缺口率 · 粘性</span>
                </div>
                {(cache?.top_tearing_providers ?? []).length === 0 ? (
                  <div className="insight-list-empty">当前窗口暂无明显缓存撕裂渠道</div>
                ) : (
                  <div className="insight-rank-list">
                    {(cache?.top_tearing_providers ?? []).slice(0, 4).map((tp) => {
                      const pName = cleanProviderName(tp.provider_name, tp.provider_ref);
                      const barW = Math.max(4, Math.min(100, Math.round(tp.gap_ratio * 100)));
                      const barCls =
                        tp.gap_ratio >= 0.25 ? 'fill-crit' : tp.gap_ratio >= 0.12 ? 'fill-warn' : 'fill-ok';
                      return (
                        <button
                          key={tp.provider_ref || pName}
                          type="button"
                          className="insight-rank-row is-clickable"
                          onClick={() => onSelectProvider(tp.provider_ref, pName, 'cache')}
                          title={`点击直达 ${pName} 缓存命中率趋势`}
                        >
                          <span className="insight-rank-name" title={pName}>
                            {pName}
                          </span>
                          <div className="insight-mini-bar">
                            <div className={`insight-mini-fill ${barCls}`} style={{ width: `${barW}%` }} />
                          </div>
                          <span className="insight-rank-stat mono">
                            {formatTokensCompact(tp.cache_gap_tokens)} · 粘性 {formatPct(tp.affinity_matched_ratio, 0)}
                          </span>
                          <span
                            className={`insight-rank-val mono ${tp.gap_ratio >= 0.25 ? 'text-crit' : tp.gap_ratio >= 0.12 ? 'text-warn' : ''}`}
                          >
                            {formatPct(tp.gap_ratio, 1)}
                            <ChevronRight size={11} className="insight-row-arrow" />
                          </span>
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>
            </div>
          </article>

          {/* ================= CARD 3: Silent Degradation & IDE Experience (Karpathy x PG) ================= */}
          <article className="panel insight-card">
            <div className="insight-card-head">
              <div className="insight-card-title-group">
                <span className="insight-icon icon-cobalt" aria-hidden="true">
                  <Cpu size={14} />
                </span>
                <div>
                  <h3 className="insight-card-title">沉默降智与 IDE 体验</h3>
                  <span className="insight-card-tag">Karpathy × PG · 质量漂移与体感拆分</span>
                </div>
              </div>
              <span className={`badge badge-${remapCls} mono insight-hero-badge`}>
                重映射 {formatPct(silent?.model_remap_ratio ?? 0, 1)}
              </span>
            </div>

            <div className="insight-card-body">
              {/* 3 Compact KPI tiles */}
              <div className="insight-kpi-row">
                <div className="insight-kpi-tile">
                  <div className="insight-kpi-k">静默模型重映射</div>
                  <div className={`insight-kpi-v mono ${remapCls !== 'ok' ? `text-${remapCls}` : ''}`}>
                    {formatPct(silent?.model_remap_ratio ?? 0, 1)}
                  </div>
                  <div className="insight-kpi-sub mono">
                    {(silent?.model_remap_count ?? 0).toLocaleString()} 次替换
                  </div>
                </div>
                <div className="insight-kpi-tile">
                  <div className="insight-kpi-k">思考档位降级</div>
                  <div
                    className={`insight-kpi-v mono ${(silent?.effort_downgrade_ratio ?? 0) > 0.01 ? 'text-warn' : ''}`}
                  >
                    {formatPct(silent?.effort_downgrade_ratio ?? 0, 1)}
                  </div>
                  <div className="insight-kpi-sub mono">
                    {(silent?.effort_downgrade_count ?? 0).toLocaleString()} 次降档
                  </div>
                </div>
                <div className="insight-kpi-tile">
                  <div className="insight-kpi-k">推理 Token 占比</div>
                  <div className="insight-kpi-v mono">
                    {formatPct(silent?.avg_reasoning_to_output_ratio ?? 0, 1)}
                  </div>
                  <div className="insight-kpi-sub mono">
                    重推理占比 {formatPct(silent?.reasoning_heavy_ratio ?? 0, 1)}
                  </div>
                </div>
              </div>

              {/* Dual-color Network RTT (TTFB) vs Upstream Queue (Prefill) bar */}
              <div className="insight-bar-block">
                <div className="insight-bar-label-row">
                  <span>
                    网络 RTT / 首包 <strong className="mono">{formatLatencyMs(silent?.avg_ttfb_ms ?? 0)}</strong>
                  </span>
                  <span>
                    上游排队 / Prefill <strong className="mono">{formatLatencyMs(silent?.avg_prefill_queue_ms ?? 0)}</strong>
                  </span>
                </div>
                <div className="stacked-bar" aria-label="网络 RTT 与上游排队占比条">
                  <div
                    className="stacked-seg seg-failover"
                    style={{ width: `${latSplit.ttfbPct.toFixed(1)}%` }}
                    title={`网络 RTT / TTFB: ${formatLatencyMs(silent?.avg_ttfb_ms ?? 0)}`}
                  />
                  <div
                    className="stacked-seg seg-hedge"
                    style={{ width: `${latSplit.queuePct.toFixed(1)}%` }}
                    title={`上游排队 / Prefill: ${formatLatencyMs(silent?.avg_prefill_queue_ms ?? 0)}`}
                  />
                </div>
                {(silent?.top_remaps ?? []).length > 0 && (
                  <div className="remap-pills-row">
                    {(silent?.top_remaps ?? []).slice(0, 2).map((rm) => (
                      <span
                        key={`${rm.requested_model}->${rm.final_model}`}
                        className="badge badge-warn remap-inline-pill mono"
                      >
                        {rm.requested_model} → {rm.final_model} ×{rm.count}
                      </span>
                    ))}
                  </div>
                )}
              </div>

              {/* Top IDE Clients list */}
              <div className="insight-list-block">
                <div className="insight-list-head">
                  <span>Top IDE 客户端体感</span>
                  <span className="text-muted">请求量 · 成功率 · 中断率 · TTFT</span>
                </div>
                {(silent?.top_clients ?? []).length === 0 ? (
                  <div className="insight-list-empty">当前窗口暂无客户端明细</div>
                ) : (
                  <div className="client-exp-list">
                    {(silent?.top_clients ?? []).slice(0, 5).map((cl) => {
                      const succCls =
                        cl.success_ratio < 0.92 ? 'text-crit' : cl.success_ratio < 0.97 ? 'text-warn' : 'text-ok';
                      const intrCls =
                        cl.interrupted_ratio >= 0.05
                          ? 'text-crit'
                          : cl.interrupted_ratio >= 0.015
                            ? 'text-warn'
                            : 'text-muted';
                      return (
                        <div key={cl.client_id} className="client-exp-row">
                          <span className="session-client-pill mono client-exp-name" title={cl.client_id}>
                            {cl.client_id || 'unknown'}
                          </span>
                          <span className="mono text-muted client-exp-reqs">
                            {cl.requests.toLocaleString()} 次
                          </span>
                          <span className={`mono client-exp-succ ${succCls}`}>
                            成功 {formatPct(cl.success_ratio, 1)}
                          </span>
                          <span className={`mono client-exp-intr ${intrCls}`}>
                            中断 {formatPct(cl.interrupted_ratio, 1)}
                          </span>
                          <span className="mono text-muted client-exp-ttft">
                            {formatLatencyMs(cl.avg_ttft_ms)}
                          </span>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            </div>
          </article>

          {/* ================= CARD 4: High-Value VIP Customer Impact (Paul Graham) ================= */}
          <article className="panel insight-card">
            <div className="insight-card-head">
              <div className="insight-card-title-group">
                <span className="insight-icon icon-vermilion" aria-hidden="true">
                  <ShieldAlert size={14} />
                </span>
                <div>
                  <h3 className="insight-card-title">高价值大客户受损预警</h3>
                  <span className="insight-card-tag">Paul Graham · 核心留存与营收保护</span>
                </div>
              </div>
              <span className={`badge badge-${vipRiskCls} mono insight-hero-badge`}>
                受损收入 {formatPct(vip?.revenue_at_risk_ratio ?? 0, 1)}
              </span>
            </div>

            <div className="insight-card-body">
              <div className="vip-summary-strip mono">
                <span>
                  受损大客户{' '}
                  <strong className={(vip?.degraded_vip_count ?? 0) > 0 ? 'text-crit' : 'text-ok'}>
                    {vip?.degraded_vip_count ?? 0} 户
                  </strong>
                </span>
                <span className="text-muted">·</span>
                <span>Top 户贡献 {formatPct(vip?.top_vip_cost_share ?? 0, 1)} 收入</span>
                <span className="text-muted">·</span>
                <span>
                  总计费{' '}
                  {resolveInsightCredits(vip?.total_client_credits, vip?.total_client_cost_units)} Cr
                </span>
              </div>

              {allVips.length === 0 ? (
                <div className="insight-list-empty">当前窗口暂无付费大客户流量</div>
              ) : (
                <div className="vip-list">
                  {visibleVips.map((v) => {
                    const degraded = isVipDegraded(v);
                    const failCls =
                      v.failure_ratio >= 0.1
                        ? 'text-crit'
                        : v.failure_ratio >= 0.03 || degraded
                          ? 'text-warn'
                          : 'text-ok';
                    const hasFailSess = Boolean(v.latest_failed_session_id?.trim());
                    const hasFailReq = Boolean(v.latest_failed_request_id?.trim());
                    const copyKey = `vip-${v.vip_ref}`;

                    return (
                      <div key={v.vip_ref} className={`vip-row ${degraded ? 'is-degraded' : ''}`}>
                        <div className="vip-id-col">
                          <div className="vip-id-top">
                            <span
                              className={`prov-dot ${degraded ? 'dot-crit' : v.failed > 0 ? 'dot-warn' : 'dot-ok'}`}
                            />
                            <span className="vip-ref mono">{v.vip_ref}</span>
                            {v.top_client_id && (
                              <span className="session-client-pill mono vip-client-tag">
                                {v.top_client_id}
                              </span>
                            )}
                          </div>
                          <div className="vip-id-sub mono" title={`${v.top_model} · ${v.org_ref}`}>
                            {v.top_model || '多模型'}
                            {v.p95_ttft_ms > 0 ? ` · TTFT ${formatLatencyMs(v.p95_ttft_ms)}` : ''}
                          </div>
                        </div>

                        <div className="vip-spend-col mono">
                          <div className="vip-spend-val">
                            {resolveInsightCredits(v.cost_credits, v.cost_units)} Cr
                          </div>
                          <div className="vip-spend-sub text-muted">
                            {v.requests.toLocaleString()} 次
                          </div>
                        </div>

                        <div className="vip-fail-col mono">
                          <div className={`vip-fail-rate ${failCls}`}>
                            {formatPct(v.failure_ratio, 1)}
                          </div>
                          <div className="vip-fail-sub text-muted">
                            败 {v.failed}
                            {v.interrupted > 0 ? ` · 断 ${v.interrupted}` : ''}
                          </div>
                        </div>

                        <div className="vip-action-col">
                          {hasFailSess ? (
                            <button
                              type="button"
                              className={`copy-id-btn mono vip-copy-btn ${copiedKey === copyKey ? 'copied' : ''}`}
                              onClick={() =>
                                void handleCopy(
                                  v.latest_failed_session_id,
                                  copyKey,
                                  `已复制 ${v.vip_ref} 最新失败 Session ID`,
                                )
                              }
                              title={`点击复制 ${v.vip_ref} 最新失败 Session ID：${v.latest_failed_session_id}`}
                            >
                              <span className="copy-id-val">
                                {abbreviateId(v.latest_failed_session_id, 8, 4)}
                              </span>
                              {copiedKey === copyKey ? <Check size={11} /> : <Copy size={11} />}
                            </button>
                          ) : hasFailReq ? (
                            <button
                              type="button"
                              className={`copy-id-btn mono vip-copy-btn ${copiedKey === copyKey ? 'copied' : ''}`}
                              onClick={() =>
                                void handleCopy(
                                  v.latest_failed_request_id,
                                  copyKey,
                                  `已复制 ${v.vip_ref} 最新失败 Request ID`,
                                )
                              }
                              title={`点击复制 ${v.vip_ref} 最新失败 Request ID：${v.latest_failed_request_id}`}
                            >
                              <span className="copy-id-val">
                                {abbreviateId(v.latest_failed_request_id, 8, 4)}
                              </span>
                              {copiedKey === copyKey ? <Check size={11} /> : <Copy size={11} />}
                            </button>
                          ) : (
                            <span className="badge badge-ok vip-calm-badge">体验平稳</span>
                          )}
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}

              {allVips.length > 6 && (
                <div className="vip-foot-toggle">
                  <button
                    type="button"
                    className="btn-ghost-link"
                    onClick={() => setVipExpanded((e) => !e)}
                  >
                    {vipExpanded ? '收起至前 6 户' : `展开全部 ${allVips.length} 位高价值客户`}
                  </button>
                </div>
              )}
            </div>
          </article>
        </div>
      ) : null}
    </section>
  );
}
