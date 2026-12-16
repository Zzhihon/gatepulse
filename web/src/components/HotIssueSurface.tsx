import { useMemo, useState } from 'react';
import {
  ArrowRightLeft,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  ClipboardCheck,
  LayoutGrid,
  List,
  ShieldCheck,
  Sparkles,
  Table2,
  TrendingDown,
} from 'lucide-react';
import type {
  CacheTruthModelRow,
  ClientProtocolRow,
  FailoverPairRow,
  OpportunityItem,
  OpportunityTaxType,
  OpportunityWindow,
  Phenomenon,
  ProviderCrossModelRow,
  StageTimingsBreakdown,
  TuningListResponse,
  TuningWindow,
} from '../types/api';
import {
  cleanProviderDisplay,
  displayIssueSubtitle,
  displayIssueTitle,
  formatBalanceDisplay,
  formatDurationSec,
  formatIssueUserImpact,
  formatLatencyMs,
  formatOpportunityBillCompact,
  formatOpportunityTitle,
  formatOpportunityTrigger,
  formatPct,
  formatTokensShort,
  formatUSD,
  impactDomainLabel,
  isRawUUID,
  isRescuedIssue,
  issueSpecialBadges,
  opportunityTaxInfo,
  prevalenceInfo,
} from '../utils/format';
import {
  buildSurfaceIssueSections,
  groupIssuesForDisplay,
  type IssueGroup,
} from '../utils/issueGroups';
import { TrafficClientsPanel } from './TrafficClientsPanel';
import { TuningCheckpointsPanel } from './TuningCheckpointsPanel';

export type SurfaceTab = 'focus' | 'faults' | 'opportunities' | 'resolved';
export type OppSubFilter = 'all' | OpportunityTaxType;
export type OppCompanionView = 'ranking' | 'cache_matrix' | 'traffic_clients' | 'tuning';

interface HotIssueSurfaceProps {
  activeIssues: Phenomenon[];
  resolvedIssues: Phenomenon[];
  opportunities: OpportunityItem[];
  cacheMatrix: CacheTruthModelRow[];
  clientProtocols: ClientProtocolRow[];
  failoverPairs: FailoverPairRow[];
  providerCrossModel: ProviderCrossModelRow[];
  stageTimings?: StageTimingsBreakdown;
  opportunitiesSupported: boolean;
  opportunityWindow: OpportunityWindow;
  activeTab: SurfaceTab;
  oppSubFilter: OppSubFilter;
  oppView: OppCompanionView;
  tuningData: TuningListResponse | null;
  tuningWindow: TuningWindow;
  tuningLoading: boolean;
  tuningError: string;
  onTabChange: (tab: SurfaceTab) => void;
  onOppSubFilterChange: (sub: OppSubFilter) => void;
  onOppViewChange: (view: OppCompanionView) => void;
  onTuningWindowChange: (win: TuningWindow) => void;
  onDeleteTuning: (id: string) => Promise<void>;
  onRetryTuning: () => void;
  onSelectIssue: (issue: Phenomenon) => void;
  onSelectOpportunity: (item: OpportunityItem) => void;
  onOpenPlatformTrend: () => void;
}

type SurfaceMode = 'leaderboard' | 'heatmap';

const HIGH_SIGNAL_LEVELS = new Set(['widespread', 'frequent', 'localized']);

function isProminentIssue(it: Phenomenon): boolean {
  if (isRescuedIssue(it)) return false;
  if (HIGH_SIGNAL_LEVELS.has(it.prevalence_level ?? '')) return true;
  if (it.entity_kind === 'family') return true;
  if (it.is_precursor) return true;
  if (
    it.cause === 'family_supply_precursor' ||
    it.cause === 'family_supply_outage' ||
    it.cause === 'gateway_pool_exhausted'
  ) {
    return true;
  }
  return false;
}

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
  clientProtocols,
  failoverPairs,
  providerCrossModel,
  stageTimings,
  opportunitiesSupported,
  opportunityWindow,
  activeTab,
  oppSubFilter,
  oppView,
  tuningData,
  tuningWindow,
  tuningLoading,
  tuningError,
  onTabChange,
  onOppSubFilterChange,
  onOppViewChange,
  onTuningWindowChange,
  onDeleteTuning,
  onRetryTuning,
  onSelectIssue,
  onSelectOpportunity,
  onOpenPlatformTrend,
}: HotIssueSurfaceProps) {
  const [viewMode, setViewMode] = useState<SurfaceMode>('leaderboard');
  const [rescuedExpandedOverride, setRescuedExpandedOverride] = useState<boolean | null>(null);
  const [expandedGroups, setExpandedGroups] = useState<Record<string, boolean>>({});

  const toggleGroup = (groupKey: string) => {
    setExpandedGroups((prev) => ({ ...prev, [groupKey]: !prev[groupKey] }));
  };

  const allActiveSections = useMemo(
    () => buildSurfaceIssueSections(activeIssues),
    [activeIssues],
  );

  const penetratingActive = useMemo(
    () => activeIssues.filter((it) => !isRescuedIssue(it)),
    [activeIssues],
  );

  const highSignalIssues = useMemo(
    () => penetratingActive.filter(isProminentIssue),
    [penetratingActive],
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
    if (oppSubFilter === 'wait') {
      return opportunities.filter((o) => o.tax_type === 'wait' || o.kind === 'midstream_retry');
    }
    return opportunities.filter((o) => o.tax_type === oppSubFilter);
  }, [opportunities, oppSubFilter]);

  const tuningCount = tuningData?.items?.length ?? 0;

  const isFallbackIsolated =
    activeTab === 'focus' &&
    highSignalIssues.length === 0 &&
    focusOpportunities.length === 0 &&
    allActiveSections.rescuedRawCount === 0 &&
    penetratingActive.length > 0;

  const hiddenIsolatedCount =
    activeTab === 'focus' && highSignalIssues.length > 0
      ? Math.max(0, penetratingActive.length - highSignalIssues.length)
      : 0;

  const focusPenetratingItems = useMemo(() => {
    if (highSignalIssues.length > 0) return highSignalIssues;
    if (focusOpportunities.length === 0 && allActiveSections.rescuedRawCount === 0) {
      return penetratingActive.slice(0, 5);
    }
    return [];
  }, [highSignalIssues, focusOpportunities.length, allActiveSections.rescuedRawCount, penetratingActive]);

  const focusPenetratingGroups = useMemo(
    () => groupIssuesForDisplay(focusPenetratingItems),
    [focusPenetratingItems],
  );

  const faultItems = useMemo(() => {
    if (activeTab === 'resolved') return resolvedIssues;
    if (activeTab === 'faults') return activeIssues;
    if (activeTab === 'focus') return focusPenetratingItems;
    return [];
  }, [activeTab, activeIssues, resolvedIssues, focusPenetratingItems]);

  const isResolved = activeTab === 'resolved';
  const showViewToggle = activeTab === 'faults' || activeTab === 'resolved';
  const focusBadgeCount = highSignalIssues.length + focusOpportunities.length;

  // Rescued section defaults collapsed whenever penetrating faults exist; auto-expands when zero penetrating faults exist in 'faults' tab.
  const isRescuedExpanded = (hasPenetrating: boolean) => {
    if (rescuedExpandedOverride !== null) return rescuedExpandedOverride;
    return !hasPenetrating && activeTab === 'faults';
  };

  const findMatchingOpportunity = (modelRef: string, providerRef: string, keyRef: string) =>
    opportunities.find(
      (o) =>
        o.kind === 'cache_truth' &&
        o.model_ref === modelRef &&
        o.provider_ref === providerRef &&
        o.key_ref === keyRef,
    );

  const renderFaultRow = (
    issue: Phenomenon,
    idx: number,
    resolved: boolean,
    group?: IssueGroup,
  ) => {
    const rank = idx + 1;
    const prev = prevalenceInfo(issue.prevalence_level);
    const specialBadges = issueSpecialBadges(issue);
    const isRescued = !resolved && isRescuedIssue(issue);
    const isPrecursor = Boolean(issue.is_precursor || issue.cause === 'family_supply_precursor');
    const isCritCause =
      issue.cause === 'gateway_pool_exhausted' || issue.cause === 'family_supply_outage';
    const effectivePrevCls: 'crit' | 'warn' | 'cobalt' | 'ok' | 'neutral' =
      prev.cls === 'neutral'
        ? isCritCause
          ? 'crit'
          : isPrecursor || issue.entity_kind === 'family'
            ? 'warn'
            : prev.cls
        : prev.cls;
    const effectivePrevLabel =
      prev.cls === 'neutral'
        ? isCritCause
          ? '高优'
          : isPrecursor
            ? '先兆'
            : issue.entity_kind === 'family'
              ? '家族'
              : prev.label
        : prev.label;
    const score = Math.max(8, Math.min(100, Math.round(issue.prevalence_score ?? issue.hot_score ?? 25)));
    const rankCls = resolved || isRescued
      ? ''
      : effectivePrevCls === 'crit' || (rank <= 2 && effectivePrevCls === 'warn')
        ? 'top-crit'
        : effectivePrevCls === 'warn' || effectivePrevCls === 'cobalt' || isPrecursor
          ? 'top-warn'
          : '';
    const failCls = isRescued
      ? 'text-muted'
      : issue.failure_ratio >= 0.4
        ? 'text-crit'
        : issue.failure_ratio >= 0.12
          ? 'text-warn'
          : 'text-muted';
    const latMs = issue.p95_latency_ms || issue.p95_ttft_ms;
    const subtitle = formatBalanceDisplay(displayIssueSubtitle(issue));
    const isQuietRetired = resolved && issue.resolution_kind === 'quiet_retired';
    const rowToneCls = resolved
      ? ''
      : isRescued
        ? 'is-rescued'
        : isCritCause
          ? 'is-family-crit'
          : isPrecursor
            ? 'is-precursor'
            : '';

    const userImpact = formatIssueUserImpact(issue);
    const hasFoldedChildren = Boolean(group && group.kind !== 'single' && group.children.length > 0);
    const isGroupOpen = Boolean(group && expandedGroups[group.key]);
    const rowTitle =
      group && group.kind === 'provider' && group.providerLabel
        ? `${group.providerLabel} · ${issue.model_ref || displayIssueTitle(issue)}`
        : displayIssueTitle(issue);

    const subMetricParts: string[] = [];
    if (userImpact.detail) {
      subMetricParts.push(userImpact.detail);
    }
    subMetricParts.push(`失败 ${issue.failed_requests}/${issue.eligible_requests}`);
    if (latMs > 0) {
      subMetricParts.push(formatLatencyMs(latMs));
    }

    const rowInner = (
      <>
        <span className={`lb-rank ${rankCls}`}>#{rank}</span>

        <div className="lb-prev-col">
          <span
            className={`badge badge-${isQuietRetired ? 'neutral' : resolved ? 'ok' : effectivePrevCls}`}
            title={
              isQuietRetired
                ? '流量自然回落后静默归档'
                : isRescued
                  ? '上游通道异常已由网关容灾自动切流兜底，用户侧 0 报错'
                  : undefined
            }
          >
            {isQuietRetired ? '静默退潮' : resolved ? '已恢复' : effectivePrevLabel}
          </span>
          <div className="heat-track" title={`普遍度热度 ${score}`}>
            <div
              className={`heat-fill ${resolved ? 'ok' : effectivePrevCls}`}
              style={{ width: `${score}%` }}
            />
          </div>
        </div>

        <div className="lb-main-col">
          <div className="lb-title-line">
            <span className="lb-title" title={rowTitle}>
              {rowTitle}
            </span>
            {hasFoldedChildren && group && (
              <button
                type="button"
                className={`lb-group-toggle ${isGroupOpen ? 'is-open' : ''}`}
                onClick={(e) => {
                  e.stopPropagation();
                  toggleGroup(group.key);
                }}
                aria-expanded={isGroupOpen}
                title={isGroupOpen ? '收起关联子项' : '展开查看该分组下全部异常'}
              >
                <span>{group.foldedLabel}</span>
                {isGroupOpen ? <ChevronDown size={11} /> : <ChevronRight size={11} />}
              </button>
            )}
            {specialBadges.map((b) => (
              <span key={b.label} className={`badge badge-${b.cls} lb-domain-tag`}>
                {b.label}
              </span>
            ))}
            <span className="badge badge-neutral lb-domain-tag">
              {impactDomainLabel(issue.impact_domain)}
            </span>
            {issue.failover_rescued && issue.rescued_ratio > 0 && (
              <span className="badge badge-cobalt lb-domain-tag">
                容灾 {formatPct(issue.rescued_ratio, 0)}
              </span>
            )}
          </div>
          <div className="lb-sub" title={subtitle}>
            {subtitle}
          </div>
        </div>

        <div className="lb-metric-col" title={userImpact.tooltip}>
          <div className="lb-metric-primary mono">
            <span
              className={
                userImpact.isRescuedZero
                  ? 'text-ok'
                  : userImpact.isCrit
                    ? 'text-crit'
                    : ''
              }
            >
              {userImpact.primary}
            </span>
            <span className="text-muted">·</span>
            <span className={failCls}>{formatPct(issue.failure_ratio, 1)}</span>
          </div>
          <div className="lb-metric-sub mono">{subMetricParts.join(' · ')}</div>
        </div>

        <div className="lb-right-col">
          <span className="lb-dur" title={formatDurationSec(issue.duration_seconds)}>
            {formatDurationSec(issue.duration_seconds)}
          </span>
          <span className="lb-cta">
            趋势 <ChevronRight size={12} />
          </span>
        </div>
      </>
    );

    if (!hasFoldedChildren || !group) {
      return (
        <button
          key={issue.id}
          type="button"
          className={`lb-row ${rowToneCls}`}
          onClick={() => onSelectIssue(issue)}
        >
          {rowInner}
        </button>
      );
    }

    return (
      <div key={group.key} className="lb-group">
        <div
          role="button"
          tabIndex={0}
          className={`lb-row ${rowToneCls} is-group-parent`}
          onClick={() => onSelectIssue(issue)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' || e.key === ' ') {
              e.preventDefault();
              onSelectIssue(issue);
            }
          }}
        >
          {rowInner}
        </div>
        {isGroupOpen && (
          <div className="lb-children-list" role="region" aria-label="展开的同源子项">
            {group.children.map((child) => {
              const childImpact = formatIssueUserImpact(child);
              const childSub = formatBalanceDisplay(displayIssueSubtitle(child));
              return (
                <button
                  key={child.id}
                  type="button"
                  className="lb-child-row"
                  onClick={() => onSelectIssue(child)}
                >
                  <div className="lb-child-main">
                    <span className="lb-child-title mono">{displayIssueTitle(child)}</span>
                    <span className="badge badge-neutral lb-domain-tag">
                      {impactDomainLabel(child.impact_domain)}
                    </span>
                    <span className="lb-child-sub" title={childSub}>
                      {childSub}
                    </span>
                  </div>
                  <div className="lb-child-meta mono" title={childImpact.tooltip}>
                    <span className={childImpact.isRescuedZero ? 'text-ok' : ''}>
                      {childImpact.primary}
                    </span>
                    {childImpact.detail ? <span className="text-muted">· {childImpact.detail}</span> : null}
                    <span className="text-muted">·</span>
                    <span>{formatPct(child.failure_ratio, 1)}</span>
                    <span className="text-muted">
                      ({child.failed_requests}/{child.eligible_requests})
                    </span>
                    <span className="lb-cta">
                      趋势 <ChevronRight size={11} />
                    </span>
                  </div>
                </button>
              );
            })}
          </div>
        )}
      </div>
    );
  };

  const renderRescuedSection = (hasPenetrating: boolean) => {
    if (allActiveSections.rescued.length === 0) return null;
    const expanded = isRescuedExpanded(hasPenetrating);
    return (
      <div className="rescued-section">
        <button
          type="button"
          className={`rescued-section-toggle ${expanded ? 'is-open' : ''}`}
          onClick={() => setRescuedExpandedOverride(!expanded)}
          aria-expanded={expanded}
        >
          <span className="rescued-toggle-left">
            <ShieldCheck size={13} className="text-ok" />
            <span>
              已容灾兜底 · 渠道隐患 ({allActiveSections.rescuedRawCount})
            </span>
            {allActiveSections.rescuedProviderSummary && (
              <span className="rescued-toggle-summary">
                {allActiveSections.rescuedProviderSummary}（用户侧 0 报错）
              </span>
            )}
          </span>
          <span className="rescued-toggle-cta">
            {expanded ? '收起' : '展开'}
            {expanded ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
          </span>
        </button>
        {expanded && (
          <div className="lb-list rescued-list">
            {allActiveSections.rescued.map((grp, idx) =>
              renderFaultRow(grp.primary, idx, false, grp),
            )}
          </div>
        )}
      </div>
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
            {item.margin_inverted && (
              <span
                className="badge badge-crit opp-trigger-pill"
                title="平台保底补贴高于用户实付或占比超过 50%"
              >
                毛利倒挂
              </span>
            )}
            {item.kind === 'cache_truth' && item.benchmark_low_sample && (
              <span
                className="badge badge-warn opp-trigger-pill opp-sample-pill"
                title="同模型最优基准样本量偏少，对比仅供参考"
              >
                样本偏少
              </span>
            )}
          </div>
          <div className="opp-sub" title={preview}>
            {preview}
          </div>
        </div>

        <div className="opp-bill-col">
          <div className={`opp-bill-primary mono ${bill.primaryCls}`} title={bill.primary}>
            {bill.primary}
          </div>
          <div className="opp-bill-sub mono" title={bill.sub}>
            {bill.sub}
          </div>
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

      {/* Companion View Toggle Bar + Sub-Filter Chips for Opportunities Tab */}
      {activeTab === 'opportunities' && (
        <div className="opp-subbar">
          <div className="opp-view-bar" role="tablist" aria-label="效能优化子视图">
            <button
              type="button"
              role="tab"
              aria-selected={oppView === 'ranking'}
              className={`opp-view-chip ${oppView === 'ranking' ? 'active' : ''}`}
              onClick={() => onOppViewChange('ranking')}
            >
              <TrendingDown size={12} />
              <span>优化排行</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={oppView === 'cache_matrix'}
              className={`opp-view-chip ${oppView === 'cache_matrix' ? 'active' : ''}`}
              onClick={() => onOppViewChange('cache_matrix')}
            >
              <Table2 size={12} />
              <span>密钥缓存对照 ({cacheMatrix.length})</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={oppView === 'traffic_clients'}
              className={`opp-view-chip ${oppView === 'traffic_clients' ? 'active' : ''}`}
              onClick={() => onOppViewChange('traffic_clients')}
            >
              <ArrowRightLeft size={12} />
              <span>切流与客户端</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={oppView === 'tuning'}
              className={`opp-view-chip ${oppView === 'tuning' ? 'active' : ''}`}
              onClick={() => onOppViewChange('tuning')}
            >
              <ClipboardCheck size={12} />
              <span>调优验效 ({tuningCount})</span>
            </button>
          </div>

          {oppView === 'ranking' && (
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
          )}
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
        oppView === 'tuning' ? (
          <div className="surface-body-scroll is-expanded">
            <TuningCheckpointsPanel
              data={tuningData}
              window={tuningWindow}
              loading={tuningLoading}
              error={tuningError}
              onWindowChange={onTuningWindowChange}
              onDelete={onDeleteTuning}
              onRetry={onRetryTuning}
            />
          </div>
        ) : !opportunitiesSupported ? (
          <div className="calm-empty">
            <div className="calm-empty-icon">
              <Sparkles size={20} />
            </div>
            <div>
              <div className="calm-empty-title">当前数据源尚未启用效能机会采集</div>
              <div className="calm-empty-sub">
                安装只读函数 `pulse_read.opportunity_5m_v2` 后，将自动识别密钥假低缓、保底补贴倒挂、切流损耗与串行空等税。
              </div>
            </div>
          </div>
        ) : oppView === 'cache_matrix' ? (
          cacheMatrix.length === 0 ? (
            <div className="calm-empty">
              <div className="calm-empty-icon">
                <Table2 size={20} />
              </div>
              <div>
                <div className="calm-empty-title">近 {opportunityWindow} 暂无密钥缓存对照样本</div>
                <div className="calm-empty-sub">
                  当同一模型存在足够缓存理论 Token 样本时，将在此横向展示上游实测缓存、保底缓存与平台补贴。
                </div>
              </div>
            </div>
          ) : (
            <div className="surface-body-scroll is-expanded">
              <div className="cache-matrix-panel is-standalone">
                <div className="cache-matrix-head">
                  <span className="cache-matrix-title">同模型密钥缓存真伪与保底补贴对照（近 {opportunityWindow}）</span>
                  <span className="text-muted">实测上游缓存 vs 用户保底缓存，一眼识别假低缓与毛利倒挂密钥</span>
                </div>
                <div className="cache-matrix-list">
                  {cacheMatrix.map((row) => {
                    const sortedKeys = [...(row.keys ?? [])].sort(
                      (a, b) => b.cache_hit_ratio - a.cache_hit_ratio,
                    );
                    const bestPct = Math.max(0, Math.min(100, row.best_cache_hit_ratio * 100));
                    const bestSamples = row.best_sample_count ?? 0;
                    const rowSubsidy = row.total_subsidy_usd ?? 0;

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
                            <span className="cache-matrix-vs mono text-muted">
                              最优 <strong className="text-ok">{formatPct(row.best_cache_hit_ratio, 1)}</strong>
                              {bestSamples > 0 ? ` · ${bestSamples.toLocaleString()} 次` : ''}
                            </span>
                            {row.benchmark_low_sample && (
                              <span
                                className="badge badge-warn cm-best-pill"
                                title="该模型最优基准样本量偏少，对比仅供参考"
                              >
                                样本偏少
                              </span>
                            )}
                          </div>
                          <div className="cache-matrix-model-right mono">
                            {rowSubsidy > 0 && (
                              <span className="badge badge-warn cm-subsidy-head">
                                补贴 {formatUSD(rowSubsidy)}
                              </span>
                            )}
                            <span className="text-muted cache-matrix-gap">
                              总缺口 {formatTokensShort(row.total_gap_tokens)} tok
                            </span>
                          </div>
                        </div>

                        <div className="cache-matrix-keys">
                          {sortedKeys.map((k, kIdx) => {
                            const pct = Math.max(0, Math.min(100, k.cache_hit_ratio * 100));
                            const billedRatio = k.user_billed_cache_ratio ?? 0;
                            const billedPct = Math.max(0, Math.min(100, billedRatio * 100));
                            const hasGuarantee =
                              (k.guarantee_applied_requests ?? 0) > 0 || (k.platform_subsidy_usd ?? 0) > 0;
                            const isBest = kIdx === 0 || k.delta_from_best_pp <= 0.5;
                            const barCls =
                              k.margin_inverted || k.delta_from_best_pp >= 18
                                ? 'crit'
                                : k.delta_from_best_pp >= 7
                                  ? 'warn'
                                  : 'ok';
                            const matchedOpp = findMatchingOpportunity(row.model_ref, k.provider_ref, k.key_ref);
                            const label = shortKeyLabel(k.provider_name, k.provider_ref, k.key_name, k.key_ref);
                            const keySubsidy = k.platform_subsidy_usd ?? 0;

                            const content = (
                              <>
                                <div className="cm-key-top">
                                  <span className="cm-key-name" title={label}>
                                    <span className="cm-key-label-text">{label}</span>
                                    {isBest && <span className="badge badge-ok cm-best-pill">最优</span>}
                                    {k.margin_inverted && (
                                      <span
                                        className="badge badge-crit cm-best-pill"
                                        title="缓存保底补贴高于用户实付或占比超过 50%"
                                      >
                                        毛利倒挂
                                      </span>
                                    )}
                                  </span>

                                  <div
                                    className="cm-bar-track"
                                    title={`实测 ${formatPct(k.cache_hit_ratio, 1)}${hasGuarantee && billedRatio > 0 ? ` · 保底 ${formatPct(billedRatio, 1)}` : ''} · 同模型最优 ${formatPct(row.best_cache_hit_ratio, 1)}`}
                                  >
                                    {hasGuarantee && billedPct > pct && (
                                      <div
                                        className="cm-bar-guarantee"
                                        style={{ width: `${billedPct.toFixed(1)}%` }}
                                      />
                                    )}
                                    <div
                                      className={`cm-bar-fill ${barCls}`}
                                      style={{ width: `${Math.max(3, pct).toFixed(1)}%` }}
                                    />
                                    {bestPct > 5 && (
                                      <span className="cm-best-marker" style={{ left: `${bestPct.toFixed(1)}%` }} />
                                    )}
                                  </div>

                                  <div className="cm-key-ratios mono">
                                    <span
                                      className={`cm-ratio ${barCls === 'crit' ? 'text-crit' : barCls === 'warn' ? 'text-warn' : 'text-ok'}`}
                                    >
                                      实测 {formatPct(k.cache_hit_ratio, 1)}
                                    </span>
                                    {hasGuarantee && billedRatio > 0 && (
                                      <span className="cm-billed text-cobalt">
                                        · 保底 {formatPct(billedRatio, 1)}
                                      </span>
                                    )}
                                    <span className="cm-delta text-muted">
                                      {isBest ? '基准' : `-${k.delta_from_best_pp.toFixed(1)}pp`}
                                    </span>
                                  </div>
                                </div>

                                <div className="cm-key-foot mono">
                                  <span className="text-muted">
                                    {k.requests.toLocaleString()} 次 · 缺口 {formatTokensShort(k.cache_gap_tokens)} tok
                                    {k.failover_requests > 0 ? ` · 切流 ${k.failover_requests}` : ''}
                                    {k.avg_ttft_ms > 0 ? ` · TTFT ${formatLatencyMs(k.avg_ttft_ms)}` : ''}
                                  </span>
                                  {(hasGuarantee || keySubsidy > 0) && (
                                    <span className={k.margin_inverted ? 'text-crit' : 'text-warn'}>
                                      平台补贴 {formatUSD(keySubsidy)}
                                      {(k.supplier_cost_usd ?? 0) > 0 && (k.user_paid_usd ?? 0) > 0
                                        ? `（上游 ${formatUSD(k.supplier_cost_usd ?? 0)} / 实收 ${formatUSD(k.user_paid_usd ?? 0)}）`
                                        : ''}
                                    </span>
                                  )}
                                </div>
                              </>
                            );

                            return matchedOpp ? (
                              <button
                                key={`${k.provider_ref}-${k.key_ref}-${kIdx}`}
                                type="button"
                                className={`cm-key-card is-clickable ${k.margin_inverted ? 'is-inverted' : ''}`}
                                onClick={() => onSelectOpportunity(matchedOpp)}
                                title="点击进入该密钥的缓存真伪趋势与瀑布"
                              >
                                {content}
                              </button>
                            ) : (
                              <div
                                key={`${k.provider_ref}-${k.key_ref}-${kIdx}`}
                                className={`cm-key-card ${k.margin_inverted ? 'is-inverted' : ''}`}
                              >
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
            </div>
          )
        ) : oppView === 'traffic_clients' ? (
          <div className="surface-body-scroll is-expanded">
            <TrafficClientsPanel
              window={opportunityWindow}
              failoverPairs={failoverPairs}
              clientProtocols={clientProtocols}
              providerCrossModel={providerCrossModel}
              stageTimings={stageTimings}
            />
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
        focusPenetratingGroups.length === 0 &&
        allActiveSections.rescued.length === 0 &&
        focusOpportunities.length === 0 ? (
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
            {focusPenetratingGroups.length > 0 && (
              <>
                {(focusOpportunities.length > 0 || allActiveSections.rescued.length > 0) && (
                  <div className="focus-section-divider">
                    <span>穿透用户 · 优先止血 ({focusPenetratingItems.length})</span>
                    {activeIssues.length > focusPenetratingItems.length && (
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
                  {focusPenetratingGroups.map((grp, idx) =>
                    renderFaultRow(grp.primary, idx, false, grp),
                  )}
                </div>
              </>
            )}

            {focusPenetratingGroups.length === 0 && allActiveSections.rescued.length > 0 && (
              <div className="focus-calm-bar">
                <CheckCircle2 size={14} className="text-ok" />
                <span>当前无穿透用户的显性报错，以下通道波动均已由容灾自动兜底</span>
              </div>
            )}

            {renderRescuedSection(focusPenetratingGroups.length > 0)}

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
            isResolved ? (
              <div className="lb-list">
                {faultItems.map((issue, idx) => renderFaultRow(issue, idx, true))}
              </div>
            ) : (
              <>
                {allActiveSections.penetrating.length > 0 ? (
                  <>
                    {allActiveSections.rescued.length > 0 && (
                      <div className="focus-section-divider">
                        <span>穿透用户 · 优先止血 ({allActiveSections.penetratingRawCount})</span>
                      </div>
                    )}
                    <div className="lb-list">
                      {allActiveSections.penetrating.map((grp, idx) =>
                        renderFaultRow(grp.primary, idx, false, grp),
                      )}
                    </div>
                  </>
                ) : (
                  <div className="focus-calm-bar">
                    <CheckCircle2 size={14} className="text-ok" />
                    <span>当前无穿透用户报错，以下为已由容灾自动兜底的渠道隐患</span>
                  </div>
                )}
                {renderRescuedSection(allActiveSections.penetrating.length > 0)}
              </>
            )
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
    const specialBadges = issueSpecialBadges(issue);
    const isPrecursor = Boolean(issue.is_precursor || issue.cause === 'family_supply_precursor');
    const isCritCause =
      issue.cause === 'gateway_pool_exhausted' || issue.cause === 'family_supply_outage';
    const effCls =
      prev.cls === 'neutral'
        ? isCritCause
          ? 'crit'
          : isPrecursor || issue.entity_kind === 'family'
            ? 'warn'
            : prev.cls
        : prev.cls;
    const heatCls = resolved
      ? 'heat-ok'
      : effCls === 'crit'
        ? 'heat-crit'
        : effCls === 'warn'
          ? 'heat-warn'
          : effCls === 'cobalt'
            ? 'heat-cobalt'
            : effCls === 'ok'
              ? 'heat-ok'
              : 'heat-stone';
    const weight = Math.max(0.85, (issue.prevalence_score ?? issue.hot_score ?? 35) / 50);
    const isQuietRetired = resolved && issue.resolution_kind === 'quiet_retired';
    const userImpact = formatIssueUserImpact(issue);

    return (
      <button
        key={issue.id}
        type="button"
        className={`tm-tile ${heatCls} ${sizeCls}`}
        style={sizeCls === 'large' ? { flex: weight } : undefined}
        onClick={() => onSelectIssue(issue)}
      >
        <div className="tm-top">
          <span className={`badge badge-${isQuietRetired ? 'neutral' : resolved ? 'ok' : effCls}`}>
            {isQuietRetired ? '静默退潮' : resolved ? '已恢复' : prev.label}
          </span>
          {specialBadges.map((b) => (
            <span key={b.label} className={`badge badge-${b.cls} tm-domain-pill`}>
              {b.label}
            </span>
          ))}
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
          <span className="mono" title={userImpact.tooltip}>
            {userImpact.isRescuedZero
              ? `${userImpact.primary}${userImpact.detail ? ` · ${userImpact.detail}` : ''}`
              : `波及 ${userImpact.primary}`}{' '}
            · {formatDurationSec(issue.duration_seconds)}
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
          <span><i className="legend-swatch sw-ok" />已容灾</span>
          <span><i className="legend-swatch sw-stone" />个别偶发</span>
        </div>
        <span>点击色块进入趋势时间轴</span>
      </div>
    </div>
  );
}
