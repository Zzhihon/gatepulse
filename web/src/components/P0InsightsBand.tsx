import { useEffect, useRef, useState } from 'react';
import {
  Check,
  Copy,
  Cpu,
  RefreshCw,
  ShieldAlert,
} from 'lucide-react';
import { api } from '../api/client';
import type {
  InsightsWindow,
  P0InsightsResponse,
  VIPCustomerImpact,
} from '../types/api';
import {
  abbreviateId,
  copyToClipboard,
  formatLatencyMs,
  formatPct,
  resolveInsightCredits,
} from '../utils/format';

interface P0InsightsBandProps {
  refreshTick: number;
  onNotify: (msg: string) => void;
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
        setError(err instanceof Error ? err.message : '加载客户与端侧洞察失败');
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

  const silent = data?.silent_degradation ?? null;
  const vip = data?.vip_impact ?? null;

  // Card 1: Silent degradation + RTT vs Queue split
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

  // Card 2: VIP Revenue-at-Risk
  const vipRiskCls =
    (vip?.revenue_at_risk_ratio ?? 0) >= 0.15
      ? 'crit'
      : (vip?.revenue_at_risk_ratio ?? 0) >= 0.05 || (vip?.degraded_vip_count ?? 0) > 0
        ? 'warn'
        : 'ok';

  const allVips = vip?.vips ?? [];
  const visibleVips = vipExpanded ? allVips : allVips.slice(0, 6);

  return (
    <section className="insights-band" aria-label="IDE 体验与大客户健康监测">
      <div className="insights-band-head">
        <div className="insights-band-title-wrap">
          <h2 className="insights-band-title">客户端体验与大客户监测</h2>
          <span className="insights-band-sub">
            IDE 客户端体验与静默降级 · 高价值 VIP 客户留存预警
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
          {Array.from({ length: 2 }).map((_, i) => (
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
          <span className="text-muted">客户端与 VIP 监测暂不可用：{error}</span>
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
          {/* ================= CARD 1: IDE Client Experience & Silent Degradation ================= */}
          <article className="panel insight-card">
            <div className="insight-card-head">
              <div className="insight-card-title-group">
                <span className="insight-icon icon-cobalt" aria-hidden="true">
                  <Cpu size={14} />
                </span>
                <div>
                  <h3 className="insight-card-title">IDE 客户端体验与静默降级</h3>
                  <span className="insight-card-tag">模型重映射 · 思考降档 · 端侧体感拆分</span>
                </div>
              </div>
              <span className={`badge badge-${remapCls} mono insight-hero-badge`}>
                重映射 {formatPct(silent?.model_remap_ratio ?? 0, 1)}
              </span>
            </div>

            <div className="insight-card-body">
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

          {/* ================= CARD 2: High-Value VIP Customer Health ================= */}
          <article className="panel insight-card">
            <div className="insight-card-head">
              <div className="insight-card-title-group">
                <span className="insight-icon icon-vermilion" aria-hidden="true">
                  <ShieldAlert size={14} />
                </span>
                <div>
                  <h3 className="insight-card-title">VIP 客户健康监测</h3>
                  <span className="insight-card-tag">核心付费留存与受损会话直达</span>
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
