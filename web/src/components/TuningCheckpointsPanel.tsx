import { useState } from 'react';
import {
  CheckCircle2,
  ClipboardCheck,
  RefreshCw,
  Trash2,
} from 'lucide-react';
import type {
  TuningCheckpointView,
  TuningListResponse,
  TuningWindow,
} from '../types/api';
import {
  formatDateTimeShort,
  formatOpportunityKindLabel,
  formatOpportunityTitle,
  formatPct,
  formatSignedPPValue,
  formatSignedPct,
  formatUSD,
  formatWaitDuration,
  tuningScopeLabel,
  tuningVerdictInfo,
} from '../utils/format';

interface TuningCheckpointsPanelProps {
  data: TuningListResponse | null;
  window: TuningWindow;
  loading: boolean;
  error: string;
  onWindowChange: (win: TuningWindow) => void;
  onDelete: (id: string) => Promise<void>;
  onRetry: () => void;
}

function deltaToneClass(delta: number, lowerIsBetter: boolean): string {
  if (!Number.isFinite(delta) || Math.abs(delta) < 0.5) return 'text-muted';
  if (lowerIsBetter) {
    return delta <= -5 ? 'text-ok' : delta >= 5 ? 'text-crit' : 'text-muted';
  }
  return delta >= 1 ? 'text-ok' : delta <= -1 ? 'text-crit' : 'text-muted';
}

export function TuningCheckpointsPanel({
  data,
  window: tuningWin,
  loading,
  error,
  onWindowChange,
  onDelete,
  onRetry,
}: TuningCheckpointsPanelProps) {
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  const items: TuningCheckpointView[] = data?.items ?? [];

  const handleConfirmDelete = async (id: string) => {
    setDeletingId(id);
    try {
      await onDelete(id);
    } finally {
      setDeletingId((cur) => (cur === id ? null : cur));
      setConfirmDeleteId((cur) => (cur === id ? null : cur));
    }
  };

  return (
    <div className="tuning-panel">
      <div className="tuning-panel-head">
        <div className="tuning-head-left">
          <ClipboardCheck size={14} className="text-cobalt" />
          <span className="tuning-head-title">调优验效 · 前后等窗基线对比</span>
          <span className="text-muted tuning-head-sub">
            按调优前后每小时速率自动量化空等、缓存与补贴变化
          </span>
        </div>

        <div className="tuning-head-controls">
          {loading && <RefreshCw size={12} className="spin-icon text-muted" aria-label="加载调优基线中" />}
          <div className="seg-group seg-compact" role="tablist" aria-label="调优验效对比窗口">
            <button
              type="button"
              role="tab"
              aria-selected={tuningWin === '24h'}
              className={`seg-btn ${tuningWin === '24h' ? 'active' : ''}`}
              onClick={() => onWindowChange('24h')}
            >
              24h
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={tuningWin === '7d'}
              className={`seg-btn ${tuningWin === '7d' ? 'active' : ''}`}
              onClick={() => onWindowChange('7d')}
            >
              7d
            </button>
          </div>
        </div>
      </div>

      {error && items.length === 0 ? (
        <div className="tuning-error-bar">
          <span className="text-muted">加载调优验效记录失败：{error}</span>
          <button type="button" className="btn btn-sm" onClick={onRetry}>
            <RefreshCw size={12} /> 重试
          </button>
        </div>
      ) : loading && items.length === 0 ? (
        <div className="tuning-loading">
          <RefreshCw size={14} className="spin-icon" />
          <span>正在核算调优前后对比指标…</span>
        </div>
      ) : items.length === 0 ? (
        <div className="calm-empty tuning-empty">
          <div className="calm-empty-icon">
            <CheckCircle2 size={20} />
          </div>
          <div>
            <div className="calm-empty-title">暂无已记录的调优验效基线</div>
            <div className="calm-empty-sub">
              点开任意效能优化项，点击右侧「标记已调优」即可记录基线，系统将在 24h / 7d 窗口自动对比前后效果。
            </div>
          </div>
        </div>
      ) : (
        <div className="tuning-list">
          {items.map((cp) => {
            const impact = cp.impact;
            const verdict = tuningVerdictInfo(impact?.verdict);
            const isCollecting = impact?.verdict === 'collecting';
            const targetTitle =
              cp.scope_kind === 'global' && !cp.model_ref && !cp.provider_ref && !cp.key_ref
                ? '全站策略'
                : formatOpportunityTitle({
                    model_ref: cp.model_ref,
                    provider_ref: cp.provider_ref,
                    provider_name: cp.provider_name,
                    key_ref: cp.key_ref,
                    key_name: cp.key_name,
                  });
            const before = impact?.before;
            const after = impact?.after;
            const hasCache = Boolean(before?.has_cache_data || after?.has_cache_data);
            const beforeCostHr = (before?.sunk_cost_usd_per_hr ?? 0) + (before?.subsidy_usd_per_hr ?? 0);
            const afterCostHr = (after?.sunk_cost_usd_per_hr ?? 0) + (after?.subsidy_usd_per_hr ?? 0);
            const hasSubsidy = (before?.subsidy_usd_per_hr ?? 0) > 0 || (after?.subsidy_usd_per_hr ?? 0) > 0;
            const isConfirming = confirmDeleteId === cp.id;
            const isDeleting = deletingId === cp.id;

            return (
              <div key={cp.id} className={`tuning-card verdict-${verdict.cls}`}>
                <div className="tuning-card-top">
                  <div className="tuning-card-identity">
                    <span className={`badge badge-${verdict.cls}`}>{verdict.label}</span>
                    <span className="tuning-action-label">{cp.action_label}</span>
                    <span className="badge badge-neutral mg-mini-pill">
                      {tuningScopeLabel(cp.scope_kind)}
                    </span>
                    {cp.opportunity_kind && (
                      <span className="badge badge-neutral mg-mini-pill">
                        {formatOpportunityKindLabel(cp.opportunity_kind)}
                      </span>
                    )}
                  </div>

                  <div className="tuning-card-actions">
                    <span className="mono text-muted tuning-time">
                      {formatDateTimeShort(cp.applied_at)}
                      {cp.actor ? ` · ${cp.actor}` : ''}
                    </span>

                    {isConfirming ? (
                      <div className="tuning-del-confirm">
                        <button
                          type="button"
                          className="btn btn-sm tuning-del-yes"
                          disabled={isDeleting}
                          onClick={() => void handleConfirmDelete(cp.id)}
                        >
                          {isDeleting ? '删除中…' : '确认删除'}
                        </button>
                        <button
                          type="button"
                          className="btn btn-sm"
                          disabled={isDeleting}
                          onClick={() => setConfirmDeleteId(null)}
                        >
                          取消
                        </button>
                      </div>
                    ) : (
                      <button
                        type="button"
                        className="btn btn-sm btn-icon tuning-del-btn"
                        title="删除该条调优记录"
                        aria-label="删除该条调优记录"
                        onClick={() => setConfirmDeleteId(cp.id)}
                      >
                        <Trash2 size={12} />
                      </button>
                    )}
                  </div>
                </div>

                <div className="tuning-target-line">
                  <span className="mono tuning-target-text" title={targetTitle}>
                    {targetTitle || '全站策略'}
                  </span>
                  {impact && (
                    <span className="mono text-muted tuning-coverage">
                      前 {impact.before_hours.toFixed(1)}h → 后 {impact.after_hours.toFixed(1)}h
                    </span>
                  )}
                </div>

                {cp.note && <div className="tuning-note">备注：{cp.note}</div>}

                {impact && (
                  <>
                    <div className="tuning-metrics-grid">
                      {/* Metric 1: Wait Tax Change */}
                      <div className="tuning-metric-box">
                        <span className="tuning-metric-k">空等变化</span>
                        <span
                          className={`tuning-metric-delta mono ${
                            isCollecting
                              ? 'text-cobalt'
                              : deltaToneClass(impact.wait_delta_pct, true)
                          }`}
                        >
                          {isCollecting ? '采集中' : formatSignedPct(impact.wait_delta_pct, 1)}
                        </span>
                        <span className="tuning-metric-ba mono">
                          {formatWaitDuration(before?.wasted_wait_ms_per_hr ?? 0)}/h →{' '}
                          {formatWaitDuration(after?.wasted_wait_ms_per_hr ?? 0)}/h
                        </span>
                      </div>

                      {/* Metric 2: Cache Hit Change */}
                      <div className="tuning-metric-box">
                        <span className="tuning-metric-k">缓存变化</span>
                        <span
                          className={`tuning-metric-delta mono ${
                            isCollecting
                              ? 'text-cobalt'
                              : hasCache
                                ? deltaToneClass(impact.cache_delta_pp, false)
                                : 'text-muted'
                          }`}
                        >
                          {isCollecting
                            ? '采集中'
                            : hasCache
                              ? formatSignedPPValue(impact.cache_delta_pp, 1)
                              : '—'}
                        </span>
                        <span className="tuning-metric-ba mono">
                          {hasCache
                            ? `${formatPct(before?.cache_hit_ratio ?? 0, 1)} → ${formatPct(after?.cache_hit_ratio ?? 0, 1)}`
                            : '无缓存样本'}
                        </span>
                      </div>

                      {/* Metric 3: Cost & Subsidy Change */}
                      <div className="tuning-metric-box">
                        <span className="tuning-metric-k">成本补贴变化</span>
                        <span
                          className={`tuning-metric-delta mono ${
                            isCollecting
                              ? 'text-cobalt'
                              : deltaToneClass(impact.cost_delta_pct, true)
                          }`}
                        >
                          {isCollecting ? '采集中' : formatSignedPct(impact.cost_delta_pct, 1)}
                        </span>
                        <span
                          className="tuning-metric-ba mono"
                          title={
                            hasSubsidy
                              ? `其中保底补贴 ${formatUSD(before?.subsidy_usd_per_hr ?? 0)}/h → ${formatUSD(after?.subsidy_usd_per_hr ?? 0)}/h`
                              : undefined
                          }
                        >
                          {formatUSD(beforeCostHr)}/h → {formatUSD(afterCostHr)}/h
                        </span>
                      </div>
                    </div>

                    {impact.summary_text && (
                      <div className="tuning-summary-text">{impact.summary_text}</div>
                    )}
                  </>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
