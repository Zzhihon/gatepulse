import { useEffect, useMemo, useState } from 'react';
import { ChevronLeft, ChevronRight, Copy, RefreshCw, Sparkles, X } from 'lucide-react';
import { api } from '../api/client';
import type {
  ExplanationResponse,
  KlineCandle,
  KlineMetric,
  KlineRange,
  KlineResponse,
  MatrixRow,
  PeerProviderSummary,
  Phenomenon,
} from '../types/api';
import {
  buildGroupNotice,
  causeLabel,
  copyToClipboard,
  displayIssueTitle,
  formatBalanceDisplay,
  formatBucketWindow,
  formatCredits,
  formatFamilyDisplay,
  formatLatencyMs,
  formatMetricValue,
  formatPct,
  issueSpecialBadges,
  keyStateInfo,
  parseCredits,
  prevalenceInfo,
  resolveIssueProviderName,
} from '../utils/format';
import { SessionSamplesPanel } from './SessionSamplesPanel';

interface SliceDiagnosticDrawerProps {
  open: boolean;
  issue: Phenomenon | null;
  targetTitle: string;
  targetFamily?: string;
  targetModel?: string;
  targetProvider?: string;
  kline: KlineResponse | null;
  sliceIdx: number | null;
  metric: KlineMetric;
  range: KlineRange;
  matrix: MatrixRow[];
  onClose: () => void;
  onStepSlice: (nextIdx: number) => void;
  onNotify: (msg: string) => void;
}

export function SliceDiagnosticDrawer({
  open,
  issue,
  targetTitle,
  targetFamily,
  targetModel,
  targetProvider,
  kline,
  sliceIdx,
  metric,
  range,
  matrix,
  onClose,
  onStepSlice,
  onNotify,
}: SliceDiagnosticDrawerProps) {
  const [explanations, setExplanations] = useState<Record<string, ExplanationResponse>>({});
  const [explainingId, setExplainingId] = useState<string | null>(null);
  const [explainErr, setExplainErr] = useState<string>('');
  const [checkedSteps, setCheckedSteps] = useState<Record<string, boolean>>({});

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  useEffect(() => {
    setExplainErr('');
  }, [issue?.id, sliceIdx]);

  const candles = kline?.candles ?? [];
  const candle: KlineCandle | null =
    sliceIdx !== null && sliceIdx >= 0 && sliceIdx < candles.length ? candles[sliceIdx] : null;

  const sliceSessionWindow = useMemo(() => {
    if (!candle) return null;
    const startMs = new Date(candle.ts).getTime();
    if (!Number.isFinite(startMs)) return null;
    const intervalSec = Math.max(60, kline?.interval_seconds ?? 300);
    let endMs = startMs + intervalSec * 1000;
    const upperBoundMs = kline?.to ? new Date(kline.to).getTime() : Date.now();
    if (Number.isFinite(upperBoundMs) && endMs > upperBoundMs) {
      endMs = Math.max(startMs + 1000, upperBoundMs);
    }
    return {
      from: new Date(startMs).toISOString(),
      to: new Date(endMs).toISOString(),
    };
  }, [candle, kline?.interval_seconds, kline?.to]);

  // Resolve same-model peer providers from issue or fallback to live matrix rows for the same model
  const peerProviders: PeerProviderSummary[] = useMemo(() => {
    if (issue?.peer_providers && issue.peer_providers.length > 0) {
      return issue.peer_providers;
    }
    const model = issue?.model_ref || targetModel;
    if (!model) return [];
    const curProv = issue?.provider_ref || targetProvider || '';
    return matrix
      .filter((r) => r.model_ref === model)
      .map((r) => ({
        provider_ref: r.provider_ref,
        provider_name: r.provider_name,
        eligible: r.eligible,
        failed: r.failed,
        failure_ratio: r.failure_ratio,
        rescued_ratio: r.rescued_ratio,
        is_current: Boolean(curProv && r.provider_ref === curProv),
      }));
  }, [issue, targetModel, targetProvider, matrix]);

  if (!open || !candle) {
    return (
      <>
        <div className="drawer-backdrop" aria-hidden="true" />
        <aside className="drawer" aria-hidden="true" />
      </>
    );
  }

  const windowLabel = formatBucketWindow(candle.ts, kline?.interval_seconds ?? 300, range);
  const prev = issue ? prevalenceInfo(issue.prevalence_level) : null;
  const provName = issue
    ? resolveIssueProviderName(issue)
    : kline?.provider_name || targetProvider || '';

  const errorChips = [
    candle.auth_failed > 0 ? { label: `401/403 鉴权 ×${candle.auth_failed}`, cls: 'crit' } : null,
    candle.upstream_limited > 0 ? { label: `429 上游限流 ×${candle.upstream_limited}`, cls: 'warn' } : null,
    candle.upstream_5xx > 0 ? { label: `5xx 上游错误 ×${candle.upstream_5xx}`, cls: 'crit' } : null,
    candle.interrupted > 0 ? { label: `中途中断 ×${candle.interrupted}`, cls: 'warn' } : null,
    candle.empty_output > 0 ? { label: `空输出 ×${candle.empty_output}`, cls: 'warn' } : null,
  ].filter((x): x is { label: string; cls: string } => x !== null);

  const affectedKeys = issue?.affected_keys ?? [];
  const evidence = issue?.evidence ?? [];
  const explanation = issue ? explanations[issue.id] : undefined;
  const isExplaining = Boolean(issue && explainingId === issue.id);

  const runExplain = async () => {
    if (!issue) return;
    setExplainingId(issue.id);
    setExplainErr('');
    try {
      const res = await api.explain(issue.id);
      setExplanations((prevMap) => ({ ...prevMap, [issue.id]: res }));
      onNotify(`已完成 AI 深度解读（${res.model || '只读研判'}）`);
    } catch (err) {
      setExplainErr(err instanceof Error ? err.message : 'AI 解读请求失败');
    } finally {
      setExplainingId(null);
    }
  };

  const handleCopyNotice = async () => {
    const text = buildGroupNotice(issue, candle, metric, targetTitle, explanation?.public_notice_hint);
    const ok = await copyToClipboard(text);
    onNotify(ok ? '已复制脱敏群通告到剪贴板' : '复制失败，请手动选中复制');
  };

  const hasPrev = sliceIdx !== null && sliceIdx > 0;
  const hasNext = sliceIdx !== null && sliceIdx < candles.length - 1;
  const wasteNum = parseCredits(candle.wasted_fail_credits);

  return (
    <>
      <div className="drawer-backdrop open" onClick={onClose} />
      <aside className="drawer open" aria-label="时段诊断详情" aria-hidden="false">
        {/* Sticky Header with generous top padding */}
        <div className="drawer-head">
          <div className="drawer-head-main">
            <div className="drawer-badges">
              <span className="badge badge-cobalt">时段 {windowLabel}</span>
              {issue && prev && <span className={`badge badge-${prev.cls}`}>{prev.label}</span>}
              {issue &&
                issueSpecialBadges(issue).map((b) => (
                  <span key={b.label} className={`badge badge-${b.cls}`}>
                    {b.label}
                  </span>
                ))}
              {issue && <span className="badge badge-neutral">{causeLabel(issue.cause)}</span>}
            </div>
            <h2 className="drawer-title">{issue ? displayIssueTitle(issue) : targetTitle}</h2>
            <div className="drawer-subtitle mono">
              {issue?.entity_kind === 'family'
                ? formatFamilyDisplay(issue.family || issue.entity_ref)
                : targetFamily
                  ? formatFamilyDisplay(targetFamily)
                  : issue?.model_ref || targetModel || '全站聚合'}
              {issue?.entity_kind !== 'family' && !targetFamily && provName ? ` @ ${provName}` : ''}
              {issue?.episode_id ? ` · ${issue.episode_id}` : ''}
            </div>
          </div>

          <button type="button" className="drawer-close" onClick={onClose} aria-label="关闭诊断抽屉">
            <X size={16} />
          </button>
        </div>

        {/* Scrollable Diagnostic Body */}
        <div className="drawer-scroll">
          {/* 1. Time-Slice 4-Metric KPI Grid */}
          <div className="drawer-kpi-grid">
            <div className="drawer-kpi">
              <div className="drawer-kpi-label">
                {metric === 'latency'
                  ? 'P95 时延（区间波动）'
                  : metric === 'cache'
                    ? '缓存命中率（区间波动）'
                    : metric === 'rpm'
                      ? '请求速率 RPM（区间波动）'
                      : '失败率（区间波动）'}
              </div>
              <div className="drawer-kpi-val mono">
                {metric === 'cache' && candle.has_cache_data === false
                  ? '无 V2 采集'
                  : formatMetricValue(candle.close, metric)}
              </div>
              <div className="drawer-kpi-sub mono">
                {metric === 'cache' && candle.has_cache_data === false
                  ? 'V1 历史桶未采集缓存字段'
                  : `区间 ${formatMetricValue(candle.low, metric)} ~ ${formatMetricValue(candle.high, metric)}`}
              </div>
            </div>

            <div className="drawer-kpi">
              <div className="drawer-kpi-label">失败 / 总请求与容灾</div>
              <div className="drawer-kpi-val mono">
                <span className={candle.failed > 0 ? 'text-crit' : ''}>{candle.failed.toLocaleString()}</span>
                <span className="text-muted"> / {candle.requests.toLocaleString()}</span>
              </div>
              <div className="drawer-kpi-sub mono">
                {(candle.rpm ?? 0) > 0 ? `${formatMetricValue(candle.rpm ?? 0, 'rpm')} · ` : ''}
                {candle.rescued > 0 ? `容灾兜底 ${candle.rescued.toLocaleString()} 次` : '无容灾切流'}
              </div>
            </div>

            <div className="drawer-kpi">
              <div className="drawer-kpi-label">该时段波及人数</div>
              <div className={`drawer-kpi-val mono ${candle.affected_users >= 5 ? 'text-crit' : ''}`}>
                {candle.affected_users} 人
              </div>
              <div className="drawer-kpi-sub mono">
                P95 {formatLatencyMs(candle.p95_ms)}
              </div>
            </div>

            <div className="drawer-kpi">
              <div className="drawer-kpi-label">上游成本与无效损耗</div>
              <div className="drawer-kpi-val mono">
                {formatCredits(candle.supplier_credits)} Cr
              </div>
              <div className={`drawer-kpi-sub mono ${wasteNum > 0 ? 'text-warn' : ''}`}>
                无效损耗 {formatCredits(candle.wasted_fail_credits)} Cr
              </div>
            </div>
          </div>

          {/* 2. Error Breakdown Chips (only non-zero) */}
          {errorChips.length > 0 && (
            <div>
              <h3 className="drawer-sec-title">该时段错误分布</h3>
              <div className="sig-row">
                {errorChips.map((chip) => (
                  <span key={chip.label} className={`sig-chip ${chip.cls}`}>
                    {chip.label}
                  </span>
                ))}
              </div>
            </div>
          )}

          {/* 2.5 Time-Slice Scoped Session ID & Request ID Samples */}
          {sliceSessionWindow && (
            <SessionSamplesPanel
              model={issue?.model_ref || targetModel || ''}
              provider={issue?.provider_ref || targetProvider || ''}
              from={sliceSessionWindow.from}
              to={sliceSessionWindow.to}
              limit={8}
              variant="drawer"
              onNotify={onNotify}
            />
          )}

          {/* 3. Affected Keys Table */}
          {affectedKeys.length > 0 && (
            <div>
              <div className="drawer-sec-title">
                <span>异常密钥定位（{provName || '当前渠道'}）</span>
                <span className="text-muted" style={{ fontWeight: 500, fontSize: 11 }}>
                  近 5m 实时状态
                </span>
              </div>
              <div className="drawer-table-box">
                <table className="editorial-table compact-table">
                  <thead>
                    <tr>
                      <th>密钥名称</th>
                      <th className="num-col">失败 / 尝试</th>
                      <th>状态与余额</th>
                    </tr>
                  </thead>
                  <tbody>
                    {affectedKeys.map((k) => {
                      const st = keyStateInfo(k.key_state);
                      const fCls = k.failure_ratio >= 0.4 ? 'text-crit' : k.failure_ratio >= 0.1 ? 'text-warn' : 'text-ok';
                      return (
                        <tr key={k.key_ref}>
                          <td className="mono" style={{ fontWeight: 600 }}>
                            {k.key_name || k.key_ref.slice(0, 10)}
                          </td>
                          <td className={`num-col mono ${fCls}`}>
                            {k.failed}/{k.eligible} ({formatPct(k.failure_ratio, 0)})
                          </td>
                          <td>
                            <span className={`badge badge-${st.cls}`}>{st.label}</span>
                            {k.balance_display && (
                              <div className="cell-sub text-muted">{formatBalanceDisplay(k.balance_display)}</div>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </div>
          )}

          {/* 4. Same-Model Peer Providers Horizontal Comparison Bars */}
          {peerProviders.length > 0 && (
            <div>
              <div className="drawer-sec-title">
                <span>同模型渠道横向对照（{issue?.model_ref || targetModel}）</span>
                <span className="text-muted" style={{ fontWeight: 500, fontSize: 11 }}>
                  一眼区分单渠道 vs 全模型故障
                </span>
              </div>
              <div className="peer-box">
                {peerProviders.map((p) => {
                  const cls = p.failure_ratio >= 0.35 ? 'crit' : p.failure_ratio >= 0.1 ? 'warn' : 'ok';
                  const statusWord = p.failure_ratio >= 0.35 ? '故障' : p.failure_ratio >= 0.1 ? '波动' : '健康';
                  const widthPct = Math.max(3, Math.min(100, Math.round(p.failure_ratio * 100)));
                  return (
                    <div key={p.provider_ref} className="peer-row-item">
                      <div className="peer-row-top">
                        <span className={p.is_current ? 'peer-name-cur' : ''}>
                          {p.provider_name}
                          {p.is_current ? '（当前）' : ''}
                        </span>
                        <span className={`mono text-${cls}`}>
                          {formatPct(p.failure_ratio, 1)} {statusWord} · {p.failed}/{p.eligible}
                        </span>
                      </div>
                      <div className="peer-bar-track">
                        <div className={`peer-bar-fill ${cls}`} style={{ width: `${widthPct}%` }} />
                      </div>
                    </div>
                  );
                })}
              </div>
            </div>
          )}

          {/* 5. Deterministic Scored Evidence Chain */}
          {evidence.length > 0 && (
            <div>
              <h3 className="drawer-sec-title">确定性证据链</h3>
              <div className="ev-list">
                {evidence.map((ev) => (
                  <div key={ev.code} className={`ev-item ${ev.passed ? 'passed' : 'missed'}`}>
                    <span className={`ev-mark ${ev.passed ? 'pass' : 'miss'}`}>
                      {ev.passed ? '✓' : '·'}
                    </span>
                    <div>
                      <strong>{ev.title}</strong>
                      {ev.points ? <span className="ev-pts">+{ev.points}</span> : null}
                      <div className="ev-detail">{ev.detail}</div>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}

          {/* 6. AI Deep-Dive Section (Real POST /api/phenomena/{id}/explain) */}
          {issue && (
            <div className="ai-panel">
              <div className="ai-head">
                <span className="ai-title">
                  <Sparkles size={14} /> AI 深度解读
                </span>
                {(explanation || issue.llm_explanation) && (
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={isExplaining}
                    onClick={() => void runExplain()}
                  >
                    {isExplaining ? '解读中…' : '重新解读'}
                  </button>
                )}
              </div>

              {explainErr && <div className="alert-error" style={{ marginBottom: 8 }}>{explainErr}</div>}

              {isExplaining ? (
                <div className="ai-thinking">
                  <RefreshCw size={15} className="spin-icon" />
                  <span>正在综合同模型渠道对照与错误指纹生成只读研判…</span>
                </div>
              ) : explanation ? (
                <>
                  <div className="ai-block">
                    <div className="ai-block-label">
                      <span>研判结论</span>
                      <span className="mono">
                        {explanation.model}
                        {explanation.tokens_used ? ` · ${explanation.tokens_used} tok` : ''}
                      </span>
                    </div>
                    <div className="ai-summary-text">{explanation.summary}</div>
                  </div>
                  {explanation.likely_mechanism && (
                    <div className="ai-block">
                      <div className="ai-block-label"><span>根因机理</span></div>
                      <div className="ai-body-text">{explanation.likely_mechanism}</div>
                    </div>
                  )}
                  {explanation.suggested_checks && explanation.suggested_checks.length > 0 && (
                    <div className="ai-block">
                      <div className="ai-block-label"><span>建议排查动作</span></div>
                      <ul className="ai-checklist">
                        {explanation.suggested_checks.map((chk, i) => {
                          const ckKey = `${issue.id}-${i}`;
                          return (
                            <li key={ckKey}>
                              <label>
                                <input
                                  type="checkbox"
                                  checked={Boolean(checkedSteps[ckKey])}
                                  onChange={(e) =>
                                    setCheckedSteps((prevMap) => ({ ...prevMap, [ckKey]: e.target.checked }))
                                  }
                                />
                                <span>{chk}</span>
                              </label>
                            </li>
                          );
                        })}
                      </ul>
                    </div>
                  )}
                  {explanation.public_notice_hint && (
                    <div className="ai-block">
                      <div className="ai-block-label"><span>脱敏群通告草稿</span></div>
                      <div className="notice-box">{explanation.public_notice_hint}</div>
                    </div>
                  )}
                </>
              ) : issue.llm_explanation ? (
                <div className="ai-block">
                  <div className="ai-block-label"><span>最近一次解读记录</span></div>
                  <div className="ai-body-text" style={{ whiteSpace: 'pre-wrap' }}>
                    {issue.llm_explanation}
                  </div>
                </div>
              ) : (
                <div className="ai-empty">
                  <p className="ai-body-text" style={{ margin: '0 0 10px' }}>
                    按需调用只读模型综合分析该问题的跨渠道差异、排查方向与可直接发群的脱敏通告。
                  </p>
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    disabled={isExplaining}
                    onClick={() => void runExplain()}
                  >
                    <Sparkles size={13} /> 生成 AI 深度解读
                  </button>
                </div>
              )}
            </div>
          )}
        </div>

        {/* Sticky Bottom Action Bar */}
        <div className="drawer-foot">
          <div className="drawer-foot-left">
            {issue && !explanation && (
              <button
                type="button"
                className="btn btn-sm btn-ai"
                disabled={isExplaining}
                onClick={() => void runExplain()}
              >
                <Sparkles size={13} /> {isExplaining ? '解读中…' : 'AI 深度解读'}
              </button>
            )}
            <button type="button" className="btn btn-sm" onClick={() => void handleCopyNotice()}>
              <Copy size={13} /> 复制脱敏群通告
            </button>
          </div>

          <div className="drawer-foot-right">
            <button
              type="button"
              className="btn btn-sm"
              disabled={!hasPrev}
              onClick={() => hasPrev && sliceIdx !== null && onStepSlice(sliceIdx - 1)}
            >
              <ChevronLeft size={13} /> 上一时段
            </button>
            <button
              type="button"
              className="btn btn-sm"
              disabled={!hasNext}
              onClick={() => hasNext && sliceIdx !== null && onStepSlice(sliceIdx + 1)}
            >
              下一时段 <ChevronRight size={13} />
            </button>
          </div>
        </div>
      </aside>
    </>
  );
}
