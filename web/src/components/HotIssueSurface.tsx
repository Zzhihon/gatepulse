import { useMemo, useState } from 'react';
import {
  CheckCircle2,
  ChevronRight,
  LayoutGrid,
  List,
  Sparkles,
  Table2,
} from 'lucide-react';
import type {
  CacheTruthModelRow,
  OpportunityItem,
  OpportunityTaxType,
  OpportunityWindow,
  Phenomenon,
} from '../types/api';
import {
  cleanProviderDisplay,
  displayIssueSubtitle,
  displayIssueTitle,
  formatBalanceDisplay,
  formatDurationSec,
  formatLatencyMs,
  formatOpportunityBillCompact,
  formatOpportunityTitle,
  formatOpportunityTrigger,
  formatPct,
  formatTokensShort,
  impactDomainLabel,
  isRawUUID,
  opportunityTaxInfo,
  prevalenceInfo,
} from '../utils/format';

export type SurfaceTab = 'focus' | 'faults' | 'opportunities' | 'resolved';
export type OppSubFilter = 'all' | OpportunityTaxType;

interface HotIssueSurfaceProps {
  activeIssues: Phenomenon[];
  resolvedIssues: Phenomenon[];
  opportunities: OpportunityItem[];
  cacheMatrix: CacheTruthModelRow[];
  opportunitiesSupported: boolean;
  opportunityWindow: OpportunityWindow;
  activeTab: SurfaceTab;
  oppSubFilter: OppSubFilter;
  onTabChange: (tab: SurfaceTab) => void;
  onOppSubFilterChange: (sub: OppSubFilter) => void;
  onSelectIssue: (issue: Phenomenon) => void;
  onSelectOpportunity: (item: OpportunityItem) => void;
  onOpenPlatformTrend: () => void;
}

type SurfaceMode = 'leaderboard' | 'heatmap';

const HIGH_SIGNAL_LEVELS = new Set(['widespread', 'frequent', 'localized']);

function shortKeyLabel(providerName: string, providerRef: string, keyName: string, keyRef: string): string {
  const prov = cleanProviderDisplay(providerName, providerRef);
  const key =
    keyName && !isRawUUID(keyName) && keyName !== '_all'
      ? keyName
      : keyRef && !isRawUUID(keyRef) && keyRef !== '_all'
        ? keyRef
        : '';
  if (key && key !== prov) return `${prov} · ${key}`;
  return prov;
}

export function HotIssueSurface({
  activeIssues,
  resolvedIssues,
  opportunities,
  cacheMatrix,
  opportunitiesSupported,
  opportunityWindow,
  activeTab,
  oppSubFilter,
  onTabChange,
  onOppSubFilterChange,
  onSelectIssue,
  onSelectOpportunity,
  onOpenPlatformTrend,
}: HotIssueSurfaceProps) {
  const [viewMode, setViewMode] = useState<SurfaceMode>('leaderboard');
  const [showCacheMatrix, setShowCacheMatrix] = useState<boolean>(false);

  const highSignalIssues = useMemo(
    () => activeIssues.filter((it) => HIGH_SIGNAL_LEVELS.has(it.prevalence_level ?? '')),
    [activeIssues],
  );

  const focusOpportunities = useMemo(() => {
    if (!opportunitiesSupported || opportunities.length === 0) return [];
    const high = opportunities.filter((o) => o.severity === 'high');
    if (high.length > 0) return high.slice(0, 4);
    return opportunities.slice(0, 3);
  }, [opportunities, opportunitiesSupported]);

  const oppCounts = useMemo(() => {
    let cache = 0;
    let wait = 0;
    let cost = 0;
    for (const o of opportunities) {
      if (o.tax_type === 'cache') cache++;
      else if (o.tax_type === 'cost') cost++;
      else wait++;
    }
    return { all: opportunities.length, cache, wait, cost };
  }, [opportunities]);

  const filteredOpportunities = useMemo(() => {
    if (oppSubFilter === 'all') return opportunities;
    return opportunities.filter((o) => o.tax_type === oppSubFilter);
  }, [opportunities, oppSubFilter]);

  const isFallbackIsolated =
    activeTab === 'focus' &&
    highSignalIssues.length === 0 &&
    focusOpportunities.length === 0 &&
    activeIssues.length > 0;

  const hiddenIsolatedCount =
    activeTab === 'focus' && highSignalIssues.length > 0
      ? Math.max(0, activeIssues.length - highSignalIssues.length)
      : 0;

  const faultItems = useMemo(() => {
    if (activeTab === 'resolved') return resolvedIssues;
    if (activeTab === 'faults') return activeIssues;
    if (activeTab === 'focus') {
      if (highSignalIssues.length > 0) return highSignalIssues;
      if (focusOpportunities.length === 0) return activeIssues.slice(0, 5);
      return [];
    }
    return [];
  }, [activeTab, activeIssues, resolvedIssues, highSignalIssues, focusOpportunities.length]);

  const isResolved = activeTab === 'resolved';
  const showViewToggle = activeTab === 'faults' || activeTab === 'resolved';
  const focusBadgeCount = highSignalIssues.length + focusOpportunities.length;

  const findMatchingOpportunity = (modelRef: string, providerRef: string, keyRef: string) =>
    opportunities.find(
      (o) =>
        o.kind === 'cache_truth' &&
        o.model_ref === modelRef &&
        o.provider_ref === providerRef &&
        o.key_ref === keyRef,
    );

  const renderFaultRow = (issue: Phenomenon, idx: number, resolved: boolean) => {
    const rank = idx + 1;
    const prev = prevalenceInfo(issue.prevalence_level);
    const score = Math.max(8, Math.min(100, Math.round(issue.prevalence_score ?? issue.hot_score ?? 25)));
    const rankCls = resolved
      ? ''
      : prev.cls === 'crit' || (rank <= 2 && HIGH_SIGNAL_LEVELS.has(issue.prevalence_level ?? ''))
        ? 'top-crit'
        : prev.cls === 'warn' || prev.cls === 'cobalt'
          ? 'top-warn'
          : '';
    const failCls =
      issue.failure_ratio >= 0.4 ? 'text-crit' : issue.failure_ratio >= 0.12 ? 'text-warn' : 'text-muted';
    const latMs = issue.p95_latency_ms || issue.p95_ttft_ms;
    const subtitle = formatBalanceDisplay(displayIssueSubtitle(issue));

    return (
      <button
        key={issue.id}
        type="button"
        className="lb-row"
        onClick={() => onSelectIssue(issue)}
      >
        <span className={`lb-rank ${rankCls}`}>#{rank}</span>

        <div className="lb-prev-col">
          <span className={`badge badge-${resolved ? 'ok' : prev.cls}`}>
            {resolved ? '已恢复' : prev.label}
          </span>
          <div className="heat-track" title={`普遍度热度 ${score}`}>
            <div
              className={`heat-fill ${resolved ? 'ok' : prev.cls}`}
              style={{ width: `${score}%` }}
            />
          </div>
        </div>

        <div className="lb-main-col">
          <div className="lb-title-line">
            <span className="lb-title" title={displayIssueTitle(issue)}>
              {displayIssueTitle(issue)}
            </span>
            <span className="badge badge-neutral lb-domain-tag">
              {impactDomainLabel(issue.impact_domain)}
            </span>
            {issue.failover_rescued && (
              <span className="badge badge-cobalt lb-domain-tag">
                容灾 {formatPct(issue.rescued_ratio, 0)}
              </span>
            )}
          </div>
          <div className="lb-sub" title={subtitle}>
            {subtitle}
          </div>
        </div>

        <div className="lb-metric-col">
          <div className="lb-metric-primary mono">
            <span className={issue.affected_users >= 5 ? 'text-crit' : ''}>
              {issue.affected_users} 人
            </span>
            <span className="text-muted">·</span>
            <span className={failCls}>{formatPct(issue.failure_ratio, 1)}</span>
          </div>
          <div className="lb-metric-sub mono">
            失败 {issue.failed_requests}/{issue.eligible_requests}
            {latMs > 0 ? ` · ${formatLatencyMs(latMs)}` : ''}
          </div>
        </div>

        <div className="lb-right-col">
          <span className="lb-dur" title={formatDurationSec(issue.duration_seconds)}>
            {formatDurationSec(issue.duration_seconds)}
          </span>
          <span className="lb-cta">
            趋势 <ChevronRight size={12} />
          </span>
        </div>
      </button>
    );
  };

  const renderOpportunityRow = (item: OpportunityItem, idx: number) => {
    const rank = idx + 1;
    const tax = opportunityTaxInfo(item.tax_type);
    const trigger = formatOpportunityTrigger(item);
    const bill = formatOpportunityBillCompact(item);
    const title = formatOpportunityTitle(item);
    const score = Math.max(10, Math.min(100, Math.round(item.score || 40)));
    const rankCls = item.severity === 'high' ? 'top-crit' : item.severity === 'medium' ? 'top-warn' : '';
    const heatCls = item.tax_type === 'cache' ? 'ok' : item.tax_type === 'cost' ? 'cobalt' : 'warn';
    const preview = item.prescription || item.headline;

    return (
      <button
        key={item.id}
        type="button"
        className="opp-row"
        onClick={() => onSelectOpportunity(item)}
      >
        <span className={`lb-rank ${rankCls}`}>#{rank}</span>

        <div className="opp-tax-col">
          <span className={`badge badge-${tax.badgeCls} opp-tax-badge`}>{tax.label}</span>
          <div className="heat-track" title={`优化收益分 ${score}`}>
            <div className={`heat-fill ${heatCls}`} style={{ width: `${score}%` }} />
          </div>
        </div>

        <div className="opp-main-col">
          <div className="opp-title-line">
            <span className="opp-title" title={title}>
              {title}
            </span>
            <span className={`badge badge-${trigger.cls} opp-trigger-pill mono`}>
              {trigger.label}
            </span>
          </div>
          <div className="opp-sub" title={preview}>
            {preview}
          </div>
        </div>

        <div className="opp-bill-col">
          <div className={`opp-bill-primary mono ${bill.primaryCls}`}>{bill.primary}</div>
          <div className="opp-bill-sub mono">{bill.sub}</div>
        </div>

        <div className="opp-right-col">
          <span className="opp-impact mono">
            {item.affected_users} 人 · {item.requests.toLocaleString()}次
          </span>
          <span className="lb-cta">
            趋势与瀑布 <ChevronRight size={12} />
          </span>
        </div>
      </button>
    );
  };

  return (
    <section className="panel surface-panel" id="hot-issue-surface">
      <div className="panel-head surface-head">
        <div className="panel-head-left">
          <h2 className="panel-title">热点问题与效能雷达</h2>
          <span className="panel-sub">
            {activeTab === 'focus'
              ? '显性高优故障 + 头号可回收优化一屏聚焦'
              : activeTab === 'faults'
                ? '全部活跃故障按普遍度与冲击排序'
                : activeTab === 'opportunities'
                  ? `近 ${opportunityWindow} 密钥级缓存真伪、空等税与对冲损耗`
                  : '近期自动收敛恢复记录'}
          </span>
        </div>

        <div className="surface-controls">
          <div className="seg-group seg-compact" role="tablist" aria-label="问题与优化视图">
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === 'focus'}
              className={`seg-btn ${activeTab === 'focus' ? 'active' : ''}`}
              onClick={() => onTabChange('focus')}
            >
              重点关注
              {focusBadgeCount > 0 && (
                <span className="seg-count seg-count-accent">{focusBadgeCount}</span>
              )}
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === 'faults'}
              className={`seg-btn ${activeTab === 'faults' ? 'active' : ''}`}
              onClick={() => onTabChange('faults')}
            >
              显性故障 <span className="seg-count">{activeIssues.length}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === 'opportunities'}
              className={`seg-btn ${activeTab === 'opportunities' ? 'active' : ''}`}
              onClick={() => onTabChange('opportunities')}
            >
              缓存与效能优化 <span className="seg-count">{opportunities.length}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === 'resolved'}
              className={`seg-btn ${activeTab === 'resolved' ? 'active' : ''}`}
              onClick={() => onTabChange('resolved')}
            >
              近期已恢复 <span className="seg-count">{resolvedIssues.length}</span>
            </button>
          </div>

          {showViewToggle && (
            <div className="seg-group seg-compact" role="group" aria-label="展示视图切换">
              <button
                type="button"
                className={`seg-btn ${viewMode === 'leaderboard' ? 'active' : ''}`}
                onClick={() => setViewMode('leaderboard')}
              >
                <List size={12} /> 排行榜
              </button>
              <button
                type="button"
                className={`seg-btn ${viewMode === 'heatmap' ? 'active' : ''}`}
                onClick={() => setViewMode('heatmap')}
              >
                <LayoutGrid size={12} /> 热力图
              </button>
            </div>
          )}
        </div>
      </div>

      {/* Sub-Filter Bar + Key Cache Comparison Matrix Toggle for Opportunities Tab */}
      {activeTab === 'opportunities' && (
        <div className="opp-subbar">
          <div className="opp-chip-group" role="tablist" aria-label="效能优化分类">
            <button
              type="button"
              role="tab"
              aria-selected={oppSubFilter === 'all'}
              className={`opp-chip ${oppSubFilter === 'all' ? 'active' : ''}`}
              onClick={() => onOppSubFilterChange('all')}
            >
              全部优化 <span className="mono">{oppCounts.all}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={oppSubFilter === 'cache'}
              className={`opp-chip tone-jade ${oppSubFilter === 'cache' ? 'active' : ''}`}
              onClick={() => onOppSubFilterChange('cache')}
            >
              缓存真伪与撕裂 <span className="mono">{oppCounts.cache}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={oppSubFilter === 'wait'}
              className={`opp-chip tone-amber ${oppSubFilter === 'wait' ? 'active' : ''}`}
              onClick={() => onOppSubFilterChange('wait')}
            >
              串行空等税 <span className="mono">{oppCounts.wait}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={oppSubFilter === 'cost'}
              className={`opp-chip tone-cobalt ${oppSubFilter === 'cost' ? 'active' : ''}`}
              onClick={() => onOppSubFilterChange('cost')}
            >
              对冲沉没成本 <span className="mono">{oppCounts.cost}</span>
            </button>
          </div>

          {cacheMatrix.length > 0 && (
            <button
              type="button"
              className={`btn btn-sm opp-matrix-toggle ${showCacheMatrix ? 'is-open' : ''}`}
              onClick={() => setShowCacheMatrix((v) => !v)}
              aria-expanded={showCacheMatrix}
            >
              <Table2 size={12} />
              <span>密钥缓存对照表 ({cacheMatrix.length})</span>
            </button>
          )}
        </div>
      )}

      {/* Toggleable Per-Model Key Cache Comparison Table */}
      {activeTab === 'opportunities' && showCacheMatrix && cacheMatrix.length > 0 && (
        <div className="cache-matrix-panel">
          <div className="cache-matrix-head">
            <span className="cache-matrix-title">同模型密钥缓存真伪对照（近 {opportunityWindow}）</span>
            <span className="text-muted">横向对比同一模型下最优 vs 偏低密钥，一眼区分假低缓渠道</span>
          </div>
          <div className="cache-matrix-list">
            {cacheMatrix.map((row) => {
              const sortedKeys = [...(row.keys ?? [])].sort(
                (a, b) => b.cache_hit_ratio - a.cache_hit_ratio,
              );
              const bestKey = sortedKeys[0];
              const worstKey = sortedKeys[sortedKeys.length - 1];
              const bestPct = Math.max(0, Math.min(100, row.best_cache_hit_ratio * 100));

              return (
                <div key={row.model_ref} className="cache-matrix-model">
                  <div className="cache-matrix-model-head">
                    <div className="cache-matrix-model-left">
                      <span className="mono cache-matrix-model-name">{row.model_ref}</span>
                      <span
                        className={`badge ${row.spread_pp >= 15 ? 'badge-crit' : row.spread_pp >= 6 ? 'badge-warn' : 'badge-ok'} mono`}
                      >
                        差值 {row.spread_pp.toFixed(1)}pp
                      </span>
                      {bestKey && worstKey && sortedKeys.length > 1 && (
                        <span className="cache-matrix-vs mono text-muted">
                          {shortKeyLabel(bestKey.provider_name, bestKey.provider_ref, bestKey.key_name, bestKey.key_ref)}{' '}
                          <strong className="text-ok">{formatPct(bestKey.cache_hit_ratio, 1)}</strong>
                          {' vs '}
                          {shortKeyLabel(worstKey.provider_name, worstKey.provider_ref, worstKey.key_name, worstKey.key_ref)}{' '}
                          <strong className={row.spread_pp >= 12 ? 'text-crit' : 'text-warn'}>
                            {formatPct(worstKey.cache_hit_ratio, 1)}
                          </strong>
                        </span>
                      )}
                    </div>
                    <span className="mono text-muted cache-matrix-gap">
                      总缺口 {formatTokensShort(row.total_gap_tokens)} tok
                    </span>
                  </div>

                  <div className="cache-matrix-keys">
                    {sortedKeys.map((k, kIdx) => {
                      const pct = Math.max(0, Math.min(100, k.cache_hit_ratio * 100));
                      const isBest = kIdx === 0 || k.delta_from_best_pp <= 0.5;
                      const barCls =
                        k.delta_from_best_pp >= 18
                          ? 'crit'
                          : k.delta_from_best_pp >= 7
                            ? 'warn'
                            : 'ok';
                      const matchedOpp = findMatchingOpportunity(row.model_ref, k.provider_ref, k.key_ref);
                      const label = shortKeyLabel(k.provider_name, k.provider_ref, k.key_name, k.key_ref);

                      const content = (
                        <>
                          <span className="cm-key-name" title={label}>
                            {label}
                            {isBest && <span className="badge badge-ok cm-best-pill">最优</span>}
                          </span>
                          <div className="cm-bar-track" title={`命中 ${formatPct(k.cache_hit_ratio, 1)} · 同模型最优 ${formatPct(row.best_cache_hit_ratio, 1)}`}>
                            <div className={`cm-bar-fill ${barCls}`} style={{ width: `${Math.max(3, pct).toFixed(1)}%` }} />
                            {bestPct > 5 && (
                              <span className="cm-best-marker" style={{ left: `${bestPct.toFixed(1)}%` }} />
                            )}
                          </div>
                          <span className={`cm-ratio mono ${barCls === 'crit' ? 'text-crit' : barCls === 'warn' ? 'text-warn' : 'text-ok'}`}>
                            {formatPct(k.cache_hit_ratio, 1)}
                          </span>
                          <span className="cm-delta mono text-muted">
                            {isBest ? '基准' : `-${k.delta_from_best_pp.toFixed(1)}pp`}
                          </span>
                          <span className="cm-meta mono text-muted">
                            {k.requests.toLocaleString()}次 · 缺{formatTokensShort(k.cache_gap_tokens)}
                            {k.failover_requests > 0 ? ` · 切${k.failover_requests}` : ''}
                          </span>
                        </>
                      );

                      return matchedOpp ? (
                        <button
                          key={`${k.provider_ref}-${k.key_ref}-${kIdx}`}
                          type="button"
                          className="cm-key-row is-clickable"
                          onClick={() => onSelectOpportunity(matchedOpp)}
                          title="点击进入该密钥的缓存真伪趋势与瀑布"
                        >
                          {content}
                        </button>
                      ) : (
                        <div key={`${k.provider_ref}-${k.key_ref}-${kIdx}`} className="cm-key-row">
                          {content}
                        </div>
                      );
                    })}
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}

      {/* Calm note when focus mode auto-falls back to top isolated items */}
      {isFallbackIsolated && (
        <div className="focus-calm-bar">
          <CheckCircle2 size={14} className="text-ok" />
          <span>
            当前无普遍扩散故障或高优优化机会，以下展示前 {faultItems.length} 条个别偶发波动
            {activeIssues.length > faultItems.length ? `（共 ${activeIssues.length} 条）` : ''}
          </span>
          {activeIssues.length > faultItems.length && (
            <button type="button" className="btn-ghost-link" onClick={() => onTabChange('faults')}>
              查看全部显性故障 <ChevronRight size={12} />
            </button>
          )}
        </div>
      )}

      {/* ===================== BODY BY ACTIVE TAB ===================== */}
      {activeTab === 'opportunities' ? (
        !opportunitiesSupported ? (
          <div className="calm-empty">
            <div className="calm-empty-icon">
              <Sparkles size={20} />
            </div>
            <div>
              <div className="calm-empty-title">当前数据源尚未启用效能机会采集</div>
              <div className="calm-empty-sub">
                安装只读函数 `pulse_read.opportunity_5m_v1` 后，将自动识别密钥假低缓、串行空等税与对冲沉没成本。
              </div>
            </div>
          </div>
        ) : filteredOpportunities.length === 0 ? (
          <div className="calm-empty">
            <div className="calm-empty-icon">
              <CheckCircle2 size={22} />
            </div>
            <div>
              <div className="calm-empty-title">
                {oppSubFilter === 'all'
                  ? `近 ${opportunityWindow} 暂未发现显著可回收效能损耗`
                  : `近 ${opportunityWindow} 该分类暂无显著可回收损耗项`}
              </div>
              <div className="calm-empty-sub">
                各模型密钥缓存命中、切流等待与对冲成本均处于健康区间；可切换上方 24h / 7d 窗口查看更长周期。
              </div>
            </div>
            {oppSubFilter !== 'all' && opportunities.length > 0 && (
              <div className="calm-empty-actions">
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => onOppSubFilterChange('all')}
                >
                  查看全部优化 ({opportunities.length})
                </button>
              </div>
            )}
          </div>
        ) : (
          <div className="surface-body-scroll">
            <div className="lb-list">
              {filteredOpportunities.map((item, idx) => renderOpportunityRow(item, idx))}
            </div>
          </div>
        )
      ) : activeTab === 'focus' ? (
        faultItems.length === 0 && focusOpportunities.length === 0 ? (
          <div className="calm-empty">
            <div className="calm-empty-icon">
              <CheckCircle2 size={22} />
            </div>
            <div>
              <div className="calm-empty-title">当前全站运行平稳，未发现高优故障或隐性损耗</div>
              <div className="calm-empty-sub">
                全部上游通道、密钥缓存命中与模型体验均处于健康水位；可随时点开右侧走势或下方模型表查看历史波动。
              </div>
            </div>
            <div className="calm-empty-actions">
              {resolvedIssues.length > 0 && (
                <button type="button" className="btn btn-sm" onClick={() => onTabChange('resolved')}>
                  查看近期已恢复 ({resolvedIssues.length})
                </button>
              )}
              <button type="button" className="btn btn-sm" onClick={onOpenPlatformTrend}>
                查看全站趋势 <ChevronRight size={13} />
              </button>
            </div>
          </div>
        ) : (
          <div className="surface-body-scroll">
            {faultItems.length > 0 && (
              <>
                {focusOpportunities.length > 0 && (
                  <div className="focus-section-divider">
                    <span>显性故障 · 优先止血 ({faultItems.length})</span>
                    {activeIssues.length > faultItems.length && (
                      <button
                        type="button"
                        className="btn-ghost-link"
                        onClick={() => onTabChange('faults')}
                      >
                        全部显性故障 ({activeIssues.length}) <ChevronRight size={11} />
                      </button>
                    )}
                  </div>
                )}
                <div className="lb-list">
                  {faultItems.map((issue, idx) => renderFaultRow(issue, idx, false))}
                </div>
              </>
            )}

            {focusOpportunities.length > 0 && (
              <>
                <div className="focus-section-divider is-opp">
                  <span>隐性效能泄漏 · 高收益可回收 ({focusOpportunities.length})</span>
                  <button
                    type="button"
                    className="btn-ghost-link"
                    onClick={() => onTabChange('opportunities')}
                  >
                    全部优化 ({opportunities.length}) <ChevronRight size={11} />
                  </button>
                </div>
                <div className="lb-list">
                  {focusOpportunities.map((item, idx) => renderOpportunityRow(item, idx))}
                </div>
              </>
            )}
          </div>
        )
      ) : faultItems.length === 0 ? (
        <div className="calm-empty">
          <div className="calm-empty-icon">
            <CheckCircle2 size={22} />
          </div>
          <div>
            <div className="calm-empty-title">
              {!isResolved ? '当前全站运行平稳，未发现活跃显性故障' : '近期暂无已恢复的历史故障记录'}
            </div>
            <div className="calm-empty-sub">
              {!isResolved
                ? '可切换到「缓存与效能优化」排查 200-OK 背后的隐性等待税、假低缓密钥与对冲沉没成本。'
                : '当活跃异常自动收敛恢复后，会自动归档至此供复盘对照。'}
            </div>
          </div>
          <div className="calm-empty-actions">
            {!isResolved && opportunities.length > 0 && (
              <button type="button" className="btn btn-sm" onClick={() => onTabChange('opportunities')}>
                查看缓存与效能优化 ({opportunities.length})
              </button>
            )}
            <button type="button" className="btn btn-sm" onClick={onOpenPlatformTrend}>
              查看全站趋势 <ChevronRight size={13} />
            </button>
          </div>
        </div>
      ) : (
        <div className="surface-body-scroll">
          {viewMode === 'leaderboard' ? (
            <div className="lb-list">
              {faultItems.map((issue, idx) => renderFaultRow(issue, idx, isResolved))}
            </div>
          ) : (
            <HeatmapView items={faultItems} resolved={isResolved} onSelectIssue={onSelectIssue} />
          )}
        </div>
      )}

      {/* Compact footer bar showing collapsed isolated count in focus mode */}
      {hiddenIsolatedCount > 0 && (
        <div className="surface-foot">
          <span className="text-muted">
            已折叠 {hiddenIsolatedCount} 条个别偶发波动，聚焦高影响故障与优化机会
          </span>
          <button type="button" className="btn-ghost-link" onClick={() => onTabChange('faults')}>
            查看全部显性故障 ({activeIssues.length}) <ChevronRight size={12} />
          </button>
        </div>
      )}
    </section>
  );
}

function HeatmapView({
  items,
  resolved,
  onSelectIssue,
}: {
  items: Phenomenon[];
  resolved: boolean;
  onSelectIssue: (issue: Phenomenon) => void;
}) {
  const topItems = items.slice(0, 2);
  const restItems = items.slice(2);

  const renderTile = (issue: Phenomenon, sizeCls: 'large' | 'compact') => {
    const prev = prevalenceInfo(issue.prevalence_level);
    const heatCls = resolved
      ? 'heat-ok'
      : prev.cls === 'crit'
        ? 'heat-crit'
        : prev.cls === 'warn'
          ? 'heat-warn'
          : prev.cls === 'cobalt'
            ? 'heat-cobalt'
            : 'heat-stone';
    const weight = Math.max(0.85, (issue.prevalence_score ?? issue.hot_score ?? 35) / 50);

    return (
      <button
        key={issue.id}
        type="button"
        className={`tm-tile ${heatCls} ${sizeCls}`}
        style={sizeCls === 'large' ? { flex: weight } : undefined}
        onClick={() => onSelectIssue(issue)}
      >
        <div className="tm-top">
          <span className={`badge badge-${resolved ? 'ok' : prev.cls}`}>
            {resolved ? '已恢复' : prev.label}
          </span>
          <span className="badge badge-neutral tm-domain-pill">
            {impactDomainLabel(issue.impact_domain)}
          </span>
        </div>

        <div className="tm-body">
          <div className="tm-title">{displayIssueTitle(issue)}</div>
          <div className={`tm-kpi mono ${resolved ? 'ok' : prev.cls}`}>
            {formatPct(issue.failure_ratio, 1)} 失败
            {issue.baseline_failure_ratio > 0 ? (
              <span className="tm-kpi-base">（基线 {formatPct(issue.baseline_failure_ratio, 1)}）</span>
            ) : null}
          </div>
          <div className="tm-cause">{formatBalanceDisplay(displayIssueSubtitle(issue))}</div>
        </div>

        <div className="tm-foot">
          <span className="mono">
            波及 {issue.affected_users} 人 · {formatDurationSec(issue.duration_seconds)}
          </span>
          <span className="tm-cta">趋势 ›</span>
        </div>
      </button>
    );
  };

  return (
    <div className="treemap-wrap">
      <div className="treemap-board">
        {topItems.length > 0 && (
          <div className="tm-row r1">
            {topItems.map((issue) => renderTile(issue, 'large'))}
          </div>
        )}
        {restItems.length > 0 && (
          <div className="tm-grid">
            {restItems.map((issue) => renderTile(issue, 'compact'))}
          </div>
        )}
      </div>

      <div className="tm-legend">
        <div className="legend-items">
          <span><i className="legend-swatch sw-crit" />普遍热点</span>
          <span><i className="legend-swatch sw-warn" />较常见</span>
          <span><i className="legend-swatch sw-cobalt" />局部波动</span>
          <span><i className="legend-swatch sw-stone" />个别偶发</span>
        </div>
        <span>点击色块进入趋势时间轴</span>
      </div>
    </div>
  );
}
