import { useEffect, useMemo, useState } from 'react';
import { ArrowUpRight } from 'lucide-react';
import type { BusinessHealth, KlineMetric, OverviewResponse } from '../types/api';
import {
  formatLatencyMs,
  formatPct,
  formatRPM,
  formatRPMValue,
  formatShortTime,
  formatSignedPP,
} from '../utils/format';
import {
  buildSplineAreaPath,
  buildSplinePath,
  computeNiceScale,
  type Point2D,
} from '../utils/spline';

interface PlatformPulseCardProps {
  health?: BusinessHealth;
  kpis: OverviewResponse['kpis'];
  onOpenPlatformTrend: (metric: KlineMetric) => void;
}

type PulseTab = 'cache' | 'latency' | 'success' | 'rpm';

const TABS: Array<{ id: PulseTab; label: string; trendMetric: KlineMetric }> = [
  { id: 'cache', label: '缓存命中', trendMetric: 'cache' },
  { id: 'latency', label: '首字时延', trendMetric: 'latency' },
  { id: 'success', label: '成功率', trendMetric: 'failure' },
  { id: 'rpm', label: 'RPM', trendMetric: 'rpm' },
];

export function PlatformPulseCard({ health, kpis, onOpenPlatformTrend }: PlatformPulseCardProps) {
  const hasCacheSpark = Boolean(
    health?.sparklines?.cache_hit?.some((v) => typeof v === 'number' && Number.isFinite(v)),
  );
  const hasCacheData = Boolean(health?.has_cache_data || hasCacheSpark || (health?.cache_hit_ratio ?? 0) > 0);

  const [tab, setTab] = useState<PulseTab>(hasCacheData ? 'cache' : 'success');
  const [userPicked, setUserPicked] = useState(false);
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  useEffect(() => {
    if (!userPicked && hasCacheData && tab !== 'cache') {
      setTab('cache');
    }
  }, [hasCacheData, userPicked, tab]);

  const sparklines = health?.sparklines;
  const timestamps = sparklines?.timestamps ?? [];

  const series = useMemo(() => {
    const raw =
      tab === 'cache'
        ? (sparklines?.cache_hit ?? [])
        : tab === 'latency'
          ? (sparklines?.p95_ttft_ms ?? [])
          : tab === 'rpm'
            ? (sparklines?.rpm ?? [])
            : (sparklines?.success_ratio ?? []);

    const len = Math.max(timestamps.length, raw.length);
    const items: Array<{ ts: string; val: number | null; valid: boolean }> = [];
    for (let i = 0; i < len; i++) {
      const v = raw[i] ?? null;
      const valid =
        typeof v === 'number' &&
        Number.isFinite(v) &&
        (tab === 'latency' ? v > 0 : true);
      items.push({
        ts: timestamps[i] ?? '',
        val: valid ? v : null,
        valid,
      });
    }
    return items;
  }, [sparklines, timestamps, tab]);

  const validVals = useMemo(
    () => series.filter((s) => s.valid && s.val !== null).map((s) => s.val as number),
    [series],
  );

  // Headline values & baseline comparison
  const latestValid = validVals.length > 0 ? validVals[validVals.length - 1] : null;
  const currentVal =
    tab === 'cache'
      ? (hasCacheData ? (health?.cache_hit_ratio ?? latestValid ?? 0) : null)
      : tab === 'latency'
        ? ((health?.p95_ttft_ms ?? 0) > 0 ? health!.p95_ttft_ms : (health?.p95_latency_ms ?? latestValid ?? 0))
        : tab === 'rpm'
          ? (health?.rpm_5m ?? latestValid ?? (kpis.requests_5m > 0 ? Math.round((kpis.requests_5m / 5) * 10) / 10 : 0))
          : (health?.success_ratio ?? (kpis.requests_5m > 0 ? (kpis.requests_5m - kpis.failed_5m) / kpis.requests_5m : 1));

  const baselineVal = useMemo(() => {
    if (tab === 'cache') {
      if ((health?.cache_hit_baseline_ratio ?? 0) > 0) return health!.cache_hit_baseline_ratio;
    } else if (tab === 'success') {
      if ((health?.success_baseline_ratio ?? 0) > 0) return health!.success_baseline_ratio;
    } else if (tab === 'rpm') {
      if ((health?.rpm_baseline ?? 0) > 0) return health!.rpm_baseline!;
    }
    if (validVals.length === 0) return null;
    const sorted = [...validVals].sort((a, b) => a - b);
    return sorted[Math.floor(sorted.length / 2)];
  }, [tab, health, validVals]);

  const accentColor =
    tab === 'cache' ? 'var(--jade)' : tab === 'latency' ? 'var(--amber)' : 'var(--cobalt)';
  const valueClass =
    tab === 'cache'
      ? currentVal !== null && currentVal < 0.55
        ? 'text-crit'
        : currentVal !== null && currentVal < 0.72
          ? 'text-warn'
          : 'text-ok'
      : tab === 'latency'
        ? currentVal !== null && currentVal >= 5000
          ? 'text-crit'
          : currentVal !== null && currentVal >= 2500
            ? 'text-warn'
            : ''
        : tab === 'rpm'
          ? 'text-cobalt'
          : currentVal !== null && currentVal < 0.90
            ? 'text-crit'
            : currentVal !== null && currentVal < 0.97
              ? 'text-warn'
              : 'text-cobalt';

  const formatVal = (v: number | null) => {
    if (v === null || !Number.isFinite(v)) return '—';
    if (tab === 'latency') return formatLatencyMs(v);
    if (tab === 'rpm') return formatRPM(v);
    return formatPct(v, 1);
  };

  const deltaLabel = useMemo(() => {
    if (currentVal === null || baselineVal === null) {
      return tab === 'cache' ? '等待 V2 缓存采样' : '等待历史采样';
    }
    if (tab === 'latency') {
      const diffMs = currentVal - baselineVal;
      const sign = diffMs > 0 ? '+' : '';
      return `较中位 ${sign}${Math.abs(diffMs) >= 1000 ? `${(diffMs / 1000).toFixed(2)}s` : `${Math.round(diffMs)}ms`}`;
    }
    if (tab === 'rpm') {
      if (baselineVal <= 0) return `峰值 ${formatRPM(health?.rpm_peak_5m ?? currentVal)}`;
      const pct = Math.round(((currentVal - baselineVal) / baselineVal) * 100);
      return `较基线 ${pct >= 0 ? '+' : ''}${pct}% · 峰值 ${formatRPMValue(health?.rpm_peak_5m ?? currentVal)}`;
    }
    return `较基线 ${formatSignedPP(currentVal - baselineVal, 1)}`;
  }, [currentVal, baselineVal, tab, health?.rpm_peak_5m]);

  const deltaCls = useMemo(() => {
    if (currentVal === null || baselineVal === null) return 'text-muted';
    if (tab === 'cache') return currentVal - baselineVal <= -0.05 ? 'text-crit' : 'text-ok';
    if (tab === 'success') return currentVal - baselineVal <= -0.02 ? 'text-crit' : 'text-ok';
    if (tab === 'rpm') return baselineVal >= 5 && currentVal >= baselineVal * 1.8 ? 'text-warn' : 'text-muted';
    return currentVal > baselineVal * 1.25 ? 'text-warn' : 'text-muted';
  }, [currentVal, baselineVal, tab]);

  const activeTrendMetric = TABS.find((t) => t.id === tab)?.trendMetric ?? 'cache';

  // SVG chart geometry
  const W = 432;
  const H = 128;
  const padL = 8;
  const padR = 48;
  const padT = 12;
  const padB = 22;
  const plotW = W - padL - padR;
  const plotH = H - padT - padB;

  const scale = useMemo(() => {
    const vals = [...validVals];
    if (baselineVal !== null && Number.isFinite(baselineVal) && (tab !== 'cache' || baselineVal > 0)) {
      vals.push(baselineVal);
    }
    return computeNiceScale(vals, tab === 'latency' ? 'latency' : tab === 'rpm' ? 'rpm' : 'ratio', 3);
  }, [validVals, baselineVal, tab]);

  const ySpan = Math.max(0.0001, scale.max - scale.min);
  const yOf = (v: number) => padT + plotH - ((v - scale.min) / ySpan) * plotH;
  const count = series.length;
  const stepX = count > 1 ? plotW / (count - 1) : plotW;
  const xOf = (idx: number) => (count <= 1 ? padL + plotW / 2 : padL + idx * stepX);

  const segments = useMemo(() => {
    const segs: Array<Array<Point2D & { idx: number; val: number }>> = [];
    let cur: Array<Point2D & { idx: number; val: number }> = [];
    for (let i = 0; i < series.length; i++) {
      const it = series[i];
      if (it.valid && it.val !== null) {
        cur.push({ x: xOf(i), y: yOf(it.val), idx: i, val: it.val });
      } else if (cur.length > 0) {
        segs.push(cur);
        cur = [];
      }
    }
    if (cur.length > 0) segs.push(cur);
    return segs;
  }, [series, scale.min, scale.max]);

  const hasLeadingNulls = tab === 'cache' && series.length > 0 && !series[0].valid && validVals.length > 0;
  const hovered = hoverIdx !== null && series[hoverIdx] ? series[hoverIdx] : null;
  const yTicks = [scale.min, scale.min + (scale.max - scale.min) / 2, scale.max];

  const timeRangeText =
    timestamps.length >= 2
      ? `${formatShortTime(timestamps[0])} – ${formatShortTime(timestamps[timestamps.length - 1])}`
      : '实时采样';

  const gradId = `pulseGrad-${tab}`;

  return (
    <section className="panel companion-card pulse-card">
      <div className="companion-head">
        <div className="companion-head-title">
          <h2 className="panel-title">全站体验实时走势</h2>
        </div>

        <div className="pulse-head-controls">
          <div className="seg-group seg-compact" role="tablist" aria-label="全站走势指标">
            {TABS.map((t) => (
              <button
                key={t.id}
                type="button"
                role="tab"
                aria-selected={tab === t.id}
                className={`seg-btn ${tab === t.id ? 'active' : ''}`}
                onClick={() => {
                  setUserPicked(true);
                  setTab(t.id);
                  setHoverIdx(null);
                }}
              >
                {t.label}
              </button>
            ))}
          </div>

          <button
            type="button"
            className="btn-ghost-link"
            onClick={() => onOpenPlatformTrend(activeTrendMetric)}
            title="进入全站完整时间轴分析"
          >
            放大分析 <ArrowUpRight size={13} />
          </button>
        </div>
      </div>

      <div className="pulse-body">
        <div className="pulse-kpi-row">
          <div className="pulse-kpi-main">
            <span className={`pulse-kpi-val mono ${valueClass}`}>
              {hovered
                ? hovered.valid
                  ? formatVal(hovered.val)
                  : '无 V2 采集'
                : formatVal(currentVal)}
            </span>
            <span className={`pulse-kpi-delta ${hovered ? 'text-muted' : deltaCls}`}>
              {hovered
                ? `${formatShortTime(hovered.ts)} 时段切片`
                : deltaLabel}
            </span>
          </div>

          <span className="pulse-window-tag mono">
            {hasLeadingNulls && !hovered ? '含 V1→V2 切换 · ' : ''}
            {timeRangeText}
          </span>
        </div>

        <div
          className="pulse-chart-box"
          onMouseLeave={() => setHoverIdx(null)}
        >
          {validVals.length === 0 ? (
            <div className="pulse-empty">
              <span>
                {tab === 'cache'
                  ? '当前窗口暂无 V2 缓存走势数据，启用 traffic_v2 后将自动绘制平滑曲线'
                  : '正在积累实时走势采样点，点击右上角「放大分析」可查看 24h 历史时间轴'}
              </span>
            </div>
          ) : (
            <svg
              className="pulse-svg"
              viewBox={`0 0 ${W} ${H}`}
              role="img"
              aria-label={`全站${TABS.find((t) => t.id === tab)?.label}实时走势`}
            >
              <defs>
                <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stopColor={accentColor} stopOpacity="0.22" />
                  <stop offset="85%" stopColor={accentColor} stopOpacity="0.03" />
                  <stop offset="100%" stopColor={accentColor} stopOpacity="0.0" />
                </linearGradient>
              </defs>

              {/* Horizontal grid & right Y-axis labels */}
              {yTicks.map((tk, i) => {
                const y = yOf(tk);
                return (
                  <g key={i}>
                    <line
                      x1={padL}
                      y1={y}
                      x2={W - padR}
                      y2={y}
                      stroke="var(--border)"
                      strokeWidth="1"
                      strokeDasharray={i === 0 ? undefined : '2.5,3'}
                    />
                    <text
                      x={W - padR + 6}
                      y={y + 3.5}
                      fill="var(--muted)"
                      fontSize="10"
                      fontFamily="var(--font-mono)"
                    >
                      {formatVal(tk)}
                    </text>
                  </g>
                );
              })}

              {/* Baseline dashed reference */}
              {baselineVal !== null && baselineVal >= scale.min && baselineVal <= scale.max && (
                <line
                  x1={padL}
                  y1={yOf(baselineVal)}
                  x2={W - padR}
                  y2={yOf(baselineVal)}
                  stroke={accentColor}
                  strokeWidth="1"
                  strokeDasharray="4,3"
                  opacity="0.45"
                />
              )}

              {/* Muted null-gap markers (e.g. V1 buckets before V2 cache capture) */}
              {series.map((pt, idx) =>
                !pt.valid ? (
                  <circle
                    key={`null-${idx}`}
                    cx={xOf(idx)}
                    cy={padT + plotH - 4}
                    r="2.2"
                    fill="var(--bg-card)"
                    stroke="var(--muted-light)"
                    strokeWidth="1.1"
                    opacity="0.7"
                  />
                ) : null,
              )}

              {/* Smooth spline area & curve segments */}
              {segments.map((seg, sIdx) => (
                <g key={`seg-${sIdx}`}>
                  {seg.length >= 2 && (
                    <>
                      <path d={buildSplineAreaPath(seg, padT + plotH)} fill={`url(#${gradId})`} />
                      <path
                        d={buildSplinePath(seg)}
                        fill="none"
                        stroke={accentColor}
                        strokeWidth="2.1"
                        strokeLinecap="round"
                        strokeLinejoin="round"
                      />
                    </>
                  )}
                  {seg.length === 1 && (
                    <>
                      <circle cx={seg[0].x} cy={seg[0].y} r="6" fill={accentColor} opacity="0.16" />
                      <circle
                        cx={seg[0].x}
                        cy={seg[0].y}
                        r="3.2"
                        fill={accentColor}
                        stroke="var(--bg-card)"
                        strokeWidth="1.4"
                      />
                    </>
                  )}
                </g>
              ))}

              {/* Active end-point glow when not hovering */}
              {hoverIdx === null && segments.length > 0 && (() => {
                const lastSeg = segments[segments.length - 1];
                const last = lastSeg[lastSeg.length - 1];
                return (
                  <g>
                    <circle cx={last.x} cy={last.y} r="6.5" fill={accentColor} opacity="0.18" />
                    <circle cx={last.x} cy={last.y} r="3.2" fill={accentColor} stroke="var(--bg-card)" strokeWidth="1.5" />
                  </g>
                );
              })()}

              {/* Hover hairline & glowing dot */}
              {hoverIdx !== null && series[hoverIdx] && (
                <g>
                  <line
                    x1={xOf(hoverIdx)}
                    y1={padT}
                    x2={xOf(hoverIdx)}
                    y2={padT + plotH}
                    stroke="var(--ink-2)"
                    strokeWidth="1"
                    strokeDasharray="3,2.5"
                    opacity="0.45"
                  />
                  {series[hoverIdx].valid && series[hoverIdx].val !== null && (
                    <>
                      <circle
                        cx={xOf(hoverIdx)}
                        cy={yOf(series[hoverIdx].val as number)}
                        r="7"
                        fill={accentColor}
                        opacity="0.2"
                      />
                      <circle
                        cx={xOf(hoverIdx)}
                        cy={yOf(series[hoverIdx].val as number)}
                        r="3.6"
                        fill={accentColor}
                        stroke="var(--bg-card)"
                        strokeWidth="1.6"
                      />
                    </>
                  )}
                </g>
              )}

              {/* Bottom X-axis time ticks (first, middle, last) */}
              {count >= 2 &&
                Array.from(new Set([0, Math.floor((count - 1) / 2), count - 1])).map((idx) => (
                  <text
                    key={`xt-${idx}`}
                    x={xOf(idx)}
                    y={H - 5}
                    textAnchor={idx === 0 ? 'start' : idx === count - 1 ? 'end' : 'middle'}
                    fill="var(--muted)"
                    fontSize="9.5"
                    fontFamily="var(--font-mono)"
                  >
                    {formatShortTime(series[idx].ts)}
                  </text>
                ))}

              {/* Invisible interactive hit columns */}
              {series.map((_, idx) => {
                const cx = xOf(idx);
                const hitW = count <= 1 ? plotW : stepX;
                return (
                  <rect
                    key={`hit-${idx}`}
                    x={Math.max(padL, cx - hitW / 2)}
                    y={padT}
                    width={hitW}
                    height={plotH}
                    fill="transparent"
                    style={{ cursor: 'pointer' }}
                    onMouseEnter={() => setHoverIdx(idx)}
                    onClick={() => onOpenPlatformTrend(activeTrendMetric)}
                  />
                );
              })}
            </svg>
          )}
        </div>
      </div>
    </section>
  );
}
