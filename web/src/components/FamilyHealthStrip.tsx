import { Bell, BellOff, ChevronRight, Zap } from 'lucide-react';
import type { EarlyWarningStatus, FamilyHealthRow } from '../types/api';
import {
  familyStatusInfo,
  formatClock,
  formatLatencyMs,
  formatPct,
  formatRPM,
} from '../utils/format';

interface FamilyHealthStripProps {
  families: FamilyHealthRow[];
  earlyWarning?: EarlyWarningStatus;
  onSelectFamily: (row: FamilyHealthRow) => void;
}

function formatFamilyMicroBadge(row: FamilyHealthRow): string {
  const reasons = Array.isArray(row.precursor_reasons) ? row.precursor_reasons.filter(Boolean) : [];
  if (row.status === 'outage') {
    if (row.failure_ratio_5m >= 0.05) return `失败 ${formatPct(row.failure_ratio_5m, 0)}`;
    if (row.exhausted_5m > 0) return `20002 × ${row.exhausted_5m}`;
    if (reasons[0]) return reasons[0];
    return '家族中断';
  }
  if (row.status === 'precursor') {
    if (row.exhausted_5m > 0) return `20002 × ${row.exhausted_5m}`;
    if (row.ttft_slope_ratio >= 1.8) return `先兆 · P95 ↑${row.ttft_slope_ratio.toFixed(1)}×`;
    if (row.cooldown_transitions_3m > 0) return `先兆 · 冷却 × ${row.cooldown_transitions_3m}`;
    if (row.failure_ratio_5m >= 0.05) return `失败 ${formatPct(row.failure_ratio_5m, 0)}`;
    if (reasons[0]) return reasons[0].startsWith('先兆') ? reasons[0] : `先兆 · ${reasons[0]}`;
    return '黄灯先兆';
  }
  if (row.status === 'degraded') {
    if (row.failure_ratio_5m >= 0.05) return `失败 ${formatPct(row.failure_ratio_5m, 0)}`;
    if (row.exhausted_5m > 0) return `20002 × ${row.exhausted_5m}`;
    if (row.ttft_slope_ratio >= 1.8) return `P95 ↑${row.ttft_slope_ratio.toFixed(1)}×`;
    if (row.cooldown_transitions_3m > 0) return `冷却 × ${row.cooldown_transitions_3m}`;
    if (reasons[0]) return reasons[0];
    return '弹性受损';
  }
  return '';
}

function buildFamilyTooltip(row: FamilyHealthRow): string {
  const st = familyStatusInfo(row.status);
  const lines: string[] = [`${row.family} 全系 · ${st.label}`];
  if (row.models && row.models.length > 0) {
    const shown = row.models.slice(0, 6).join(', ');
    const more = row.models.length > 6 ? ` 等 ${row.models.length} 个模型` : '';
    lines.push(`涵盖模型：${shown}${more}`);
  }
  if (row.active_providers > 0) {
    lines.push(
      `通道弹性：${row.healthy_providers}/${row.active_providers} 健康（弹性 ${formatPct(row.elasticity_ratio, 0)}，受损 ${row.degraded_providers}）`,
    );
  }
  const rpm5m = row.rpm_5m ?? (row.eligible_5m > 0 ? row.eligible_5m / 5 : 0);
  lines.push(
    `近 5m 请求：${row.eligible_5m.toLocaleString()} 次（${formatRPM(rpm5m)}）· 失败 ${row.failed_5m.toLocaleString()}（${formatPct(row.failure_ratio_5m, 1)}）· 波及 ${row.affected_users_5m} 人`,
  );
  if (row.p95_ttft_ms > 0 || row.baseline_p95_ttft_ms > 0) {
    const slopeText = row.ttft_slope_ratio > 0 ? `，斜率 ${row.ttft_slope_ratio.toFixed(1)}×` : '';
    lines.push(
      `首字时延：P50 ${formatLatencyMs(row.p50_ttft_ms)} / P95 ${formatLatencyMs(row.p95_ttft_ms)}（基线 ${formatLatencyMs(row.baseline_p95_ttft_ms)}${slopeText}）`,
    );
  }
  if (row.exhausted_5m > 0 || row.cooldown_transitions_3m > 0) {
    lines.push(
      `快信号：候选耗尽 20002 ×${row.exhausted_5m} · 近 3m 熔断冷却 ×${row.cooldown_transitions_3m}`,
    );
  }
  if (row.precursor_reasons && row.precursor_reasons.length > 0) {
    lines.push(`先兆依据：${row.precursor_reasons.join('；')}`);
  }
  lines.push('点击查看该模型家族历史趋势');
  return lines.join('\n');
}

function buildTelegramTooltip(ew: EarlyWarningStatus): string {
  const parts: string[] = [
    ew.telegram_enabled ? 'Telegram 主动预警已开启' : 'Telegram 主动预警未启用',
    `快信号源：${ew.fast_metrics_available ? '已接入（实时 Prometheus）' : '仅数据库聚合'}`,
    `当前活跃：先兆 ${ew.active_precursors} · 严重 ${ew.active_criticals} · 近 30m 震荡 ${ew.recent_shocks_count}`,
  ];
  if (ew.last_push_at) {
    parts.push(`最近推送：${formatClock(ew.last_push_at)}${ew.last_push_status ? `（${ew.last_push_status}）` : ''}`);
  }
  return parts.join('\n');
}

export function FamilyHealthStrip({
  families,
  earlyWarning,
  onSelectFamily,
}: FamilyHealthStripProps) {
  if (families.length === 0 && !earlyWarning) {
    return null;
  }

  const hasExhaustedBurst = (earlyWarning?.exhausted_burst_2m ?? 0) > 0;
  const hasCooldownBurst = (earlyWarning?.cooldown_burst_3m ?? 0) > 0;

  return (
    <section className="family-strip-wrap" aria-label="模型家族实时弹性">
      <div className="family-strip-head">
        <div className="family-strip-title-group">
          <h2 className="family-strip-title">模型家族实时弹性</h2>
          <span className="family-strip-sub">
            按模型家族实时监控通道余量、候选耗尽与首字先兆（点击下钻趋势）
          </span>
        </div>

        {earlyWarning && (
          <div className="family-ew-status">
            {hasExhaustedBurst && (
              <span
                className="family-signal-pill is-crit mono"
                title={`近 2 分钟网关出现 ${earlyWarning.exhausted_burst_2m} 次候选池耗尽（错误码 20002）`}
              >
                <Zap size={11} />
                2m 耗尽 20002 ×{earlyWarning.exhausted_burst_2m}
              </span>
            )}
            {hasCooldownBurst && (
              <span
                className="family-signal-pill is-warn mono"
                title={`近 3 分钟发生 ${earlyWarning.cooldown_burst_3m} 次上游通道熔断冷却切换`}
              >
                3m 冷却 ×{earlyWarning.cooldown_burst_3m}
              </span>
            )}
            <span
              className={`family-tg-pill ${earlyWarning.telegram_enabled ? 'is-on' : 'is-off'}`}
              title={buildTelegramTooltip(earlyWarning)}
            >
              {earlyWarning.telegram_enabled ? <Bell size={11} /> : <BellOff size={11} />}
              <span>{earlyWarning.telegram_enabled ? 'TG 主动预警已开启' : 'TG 预警未启用'}</span>
            </span>
          </div>
        )}
      </div>

      {families.length > 0 && (
        <div className="family-pills-row" role="list">
          {families.map((row) => {
            const st = familyStatusInfo(row.status);
            const isHealthy = row.status === 'healthy' || !['precursor', 'degraded', 'outage'].includes(row.status);
            const hasDegradedCh =
              row.active_providers > 0 &&
              (row.healthy_providers < row.active_providers || row.degraded_providers > 0);
            const succRatio = Math.max(0, Math.min(1, 1 - row.failure_ratio_5m));
            const rpm5m = row.rpm_5m ?? (row.eligible_5m > 0 ? row.eligible_5m / 5 : 0);
            const microBadge = isHealthy ? '' : formatFamilyMicroBadge(row);

            return (
              <button
                key={row.family}
                type="button"
                role="listitem"
                className={`family-pill st-${st.cls}`}
                onClick={() => onSelectFamily(row)}
                title={buildFamilyTooltip(row)}
              >
                <div className="family-pill-top">
                  <span className="family-pill-id">
                    <span
                      className={`family-dot dot-${st.cls} ${
                        row.status === 'precursor' || row.status === 'outage' ? 'is-pulsing' : ''
                      }`}
                      aria-hidden="true"
                    />
                    <span className="family-name">{row.family}</span>
                  </span>

                  <span
                    className={`family-cap mono ${
                      row.active_providers === 0
                        ? 'text-muted'
                        : row.healthy_providers === 0
                          ? 'text-crit'
                          : hasDegradedCh
                            ? 'text-warn'
                            : 'text-muted'
                    }`}
                  >
                    {row.active_providers > 0
                      ? row.degraded_providers > 0
                        ? `${row.degraded_providers}/${row.active_providers} 通道受损`
                        : hasDegradedCh
                          ? `${row.healthy_providers}/${row.active_providers} 通道可用`
                          : `${row.healthy_providers}/${row.active_providers} 通道`
                      : '待采集'}
                  </span>
                </div>

                <div className="family-pill-foot">
                  {isHealthy ? (
                    <>
                      <span className="family-healthy-metric mono">
                        {row.eligible_5m > 0 ? (
                          <>
                            <span className="text-ok">{formatPct(succRatio, 1)}</span>
                            <span className="text-cobalt"> · {formatRPM(rpm5m)}</span>
                            {row.p95_ttft_ms > 0 && (
                              <span className="text-muted"> · {formatLatencyMs(row.p95_ttft_ms)}</span>
                            )}
                          </>
                        ) : (
                          <span className="text-muted">运行平稳</span>
                        )}
                      </span>
                      <ChevronRight size={11} className="family-pill-arrow" />
                    </>
                  ) : (
                    <>
                      <span className={`family-micro-badge tone-${st.cls} mono`} title={microBadge}>
                        {microBadge}
                      </span>
                      <span className="family-alert-meta mono">
                        {row.affected_users_5m > 0
                          ? `${row.affected_users_5m}人`
                          : row.p95_ttft_ms > 0
                            ? formatLatencyMs(row.p95_ttft_ms)
                            : ''}
                        <ChevronRight size={11} className="family-pill-arrow" />
                      </span>
                    </>
                  )}
                </div>
              </button>
            );
          })}
        </div>
      )}
    </section>
  );
}
