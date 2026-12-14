import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Copy,
  RefreshCw,
  Terminal,
  X,
} from 'lucide-react';
import { api } from '../api/client';
import type {
  OpportunityKind,
  RequestWaterfallResponse,
  SessionMode,
  SessionSample,
  SessionSort,
} from '../types/api';
import {
  abbreviateId,
  copyToClipboard,
  formatClockDate,
  formatCredits,
  formatLatencyMs,
  formatTokensShort,
  formatUSD,
  formatWaitDuration,
  isRawUUID,
  parseCredits,
  sessionFaultInfo,
} from '../utils/format';
import { AttemptWaterfall } from './AttemptWaterfall';

interface SessionSamplesPanelProps {
  model?: string;
  provider?: string;
  keyRef?: string;
  mode?: SessionMode;
  kind?: 'all' | OpportunityKind;
  defaultSort?: SessionSort;
  from?: string;
  to?: string;
  limit?: number;
  variant: 'panel' | 'drawer';
  compact?: boolean;
  windowLabel?: string;
  showDate?: boolean;
  waitingForWindow?: boolean;
  refreshKey?: number | string;
  activeSliceLabel?: string;
  onClearSlice?: () => void;
  onNotify: (msg: string) => void;
}

interface WaterfallEntry {
  loading: boolean;
  error: string;
  data?: RequestWaterfallResponse;
}

function primarySortForContext(mode: SessionMode, kind?: 'all' | OpportunityKind, defaultSort?: SessionSort): SessionSort {
  if (defaultSort && defaultSort !== 'recent') return defaultSort;
  if (mode === 'opportunity') {
    if (kind === 'cache_truth') return 'cache_gap';
    if (kind === 'hedge_sunk_cost') return 'cost';
    return 'waste';
  }
  return 'waste';
}

function primarySortLabel(sort: SessionSort): string {
  switch (sort) {
    case 'cache_gap':
      return '按失缓缺口';
    case 'cost':
      return '按沉没成本';
    case 'waste':
    default:
      return '按空等浪费';
  }
}

export function SessionSamplesPanel({
  model = '',
  provider = '',
  keyRef = '',
  mode = 'fault',
  kind,
  defaultSort,
  from,
  to,
  limit = 15,
  variant,
  compact = false,
  windowLabel,
  showDate = false,
  waitingForWindow = false,
  refreshKey,
  activeSliceLabel,
  onClearSlice,
  onNotify,
}: SessionSamplesPanelProps) {
  const preferredPrimarySort = primarySortForContext(mode, kind, defaultSort);
  const initialSort: SessionSort =
    defaultSort ?? (mode === 'opportunity' ? preferredPrimarySort : 'recent');

  const [sort, setSort] = useState<SessionSort>(initialSort);
  const [items, setItems] = useState<SessionSample[]>([]);
  const [supported, setSupported] = useState<boolean>(true);
  const [loading, setLoading] = useState<boolean>(true);
  const [error, setError] = useState<string>('');
  const [reloadNonce, setReloadNonce] = useState<number>(0);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [expandedRowKey, setExpandedRowKey] = useState<string | null>(null);
  const [waterfallCache, setWaterfallCache] = useState<Record<string, WaterfallEntry>>({});
  const copyTimerRef = useRef<number | null>(null);

  // Sync default sort when switching inspected target / opportunity kind
  useEffect(() => {
    setSort(defaultSort ?? (mode === 'opportunity' ? primarySortForContext(mode, kind, defaultSort) : 'recent'));
    setExpandedRowKey(null);
  }, [mode, kind, defaultSort, model, provider, keyRef]);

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
        key: keyRef || undefined,
        mode: mode === 'opportunity' ? 'opportunity' : undefined,
        kind: mode === 'opportunity' && kind ? kind : undefined,
        sort: mode === 'opportunity' || sort !== 'recent' ? sort : undefined,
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
        setError(err instanceof Error ? err.message : '加载请求样本失败');
        setItems([]);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [model, provider, keyRef, mode, kind, sort, from, to, limit, waitingForWindow, refreshKey, reloadNonce]);

  const fetchWaterfall = useCallback((requestId: string, startedAt: string, cacheKey: string, force = false) => {
    if (!requestId) return;
    setWaterfallCache((prev) => {
      const existing = prev[cacheKey];
      if (!force && existing && (existing.loading || existing.data)) {
        return prev;
      }
      return {
        ...prev,
        [cacheKey]: { loading: true, error: '', data: existing?.data },
      };
    });

    api
      .requestAttempts(requestId, startedAt || undefined)
      .then((res) => {
        setWaterfallCache((prev) => ({
          ...prev,
          [cacheKey]: { loading: false, error: '', data: res },
        }));
      })
      .catch((err) => {
        setWaterfallCache((prev) => ({
          ...prev,
          [cacheKey]: {
            loading: false,
            error: err instanceof Error ? err.message : '加载尝试瀑布失败',
          },
        }));
      });
  }, []);

  const toggleWaterfallRow = useCallback(
    (it: SessionSample, rowKey: string) => {
      if (!it.request_id?.trim()) return;
      setExpandedRowKey((cur) => {
        const next = cur === rowKey ? null : rowKey;
        if (next) {
          const cacheKey = `${it.request_id}|${it.started_at}`;
          const existing = waterfallCache[cacheKey];
          if (!existing || (!existing.loading && !existing.data && existing.error)) {
            fetchWaterfall(it.request_id, it.started_at, cacheKey, Boolean(existing?.error));
          }
        }
        return next;
      });
    },
    [fetchWaterfall, waterfallCache],
  );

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

  const hasMultiOrEnriched = useMemo(
    () =>
      items.some(
        (it) =>
          (it.attempt_total ?? it.attempt_count ?? 0) > 1 ||
          (it.wasted_wait_ms ?? 0) > 0 ||
          (it.cache_gap_tokens ?? 0) > 0 ||
          (it.sunk_cost_usd ?? 0) > 0,
      ),
    [items],
  );

  const showSortToggle = mode === 'opportunity' || hasMultiOrEnriched;
  const sessionCount = items.filter((it) => Boolean(it.client_session_id?.trim())).length;

  const panelHeading =
    mode === 'opportunity'
      ? '高损耗请求样本与尝试瀑布'
      : '异常请求与 Session ID 明细';

  const renderSkeleton = (rows: number) => (
    <div className="session-skeleton-list" aria-busy="true" aria-label="正在加载请求样本">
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

  const renderOppBadges = (it: SessionSample) => {
    const attempts = Math.max(it.attempt_total ?? 0, it.attempt_count ?? 0);
    const wasteMs = it.wasted_wait_ms ?? 0;
    const cacheGap = it.cache_gap_tokens ?? 0;
    const sunkUsd = it.sunk_cost_usd ?? 0;
    const cachePct = it.cache_hit_ratio_ppm > 0 ? it.cache_hit_ratio_ppm / 10000 : null;
    const showCacheBadge =
      (mode === 'opportunity' && (kind === 'cache_truth' || cacheGap > 0)) ||
      (cachePct !== null && cachePct < 60 && mode === 'opportunity');

    return (
      <>
        {wasteMs > 0 && (
          <span
            className={`badge ${wasteMs >= 10000 ? 'badge-crit' : 'badge-warn'} session-fault-pill mono`}
            title={`前序失败空等 ${formatWaitDuration(wasteMs)}`}
          >
            白等 {formatWaitDuration(wasteMs)}
          </span>
        )}
        {showCacheBadge && (
          <span
            className={`badge ${
              cachePct !== null && cachePct < 35
                ? 'badge-crit'
                : cachePct !== null && cachePct < 75
                  ? 'badge-warn'
                  : 'badge-ok'
            } session-fault-pill mono`}
            title={cacheGap > 0 ? `缓存缺口 ${formatTokensShort(cacheGap)} tok` : undefined}
          >
            缓存 {cachePct !== null ? `${cachePct.toFixed(1)}%` : '0.0%'}
            {cacheGap >= 10000 ? ` (-${formatTokensShort(cacheGap)})` : ''}
          </span>
        )}
        {sunkUsd > 0.0001 && (
          <span className="badge badge-cobalt session-fault-pill mono" title="未交付沉没上游成本">
            沉没 {formatUSD(sunkUsd)}
          </span>
        )}
        {attempts > 1 && (
          <span className="session-attempt-pill mono" title={`上游共尝试 ${attempts} 次`}>
            ×{attempts} 尝试
          </span>
        )}
      </>
    );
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
                  ? `${items.length} 条 · 点击展开瀑布`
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
              const rowKey = `d-${it.request_id || idx}-${it.started_at}`;
              const cacheKey = `${it.request_id}|${it.started_at}`;
              const isExpanded = expandedRowKey === rowKey;
              const wfEntry = waterfallCache[cacheKey];
              const sessKey = `d-sess-${it.request_id || idx}`;
              const reqKey = `d-req-${it.request_id || idx}`;
              const provLabel = formatProviderLabel(it);

              return (
                <div
                  key={rowKey}
                  className={`session-card ${hasReq ? 'is-expandable' : ''} ${isExpanded ? 'is-expanded' : ''}`}
                  onClick={() => hasReq && toggleWaterfallRow(it, rowKey)}
                >
                  <div className="session-card-top">
                    <div className="session-card-meta">
                      <span className="session-time mono">{clk.time}</span>
                      {it.client_id ? (
                        <span className="session-client-pill mono">{it.client_id}</span>
                      ) : null}
                      <span className={`badge badge-${fault.cls} session-fault-pill`}>
                        {fault.label}
                      </span>
                      {renderOppBadges(it)}
                    </div>
                    <div className="session-card-lat mono">
                      {it.ttft_ms > 0 ? `TTFT ${formatLatencyMs(it.ttft_ms)}` : ''}
                      {it.ttft_ms > 0 && it.duration_ms > 0 ? ' · ' : ''}
                      {it.duration_ms > 0 ? formatLatencyMs(it.duration_ms) : ''}
                    </div>
                  </div>

                  {(isRemapped || (!model && it.model_ref) || (!provider && provLabel) || it.key_name) && (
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
                      {it.key_name && !isRawUUID(it.key_name) && (
                        <span className="session-ctx-tag">· {it.key_name}</span>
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
                          onClick={(e) => {
                            e.stopPropagation();
                            void handleCopy(it.client_session_id, sessKey, '已复制 Session ID');
                          }}
                          title={`点击复制完整 Session ID：${it.client_session_id}`}
                        >
                          <span className="copy-id-val">{abbreviateId(it.client_session_id, 10, 4)}</span>
                          {copiedKey === sessKey ? <Check size={11} /> : <Copy size={11} />}
                        </button>
                      ) : (
                        <span className="session-id-muted">无会话 ID</span>
                      )}
                    </div>

                    <div className="session-id-box session-id-box-right">
                      {hasReq ? (
                        <>
                          <button
                            type="button"
                            className={`copy-id-btn mono ${copiedKey === reqKey ? 'copied' : ''}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              void handleCopy(it.request_id, reqKey, '已复制 Request ID');
                            }}
                            title={`点击复制完整 Request ID：${it.request_id}`}
                          >
                            <span className="copy-id-val">{abbreviateId(it.request_id, 8, 4)}</span>
                            {copiedKey === reqKey ? <Check size={11} /> : <Copy size={11} />}
                          </button>
                          <button
                            type="button"
                            className={`wf-toggle-btn ${isExpanded ? 'active' : ''}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              toggleWaterfallRow(it, rowKey);
                            }}
                            aria-expanded={isExpanded}
                            title="展开/收起单请求尝试瀑布"
                          >
                            {isExpanded ? <ChevronDown size={11} /> : <ChevronRight size={11} />}
                            <span>时间轴</span>
                          </button>
                        </>
                      ) : (
                        <span className="session-id-muted">—</span>
                      )}
                    </div>
                  </div>

                  {isExpanded && hasReq && (
                    <div className="session-card-wf-wrap">
                      <AttemptWaterfall
                        requestId={it.request_id}
                        data={wfEntry?.data}
                        loading={wfEntry?.loading}
                        error={wfEntry?.error}
                        compact
                        onRetry={() => fetchWaterfall(it.request_id, it.started_at, cacheKey, true)}
                        onNotify={onNotify}
                      />
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>
    );
  }

  /* ===================== PANEL VARIANT (Level 2, compact left-column table) ===================== */
  return (
    <section
      className={`panel sessions-panel ${compact ? 'is-compact' : ''}`}
      aria-label={panelHeading}
    >
      <div className="panel-head sessions-head">
        <div className="panel-head-left">
          <h2 className="panel-title sessions-title">
            <Terminal size={14} /> {panelHeading}
          </h2>
          {activeSliceLabel ? (
            <button
              type="button"
              className="badge badge-cobalt opp-slice-pill"
              onClick={onClearSlice}
              title="点击清除时间段筛选"
            >
              <span>{activeSliceLabel}</span>
              <X size={10} />
            </button>
          ) : (
            windowLabel && <span className="badge badge-neutral">{windowLabel}</span>
          )}
          {!loading && supported && items.length > 0 && (
            <span className="panel-sub mono">
              {items.length} 条 · 含 Session {sessionCount} 条
            </span>
          )}
        </div>

        <div className="sessions-head-right">
          {showSortToggle && (
            <div className="seg-group seg-compact" role="group" aria-label="样本排序方式">
              <button
                type="button"
                className={`seg-btn ${sort !== 'recent' ? 'active' : ''}`}
                onClick={() => setSort(preferredPrimarySort)}
              >
                {primarySortLabel(preferredPrimarySort)}
              </button>
              <button
                type="button"
                className={`seg-btn ${sort === 'recent' ? 'active' : ''}`}
                onClick={() => setSort('recent')}
              >
                按时间最新
              </button>
            </div>
          )}
          <button
            type="button"
            className="btn btn-sm btn-icon"
            onClick={() => setReloadNonce((n) => n + 1)}
            disabled={loading}
            title="刷新请求样本"
            aria-label="刷新请求样本"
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
        <div className="sessions-body-pad">
          {renderEmptyOrNotice(
            mode === 'opportunity' ? '该窗口暂无匹配的损耗请求样本' : '该时段暂无异常请求样本',
          )}
        </div>
      ) : (
        <div className={`sessions-table-scroll ${compact ? 'is-compact' : ''}`}>
          <table className={`editorial-table sessions-table ${compact ? 'is-compact' : ''}`}>
            <thead>
              <tr>
                <th>时间</th>
                <th>Session / Request ID</th>
                <th>客户端 / {mode === 'opportunity' ? '损耗特征' : '故障特征'}</th>
                <th className="num-col">TTFT / 耗时</th>
                <th className="num-col session-th-action">时间轴</th>
              </tr>
            </thead>
            <tbody>
              {items.map((it, idx) => {
                const clk = formatClockDate(it.started_at);
                const fault = sessionFaultInfo(it);
                const hasSession = Boolean(it.client_session_id?.trim());
                const hasReq = Boolean(it.request_id?.trim());
                const isRemapped = Boolean(it.final_model && it.model_ref && it.final_model !== it.model_ref);
                const rowKey = `p-${it.request_id || idx}-${it.started_at}`;
                const cacheKey = `${it.request_id}|${it.started_at}`;
                const isExpanded = expandedRowKey === rowKey;
                const wfEntry = waterfallCache[cacheKey];
                const sessKey = `p-sess-${it.request_id || idx}`;
                const reqKey = `p-req-${it.request_id || idx}`;
                const provLabel = formatProviderLabel(it);
                const costNum = parseCredits(it.cost_credits);
                const isOk200 =
                  (it.status === 'succeeded' || it.status === 'ok' || it.http_status === 200) &&
                  mode === 'opportunity';

                return (
                  <Fragment key={rowKey}>
                    <tr
                      className={`${hasReq ? 'clickable-row' : ''} ${isExpanded ? 'is-row-expanded' : ''}`}
                      onClick={() => hasReq && toggleWaterfallRow(it, rowKey)}
                    >
                      <td className="mono nowrap session-td-time">
                        <div className="session-time-main">{clk.time}</div>
                        {showDate && clk.date && <div className="cell-sub text-muted">{clk.date}</div>}
                      </td>

                      <td className="session-td-id-stack">
                        <div className="session-id-pair">
                          {hasSession ? (
                            <button
                              type="button"
                              className={`copy-id-btn mono ${copiedKey === sessKey ? 'copied' : ''}`}
                              onClick={(e) => {
                                e.stopPropagation();
                                void handleCopy(it.client_session_id, sessKey, '已复制 Session ID');
                              }}
                              title={`点击复制完整 Session ID：${it.client_session_id}`}
                            >
                              <span className="copy-id-val">
                                {abbreviateId(it.client_session_id, compact ? 9 : 13, 4)}
                              </span>
                              <span className="copy-id-action">
                                {copiedKey === sessKey ? <Check size={10} /> : <Copy size={10} />}
                              </span>
                            </button>
                          ) : (
                            <span className="session-id-muted">无会话 ID</span>
                          )}

                          {hasReq && (
                            <button
                              type="button"
                              className={`copy-id-btn copy-id-btn-sub mono ${copiedKey === reqKey ? 'copied' : ''}`}
                              onClick={(e) => {
                                e.stopPropagation();
                                void handleCopy(it.request_id, reqKey, '已复制 Request ID');
                              }}
                              title={`点击复制完整 Request ID：${it.request_id}`}
                            >
                              <span className="copy-id-val">
                                {abbreviateId(it.request_id, compact ? 7 : 10, 4)}
                              </span>
                              <span className="copy-id-action">
                                {copiedKey === reqKey ? <Check size={10} /> : <Copy size={10} />}
                              </span>
                            </button>
                          )}
                        </div>
                      </td>

                      <td className="session-td-traits">
                        <div className="session-traits-row">
                          {it.client_id ? (
                            <span className="session-client-pill mono">{it.client_id}</span>
                          ) : null}
                          {isOk200 ? (
                            <span className="badge badge-ok session-fault-pill mono">200 OK</span>
                          ) : (
                            <span className={`badge badge-${fault.cls} session-fault-pill`}>
                              {fault.label}
                            </span>
                          )}
                          {renderOppBadges(it)}
                          {isRemapped && (
                            <span
                              className="badge badge-warn session-remap-pill mono"
                              title={`静默重映射：${it.model_ref} → ${it.final_model}`}
                            >
                              {it.model_ref} → {it.final_model}
                            </span>
                          )}
                        </div>
                        {((!model && it.model_ref) ||
                          (!provider && provLabel) ||
                          (it.key_name && !isRawUUID(it.key_name)) ||
                          it.user_ref) && (
                          <div className="session-traits-sub mono">
                            {!model && it.model_ref ? <span>{it.model_ref}</span> : null}
                            {!provider && provLabel ? <span>@ {provLabel}</span> : null}
                            {it.key_name && !isRawUUID(it.key_name) ? <span>· {it.key_name}</span> : null}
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

                      <td className="num-col nowrap session-td-action">
                        {hasReq ? (
                          <button
                            type="button"
                            className={`wf-toggle-btn ${isExpanded ? 'active' : ''}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              toggleWaterfallRow(it, rowKey);
                            }}
                            aria-expanded={isExpanded}
                            title="展开/收起单请求尝试瀑布"
                          >
                            {isExpanded ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
                            <span>时间轴</span>
                          </button>
                        ) : (
                          <span className="text-muted">—</span>
                        )}
                      </td>
                    </tr>

                    {isExpanded && hasReq && (
                      <tr className="waterfall-expand-row">
                        <td colSpan={5} className="waterfall-expand-td">
                          <AttemptWaterfall
                            requestId={it.request_id}
                            data={wfEntry?.data}
                            loading={wfEntry?.loading}
                            error={wfEntry?.error}
                            onRetry={() => fetchWaterfall(it.request_id, it.started_at, cacheKey, true)}
                            onNotify={onNotify}
                          />
                        </td>
                      </tr>
                    )}
                  </Fragment>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
