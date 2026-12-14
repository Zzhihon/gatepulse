import { ChevronRight, Clock, Flame, Layers, RefreshCw } from 'lucide-react';
import type {
  OpportunitiesResponse,
  OpportunityTaxType,
  OpportunityWindow,
} from '../types/api';
import {
  formatPct,
  formatTokensShort,
  formatUSD,
  formatWaitDuration,
} from '../utils/format';

interface RecoverableLedgerBarProps {
  data: OpportunitiesResponse | null;
  window: OpportunityWindow;
  loading: boolean;
  error: string;
  activeTaxFilter: OpportunityTaxType | null;
  onWindowChange: (win: OpportunityWindow) => void;
  onSelectTax: (tax: OpportunityTaxType) => void;
  onRetry: () => void;
}

const WINDOWS: { id: OpportunityWindow; label: string }[] = [
  { id: '1h', label: '1h' },
  { id: '24h', label: '24h' },
  { id: '7d', label: '7d' },
];

export function RecoverableLedgerBar({
  data,
  window: oppWin,
  loading,
  error,
  activeTaxFilter,
  onWindowChange,
  onSelectTax,
  onRetry,
}: RecoverableLedgerBarProps) {
  if (!loading && data && !data.supported) {
    return null;
  }

  const summary = data?.summary;
  const coverageHrs = data?.bucket_coverage_hours ?? 0;
  const targetHrs = oppWin === '7d' ? 168 : oppWin === '24h' ? 24 : oppWin === '6h' ? 6 : 1;
  const showPartialCoverage = Boolean(data && coverageHrs > 0 && coverageHrs < targetHrs * 0.85);

  const waitMs = summary?.recoverable_wait_ms ?? 0;
  const waitStatus: 'crit' | 'warn' | 'ok' =
    waitMs >= 3_600_000 ? 'crit' : waitMs >= 300_000 ? 'warn' : 'ok';

  const lowKeys = summary?.low_cache_keys_count ?? 0;
  const marginInverted = summary?.margin_inverted_keys_count ?? 0;
  const subsidyUsd = summary?.total_cache_subsidy_usd ?? 0;
  const hasSubsidyMetric = typeof summary?.total_cache_subsidy_usd === 'number';
  const midstreamRetryCount = summary?.midstream_retry_count ?? 0;
  const cacheGap = summary?.cache_gap_tokens ?? 0;
  const cacheStatus: 'crit' | 'warn' | 'ok' =
    marginInverted > 0 || lowKeys >= 2 || cacheGap >= 100_000_000
      ? 'crit'
      : lowKeys >= 1 || cacheGap >= 10_000_000 || subsidyUsd >= 5
        ? 'warn'
        : 'ok';

  const hedgeUsd = summary?.hedge_sunk_cost_usd ?? 0;
  const hedgeShare = summary?.hedge_cost_share ?? 0;
  const costStatus: 'crit' | 'warn' | 'ok' =
    hedgeShare >= 0.12 || hedgeUsd >= 50
      ? 'crit'
      : hedgeShare >= 0.04 || hedgeUsd >= 5
        ? 'warn'
        : 'ok';

  return (
    <section className="ledger-strip-wrap" aria-label="可回收效率账单">
      <div className="ledger-strip-head">
        <div className="ledger-strip-title-group">
          <h2 className="ledger-strip-title">可回收账单</h2>
          <span className="ledger-strip-sub">
            200-OK 前置空等 · 密钥缓存真伪缺口 · 对冲沉没杠杆（点击直达优化拆解）
          </span>
          {showPartialCoverage && (
            <span className="badge badge-neutral mono ledger-cov-badge" title="本地聚合桶累计覆盖时长">
              已覆盖 {coverageHrs.toFixed(1)}h
            </span>
          )}
        </div>

        <div className="ledger-strip-controls">
          {loading && data && (
            <RefreshCw size={12} className="spin-icon text-muted" aria-label="刷新账单中" />
          )}
          <div className="seg-group seg-compact" role="tablist" aria-label="可回收账单窗口">
            {WINDOWS.map((w) => (
              <button
                key={w.id}
                type="button"
                role="tab"
                aria-selected={oppWin === w.id}
                className={`seg-btn ${oppWin === w.id ? 'active' : ''}`}
                onClick={() => onWindowChange(w.id)}
              >
                {w.label}
              </button>
            ))}
          </div>
        </div>
      </div>

      {!data && loading ? (
        <div className="ledger-grid">
          {Array.from({ length: 3 }).map((_, i) => (
            <div key={i} className="ledger-card ledger-skeleton">
              <div className="skel-bar skel-w-md" />
              <div className="skel-bar skel-w-lg" />
              <div className="skel-bar skel-w-full" />
            </div>
          ))}
        </div>
      ) : !data && error ? (
        <div className="panel ledger-error-bar">
          <span className="text-muted">可回收账单暂不可用：{error}</span>
          <button type="button" className="btn btn-sm" onClick={onRetry}>
            <RefreshCw size={12} /> 重试
          </button>
        </div>
      ) : summary ? (
        <div className="ledger-grid">
          {/* Card 1: Recoverable Wait Tax */}
          <button
            type="button"
            className={`ledger-card tone-amber st-${waitStatus} ${activeTaxFilter === 'wait' ? 'is-selected' : ''}`}
            onClick={() => onSelectTax('wait')}
            title="点击筛选串行空等税优化项"
          >
            <div className="ledger-card-top">
              <span className="ledger-card-label">
                <span className="ledger-icon icon-amber" aria-hidden="true">
                  <Clock size={13} />
                </span>
                可回收等待税
              </span>
              <span className={`badge badge-${waitStatus === 'ok' ? 'ok' : waitStatus === 'crit' ? 'crit' : 'warn'} mono ledger-pill`}>
                {summary.affected_200_requests.toLocaleString()} 次 200-OK 受拖累
              </span>
            </div>

            <div className="ledger-card-mid">
              <span className={`ledger-hero-val mono ${waitStatus === 'crit' ? 'text-crit' : waitStatus === 'warn' ? 'text-warn' : ''}`}>
                {formatWaitDuration(summary.recoverable_wait_ms)}
              </span>
              <span className="ledger-card-cta">
                {summary.affected_users > 0 ? `${summary.affected_users} 人` : '查看'} <ChevronRight size={13} />
              </span>
            </div>

            <div className="ledger-card-foot mono">
              <span className="ledger-breakdown-chip" title={`慢超时切流 ${summary.timeout_switch_requests} 次`}>
                慢超时 {formatWaitDuration(summary.timeout_switch_wait_ms)}
              </span>
              <span className="ledger-breakdown-chip" title={`400/404 乒乓重试 ${summary.pingpong_4xx_attempts} 次`}>
                4xx 乒乓 {formatWaitDuration(summary.pingpong_4xx_wait_ms)}
              </span>
              {midstreamRetryCount > 0 && (
                <span className="ledger-breakdown-chip is-warn" title="流式响应中途断连触发的备路重试次数">
                  流中重试 {midstreamRetryCount.toLocaleString()} 次
                </span>
              )}
            </div>
          </button>

          {/* Card 2: Cache Truth & Tearing Gap */}
          <button
            type="button"
            className={`ledger-card tone-jade st-${cacheStatus} ${activeTaxFilter === 'cache' ? 'is-selected' : ''}`}
            onClick={() => onSelectTax('cache')}
            title="点击筛选缓存真伪与撕裂优化项"
          >
            <div className="ledger-card-top">
              <span className="ledger-card-label">
                <span className="ledger-icon icon-jade" aria-hidden="true">
                  <Layers size={13} />
                </span>
                低缓与失缓缺口
              </span>
              <div className="ledger-pill-group">
                {marginInverted > 0 && (
                  <span
                    className="badge badge-crit mono ledger-pill-compact"
                    title="缓存保底补贴高于用户实付或占比超过 50% 的毛利倒挂密钥数"
                  >
                    {marginInverted} 把毛利倒挂
                  </span>
                )}
                <span className={`badge badge-${lowKeys > 0 ? 'warn' : 'ok'} mono ledger-pill-compact`}>
                  {lowKeys > 0 ? `${lowKeys} 把偏低密钥` : '各密钥均衡'}
                </span>
              </div>
            </div>

            <div className="ledger-card-mid">
              <span className={`ledger-hero-val mono ${cacheStatus === 'crit' ? 'text-crit' : cacheStatus === 'warn' ? 'text-warn' : 'text-ok'}`}>
                {formatTokensShort(summary.cache_gap_tokens)}
                <span className="ledger-hero-unit"> tok</span>
              </span>
              <span className="ledger-card-cta">
                加权 {formatPct(summary.weighted_cache_hit_ratio, 1)} <ChevronRight size={13} />
              </span>
            </div>

            <div className="ledger-card-foot mono">
              {hasSubsidyMetric && (
                <span
                  className={`ledger-breakdown-chip ${marginInverted > 0 ? 'is-crit' : subsidyUsd > 0 ? 'is-warn' : ''}`}
                  title="缓存保底策略产生的平台补贴支出"
                >
                  保底补贴 {formatUSD(subsidyUsd)}
                </span>
              )}
              <span className="ledger-breakdown-chip">
                严重撕裂 {summary.severe_tear_requests.toLocaleString()} 次
              </span>
              <span className="ledger-breakdown-chip">
                切流缺口 {formatTokensShort(summary.failover_cache_gap_tokens)}
              </span>
            </div>
          </button>

          {/* Card 3: Hedge Sunk Cost (Wait vs Cost Leverage) */}
          <button
            type="button"
            className={`ledger-card tone-cobalt st-${costStatus} ${activeTaxFilter === 'cost' ? 'is-selected' : ''}`}
            onClick={() => onSelectTax('cost')}
            title="点击筛选对冲沉没成本优化项"
          >
            <div className="ledger-card-top">
              <span className="ledger-card-label">
                <span className="ledger-icon icon-cobalt" aria-hidden="true">
                  <Flame size={13} />
                </span>
                对冲沉没成本
              </span>
              <span className={`badge badge-${costStatus === 'crit' ? 'crit' : costStatus === 'warn' ? 'warn' : 'cobalt'} mono ledger-pill`}>
                占主交付 {formatPct(summary.hedge_cost_share, 1)}
              </span>
            </div>

            <div className="ledger-card-mid">
              <span className={`ledger-hero-val mono ${costStatus === 'crit' ? 'text-crit' : 'text-cobalt'}`}>
                {formatUSD(summary.hedge_sunk_cost_usd)}
              </span>
              <span className="ledger-card-cta">
                {summary.hedge_lost_attempts.toLocaleString()} 次落败 <ChevronRight size={13} />
              </span>
            </div>

            <div className="ledger-card-foot mono">
              <span className="ledger-breakdown-chip" title="对冲费与等待税构成以费换快双端杠杆">
                等待⇄成本杠杆
              </span>
              <span className="ledger-breakdown-chip">
                主交付 {formatUSD(summary.delivered_primary_cost_usd)}
              </span>
            </div>
          </button>
        </div>
      ) : null}
    </section>
  );
}
