import { useState } from 'react';
import { CheckCircle2, ChevronRight, LayoutGrid, List } from 'lucide-react';
import type { Phenomenon } from '../types/api';
import {
  causeLabel,
  displayIssueSubtitle,
  displayIssueTitle,
  formatCredits,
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
type StatusTab = 'active' | 'resolved';

export function HotIssueSurface({
  activeIssues,
  resolvedIssues,
  onSelectIssue,
  onOpenPlatformTrend,
}: HotIssueSurfaceProps) {
  const [viewMode, setViewMode] = useState<SurfaceMode>('leaderboard');
  const [statusTab, setStatusTab] = useState<StatusTab>('active');

  const items = statusTab === 'active' ? activeIssues : resolvedIssues;

  return (
    <section className="panel surface-panel">
      <div className="panel-head">
        <div className="panel-head-left">
          <h2 className="panel-title">当前热点问题</h2>
          <span className="panel-sub">按普遍度与业务冲击统一排序 · 点击任意问题查看时间轴趋势</span>
        </div>

        <div className="surface-controls">
          <div className="seg-group" role="tablist" aria-label="问题状态筛选">
            <button
              type="button"
              role="tab"
              aria-selected={statusTab === 'active'}
              className={`seg-btn ${statusTab === 'active' ? 'active' : ''}`}
              onClick={() => setStatusTab('active')}
            >
              活跃问题 <span className="seg-count">{activeIssues.length}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={statusTab === 'resolved'}
              className={`seg-btn ${statusTab === 'resolved' ? 'active' : ''}`}
              onClick={() => setStatusTab('resolved')}
            >
              近期已恢复 <span className="seg-count">{resolvedIssues.length}</span>
            </button>
          </div>

          <div className="seg-group" role="group" aria-label="展示视图切换">
            <button
              type="button"
              className={`seg-btn ${viewMode === 'leaderboard' ? 'active' : ''}`}
              onClick={() => setViewMode('leaderboard')}
            >
              <List size={13} /> 排行榜
            </button>
            <button
              type="button"
              className={`seg-btn ${viewMode === 'heatmap' ? 'active' : ''}`}
              onClick={() => setViewMode('heatmap')}
            >
              <LayoutGrid size={13} /> 热力图
            </button>
          </div>
        </div>
      </div>

      {items.length === 0 ? (
        <div className="calm-empty">
          <div className="calm-empty-icon">
            <CheckCircle2 size={24} />
          </div>
          <div>
            <div className="calm-empty-title">
              {statusTab === 'active' ? '当前全站运行平稳，未发现活跃异常' : '近期暂无已恢复的历史异常记录'}
            </div>
            <div className="calm-empty-sub">
              {statusTab === 'active'
                ? '全部上游通道与模型体验均处于健康水位；可随时点开顶部指标或下方模型表查看历史波动。'
                : '当活跃异常自动收敛恢复后，会自动归档至此供复盘对照。'}
            </div>
          </div>
          <div className="calm-empty-actions">
            {statusTab === 'active' && resolvedIssues.length > 0 && (
              <button type="button" className="btn btn-sm" onClick={() => setStatusTab('resolved')}>
                查看近期已恢复 ({resolvedIssues.length})
              </button>
            )}
            <button type="button" className="btn btn-sm" onClick={onOpenPlatformTrend}>
              查看全站趋势 <ChevronRight size={13} />
            </button>
          </div>
        </div>
      ) : viewMode === 'leaderboard' ? (
        <div className="lb-list">
          {items.map((issue, idx) => {
            const rank = idx + 1;
            const prev = prevalenceInfo(issue.prevalence_level);
            const score = Math.max(8, Math.min(100, Math.round(issue.prevalence_score ?? issue.hot_score ?? 25)));
            const rankCls = statusTab === 'resolved' ? '' : rank <= 2 ? 'top-crit' : rank === 3 ? 'top-warn' : '';
            const failCls =
              issue.failure_ratio >= 0.4 ? 'text-crit' : issue.failure_ratio >= 0.12 ? 'text-warn' : 'text-muted';
            const latMs = issue.p95_latency_ms || issue.p95_ttft_ms;

            return (
              <button
                key={issue.id}
                type="button"
                className="lb-row"
                onClick={() => onSelectIssue(issue)}
              >
                <span className={`lb-rank ${rankCls}`}>#{rank}</span>

                <div className="lb-prev-col">
                  <span className={`badge badge-${statusTab === 'resolved' ? 'ok' : prev.cls}`}>
                    {statusTab === 'resolved' ? '已恢复' : prev.label}
                  </span>
                  <div className="heat-track" title={`普遍度热度 ${score}`}>
                    <div
                      className={`heat-fill ${statusTab === 'resolved' ? 'ok' : prev.cls}`}
                      style={{ width: `${score}%` }}
                    />
                  </div>
                </div>

                <div className="lb-main-col">
                  <div className="lb-title-line">
                    <span className="lb-title">{displayIssueTitle(issue)}</span>
                    <span className="badge badge-neutral lb-domain-tag">
                      {impactDomainLabel(issue.impact_domain)}
                    </span>
                    {issue.failover_rescued && (
                      <span className="badge badge-cobalt lb-domain-tag">
                        容灾护航 {formatPct(issue.rescued_ratio, 0)}
                      </span>
                    )}
                  </div>
                  <div className="lb-sub" title={displayIssueSubtitle(issue)}>
                    {causeLabel(issue.cause)} · {displayIssueSubtitle(issue)}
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
                    基线 {formatPct(issue.baseline_failure_ratio, 1)} · 失败 {issue.failed_requests}/{issue.eligible_requests}
                  </div>
                </div>

                <div className="lb-cost-col">
                  <div className="lb-metric-primary mono">{formatLatencyMs(latMs)}</div>
                  <div className="lb-metric-sub mono">
                    {issue.supplier_credits ? `${formatCredits(issue.supplier_credits)} Cr` : '—'}
                  </div>
                </div>

                <div className="lb-right-col">
                  <span className="lb-dur">{formatDurationSec(issue.duration_seconds)}</span>
                  <span className="lb-cta">
                    查看趋势 <ChevronRight size={13} />
                  </span>
                </div>
              </button>
            );
          })}
        </div>
      ) : (
        <HeatmapView items={items} resolved={statusTab === 'resolved'} onSelectIssue={onSelectIssue} />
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
  // Split into clean proportional rows (max 2 items on top high-prevalence row, 3 on middle, remainder on bottom)
  const rows: Phenomenon[][] = [];
  if (items.length <= 2) {
    rows.push(items);
  } else if (items.length <= 5) {
    rows.push(items.slice(0, 2));
    rows.push(items.slice(2));
  } else {
    rows.push(items.slice(0, 2));
    rows.push(items.slice(2, 5));
    rows.push(items.slice(5));
  }

  return (
    <div className="treemap-wrap">
      <div className="treemap-board">
        {rows.map((row, rowIdx) => (
          <div key={rowIdx} className={`tm-row r${Math.min(3, rowIdx + 1)}`}>
            {row.map((issue) => {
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
              const weight = Math.max(0.75, ((issue.prevalence_score ?? issue.hot_score ?? 35) / 50));

              return (
                <button
                  key={issue.id}
                  type="button"
                  className={`tm-tile ${heatCls} ${rowIdx === 0 ? 'large' : rowIdx === 1 ? 'compact' : 'mini'}`}
                  style={{ flex: weight }}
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
                    <div className="tm-cause">{causeLabel(issue.cause)}</div>
                  </div>

                  <div className="tm-foot">
                    <span className="mono">
                      波及 {issue.affected_users} 人 · {formatDurationSec(issue.duration_seconds)}
                    </span>
                    <span className="tm-cta">查看趋势 ›</span>
                  </div>
                </button>
              );
            })}
          </div>
        ))}
      </div>

      <div className="tm-legend">
        <div className="legend-items">
          <span><i className="legend-swatch sw-crit" />普遍热点</span>
          <span><i className="legend-swatch sw-warn" />较常见</span>
          <span><i className="legend-swatch sw-cobalt" />局部波动</span>
          <span><i className="legend-swatch sw-stone" />个别偶发</span>
        </div>
        <span>色块面积反映普遍度与波及面 · 点击进入趋势时间轴</span>
      </div>
    </div>
  );
}
