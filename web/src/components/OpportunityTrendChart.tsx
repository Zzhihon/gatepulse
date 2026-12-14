import { useMemo, useRef, useState } from 'react';
import { RefreshCw, X } from 'lucide-react';
import type {
  OpportunityItem,
  OpportunityTrendPoint,
  OpportunityTrendRange,
  OpportunityTrendResponse,
} from '../types/api';
import {
  formatBucketLabel,
  formatBucketWindow,
  formatLatencyMs,
  formatPct,
  formatTokensShort,
  formatUSD,
  formatWaitAxis,
  formatWaitDuration,
} from '../utils/format';
import {
  buildSplineAreaPath,
  buildSplinePath,
  computeNiceScale,
  roundedTopBarPath,
  type Point2D,
} from '../utils/spline';

interface OpportunityTrendChartProps {
  opportunity: OpportunityItem;
  trend: OpportunityTrendResponse | null;
  range: OpportunityTrendRange;
  loading: boolean;
  error: string;
  selectedIdx: number | null;
  onRangeChange: (r: OpportunityTrendRange) => void;
  onSelectPoint: (idx: number | null) => void;
}

const OPP_RANGES: OpportunityTrendRange[] = ['6h', '24h', '7d'];

export function OpportunityTrendChart({
  opportunity,
  trend,
  range,
  loading,
  error,
  selectedIdx,
  onRangeChange,
  onSelectPoint,
}: OpportunityTrendChartProps) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const [hudLeft, setHudLeft] = useState<number>(16);
  const stageRef = useRef<HTMLDivElement | null>(null);

  const points = trend?.points ?? [];
  const isCache = opportunity.kind === 'cache_truth';
  const isCost = opportunity.kind === 'hedge_sunk_cost';
  const tone: 'jade' | 'cobalt' | 'amber' = isCache ? 'jade' : isCost ? 'cobalt' : 'amber';
  const metricLabel = isCache ? '实测缓存命中率' : isCost ? '对冲沉没成本' : '串行空等耗时';

  const validIndices = useMemo(() => {
    const out: number[] = [];
    for (let i = 0; i < points.length; i++) {
      if (!isCache || points[i].has_cache_data) out.push(i);
    }
    return out;
  }, [points, isCache]);

  const valueOf = (p: OpportunityTrendPoint): number => {
    if (isCache) return p.cache_hit_ratio;
    if (isCost) return p.sunk_cost_usd;
    return p.wasted_wait_ms;
  };

  const formatVal = (v: number): string => {
    if (isCache) return formatPct(v, 1);
    if (isCost) return formatUSD(v);
    return formatWaitDuration(v);
  };

  const formatAxisVal = (v: number): string => {
    if (isCache) return formatPct(v, 0);
    if (isCost) return formatUSD(v);
    return formatWaitAxis(v);
  };

  const stats = useMemo(() => {
    if (validIndices.length === 0) {
      return { avg: null as number | null, max: null as number | null, total: 0, totalReqs: 0 };
    }
    let sum = 0;
    let max = -Infinity;
    let totalReqs = 0;
    for (const i of validIndices) {
      const v = valueOf(points[i]);
      sum += v;
      if (v > max) max = v;
      totalReqs += points[i].requests;
    }
    return {
      avg: sum / validIndices.length,
      max,
      total: sum,
      totalReqs,
    };
  }, [points, validIndices, isCache, isCost]);

  const handleHover = (idx: number, cxRatio: number) => {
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

  const hovered = hoverIdx !== null && points[hoverIdx] ? points[hoverIdx] : null;
  const selectedPt = selectedIdx !== null && points[selectedIdx] ? points[selectedIdx] : null;
  const peerBestRatio = isCache && opportunity.model_best_cache_ratio > 0 ? opportunity.model_best_cache_ratio : 0;

  return (
    <section className={`panel chart-panel chart-compact opp-chart-${tone}`}>
      <div className="chart-toolbar chart-toolbar-compact">
        <div className="seg-group seg-compact" role="group" aria-label="优化趋势时间跨度">
          {OPP_RANGES.map((r) => (
            <button
              key={r}
              type="button"
              className={`seg-btn ${range === r ? 'active' : ''}`}
              onClick={() => onRangeChange(r)}
            >
              {r}
            </button>
          ))}
        </div>

        <div className="opp-chart-meta">
          <span className={`badge badge-${tone === 'jade' ? 'ok' : tone === 'cobalt' ? 'cobalt' : 'warn'}`}>
            {metricLabel}
          </span>
          {selectedPt && (
            <button
              type="button"
              className="btn btn-sm opp-clear-slice-btn"
              onClick={() => onSelectPoint(null)}
              title="清除时段筛选，恢复查看全窗口样本"
            >
              <span>时段 {formatBucketWindow(selectedPt.ts, trend?.interval_seconds ?? 3600, range)}</span>
              <X size={11} />
            </button>
          )}
        </div>
      </div>

      {/* Inline Stats + Legend Strip */}
      <div className="chart-stats-strip chart-stats-compact">
        {!loading && !error && validIndices.length > 0 && (
          <div className="chart-stats-pills">
            <div className="chart-stat-pill">
              <span className="chart-stat-k">{isCache ? '窗口均值' : '窗口累计'}</span>
              <span className={`chart-stat-v mono tone-text-${tone === 'cobalt' ? 'cobalt' : tone}`}>
                {isCache
                  ? stats.avg !== null
                    ? formatVal(stats.avg)
                    : '—'
                  : formatVal(stats.total)}
              </span>
            </div>
            <div className="chart-stat-pill">
              <span className="chart-stat-k">单段峰值</span>
              <span className="chart-stat-v mono">
                {stats.max !== null ? formatVal(stats.max) : '—'}
              </span>
            </div>
            {peerBestRatio > 0 && (
              <div className="chart-stat-pill">
                <span className="chart-stat-k">同模型最优</span>
                <span className="chart-stat-v mono text-cobalt">{formatPct(peerBestRatio, 1)}</span>
              </div>
            )}
          </div>
        )}

        <div className="chart-legend chart-legend-compact">
          <span>
            <i className={`legend-dot-pill tone-${tone}`} />
            {metricLabel}
          </span>
          {peerBestRatio > 0 && (
            <span>
              <i className="legend-line line-base" />
              同模型最优 ({formatPct(peerBestRatio, 1)})
            </span>
          )}
          <span>
            <i className="legend-swatch sw-stone" />
            {isCache ? '样本请求量' : '触发次数'}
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
            <span>正在加载 {range} 效能趋势…</span>
          </div>
        ) : error ? (
          <div className="chart-state-box chart-state-compact text-crit">
            <span>趋势数据加载失败：{error}</span>
          </div>
        ) : points.length === 0 || validIndices.length === 0 ? (
          <div className="chart-state-box chart-state-compact">
            <strong>该时间跨度（{range}）内暂无效能聚合数据</strong>
            <span className="text-muted">可切换 24h 或 7d 查看更宽区间，或直接查看下方请求样本瀑布。</span>
          </div>
        ) : (
          <>
            <OpportunityTrendSvg
              points={points}
              isCache={isCache}
              isCost={isCost}
              tone={tone}
              range={range}
              peerBestRatio={peerBestRatio}
              hoverIdx={hoverIdx}
              selectedIdx={selectedIdx}
              valueOf={valueOf}
              formatAxisVal={formatAxisVal}
              onHover={handleHover}
              onSelect={(idx) => onSelectPoint(selectedIdx === idx ? null : idx)}
            />

            {hovered && (
              <div className="trend-hud trend-hud-compact" style={{ left: hudLeft, top: 10 }}>
                <div className="hud-head">
                  <span className="hud-head-left">
                    <i className={`hud-dot tone-${!isCache || hovered.has_cache_data ? tone : 'muted'}`} />
                    <span className="mono">
                      {formatBucketWindow(hovered.ts, trend?.interval_seconds ?? 3600, range)}
                    </span>
                  </span>
                  <span className="hud-reqs mono">{hovered.requests.toLocaleString()} 次</span>
                </div>

                <div className="hud-rows">
                  {isCache && !hovered.has_cache_data ? (
                    <div className="hud-gap-note">该时段无缓存样本（已跳过曲线绘制）</div>
                  ) : (
                    <div>
                      <span className="hud-k">{metricLabel}</span>
                      <span className={`hud-v mono tone-text-${tone}`}>
                        {formatVal(valueOf(hovered))}
                      </span>
                    </div>
                  )}
                  {isCache && hovered.has_cache_data && (
                    <>
                      <div>
                        <span className="hud-k">缓存缺口 Token</span>
                        <span className="hud-v mono">{formatTokensShort(hovered.cache_gap_tokens)}</span>
                      </div>
                      {hovered.failover_gap_tokens > 0 && (
                        <div>
                          <span className="hud-k">其中切流撕裂</span>
                          <span className="hud-v mono text-warn">
                            {formatTokensShort(hovered.failover_gap_tokens)}
                          </span>
                        </div>
                      )}
                      {hovered.avg_ttft_ms > 0 && (
                        <div>
                          <span className="hud-k">平均首字 (TTFT)</span>
                          <span className="hud-v mono">{formatLatencyMs(hovered.avg_ttft_ms)}</span>
                        </div>
                      )}
                    </>
                  )}
                  {!isCache && (
                    <div>
                      <span className="hud-k">触发尝试 / 请求</span>
                      <span className="hud-v mono">
                        {hovered.attempts.toLocaleString()} / {hovered.requests.toLocaleString()}
                      </span>
                    </div>
                  )}
                  {!isCache && hovered.sunk_cost_usd > 0 && (
                    <div>
                      <span className="hud-k">沉没上游费</span>
                      <span className="hud-v mono text-cobalt">{formatUSD(hovered.sunk_cost_usd)}</span>
                    </div>
                  )}
                </div>
                <div className="hud-cta">点击此时间段筛选下方请求样本与瀑布 ›</div>
              </div>
            )}
          </>
        )}
      </div>

      <div className="chart-footer-bar chart-footer-compact">
        <span className="click-cue">
          点击任意时间点可联动筛选下方请求样本；点击样本行展开单请求尝试瀑布
        </span>
      </div>
    </section>
  );
}

interface OpportunityTrendSvgProps {
  points: OpportunityTrendPoint[];
  isCache: boolean;
  isCost: boolean;
  tone: 'jade' | 'cobalt' | 'amber';
  range: OpportunityTrendRange;
  peerBestRatio: number;
  hoverIdx: number | null;
  selectedIdx: number | null;
  valueOf: (p: OpportunityTrendPoint) => number;
  formatAxisVal: (v: number) => string;
  onHover: (idx: number, cxRatio: number) => void;
  onSelect: (idx: number) => void;
}

function OpportunityTrendSvg({
  points,
  isCache,
  isCost,
  tone,
  range,
  peerBestRatio,
  hoverIdx,
  selectedIdx,
  valueOf,
  formatAxisVal,
  onHover,
  onSelect,
}: OpportunityTrendSvgProps) {
  const W = 820;
  const H = 258;
  const padL = 12;
  const padR = 68;
  const topY = 18;
  const mainH = 154;
  const volGap = 22;
  const volTop = topY + mainH + volGap;
  const volH = 42;
  const plotW = W - padL - padR;

  const validFlags = points.map((p) => !isCache || p.has_cache_data);
  const rawVals: number[] = [];
  for (let i = 0; i < points.length; i++) {
    if (!validFlags[i]) continue;
    const v = valueOf(points[i]);
    if (Number.isFinite(v)) rawVals.push(v);
  }
  if (peerBestRatio > 0) rawVals.push(peerBestRatio);

  const scale = computeNiceScale(rawVals, isCache ? 'ratio' : isCost ? 'usd' : 'latency', 4);
  const minY = scale.min;
  const maxY = scale.max;
  const ySpan = Math.max(0.0001, maxY - minY);
  const yOf = (v: number) => {
    const clamped = Math.max(minY, Math.min(maxY, Number.isFinite(v) ? v : minY));
    return topY + mainH - ((clamped - minY) / ySpan) * mainH;
  };

  const count = points.length;
  const stepX = plotW / Math.max(1, count);
  const xOf = (idx: number) => (count === 1 ? padL + plotW / 2 : padL + idx * stepX + stepX / 2);
  const barW = Math.max(5, Math.min(26, stepX * 0.52));
  const maxVol = Math.max(1, ...points.map((p) => (isCache ? p.requests : Math.max(p.attempts, p.requests))));

  const lineStroke =
    tone === 'jade' ? 'var(--jade)' : tone === 'cobalt' ? 'var(--cobalt)' : 'var(--amber)';
  const gradId = `oppTrendGrad-${tone}`;

  const segments: Point2D[][] = [];
  let curSeg: Point2D[] = [];
  for (let i = 0; i < count; i++) {
    if (validFlags[i]) {
      curSeg.push({ x: xOf(i), y: yOf(valueOf(points[i])) });
    } else if (curSeg.length > 0) {
      segments.push(curSeg);
      curSeg = [];
    }
  }
  if (curSeg.length > 0) segments.push(curSeg);

  const showPeerBest = peerBestRatio > 0 && peerBestRatio >= minY && peerBestRatio <= maxY;
  const bestY = yOf(peerBestRatio);
  const bestTagY = Math.max(topY + 2, Math.min(topY + mainH - 17, bestY - 9));
  const labelEvery = count > 28 ? 5 : count > 18 ? 4 : count > 10 ? 3 : count > 6 ? 2 : 1;

  return (
    <svg className="trend-svg" viewBox={`0 0 ${W} ${H}`} role="img" aria-label="效能机会趋势图">
      <defs>
        <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor={lineStroke} stopOpacity="0.22" />
          <stop offset="65%" stopColor={lineStroke} stopOpacity="0.05" />
          <stop offset="100%" stopColor={lineStroke} stopOpacity="0.0" />
        </linearGradient>
      </defs>

      {/* Horizontal gridlines + right Y-axis labels */}
      {scale.ticks.map((val, i) => {
        const y = yOf(val);
        const overlapsRef = showPeerBest && Math.abs(y - (bestTagY + 8.5)) < 15;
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
            {!overlapsRef && (
              <text
                x={W - padR + 8}
                y={y + 3.5}
                fill="var(--muted)"
                fontSize="10.5"
                fontFamily="var(--font-mono)"
              >
                {formatAxisVal(val)}
              </text>
            )}
          </g>
        );
      })}

      {/* Dashed Peer-Best Reference Line for Cache Truth */}
      {showPeerBest && (
        <g>
          <line
            x1={padL}
            y1={bestY}
            x2={W - padR}
            y2={bestY}
            stroke="var(--cobalt)"
            strokeWidth="1.35"
            strokeDasharray="5,4"
            opacity="0.82"
          />
          <rect x={W - padR + 4} y={bestTagY} width="62" height="17" rx="4.5" fill="var(--cobalt)" />
          <text
            x={W - padR + 35}
            y={bestTagY + 12}
            textAnchor="middle"
            fill="#FFFFFF"
            fontSize="9.5"
            fontWeight="700"
            fontFamily="var(--font-mono)"
          >
            最优 {formatPct(peerBestRatio, 0)}
          </text>
        </g>
      )}

      {/* Smooth monotone cubic area + curve */}
      {segments.map((seg, sIdx) => (
        <g key={`opp-seg-${sIdx}`}>
          {seg.length >= 2 && (
            <>
              <path d={buildSplineAreaPath(seg, topY + mainH)} fill={`url(#${gradId})`} />
              <path
                d={buildSplinePath(seg)}
                fill="none"
                stroke={lineStroke}
                strokeWidth="2.4"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </>
          )}
        </g>
      ))}

      {/* Volume Sub-Chart Frame */}
      <line x1={padL} y1={volTop - 16} x2={W - padR} y2={volTop - 16} stroke="var(--border)" strokeWidth="1" />
      <text x={padL} y={volTop - 5} fill="var(--muted)" fontSize="10" fontWeight="600">
        {isCache ? '各时段大上下文样本量（与上方缓存曲线对齐）' : '各时段触发尝试量（与上方损耗曲线对齐）'}
      </text>
      <line
        x1={padL}
        y1={volTop + volH}
        x2={W - padR}
        y2={volTop + volH}
        stroke="var(--border-strong)"
        strokeWidth="1"
      />
      <text x={W - padR + 8} y={volTop + 10} fill="var(--muted)" fontSize="10" fontFamily="var(--font-mono)">
        {maxVol.toLocaleString()}
      </text>
      <text x={W - padR + 8} y={volTop + volH} fill="var(--muted)" fontSize="10" fontFamily="var(--font-mono)">
        0
      </text>

      {/* Interactive Time Buckets */}
      {points.map((p, idx) => {
        const cx = xOf(idx);
        const isValid = validFlags[idx];
        const cy = isValid ? yOf(valueOf(p)) : topY + mainH - 8;
        const x0 = count === 1 ? padL : padL + idx * stepX;
        const colW = count === 1 ? plotW : stepX;
        const isSel = selectedIdx === idx;
        const isHov = hoverIdx === idx;
        const vol = isCache ? p.requests : Math.max(p.attempts, p.requests);
        const barH = vol > 0 ? Math.max(4, (vol / maxVol) * (volH - 4)) : 0;
        const showDot = !isValid || isSel || isHov || count <= 14;

        const isFirst = idx === 0;
        const isLast = idx === count - 1;
        const isWideLabel = range === '7d';
        const minEdgeGap = isWideLabel ? 104 : 54;
        const firstAnchorX = Math.max(padL, xOf(0) - barW / 2);
        const lastAnchorX = Math.min(W - padR, xOf(count - 1) + barW / 2);
        const showLabel =
          isFirst ||
          isLast ||
          (idx % labelEvery === 0 && cx - firstAnchorX >= minEdgeGap && lastAnchorX - cx >= minEdgeGap);
        const anchor: 'start' | 'middle' | 'end' =
          count === 1 ? 'middle' : isFirst ? 'start' : isLast ? 'end' : 'middle';
        const labelX = count === 1 ? cx : isFirst ? firstAnchorX : isLast ? lastAnchorX : cx;

        return (
          <g
            key={`${p.ts}-${idx}`}
            className="bucket-hit"
            onMouseEnter={() => onHover(idx, cx / W)}
            onMouseMove={() => onHover(idx, cx / W)}
            onClick={() => onSelect(idx)}
          >
            {(isSel || isHov) && (
              <line
                x1={cx}
                y1={topY}
                x2={cx}
                y2={volTop + volH}
                stroke={isSel ? 'var(--cobalt)' : lineStroke}
                strokeWidth="1.1"
                strokeDasharray="3,3"
                opacity={isSel ? '0.88' : '0.62'}
              />
            )}

            <rect x={x0} y={topY} width={colW} height={volTop + volH - topY} fill="transparent" />

            {(isSel || isHov) && (
              <circle
                cx={cx}
                cy={cy}
                r={isValid ? 10 : 6.5}
                fill={isValid ? (isSel ? 'var(--cobalt)' : lineStroke) : 'var(--muted)'}
                opacity="0.18"
              />
            )}

            {showDot &&
              (isValid ? (
                <circle
                  cx={cx}
                  cy={cy}
                  r={isSel ? 5 : isHov || count === 1 ? 4.4 : 3}
                  fill={isSel ? 'var(--cobalt)' : lineStroke}
                  stroke="var(--bg-card)"
                  strokeWidth="1.7"
                />
              ) : (
                <circle
                  cx={cx}
                  cy={cy}
                  r={isHov || isSel ? 3.5 : 2.5}
                  fill="var(--bg-card)"
                  stroke="var(--muted-light)"
                  strokeWidth="1.3"
                />
              ))}

            {barH > 0 && (
              <path
                d={roundedTopBarPath(cx - barW / 2, volTop + volH - barH, barW, barH, 3.5)}
                fill={isSel ? 'var(--cobalt)' : isHov ? 'var(--vol-bar-hover)' : 'var(--vol-bar)'}
                opacity={isSel ? '0.78' : '0.95'}
              />
            )}

            {showLabel && (
              <text
                x={labelX}
                y={H - 6}
                textAnchor={anchor}
                fill={isHov || isSel ? 'var(--ink)' : 'var(--muted)'}
                fontSize="10"
                fontWeight={isHov || isSel ? '700' : '400'}
                fontFamily="var(--font-mono)"
              >
                {formatBucketLabel(p.ts, range)}
              </text>
            )}
          </g>
        );
      })}
    </svg>
  );
}
