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

export interface TrendTarget {
  kind: 'issue' | 'model' | 'platform';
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
  matrix: MatrixRow[];
  initialMetric: KlineMetric;
  refreshTick: number;
  selectedSliceIdx: number | null;
  onBack: () => void;
  onSwitchIssue: (issue: Phenomenon) => void;
  onSelectSlice: (idx: number | null, data: KlineResponse | null, metric: KlineMetric, range: KlineRange) => void;
}

const RANGES: KlineRange[] = ['15m', '1h', '6h', '24h', '7d'];
const METRICS: { id: KlineMetric; label: string }[] = [
  { id: 'failure', label: '失败率' },
  { id: 'latency', label: 'P95 时延' },
  { id: 'cache', label: '缓存命中率' },
];

export function EventTrendView({
  target,
  activeIssues,
  modelGrid,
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
  const [tooltipPos, setTooltipPos] = useState<{ left: number; top: number }>({ left: 0, top: 0 });
  const stageRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    setMetric(initialMetric);
  }, [initialMetric, target.kind, target.model, target.provider, target.issue?.id]);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError('');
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
  const latest = candles.length > 0 ? candles[candles.length - 1] : null;
  const issue = target.issue ?? null;

  // Baseline value for dashed line
  const baselineVal = useMemo(() => {
    if (kline && typeof kline.baseline === 'number' && Number.isFinite(kline.baseline) && kline.baseline > 0) {
      return kline.baseline;
    }
    if (metric === 'failure' && issue && issue.baseline_failure_ratio > 0) {
      return issue.baseline_failure_ratio;
    }
    if (candles.length === 0) return 0;
    const sorted = candles.map((c) => c.close).filter(Number.isFinite).sort((a, b) => a - b);
    if (sorted.length === 0) return 0;
    return sorted[Math.floor(sorted.length / 2)];
  }, [kline, metric, issue, candles]);

  // Peak anomaly index (lowest close for cache; highest close for failure/latency)
  const peakIdx = useMemo(() => {
    if (candles.length === 0) return -1;
    let best = 0;
    for (let i = 1; i < candles.length; i++) {
      if (metric === 'cache') {
        if (candles[i].close < candles[best].close) best = i;
      } else if (candles[i].close > candles[best].close) {
        best = i;
      }
    }
    return best;
  }, [candles, metric]);

  // Operational summary metrics
  const matchedModelRow = useMemo(
    () => (target.model ? modelGrid.find((m) => m.model_ref === target.model) : undefined),
    [modelGrid, target.model],
  );
  const matchedMatrixRow = useMemo(
    () =>
      target.model && target.provider
        ? matrix.find((m) => m.model_ref === target.model && m.provider_ref === target.provider)
        : undefined,
    [matrix, target.model, target.provider],
  );

  const currentVal = latest
    ? latest.close
    : metric === 'failure'
      ? (issue?.failure_ratio ?? (matchedModelRow ? 1 - matchedModelRow.success_ratio : 0))
      : metric === 'latency'
        ? (issue?.p95_latency_ms || issue?.p95_ttft_ms || matchedModelRow?.p95_latency_ms || 0)
        : (matchedModelRow?.cache_hit_ratio ?? 0);

  const totalReqs = candles.reduce((s, c) => s + c.requests, 0);
  const totalFailed = candles.reduce((s, c) => s + c.failed, 0);
  const peakUsers = candles.reduce((m, c) => Math.max(m, c.affected_users), issue?.affected_users ?? 0);
  const totalSupCredits = candles.reduce((s, c) => s + parseCredits(c.supplier_credits), 0);
  const totalWasteCredits = candles.reduce((s, c) => s + parseCredits(c.wasted_fail_credits), 0);

  const keyState = keyStateInfo(issue?.active_key_state || matchedMatrixRow?.active_key_state);
  const balanceText = issue?.balance_display || matchedMatrixRow?.balance_display || '全站汇总';
  const hasCacheData =
    kline?.has_cache_data ??
    Boolean(candles.some((c) => c.cache_hit_ratio > 0) || (matchedModelRow && (matchedModelRow.has_cache_data ?? matchedModelRow.cache_hit_ratio > 0)));

  const handleRangeChange = (next: KlineRange) => {
    setRange(next);
    onSelectSlice(null, null, metric, next);
  };

  const handleMetricChange = (next: KlineMetric) => {
    setMetric(next);
    onSelectSlice(null, null, next, range);
  };

  const handleMouseMove = (e: React.MouseEvent<HTMLDivElement>, idx: number) => {
    setHoverIdx(idx);
    const rect = stageRef.current?.getBoundingClientRect();
    if (!rect) return;
    let left = e.clientX - rect.left + 14;
    let top = e.clientY - rect.top - 12;
    if (left + 236 > rect.width) left = e.clientX - rect.left - 246;
    if (top < 8) top = 8;
    setTooltipPos({ left, top });
  };

  const hoveredCandle = hoverIdx !== null && candles[hoverIdx] ? candles[hoverIdx] : null;
  const prev = issue ? prevalenceInfo(issue.prevalence_level) : null;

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
              {formatLatencyMs(latest?.p95_ms || issue?.p95_latency_ms || matchedModelRow?.p95_latency_ms || 0)}
            </div>
            <div className="summary-sub mono">
              缓存 {hasCacheData ? formatPct(latest?.cache_hit_ratio ?? matchedModelRow?.cache_hit_ratio ?? 0, 1) : '待开启 V2'}
            </div>
          </div>

          <div className="summary-tile">
            <div className="summary-label">上游成本与密钥状态</div>
            <div className="summary-val mono">
              {totalSupCredits > 0 ? `${totalSupCredits.toFixed(2)} Cr` : `${formatCredits(issue?.supplier_credits)} Cr`}
            </div>
            <div className="summary-sub">
              {issue || matchedMatrixRow ? (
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
      <section className="panel chart-panel">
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
            <span><i className="legend-line line-main" />趋势折线</span>
            <span><i className="legend-swatch sw-band" />区间波动带</span>
            <span><i className="legend-line line-base" />基线参考</span>
            <span><i className="legend-swatch sw-fail" />失败请求柱</span>
          </div>
        </div>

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
                hoverIdx={hoverIdx}
                selectedIdx={selectedSliceIdx}
                onHover={(idx, ev) => handleMouseMove(ev, idx)}
                onSelect={(idx) => onSelectSlice(idx, kline, metric, range)}
              />

              {hoveredCandle && (
                <div
                  className="trend-tooltip"
                  style={{ left: tooltipPos.left, top: tooltipPos.top }}
                >
                  <div className="tt-head">
                    <span>{formatBucketWindow(hoveredCandle.ts, kline?.interval_seconds ?? 300, range)}</span>
                    <span>{hoveredCandle.requests.toLocaleString()} 次</span>
                  </div>
                  <div className="tt-rows">
                    <div>
                      <span className="tt-k">当前值</span>
                      <span className="tt-v">{formatMetricValue(hoveredCandle.close, metric)}</span>
                    </div>
                    <div>
                      <span className="tt-k">区间波动</span>
                      <span className="tt-v">
                        {formatMetricValue(hoveredCandle.low, metric)} ~ {formatMetricValue(hoveredCandle.high, metric)}
                      </span>
                    </div>
                    <div>
                      <span className="tt-k">失败 / 总请求</span>
                      <span className="tt-v">
                        {hoveredCandle.failed} / {hoveredCandle.requests}
                      </span>
                    </div>
                    <div>
                      <span className="tt-k">波及人数</span>
                      <span className="tt-v">{hoveredCandle.affected_users} 人</span>
                    </div>
                  </div>
                  <div className="tt-cta">点击此时间点展开详细诊断 Card ›</div>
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
  hoverIdx: number | null;
  selectedIdx: number | null;
  onHover: (idx: number, e: React.MouseEvent<HTMLDivElement>) => void;
  onSelect: (idx: number) => void;
}

function EditorialTrendSvg({
  candles,
  metric,
  range,
  baselineVal,
  peakIdx,
  hoverIdx,
  selectedIdx,
  onHover,
  onSelect,
}: EditorialTrendSvgProps) {
  const W = 1080;
  const H = 376;
  const padL = 16;
  const padR = 72;
  const topY = 20;
  const mainH = 212;
  const volGap = 28;
  const volTop = topY + mainH + volGap;
  const volH = 82;
  const plotW = W - padL - padR;

  // Compute safe Y bounds (never NaN / zero span)
  const rawVals: number[] = [];
  for (const c of candles) {
    if (Number.isFinite(c.low)) rawVals.push(c.low);
    if (Number.isFinite(c.high)) rawVals.push(c.high);
    if (Number.isFinite(c.close)) rawVals.push(c.close);
  }
  if (Number.isFinite(baselineVal) && baselineVal > 0) rawVals.push(baselineVal);

  let minY = rawVals.length > 0 ? Math.min(...rawVals) : 0;
  let maxY = rawVals.length > 0 ? Math.max(...rawVals) : 1;

  if (metric === 'failure' || metric === 'cache') {
    const pad = Math.max(0.04, (maxY - minY) * 0.16);
    minY = Math.max(0, minY - pad);
    maxY = Math.min(1, maxY + pad);
    if (maxY - minY < 0.08) {
      maxY = Math.min(1, minY + 0.1);
    }
  } else {
    const pad = Math.max(150, (maxY - minY) * 0.16);
    minY = Math.max(0, minY - pad);
    maxY = maxY + pad;
    if (maxY - minY < 200) maxY = minY + 400;
  }

  const ySpan = Math.max(0.0001, maxY - minY);
  const yOf = (v: number) => {
    const safe = Number.isFinite(v) ? v : minY;
    return topY + mainH - ((safe - minY) / ySpan) * mainH;
  };

  const count = candles.length;
  const stepX = plotW / Math.max(1, count);
  const xOf = (idx: number) => (count === 1 ? padL + plotW / 2 : padL + idx * stepX + stepX / 2);
  const barW = Math.max(6, Math.min(24, stepX * 0.56));
  const maxReq = Math.max(1, ...candles.map((c) => c.requests));

  // Color tone by metric
  const lineStroke = metric === 'cache' ? 'var(--jade)' : metric === 'latency' ? 'var(--amber)' : 'var(--vermilion)';
  const bandFill = metric === 'cache' ? 'var(--jade-bg)' : metric === 'latency' ? 'var(--amber-bg)' : 'var(--vermilion-bg)';
  const gradId = `trendGrad-${metric}`;

  // Build smooth polyline / polygon paths safely for >= 2 points
  const linePoints = candles.map((c, idx) => `${xOf(idx).toFixed(1)},${yOf(c.close).toFixed(1)}`).join(' ');
  const areaPath =
    count >= 2
      ? `M ${xOf(0).toFixed(1)},${(topY + mainH).toFixed(1)} ` +
        candles.map((c, idx) => `L ${xOf(idx).toFixed(1)},${yOf(c.close).toFixed(1)}`).join(' ') +
        ` L ${xOf(count - 1).toFixed(1)},${(topY + mainH).toFixed(1)} Z`
      : '';

  const bandPolygon =
    count >= 2
      ? [
          ...candles.map((c, idx) => `${xOf(idx).toFixed(1)},${yOf(c.high).toFixed(1)}`),
          ...candles
            .slice()
            .reverse()
            .map((c, rIdx) => {
              const idx = count - 1 - rIdx;
              return `${xOf(idx).toFixed(1)},${yOf(c.low).toFixed(1)}`;
            }),
        ].join(' ')
      : '';

  // Y ticks
  const yTicks = [0, 1, 2, 3, 4].map((t) => {
    const val = minY + (ySpan * t) / 4;
    return { val, y: yOf(val) };
  });

  const baseY = yOf(baselineVal);
  const baseTagY = Math.max(topY + 2, Math.min(topY + mainH - 16, baseY - 9));
  const labelEvery = count > 24 ? 4 : count > 14 ? 3 : count > 8 ? 2 : 1;

  return (
    <svg className="trend-svg" viewBox={`0 0 ${W} ${H}`} role="img" aria-label="事件趋势时间轴">
      <defs>
        <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor={lineStroke} stopOpacity="0.18" />
          <stop offset="100%" stopColor={lineStroke} stopOpacity="0.01" />
        </linearGradient>
      </defs>

      {/* Horizontal grid lines + right Y-axis labels */}
      {yTicks.map((tk, i) => {
        const overlapsBase =
          Number.isFinite(baselineVal) &&
          baselineVal >= minY &&
          baselineVal <= maxY &&
          Math.abs(tk.y - (baseTagY + 8.5)) < 14;
        return (
          <g key={i}>
            <line
              x1={padL}
              y1={tk.y}
              x2={W - padR}
              y2={tk.y}
              stroke="var(--border)"
              strokeWidth="1"
              strokeDasharray="3,3"
            />
            {!overlapsBase && (
              <text
                x={W - padR + 8}
                y={tk.y + 4}
                fill="var(--muted)"
                fontSize="11"
                fontFamily="var(--font-mono)"
              >
                {formatMetricValue(tk.val, metric)}
              </text>
            )}
          </g>
        );
      })}

      {/* Dashed historical baseline reference line + right-gutter badge */}
      {Number.isFinite(baselineVal) && baselineVal >= minY && baselineVal <= maxY && (
        <g>
          <line
            x1={padL}
            y1={baseY}
            x2={W - padR}
            y2={baseY}
            stroke="var(--cobalt)"
            strokeWidth="1.25"
            strokeDasharray="5,4"
            opacity="0.82"
          />
          <rect x={W - padR + 2} y={baseTagY} width="66" height="17" rx="4" fill="var(--cobalt)" />
          <text
            x={W - padR + 35}
            y={baseTagY + 12}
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

      {/* Soft translucent volatility band (low ~ high) */}
      {bandPolygon && (
        <polygon points={bandPolygon} fill={bandFill} opacity="0.65" />
      )}

      {/* Soft area gradient under trend curve */}
      {areaPath && <path d={areaPath} fill={`url(#${gradId})`} />}

      {/* Smooth trend line */}
      {count >= 2 && (
        <polyline
          fill="none"
          stroke={lineStroke}
          strokeWidth="2.4"
          strokeLinecap="round"
          strokeLinejoin="round"
          points={linePoints}
        />
      )}

      {/* Bottom Volume Sub-chart Header */}
      <line x1={padL} y1={volTop - 18} x2={W - padR} y2={volTop - 18} stroke="var(--border)" strokeWidth="1" />
      <text x={padL} y={volTop - 6} fill="var(--muted)" fontSize="10.5" fontWeight="600">
        各时段请求量（暖石色）与失败量（朱红色）· 与上方趋势点一一对齐
      </text>
      <text x={W - padR + 8} y={volTop + 10} fill="var(--muted)" fontSize="10" fontFamily="var(--font-mono)">
        {maxReq.toLocaleString()}
      </text>
      <text x={W - padR + 8} y={volTop + volH} fill="var(--muted)" fontSize="10" fontFamily="var(--font-mono)">
        0
      </text>

      {/* Interactive Time Buckets (Dots, Volatility Bars, Volume Bars, Hover Guide) */}
      {candles.map((c, idx) => {
        const cx = xOf(idx);
        const cy = yOf(c.close);
        const yHi = yOf(c.high);
        const yLo = yOf(c.low);
        const x0 = count === 1 ? padL : padL + idx * stepX;
        const colW = count === 1 ? plotW : stepX;
        const isSel = selectedIdx === idx;
        const isHov = hoverIdx === idx;
        const isPeak = idx === peakIdx && count > 1;

        const totalH = Math.max(3, (c.requests / maxReq) * (volH - 4));
        const failH = c.failed > 0 ? Math.max(3, (c.failed / maxReq) * (volH - 4)) : 0;

        return (
          <g
            key={`${c.ts}-${idx}`}
            className="bucket-hit"
            onMouseMove={(ev) => onHover(idx, ev as unknown as React.MouseEvent<HTMLDivElement>)}
            onClick={() => onSelect(idx)}
          >
            {/* Hover / selection highlight column */}
            {(isSel || isHov) && (
              <>
                <rect
                  x={x0}
                  y={topY}
                  width={colW}
                  height={volTop + volH - topY}
                  fill="var(--cobalt-bg)"
                  opacity={isSel ? '0.78' : '0.45'}
                />
                <line
                  x1={cx}
                  y1={topY}
                  x2={cx}
                  y2={volTop + volH}
                  stroke="var(--cobalt)"
                  strokeWidth="1.15"
                  strokeDasharray="3,2"
                />
              </>
            )}

            {/* Full-column click hit area */}
            <rect x={x0} y={topY} width={colW} height={volTop + volH - topY} fill="transparent" />

            {/* Single-point or hovered subtle low~high vertical range whisker */}
            {(count === 1 || isSel || isHov || isPeak) && Math.abs(yLo - yHi) > 2 && (
              <line
                x1={cx}
                y1={yHi}
                x2={cx}
                y2={yLo}
                stroke={lineStroke}
                strokeWidth="2"
                strokeLinecap="round"
                opacity="0.65"
              />
            )}

            {/* Trend point dot */}
            <circle
              cx={cx}
              cy={cy}
              r={isSel ? 5.5 : isHov || isPeak || count === 1 ? 4.8 : 3.2}
              fill={isSel ? 'var(--cobalt)' : lineStroke}
              stroke="var(--bg-card)"
              strokeWidth="1.8"
            />

            {/* Peak indicator tag */}
            {isPeak && (
              <g>
                <rect
                  x={Math.min(W - padR - 42, Math.max(padL + 2, cx - 20))}
                  y={Math.max(topY, cy - 24)}
                  width="40"
                  height="16"
                  rx="4"
                  fill={lineStroke}
                />
                <text
                  x={Math.min(W - padR - 22, Math.max(padL + 22, cx))}
                  y={Math.max(topY + 11, cy - 13)}
                  textAnchor="middle"
                  fill="#FFFFFF"
                  fontSize="9.5"
                  fontWeight="700"
                >
                  峰值
                </text>
              </g>
            )}

            {/* Volume bar: total requests (warm stone) */}
            <rect
              x={cx - barW / 2}
              y={volTop + volH - totalH}
              width={barW}
              height={totalH}
              rx="2"
              fill="var(--border-strong)"
              opacity={isSel || isHov ? '0.95' : '0.68'}
            />

            {/* Volume bar overlay: failed requests (vermilion) */}
            {failH > 0 && (
              <rect
                x={cx - barW / 2}
                y={volTop + volH - failH}
                width={barW}
                height={failH}
                rx="2"
                fill="var(--vermilion)"
                opacity={isSel || isHov ? '0.98' : '0.82'}
              />
            )}

            {/* X-axis tick labels */}
            {(idx % labelEvery === 0 || idx === count - 1) && (
              <text
                x={cx}
                y={H - 8}
                textAnchor="middle"
                fill="var(--muted)"
                fontSize="10.5"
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
