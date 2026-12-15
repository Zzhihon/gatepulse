import { ChevronRight } from 'lucide-react';
import type { BusinessHealth, KlineMetric, OverviewResponse } from '../types/api';
import {
  formatCredits,
  formatLatencyMs,
  formatPct,
  formatRPM,
  formatRPMValue,
  formatSignedPP,
  parseCredits,
} from '../utils/format';
import { buildSplineAreaPath, buildSplinePath, type Point2D } from '../utils/spline';

interface HealthStripProps {
  health?: BusinessHealth;
  kpis: OverviewResponse['kpis'];
  onOpenPlatformTrend: (metric: KlineMetric) => void;
}

interface MicroSparklineProps {
  values?: (number | null)[];
  color: string;
  gradId: string;
  ignoreNonPositive?: boolean;
}

function MicroSparkline({ values, color, gradId, ignoreNonPositive = false }: MicroSparklineProps) {
  if (!values || values.length < 2) return null;

  const indexed: Array<{ idx: number; val: number }> = [];
  for (let i = 0; i < values.length; i++) {
    const v = values[i];
    if (typeof v === 'number' && Number.isFinite(v) && (!ignoreNonPositive || v > 0)) {
      indexed.push({ idx: i, val: v });
    }
  }
  if (indexed.length < 2) return null;

  const W = 70;
  const H = 28;
  const padX = 3;
  const padY = 4;
  const minVal = Math.min(...indexed.map((p) => p.val));
  const maxVal = Math.max(...indexed.map((p) => p.val));
  const span = maxVal - minVal;
  const totalSlots = Math.max(1, values.length - 1);

  const toPoint = (idx: number, val: number): Point2D => {
    const x = padX + (idx / totalSlots) * (W - padX * 2);
    const norm = span < 1e-6 ? 0.5 : (val - minVal) / span;
    const y = H - padY - norm * (H - padY * 2);
    return { x, y };
  };

  // Split into contiguous valid runs so null V1 gaps never draw false cliffs
  const segments: Point2D[][] = [];
  let current: Point2D[] = [];
  for (let i = 0; i < values.length; i++) {
    const v = values[i];
    const ok = typeof v === 'number' && Number.isFinite(v) && (!ignoreNonPositive || v > 0);
    if (ok) {
      current.push(toPoint(i, v));
    } else if (current.length > 0) {
      segments.push(current);
      current = [];
    }
  }
  if (current.length > 0) segments.push(current);

  const lastSeg = segments[segments.length - 1];
  const lastPt = lastSeg?.[lastSeg.length - 1];

  return (
    <svg
      className="vital-spark"
      viewBox={`0 0 ${W} ${H}`}
      width={W}
      height={H}
      aria-hidden="true"
    >
      <defs>
        <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor={color} stopOpacity="0.24" />
          <stop offset="100%" stopColor={color} stopOpacity="0.01" />
        </linearGradient>
      </defs>
      {segments.map((seg, sIdx) => (
        <g key={sIdx}>
          {seg.length >= 2 && (
            <>
              <path d={buildSplineAreaPath(seg, H - 1)} fill={`url(#${gradId})`} />
              <path
                d={buildSplinePath(seg)}
                fill="none"
                stroke={color}
                strokeWidth="1.8"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </>
          )}
        </g>
      ))}
      {lastPt && (
        <>
          <circle cx={lastPt.x} cy={lastPt.y} r="4" fill={color} opacity="0.22" />
          <circle cx={lastPt.x} cy={lastPt.y} r="2.2" fill={color} stroke="var(--bg-card)" strokeWidth="1" />
        </>
      )}
    </svg>
  );
}

export function HealthStrip({ health, kpis, onOpenPlatformTrend }: HealthStripProps) {
  const sparklines = health?.sparklines;

  const hasCacheData =
    health?.has_cache_data ??
    Boolean(health && (health.cache_hit_ratio > 0 || health.cache_hit_baseline_ratio > 0));

  const cacheRatio = health?.cache_hit_ratio ?? 0;
  const cacheBase = health?.cache_hit_baseline_ratio ?? 0;
  const cacheDelta = cacheRatio - cacheBase;
  const cacheStatus: 'ok' | 'warn' | 'crit' | 'neutral' = !hasCacheData
    ? 'neutral'
    : cacheRatio < 0.55 || cacheDelta <= -0.15
      ? 'crit'
      : cacheRatio < 0.72 || cacheDelta <= -0.08
        ? 'warn'
        : 'ok';
  const cacheBadge = !hasCacheData
    ? '待 V2 采集'
    : cacheStatus === 'crit'
      ? '命中偏低'
      : cacheStatus === 'warn'
        ? '较基线走低'
        : '命中健康';
  const cacheSparkColor =
    cacheStatus === 'crit' ? 'var(--vermilion)' : cacheStatus === 'warn' ? 'var(--amber)' : 'var(--jade)';
  const hasCacheSpark = Boolean(
    sparklines?.cache_hit && sparklines.cache_hit.filter((v) => typeof v === 'number' && Number.isFinite(v)).length >= 2,
  );

  const hasTTFT = health?.has_ttft_data ?? Boolean(health && health.p95_ttft_ms > 0);
  const primaryLatMs = hasTTFT && (health?.p95_ttft_ms ?? 0) > 0
    ? (health?.p95_ttft_ms ?? 0)
    : (health?.p95_latency_ms ?? 0);
  const latLabel = hasTTFT && (health?.p95_ttft_ms ?? 0) > 0 ? 'P95 首字' : 'P95 总耗时';
  const latStatus: 'ok' | 'warn' | 'crit' | 'neutral' = primaryLatMs <= 0
    ? 'neutral'
    : (hasTTFT ? primaryLatMs >= 5000 : primaryLatMs >= 20000)
      ? 'crit'
      : (hasTTFT ? primaryLatMs >= 2500 : primaryLatMs >= 10000)
        ? 'warn'
        : 'ok';
  const latBadge = primaryLatMs <= 0
    ? '暂无样本'
    : latStatus === 'crit'
      ? '响应偏慢'
      : latStatus === 'warn'
        ? '局部偏慢'
        : '响应流畅';
  const latSparkColor = latStatus === 'crit' ? 'var(--vermilion)' : 'var(--amber)';
  const hasLatSpark = Boolean(
    sparklines?.p95_ttft_ms && sparklines.p95_ttft_ms.filter((v) => typeof v === 'number' && Number.isFinite(v) && v > 0).length >= 2,
  );

  const succRatio = health?.success_ratio ?? (kpis.requests_5m > 0 ? (kpis.requests_5m - kpis.failed_5m) / kpis.requests_5m : 1);
  const succBase = health?.success_baseline_ratio ?? succRatio;
  const succDelta = succRatio - succBase;
  const rescued5m = health?.rescued_count_5m ?? kpis.rescued_5m;
  const succStatus: 'ok' | 'warn' | 'crit' =
    kpis.requests_5m === 0
      ? 'ok'
      : succRatio < 0.90
        ? 'crit'
        : succRatio < 0.97
          ? 'warn'
          : 'ok';
  const succBadge = succStatus === 'crit' ? '成功率告警' : succStatus === 'warn' ? '略有波动' : '大盘可控';
  const succSparkColor =
    succStatus === 'crit' ? 'var(--vermilion)' : succStatus === 'warn' ? 'var(--amber)' : 'var(--cobalt)';
  const hasSuccSpark = Boolean(
    sparklines?.success_ratio && sparklines.success_ratio.filter((v) => typeof v === 'number' && Number.isFinite(v)).length >= 2,
  );

  const rpm5m = health?.rpm_5m ?? (kpis.requests_5m > 0 ? Math.round((kpis.requests_5m / 5) * 10) / 10 : 0);
  const rpmBase = health?.rpm_baseline ?? 0;
  const rpmPeak = health?.rpm_peak_5m ?? rpm5m;
  const rpmRatio = rpmBase > 0 ? (rpm5m - rpmBase) / rpmBase : 0;
  const rpmStatus: 'ok' | 'warn' | 'crit' | 'neutral' =
    rpm5m <= 0 ? 'neutral' : rpmBase >= 5 && rpmRatio >= 0.8 ? 'warn' : 'ok';
  const rpmBadge =
    rpm5m <= 0
      ? '暂无流量'
      : rpmBase > 0
        ? `较基线 ${rpmRatio >= 0 ? '+' : ''}${Math.round(rpmRatio * 100)}%`
        : `峰值 ${formatRPMValue(rpmPeak)}`;
  const rpmSparkColor = rpmStatus === 'warn' ? 'var(--amber)' : 'var(--cobalt)';
  const hasRpmSpark = Boolean(
    sparklines?.rpm && sparklines.rpm.filter((v) => typeof v === 'number' && Number.isFinite(v)).length >= 2,
  );

  const intrRatio = health?.interrupted_ratio ?? 0;
  const emptyRatio = health?.empty_output_ratio ?? 0;
  const streamIssueRatio = intrRatio + emptyRatio;
  const streamStatus: 'ok' | 'warn' | 'crit' =
    streamIssueRatio >= 0.03 ? 'crit' : streamIssueRatio >= 0.008 ? 'warn' : 'ok';
  const streamBadge = streamStatus === 'crit' ? '断流偏高' : streamStatus === 'warn' ? '略有抬头' : '输出稳定';

  const supCredits = parseCredits(health?.supplier_credits_5m);
  const cliCredits = parseCredits(health?.client_credits_5m);
  const wastedCredits = parseCredits(health?.wasted_fail_credits_5m);
  const isSubscriptionBillingPrimary = supCredits <= 0 && cliCredits > 0;
  const spendDenom = supCredits > 0 ? supCredits : cliCredits;
  const wasteShare = spendDenom > 0 ? wastedCredits / spendDenom : 0;
  const affectedUsers = health?.affected_users_5m ?? 0;
  const costStatus: 'ok' | 'warn' | 'crit' =
    wasteShare >= 0.15 ? 'crit' : wasteShare >= 0.05 || wastedCredits >= 5 ? 'warn' : 'ok';
  const costBadge =
    wastedCredits > 0 ? `损耗 ${formatCredits(health?.wasted_fail_credits_5m)} Cr` : '损耗极低';

  return (
    <section className="health-strip" aria-label="核心经营与体验健康指标">
      {/* 1. Prompt Cache Hit Rate */}
      <button
        type="button"
        className={`vital-card st-${cacheStatus} is-clickable`}
        onClick={() => onOpenPlatformTrend('cache')}
        title="点击查看全站缓存命中率趋势"
      >
        <div className="vital-top">
          <span className="vital-label">缓存命中率</span>
          <span className={`badge badge-${cacheStatus}`}>{cacheBadge}</span>
        </div>
        <div className="vital-mid">
          <span className={`vital-value ${hasCacheData ? cacheStatus : 'muted'}`}>
            {hasCacheData ? formatPct(cacheRatio, 1) : '—'}
          </span>
          <div className="vital-mid-right">
            {hasCacheSpark ? (
              <MicroSparkline
                values={sparklines?.cache_hit}
                color={cacheSparkColor}
                gradId="microSparkCache"
              />
            ) : (
              <span className="vital-drill">
                趋势 <ChevronRight size={13} />
              </span>
            )}
          </div>
        </div>
        <div className="vital-foot">
          <span className={`vital-delta ${hasCacheData && cacheDelta < -0.05 ? 'text-crit' : 'text-muted'}`}>
            {hasCacheData ? `较基线 ${formatSignedPP(cacheDelta, 1)}` : '当前为 V1 遥测'}
          </span>
          <span className="vital-note">
            {hasCacheData ? `30m 基线 ${formatPct(cacheBase, 1)}` : '升级 traffic_v2 后自动采集'}
          </span>
        </div>
      </button>

      {/* 2. First-Token Latency & TPS */}
      <button
        type="button"
        className={`vital-card st-${latStatus} is-clickable`}
        onClick={() => onOpenPlatformTrend('latency')}
        title="点击查看全站时延趋势"
      >
        <div className="vital-top">
          <span className="vital-label">首字时延与均速</span>
          <span className={`badge badge-${latStatus}`}>{latBadge}</span>
        </div>
        <div className="vital-mid">
          <span className={`vital-value ${latStatus === 'neutral' ? 'muted' : latStatus}`}>
            {formatLatencyMs(primaryLatMs)}
          </span>
          <div className="vital-mid-right">
            {hasLatSpark ? (
              <MicroSparkline
                values={sparklines?.p95_ttft_ms}
                color={latSparkColor}
                gradId="microSparkLat"
                ignoreNonPositive
              />
            ) : (
              <span className="vital-drill">
                趋势 <ChevronRight size={13} />
              </span>
            )}
          </div>
        </div>
        <div className="vital-foot">
          <span className="vital-delta mono">
            {(health?.avg_tps ?? 0) > 0 ? `${health!.avg_tps.toFixed(1)} tok/s` : latLabel}
          </span>
          <span className="vital-note">
            {hasTTFT && (health?.p50_ttft_ms ?? 0) > 0
              ? `P50 ${formatLatencyMs(health!.p50_ttft_ms)} · 总 ${formatLatencyMs(health!.p95_latency_ms)}`
              : `${latLabel} · 近 5m`}
          </span>
        </div>
      </button>

      {/* 3. Overall Request Success Rate */}
      <button
        type="button"
        className={`vital-card st-${succStatus} is-clickable`}
        onClick={() => onOpenPlatformTrend('failure')}
        title={`30m 基线 ${formatPct(succBase, 1)}（较基线 ${formatSignedPP(succDelta, 1)}）· 点击查看全站趋势`}
      >
        <div className="vital-top">
          <span className="vital-label">请求成功率</span>
          <span className={`badge badge-${succStatus}`}>{succBadge}</span>
        </div>
        <div className="vital-mid">
          <span className={`vital-value ${succStatus}`}>
            {kpis.requests_5m > 0 ? formatPct(succRatio, 1) : '100.0%'}
          </span>
          <div className="vital-mid-right">
            {hasSuccSpark ? (
              <MicroSparkline
                values={sparklines?.success_ratio}
                color={succSparkColor}
                gradId="microSparkSucc"
              />
            ) : (
              <span className="vital-drill">
                趋势 <ChevronRight size={13} />
              </span>
            )}
          </div>
        </div>
        <div className="vital-foot">
          <span className={`vital-delta ${rescued5m > 0 ? 'text-cobalt' : succDelta < -0.02 ? 'text-crit' : 'text-muted'}`}>
            {rescued5m > 0 ? `容灾兜底 ${rescued5m.toLocaleString()} 次` : `较基线 ${formatSignedPP(succDelta, 1)}`}
          </span>
          <span className="vital-note">
            5m 请求 {kpis.requests_5m.toLocaleString()}
          </span>
        </div>
      </button>

      {/* 4. Live Request Rate (RPM) */}
      <button
        type="button"
        className={`vital-card st-${rpmStatus === 'ok' ? 'cobalt' : rpmStatus} is-clickable`}
        onClick={() => onOpenPlatformTrend('rpm')}
        title={`近 5m 平均 ${formatRPM(rpm5m)} · 1m 峰值 ${formatRPM(rpmPeak)} · 30m 基线 ${formatRPM(rpmBase)} · 点击查看全站 RPM 趋势`}
      >
        <div className="vital-top">
          <span className="vital-label">实时吞吐 RPM</span>
          <span className={`badge badge-${rpmStatus === 'ok' ? 'cobalt' : rpmStatus}`}>{rpmBadge}</span>
        </div>
        <div className="vital-mid">
          <span className={`vital-value ${rpmStatus === 'neutral' ? 'muted' : rpmStatus === 'warn' ? 'warn' : 'cobalt'}`}>
            {formatRPMValue(rpm5m)} <span className="vital-unit">rpm</span>
          </span>
          <div className="vital-mid-right">
            {hasRpmSpark ? (
              <MicroSparkline
                values={sparklines?.rpm}
                color={rpmSparkColor}
                gradId="microSparkRpm"
              />
            ) : (
              <span className="vital-drill">
                趋势 <ChevronRight size={13} />
              </span>
            )}
          </div>
        </div>
        <div className="vital-foot">
          <span className="vital-delta mono text-muted">峰值 {formatRPM(rpmPeak)}</span>
          <span className="vital-note">
            {rpmBase > 0 ? `基线 ${formatRPMValue(rpmBase)}` : `5m ${kpis.requests_5m.toLocaleString()} 次`}
          </span>
        </div>
      </button>

      {/* 5. Interrupted & Empty Output Rate */}
      <div className={`vital-card st-${streamStatus}`}>
        <div className="vital-top">
          <span className="vital-label">中断与空输出</span>
          <span className={`badge badge-${streamStatus}`}>{streamBadge}</span>
        </div>
        <div className="vital-mid">
          <span className={`vital-value ${streamStatus}`}>
            {formatPct(streamIssueRatio, 2)}
          </span>
        </div>
        <div className="vital-foot">
          <span className="vital-delta mono">中断 {formatPct(intrRatio, 2)}</span>
          <span className="vital-note">空输出 {formatPct(emptyRatio, 2)}</span>
        </div>
      </div>

      {/* 6. Platform Cost & Wasted Failure Spend */}
      <div className={`vital-card st-${costStatus}`}>
        <div className="vital-top">
          <span className="vital-label">成本与损耗</span>
          <span className={`badge badge-${costStatus}`}>{costBadge}</span>
        </div>
        <div className="vital-mid">
          {isSubscriptionBillingPrimary ? (
            <span className={`vital-value ${costStatus === 'ok' ? '' : costStatus}`}>
              <span className="vital-prefix">计费</span> {formatCredits(health?.client_credits_5m)}{' '}
              <span className="vital-unit">Cr</span>
            </span>
          ) : (
            <span className={`vital-value ${costStatus === 'ok' ? '' : costStatus}`}>
              {formatCredits(health?.supplier_credits_5m)} <span className="vital-unit">Cr</span>
            </span>
          )}
        </div>
        {isSubscriptionBillingPrimary ? (
          <div className="vital-foot vital-foot-cost" title={`上游 0.00 Cr（订阅/未报单价）· 无效损耗 ${formatCredits(health?.wasted_fail_credits_5m)} Cr`}>
            <span className="vital-cost-sub">
              上游 <span className="mono nowrap">0.00 Cr</span>（订阅/未报单价）· 无效损耗{' '}
              <span className="mono nowrap">{formatCredits(health?.wasted_fail_credits_5m)} Cr</span>
            </span>
          </div>
        ) : (
          <div className="vital-foot">
            <span className="vital-delta mono">计费 {formatCredits(health?.client_credits_5m)} Cr</span>
            <span className="vital-note">波及 {affectedUsers} 人</span>
          </div>
        )}
      </div>
    </section>
  );
}
