import { useRef, useState } from 'react';
import { Check, Copy, ExternalLink, RefreshCw } from 'lucide-react';
import type { RequestAttemptItem, RequestWaterfallResponse } from '../types/api';
import {
  cleanProviderDisplay,
  copyToClipboard,
  formatLatencyMs,
  formatPct,
  formatTokensShort,
  formatUSD,
  isRawUUID,
} from '../utils/format';

interface AttemptWaterfallProps {
  requestId: string;
  data?: RequestWaterfallResponse;
  loading?: boolean;
  error?: string;
  compact?: boolean;
  onRetry: () => void;
  onNotify: (msg: string) => void;
}

function attemptKindLabel(kind?: string): string {
  switch ((kind ?? '').toLowerCase()) {
    case 'primary':
      return '主路';
    case 'failover':
      return '切流';
    case 'hedge':
      return '对冲';
    case 'retry':
      return '重试';
    default:
      return kind || '尝试';
  }
}

function attemptOutcomeTone(a: RequestAttemptItem): 'ok' | 'warn' | 'crit' {
  if (a.delivered_to_user || a.result === 'succeeded') return 'ok';
  if (a.result === 'hedge_lost') return 'warn';
  return 'crit';
}

function attemptOutcomeText(a: RequestAttemptItem): string {
  if (a.delivered_to_user || a.result === 'succeeded') {
    const code = a.http_status > 0 ? a.http_status : 200;
    return `${code} 成功`;
  }
  if (a.result === 'hedge_lost') {
    return '对冲落败';
  }
  const code = a.http_status > 0 ? `${a.http_status} ` : '';
  const reason = a.failure_class || a.upstream_error_kind || a.result || 'FAILED';
  return `${code}${reason}`.trim();
}

function buildWaterfallSummaryText(data: RequestWaterfallResponse): string {
  const wastePct =
    data.duration_ms > 0 ? Math.round((data.prior_attempts_wait_ms / data.duration_ms) * 100) : 0;
  const header = `[Request ${data.request_id}] ${data.requested_model}${data.final_model && data.final_model !== data.requested_model ? ` -> ${data.final_model}` : ''} | 总耗时 ${formatLatencyMs(data.duration_ms)} (前置 ${formatLatencyMs(data.pre_attempt_ms)}, 失败空等 ${formatLatencyMs(data.prior_attempts_wait_ms)} / ${wastePct}%) | 缓存 ${formatPct(data.cache_hit_ratio, 1)} | 上游 ${formatUSD(data.total_supplier_cost_usd)}`;
  const lines = (data.attempts ?? []).map((a) => {
    const prov = cleanProviderDisplay(a.provider_name, a.provider_ref);
    const key = a.key_name && !isRawUUID(a.key_name) ? ` · ${a.key_name}` : '';
    const ttft = a.upstream_ttft_ms > 0 ? ` (首字 ${formatLatencyMs(a.upstream_ttft_ms)})` : '';
    const next = a.next_action ? ` → ${a.next_action}` : '';
    const cache =
      a.theoretical_cache_tokens > 0
        ? ` · 缓存 ${formatPct(a.cache_hit_ratio, 1)}`
        : '';
    return `  #${a.attempt_no} [${attemptKindLabel(a.attempt_kind)}] ${prov}${key} | +${formatLatencyMs(a.offset_ms)} 起 · ${formatLatencyMs(a.latency_ms)}${ttft} | ${attemptOutcomeText(a)}${next}${cache}`;
  });
  return [header, ...lines].join('\n');
}

export function AttemptWaterfall({
  requestId,
  data,
  loading = false,
  error = '',
  compact = false,
  onRetry,
  onNotify,
}: AttemptWaterfallProps) {
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const timerRef = useRef<number | null>(null);

  const handleCopy = async (val: string, key: string, msg: string) => {
    if (!val) return;
    const ok = await copyToClipboard(val);
    if (ok) {
      setCopiedKey(key);
      if (timerRef.current !== null) window.clearTimeout(timerRef.current);
      timerRef.current = window.setTimeout(() => {
        setCopiedKey((cur) => (cur === key ? null : cur));
      }, 1600);
      onNotify(msg);
    } else {
      onNotify('复制失败，请手动选中复制');
    }
  };

  if (loading) {
    return (
      <div className={`wf-shell ${compact ? 'is-compact' : ''}`} aria-busy="true">
        <div className="wf-loading">
          <RefreshCw size={13} className="spin-icon" />
          <span>正在拉取请求尝试瀑布（{requestId.slice(0, 12)}…）…</span>
        </div>
      </div>
    );
  }

  if (error) {
    return (
      <div className={`wf-shell ${compact ? 'is-compact' : ''}`}>
        <div className="wf-error">
          <span>瀑布加载失败：{error}</span>
          <button type="button" className="btn btn-sm" onClick={onRetry}>
            <RefreshCw size={11} /> 重试
          </button>
        </div>
      </div>
    );
  }

  if (!data || !data.supported) {
    return (
      <div className={`wf-shell ${compact ? 'is-compact' : ''}`}>
        <div className="wf-empty">
          当前数据源暂未启用单请求尝试瀑布（需 `pulse_read.request_attempts_v1`）。
        </div>
      </div>
    );
  }

  const attempts = data.attempts ?? [];
  const totalTimelineMs = Math.max(
    1,
    data.duration_ms || 0,
    ...attempts.map((a) => Math.max(0, a.offset_ms) + Math.max(0, a.latency_ms)),
  );

  const preMs = Math.max(0, data.pre_attempt_ms || 0);
  const priorWaitMs = Math.max(0, data.prior_attempts_wait_ms || 0);
  const winMs = Math.max(0, data.winning_attempt_ms || 0);
  const stackSum = Math.max(1, preMs + priorWaitMs + winMs);
  const prePct = (preMs / stackSum) * 100;
  const priorPct = (priorWaitMs / stackSum) * 100;
  const winPct = Math.max(0, 100 - prePct - priorPct);
  const priorShareOfTotal =
    data.duration_ms > 0 ? Math.min(100, Math.round((priorWaitMs / data.duration_ms) * 100)) : 0;

  const hasCacheInfo = data.cache_theoretical_tokens > 0 || data.cache_hit_ratio > 0;
  const gatewayUrl = data.gateway_detail_url?.trim() || '';

  return (
    <div className={`wf-shell ${compact ? 'is-compact' : ''}`} onClick={(e) => e.stopPropagation()}>
      {/* Summary 5-Metric Strip */}
      <div className="wf-summary-strip">
        <div className="wf-metric">
          <span className="wf-metric-k">总耗时</span>
          <span className="wf-metric-v mono">{formatLatencyMs(data.duration_ms)}</span>
          <span className="wf-metric-sub mono">
            {data.ttft_ms > 0 ? `TTFT ${formatLatencyMs(data.ttft_ms)}` : `${data.http_status || '—'}`}
          </span>
        </div>

        <div className="wf-metric">
          <span className="wf-metric-k">前置调度</span>
          <span className="wf-metric-v mono">{formatLatencyMs(preMs)}</span>
          <span className="wf-metric-sub mono">首尝试前等待</span>
        </div>

        <div className="wf-metric">
          <span className="wf-metric-k">前序失败空等</span>
          <span className={`wf-metric-v mono ${priorWaitMs > 0 ? 'text-crit' : 'text-ok'}`}>
            {formatLatencyMs(priorWaitMs)}
          </span>
          <span className="wf-metric-sub mono">占总耗时 {priorShareOfTotal}%</span>
        </div>

        <div className="wf-metric">
          <span className="wf-metric-k">缓存命中 (缺口)</span>
          <span
            className={`wf-metric-v mono ${
              !hasCacheInfo
                ? 'text-muted'
                : data.cache_hit_ratio < 0.55
                  ? 'text-crit'
                  : data.cache_hit_ratio < 0.78
                    ? 'text-warn'
                    : 'text-ok'
            }`}
          >
            {hasCacheInfo ? formatPct(data.cache_hit_ratio, 1) : '—'}
          </span>
          <span className="wf-metric-sub mono">
            {hasCacheInfo
              ? data.cache_gap_tokens > 0
                ? `缺口 ${formatTokensShort(data.cache_gap_tokens)}`
                : '无显著缺口'
              : '无缓存字段'}
          </span>
        </div>

        <div className="wf-metric">
          <span className="wf-metric-k">上游成本</span>
          <span className="wf-metric-v mono">{formatUSD(data.total_supplier_cost_usd)}</span>
          <span className={`wf-metric-sub mono ${data.sunk_supplier_cost_usd > 0 ? 'text-warn' : ''}`}>
            {data.sunk_supplier_cost_usd > 0
              ? `沉没 ${formatUSD(data.sunk_supplier_cost_usd)}`
              : data.client_cost_usd > 0
                ? `计费 ${formatUSD(data.client_cost_usd)}`
                : '无沉没'}
          </span>
        </div>
      </div>

      {/* Color-Coded Horizontal Stacked Breakdown Bar */}
      <div className="wf-breakdown-block">
        <div className="wf-stacked-bar" aria-label="请求耗时阶段构成">
          {prePct > 0.5 && (
            <div
              className="wf-seg seg-pre"
              style={{ width: `${Math.max(2, prePct).toFixed(1)}%` }}
              title={`前置调度 ${formatLatencyMs(preMs)}`}
            />
          )}
          {priorPct > 0.5 && (
            <div
              className="wf-seg seg-waste"
              style={{ width: `${Math.max(2, priorPct).toFixed(1)}%` }}
              title={`前序失败空等 ${formatLatencyMs(priorWaitMs)}`}
            />
          )}
          {winPct > 0.5 && (
            <div
              className="wf-seg seg-win"
              style={{ width: `${Math.max(2, winPct).toFixed(1)}%` }}
              title={`胜出交付 ${formatLatencyMs(winMs)}`}
            />
          )}
        </div>
        <div className="wf-stacked-legend mono">
          <span>
            <i className="leg-dot seg-pre" />
            前置 {formatLatencyMs(preMs)}
          </span>
          <span>
            <i className="leg-dot seg-waste" />
            失败空等 {formatLatencyMs(priorWaitMs)} ({priorShareOfTotal}%)
          </span>
          <span>
            <i className="leg-dot seg-win" />
            胜出交付 {formatLatencyMs(winMs)}
          </span>
          <span className="wf-legend-scale">时间轴 0 → {formatLatencyMs(totalTimelineMs)}</span>
        </div>
      </div>

      {/* Per-Attempt Horizontal Gantt Tracks */}
      {attempts.length === 0 ? (
        <div className="wf-empty">未检索到该请求的上游尝试明细记录。</div>
      ) : (
        <div className="wf-gantt-list">
          {attempts.map((a) => {
            const tone = attemptOutcomeTone(a);
            const prov = cleanProviderDisplay(a.provider_name, a.provider_ref);
            const keyLabel =
              a.key_name && !isRawUUID(a.key_name)
                ? a.key_name
                : a.key_ref && !isRawUUID(a.key_ref)
                  ? a.key_ref
                  : '';
            const leftPct = Math.max(0, Math.min(97, (Math.max(0, a.offset_ms) / totalTimelineMs) * 100));
            const rawWidthPct = (Math.max(0, a.latency_ms) / totalTimelineMs) * 100;
            const widthPct = Math.max(2.2, Math.min(100 - leftPct, rawWidthPct));
            const ttftRatio =
              a.upstream_ttft_ms > 0 && a.latency_ms > 0 && a.upstream_ttft_ms < a.latency_ms
                ? Math.max(5, Math.min(95, (a.upstream_ttft_ms / a.latency_ms) * 100))
                : 0;
            const showCache = a.theoretical_cache_tokens > 0 || a.cache_hit_ratio > 0;

            return (
              <div key={`${a.attempt_no}-${a.attempt_index}`} className={`wf-attempt-row tone-${tone}`}>
                <div className="wf-attempt-head">
                  <div className="wf-attempt-identity">
                    <span className="wf-attempt-no mono">尝试 #{a.attempt_no}</span>
                    <span className={`badge badge-${a.attempt_kind === 'hedge' ? 'cobalt' : a.attempt_kind === 'failover' ? 'warn' : 'neutral'} wf-kind-pill`}>
                      {attemptKindLabel(a.attempt_kind)}
                    </span>
                    <span className="wf-attempt-provider" title={`${prov}${keyLabel ? ` · ${keyLabel}` : ''}`}>
                      {prov}
                      {keyLabel && keyLabel !== prov ? ` · ${keyLabel}` : ''}
                    </span>
                  </div>

                  <div className="wf-attempt-timing mono">
                    +{formatLatencyMs(a.offset_ms)} 起 · <strong>{formatLatencyMs(a.latency_ms)}</strong>
                    {a.upstream_ttft_ms > 0 ? ` (首字 ${formatLatencyMs(a.upstream_ttft_ms)})` : ''}
                  </div>
                </div>

                {/* Gantt Track */}
                <div className="wf-gantt-track" aria-hidden="true">
                  <span className="wf-track-midline" />
                  <div
                    className={`wf-gantt-bar bar-${tone}`}
                    style={{ left: `${leftPct.toFixed(2)}%`, width: `${widthPct.toFixed(2)}%` }}
                    title={`尝试 #${a.attempt_no} · +${formatLatencyMs(a.offset_ms)} ~ +${formatLatencyMs(a.offset_ms + a.latency_ms)}`}
                  >
                    {ttftRatio > 0 && (
                      <span
                        className="wf-gantt-ttft"
                        style={{ width: `${ttftRatio.toFixed(1)}%` }}
                      />
                    )}
                  </div>
                </div>

                {/* Outcome Metadata Line */}
                <div className="wf-attempt-meta mono">
                  <span className={`badge badge-${tone === 'ok' ? 'ok' : tone === 'warn' ? 'warn' : 'crit'} wf-outcome-pill`}>
                    {attemptOutcomeText(a)}
                    {a.next_action ? ` → ${a.next_action}` : ''}
                  </span>

                  {showCache && (
                    <span
                      className={`wf-meta-chip ${
                        a.cache_hit_ratio < 0.5 ? 'text-crit' : a.cache_hit_ratio < 0.78 ? 'text-warn' : 'text-ok'
                      }`}
                    >
                      缓存 {formatPct(a.cache_hit_ratio, 1)}
                      {a.cache_gap_tokens >= 10000 ? ` · 缺口 ${formatTokensShort(a.cache_gap_tokens)}` : ''}
                    </span>
                  )}

                  {a.supplier_cost_usd > 0 && (
                    <span className={`wf-meta-chip ${a.delivered_to_user ? 'text-muted' : 'text-warn'}`}>
                      {a.delivered_to_user ? '上游' : '沉没'} {formatUSD(a.supplier_cost_usd)}
                    </span>
                  )}

                  {a.tps > 0 && (
                    <span className="wf-meta-chip text-muted">{a.tps.toFixed(1)} tok/s</span>
                  )}

                  {a.route_reason && (
                    <span className="wf-meta-chip text-muted" title={a.route_reason}>
                      {a.route_reason}
                    </span>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}

      {/* Footer Actions: 1-Click Copy & Optional Gateway Deep Link */}
      <div className="wf-foot">
        <div className="wf-foot-actions">
          <button
            type="button"
            className={`copy-id-btn mono wf-action-btn ${copiedKey === 'req' ? 'copied' : ''}`}
            onClick={() => void handleCopy(data.request_id, 'req', '已复制完整 Request ID')}
          >
            {copiedKey === 'req' ? <Check size={11} /> : <Copy size={11} />}
            <span>复制 Request ID</span>
          </button>

          {data.client_session_id?.trim() && (
            <button
              type="button"
              className={`copy-id-btn mono wf-action-btn ${copiedKey === 'sess' ? 'copied' : ''}`}
              onClick={() => void handleCopy(data.client_session_id, 'sess', '已复制完整 Session ID')}
            >
              {copiedKey === 'sess' ? <Check size={11} /> : <Copy size={11} />}
              <span>复制 Session ID</span>
            </button>
          )}

          <button
            type="button"
            className={`copy-id-btn wf-action-btn ${copiedKey === 'sum' ? 'copied' : ''}`}
            onClick={() =>
              void handleCopy(buildWaterfallSummaryText(data), 'sum', '已复制单请求瀑布摘要')
            }
          >
            {copiedKey === 'sum' ? <Check size={11} /> : <Copy size={11} />}
            <span>复制瀑布摘要</span>
          </button>
        </div>

        {gatewayUrl && (
          <a
            href={gatewayUrl}
            target="_blank"
            rel="noopener noreferrer"
            className="btn-ghost-link wf-ext-link"
          >
            查看源网关全阶段耗时 <ExternalLink size={11} />
          </a>
        )}
      </div>
    </div>
  );
}
