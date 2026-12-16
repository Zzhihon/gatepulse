import { useEffect, useMemo, useRef, useState } from 'react';
import { ArrowLeft, ChevronRight, Copy, RefreshCw, Sparkles } from 'lucide-react';
import { api } from '../api/client';
import type {
  CacheTruthModelRow,
  ExplanationResponse,
  FamilyHealthRow,
  KlineCandle,
  KlineMetric,
  KlineRange,
  KlineResponse,
  MatrixRow,
  ModelHealthRow,
  OpportunityItem,
  OpportunitySummary,
  OpportunityWindow,
  PeerProviderSummary,
  Phenomenon,
  ProviderHealthRow,
  RecentShock,
  TuningCheckpointView,
} from '../types/api';
import {
  buildGroupNotice,
  causeLabel,
  copyToClipboard,
  displayIssueTitle,
  familyStatusInfo,
  formatBalanceDisplay,
  formatBucketLabel,
  formatBucketWindow,
  formatCredits,
  formatDurationSec,
  formatFamilyDisplay,
  formatIssueUserImpact,
  formatLatencyMs,
  formatMetricValue,
  formatPct,
  formatRPM,
  impactDomainLabel,
  issueSpecialBadges,
  keyStateInfo,
  parseCredits,
  prevalenceInfo,
} from '../utils/format';
import {
  buildSplineAreaPath,
  buildSplineBandPath,
  buildSplinePath,
  computeNiceScale,
  roundedTopBarPath,
  type Point2D,
} from '../utils/spline';
import { SessionSamplesPanel } from './SessionSamplesPanel';
import { OpportunityInvestigationView } from './OpportunityInvestigationView';

export interface TrendTarget {
  kind: 'issue' | 'model' | 'provider' | 'platform' | 'family' | 'opportunity';
  issue?: Phenomenon;
  familyRow?: FamilyHealthRow;
  recentShock?: RecentShock;
  opportunity?: OpportunityItem;
  cacheMatrixRow?: CacheTruthModelRow;
  opportunitySummary?: OpportunitySummary;
  opportunityWindow?: OpportunityWindow;
  family?: string;
  model?: string;
  provider?: string;
  providerName?: string;
  initialRange?: KlineRange;
  title: string;
  subtitle: string;
}

interface EventTrendViewProps {
  target: TrendTarget;
  activeIssues: Phenomenon[];
  opportunities?: OpportunityItem[];
  modelGrid: ModelHealthRow[];
  providerGrid?: ProviderHealthRow[];
  matrix: MatrixRow[];
  initialMetric: KlineMetric;
  refreshTick: number;
  selectedSliceIdx: number | null;
  onBack: () => void;
  onSwitchIssue: (issue: Phenomenon) => void;
  onSwitchOpportunity?: (item: OpportunityItem) => void;
  onTuningCreated?: (cp: TuningCheckpointView) => void;
  onPivotProvider: (providerRef: string, providerName: string, metric?: KlineMetric) => void;
  onPivotModel: (row: ModelHealthRow, preferredMetric?: KlineMetric) => void;
  onPivotModelByRef: (modelRef: string, preferredMetric?: KlineMetric) => void;
  onSelectSlice: (idx: number | null, data: KlineResponse | null, metric: KlineMetric, range: KlineRange) => void;
  onNotify: (msg: string) => void;
}

const RANGES: KlineRange[] = ['15m', '1h', '6h', '24h', '7d', '14d', '30d'];
const RANGE_WINDOW_MS: Record<KlineRange, number> = {
  '15m': 15 * 60_000,
  '1h': 60 * 60_000,
  '6h': 6 * 60 * 60_000,
  '24h': 24 * 60 * 60_000,
  '7d': 7 * 24 * 60 * 60_000 - 60_000,
  '14d': 7 * 24 * 60 * 60_000 - 60_000,
  '30d': 7 * 24 * 60 * 60_000 - 60_000,
};
const METRICS: { id: KlineMetric; label: string }[] = [
  { id: 'failure', label: '失败率' },
  { id: 'latency', label: 'P95 时延' },
  { id: 'cache', label: '缓存命中率' },
  { id: 'rpm', label: 'RPM' },
];

function isCandleValidForMetric(c: KlineCandle, metric: KlineMetric): boolean {
  if (metric !== 'cache') return true;
  if (typeof c.has_cache_data === 'boolean') return c.has_cache_data;
  return c.cache_hit_ratio > 0 || c.close > 0 || c.high > 0;
}

export function EventTrendView(props: EventTrendViewProps) {
  if (props.target.kind === 'opportunity' && props.target.opportunity) {
    return (
      <OpportunityInvestigationView
        opportunity={props.target.opportunity}
        cacheMatrixRow={props.target.cacheMatrixRow}
        summary={props.target.opportunitySummary}
        opportunityWindow={props.target.opportunityWindow}
        opportunities={props.opportunities ?? []}
        providerGrid={props.providerGrid}
        matrix={props.matrix}
        refreshTick={props.refreshTick}
        onBack={props.onBack}
        onSwitchOpportunity={props.onSwitchOpportunity ?? (() => undefined)}
        onTuningCreated={props.onTuningCreated}
        onNotify={props.onNotify}
      />
    );
  }
  return <FaultEventTrendView {...props} />;
}

function FaultEventTrendView({
  target,
  activeIssues,
  modelGrid,
  providerGrid = [],
  matrix,
  initialMetric,
  refreshTick,
  selectedSliceIdx,
  onBack,
  onSwitchIssue,
  onPivotProvider,
  onPivotModel,
  onPivotModelByRef,
  onSelectSlice,
  onNotify,
}: EventTrendViewProps) {
  const [range, setRange] = useState<KlineRange>(target.initialRange ?? '24h');
  const [metric, setMetric] = useState<KlineMetric>(initialMetric);
  const [kline, setKline] = useState<KlineResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [settledKey, setSettledKey] = useState('');
  const [error, setError] = useState('');
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const [hudLeft, setHudLeft] = useState<number>(16);
  const [explanations, setExplanations] = useState<Record<string, ExplanationResponse>>({});
  const [explainingId, setExplainingId] = useState<string | null>(null);
  const [explainErr, setExplainErr] = useState<string>('');
  const stageRef = useRef<HTMLDivElement | null>(null);

  const effectiveFamily =
    target.kind === 'family'
      ? (target.family || target.familyRow?.family || '')
      : target.kind === 'issue' && target.issue?.entity_kind === 'family'
        ? (target.issue.family || target.issue.entity_ref || target.family || '')
        : '';
  const klineModel = effectiveFamily ? '' : (target.model ?? '');
  const klineProvider = effectiveFamily ? '' : (target.provider ?? '');

  const klineRequestKey = `${effectiveFamily}|${klineModel}|${klineProvider}|${range}|${metric}|${refreshTick}`;

  useEffect(() => {
    setMetric(initialMetric);
    setRange(target.initialRange ?? '24h');
    setExplainErr('');
  }, [initialMetric, target.initialRange, target.kind, effectiveFamily, target.model, target.provider, target.issue?.id, target.recentShock?.id]);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError('');
    setHoverIdx(null);
    api
      .kline({
        family: effectiveFamily || undefined,
        model: klineModel,
        provider: klineProvider,
        range,
        metric,
      })
      .then((res) => {
        if (cancelled) return;
        setKline(res);
      })
      .catch((err) => {
        if (cancelled) return;
        setError(err instanceof Error ? err.message : '加载趋势数据失败');
        setKline(null);
      })
      .finally(() => {
        if (!cancelled) {
          setLoading(false);
          setSettledKey(klineRequestKey);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [klineRequestKey, effectiveFamily, klineModel, klineProvider, range, metric]);

  const candles = kline?.candles ?? [];
  const issue = target.issue ?? null;
  const familyRow = target.familyRow ?? null;

  // Separate valid buckets (respecting has_cache_data === false for V1 cache buckets)
  const validIndices = useMemo(() => {
    const out: number[] = [];
    for (let i = 0; i < candles.length; i++) {
      if (isCandleValidForMetric(candles[i], metric)) out.push(i);
    }
    return out;
  }, [candles, metric]);

  const missingCacheCount = metric === 'cache' ? candles.length - validIndices.length : 0;
  const latest = candles.length > 0 ? candles[candles.length - 1] : null;
  const latestValid = validIndices.length > 0 ? candles[validIndices[validIndices.length - 1]] : null;

  // Baseline strictly from backend or median of valid buckets
  const baselineVal = useMemo(() => {
    if (kline && typeof kline.baseline === 'number' && Number.isFinite(kline.baseline) && kline.baseline > 0) {
      return kline.baseline;
    }
    if (metric === 'failure' && issue && issue.baseline_failure_ratio > 0) {
      return issue.baseline_failure_ratio;
    }
    if (metric === 'latency' && familyRow && familyRow.baseline_p95_ttft_ms > 0) {
      return familyRow.baseline_p95_ttft_ms;
    }
    if (validIndices.length === 0) return 0;
    const sorted = validIndices
      .map((i) => candles[i].close)
      .filter(Number.isFinite)
      .sort((a, b) => a - b);
    if (sorted.length === 0) return 0;
    return sorted[Math.floor(sorted.length / 2)];
  }, [kline, metric, issue, familyRow, candles, validIndices]);

  // True maximum valid point (never placed on 0.0% or invalid V1 buckets!)
  const peakIdx = useMemo(() => {
    if (validIndices.length === 0) return -1;
    let best = -1;
    for (const i of validIndices) {
      const v = candles[i].close;
      if (!Number.isFinite(v) || v <= 0) continue;
      if (best === -1 || v > candles[best].close) best = i;
    }
    return best;
  }, [candles, validIndices]);

  // Significant drop trough for cache hit rate (below baseline)
  const troughIdx = useMemo(() => {
    if (metric !== 'cache' || validIndices.length < 2) return -1;
    let lowest = validIndices[0];
    for (const i of validIndices) {
      if (candles[i].close < candles[lowest].close) lowest = i;
    }
    if (lowest === peakIdx) return -1;
    const ref = baselineVal > 0 ? baselineVal : (peakIdx >= 0 ? candles[peakIdx].close : 0);
    if (candles[lowest].close < ref - 0.025) return lowest;
    return -1;
  }, [metric, candles, validIndices, peakIdx, baselineVal]);

  // Inline summary stats strictly across valid buckets
  const windowStats = useMemo(() => {
    if (validIndices.length === 0) {
      return { avg: null as number | null, max: null as number | null, min: null as number | null, anomalyCount: 0 };
    }
    let sum = 0;
    let max = -Infinity;
    let min = Infinity;
    let anomalyCount = 0;
    for (const i of validIndices) {
      const c = candles[i];
      const v = c.close;
      sum += v;
      if (v > max) max = v;
      if (v < min) min = v;

      if (metric === 'cache') {
        const dropThresh = baselineVal > 0 ? Math.min(0.75, baselineVal - 0.08) : 0.72;
        if (v < dropThresh) anomalyCount++;
      } else if (metric === 'latency') {
        const slowThresh = baselineVal > 0 ? Math.max(4000, baselineVal * 1.5) : 5000;
        if (v >= slowThresh) anomalyCount++;
      } else if (metric === 'rpm') {
        const burstThresh = baselineVal > 0 ? Math.max(5, baselineVal * 2) : 0;
        if (burstThresh > 0 && v >= burstThresh) anomalyCount++;
      } else {
        const failThresh = baselineVal > 0 ? Math.max(0.05, baselineVal * 1.5) : 0.05;
        if (c.failed > 0 && v >= failThresh) anomalyCount++;
      }
    }
    return {
      avg: sum / validIndices.length,
      max,
      min,
      anomalyCount,
    };
  }, [candles, validIndices, metric, baselineVal]);

  // Matched operational metadata
  const matchedModelRow = useMemo(
    () => (target.model ? modelGrid.find((m) => m.model_ref === target.model) : undefined),
    [modelGrid, target.model],
  );
  const matchedProviderRow = useMemo(
    () => (target.provider ? providerGrid.find((p) => p.provider_ref === target.provider) : undefined),
    [providerGrid, target.provider],
  );
  const matchedMatrixRow = useMemo(
    () =>
      target.model && target.provider
        ? matrix.find((m) => m.model_ref === target.model && m.provider_ref === target.provider)
        : target.provider
          ? matrix.find((m) => m.provider_ref === target.provider)
          : undefined,
    [matrix, target.model, target.provider],
  );

  const hasCacheData =
    validIndices.length > 0 && metric === 'cache'
      ? true
      : (kline?.has_cache_data ??
        Boolean(
          candles.some((c) => isCandleValidForMetric(c, 'cache')) ||
            (matchedModelRow && (matchedModelRow.has_cache_data ?? matchedModelRow.cache_hit_ratio > 0)),
        ));

  const currentVal = latestValid
    ? latestValid.close
    : metric === 'failure'
      ? (issue?.failure_ratio ?? familyRow?.failure_ratio_5m ?? (matchedModelRow ? 1 - matchedModelRow.success_ratio : matchedProviderRow ? 1 - matchedProviderRow.success_ratio : 0))
      : metric === 'latency'
        ? (issue?.p95_latency_ms || issue?.p95_ttft_ms || familyRow?.p95_ttft_ms || matchedModelRow?.p95_latency_ms || matchedProviderRow?.p95_latency_ms || 0)
        : metric === 'rpm'
          ? (familyRow?.rpm_5m ?? matchedModelRow?.rpm ?? matchedProviderRow?.rpm ?? 0)
          : (matchedModelRow?.cache_hit_ratio ?? 0);

  const totalReqs = candles.reduce((s, c) => s + c.requests, 0);
  const totalFailed = candles.reduce((s, c) => s + c.failed, 0);
  const totalRescued = candles.reduce((s, c) => s + c.rescued, 0);
  const peakUsers = candles.reduce(
    (m, c) => Math.max(m, c.affected_users),
    issue?.affected_users ?? familyRow?.affected_users_5m ?? target.recentShock?.affected_users ?? matchedProviderRow?.affected_users ?? 0,
  );
  const totalSupCredits = candles.reduce((s, c) => s + parseCredits(c.supplier_credits), 0);
  const totalWasteCredits = candles.reduce((s, c) => s + parseCredits(c.wasted_fail_credits), 0);

  // Window-aggregated error breakdown chips across all candles in active range
  const windowErrorChips = useMemo(() => {
    let auth = 0;
    let limited = 0;
    let up5xx = 0;
    let interrupted = 0;
    let empty = 0;
    for (const c of candles) {
      auth += c.auth_failed || 0;
      limited += c.upstream_limited || 0;
      up5xx += c.upstream_5xx || 0;
      interrupted += c.interrupted || 0;
      empty += c.empty_output || 0;
    }
    return [
      auth > 0 ? { label: `401/403 鉴权 ×${auth.toLocaleString()}`, cls: 'crit' } : null,
      limited > 0 ? { label: `429 上游限流 ×${limited.toLocaleString()}`, cls: 'warn' } : null,
      up5xx > 0 ? { label: `5xx 上游错误 ×${up5xx.toLocaleString()}`, cls: 'crit' } : null,
      interrupted > 0 ? { label: `中途中断 ×${interrupted.toLocaleString()}`, cls: 'warn' } : null,
      empty > 0 ? { label: `空输出 ×${empty.toLocaleString()}`, cls: 'warn' } : null,
    ].filter((x): x is { label: string; cls: string } => x !== null);
  }, [candles]);

  // Same-model peer providers for issue/model views
  const peerProviders: PeerProviderSummary[] = useMemo(() => {
    if (issue?.peer_providers && issue.peer_providers.length > 0) {
      return issue.peer_providers;
    }
    const modelRef = issue?.model_ref || target.model;
    if (!modelRef) return [];
    const curProv = issue?.provider_ref || target.provider || '';
    return matrix
      .filter((r) => r.model_ref === modelRef)
      .map((r) => ({
        provider_ref: r.provider_ref,
        provider_name: r.provider_name,
        eligible: r.eligible,
        failed: r.failed,
        failure_ratio: r.failure_ratio,
        rescued_ratio: r.rescued_ratio,
        is_current: Boolean(curProv && r.provider_ref === curProv),
      }))
      .sort((a, b) => Number(b.is_current) - Number(a.is_current) || b.failure_ratio - a.failure_ratio || b.eligible - a.eligible);
  }, [issue, target.model, target.provider, matrix]);

  // Models served by this provider (for provider-only trend view)
  const providerModels = useMemo(() => {
    if (target.kind !== 'provider' || !target.provider) return [];
    return matrix
      .filter((r) => r.provider_ref === target.provider)
      .slice()
      .sort((a, b) => b.failure_ratio - a.failure_ratio || b.failed - a.failed || b.eligible - a.eligible);
  }, [target.kind, target.provider, matrix]);

  // Models belonging to this model family (for family trend or family phenomenon view)
  const familyModels = useMemo(() => {
    if (!effectiveFamily) return [];
    const listed = new Set((familyRow?.models ?? []).map((m) => m.toLowerCase()));
    const famLower = effectiveFamily.toLowerCase();
    const matched = modelGrid.filter((m) => {
      const ref = m.model_ref.toLowerCase();
      if (listed.size > 0) return listed.has(ref);
      return ref.includes(famLower);
    });
    return matched
      .slice()
      .sort((a, b) => {
        if (metric === 'latency') {
          return (b.p95_ttft_ms || b.p95_latency_ms || 0) - (a.p95_ttft_ms || a.p95_latency_ms || 0);
        }
        if (metric === 'cache') {
          return a.cache_hit_ratio - b.cache_hit_ratio;
        }
        if (metric === 'rpm') {
          return (b.rpm ?? b.eligible / 5) - (a.rpm ?? a.eligible / 5);
        }
        if (a.success_ratio !== b.success_ratio) return a.success_ratio - b.success_ratio;
        return b.failed - a.failed;
      })
      .slice(0, 8);
  }, [effectiveFamily, familyRow?.models, modelGrid, metric]);

  // Platform top models sorted by active metric (for platform trend view)
  const sortedPlatformModels = useMemo(() => {
    if (target.kind !== 'platform') return [];
    return modelGrid
      .slice()
      .sort((a, b) => {
        if (metric === 'latency') {
          const la = a.p95_ttft_ms || a.p95_latency_ms || 0;
          const lb = b.p95_ttft_ms || b.p95_latency_ms || 0;
          return lb - la;
        }
        if (metric === 'cache') {
          const ha = a.has_cache_data ?? a.cache_hit_ratio > 0 ? 1 : 0;
          const hb = b.has_cache_data ?? b.cache_hit_ratio > 0 ? 1 : 0;
          if (hb !== ha) return hb - ha;
          return a.cache_hit_ratio - b.cache_hit_ratio;
        }
        if (metric === 'rpm') {
          return (b.rpm ?? b.eligible / 5) - (a.rpm ?? a.eligible / 5);
        }
        if (a.success_ratio !== b.success_ratio) return a.success_ratio - b.success_ratio;
        return b.failed - a.failed;
      })
      .slice(0, 6);
  }, [target.kind, modelGrid, metric]);

  const affectedKeys = issue?.affected_keys ?? [];
  const evidence = issue?.evidence ?? [];
  const explanation = issue ? explanations[issue.id] : undefined;
  const isExplaining = Boolean(issue && explainingId === issue.id);

  const keyState = keyStateInfo(
    issue?.active_key_state || matchedProviderRow?.active_key_state || matchedMatrixRow?.active_key_state,
  );
  const rawBalance =
    issue?.balance_display || matchedProviderRow?.balance_display || matchedMatrixRow?.balance_display || '';
  const balanceText = formatBalanceDisplay(rawBalance) || '全站汇总';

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
    const shockDraft = target.recentShock?.public_draft?.trim();
    const text = buildGroupNotice(
      issue,
      latest,
      metric,
      target.title,
      explanation?.public_notice_hint || shockDraft,
    );
    const ok = await copyToClipboard(text);
    onNotify(ok ? '已复制脱敏群通告到剪贴板' : '复制失败，请手动选中复制');
  };

  const handleRangeChange = (next: KlineRange) => {
    setRange(next);
    onSelectSlice(null, null, metric, next);
  };

  const handleMetricChange = (next: KlineMetric) => {
    setMetric(next);
    onSelectSlice(null, null, next, range);
  };

  // Anchor floating HUD in the UPPER chart canvas, auto-flipping left/right of the crosshair
  const handleHoverBucket = (idx: number, cxRatio: number) => {
    setHoverIdx(idx);
    const rect = stageRef.current?.getBoundingClientRect();
    if (!rect) return;
    const hudW = 232;
    const padX = 14;
    const cursorX = padX + cxRatio * Math.max(0, rect.width - padX * 2);
    const left =
      cxRatio < 0.56
        ? Math.min(rect.width - hudW - padX, Math.max(padX, cursorX + 14))
        : Math.max(padX, cursorX - hudW - 14);
    setHudLeft(left);
  };

  const hoveredCandle = hoverIdx !== null && candles[hoverIdx] ? candles[hoverIdx] : null;
  const hoveredValid = hoveredCandle ? isCandleValidForMetric(hoveredCandle, metric) : false;
  const prev = issue ? prevalenceInfo(issue.prevalence_level) : null;
  const issueUserImpact = issue ? formatIssueUserImpact(issue) : null;
  const specialBadges = issue ? issueSpecialBadges(issue) : [];
  const famStatus = familyRow ? familyStatusInfo(familyRow.status) : null;

  const metricLabel = METRICS.find((m) => m.id === metric)?.label ?? '趋势';
  const metricTone =
    metric === 'cache'
      ? 'jade'
      : metric === 'latency'
        ? 'amber'
        : metric === 'rpm'
          ? 'cobalt'
          : 'vermilion';

  // Scoped session sample window (clamped strictly <= 7d to match pulse_read.sample_sessions_v1 guard)
  const sessionWindow = useMemo(() => {
    const maxSpanMs = 7 * 24 * 60 * 60_000 - 60_000;
    const toMs = kline?.to ? new Date(kline.to).getTime() : Date.now();
    const validToMs = Number.isFinite(toMs) ? toMs : Date.now();
    let fromMs = kline?.from ? new Date(kline.from).getTime() : validToMs - RANGE_WINDOW_MS[range];
    if (!Number.isFinite(fromMs) || fromMs >= validToMs) {
      fromMs = validToMs - RANGE_WINDOW_MS[range];
    }
    const clamped = validToMs - fromMs > maxSpanMs;
    if (clamped) {
      fromMs = validToMs - maxSpanMs;
    }
    return {
      from: new Date(fromMs).toISOString(),
      to: new Date(validToMs).toISOString(),
      clamped,
    };
  }, [kline?.from, kline?.to, range]);

  return (
    <div className="trend-page">
      {/* Top Back + Issue Quick Switcher */}
      <div className="trend-nav-bar">
        <button type="button" className="btn" onClick={onBack}>
          <ArrowLeft size={14} /> 返回大盘
        </button>

        {activeIssues.length > 0 && (
          <div className="issue-switcher" aria-label="快捷切换活跃问题">
            {activeIssues.slice(0, 6).map((it, idx) => {
              const p = prevalenceInfo(it.prevalence_level);
              const dotCls =
                p.cls !== 'neutral'
                  ? p.cls
                  : it.cause === 'gateway_pool_exhausted' || it.cause === 'family_supply_outage'
                    ? 'crit'
                    : it.is_precursor || it.cause === 'family_supply_precursor' || it.entity_kind === 'family'
                      ? 'warn'
                      : p.cls;
              const isActive = issue?.id === it.id;
              return (
                <button
                  key={it.id}
                  type="button"
                  className={`issue-pill ${isActive ? 'active' : ''}`}
                  onClick={() => onSwitchIssue(it)}
                >
                  <span className={`issue-dot dot-${dotCls}`} />
                  <span>#{idx + 1} {displayIssueTitle(it)}</span>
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
            {issue && prev ? (
              <>
                {issue.lifecycle === 'resolved' ? (
                  <span className="badge badge-ok">已恢复</span>
                ) : (
                  <span className={`badge badge-${prev.cls}`}>{prev.label}</span>
                )}
                {specialBadges.map((b) => (
                  <span key={b.label} className={`badge badge-${b.cls}`}>
                    {b.label}
                  </span>
                ))}
                <span className="badge badge-neutral">{impactDomainLabel(issue.impact_domain)}</span>
                {!specialBadges.some((b) => b.label === causeLabel(issue.cause)) && (
                  <span className="badge badge-neutral">{causeLabel(issue.cause)}</span>
                )}
                {issue.resolution_kind === 'quiet_retired' && (
                  <span className="badge badge-neutral">静默退潮</span>
                )}
                <span className="mono text-muted" style={{ fontSize: 12 }}>
                  {formatDurationSec(issue.duration_seconds)}
                </span>
              </>
            ) : target.kind === 'family' ? (
              <>
                <span className="badge badge-cobalt">模型家族趋势</span>
                {famStatus && (
                  <span className={`badge badge-${famStatus.badgeCls}`}>{famStatus.label}</span>
                )}
                {familyRow && familyRow.active_providers > 0 && (
                  <span className="badge badge-neutral mono">
                    {familyRow.healthy_providers}/{familyRow.active_providers} 通道可用
                  </span>
                )}
                {target.recentShock && (
                  <span
                    className={`badge ${target.recentShock.severity === 'critical' ? 'badge-crit' : 'badge-warn'}`}
                  >
                    近 30m 震荡复盘
                  </span>
                )}
              </>
            ) : target.kind === 'model' ? (
              <span className="badge badge-cobalt">模型全渠道趋势</span>
            ) : target.kind === 'provider' ? (
              <span className="badge badge-cobalt">上游渠道趋势</span>
            ) : (
              <span className="badge badge-cobalt">全站聚合趋势</span>
            )}
          </div>
          <h1 className="trend-hero-title">{target.title}</h1>
          <div className="trend-hero-sub">{target.subtitle}</div>
        </div>

        {/* 4-Card Operational Summary Strip */}
        <div className="trend-summary-grid">
          <div className="summary-tile">
            <div className="summary-label">当前值 vs 基线</div>
            <div className="summary-val mono">
              {metric === 'cache' && !hasCacheData ? '待开启 V2 采集' : formatMetricValue(currentVal, metric)}
            </div>
            <div className="summary-sub mono">
              基线参考 {metric === 'cache' && !hasCacheData ? '—' : formatMetricValue(baselineVal, metric)}
            </div>
          </div>

          <div className="summary-tile" title={issueUserImpact?.tooltip}>
            <div className="summary-label">
              {issueUserImpact?.isRescuedZero ? '用户影响与容灾兜底' : '波及人数与异常请求'}
            </div>
            <div className="summary-val mono">
              {issueUserImpact ? (
                <span
                  className={
                    issueUserImpact.isRescuedZero
                      ? 'text-ok'
                      : issueUserImpact.isCrit
                        ? 'text-crit'
                        : ''
                  }
                >
                  {issueUserImpact.primary}
                </span>
              ) : (
                <span className={peakUsers >= 5 ? 'text-crit' : ''}>{peakUsers} 人</span>
              )}
              <span className="text-muted"> · </span>
              <span>{totalFailed.toLocaleString()} 次</span>
            </div>
            <div className="summary-sub mono">
              {issueUserImpact?.detail ? `${issueUserImpact.detail} · ` : ''}
              窗口总请求 {totalReqs.toLocaleString()} 次
              {latest && (latest.rpm ?? 0) > 0 ? ` · 当前 ${formatRPM(latest.rpm)}` : ''}
            </div>
          </div>

          <div className="summary-tile">
            <div className="summary-label">
              {effectiveFamily && familyRow ? 'P95 首字与基线倍增' : 'P95 时延与缓存命中'}
            </div>
            <div className="summary-val mono">
              {formatLatencyMs(
                latest?.p95_ms ||
                  issue?.p95_latency_ms ||
                  issue?.p95_ttft_ms ||
                  familyRow?.p95_ttft_ms ||
                  matchedModelRow?.p95_latency_ms ||
                  matchedProviderRow?.p95_latency_ms ||
                  0,
              )}
            </div>
            <div className="summary-sub mono">
              {effectiveFamily && familyRow ? (
                <>
                  基线 {formatLatencyMs(familyRow.baseline_p95_ttft_ms)}
                  {familyRow.ttft_slope_ratio > 0 ? ` · ${familyRow.ttft_slope_ratio.toFixed(1)}×` : ''}
                </>
              ) : (
                <>
                  缓存{' '}
                  {hasCacheData
                    ? formatPct(
                        (latestValid && metric === 'cache' ? latestValid.close : latest?.has_cache_data ? latest.cache_hit_ratio : matchedModelRow?.cache_hit_ratio) ?? 0,
                        1,
                      )
                    : '待开启 V2'}
                </>
              )}
            </div>
          </div>

          <div className="summary-tile">
            <div className="summary-label">
              {effectiveFamily && familyRow ? '通道弹性与快信号' : '上游成本与密钥状态'}
            </div>
            {effectiveFamily && familyRow ? (
              <>
                <div className="summary-val mono">
                  <span
                    className={
                      familyRow.healthy_providers === 0 && familyRow.active_providers > 0
                        ? 'text-crit'
                        : familyRow.degraded_providers > 0
                          ? 'text-warn'
                          : 'text-ok'
                    }
                  >
                    {familyRow.healthy_providers}/{familyRow.active_providers} 通道
                  </span>
                </div>
                <div className="summary-sub mono">
                  20002 ×{familyRow.exhausted_5m} · 3m 冷却 ×{familyRow.cooldown_transitions_3m}
                </div>
              </>
            ) : (
              <>
                <div className="summary-val mono">
                  {totalSupCredits > 0
                    ? `${totalSupCredits.toFixed(2)} Cr`
                    : `${formatCredits(issue?.supplier_credits || matchedProviderRow?.supplier_credits)} Cr`}
                </div>
                <div className="summary-sub">
                  {issue || matchedProviderRow || matchedMatrixRow ? (
                    <>
                      <span className={`key-inline-${keyState.cls}`}>{keyState.label}</span> · {balanceText}
                    </>
                  ) : (
                    `无效损耗 ${totalWasteCredits.toFixed(2)} Cr`
                  )}
                </div>
              </>
            )}
          </div>
        </div>
      </section>

      {/* Compact 2-Column Investigation Workspace */}
      <div className="trend-workspace">
        {/* LEFT COLUMN (~60%): Compact Trend Chart + Session ID Sample Inspector */}
        <div className="trend-left-col">
          <section className={`panel chart-panel chart-compact chart-metric-${metric}`}>
            <div className="chart-toolbar chart-toolbar-compact">
              <div className="seg-group seg-compact" role="group" aria-label="时间跨度">
                {RANGES.map((r) => (
                  <button
                    key={r}
                    type="button"
                    className={`seg-btn ${range === r ? 'active' : ''}`}
                    onClick={() => handleRangeChange(r)}
                  >
                    {r}
                  </button>
                ))}
              </div>

              <div className="seg-group seg-compact" role="group" aria-label="观察指标">
                {METRICS.map((m) => (
                  <button
                    key={m.id}
                    type="button"
                    className={`seg-btn ${metric === m.id ? 'active' : ''}`}
                    onClick={() => handleMetricChange(m.id)}
                  >
                    {m.label}
                  </button>
                ))}
              </div>
            </div>

            {/* Combined Compact Inline Summary Stats + Legend Strip */}
            <div className="chart-stats-strip chart-stats-compact">
              {!loading && !error && candles.length > 0 && !(metric === 'cache' && !hasCacheData) && (
                <div className="chart-stats-pills">
                  <div className="chart-stat-pill">
                    <span className="chart-stat-k">均值</span>
                    <span className="chart-stat-v mono">
                      {windowStats.avg !== null ? formatMetricValue(windowStats.avg, metric) : '—'}
                    </span>
                  </div>
                  <div className="chart-stat-pill">
                    <span className="chart-stat-k">峰值</span>
                    <span className={`chart-stat-v mono tone-text-${metricTone}`}>
                      {windowStats.max !== null ? formatMetricValue(windowStats.max, metric) : '—'}
                    </span>
                  </div>
                  <div className="chart-stat-pill">
                    <span className="chart-stat-k">最低</span>
                    <span className="chart-stat-v mono">
                      {windowStats.min !== null ? formatMetricValue(windowStats.min, metric) : '—'}
                    </span>
                  </div>
                  <div className={`chart-stat-pill ${windowStats.anomalyCount > 0 ? 'is-alert' : ''}`}>
                    <span className="chart-stat-k">异常</span>
                    <span className={`chart-stat-v mono ${windowStats.anomalyCount > 0 ? 'text-warn' : ''}`}>
                      {windowStats.anomalyCount} 段
                    </span>
                  </div>
                </div>
              )}

              <div className="chart-legend chart-legend-compact">
                <span>
                  <i className={`legend-dot-pill tone-${metricTone}`} />
                  {metricLabel}
                </span>
                <span>
                  <i className={`legend-swatch sw-band-${metricTone}`} />
                  波动带
                </span>
                <span>
                  <i className="legend-line line-base" />
                  基线
                </span>
                {missingCacheCount > 0 && (
                  <span title={`前 ${missingCacheCount} 个 V1 历史桶未采集缓存字段，已自动跳过`}>
                    <i className="legend-hollow-dot" />
                    V1 跳过 ({missingCacheCount})
                  </span>
                )}
                <span>
                  <i className="legend-swatch sw-fail" />
                  失败量
                </span>
              </div>
            </div>

            <div
              className="chart-stage chart-stage-compact"
              ref={stageRef}
              onMouseLeave={() => setHoverIdx(null)}
            >
              {loading ? (
                <div className="chart-state-box chart-state-compact">
                  <RefreshCw size={16} className="spin-icon" />
                  <span>正在加载 {range} 时间轴数据…</span>
                </div>
              ) : error ? (
                <div className="chart-state-box chart-state-compact text-crit">
                  <span>趋势数据加载失败：{error}</span>
                </div>
              ) : metric === 'cache' && !hasCacheData ? (
                <div className="chart-state-box chart-state-compact">
                  <strong>当前窗口暂无缓存命中率数据</strong>
                  <span className="text-muted">该数据源当前运行于 V1 遥测采集，启用 traffic_v2 后将自动绘制 Prompt 缓存命中率趋势与区间波动。</span>
                </div>
              ) : candles.length === 0 ? (
                <div className="chart-state-box chart-state-compact">
                  <strong>该时间跨度（{range}）内暂无采样数据点</strong>
                  <span className="text-muted">请切换更宽时间跨度（如 24h 或 7d），或等待下一轮采集写入。</span>
                </div>
              ) : (
                <>
                  <EditorialTrendSvg
                    candles={candles}
                    metric={metric}
                    range={range}
                    baselineVal={baselineVal}
                    peakIdx={peakIdx}
                    troughIdx={troughIdx}
                    hoverIdx={hoverIdx}
                    selectedIdx={selectedSliceIdx}
                    onHover={handleHoverBucket}
                    onSelect={(idx) => onSelectSlice(idx, kline, metric, range)}
                  />

                  {/* Non-overlapping Upper-Canvas Floating HUD */}
                  {hoveredCandle && (
                    <div
                      className="trend-hud trend-hud-compact"
                      style={{ left: hudLeft, top: 10 }}
                    >
                      <div className="hud-head">
                        <span className="hud-head-left">
                          <i className={`hud-dot tone-${hoveredValid ? metricTone : 'muted'}`} />
                          <span className="mono">
                            {formatBucketWindow(hoveredCandle.ts, kline?.interval_seconds ?? 300, range)}
                          </span>
                        </span>
                        <span className="hud-reqs mono">
                          {hoveredCandle.requests.toLocaleString()} 次
                          {metric !== 'rpm' && (hoveredCandle.rpm ?? 0) > 0 ? ` · ${formatRPM(hoveredCandle.rpm)}` : ''}
                        </span>
                      </div>

                      <div className="hud-rows">
                        {!hoveredValid && metric === 'cache' ? (
                          <div className="hud-gap-note">
                            无 V2 缓存采集（V1 历史桶），不计入缓存曲线与基线
                          </div>
                        ) : (
                          <>
                            <div>
                              <span className="hud-k">{metricLabel}</span>
                              <span className={`hud-v mono tone-text-${metricTone}`}>
                                {formatMetricValue(hoveredCandle.close, metric)}
                              </span>
                            </div>
                            <div>
                              <span className="hud-k">区间波动</span>
                              <span className="hud-v mono">
                                {Math.abs(hoveredCandle.high - hoveredCandle.low) < 1e-6
                                  ? '平稳无波动'
                                  : `${formatMetricValue(hoveredCandle.low, metric)} ~ ${formatMetricValue(hoveredCandle.high, metric)}`}
                              </span>
                            </div>
                          </>
                        )}
                        <div>
                          <span className="hud-k">失败 / 总请求</span>
                          <span className={`hud-v mono ${hoveredCandle.failed > 0 ? 'text-crit' : ''}`}>
                            {hoveredCandle.failed} / {hoveredCandle.requests}
                          </span>
                        </div>
                        <div>
                          <span className="hud-k">波及人数{hoveredCandle.rescued > 0 ? ' · 容灾' : ''}</span>
                          <span className="hud-v mono">
                            {hoveredCandle.affected_users} 人
                            {hoveredCandle.rescued > 0 ? ` · 兜底 ${hoveredCandle.rescued}` : ''}
                          </span>
                        </div>
                      </div>
                      <div className="hud-cta">点击此时间点展开时段诊断与精确 Session ID ›</div>
                    </div>
                  )}
                </>
              )}
            </div>

            <div className="chart-footer-bar chart-footer-compact">
              <span className="click-cue">
                点击任意时间点或柱体，展开该时段详细诊断与精确 Session ID
              </span>
              {latest && kline && (
                <button
                  type="button"
                  className="btn btn-sm btn-primary"
                  onClick={() => onSelectSlice(candles.length - 1, kline, metric, range)}
                >
                  查看最新时段诊断 <ChevronRight size={13} />
                </button>
              )}
            </div>
          </section>

          {/* Directly Underneath Compact Chart: Level-2 Session ID & Request ID Sample Inspector */}
          <SessionSamplesPanel
            model={target.model ?? ''}
            provider={target.provider ?? ''}
            from={sessionWindow.from}
            to={sessionWindow.to}
            limit={15}
            variant="panel"
            compact
            windowLabel={sessionWindow.clamped ? '近 7 天最新样本' : `窗口 ${range}`}
            showDate={range === '7d' || range === '14d' || range === '30d'}
            waitingForWindow={settledKey !== klineRequestKey}
            refreshKey={settledKey}
            onNotify={onNotify}
          />
        </div>

        {/* RIGHT COLUMN (~40%): 2 Compact Companion Diagnostic Views */}
        <div className="trend-right-col">
          {/* Companion Card 1: Peer Providers & Affected Keys (or Top Impacted Models on platform trend) */}
          <section className="panel trend-side-card">
            <div className="companion-head">
              <div className="companion-head-title">
                <h2 className="panel-title">
                  {effectiveFamily
                    ? `${formatFamilyDisplay(effectiveFamily)} · 模型分布`
                    : target.kind === 'platform'
                      ? 'Top 影响模型分布'
                      : target.kind === 'provider'
                        ? '渠道模型分布与密钥'
                        : '渠道与密钥对照'}
                </h2>
                <span className="panel-sub">
                  {effectiveFamily
                    ? `按${metricLabel}排序 · 点击下钻单模型`
                    : target.kind === 'platform'
                      ? `按${metricLabel}排序 · 点击下钻`
                      : target.kind === 'provider'
                        ? '点击模型查看全渠道对照'
                        : '点击同模型渠道切换'}
                </span>
              </div>
              {effectiveFamily && famStatus ? (
                <span className={`badge badge-${famStatus.badgeCls}`}>{famStatus.label}</span>
              ) : (
                target.kind !== 'platform' &&
                (issue || matchedProviderRow || matchedMatrixRow) && (
                  <span className={`badge badge-${keyState.cls}`}>{keyState.label}</span>
                )
              )}
            </div>

            <div className="trend-side-body">
              {effectiveFamily ? (
                <>
                  {familyRow && familyRow.precursor_reasons && familyRow.precursor_reasons.length > 0 && (
                    <div className="side-sub-sec">
                      <div className="side-sub-title">
                        <span>实时先兆与弹性信号</span>
                        <span className="mono text-muted">
                          弹性 {formatPct(familyRow.elasticity_ratio, 0)}
                        </span>
                      </div>
                      <div className="sig-row">
                        {familyRow.precursor_reasons.map((reason) => (
                          <span
                            key={reason}
                            className={`sig-chip ${familyRow.status === 'outage' ? 'crit' : 'warn'}`}
                          >
                            {reason}
                          </span>
                        ))}
                      </div>
                    </div>
                  )}

                  {familyModels.length > 0 ? (
                    <div className="side-pivot-list">
                      {(() => {
                        const maxFamRPM = Math.max(
                          1,
                          ...familyModels.map((item) => item.rpm ?? item.eligible / 5),
                        );
                        return familyModels.map((m) => {
                          const val =
                            metric === 'latency'
                              ? (m.p95_ttft_ms || m.p95_latency_ms || 0)
                              : metric === 'cache'
                                ? m.cache_hit_ratio
                                : metric === 'rpm'
                                  ? (m.rpm ?? m.eligible / 5)
                                  : 1 - m.success_ratio;
                          const barPct =
                            metric === 'latency'
                              ? Math.min(100, Math.max(4, Math.round((val / 10000) * 100)))
                              : metric === 'rpm'
                                ? Math.min(100, Math.max(4, Math.round((val / maxFamRPM) * 100)))
                                : Math.min(100, Math.max(3, Math.round(val * 100)));
                          const barCls =
                            metric === 'rpm'
                              ? 'cobalt'
                              : metric === 'cache'
                                ? val < 0.55
                                  ? 'crit'
                                  : val < 0.72
                                    ? 'warn'
                                    : 'ok'
                                : metric === 'latency'
                                  ? val >= 5000
                                    ? 'crit'
                                    : val >= 2500
                                      ? 'warn'
                                      : 'ok'
                                  : val >= 0.1
                                    ? 'crit'
                                    : val >= 0.03
                                      ? 'warn'
                                      : 'ok';
                          const metricText =
                            metric === 'latency'
                              ? formatLatencyMs(val)
                              : metric === 'rpm'
                                ? formatRPM(val)
                                : metric === 'cache'
                                  ? (m.has_cache_data ?? m.cache_hit_ratio > 0)
                                    ? formatPct(val, 1)
                                    : '无 V2'
                                  : `${formatPct(val, 1)} 失败`;

                          return (
                            <button
                              key={m.model_ref}
                              type="button"
                              className="side-pivot-row"
                              onClick={() => onPivotModel(m, metric)}
                              title={`点击查看 ${m.model_ref} 趋势`}
                            >
                              <div className="side-pivot-top">
                                <span className="side-pivot-name mono">{m.model_ref}</span>
                                <span className={`mono side-pivot-val text-${barCls}`}>
                                  {metricText}
                                  <ChevronRight size={12} className="side-pivot-arrow" />
                                </span>
                              </div>
                              <div className="peer-bar-track">
                                <div className={`peer-bar-fill ${barCls}`} style={{ width: `${barPct}%` }} />
                              </div>
                              <div className="side-pivot-meta mono">
                                <span>
                                  近 5m {m.eligible.toLocaleString()} 次 · {formatRPM(m.rpm ?? m.eligible / 5)} · 失败 {m.failed}
                                </span>
                                <span>
                                  {m.active_issue_count > 0
                                    ? `${m.active_issue_count} 活跃异常`
                                    : `波及 ${m.affected_users} 人`}
                                </span>
                              </div>
                            </button>
                          );
                        });
                      })()}
                    </div>
                  ) : familyRow && familyRow.models && familyRow.models.length > 0 ? (
                    <div className="family-model-chips">
                      {familyRow.models.map((modelName) => (
                        <button
                          key={modelName}
                          type="button"
                          className="btn btn-sm mono"
                          onClick={() => onPivotModelByRef(modelName, metric)}
                        >
                          {modelName} <ChevronRight size={11} />
                        </button>
                      ))}
                    </div>
                  ) : (
                    <div className="insight-list-empty">当前近 5 分钟暂无该家族下属模型活跃明细</div>
                  )}
                </>
              ) : target.kind === 'platform' ? (
                sortedPlatformModels.length === 0 ? (
                  <div className="insight-list-empty">当前暂无活跃模型统计</div>
                ) : (
                  <div className="side-pivot-list">
                    {(() => {
                      const maxPlatRPM = Math.max(
                        1,
                        ...sortedPlatformModels.map((item) => item.rpm ?? item.eligible / 5),
                      );
                      return sortedPlatformModels.map((m) => {
                        const val =
                          metric === 'latency'
                            ? (m.p95_ttft_ms || m.p95_latency_ms || 0)
                            : metric === 'cache'
                              ? m.cache_hit_ratio
                              : metric === 'rpm'
                                ? (m.rpm ?? m.eligible / 5)
                                : 1 - m.success_ratio;
                        const barPct =
                          metric === 'latency'
                            ? Math.min(100, Math.max(4, Math.round((val / 10000) * 100)))
                            : metric === 'rpm'
                              ? Math.min(100, Math.max(4, Math.round((val / maxPlatRPM) * 100)))
                              : metric === 'cache'
                                ? Math.min(100, Math.max(4, Math.round(val * 100)))
                                : Math.min(100, Math.max(3, Math.round(val * 100)));
                        const barCls =
                          metric === 'rpm'
                            ? 'cobalt'
                            : metric === 'cache'
                              ? val < 0.55
                                ? 'crit'
                                : val < 0.72
                                  ? 'warn'
                                  : 'ok'
                              : metric === 'latency'
                                ? val >= 5000
                                  ? 'crit'
                                  : val >= 2500
                                    ? 'warn'
                                    : 'ok'
                                : val >= 0.1
                                  ? 'crit'
                                  : val >= 0.03
                                    ? 'warn'
                                    : 'ok';
                        const metricText =
                          metric === 'latency'
                            ? formatLatencyMs(val)
                            : metric === 'rpm'
                              ? formatRPM(val)
                              : metric === 'cache'
                                ? (m.has_cache_data ?? m.cache_hit_ratio > 0)
                                  ? formatPct(val, 1)
                                  : '无 V2'
                                : `${formatPct(val, 1)} 失败`;

                        return (
                          <button
                            key={m.model_ref}
                            type="button"
                            className="side-pivot-row"
                            onClick={() => onPivotModel(m, metric)}
                            title={`点击查看 ${m.model_ref} 趋势`}
                          >
                            <div className="side-pivot-top">
                              <span className="side-pivot-name mono">{m.model_ref}</span>
                              <span className={`mono side-pivot-val text-${barCls}`}>
                                {metricText}
                                <ChevronRight size={12} className="side-pivot-arrow" />
                              </span>
                            </div>
                            <div className="peer-bar-track">
                              <div className={`peer-bar-fill ${barCls}`} style={{ width: `${barPct}%` }} />
                            </div>
                            <div className="side-pivot-meta mono">
                              <span>
                                近 5m {m.eligible.toLocaleString()} 次 · {formatRPM(m.rpm ?? m.eligible / 5)} · 失败 {m.failed}
                              </span>
                              <span>{m.active_issue_count > 0 ? `${m.active_issue_count} 活跃异常` : `波及 ${m.affected_users} 人`}</span>
                            </div>
                          </button>
                        );
                      });
                    })()}
                  </div>
                )
              ) : target.kind === 'provider' ? (
                <>
                  <div className="side-key-banner mono">
                    <span>
                      密钥状态：<strong className={`key-inline-${keyState.cls}`}>{keyState.label}</strong>
                    </span>
                    <span className="text-muted">余额：{balanceText}</span>
                  </div>
                  {providerModels.length === 0 ? (
                    <div className="insight-list-empty">近 5 分钟该渠道暂无分模型流量明细</div>
                  ) : (
                    <div className="side-pivot-list">
                      {providerModels.slice(0, 6).map((r) => {
                        const cls = r.failure_ratio >= 0.35 ? 'crit' : r.failure_ratio >= 0.1 ? 'warn' : 'ok';
                        const w = Math.max(3, Math.min(100, Math.round(r.failure_ratio * 100)));
                        return (
                          <button
                            key={r.model_ref}
                            type="button"
                            className="side-pivot-row"
                            onClick={() => onPivotModelByRef(r.model_ref, metric)}
                            title={`点击查看 ${r.model_ref} 全渠道趋势`}
                          >
                            <div className="side-pivot-top">
                              <span className="side-pivot-name mono">{r.model_ref}</span>
                              <span className={`mono side-pivot-val text-${cls}`}>
                                {formatPct(r.failure_ratio, 1)} · {r.failed}/{r.eligible}
                                <ChevronRight size={12} className="side-pivot-arrow" />
                              </span>
                            </div>
                            <div className="peer-bar-track">
                              <div className={`peer-bar-fill ${cls}`} style={{ width: `${w}%` }} />
                            </div>
                          </button>
                        );
                      })}
                    </div>
                  )}
                </>
              ) : (
                <>
                  {/* Peer Providers horizontal comparison bars (clickable to pivot) */}
                  {peerProviders.length > 0 && (
                    <div className="side-sub-sec">
                      <div className="side-sub-title">
                        <span>同模型渠道对照（{issue?.model_ref || target.model}）</span>
                        <span className="text-muted">区分单渠道 vs 全模型</span>
                      </div>
                      <div className="side-pivot-list">
                        {peerProviders.slice(0, 6).map((p) => {
                          const cls = p.failure_ratio >= 0.35 ? 'crit' : p.failure_ratio >= 0.1 ? 'warn' : 'ok';
                          const statusWord = p.failure_ratio >= 0.35 ? '故障' : p.failure_ratio >= 0.1 ? '波动' : '健康';
                          const w = Math.max(3, Math.min(100, Math.round(p.failure_ratio * 100)));
                          return (
                            <button
                              key={p.provider_ref}
                              type="button"
                              className={`side-pivot-row ${p.is_current ? 'is-current' : ''}`}
                              onClick={() => onPivotProvider(p.provider_ref, p.provider_name, metric)}
                              title={`点击查看 ${p.provider_name} 上游渠道趋势`}
                            >
                              <div className="side-pivot-top">
                                <span className={`side-pivot-name ${p.is_current ? 'peer-name-cur' : ''}`}>
                                  {p.provider_name}
                                  {p.is_current ? '（当前）' : ''}
                                </span>
                                <span className={`mono side-pivot-val text-${cls}`}>
                                  {formatPct(p.failure_ratio, 1)} {statusWord} · {p.failed}/{p.eligible}
                                  <ChevronRight size={12} className="side-pivot-arrow" />
                                </span>
                              </div>
                              <div className="peer-bar-track">
                                <div className={`peer-bar-fill ${cls}`} style={{ width: `${w}%` }} />
                              </div>
                            </button>
                          );
                        })}
                      </div>
                    </div>
                  )}

                  {/* Affected Keys compact table */}
                  {affectedKeys.length > 0 && (
                    <div className="side-sub-sec">
                      <div className="side-sub-title">
                        <span>异常密钥定位</span>
                        <span className="text-muted">近 5m 实时状态</span>
                      </div>
                      <div className="drawer-table-box">
                        <table className="editorial-table compact-table side-key-table">
                          <thead>
                            <tr>
                              <th>密钥</th>
                              <th className="num-col">失败 / 尝试</th>
                              <th>状态与余额</th>
                            </tr>
                          </thead>
                          <tbody>
                            {affectedKeys.slice(0, 5).map((k) => {
                              const st = keyStateInfo(k.key_state);
                              const fCls = k.failure_ratio >= 0.4 ? 'text-crit' : k.failure_ratio >= 0.1 ? 'text-warn' : 'text-ok';
                              const fmtBal = formatBalanceDisplay(k.balance_display);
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
                                    {fmtBal && <div className="cell-sub text-muted">{fmtBal}</div>}
                                  </td>
                                </tr>
                              );
                            })}
                          </tbody>
                        </table>
                      </div>
                    </div>
                  )}

                  {peerProviders.length === 0 && affectedKeys.length === 0 && (
                    <div className="insight-list-empty">当前对象暂无多渠道对照或异常密钥明细</div>
                  )}
                </>
              )}
            </div>
          </section>

          {/* Companion Card 2: Window Anomaly Breakdown, Evidence Chain & Quick Actions */}
          <section className="panel trend-side-card">
            <div className="companion-head">
              <div className="companion-head-title">
                <h2 className="panel-title">窗口异常构成与研判</h2>
                <span className="mono text-muted" style={{ fontSize: 11 }}>
                  {range} 汇总
                </span>
              </div>
              <span className={`badge ${totalFailed > 0 ? 'badge-warn' : 'badge-ok'} mono`}>
                {totalFailed > 0 ? `失败 ${totalFailed.toLocaleString()}` : '运行平稳'}
              </span>
            </div>

            <div className="trend-side-body">
              {/* Aggregated Window Error Chips */}
              <div className="side-sub-sec">
                <div className="side-sub-title">
                  <span>错误构成（{range} 全窗口）</span>
                  <span className="mono text-muted">
                    容灾兜底 {totalRescued.toLocaleString()} · 损耗 {totalWasteCredits.toFixed(2)} Cr
                  </span>
                </div>
                {windowErrorChips.length > 0 ? (
                  <div className="sig-row">
                    {windowErrorChips.map((chip) => (
                      <span key={chip.label} className={`sig-chip ${chip.cls}`}>
                        {chip.label}
                      </span>
                    ))}
                  </div>
                ) : (
                  <div className="side-calm-pill">当前 {range} 窗口未观测到显式错误分布</div>
                )}
              </div>

              {/* Deterministic Scored Evidence Chain */}
              {evidence.length > 0 && (
                <div className="side-sub-sec">
                  <div className="side-sub-title">
                    <span>确定性证据链</span>
                    <span className="mono text-muted">
                      命中 {evidence.filter((e) => e.passed).length}/{evidence.length}
                    </span>
                  </div>
                  <div className="ev-list side-ev-scroll">
                    {evidence.map((ev) => (
                      <div key={ev.code} className={`ev-item ev-item-compact ${ev.passed ? 'passed' : 'missed'}`}>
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

              {/* Inline AI Deep-Dive Output (on-demand) */}
              {explainErr && <div className="alert-error">{explainErr}</div>}

              {isExplaining ? (
                <div className="ai-panel ai-panel-compact">
                  <div className="ai-thinking">
                    <RefreshCw size={14} className="spin-icon" />
                    <span>正在综合同模型对照与错误指纹生成只读研判…</span>
                  </div>
                </div>
              ) : explanation ? (
                <div className="ai-panel ai-panel-compact">
                  <div className="ai-head">
                    <span className="ai-title">
                      <Sparkles size={13} /> AI 深度解读
                    </span>
                    <span className="mono text-muted" style={{ fontSize: 10.5 }}>
                      {explanation.model}
                    </span>
                  </div>
                  <div className="ai-summary-text" style={{ fontSize: 12 }}>{explanation.summary}</div>
                  {explanation.likely_mechanism && (
                    <div className="ai-body-text" style={{ fontSize: 11.5, marginTop: 5 }}>
                      {explanation.likely_mechanism}
                    </div>
                  )}
                </div>
              ) : issue?.llm_explanation ? (
                <div className="ai-panel ai-panel-compact">
                  <div className="ai-head">
                    <span className="ai-title">
                      <Sparkles size={13} /> 最近解读记录
                    </span>
                  </div>
                  <div className="ai-body-text" style={{ fontSize: 11.5, whiteSpace: 'pre-wrap' }}>
                    {issue.llm_explanation}
                  </div>
                </div>
              ) : null}
            </div>

            <div className="trend-side-foot">
              {issue && (
                <button
                  type="button"
                  className="btn btn-sm btn-ai"
                  disabled={isExplaining}
                  onClick={() => void runExplain()}
                >
                  <Sparkles size={13} /> {isExplaining ? '解读中…' : explanation ? '重新解读' : 'AI 深度解读'}
                </button>
              )}
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => void handleCopyNotice()}
              >
                <Copy size={13} /> 复制脱敏群通告
              </button>
            </div>
          </section>
        </div>
      </div>
    </div>
  );
}

interface EditorialTrendSvgProps {
  candles: KlineCandle[];
  metric: KlineMetric;
  range: KlineRange;
  baselineVal: number;
  peakIdx: number;
  troughIdx: number;
  hoverIdx: number | null;
  selectedIdx: number | null;
  onHover: (idx: number, cxRatio: number) => void;
  onSelect: (idx: number) => void;
}

function EditorialTrendSvg({
  candles,
  metric,
  range,
  baselineVal,
  peakIdx,
  troughIdx,
  hoverIdx,
  selectedIdx,
  onHover,
  onSelect,
}: EditorialTrendSvgProps) {
  const W = 820;
  const H = 264;
  const padL = 12;
  const padR = metric === 'rpm' ? 76 : 66;
  const topY = 18;
  const mainH = 158;
  const volGap = 22;
  const volTop = topY + mainH + volGap;
  const volH = 44;
  const plotW = W - padL - padR;

  const validFlags = candles.map((c) => isCandleValidForMetric(c, metric));
  const firstValidIdx = validFlags.findIndex(Boolean);
  const hasPrecedingInvalid = metric === 'cache' && firstValidIdx > 0;

  // Smart Y-axis scaling strictly across VALID buckets + valid baseline
  const rawVals: number[] = [];
  for (let i = 0; i < candles.length; i++) {
    if (!validFlags[i]) continue;
    const c = candles[i];
    if (Number.isFinite(c.close)) rawVals.push(c.close);
    if (Number.isFinite(c.low) && Number.isFinite(c.high) && c.high >= c.low) {
      rawVals.push(c.low, c.high);
    }
  }
  if (Number.isFinite(baselineVal) && (metric !== 'cache' || baselineVal > 0)) {
    rawVals.push(baselineVal);
  }

  const scale = computeNiceScale(
    rawVals,
    metric === 'latency' ? 'latency' : metric === 'rpm' ? 'rpm' : 'ratio',
    4,
  );
  const minY = scale.min;
  const maxY = scale.max;
  const ySpan = Math.max(0.0001, maxY - minY);
  const yOf = (v: number) => {
    const clamped = Math.max(minY, Math.min(maxY, Number.isFinite(v) ? v : minY));
    return topY + mainH - ((clamped - minY) / ySpan) * mainH;
  };

  const count = candles.length;
  const stepX = plotW / Math.max(1, count);
  const xOf = (idx: number) => (count === 1 ? padL + plotW / 2 : padL + idx * stepX + stepX / 2);
  const barW = Math.max(5, Math.min(26, stepX * 0.52));
  const maxReq = Math.max(1, ...candles.map((c) => c.requests));

  // Metric-matched semantic colors
  const lineStroke =
    metric === 'cache'
      ? 'var(--jade)'
      : metric === 'latency'
        ? 'var(--amber)'
        : metric === 'rpm'
          ? 'var(--cobalt)'
          : 'var(--vermilion)';
  const baseStroke = metric === 'rpm' ? 'var(--ink-2)' : 'var(--cobalt)';
  const basePillW = padR - 6;
  const gradId = `trendAreaGrad-${metric}`;
  const hatchId = `v1GapHatch-${metric}`;

  // Split valid buckets into contiguous segments so V1 null gaps NEVER draw false cliffs
  const segments: Array<{
    closePts: Point2D[];
    upperPts: Point2D[];
    lowerPts: Point2D[];
    hasSpread: boolean;
  }> = [];
  let curClose: Point2D[] = [];
  let curUpper: Point2D[] = [];
  let curLower: Point2D[] = [];
  let curSpread = false;

  const flushSeg = () => {
    if (curClose.length > 0) {
      segments.push({
        closePts: curClose,
        upperPts: curUpper,
        lowerPts: curLower,
        hasSpread: curSpread,
      });
      curClose = [];
      curUpper = [];
      curLower = [];
      curSpread = false;
    }
  };

  for (let i = 0; i < count; i++) {
    if (validFlags[i]) {
      const c = candles[i];
      const cx = xOf(i);
      curClose.push({ x: cx, y: yOf(c.close) });
      curUpper.push({ x: cx, y: yOf(Math.max(c.high, c.close)) });
      curLower.push({ x: cx, y: yOf(Math.min(c.low, c.close)) });
      if (Math.abs(c.high - c.low) > 1e-6) curSpread = true;
    } else {
      flushSeg();
    }
  }
  flushSeg();

  // Contiguous invalid V1 spans for subtle background gap strip
  const invalidSpans: Array<{ start: number; end: number }> = [];
  if (metric === 'cache') {
    let spanStart = -1;
    for (let i = 0; i < count; i++) {
      if (!validFlags[i] && spanStart === -1) spanStart = i;
      if (validFlags[i] && spanStart !== -1) {
        invalidSpans.push({ start: spanStart, end: i - 1 });
        spanStart = -1;
      }
    }
    if (spanStart !== -1) invalidSpans.push({ start: spanStart, end: count - 1 });
  }

  const showBaseline =
    Number.isFinite(baselineVal) &&
    (metric !== 'cache' || baselineVal > 0) &&
    baselineVal >= minY &&
    baselineVal <= maxY;
  const baseY = yOf(baselineVal);
  const baseTagY = Math.max(topY + 2, Math.min(topY + mainH - 17, baseY - 9));
  const labelEvery = count > 32 ? 6 : count > 20 ? 4 : count > 12 ? 3 : count > 7 ? 2 : 1;

  // Compute callout positions cleanly without colliding with active hover HUD
  const v2StartX = hasPrecedingInvalid ? xOf(firstValidIdx) : -1;
  const peakText = peakIdx >= 0 ? `峰值 ${formatMetricValue(candles[peakIdx].close, metric)}` : '';
  const peakW = Math.max(66, peakText.length * 6.8 + 14);
  const troughText = troughIdx >= 0 ? `谷值 ${formatMetricValue(candles[troughIdx].close, metric)}` : '';
  const troughW = Math.max(66, troughText.length * 6.8 + 14);

  // Approximate horizontal span of upper-canvas floating HUD in SVG coordinates
  const hudSpan = (() => {
    if (hoverIdx === null || hoverIdx < 0 || hoverIdx >= count) return null;
    const hx = xOf(hoverIdx);
    const hudSvgW = 242;
    const gap = 14;
    if (hx / W < 0.56) {
      const left = Math.min(W - hudSvgW - 10, Math.max(10, hx + gap));
      return { x1: left - 6, x2: left + hudSvgW + 6 };
    }
    const left = Math.max(10, hx - hudSvgW - gap);
    return { x1: left - 6, x2: left + hudSvgW + 6 };
  })();

  const overlapsHud = (boxX: number, boxW: number) =>
    hudSpan !== null && boxX < hudSpan.x2 && boxX + boxW > hudSpan.x1;

  return (
    <svg className="trend-svg" viewBox={`0 0 ${W} ${H}`} role="img" aria-label="事件趋势时间轴">
      <defs>
        <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor={lineStroke} stopOpacity="0.22" />
          <stop offset="62%" stopColor={lineStroke} stopOpacity="0.06" />
          <stop offset="100%" stopColor={lineStroke} stopOpacity="0.0" />
        </linearGradient>
        <pattern id={hatchId} width="8" height="8" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
          <line x1="0" y1="0" x2="0" y2="8" stroke="var(--border-strong)" strokeWidth="1.2" strokeOpacity="0.35" />
        </pattern>
      </defs>

      {/* Subtle hatched V1 gap zones (uncollected cache buckets) */}
      {invalidSpans.map((sp, i) => {
        const x1 = padL + sp.start * stepX;
        const w = (sp.end - sp.start + 1) * stepX;
        return (
          <g key={`gap-${i}`}>
            <rect
              x={x1}
              y={topY}
              width={w}
              height={mainH}
              fill={`url(#${hatchId})`}
              opacity="0.7"
              rx="4"
            />
            {w >= 88 && (
              <text
                x={x1 + w / 2}
                y={topY + mainH - 22}
                textAnchor="middle"
                fill="var(--muted)"
                fontSize="10"
                fontWeight="500"
              >
                无 V2 缓存采集
              </text>
            )}
          </g>
        );
      })}

      {/* Horizontal grid lines + right Y-axis labels */}
      {scale.ticks.map((val, i) => {
        const y = yOf(val);
        const overlapsBase = showBaseline && Math.abs(y - (baseTagY + 8.5)) < 15;
        return (
          <g key={i}>
            <line
              x1={padL}
              y1={y}
              x2={W - padR}
              y2={y}
              stroke="var(--border)"
              strokeWidth="1"
              strokeDasharray={i === 0 ? undefined : '3,3'}
            />
            {!overlapsBase && (
              <text
                x={W - padR + 9}
                y={y + 3.5}
                fill="var(--muted)"
                fontSize="11"
                fontFamily="var(--font-mono)"
              >
                {formatMetricValue(val, metric)}
              </text>
            )}
          </g>
        );
      })}

      {/* Quiet V2 collection start marker */}
      {hasPrecedingInvalid && v2StartX > 0 && (
        <g>
          <line
            x1={v2StartX}
            y1={topY}
            x2={v2StartX}
            y2={topY + mainH}
            stroke="var(--jade)"
            strokeWidth="1.1"
            strokeDasharray="3,3"
            opacity="0.55"
          />
          <rect
            x={Math.min(W - padR - 86, Math.max(padL + 4, v2StartX - 42))}
            y={topY - 22}
            width="84"
            height="17"
            rx="4"
            fill="var(--jade-bg)"
            stroke="var(--jade-border)"
            strokeWidth="1"
          />
          <text
            x={Math.min(W - padR - 44, Math.max(padL + 46, v2StartX))}
            y={topY - 10}
            textAnchor="middle"
            fill="var(--jade)"
            fontSize="9.5"
            fontWeight="700"
          >
            V2 采集起点
          </text>
        </g>
      )}

      {/* Dashed historical baseline reference line + right-gutter pill */}
      {showBaseline && (
        <g>
          <line
            x1={padL}
            y1={baseY}
            x2={W - padR}
            y2={baseY}
            stroke={baseStroke}
            strokeWidth="1.25"
            strokeDasharray="5,4"
            opacity="0.78"
          />
          <rect x={W - padR + 4} y={baseTagY} width={basePillW} height="17" rx="4.5" fill={baseStroke} />
          <text
            x={W - padR + 4 + basePillW / 2}
            y={baseTagY + 12}
            textAnchor="middle"
            fill="#FFFFFF"
            fontSize="9.8"
            fontWeight="700"
            fontFamily="var(--font-mono)"
          >
            {formatMetricValue(baselineVal, metric)}
          </text>
        </g>
      )}

      {/* Smooth monotone cubic volatility band + gradient area + primary curve */}
      {segments.map((seg, sIdx) => (
        <g key={`seg-${sIdx}`}>
          {seg.closePts.length >= 2 && seg.hasSpread && (
            <path
              d={buildSplineBandPath(seg.upperPts, seg.lowerPts)}
              fill={lineStroke}
              fillOpacity="0.11"
            />
          )}
          {seg.closePts.length >= 2 && (
            <>
              <path d={buildSplineAreaPath(seg.closePts, topY + mainH)} fill={`url(#${gradId})`} />
              <path
                d={buildSplinePath(seg.closePts)}
                fill="none"
                stroke={lineStroke}
                strokeWidth="2.5"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </>
          )}
        </g>
      ))}

      {/* Synced Volume Sub-Chart Frame */}
      <line x1={padL} y1={volTop - 16} x2={W - padR} y2={volTop - 16} stroke="var(--border)" strokeWidth="1" />
      <text x={padL} y={volTop - 5} fill="var(--muted)" fontSize="10" fontWeight="600">
        各时段请求量（暖石色）与失败量（朱红色）· 与上方趋势点对齐
      </text>
      <line
        x1={padL}
        y1={volTop + volH}
        x2={W - padR}
        y2={volTop + volH}
        stroke="var(--border-strong)"
        strokeWidth="1"
      />
      <text x={W - padR + 9} y={volTop + 10} fill="var(--muted)" fontSize="10" fontFamily="var(--font-mono)">
        {maxReq.toLocaleString()}
      </text>
      <text x={W - padR + 9} y={volTop + volH} fill="var(--muted)" fontSize="10" fontFamily="var(--font-mono)">
        0
      </text>

      {/* Interactive Time Buckets */}
      {candles.map((c, idx) => {
        const cx = xOf(idx);
        const isValid = validFlags[idx];
        const cy = isValid ? yOf(c.close) : topY + mainH - 8;
        const yHi = yOf(c.high);
        const yLo = yOf(c.low);
        const x0 = count === 1 ? padL : padL + idx * stepX;
        const colW = count === 1 ? plotW : stepX;
        const isSel = selectedIdx === idx;
        const isHov = hoverIdx === idx;
        const isPeak = idx === peakIdx && isValid;
        const isTrough = idx === troughIdx && isValid;

        const totalH = c.requests > 0 ? Math.max(4, (c.requests / maxReq) * (volH - 4)) : 0;
        const failH = c.failed > 0 ? Math.max(4, (c.failed / maxReq) * (volH - 4)) : 0;
        const showDot = !isValid || isSel || isHov || isPeak || isTrough || count <= 14;

        // Smart callout box position (avoid colliding with top edge or V2 marker)
        const peakBoxX = Math.min(W - padR - peakW - 4, Math.max(padL + 2, cx - peakW / 2));
        const peakPlaceBelow = cy < topY + 26;
        const peakBoxY = peakPlaceBelow ? cy + 11 : cy - 27;

        const troughBoxX = Math.min(W - padR - troughW - 4, Math.max(padL + 2, cx - troughW / 2));
        const troughPlaceAbove = cy > topY + mainH - 28;
        const troughBoxY = troughPlaceAbove ? cy - 27 : cy + 11;

        return (
          <g
            key={`${c.ts}-${idx}`}
            className="bucket-hit"
            onMouseEnter={() => onHover(idx, cx / W)}
            onMouseMove={() => onHover(idx, cx / W)}
            onClick={() => onSelect(idx)}
          >
            {/* Refined 1px dashed vertical hairline crosshair (NO giant wide blue column!) */}
            {(isSel || isHov) && (
              <line
                x1={cx}
                y1={topY}
                x2={cx}
                y2={volTop + volH}
                stroke={isSel ? 'var(--cobalt)' : lineStroke}
                strokeWidth="1.1"
                strokeDasharray="3,3"
                opacity={isSel ? '0.85' : '0.62'}
              />
            )}

            {/* Full-column transparent hit area */}
            <rect x={x0} y={topY} width={colW} height={volTop + volH - topY} fill="transparent" />

            {/* Subtle range whisker on hover / selection / single point */}
            {isValid && (count === 1 || isSel || isHov || isPeak) && Math.abs(yLo - yHi) > 2 && (
              <line
                x1={cx}
                y1={yHi}
                x2={cx}
                y2={yLo}
                stroke={lineStroke}
                strokeWidth="2"
                strokeLinecap="round"
                opacity="0.55"
              />
            )}

            {/* Active node glowing ring */}
            {(isSel || isHov) && (
              <circle
                cx={cx}
                cy={cy}
                r={isValid ? 10.5 : 7}
                fill={isValid ? (isSel ? 'var(--cobalt)' : lineStroke) : 'var(--muted)'}
                opacity="0.18"
              />
            )}

            {/* Data point dot (muted hollow gray dot for uncollected V1 cache buckets) */}
            {showDot && (
              isValid ? (
                <circle
                  cx={cx}
                  cy={cy}
                  r={isSel ? 5.2 : isHov || isPeak || isTrough || count === 1 ? 4.6 : 3.1}
                  fill={isSel ? 'var(--cobalt)' : lineStroke}
                  stroke="var(--bg-card)"
                  strokeWidth="1.8"
                />
              ) : (
                <circle
                  cx={cx}
                  cy={cy}
                  r={isHov || isSel ? 3.8 : 2.8}
                  fill="var(--bg-card)"
                  stroke="var(--muted-light)"
                  strokeWidth="1.4"
                />
              )
            )}

            {/* Accurate Peak Callout Badge (hidden smoothly if hovered/overlapped by floating HUD) */}
            {isPeak && (
              <g
                pointerEvents="none"
                style={{
                  opacity: hoverIdx === idx || overlapsHud(peakBoxX, peakW) ? 0 : 1,
                  transition: 'opacity 0.12s ease',
                }}
              >
                <rect
                  x={peakBoxX}
                  y={peakBoxY}
                  width={peakW}
                  height="18"
                  rx="4.5"
                  fill={lineStroke}
                />
                <text
                  x={peakBoxX + peakW / 2}
                  y={peakBoxY + 12.2}
                  textAnchor="middle"
                  fill="#FFFFFF"
                  fontSize="9.8"
                  fontWeight="700"
                  fontFamily="var(--font-mono)"
                >
                  {peakText}
                </text>
              </g>
            )}

            {/* Cache Drop Trough Callout Badge (when meaningfully below baseline) */}
            {isTrough && (
              <g
                pointerEvents="none"
                style={{
                  opacity: hoverIdx === idx || overlapsHud(troughBoxX, troughW) ? 0 : 1,
                  transition: 'opacity 0.12s ease',
                }}
              >
                <rect
                  x={troughBoxX}
                  y={troughBoxY}
                  width={troughW}
                  height="18"
                  rx="4.5"
                  fill="var(--amber)"
                />
                <text
                  x={troughBoxX + troughW / 2}
                  y={troughBoxY + 12.2}
                  textAnchor="middle"
                  fill="#FFFFFF"
                  fontSize="9.8"
                  fontWeight="700"
                  fontFamily="var(--font-mono)"
                >
                  {troughText}
                </text>
              </g>
            )}

            {/* Volume bar: total requests (warm stone with rx=4 top corners) */}
            {totalH > 0 && (
              <path
                d={roundedTopBarPath(cx - barW / 2, volTop + volH - totalH, barW, totalH, 4)}
                fill={isSel || isHov ? 'var(--vol-bar-hover)' : 'var(--vol-bar)'}
                stroke={isSel ? 'var(--cobalt)' : isHov ? lineStroke : 'none'}
                strokeWidth={isSel || isHov ? '1' : '0'}
              />
            )}

            {/* Volume bar overlay: failed requests (vermilion with rounded top corners) */}
            {failH > 0 && (
              <path
                d={roundedTopBarPath(cx - barW / 2, volTop + volH - failH, barW, failH, 3.5)}
                fill="var(--vermilion)"
                opacity={isSel || isHov ? '0.98' : '0.84'}
              />
            )}

            {/* Aligned X-axis tick labels (edge-anchored & collision-free on 7d/14d wide labels) */}
            {(() => {
              const isFirst = idx === 0;
              const isLast = idx === count - 1;
              const isWideLabel = range === '7d' || range === '14d';
              const minEdgeGap = isWideLabel ? 104 : 52;
              const firstAnchorX = Math.max(padL, xOf(0) - barW / 2);
              const lastAnchorX = Math.min(W - padR, xOf(count - 1) + barW / 2);
              const showLabel =
                isFirst ||
                isLast ||
                (idx % labelEvery === 0 &&
                  cx - firstAnchorX >= minEdgeGap &&
                  lastAnchorX - cx >= minEdgeGap);
              if (!showLabel) return null;

              const anchor: 'start' | 'middle' | 'end' =
                count === 1 ? 'middle' : isFirst ? 'start' : isLast ? 'end' : 'middle';
              const labelX =
                count === 1 ? cx : isFirst ? firstAnchorX : isLast ? lastAnchorX : cx;

              return (
                <text
                  x={labelX}
                  y={H - 6}
                  textAnchor={anchor}
                  fill={isHov || isSel ? 'var(--ink)' : 'var(--muted)'}
                  fontSize="10"
                  fontWeight={isHov || isSel ? '700' : '400'}
                  fontFamily="var(--font-mono)"
                >
                  {formatBucketLabel(c.ts, range)}
                </text>
              );
            })()}
          </g>
        );
      })}
    </svg>
  );
}
