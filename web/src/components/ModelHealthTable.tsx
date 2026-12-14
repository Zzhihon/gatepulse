import { ChevronRight } from 'lucide-react';
import type { ModelHealthRow } from '../types/api';
import {
  formatCredits,
  formatLatencyMs,
  formatPct,
  modelStatusInfo,
} from '../utils/format';

interface ModelHealthTableProps {
  rows: ModelHealthRow[];
  onSelectModel: (row: ModelHealthRow) => void;
}

export function ModelHealthTable({ rows, onSelectModel }: ModelHealthTableProps) {
  return (
    <section className="panel model-panel">
      <div className="panel-head">
        <div className="panel-head-left">
          <h2 className="panel-title">活跃模型健康总览</h2>
          <span className="panel-sub">近 5 分钟各模型体验与成本分布 · 点击任意模型行进入该模型趋势时间轴</span>
        </div>
        <span className="mono text-muted" style={{ fontSize: 12 }}>
          共 {rows.length} 个活跃模型
        </span>
      </div>

      {rows.length === 0 ? (
        <div className="empty-table-note">近 5 分钟暂无模型请求记录</div>
      ) : (
        <div className="table-wrap">
          <table className="editorial-table">
            <thead>
              <tr>
                <th>模型</th>
                <th className="num-col">5m 请求</th>
                <th className="num-col">成功率</th>
                <th className="num-col">缓存命中</th>
                <th className="num-col">P95 首字 / 耗时</th>
                <th className="num-col">均速</th>
                <th className="num-col">上游成本</th>
                <th>状态</th>
                <th style={{ width: 28 }} />
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => {
                const st = modelStatusInfo(row.status);
                const hasCache = row.has_cache_data ?? row.cache_hit_ratio > 0;
                const hasTTFT = row.has_ttft_data ?? row.p95_ttft_ms > 0;
                const succCls =
                  row.success_ratio < 0.90 ? 'text-crit' : row.success_ratio < 0.97 ? 'text-warn' : 'text-ok';
                const cacheCls = !hasCache
                  ? 'text-muted'
                  : row.cache_hit_ratio < 0.50
                    ? 'text-crit'
                    : row.cache_hit_ratio < 0.70
                      ? 'text-warn'
                      : 'text-ok';

                return (
                  <tr
                    key={row.model_ref}
                    className="clickable-row"
                    onClick={() => onSelectModel(row)}
                  >
                    <td>
                      <div className="model-cell">
                        <span className="mono model-name">{row.model_ref}</span>
                        {row.active_issue_count > 0 && (
                          <span className="badge badge-warn">{row.active_issue_count} 项异常</span>
                        )}
                      </div>
                    </td>
                    <td className="num-col mono">
                      {row.eligible.toLocaleString()}
                      {row.rescued > 0 && (
                        <div className="cell-sub text-cobalt">兜底 {row.rescued}</div>
                      )}
                    </td>
                    <td className={`num-col mono ${succCls}`}>
                      {formatPct(row.success_ratio, 1)}
                      {row.failed > 0 && (
                        <div className="cell-sub text-muted">失败 {row.failed}</div>
                      )}
                    </td>
                    <td className={`num-col mono ${cacheCls}`}>
                      {hasCache ? formatPct(row.cache_hit_ratio, 1) : '待 V2 采集'}
                    </td>
                    <td className="num-col mono">
                      {hasTTFT ? formatLatencyMs(row.p95_ttft_ms) : '—'}
                      <span className="text-muted"> / </span>
                      {formatLatencyMs(row.p95_latency_ms)}
                    </td>
                    <td className="num-col mono text-muted">
                      {row.avg_tps > 0 ? `${row.avg_tps.toFixed(1)} tok/s` : '—'}
                    </td>
                    <td className="num-col mono">
                      {formatCredits(row.supplier_credits)} Cr
                      {Number(row.wasted_fail_credits) > 0 && (
                        <div className="cell-sub text-warn">损耗 {formatCredits(row.wasted_fail_credits)}</div>
                      )}
                    </td>
                    <td>
                      <span className={`badge badge-${st.cls}`}>{st.label}</span>
                    </td>
                    <td className="row-arrow">
                      <ChevronRight size={14} />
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
