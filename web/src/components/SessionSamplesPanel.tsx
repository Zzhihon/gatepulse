import { useEffect, useRef, useState } from 'react';
import { Check, CheckCircle2, Copy, RefreshCw, Terminal } from 'lucide-react';
import { api } from '../api/client';
import type { SessionSample } from '../types/api';
import {
  abbreviateId,
  copyToClipboard,
  formatClockDate,
  formatCredits,
  formatLatencyMs,
  isRawUUID,
  parseCredits,
  sessionFaultInfo,
} from '../utils/format';

interface SessionSamplesPanelProps {
  model?: string;
  provider?: string;
  from?: string;
  to?: string;
  limit?: number;
  variant: 'panel' | 'drawer';
  compact?: boolean;
  windowLabel?: string;
  showDate?: boolean;
  waitingForWindow?: boolean;
  refreshKey?: number | string;
  onNotify: (msg: string) => void;
}

export function SessionSamplesPanel({
  model = '',
  provider = '',
  from,
  to,
  limit = 15,
  variant,
  compact = false,
  windowLabel,
  showDate = false,
  waitingForWindow = false,
  refreshKey,
  onNotify,
}: SessionSamplesPanelProps) {
  const [items, setItems] = useState<SessionSample[]>([]);
  const [supported, setSupported] = useState<boolean>(true);
  const [loading, setLoading] = useState<boolean>(true);
  const [error, setError] = useState<string>('');
  const [reloadNonce, setReloadNonce] = useState<number>(0);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const copyTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  useEffect(() => {
    if (waitingForWindow) {
      setLoading(true);
      return;
    }
    let cancelled = false;
    setLoading(true);
    setError('');

    api
      .sessions({
        model: model || undefined,
        provider: provider || undefined,
        from: from || undefined,
        to: to || undefined,
        limit,
      })
      .then((res) => {
        if (cancelled) return;
        setSupported(res.supported !== false);
        setItems(Array.isArray(res.items) ? res.items : []);
      })
      .catch((err) => {
        if (cancelled) return;
        setError(err instanceof Error ? err.message : '加载异常请求样本失败');
        setItems([]);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [model, provider, from, to, limit, waitingForWindow, refreshKey, reloadNonce]);

  const handleCopy = async (value: string, key: string, toastLabel: string) => {
    if (!value) return;
    const ok = await copyToClipboard(value);
    if (ok) {
      setCopiedKey(key);
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = window.setTimeout(() => {
        setCopiedKey((cur) => (cur === key ? null : cur));
      }, 1600);
      onNotify(toastLabel);
    } else {
      onNotify('复制失败，请手动选中复制');
    }
  };

  const sessionCount = items.filter((it) => Boolean(it.client_session_id?.trim())).length;

  const renderSkeleton = (rows: number) => (
    <div className="session-skeleton-list" aria-busy="true" aria-label="正在加载异常请求样本">
      {Array.from({ length: rows }).map((_, i) => (
        <div key={i} className="session-skeleton-row">
          <span className="skel-bar skel-w-sm" />
          <span className="skel-bar skel-w-md" />
          <span className="skel-bar skel-w-md" />
          <span className="skel-bar skel-w-lg" />
        </div>
      ))}
    </div>
  );

  const renderEmptyOrNotice = (title: string, sub?: string) => (
    <div className={`session-empty ${variant === 'drawer' ? 'in-drawer' : ''}`}>
      <CheckCircle2 size={15} className="text-ok" />
      <div className="session-empty-text">
        <span>{title}</span>
        {sub ? <span className="session-empty-sub">{sub}</span> : null}
      </div>
    </div>
  );

  const renderError = () => (
    <div className={`session-error ${variant === 'drawer' ? 'in-drawer' : ''}`}>
      <span>样本查询失败：{error}</span>
      <button
        type="button"
        className="btn btn-sm"
        onClick={() => setReloadNonce((n) => n + 1)}
      >
        <RefreshCw size={12} /> 重试
      </button>
    </div>
  );

  const formatProviderLabel = (it: SessionSample) => {
    if (it.provider_name && !isRawUUID(it.provider_name)) return it.provider_name;
    if (it.provider_ref && !isRawUUID(it.provider_ref) && it.provider_ref !== 'unassigned') return it.provider_ref;
    return '';
  };

  /* ===================== DRAWER VARIANT (Level 3, compact card stack) ===================== */
  if (variant === 'drawer') {
    return (
      <div className="drawer-sessions-sec">
        <div className="drawer-sec-title">
          <span className="session-sec-heading">
            <Terminal size={13} /> 该时段异常请求与 Session ID
          </span>
          <span className="text-muted mono" style={{ fontWeight: 500, fontSize: 11 }}>
            {loading
              ? '加载中…'
              : !supported
                ? '未启用'
                : items.length > 0
                  ? `${items.length} 条 · 一键复制`
                  : '0 条'}
          </span>
        </div>

        {loading ? (
          renderSkeleton(3)
        ) : error ? (
          renderError()
        ) : !supported ? (
          renderEmptyOrNotice('当前数据源尚未启用请求样本查询', '升级至 pulse_read.sample_sessions_v1 后自动呈现')
        ) : items.length === 0 ? (
          renderEmptyOrNotice('该时段暂无异常请求样本')
        ) : (
          <div className="session-card-list">
            {items.map((it, idx) => {
              const clk = formatClockDate(it.started_at);
              const fault = sessionFaultInfo(it);
              const hasSession = Boolean(it.client_session_id?.trim());
              const hasReq = Boolean(it.request_id?.trim());
              const isRemapped = Boolean(it.final_model && it.model_ref && it.final_model !== it.model_ref);
              const sessKey = `d-sess-${it.request_id || idx}`;
              const reqKey = `d-req-${it.request_id || idx}`;
              const provLabel = formatProviderLabel(it);

              return (
                <div key={`${it.request_id || idx}-${it.started_at}`} className="session-card">
                  <div className="session-card-top">
                    <div className="session-card-meta">
                      <span className="session-time mono">{clk.time}</span>
                      {it.client_id ? (
                        <span className="session-client-pill mono">{it.client_id}</span>
                      ) : null}
                      <span className={`badge badge-${fault.cls} session-fault-pill`}>
                        {fault.label}
                      </span>
                      {it.attempt_count > 1 && (
                        <span className="session-attempt-pill mono">×{it.attempt_count}</span>
                      )}
                    </div>
                    <div className="session-card-lat mono">
                      {it.ttft_ms > 0 ? `TTFT ${formatLatencyMs(it.ttft_ms)}` : ''}
                      {it.ttft_ms > 0 && it.duration_ms > 0 ? ' · ' : ''}
                      {it.duration_ms > 0 ? formatLatencyMs(it.duration_ms) : ''}
                    </div>
                  </div>

                  {(isRemapped || (!model && it.model_ref) || (!provider && provLabel)) && (
                    <div className="session-card-tags">
                      {isRemapped && (
                        <span
                          className="badge badge-warn session-remap-pill mono"
                          title={`请求模型 ${it.model_ref} 被静默重映射到 ${it.final_model}`}
                        >
                          {it.model_ref} → {it.final_model}
                        </span>
                      )}
                      {!isRemapped && !model && it.model_ref && (
                        <span className="session-ctx-tag mono">{it.model_ref}</span>
                      )}
                      {!provider && provLabel && (
                        <span className="session-ctx-tag">@ {provLabel}</span>
                      )}
                      {it.user_ref && <span className="session-ctx-tag mono">{it.user_ref}</span>}
                    </div>
                  )}

                  <div className="session-card-ids">
                    <div className="session-id-box">
                      <span className="session-id-k">Session</span>
                      {hasSession ? (
                        <button
                          type="button"
                          className={`copy-id-btn mono ${copiedKey === sessKey ? 'copied' : ''}`}
                          onClick={() => void handleCopy(it.client_session_id, sessKey, '已复制 Session ID')}
                          title={`点击复制完整 Session ID：${it.client_session_id}`}
                        >
                          <span className="copy-id-val">{abbreviateId(it.client_session_id, 11, 5)}</span>
                          {copiedKey === sessKey ? <Check size={11} /> : <Copy size={11} />}
                        </button>
                      ) : (
                        <span className="session-id-muted">无会话 ID</span>
                      )}
                    </div>

                    <div className="session-id-box">
                      <span className="session-id-k">Req</span>
                      {hasReq ? (
                        <button
                          type="button"
                          className={`copy-id-btn mono ${copiedKey === reqKey ? 'copied' : ''}`}
                          onClick={() => void handleCopy(it.request_id, reqKey, '已复制 Request ID')}
                          title={`点击复制完整 Request ID：${it.request_id}`}
                        >
                          <span className="copy-id-val">{abbreviateId(it.request_id, 9, 4)}</span>
                          {copiedKey === reqKey ? <Check size={11} /> : <Copy size={11} />}
                        </button>
                      ) : (
                        <span className="session-id-muted">—</span>
                      )}
                    </div>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>
    );
  }

  /* ===================== PANEL VARIANT (Level 2, full-width or compact left-column table) ===================== */
  return (
    <section
      className={`panel sessions-panel ${compact ? 'is-compact' : ''}`}
      aria-label="异常请求与 Session ID 明细"
    >
      <div className="panel-head sessions-head">
        <div className="panel-head-left">
          <h2 className="panel-title sessions-title">
            <Terminal size={14} /> 异常请求与 Session ID 明细
          </h2>
          {windowLabel && <span className="badge badge-neutral">{windowLabel}</span>}
          {!loading && supported && items.length > 0 && (
            <span className="panel-sub mono">
              {items.length} 条 · 含 Session {sessionCount} 条
            </span>
          )}
        </div>

        <div className="sessions-head-right">
          {!compact && <span className="sessions-hint">点击 ID 一键复制用于链路排查</span>}
          <button
            type="button"
            className="btn btn-sm btn-icon"
            onClick={() => setReloadNonce((n) => n + 1)}
            disabled={loading}
            title="刷新异常请求样本"
            aria-label="刷新异常请求样本"
          >
            <RefreshCw size={12} className={loading ? 'spin-icon' : ''} />
          </button>
        </div>
      </div>

      {loading ? (
        <div className="sessions-body-pad">{renderSkeleton(compact ? 3 : 4)}</div>
      ) : error ? (
        <div className="sessions-body-pad">{renderError()}</div>
      ) : !supported ? (
        <div className="sessions-body-pad">
          {renderEmptyOrNotice('当前数据源尚未启用请求样本查询', '升级至 pulse_read.sample_sessions_v1 后自动呈现')}
        </div>
      ) : items.length === 0 ? (
        <div className="sessions-body-pad">{renderEmptyOrNotice('该时段暂无异常请求样本')}</div>
      ) : (
        <div className={`sessions-table-scroll ${compact ? 'is-compact' : ''}`}>
          <table className={`editorial-table sessions-table ${compact ? 'is-compact' : ''}`}>
            <thead>
              <tr>
                <th>时间</th>
                <th>Session ID</th>
                <th>Request ID</th>
                <th>客户端 / 故障特征</th>
                <th className="num-col">TTFT / 耗时</th>
              </tr>
            </thead>
            <tbody>
              {items.map((it, idx) => {
                const clk = formatClockDate(it.started_at);
                const fault = sessionFaultInfo(it);
                const hasSession = Boolean(it.client_session_id?.trim());
                const hasReq = Boolean(it.request_id?.trim());
                const isRemapped = Boolean(it.final_model && it.model_ref && it.final_model !== it.model_ref);
                const sessKey = `p-sess-${it.request_id || idx}`;
                const reqKey = `p-req-${it.request_id || idx}`;
                const provLabel = formatProviderLabel(it);
                const costNum = parseCredits(it.cost_credits);

                return (
                  <tr key={`${it.request_id || idx}-${it.started_at}`}>
                    <td className="mono nowrap session-td-time">
                      <div className="session-time-main">{clk.time}</div>
                      {showDate && clk.date && <div className="cell-sub text-muted">{clk.date}</div>}
                    </td>

                    <td className="session-td-id">
                      {hasSession ? (
                        <button
                          type="button"
                          className={`copy-id-btn mono ${copiedKey === sessKey ? 'copied' : ''}`}
                          onClick={() => void handleCopy(it.client_session_id, sessKey, '已复制 Session ID')}
                          title={`点击复制完整 Session ID：${it.client_session_id}`}
                        >
                          <span className="copy-id-val">
                            {abbreviateId(it.client_session_id, compact ? 9 : 14, compact ? 4 : 6)}
                          </span>
                          <span className="copy-id-action">
                            {copiedKey === sessKey ? <Check size={11} /> : <Copy size={11} />}
                          </span>
                        </button>
                      ) : (
                        <span className="session-id-muted">无会话 ID</span>
                      )}
                    </td>

                    <td className="session-td-id">
                      {hasReq ? (
                        <button
                          type="button"
                          className={`copy-id-btn mono ${copiedKey === reqKey ? 'copied' : ''}`}
                          onClick={() => void handleCopy(it.request_id, reqKey, '已复制 Request ID')}
                          title={`点击复制完整 Request ID：${it.request_id}`}
                        >
                          <span className="copy-id-val">
                            {abbreviateId(it.request_id, compact ? 7 : 11, 4)}
                          </span>
                          <span className="copy-id-action">
                            {copiedKey === reqKey ? <Check size={11} /> : <Copy size={11} />}
                          </span>
                        </button>
                      ) : (
                        <span className="session-id-muted">—</span>
                      )}
                    </td>

                    <td className="session-td-traits">
                      <div className="session-traits-row">
                        {it.client_id ? (
                          <span className="session-client-pill mono">{it.client_id}</span>
                        ) : null}
                        <span className={`badge badge-${fault.cls} session-fault-pill`}>
                          {fault.label}
                        </span>
                        {isRemapped && (
                          <span
                            className="badge badge-warn session-remap-pill mono"
                            title={`静默重映射：${it.model_ref} → ${it.final_model}`}
                          >
                            {it.model_ref} → {it.final_model}
                          </span>
                        )}
                        {it.attempt_count > 1 && (
                          <span className="session-attempt-pill mono" title={`上游共尝试 ${it.attempt_count} 次`}>
                            ×{it.attempt_count}
                          </span>
                        )}
                      </div>
                      {((!model && it.model_ref) || (!provider && provLabel) || it.user_ref) && (
                        <div className="session-traits-sub mono">
                          {!model && it.model_ref ? <span>{it.model_ref}</span> : null}
                          {!provider && provLabel ? <span>@ {provLabel}</span> : null}
                          {it.user_ref ? <span>{it.user_ref}</span> : null}
                        </div>
                      )}
                    </td>

                    <td className="num-col mono nowrap">
                      <div className="session-lat-main">
                        <span className={it.ttft_ms >= 10000 ? 'text-warn' : ''}>
                          {it.ttft_ms > 0 ? formatLatencyMs(it.ttft_ms) : '—'}
                        </span>
                        <span className="text-muted"> / </span>
                        <span>{it.duration_ms > 0 ? formatLatencyMs(it.duration_ms) : '—'}</span>
                      </div>
                      {costNum > 0 && (
                        <div className="cell-sub text-muted">{formatCredits(it.cost_credits)} Cr</div>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
