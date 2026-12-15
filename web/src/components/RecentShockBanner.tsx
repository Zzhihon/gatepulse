import { useEffect, useRef, useState } from 'react';
import { Check, ChevronDown, ChevronRight, ChevronUp, Copy, X, Zap } from 'lucide-react';
import type { RecentShock } from '../types/api';
import {
  causeLabel,
  copyToClipboard,
  formatFamilyDisplay,
  formatLatencyMs,
  formatMinutesAgo,
  formatPct,
  formatShockDuration,
  sanitizeText,
} from '../utils/format';

export function shockDismissKey(shock: RecentShock): string {
  return `${shock.id}:${shock.resolved_at || shock.opened_at || ''}`;
}

interface RecentShockBannerProps {
  shocks: RecentShock[];
  dismissedKeys: Record<string, boolean>;
  onDismiss: (key: string) => void;
  onOpenShockTrend: (shock: RecentShock) => void;
  onNotify: (msg: string) => void;
}

function formatShockLatency(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '';
  if (ms >= 10_000) return `${Math.round(ms / 1000)}s`;
  return formatLatencyMs(ms);
}

function resolveShockEntity(shock: RecentShock): string {
  if (shock.entity_kind === 'family') {
    return formatFamilyDisplay(shock.entity_display || shock.family || shock.entity_ref);
  }
  const display = sanitizeText(shock.entity_display);
  if (display) return display;
  if (shock.family) return formatFamilyDisplay(shock.family);
  if (shock.model_ref) return shock.model_ref;
  if (shock.provider_ref) return shock.provider_ref;
  return '平台通道';
}

function buildShockSummary(shock: RecentShock): {
  ago: string;
  entity: string;
  duration: string;
  metricsText: string;
  causeText: string;
  isCrit: boolean;
} {
  const ago = formatMinutesAgo(shock.minutes_ago, shock.resolved_at);
  const entity = resolveShockEntity(shock);
  const duration = formatShockDuration(shock.duration_seconds);
  const causeText = shock.cause_label || causeLabel(shock.cause);

  const metrics: string[] = [];
  if (shock.peak_failure_ratio > 0) {
    metrics.push(`峰值失败 ${formatPct(shock.peak_failure_ratio, 1)}`);
  }
  if (shock.p95_ttft_ms > 0) {
    metrics.push(`P95 首字 ${formatShockLatency(shock.p95_ttft_ms)}`);
  }
  if (shock.affected_users > 0) {
    metrics.push(`影响 ${shock.affected_users} 人`);
  }
  if (metrics.length === 0 && shock.failed_requests > 0) {
    metrics.push(`失败 ${shock.failed_requests.toLocaleString()} 次`);
  }

  const isCrit = shock.severity === 'critical' || shock.peak_failure_ratio >= 0.4;

  return {
    ago,
    entity,
    duration,
    metricsText: metrics.length > 0 ? metrics.join(' · ') : causeText,
    causeText,
    isCrit,
  };
}

function buildShockNoticeFallback(shock: RecentShock): string {
  const draft = sanitizeText(shock.public_draft);
  if (draft) return draft;
  const info = buildShockSummary(shock);
  return `【服务体验复盘】${info.ago}，${info.entity} 曾发生约 ${info.duration} 的阶段性波动（${info.metricsText}）。目前线路已恢复平稳，异常期间失败请求均不计费。`;
}

export function RecentShockBanner({
  shocks,
  dismissedKeys,
  onDismiss,
  onOpenShockTrend,
  onNotify,
}: RecentShockBannerProps) {
  const [expanded, setExpanded] = useState(false);
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const copyTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const visibleShocks = shocks.filter((s) => !dismissedKeys[shockDismissKey(s)]);
  if (visibleShocks.length === 0) {
    return null;
  }

  const top = visibleShocks[0];
  const rest = visibleShocks.slice(1);
  const topInfo = buildShockSummary(top);

  const handleCopy = async (shock: RecentShock) => {
    const text = buildShockNoticeFallback(shock);
    const ok = await copyToClipboard(text);
    if (ok) {
      setCopiedId(shock.id);
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = window.setTimeout(() => {
        setCopiedId((cur) => (cur === shock.id ? null : cur));
      }, 1800);
      onNotify('已复制脱敏公告到剪贴板');
    } else {
      onNotify('复制失败，请手动选中复制');
    }
  };

  return (
    <section
      className={`shock-banner ${topInfo.isCrit ? 'tone-crit' : 'tone-warn'}`}
      aria-label="近 30 分钟突发震荡记忆"
    >
      <div className="shock-banner-main">
        <div className="shock-banner-lead" title={sanitizeText(top.headline) || topInfo.causeText}>
          <span className={`shock-icon-badge ${topInfo.isCrit ? 'is-crit' : 'is-warn'}`} aria-hidden="true">
            <Zap size={13} strokeWidth={2.3} />
          </span>

          <div className="shock-copy">
            <span className="shock-eyebrow">近 30m 震荡记忆</span>
            <span className="shock-text">
              <strong className="mono">{topInfo.ago}</strong>
              <span className="shock-sep">·</span>
              <strong className="shock-entity">{topInfo.entity}</strong>
              <span> 曾发生 </span>
              <strong className="mono">{topInfo.duration}</strong>
              <span> 波动</span>
              <span className="shock-metrics mono">（{topInfo.metricsText}）</span>
            </span>
            {top.resolution_kind === 'quiet_retired' ? (
              <span
                className="badge badge-neutral shock-res-pill"
                title="流量回落后自动退潮归档，建议结合趋势确认已恢复"
              >
                静默退潮
              </span>
            ) : top.resolution_kind === 'recovered' ? (
              <span className="badge badge-ok shock-res-pill">已恢复</span>
            ) : null}
          </div>
        </div>

        <div className="shock-actions">
          {rest.length > 0 && (
            <button
              type="button"
              className="btn btn-sm shock-expand-btn"
              onClick={() => setExpanded((v) => !v)}
              aria-expanded={expanded}
              title="展开查看近 30 分钟内其他突发震荡记录"
            >
              <span>另有 {rest.length} 条</span>
              {expanded ? <ChevronUp size={12} /> : <ChevronDown size={12} />}
            </button>
          )}

          <button
            type="button"
            className="btn btn-sm shock-trend-btn"
            onClick={() => onOpenShockTrend(top)}
            title="进入趋势时间轴复盘本次波动"
          >
            <span>复盘趋势</span>
            <ChevronRight size={12} />
          </button>

          <button
            type="button"
            className="btn btn-sm shock-copy-btn"
            onClick={() => void handleCopy(top)}
            title="复制可直接发群的脱敏复盘公告"
          >
            {copiedId === top.id ? <Check size={12} /> : <Copy size={12} />}
            <span>{copiedId === top.id ? '已复制' : '复制脱敏公告'}</span>
          </button>

          <button
            type="button"
            className="shock-dismiss-btn"
            onClick={() => onDismiss(shockDismissKey(top))}
            aria-label="收起该震荡提醒"
            title="本次会话暂不提示（如有新震荡将自动弹出）"
          >
            <X size={14} />
          </button>
        </div>
      </div>

      {expanded && rest.length > 0 && (
        <div className="shock-sublist">
          {rest.map((shock) => {
            const info = buildShockSummary(shock);
            return (
              <div
                key={shockDismissKey(shock)}
                className="shock-subrow"
                title={sanitizeText(shock.headline) || info.causeText}
              >
                <div className="shock-subrow-copy">
                  <span className={`shock-subdot ${info.isCrit ? 'is-crit' : 'is-warn'}`} />
                  <span className="shock-subtext">
                    <strong className="mono">{info.ago}</strong>
                    <span className="shock-sep">·</span>
                    <strong>{info.entity}</strong>
                    <span> 曾发生 {info.duration} 波动</span>
                    <span className="shock-metrics mono">（{info.metricsText}）</span>
                  </span>
                  {shock.resolution_kind === 'quiet_retired' ? (
                    <span className="badge badge-neutral shock-res-pill">静默退潮</span>
                  ) : shock.resolution_kind === 'recovered' ? (
                    <span className="badge badge-ok shock-res-pill">已恢复</span>
                  ) : null}
                </div>

                <div className="shock-subrow-actions">
                  <button
                    type="button"
                    className="btn-ghost-link"
                    onClick={() => onOpenShockTrend(shock)}
                  >
                    复盘趋势 <ChevronRight size={11} />
                  </button>
                  <button
                    type="button"
                    className="btn-ghost-link"
                    onClick={() => void handleCopy(shock)}
                  >
                    {copiedId === shock.id ? '已复制' : '复制公告'}
                  </button>
                  <button
                    type="button"
                    className="shock-dismiss-btn"
                    onClick={() => onDismiss(shockDismissKey(shock))}
                    aria-label="收起该条震荡提醒"
                    title="收起该条记录"
                  >
                    <X size={12} />
                  </button>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}
