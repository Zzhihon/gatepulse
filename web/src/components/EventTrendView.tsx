import { useEffect, useMemo, useRef, useState } from 'react';
import { ArrowLeft, ChevronRight, RefreshCw } from 'lucide-react';
import { api } from '../api/client';
import type {
  KlineCandle,
  KlineMetric,
  KlineRange,
  KlineResponse,
  MatrixRow,
  ModelHealthRow,
  Phenomenon,
  ProviderHealthRow,
} from '../types/api';
import {
  causeLabel,
  displayIssueTitle,
  formatBucketLabel,
  formatBucketWindow,
  formatCredits,
  formatDurationSec,
  formatLatencyMs,
  formatMetricValue,
  formatPct,
  impactDomainLabel,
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

export interface TrendTarget {
  kind: 'issue' | 'model' | 'provider' | 'platform';
  issue?: Phenomenon;
  model?: string;
  provider?: string;
  providerName?: string;
  title: string;
  subtitle: string;
}

interface EventTrendViewProps {
  target: TrendTarget;
  activeIssues: Phenomenon[];
  modelGrid: ModelHealthRow[];
  providerGrid?: ProviderHealthRow[];
  matrix: MatrixRow[];
  initialMetric: KlineMetric;
  refreshTick: number;
  selectedSliceIdx: number | null;
  onBack: () => void;
  onSwitchIssue: (issue: Phenomenon) => void;
  onSelectSlice: (idx: number | null, data: KlineResponse | null, metric: KlineMetric, range: KlineRange) => void;
}

const RANGES: KlineRange[] = ['15m', '1h', '6h', '24h', '7d', '14d', '30d'];
const METRICS: { id: KlineMetric; label: string }[] = [
  { id: 'failure', label: '失败率' },
  { id: 'latency', label: 'P95 时延' },
  { id: 'cache', label: '缓存命中率' },
];

function isCandleValidForMetric(c: KlineCandle, metric: KlineMetric): boolean {
  if (metric !== 'cache') return true;
  if (typeof c.has_cache_data === 'boolean') return c.has_cache_data;
  return c.cache_hit_ratio > 0 || c.close > 0 || c.high > 0;
}

export function EventTrendView({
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
  onSelectSlice,
}: EventTrendViewProps) {
  const [range, setRange] = useState<KlineRange>('24h');
  const [metric, setMetric] = useState<KlineMetric>(initialMetric);
  const [kline, setKline] = useState<KlineResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const [hudLeft, setHudLeft] = useState<number>(20);
  const stageRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    setMetric(initialMetric);
  }, [initialMetric, target.kind, target.model, target.provider, target.issue?.id]);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError('');
    setHoverIdx(null);
    api
      .kline({
        model: target.model ?? '',
        provider: target.provider ?? '',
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
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [target.model, target.provider, range, metric, refreshTick]);

  const candles = kline?.candles ?? [];
  const issue = target.issue ?? null;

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
    if (validIndices.length === 0) return 0;
    const sorted = validIndices
      .map((i) => candles[i].close)
      .filter(Number.isFinite)
      .sort((a, b) => a - b);
    if (sorted.length === 0) return 0;
    return sorted[Math.floor(sorted.length / 2)];
  }, [kline, metric, issue, candles, validIndices]);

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
      ? (issue?.failure_ratio ?? (matchedModelRow ? 1 - matchedModelRow.success_ratio : matchedProviderRow ? 1 - matchedProviderRow.success_ratio : 0))
      : metric === 'latency'
        ? (issue?.p95_latency_ms || issue?.p95_ttft_ms || matchedModelRow?.p95_latency_ms || matchedProviderRow?.p95_latency_ms || 0)
        : (matchedModelRow?.cache_hit_ratio ?? 0);

  const totalReqs = candles.reduce((s, c) => s + c.requests, 0);
  const totalFailed = candles.reduce((s, c) => s + c.failed, 0);
  const peakUsers = candles.reduce((m, c) => Math.max(m, c.affected_users), issue?.affected_users ?? matchedProviderRow?.affected_users ?? 0);
  const totalSupCredits = candles.reduce((s, c) => s + parseCredits(c.supplier_credits), 0);
  const totalWasteCredits = candles.reduce((s, c) => s + parseCredits(c.wasted_fail_credits), 0);

  const keyState = keyStateInfo(
    issue?.active_key_state || matchedProviderRow?.active_key_state || matchedMatrixRow?.active_key_state,
  );
  const balanceText =
    issue?.balance_display || matchedProviderRow?.balance_display || matchedMatrixRow?.balance_display || '全站汇总';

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
    const hudW = 248;
    const padX = 18;
    const cursorX = padX + cxRatio * Math.max(0, rect.width - padX * 2);
    const left =
      cxRatio < 0.56
        ? Math.min(rect.width - hudW - padX, Math.max(padX, cursorX + 18))
        : Math.max(padX, cursorX - hudW - 18);
    setHudLeft(left);
  };

  const hoveredCandle = hoverIdx !== null && candles[hoverIdx] ? candles[hoverIdx] : null;
  const hoveredValid = hoveredCandle ? isCandleValidForMetric(hoveredCandle, metric) : false;
  const prev = issue ? prevalenceInfo(issue.prevalence_level) : null;

  const metricLabel = METRICS.find((m) => m.id === metric)?.label ?? '趋势';
  const metricTone = metric === 'cache' ? 'jade' : metric === 'latency' ? 'amber' : 'vermilion';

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
              const isActive = issue?.id === it.id;
              return (
                <button
                  key={it.id}
                  type="button"
                  className={`issue-pill ${isActive ? 'active' : ''}`}
                  onClick={() => onSwitchIssue(it)}
                >
                  <span className={`issue-dot dot-${p.cls}`} />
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
                <span className={`badge badge-${prev.cls}`}>{prev.label}</span>
                <span className="badge badge-neutral">{impactDomainLabel(issue.impact_domain)}</span>
                <span className="badge badge-neutral">{causeLabel(issue.cause)}</span>
                <span className="mono text-muted" style={{ fontSize: 12 }}>
                  {formatDurationSec(issue.duration_seconds)}
                </span>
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

          <div className="summary-tile">
            <div className="summary-label">波及人数与异常请求</div>
            <div className="summary-val mono">
              <span className={peakUsers >= 5 ? 'text-crit' : ''}>{peakUsers} 人</span>
              <span className="text-muted"> · </span>
              <span>{totalFailed.toLocaleString()} 次</span>
            </div>
            <div className="summary-sub mono">
              窗口总请求 {totalReqs.toLocaleString()} 次
            </div>
          </div>

          <div className="summary-tile">
            <div className="summary-label">P95 时延与缓存命中</div>
            <div className="summary-val mono">
              {formatLatencyMs(
                latest?.p95_ms ||
                  issue?.p95_latency_ms ||
                  matchedModelRow?.p95_latency_ms ||
                  matchedProviderRow?.p95_latency_ms ||
                  0,
              )}
            </div>
            <div className="summary-sub mono">
              缓存{' '}
              {hasCacheData
                ? formatPct(
                    (latestValid && metric === 'cache' ? latestValid.close : latest?.has_cache_data ? latest.cache_hit_ratio : matchedModelRow?.cache_hit_ratio) ?? 0,
                    1,
                  )
                : '待开启 V2'}
            </div>
          </div>

          <div className="summary-tile">
            <div className="summary-label">上游成本与密钥状态</div>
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
          </div>
        </div>
      </section>

      {/* Primary Trend Timeline Panel */}
      <section className={`panel chart-panel chart-metric-${metric}`}>
        <div className="chart-toolbar">
          <div className="chart-toolbar-left">
            <div className="seg-group" role="group" aria-label="时间跨度">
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

            <div className="seg-group" role="group" aria-label="观察指标">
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

          <div className="chart-legend">
            <span>
              <i className={`legend-dot-pill tone-${metricTone}`} />
              {metricLabel}曲线
            </span>
            <span>
              <i className={`legend-swatch sw-band-${metricTone}`} />
              区间波动带
            </span>
            <span>
              <i className="legend-line line-base" />
              基线参考
            </span>
            {missingCacheCount > 0 && (
              <span>
                <i className="legend-hollow-dot" />
                无 V2 缓存采集
              </span>
            )}
            <span>
              <i className="legend-swatch sw-fail" />
              失败量
            </span>
          </div>
        </div>

        {/* Inline Summary Stats Bar directly above the chart canvas */}
        {!loading && !error && candles.length > 0 && !(metric === 'cache' && !hasCacheData) && (
          <div className="chart-stats-strip">
            <div className="chart-stat-pill">
              <span className="chart-stat-k">窗口均值</span>
              <span className="chart-stat-v mono">
                {windowStats.avg !== null ? formatMetricValue(windowStats.avg, metric) : '—'}
              </span>
            </div>
            <div className="chart-stat-pill">
              <span className="chart-stat-k">窗口峰值</span>
              <span className={`chart-stat-v mono tone-text-${metricTone}`}>
                {windowStats.max !== null ? formatMetricValue(windowStats.max, metric) : '—'}
              </span>
            </div>
            <div className="chart-stat-pill">
              <span className="chart-stat-k">窗口最低</span>
              <span className="chart-stat-v mono">
                {windowStats.min !== null ? formatMetricValue(windowStats.min, metric) : '—'}
              </span>
            </div>
            <div className={`chart-stat-pill ${windowStats.anomalyCount > 0 ? 'is-alert' : ''}`}>
              <span className="chart-stat-k">异常时段</span>
              <span className={`chart-stat-v mono ${windowStats.anomalyCount > 0 ? 'text-warn' : ''}`}>
                {windowStats.anomalyCount} 个
              </span>
            </div>
            {missingCacheCount > 0 && (
              <div className="chart-stat-note">
                前 {missingCacheCount} 个 V1 历史桶未采集缓存字段，已自动跳过不拉低基线
              </div>
            )}
          </div>
        )}

        <div
          className="chart-stage"
          ref={stageRef}
          onMouseLeave={() => setHoverIdx(null)}
        >
          {loading ? (
            <div className="chart-state-box">
              <RefreshCw size={18} className="spin-icon" />
              <span>正在加载 {range} 时间轴数据…</span>
            </div>
          ) : error ? (
            <div className="chart-state-box text-crit">
              <span>趋势数据加载失败：{error}</span>
            </div>
          ) : metric === 'cache' && !hasCacheData ? (
            <div className="chart-state-box">
              <strong>当前窗口暂无缓存命中率数据</strong>
              <span className="text-muted">该数据源当前运行于 V1 遥测采集，启用 traffic_v2 后将自动绘制 Prompt 缓存命中率趋势与区间波动。</span>
            </div>
          ) : candles.length === 0 ? (
            <div className="chart-state-box">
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
                  className="trend-hud"
                  style={{ left: hudLeft, top: 16 }}
                >
                  <div className="hud-head">
                    <span className="hud-head-left">
                      <i className={`hud-dot tone-${hoveredValid ? metricTone : 'muted'}`} />
                      <span className="mono">
                        {formatBucketWindow(hoveredCandle.ts, kline?.interval_seconds ?? 300, range)}
                      </span>
                    </span>
                    <span className="hud-reqs mono">{hoveredCandle.requests.toLocaleString()} 次</span>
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
                  <div className="hud-cta">点击此时间点展开详细诊断 Card ›</div>
                </div>
              )}
            </>
          )}
        </div>

        <div className="chart-footer-bar">
          <span className="click-cue">
            点击任意时间点或柱体，查看该时段详细诊断 Card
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
  const W = 1080;
  const H = 396;
  const padL = 18;
  const padR = 76;
  const topY = 26;
  const mainH = 224;
  const volGap = 32;
  const volTop = topY + mainH + volGap;
  const volH = 78;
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

  const scale = computeNiceScale(rawVals, metric === 'latency' ? 'latency' : 'ratio', 4);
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
  const lineStroke = metric === 'cache' ? 'var(--jade)' : metric === 'latency' ? 'var(--amber)' : 'var(--vermilion)';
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
    const hudSvgW = 260;
    const gap = 16;
    if (hx / W < 0.56) {
      const left = Math.min(W - hudSvgW - 12, Math.max(12, hx + gap));
      return { x1: left - 6, x2: left + hudSvgW + 6 };
    }
    const left = Math.max(12, hx - hudSvgW - gap);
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
            stroke="var(--cobalt)"
            strokeWidth="1.25"
            strokeDasharray="5,4"
            opacity="0.78"
          />
          <rect x={W - padR + 4} y={baseTagY} width="68" height="18" rx="4.5" fill="var(--cobalt)" />
          <text
            x={W - padR + 38}
            y={baseTagY + 12.5}
            textAnchor="middle"
            fill="#FFFFFF"
            fontSize="10"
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
      <line x1={padL} y1={volTop - 20} x2={W - padR} y2={volTop - 20} stroke="var(--border)" strokeWidth="1" />
      <text x={padL} y={volTop - 7} fill="var(--muted)" fontSize="10.5" fontWeight="600">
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

            {/* Aligned X-axis tick labels */}
            {(idx % labelEvery === 0 || idx === count - 1) && (
              <text
                x={cx}
                y={H - 9}
                textAnchor="middle"
                fill={isHov || isSel ? 'var(--ink)' : 'var(--muted)'}
                fontSize="10.5"
                fontWeight={isHov || isSel ? '700' : '400'}
                fontFamily="var(--font-mono)"
              >
                {formatBucketLabel(c.ts, range)}
              </text>
            )}
          </g>
        );
      })}
    </svg>
  );
}
