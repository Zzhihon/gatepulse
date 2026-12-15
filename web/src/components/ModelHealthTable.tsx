import { ChevronRight } from 'lucide-react';
import type { ModelHealthRow } from '../types/api';
import {
  formatCredits,
  formatLatencyMs,
  formatPct,
  formatRPM,
  modelStatusInfo,
  parseCredits,
} from '../utils/format';

interface ModelHealthTableProps {
  rows: ModelHealthRow[];
  onSelectModel: (row: ModelHealthRow) => void;
}

export function ModelHealthTable({ rows, onSelectModel }: ModelHealthTableProps) {
  return (
    <section className="panel model-panel">
      <div className="panel-head model-head">
        <div className="panel-head-left">
          <h2 className="panel-title">活跃模型健康总览</h2>
          <span className="panel-sub">近 5 分钟各模型体验与成本 · 点击查看趋势</span>
        </div>
        <span className="mono text-muted" style={{ fontSize: 11.5 }}>
          共 {rows.length} 个活跃模型
        </span>
      </div>

      {rows.length === 0 ? (
        <div className="empty-table-note">近 5 分钟暂无模型请求记录</div>
      ) : (
        <div className="table-wrap">
          <table className="editorial-table model-compact-table">
            <thead>
              <tr>
                <th>模型</th>
                <th className="num-col">5m 请求 / RPM</th>
                <th className="num-col">成功率</th>
                <th className="num-col">缓存命中</th>
                <th className="num-col">首字 / 耗时</th>
                <th className="num-col">成本 / 计费</th>
                <th className="status-col">状态</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => {
                const st = modelStatusInfo(row.status);
                const hasCache = row.has_cache_data ?? row.cache_hit_ratio > 0;
                const hasTTFT = row.has_ttft_data ?? row.p95_ttft_ms > 0;
                const succLevel =
                  row.success_ratio < 0.90 ? 'crit' : row.success_ratio < 0.97 ? 'warn' : 'ok';
                const cacheLevel = !hasCache
                  ? 'neutral'
                  : row.cache_hit_ratio < 0.50
                    ? 'crit'
                    : row.cache_hit_ratio < 0.70
                      ? 'warn'
                      : 'ok';
                const supNum = parseCredits(row.supplier_credits);
                const cliNum = parseCredits(row.client_credits);
                const wasteNum = parseCredits(row.wasted_fail_credits);

                return (
                  <tr
                    key={row.model_ref}
                    className="clickable-row"
                    onClick={() => onSelectModel(row)}
                  >
                    <td className="model-name-td">
                      <div className="model-cell">
                        <span className="mono model-name" title={row.model_ref}>
                          {row.model_ref}
                        </span>
                        {row.active_issue_count > 0 && (
                          <span className="badge badge-warn model-issue-pill">
                            {row.active_issue_count} 异常
                          </span>
                        )}
                      </div>
                    </td>
                    <td className="num-col mono">
                      <div>{row.eligible.toLocaleString()}</div>
                      <div className="cell-sub text-cobalt">
                        {formatRPM(row.rpm ?? row.eligible / 5)}
                        {row.rescued > 0 ? ` · 兜底 ${row.rescued}` : ''}
                      </div>
                    </td>
                    <td className="num-col">
                      <div className="bar-cell">
                        <span className={`mono text-${succLevel}`}>{formatPct(row.success_ratio, 1)}</span>
                        <div className="inline-bar-track" aria-hidden="true">
                          <div
                            className={`inline-bar-fill fill-${succLevel}`}
                            style={{ width: `${Math.max(4, Math.min(100, row.success_ratio * 100)).toFixed(1)}%` }}
                          />
                        </div>
                        {row.failed > 0 && (
                          <div className="cell-sub mono text-muted">失败 {row.failed}</div>
                        )}
                      </div>
                    </td>
                    <td className="num-col">
                      {hasCache ? (
                        <div className="bar-cell">
                          <span className={`mono text-${cacheLevel}`}>{formatPct(row.cache_hit_ratio, 1)}</span>
                          <div className="inline-bar-track" aria-hidden="true">
                            <div
                              className={`inline-bar-fill fill-${cacheLevel}`}
                              style={{ width: `${Math.max(4, Math.min(100, row.cache_hit_ratio * 100)).toFixed(1)}%` }}
                            />
                          </div>
                        </div>
                      ) : (
                        <span className="mono text-muted">待 V2</span>
                      )}
                    </td>
                    <td className="num-col mono">
                      <div>
                        {hasTTFT ? formatLatencyMs(row.p95_ttft_ms) : '—'}
                        <span className="text-muted"> / </span>
                        {formatLatencyMs(row.p95_latency_ms)}
                      </div>
                      {row.avg_tps > 0 && (
                        <div className="cell-sub text-muted">{row.avg_tps.toFixed(1)} tok/s</div>
                      )}
                    </td>
                    <td className="num-col mono">
                      {supNum <= 0 && cliNum > 0 ? (
                        <>
                          <span className="nowrap">计费 {formatCredits(row.client_credits)} Cr</span>
                          <div className="cell-sub text-muted">上游 0.00 Cr</div>
                        </>
                      ) : (
                        <>
                          <span className="nowrap">{formatCredits(row.supplier_credits)} Cr</span>
                          {wasteNum > 0 ? (
                            <div className="cell-sub text-warn">损耗 {formatCredits(row.wasted_fail_credits)}</div>
                          ) : cliNum > 0 ? (
                            <div className="cell-sub text-muted">计费 {formatCredits(row.client_credits)} Cr</div>
                          ) : null}
                        </>
                      )}
                    </td>
                    <td className="status-col">
                      <div className="model-status-cell">
                        <span className={`badge badge-${st.cls}`}>{st.label}</span>
                        <ChevronRight size={13} className="row-arrow-icon" />
                      </div>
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
