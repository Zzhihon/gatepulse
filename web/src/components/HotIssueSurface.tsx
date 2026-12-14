import { useMemo, useState } from 'react';
import { CheckCircle2, ChevronRight, LayoutGrid, List } from 'lucide-react';
import type { Phenomenon } from '../types/api';
import {
  displayIssueSubtitle,
  displayIssueTitle,
  formatBalanceDisplay,
  formatDurationSec,
  formatLatencyMs,
  formatPct,
  impactDomainLabel,
  prevalenceInfo,
} from '../utils/format';

interface HotIssueSurfaceProps {
  activeIssues: Phenomenon[];
  resolvedIssues: Phenomenon[];
  onSelectIssue: (issue: Phenomenon) => void;
  onOpenPlatformTrend: () => void;
}

type SurfaceMode = 'leaderboard' | 'heatmap';
type FilterTab = 'focus' | 'all' | 'resolved';

const HIGH_SIGNAL_LEVELS = new Set(['widespread', 'frequent', 'localized']);

export function HotIssueSurface({
  activeIssues,
  resolvedIssues,
  onSelectIssue,
  onOpenPlatformTrend,
}: HotIssueSurfaceProps) {
  const [viewMode, setViewMode] = useState<SurfaceMode>('leaderboard');
  const [filterTab, setFilterTab] = useState<FilterTab>('focus');

  const highSignalIssues = useMemo(
    () => activeIssues.filter((it) => HIGH_SIGNAL_LEVELS.has(it.prevalence_level ?? '')),
    [activeIssues],
  );

  const isFallbackIsolated = filterTab === 'focus' && highSignalIssues.length === 0 && activeIssues.length > 0;
  const hiddenIsolatedCount =
    filterTab === 'focus' && highSignalIssues.length > 0
      ? Math.max(0, activeIssues.length - highSignalIssues.length)
      : 0;

  const items = useMemo(() => {
    if (filterTab === 'resolved') return resolvedIssues;
    if (filterTab === 'all') return activeIssues;
    // Focus mode: widespread / frequent / localized first; if none exist, auto-show top 5 isolated
    if (highSignalIssues.length > 0) return highSignalIssues;
    return activeIssues.slice(0, 5);
  }, [filterTab, activeIssues, resolvedIssues, highSignalIssues]);

  const isResolved = filterTab === 'resolved';

  return (
    <section className="panel surface-panel">
      <div className="panel-head surface-head">
        <div className="panel-head-left">
          <h2 className="panel-title">热点问题</h2>
          <span className="panel-sub">
            {filterTab === 'focus'
              ? '优先聚焦普遍与局部扩散问题'
              : filterTab === 'all'
                ? '按普遍度与业务冲击排序'
                : '近期自动收敛恢复记录'}
          </span>
        </div>

        <div className="surface-controls">
          <div className="seg-group seg-compact" role="tablist" aria-label="问题筛选">
            <button
              type="button"
              role="tab"
              aria-selected={filterTab === 'focus'}
              className={`seg-btn ${filterTab === 'focus' ? 'active' : ''}`}
              onClick={() => setFilterTab('focus')}
            >
              重点关注
              {highSignalIssues.length > 0 && (
                <span className="seg-count seg-count-accent">{highSignalIssues.length}</span>
              )}
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={filterTab === 'all'}
              className={`seg-btn ${filterTab === 'all' ? 'active' : ''}`}
              onClick={() => setFilterTab('all')}
            >
              全部活跃 <span className="seg-count">{activeIssues.length}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={filterTab === 'resolved'}
              className={`seg-btn ${filterTab === 'resolved' ? 'active' : ''}`}
              onClick={() => setFilterTab('resolved')}
            >
              近期已恢复 <span className="seg-count">{resolvedIssues.length}</span>
            </button>
          </div>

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
        </div>
      </div>

      {/* Calm note when focus mode auto-falls back to top isolated items */}
      {isFallbackIsolated && (
        <div className="focus-calm-bar">
          <CheckCircle2 size={14} className="text-ok" />
          <span>
            当前无普遍或局部扩散异常，以下仅展示前 {items.length} 条个别偶发波动
            {activeIssues.length > items.length ? `（共 ${activeIssues.length} 条）` : ''}
          </span>
          {activeIssues.length > items.length && (
            <button type="button" className="btn-ghost-link" onClick={() => setFilterTab('all')}>
              查看全部 <ChevronRight size={12} />
            </button>
          )}
        </div>
      )}

      {items.length === 0 ? (
        <div className="calm-empty">
          <div className="calm-empty-icon">
            <CheckCircle2 size={22} />
          </div>
          <div>
            <div className="calm-empty-title">
              {!isResolved ? '当前全站运行平稳，未发现活跃异常' : '近期暂无已恢复的历史异常记录'}
            </div>
            <div className="calm-empty-sub">
              {!isResolved
                ? '全部上游通道与模型体验均处于健康水位；可随时点开右侧走势或下方模型表查看历史波动。'
                : '当活跃异常自动收敛恢复后，会自动归档至此供复盘对照。'}
            </div>
          </div>
          <div className="calm-empty-actions">
            {!isResolved && resolvedIssues.length > 0 && (
              <button type="button" className="btn btn-sm" onClick={() => setFilterTab('resolved')}>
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
          {viewMode === 'leaderboard' ? (
            <div className="lb-list">
              {items.map((issue, idx) => {
                const rank = idx + 1;
                const prev = prevalenceInfo(issue.prevalence_level);
                const score = Math.max(8, Math.min(100, Math.round(issue.prevalence_score ?? issue.hot_score ?? 25)));
                const rankCls =
                  isResolved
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
                      <span className={`badge badge-${isResolved ? 'ok' : prev.cls}`}>
                        {isResolved ? '已恢复' : prev.label}
                      </span>
                      <div className="heat-track" title={`普遍度热度 ${score}`}>
                        <div
                          className={`heat-fill ${isResolved ? 'ok' : prev.cls}`}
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
              })}
            </div>
          ) : (
            <HeatmapView items={items} resolved={isResolved} onSelectIssue={onSelectIssue} />
          )}
        </div>
      )}

      {/* Compact footer bar showing collapsed isolated count in focus mode */}
      {hiddenIsolatedCount > 0 && (
        <div className="surface-foot">
          <span className="text-muted">
            已折叠 {hiddenIsolatedCount} 条个别偶发波动，聚焦高影响问题
          </span>
          <button type="button" className="btn-ghost-link" onClick={() => setFilterTab('all')}>
            查看全部活跃 ({activeIssues.length}) <ChevronRight size={12} />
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
