import { useEffect, useMemo, useState } from 'react';
import {
  ArrowLeft,
  Check,
  ChevronRight,
  ClipboardCheck,
  Copy,
  Scale,
  ShieldAlert,
  Sparkles,
  Wrench,
  X,
} from 'lucide-react';
import { api } from '../api/client';
import type {
  CacheTruthModelRow,
  MatrixRow,
  OpportunityItem,
  OpportunitySummary,
  OpportunityTrendRange,
  OpportunityTrendResponse,
  OpportunityWindow,
  ProviderHealthRow,
  SessionSort,
  TuningCheckpointView,
  TuningScopeKind,
} from '../types/api';
import {
  cleanProviderDisplay,
  copyToClipboard,
  formatBalanceDisplay,
  formatBucketWindow,
  formatLatencyMs,
  formatOpportunityBillCompact,
  formatOpportunityKindLabel,
  formatOpportunityTitle,
  formatOpportunityTrigger,
  formatPct,
  formatTokensShort,
  formatUSD,
  formatWaitDuration,
  isRawUUID,
  keyStateInfo,
  opportunitySeverityInfo,
  opportunityTaxInfo,
  tuningScopeLabel,
} from '../utils/format';
import { OpportunityTrendChart } from './OpportunityTrendChart';
import { SessionSamplesPanel } from './SessionSamplesPanel';

interface OpportunityInvestigationViewProps {
  opportunity: OpportunityItem;
  cacheMatrixRow?: CacheTruthModelRow;
  summary?: OpportunitySummary;
  opportunityWindow?: OpportunityWindow;
  opportunities: OpportunityItem[];
  providerGrid?: ProviderHealthRow[];
  matrix: MatrixRow[];
  refreshTick: number;
  onBack: () => void;
  onSwitchOpportunity: (item: OpportunityItem) => void;
  onTuningCreated?: (cp: TuningCheckpointView) => void;
  onNotify: (msg: string) => void;
}

const TUNING_ACTION_PRESETS = [
  '收紧首字超时',
  '调整对冲等待',
  '下线或降权低缓密钥',
  '移除无效模型映射',
  '调整保底或分组策略',
] as const;

function defaultTuningPreset(item: OpportunityItem): string {
  switch (item.kind) {
    case 'timeout_switch':
      return '收紧首字超时';
    case 'hedge_sunk_cost':
      return '调整对冲等待';
    case 'cache_truth':
      return item.margin_inverted ? '调整保底或分组策略' : '下线或降权低缓密钥';
    case 'rejected_pingpong':
      return '移除无效模型映射';
    case 'midstream_retry':
      return '下线或降权低缓密钥';
    default:
      return '收紧首字超时';
  }
}

function inferTuningScope(item: OpportunityItem): TuningScopeKind {
  const hasModel = Boolean(item.model_ref && item.model_ref !== '_all');
  const hasProv = Boolean(item.provider_ref && item.provider_ref !== '_all');
  const hasKey = Boolean(item.key_ref && item.key_ref !== '_all');
  if (hasModel && hasKey) return 'key_model';
  if (hasModel && hasProv) return 'provider_model';
  if (hasProv) return 'provider';
  if (hasModel) return 'model';
  return 'global';
}

const OPP_RANGE_MS: Record<OpportunityTrendRange, number> = {
  '6h': 6 * 60 * 60_000,
  '24h': 24 * 60 * 60_000,
  '7d': 7 * 24 * 60 * 60_000 - 60_000,
};

function defaultRangeForWindow(win?: OpportunityWindow): OpportunityTrendRange {
  if (win === '7d') return '7d';
  if (win === '1h' || win === '6h') return '6h';
  return '24h';
}

function shortKeyName(providerName: string, providerRef: string, keyName: string, keyRef: string): string {
  const prov = cleanProviderDisplay(providerName, providerRef);
  const key =
    keyName && !isRawUUID(keyName) && keyName !== '_all'
      ? keyName
      : keyRef && !isRawUUID(keyRef) && keyRef !== '_all'
        ? keyRef
        : '';
  if (key && key !== prov) return `${prov} · ${key}`;
  return prov;
}

export function OpportunityInvestigationView({
  opportunity,
  cacheMatrixRow,
  summary,
  opportunityWindow = '24h',
  opportunities,
  providerGrid = [],
  matrix,
  refreshTick,
  onBack,
  onSwitchOpportunity,
  onTuningCreated,
  onNotify,
}: OpportunityInvestigationViewProps) {
  const [range, setRange] = useState<OpportunityTrendRange>(() =>
    defaultRangeForWindow(opportunityWindow),
  );
  const [trend, setTrend] = useState<OpportunityTrendResponse | null>(null);
  const [loading, setLoading] = useState<boolean>(true);
  const [error, setError] = useState<string>('');
  const [settledKey, setSettledKey] = useState<string>('');
  const [selectedSliceIdx, setSelectedSliceIdx] = useState<number | null>(null);
  const [copiedPrescription, setCopiedPrescription] = useState<boolean>(false);
  const [tuningOpen, setTuningOpen] = useState<boolean>(false);
  const [tuningAction, setTuningAction] = useState<string>(() => defaultTuningPreset(opportunity));
  const [tuningNote, setTuningNote] = useState<string>('');
  const [tuningSubmitting, setTuningSubmitting] = useState<boolean>(false);
  const [tuningError, setTuningError] = useState<string>('');

  const trendRequestKey = `${opportunity.id}|${opportunity.kind}|${opportunity.model_ref}|${opportunity.provider_ref}|${opportunity.key_ref}|${opportunity.trigger_code}|${range}|${refreshTick}`;

  useEffect(() => {
    setSelectedSliceIdx(null);
  }, [opportunity.id, range]);

  useEffect(() => {
    setCopiedPrescription(false);
    setTuningOpen(false);
    setTuningAction(defaultTuningPreset(opportunity));
    setTuningNote('');
    setTuningError('');
  }, [opportunity.id]);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError('');

    api
      .opportunityTrend({
        kind: opportunity.kind,
        model: opportunity.model_ref,
        provider: opportunity.provider_ref,
        key: opportunity.key_ref,
        trigger: opportunity.trigger_code,
        range,
      })
      .then((res) => {
        if (cancelled) return;
        setTrend(res);
      })
      .catch((err) => {
        if (cancelled) return;
        setError(err instanceof Error ? err.message : '加载优化趋势失败');
        setTrend(null);
      })
      .finally(() => {
        if (!cancelled) {
          setLoading(false);
          setSettledKey(trendRequestKey);
        }
      });

    return () => {
      cancelled = true;
    };
  }, [
    trendRequestKey,
    opportunity.kind,
    opportunity.model_ref,
    opportunity.provider_ref,
    opportunity.key_ref,
    opportunity.trigger_code,
    range,
  ]);

  const points = useMemo(() => trend?.points ?? [], [trend]);
  const selectedPoint =
    selectedSliceIdx !== null && points[selectedSliceIdx] ? points[selectedSliceIdx] : null;

  const sessionWindow = useMemo(() => {
    if (selectedPoint) {
      const startMs = new Date(selectedPoint.ts).getTime();
      const endMs = selectedPoint.end_ts
        ? new Date(selectedPoint.end_ts).getTime()
        : startMs + Math.max(60, trend?.interval_seconds ?? 3600) * 1000;
      if (Number.isFinite(startMs) && Number.isFinite(endMs) && endMs > startMs) {
        return {
          from: new Date(startMs).toISOString(),
          to: new Date(endMs).toISOString(),
          sliceLabel: `时段 ${formatBucketWindow(selectedPoint.ts, trend?.interval_seconds ?? 3600, range)}`,
        };
      }
    }
    const lastPt = points.length > 0 ? points[points.length - 1] : null;
    const endCandidate = lastPt?.end_ts || lastPt?.ts;
    const toMs = endCandidate ? new Date(endCandidate).getTime() : Date.now();
    const validToMs = Number.isFinite(toMs) ? Math.max(toMs, Date.now() - 5 * 60_000) : Date.now();
    const firstPt = points.length > 0 ? points[0] : null;
    const fromCandidate = firstPt?.ts ? new Date(firstPt.ts).getTime() : validToMs - OPP_RANGE_MS[range];
    const maxSpanMs = 7 * 24 * 60 * 60_000 - 60_000;
    let validFromMs =
      Number.isFinite(fromCandidate) && fromCandidate < validToMs
        ? fromCandidate
        : validToMs - OPP_RANGE_MS[range];
    if (validToMs - validFromMs > maxSpanMs) {
      validFromMs = validToMs - maxSpanMs;
    }
    return {
      from: new Date(validFromMs).toISOString(),
      to: new Date(validToMs).toISOString(),
      sliceLabel: '',
    };
  }, [selectedPoint, points, trend?.interval_seconds, range]);

  const tax = opportunityTaxInfo(opportunity.tax_type);
  const sev = opportunitySeverityInfo(opportunity.severity);
  const trigger = formatOpportunityTrigger(opportunity);
  const title = formatOpportunityTitle(opportunity);
  const defaultSort: SessionSort =
    opportunity.kind === 'cache_truth'
      ? 'cache_gap'
      : opportunity.kind === 'hedge_sunk_cost'
        ? 'cost'
        : 'waste';

  const showLeverageBar =
    opportunity.kind === 'timeout_switch' || opportunity.kind === 'hedge_sunk_cost';

  // Compute visual balance split for Wait Tax vs Hedge Cost leverage
  const leverageVisual = useMemo(() => {
    const waitHours = (summary?.recoverable_wait_ms ?? opportunity.wasted_wait_ms ?? 0) / 3_600_000;
    const hedgeSharePct = (summary?.hedge_cost_share ?? 0) * 100;
    // Normalized weight comparing wait-pain vs hedge-cost-pressure (purely visual fulcrum)
    const waitPressure = Math.min(100, waitHours * 12 + (opportunity.kind === 'timeout_switch' ? 22 : 8));
    const costPressure = Math.min(100, hedgeSharePct * 5 + (opportunity.kind === 'hedge_sunk_cost' ? 22 : 8));
    const total = Math.max(1, waitPressure + costPressure);
    const waitPct = Math.max(20, Math.min(80, Math.round((waitPressure / total) * 100)));
    return { waitPct, costPct: 100 - waitPct };
  }, [summary, opportunity.wasted_wait_ms, opportunity.kind]);

  const sortedCacheKeys = useMemo(() => {
    if (!cacheMatrixRow?.keys) return [];
    return [...cacheMatrixRow.keys].sort((a, b) => b.cache_hit_ratio - a.cache_hit_ratio);
  }, [cacheMatrixRow]);

  const siblingOpportunities = useMemo(
    () =>
      opportunities
        .filter(
          (o) =>
            o.id !== opportunity.id &&
            ((opportunity.model_ref && o.model_ref === opportunity.model_ref) ||
              (opportunity.provider_ref && o.provider_ref === opportunity.provider_ref)),
        )
        .slice(0, 5),
    [opportunities, opportunity.id, opportunity.model_ref, opportunity.provider_ref],
  );

  const matchedProviderRow = useMemo(
    () =>
      opportunity.provider_ref
        ? providerGrid.find((p) => p.provider_ref === opportunity.provider_ref)
        : undefined,
    [providerGrid, opportunity.provider_ref],
  );

  const matchedMatrixRow = useMemo(
    () =>
      opportunity.model_ref && opportunity.provider_ref
        ? matrix.find(
            (m) => m.model_ref === opportunity.model_ref && m.provider_ref === opportunity.provider_ref,
          )
        : undefined,
    [matrix, opportunity.model_ref, opportunity.provider_ref],
  );

  const keyState = keyStateInfo(
    matchedProviderRow?.active_key_state || matchedMatrixRow?.active_key_state,
  );
  const balanceText = formatBalanceDisplay(
    matchedProviderRow?.balance_display || matchedMatrixRow?.balance_display || '',
  );

  const handleCopyPrescription = async () => {
    const lines = [
      `【效能优化处方 · ${tax.label}】${title}`,
      `量化账单：${opportunity.quantified_bill || formatOpportunityBillCompact(opportunity).primary}`,
      `建议处方：${opportunity.prescription}`,
      opportunity.tradeoff_note ? `权衡说明：${opportunity.tradeoff_note}` : '',
    ].filter(Boolean);
    const ok = await copyToClipboard(lines.join('\n'));
    if (ok) {
      setCopiedPrescription(true);
      window.setTimeout(() => setCopiedPrescription(false), 1800);
      onNotify('已复制优化处方与量化账单到剪贴板');
    } else {
      onNotify('复制失败，请手动选中复制');
    }
  };

  const tuningScope = inferTuningScope(opportunity);
  const hasGuarantee = (opportunity.guarantee_applied_requests ?? 0) > 0;

  const handleSubmitTuning = async (e: React.FormEvent) => {
    e.preventDefault();
    const actionLabel = tuningAction.trim();
    if (!actionLabel) {
      setTuningError('请选择或填写调优动作');
      return;
    }
    setTuningSubmitting(true);
    setTuningError('');
    try {
      const created = await api.createTuning({
        scope_kind: tuningScope,
        opportunity_kind: opportunity.kind,
        model_ref: opportunity.model_ref,
        provider_ref: opportunity.provider_ref,
        provider_name: cleanProviderDisplay(opportunity.provider_name, opportunity.provider_ref),
        key_ref: opportunity.key_ref,
        key_name: opportunity.key_name,
        trigger_code: opportunity.trigger_code,
        action_label: actionLabel,
        note: tuningNote.trim(),
      });
      onTuningCreated?.(created);
      setTuningOpen(false);
      setTuningNote('');
      onNotify('已记录调优基线，将在 24h / 7d 自动对比前后效果');
    } catch (err) {
      setTuningError(err instanceof Error ? err.message : '记录调优基线失败');
    } finally {
      setTuningSubmitting(false);
    }
  };

  return (
    <div className="trend-page">
      {/* Top Back + Opportunity Quick Switcher */}
      <div className="trend-nav-bar">
        <button type="button" className="btn" onClick={onBack}>
          <ArrowLeft size={14} /> 返回大盘
        </button>

        {opportunities.length > 0 && (
          <div className="issue-switcher" aria-label="快捷切换效能优化项">
            {opportunities.slice(0, 6).map((it, idx) => {
              const t = opportunityTaxInfo(it.tax_type);
              const isActive = it.id === opportunity.id;
              const dotCls = t.tone === 'jade' ? 'dot-ok' : t.tone === 'cobalt' ? 'dot-cobalt' : 'dot-warn';
              return (
                <button
                  key={it.id}
                  type="button"
                  className={`issue-pill ${isActive ? 'active' : ''}`}
                  onClick={() => onSwitchOpportunity(it)}
                >
                  <span className={`issue-dot ${dotCls}`} />
                  <span>
                    #{idx + 1} {formatOpportunityTitle(it)}
                  </span>
                </button>
              );
            })}
          </div>
        )}
      </div>

      {/* Hero Context Header */}
      <section className="trend-hero">
        <div className="trend-hero-left">
          <div className="trend-hero-badges">
            <span className={`badge badge-${tax.badgeCls}`}>{tax.label}</span>
            <span className={`badge badge-${sev.cls}`}>{sev.label}</span>
            <span className={`badge badge-${trigger.cls} mono`}>{trigger.label}</span>
            {opportunity.margin_inverted && (
              <span className="badge badge-crit" title="缓存保底补贴高于用户实付或占比超过 50%">
                毛利倒挂
              </span>
            )}
            {opportunity.kind === 'cache_truth' && opportunity.benchmark_low_sample && (
              <span className="badge badge-warn" title="同模型最优基准样本量偏少，对比仅供参考">
                基准样本偏少
              </span>
            )}
            <span className="badge badge-neutral mono">近 {opportunityWindow}</span>
          </div>
          <h1 className="trend-hero-title">{title}</h1>
          <div className="trend-hero-sub">{opportunity.headline}</div>
        </div>

        {/* 4-Card Opportunity Summary Strip */}
        <div className="trend-summary-grid">
          {opportunity.kind === 'cache_truth' ? (
            hasGuarantee ? (
              <>
                <div className="summary-tile">
                  <div className="summary-label">上游实测 vs 保底用户缓存</div>
                  <div className="summary-val mono text-warn">
                    {formatPct(opportunity.cache_hit_ratio, 1)}
                    <span className="text-muted"> vs </span>
                    <span className="text-cobalt">
                      {formatPct(opportunity.user_billed_cache_ratio ?? 0, 1)}
                    </span>
                  </div>
                  <div className="summary-sub mono" title={opportunity.model_best_key_label}>
                    同模型最优 {formatPct(opportunity.model_best_cache_ratio, 1)}
                    {(opportunity.model_best_sample_count ?? 0) > 0
                      ? ` · ${(opportunity.model_best_sample_count ?? 0).toLocaleString()} 次`
                      : ''}
                    {opportunity.cache_gap_pp > 0 ? ` (-${opportunity.cache_gap_pp.toFixed(1)}pp)` : ''}
                  </div>
                </div>

                <div className="summary-tile">
                  <div className="summary-label">
                    平台保底补贴
                    {opportunity.margin_inverted && (
                      <span className="badge badge-crit cm-best-pill" style={{ marginLeft: 5 }}>
                        毛利倒挂
                      </span>
                    )}
                  </div>
                  <div className={`summary-val mono ${opportunity.margin_inverted ? 'text-crit' : 'text-warn'}`}>
                    {formatUSD(opportunity.platform_subsidy_usd ?? 0)}
                  </div>
                  <div className="summary-sub mono">
                    保底 {(opportunity.guarantee_applied_requests ?? 0).toLocaleString()} 次 (
                    {formatPct(opportunity.guarantee_applied_ratio ?? 0, 0)}) · 实收{' '}
                    {formatUSD(opportunity.user_paid_usd ?? 0)}
                  </div>
                </div>

                <div className="summary-tile">
                  <div className="summary-label">缓存缺口 Token</div>
                  <div className="summary-val mono text-crit">
                    {formatTokensShort(opportunity.cache_gap_tokens)}
                  </div>
                  <div className="summary-sub mono">
                    上游费 {formatUSD(opportunity.supplier_cost_usd ?? 0)} · 切流缺{' '}
                    {formatTokensShort(opportunity.failover_gap_tokens)}
                  </div>
                </div>

                <div className="summary-tile">
                  <div className="summary-label">受影响请求与平均首字</div>
                  <div className="summary-val mono">
                    {opportunity.requests.toLocaleString()} 次 · {opportunity.affected_users} 人
                  </div>
                  <div className="summary-sub mono">
                    撕裂 {opportunity.severe_tear_requests} 次 · TTFT{' '}
                    {formatLatencyMs(opportunity.avg_ttft_ms)}
                  </div>
                </div>
              </>
            ) : (
              <>
                <div className="summary-tile">
                  <div className="summary-label">实测缓存 vs 同模型最优</div>
                  <div className="summary-val mono text-warn">
                    {formatPct(opportunity.cache_hit_ratio, 1)}
                    <span className="text-muted"> vs </span>
                    <span className="text-ok">{formatPct(opportunity.model_best_cache_ratio, 1)}</span>
                  </div>
                  <div className="summary-sub mono" title={opportunity.model_best_key_label}>
                    最优 {opportunity.model_best_key_label || '同模型最优'}
                    {(opportunity.model_best_sample_count ?? 0) > 0
                      ? ` · ${(opportunity.model_best_sample_count ?? 0).toLocaleString()} 次`
                      : ''}
                  </div>
                </div>

                <div className="summary-tile">
                  <div className="summary-label">缓存缺口 Token</div>
                  <div className="summary-val mono text-crit">
                    {formatTokensShort(opportunity.cache_gap_tokens)}
                  </div>
                  <div className="summary-sub mono">
                    切流缺口 {formatTokensShort(opportunity.failover_gap_tokens)} · 理论{' '}
                    {formatTokensShort(opportunity.theoretical_cache_tokens)}
                  </div>
                </div>

                <div className="summary-tile">
                  <div className="summary-label">受影响请求与严重撕裂</div>
                  <div className="summary-val mono">
                    {opportunity.requests.toLocaleString()} 次 · {opportunity.affected_users} 人
                  </div>
                  <div className="summary-sub mono">
                    严重撕裂 {opportunity.severe_tear_requests} 次 · 切流 {opportunity.failover_requests} 次
                  </div>
                </div>

                <div className="summary-tile">
                  <div className="summary-label">低缓落差与平均首字</div>
                  <div className="summary-val mono text-crit">
                    -{opportunity.cache_gap_pp.toFixed(1)}pp
                  </div>
                  <div className="summary-sub mono">
                    平均 TTFT {formatLatencyMs(opportunity.avg_ttft_ms)}
                  </div>
                </div>
              </>
            )
          ) : opportunity.kind === 'hedge_sunk_cost' ? (
            <>
              <div className="summary-tile">
                <div className="summary-label">对冲落败沉没成本</div>
                <div className="summary-val mono text-cobalt">
                  {formatUSD(opportunity.sunk_cost_usd)}
                </div>
                <div className="summary-sub mono">
                  平台实付 {formatUSD(opportunity.platform_cost_usd)}
                </div>
              </div>

              <div className="summary-tile">
                <div className="summary-label">落败尝试与关联请求</div>
                <div className="summary-val mono">
                  {opportunity.attempts.toLocaleString()} 次落败
                </div>
                <div className="summary-sub mono">
                  关联 {opportunity.requests.toLocaleString()} 次请求 · {opportunity.affected_users} 人
                </div>
              </div>

              <div className="summary-tile">
                <div className="summary-label">对冲落败耗时</div>
                <div className="summary-val mono">
                  {formatWaitDuration(opportunity.avg_wait_ms)}
                </div>
                <div className="summary-sub mono">
                  最长 {formatWaitDuration(opportunity.max_wait_ms)}
                </div>
              </div>

              <div className="summary-tile">
                <div className="summary-label">全站对冲费占主交付</div>
                <div className="summary-val mono">
                  {summary ? formatPct(summary.hedge_cost_share, 1) : '—'}
                </div>
                <div className="summary-sub mono">
                  主交付 {summary ? formatUSD(summary.delivered_primary_cost_usd) : '—'}
                </div>
              </div>
            </>
          ) : (
            <>
              <div className="summary-tile">
                <div className="summary-label">累计可回收空等</div>
                <div className="summary-val mono text-crit">
                  {formatWaitDuration(opportunity.wasted_wait_ms)}
                </div>
                <div className="summary-sub mono">
                  单次均等 {formatWaitDuration(opportunity.avg_wait_ms)}
                </div>
              </div>

              <div className="summary-tile">
                <div className="summary-label">单次峰值空等</div>
                <div className="summary-val mono text-warn">
                  {formatWaitDuration(opportunity.max_wait_ms)}
                </div>
                <div className="summary-sub mono">触发 {trigger.label}</div>
              </div>

              <div className="summary-tile">
                <div className="summary-label">
                  {opportunity.kind === 'midstream_retry' ? '流中重试波及请求' : '200-OK 受损请求'}
                </div>
                <div className="summary-val mono">
                  {opportunity.requests.toLocaleString()} 次 · {opportunity.affected_users} 人
                </div>
                <div className="summary-sub mono">
                  {opportunity.kind === 'midstream_retry'
                    ? `流中重试 ${opportunity.attempts.toLocaleString()} 次`
                    : `前置失败 ${opportunity.attempts.toLocaleString()} 次`}
                </div>
              </div>

              <div className="summary-tile">
                <div className="summary-label">前置沉没上游费</div>
                <div className="summary-val mono">
                  {formatUSD(opportunity.sunk_cost_usd)}
                </div>
                <div className="summary-sub mono">
                  平台承担 {formatUSD(opportunity.platform_cost_usd)}
                </div>
              </div>
            </>
          )}
        </div>
      </section>

      {/* Compact 2-Column Investigation Workspace */}
      <div className="trend-workspace">
        {/* LEFT COLUMN (~60%): Opportunity Trend Chart + Request Samples w/ Inline Waterfall */}
        <div className="trend-left-col">
          <OpportunityTrendChart
            opportunity={opportunity}
            trend={trend}
            range={range}
            loading={loading}
            error={error}
            selectedIdx={selectedSliceIdx}
            onRangeChange={(r) => {
              setRange(r);
              setSelectedSliceIdx(null);
            }}
            onSelectPoint={setSelectedSliceIdx}
          />

          <SessionSamplesPanel
            mode="opportunity"
            kind={opportunity.kind}
            model={opportunity.model_ref}
            provider={opportunity.provider_ref}
            keyRef={opportunity.key_ref}
            defaultSort={defaultSort}
            from={sessionWindow.from}
            to={sessionWindow.to}
            limit={15}
            variant="panel"
            compact
            windowLabel={`窗口 ${range}`}
            showDate={range === '7d'}
            waitingForWindow={settledKey !== trendRequestKey}
            refreshKey={`${settledKey}|${selectedSliceIdx ?? 'all'}`}
            activeSliceLabel={sessionWindow.sliceLabel || undefined}
            onClearSlice={() => setSelectedSliceIdx(null)}
            onNotify={onNotify}
          />
        </div>

        {/* RIGHT COLUMN (~40%): 3-Part Decision/Prescription Card + Peer Key Cache Truth Matrix */}
        <div className="trend-right-col">
          {/* Card 1: 3-Part Decision & Prescription Card */}
          <section className="panel trend-side-card">
            <div className="companion-head">
              <div className="companion-head-title">
                <h2 className="panel-title">决策与可执行处方</h2>
                <span className="panel-sub">量化账单 · 落地动作 · 权衡边界</span>
              </div>
              <span className={`badge badge-${sev.cls} mono`}>收益分 {Math.round(opportunity.score)}</span>
            </div>

            <div className="trend-side-body">
              {/* Part 1: Quantified Bill */}
              <div className="rx-block rx-bill">
                <div className="rx-block-head">
                  <Sparkles size={13} className="text-amber" />
                  <span>一、量化账单（近 {opportunityWindow}）</span>
                </div>
                <div className="rx-bill-text">
                  {opportunity.quantified_bill || formatOpportunityBillCompact(opportunity).primary}
                </div>
              </div>

              {/* Part 2: Actionable Prescription */}
              <div className="rx-block rx-action">
                <div className="rx-block-head">
                  <Wrench size={13} className="text-cobalt" />
                  <span>二、可执行处方</span>
                </div>
                <div className="rx-action-text">{opportunity.prescription}</div>
              </div>

              {/* Part 3: Tradeoff Note */}
              {opportunity.tradeoff_note && (
                <div className="rx-block rx-tradeoff">
                  <div className="rx-block-head">
                    <ShieldAlert size={13} className="text-warn" />
                    <span>三、代价与权衡红线</span>
                  </div>
                  <div className="rx-tradeoff-text">{opportunity.tradeoff_note}</div>
                </div>
              )}

              {/* Wait Tax <-> Hedge Cost Dual Leverage Bar (timeout_switch & hedge_sunk_cost) */}
              {showLeverageBar && summary && (
                <div className="leverage-box">
                  <div className="leverage-head">
                    <span className="leverage-title">
                      <Scale size={13} /> 等待税 ⇄ 对冲费 双端杠杆对照
                    </span>
                    <span className="mono text-muted">
                      对冲占主交付 {formatPct(summary.hedge_cost_share, 1)}
                    </span>
                  </div>

                  <div className="leverage-ends">
                    <div className="leverage-end is-wait">
                      <span className="leverage-end-k">可回收等待税</span>
                      <strong className="mono text-warn">
                        {formatWaitDuration(summary.recoverable_wait_ms)}
                      </strong>
                      <span className="leverage-end-sub mono">
                        慢超时 {formatWaitDuration(summary.timeout_switch_wait_ms)} ·{' '}
                        {summary.affected_200_requests.toLocaleString()} 次 200-OK
                      </span>
                    </div>

                    <div className="leverage-end is-cost">
                      <span className="leverage-end-k">对冲沉没成本</span>
                      <strong className="mono text-cobalt">
                        {formatUSD(summary.hedge_sunk_cost_usd)}
                      </strong>
                      <span className="leverage-end-sub mono">
                        {summary.hedge_lost_attempts.toLocaleString()} 次落败 · 主交付{' '}
                        {formatUSD(summary.delivered_primary_cost_usd)}
                      </span>
                    </div>
                  </div>

                  <div className="leverage-bar-track" aria-label="等待税与对冲费双端杠杆比例条">
                    <div
                      className="leverage-bar-wait"
                      style={{ width: `${leverageVisual.waitPct}%` }}
                    />
                    <span className="leverage-fulcrum" />
                    <div
                      className="leverage-bar-cost"
                      style={{ width: `${leverageVisual.costPct}%` }}
                    />
                  </div>

                  <div className="leverage-caption">
                    <span>← 缩短 hedge.wait / 降低首字超时（以费换快）</span>
                    <span>放宽 hedge.wait / 限并发（省沉没费）→</span>
                  </div>
                </div>
              )}
            </div>

            <div className="trend-side-foot">
              <div className="trend-side-foot-actions">
                <button
                  type="button"
                  className="btn btn-sm btn-primary"
                  onClick={() => void handleCopyPrescription()}
                >
                  {copiedPrescription ? <Check size={13} /> : <Copy size={13} />}
                  <span>{copiedPrescription ? '已复制处方' : '复制优化处方'}</span>
                </button>
                <button
                  type="button"
                  className={`btn btn-sm btn-tuning-toggle ${tuningOpen ? 'is-open' : ''}`}
                  onClick={() => {
                    setTuningOpen((v) => !v);
                    setTuningError('');
                  }}
                  aria-expanded={tuningOpen}
                >
                  <ClipboardCheck size={13} />
                  <span>标记已调优</span>
                </button>
              </div>
              <span className="mono text-muted" style={{ fontSize: 11 }}>
                只读量化研判 · 调参后可记录对比基线
              </span>
            </div>

            {tuningOpen && (
              <form className="tuning-inline-form" onSubmit={(e) => void handleSubmitTuning(e)}>
                <div className="tuning-form-head">
                  <span className="tuning-form-title">标记已调优 · 记录对比基线</span>
                  <button
                    type="button"
                    className="btn btn-sm btn-icon tuning-form-close"
                    onClick={() => setTuningOpen(false)}
                    aria-label="收起调优表单"
                  >
                    <X size={12} />
                  </button>
                </div>

                <div className="tuning-form-scope mono">
                  <span className="badge badge-neutral mg-mini-pill">
                    {tuningScopeLabel(tuningScope)}
                  </span>
                  <span className="badge badge-neutral mg-mini-pill">
                    {formatOpportunityKindLabel(opportunity.kind)}
                  </span>
                  <span className="tuning-form-target" title={title}>
                    {title}
                  </span>
                </div>

                <div className="tuning-preset-wrap" role="group" aria-label="快捷调优动作预设">
                  {TUNING_ACTION_PRESETS.map((preset) => (
                    <button
                      key={preset}
                      type="button"
                      className={`tuning-preset-pill ${tuningAction === preset ? 'active' : ''}`}
                      onClick={() => setTuningAction(preset)}
                    >
                      {preset}
                    </button>
                  ))}
                </div>

                <div className="tuning-form-fields">
                  <input
                    type="text"
                    className="tuning-form-input"
                    value={tuningNote}
                    onChange={(e) => setTuningNote(e.target.value)}
                    placeholder="备注调参详情（选填，例如：首字超时 30s → 12s / 权重 100 → 20）"
                    maxLength={240}
                  />
                </div>

                {tuningError && <div className="tuning-form-err">{tuningError}</div>}

                <div className="tuning-form-foot">
                  <span className="text-muted tuning-form-hint">
                    将在 24h / 7d 窗口自动对比调优前后空等、缓存与补贴
                  </span>
                  <div className="tuning-form-btns">
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={tuningSubmitting}
                      onClick={() => setTuningOpen(false)}
                    >
                      取消
                    </button>
                    <button
                      type="submit"
                      className="btn btn-sm btn-primary"
                      disabled={tuningSubmitting}
                    >
                      <Check size={12} />
                      <span>{tuningSubmitting ? '记录中…' : '记录对比基线'}</span>
                    </button>
                  </div>
                </div>
              </form>
            )}
          </section>

          {/* Card 2: Same-Model Key Cache Truth Comparison (for cache_truth) OR Sibling Context */}
          {opportunity.kind === 'cache_truth' ? (
            <section className="panel trend-side-card">
              <div className="companion-head">
                <div className="companion-head-title">
                  <h2 className="panel-title">同模型各密钥缓存真伪对照</h2>
                  <span className="mono text-muted" style={{ fontSize: 11 }}>
                    {opportunity.model_ref}
                    {(cacheMatrixRow?.best_sample_count ?? 0) > 0
                      ? ` · 最优基准 ${(cacheMatrixRow?.best_sample_count ?? 0).toLocaleString()} 次`
                      : ''}
                  </span>
                </div>
                <div className="side-head-pills">
                  {cacheMatrixRow?.benchmark_low_sample && (
                    <span className="badge badge-warn cm-best-pill">样本偏少</span>
                  )}
                  {(cacheMatrixRow?.total_subsidy_usd ?? 0) > 0 && (
                    <span className="badge badge-warn mono cm-best-pill">
                      补贴 {formatUSD(cacheMatrixRow?.total_subsidy_usd ?? 0)}
                    </span>
                  )}
                  {cacheMatrixRow && (
                    <span
                      className={`badge ${cacheMatrixRow.spread_pp >= 15 ? 'badge-crit' : 'badge-warn'} mono`}
                    >
                      差值 {cacheMatrixRow.spread_pp.toFixed(1)}pp
                    </span>
                  )}
                </div>
              </div>

              <div className="trend-side-body">
                {sortedCacheKeys.length === 0 ? (
                  <div className="insight-list-empty">
                    当前窗口仅有单一密钥样本，暂无同模型多密钥横向对照。
                  </div>
                ) : (
                  <div className="side-cache-matrix">
                    {sortedCacheKeys.map((k, idx) => {
                      const isCurrent =
                        k.provider_ref === opportunity.provider_ref &&
                        k.key_ref === opportunity.key_ref;
                      const isBest = idx === 0 || k.delta_from_best_pp <= 0.5;
                      const barCls =
                        k.margin_inverted || k.delta_from_best_pp >= 18
                          ? 'crit'
                          : k.delta_from_best_pp >= 7
                            ? 'warn'
                            : 'ok';
                      const pct = Math.max(3, Math.min(100, k.cache_hit_ratio * 100));
                      const billedRatio = k.user_billed_cache_ratio ?? 0;
                      const billedPct = Math.max(0, Math.min(100, billedRatio * 100));
                      const keyHasGuarantee =
                        (k.guarantee_applied_requests ?? 0) > 0 || (k.platform_subsidy_usd ?? 0) > 0;
                      const bestPct = Math.max(
                        0,
                        Math.min(100, (cacheMatrixRow?.best_cache_hit_ratio ?? 0) * 100),
                      );
                      const matched = opportunities.find(
                        (o) =>
                          o.kind === 'cache_truth' &&
                          o.model_ref === opportunity.model_ref &&
                          o.provider_ref === k.provider_ref &&
                          o.key_ref === k.key_ref,
                      );
                      const label = shortKeyName(k.provider_name, k.provider_ref, k.key_name, k.key_ref);

                      const inner = (
                        <>
                          <div className="side-pivot-top">
                            <span className={`side-pivot-name ${isCurrent ? 'peer-name-cur' : ''}`} title={label}>
                              {label}
                              {isCurrent ? '（当前）' : ''}
                              {isBest && <span className="badge badge-ok cm-best-pill">最优</span>}
                              {k.margin_inverted && (
                                <span className="badge badge-crit cm-best-pill">毛利倒挂</span>
                              )}
                            </span>
                            <span className={`mono side-pivot-val text-${barCls}`}>
                              {formatPct(k.cache_hit_ratio, 1)}
                              {!isBest && (
                                <span className="cm-inline-delta">
                                  {' '}
                                  (-{k.delta_from_best_pp.toFixed(1)}pp)
                                </span>
                              )}
                              {matched && !isCurrent && (
                                <ChevronRight size={12} className="side-pivot-arrow" />
                              )}
                            </span>
                          </div>
                          <div className="cm-bar-track side-cm-track">
                            {keyHasGuarantee && billedPct > pct && (
                              <div
                                className="cm-bar-guarantee"
                                style={{ width: `${billedPct.toFixed(1)}%` }}
                              />
                            )}
                            <div className={`cm-bar-fill ${barCls}`} style={{ width: `${pct.toFixed(1)}%` }} />
                            {bestPct > 5 && (
                              <span className="cm-best-marker" style={{ left: `${bestPct.toFixed(1)}%` }} />
                            )}
                          </div>
                          <div className="side-pivot-meta mono">
                            <span>
                              {k.requests.toLocaleString()} 次 · 缺口 {formatTokensShort(k.cache_gap_tokens)}
                            </span>
                            <span>
                              {k.failover_requests > 0 ? `切流 ${k.failover_requests} 次` : '主路交付'}
                              {k.avg_ttft_ms > 0 ? ` · TTFT ${formatLatencyMs(k.avg_ttft_ms)}` : ''}
                            </span>
                          </div>
                          {keyHasGuarantee && (
                            <div className="side-pivot-meta side-pivot-subsidy mono">
                              <span className="text-cobalt">
                                实测 {formatPct(k.cache_hit_ratio, 1)} · 保底{' '}
                                {formatPct(billedRatio, 1)}
                              </span>
                              <span className={k.margin_inverted ? 'text-crit' : 'text-warn'}>
                                平台补贴 {formatUSD(k.platform_subsidy_usd ?? 0)}
                              </span>
                            </div>
                          )}
                        </>
                      );

                      return matched && !isCurrent ? (
                        <button
                          key={`${k.provider_ref}-${k.key_ref}-${idx}`}
                          type="button"
                          className="side-pivot-row"
                          onClick={() => onSwitchOpportunity(matched)}
                          title={`点击切换至 ${label}`}
                        >
                          {inner}
                        </button>
                      ) : (
                        <div
                          key={`${k.provider_ref}-${k.key_ref}-${idx}`}
                          className={`side-pivot-row is-static ${isCurrent ? 'is-current' : ''}`}
                        >
                          {inner}
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            </section>
          ) : (
            <section className="panel trend-side-card">
              <div className="companion-head">
                <div className="companion-head-title">
                  <h2 className="panel-title">通道状态与关联优化</h2>
                  <span className="panel-sub">同模型/同渠道其他可回收项</span>
                </div>
                {(matchedProviderRow || matchedMatrixRow) && (
                  <span className={`badge badge-${keyState.cls}`}>{keyState.label}</span>
                )}
              </div>

              <div className="trend-side-body">
                {(matchedProviderRow || matchedMatrixRow) && (
                  <div className="side-key-banner mono">
                    <span>
                      当前通道：
                      <strong>
                        {cleanProviderDisplay(opportunity.provider_name, opportunity.provider_ref)}
                      </strong>
                    </span>
                    <span className="text-muted">
                      {balanceText ? `余额 ${balanceText}` : `密钥${keyState.label}`}
                    </span>
                  </div>
                )}

                {siblingOpportunities.length === 0 ? (
                  <div className="insight-list-empty">
                    该模型与通道在当前窗口下无其他重叠效能优化项。
                  </div>
                ) : (
                  <div className="side-pivot-list">
                    {siblingOpportunities.map((sib) => {
                      const sTax = opportunityTaxInfo(sib.tax_type);
                      const sBill = formatOpportunityBillCompact(sib);
                      return (
                        <button
                          key={sib.id}
                          type="button"
                          className="side-pivot-row"
                          onClick={() => onSwitchOpportunity(sib)}
                        >
                          <div className="side-pivot-top">
                            <span className="side-pivot-name" title={formatOpportunityTitle(sib)}>
                              <span className={`badge badge-${sTax.badgeCls} cm-best-pill`}>
                                {sTax.label}
                              </span>{' '}
                              {formatOpportunityTitle(sib)}
                            </span>
                            <span className={`mono side-pivot-val ${sBill.primaryCls}`}>
                              {sBill.primary}
                              <ChevronRight size={12} className="side-pivot-arrow" />
                            </span>
                          </div>
                          <div className="side-pivot-meta mono">
                            <span>{sib.trigger_label || sib.trigger_code}</span>
                            <span>{sib.affected_users} 人 · {sib.requests.toLocaleString()} 次</span>
                          </div>
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>
            </section>
          )}
        </div>
      </div>
    </div>
  );
}
