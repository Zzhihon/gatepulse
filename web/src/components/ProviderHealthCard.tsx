import { useMemo, useState } from 'react';
import { ChevronRight } from 'lucide-react';
import type { MatrixRow, Phenomenon, ProviderHealthRow } from '../types/api';
import {
  formatBalanceDisplay,
  formatLatencyMs,
  formatPct,
  formatRPM,
  isRawUUID,
  keyStateInfo,
  parseCredits,
} from '../utils/format';

interface ProviderHealthCardProps {
  providers?: ProviderHealthRow[];
  matrix: MatrixRow[];
  activeIssues: Phenomenon[];
  onSelectProvider: (row: ProviderHealthRow) => void;
}

const DEFAULT_VISIBLE = 5;

function stateSeverity(raw?: string): number {
  const info = keyStateInfo(raw);
  if (info.cls === 'crit') return 3;
  if (info.cls === 'warn') return 2;
  if (info.cls === 'ok') return 1;
  return 0;
}

function aggregateProvidersFromMatrix(
  matrix: MatrixRow[],
  activeIssues: Phenomenon[],
): ProviderHealthRow[] {
  const issueCountByProv = new Map<string, number>();
  for (const issue of activeIssues) {
    if (issue.provider_ref) {
      issueCountByProv.set(issue.provider_ref, (issueCountByProv.get(issue.provider_ref) ?? 0) + 1);
    }
  }

  const byProv = new Map<
    string,
    {
      provider_ref: string;
      provider_name: string;
      eligible: number;
      failed: number;
      rescued: number;
      p95_latency_ms: number;
      supplier_credits: number;
      affected_users: number;
      active_key_state: string;
      balance_display: string;
    }
  >();

  for (const r of matrix) {
    const key = r.provider_ref || r.provider_name;
    if (!key) continue;
    const displayName =
      r.provider_name && !isRawUUID(r.provider_name)
        ? r.provider_name
        : r.provider_ref && !isRawUUID(r.provider_ref)
          ? r.provider_ref
          : `渠道(${key.slice(0, 6)})`;

    const cur = byProv.get(key) ?? {
      provider_ref: r.provider_ref || key,
      provider_name: displayName,
      eligible: 0,
      failed: 0,
      rescued: 0,
      p95_latency_ms: 0,
      supplier_credits: 0,
      affected_users: 0,
      active_key_state: '',
      balance_display: '',
    };

    cur.eligible += r.eligible;
    cur.failed += r.failed;
    cur.rescued += Math.round((r.rescued_ratio || 0) * r.eligible);
    cur.p95_latency_ms = Math.max(cur.p95_latency_ms, r.p95_latency_ms || 0);
    cur.supplier_credits += parseCredits(r.supplier_credits);
    cur.affected_users = Math.max(cur.affected_users, r.affected_users || 0);
    if (stateSeverity(r.active_key_state) > stateSeverity(cur.active_key_state)) {
      cur.active_key_state = r.active_key_state;
    }
    if (!cur.balance_display && r.balance_display) {
      cur.balance_display = r.balance_display;
    }
    byProv.set(key, cur);
  }

  const statusRank = (s: string) => (s === 'critical' ? 0 : s === 'degraded' ? 1 : 2);

  return Array.from(byProv.values())
    .map((agg) => {
      const success_ratio = agg.eligible > 0 ? Math.max(0, (agg.eligible - agg.failed) / agg.eligible) : 1;
      const active_issue_count = issueCountByProv.get(agg.provider_ref) ?? 0;
      const status =
        success_ratio < 0.90 || active_issue_count >= 2 || stateSeverity(agg.active_key_state) >= 3
          ? 'critical'
          : success_ratio < 0.97 || active_issue_count > 0 || stateSeverity(agg.active_key_state) === 2
            ? 'degraded'
            : 'healthy';
      return {
        provider_ref: agg.provider_ref,
        provider_name: agg.provider_name,
        eligible: agg.eligible,
        rpm: Math.round((agg.eligible / 5) * 10) / 10,
        failed: agg.failed,
        success_ratio,
        rescued: agg.rescued,
        p95_latency_ms: agg.p95_latency_ms,
        supplier_credits: agg.supplier_credits.toFixed(2),
        active_issue_count,
        affected_users: agg.affected_users,
        active_key_state: agg.active_key_state,
        balance_display: agg.balance_display,
        status,
      };
    })
    .sort((a, b) => {
      const sr = statusRank(a.status) - statusRank(b.status);
      if (sr !== 0) return sr;
      if (b.active_issue_count !== a.active_issue_count) return b.active_issue_count - a.active_issue_count;
      if (b.failed !== a.failed) return b.failed - a.failed;
      return b.eligible - a.eligible;
    });
}

export function ProviderHealthCard({
  providers,
  matrix,
  activeIssues,
  onSelectProvider,
}: ProviderHealthCardProps) {
  const [expanded, setExpanded] = useState(false);

  const rows = useMemo(() => {
    if (providers && providers.length > 0) {
      return providers.map((p) => ({
        ...p,
        provider_name:
          p.provider_name && !isRawUUID(p.provider_name)
            ? p.provider_name
            : p.provider_ref && !isRawUUID(p.provider_ref)
              ? p.provider_ref
              : `渠道(${(p.provider_ref || 'unknown').slice(0, 6)})`,
      }));
    }
    return aggregateProvidersFromMatrix(matrix, activeIssues);
  }, [providers, matrix, activeIssues]);

  const degradedCount = rows.filter((r) => r.status === 'critical' || r.status === 'degraded' || r.active_issue_count > 0).length;
  const visibleRows = expanded ? rows : rows.slice(0, DEFAULT_VISIBLE);

  return (
    <section className="panel companion-card provider-card">
      <div className="companion-head">
        <div className="companion-head-title">
          <h2 className="panel-title">上游渠道健康分布</h2>
          <span className="mono text-muted" style={{ fontSize: 11.5 }}>
            {rows.length} 渠道
          </span>
        </div>

        <div className="provider-head-right">
          {degradedCount > 0 ? (
            <span className="badge badge-warn">{degradedCount} 渠道需关注</span>
          ) : (
            <span className="badge badge-ok">全部健康</span>
          )}
        </div>
      </div>

      {rows.length === 0 ? (
        <div className="provider-empty">近 5 分钟暂无上游渠道流量记录</div>
      ) : (
        <>
          <div className={`provider-list ${expanded ? 'is-expanded' : ''}`}>
            {visibleRows.map((row) => {
              const keySt = keyStateInfo(row.active_key_state);
              const failRatio = Math.max(0, Math.min(1, 1 - row.success_ratio));
              const succPctWidth = Math.max(0, Math.min(100, row.success_ratio * 100));
              const failPctWidth = row.failed > 0 ? Math.max(3, Math.min(100, failRatio * 100)) : 0;
              const adjSuccWidth = failPctWidth > 0 ? Math.max(0, 100 - failPctWidth) : succPctWidth;

              const statusCls =
                row.status === 'critical' || row.success_ratio < 0.90
                  ? 'crit'
                  : row.status === 'degraded' || row.success_ratio < 0.97 || row.active_issue_count > 0
                    ? 'warn'
                    : 'ok';

              return (
                <button
                  key={row.provider_ref}
                  type="button"
                  className="prov-row"
                  onClick={() => onSelectProvider(row)}
                  title={`点击查看 ${row.provider_name} 渠道全模型趋势`}
                >
                  <div className="prov-top">
                    <div className="prov-identity">
                      <span className={`prov-dot dot-${statusCls}`} />
                      <span className="prov-name">{row.provider_name}</span>
                      {row.active_issue_count > 0 && (
                        <span className={`badge badge-${statusCls === 'crit' ? 'crit' : 'warn'} prov-mini-badge`}>
                          {row.active_issue_count} 异常
                        </span>
                      )}
                      {row.rescued > 0 && (
                        <span className="badge badge-cobalt prov-mini-badge">
                          兜底 {row.rescued}
                        </span>
                      )}
                    </div>

                    <div className="prov-right">
                      <span className={`mono prov-succ text-${statusCls}`}>
                        {formatPct(row.success_ratio, 1)}
                      </span>
                      <ChevronRight size={13} className="prov-arrow" />
                    </div>
                  </div>

                  {/* Health proportion bar */}
                  <div className="prov-bar-track" aria-hidden="true">
                    {adjSuccWidth > 0 && (
                      <div className="prov-bar-ok" style={{ width: `${adjSuccWidth.toFixed(1)}%` }} />
                    )}
                    {failPctWidth > 0 && (
                      <div className="prov-bar-fail" style={{ width: `${failPctWidth.toFixed(1)}%` }} />
                    )}
                  </div>

                  <div className="prov-meta">
                    <span className="mono">
                      {row.eligible.toLocaleString()} 请求 · {formatRPM(row.rpm ?? row.eligible / 5)}
                      {row.failed > 0 ? ` · 失败 ${row.failed}` : ''}
                      {row.p95_latency_ms > 0 ? ` · P95 ${formatLatencyMs(row.p95_latency_ms)}` : ''}
                    </span>
                    <span className="prov-key-meta">
                      <span className={`key-inline-${keySt.cls}`}>{keySt.label}</span>
                      {row.balance_display ? ` · ${formatBalanceDisplay(row.balance_display)}` : ''}
                    </span>
                  </div>
                </button>
              );
            })}
          </div>

          {rows.length > DEFAULT_VISIBLE && (
            <div className="provider-foot">
              <button
                type="button"
                className="btn-ghost-link"
                onClick={() => setExpanded((e) => !e)}
              >
                {expanded ? '收起渠道列表' : `展开全部 ${rows.length} 个渠道`}
              </button>
            </div>
          )}
        </>
      )}
    </section>
  );
}
