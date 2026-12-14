import { useEffect, useState } from 'react';
import { Activity, AlertTriangle, CheckCircle2, Clock, RefreshCw, Wrench } from 'lucide-react';
import { api } from '../api/client';
import type { PublicSnapshot, PublicState } from '../types/api';

const STATE_META: Record<PublicState, { label: string; color: string; bg: string }> = {
  operational: { label: '运行正常', color: '#10b981', bg: 'rgba(16,185,129,0.12)' },
  degraded: { label: '性能降级', color: '#f59e0b', bg: 'rgba(245,158,11,0.14)' },
  outage: { label: '服务异常', color: '#ef4444', bg: 'rgba(239,68,68,0.14)' },
  maintenance: { label: '维护中', color: '#6366f1', bg: 'rgba(99,102,241,0.14)' },
  unknown: { label: '暂缺数据', color: '#64748b', bg: 'rgba(100,116,139,0.14)' },
};

export function PublicStatusPage() {
  const [snap, setSnap] = useState<PublicSnapshot | null>(null);
  const [etag, setEtag] = useState<string | undefined>(undefined);
  const [error, setError] = useState<string>('');
  const [loading, setLoading] = useState(true);

  const load = async (currentEtag?: string) => {
    try {
      const res = await api.fetchPublicStatus(currentEtag);
      if (!res.notModified && res.snapshot) {
        setSnap(res.snapshot);
        setEtag(res.etag);
      }
      setError('');
    } catch (e) {
      setError(e instanceof Error ? e.message : '加载状态失败');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(etag), 30_000);
    return () => window.clearInterval(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [etag]);

  const overall = snap?.overall ?? 'unknown';
  const meta = STATE_META[overall];

  return (
    <div className="status-shell">
      <header className="status-header">
        <div className="brand-row">
          <Activity size={22} color="#38bdf8" />
          <div>
            <h1>{snap?.site_title || 'Model Status'}</h1>
            <p className="muted">{snap?.site_subtitle || '基于真实请求流量自动聚合的模型可用性状态（零探针成本）'}</p>
          </div>
        </div>
        <button className="btn-ghost" onClick={() => void load()} title="刷新状态">
          <RefreshCw size={15} />
          <span>刷新</span>
        </button>
      </header>

      <section className="overall-banner" style={{ borderColor: meta.color, background: meta.bg }}>
        <div className="overall-left">
          {overall === 'operational' && <CheckCircle2 size={24} color={meta.color} />}
          {(overall === 'degraded' || overall === 'outage') && <AlertTriangle size={24} color={meta.color} />}
          {overall === 'maintenance' && <Wrench size={24} color={meta.color} />}
          {overall === 'unknown' && <Clock size={24} color={meta.color} />}
          <div>
            <strong style={{ color: meta.color, fontSize: 18 }}>
              {overall === 'operational'
                ? '全部核心模型运行正常'
                : overall === 'degraded'
                  ? '部分模型存在响应波动'
                  : overall === 'outage'
                    ? '部分模型当前出现服务异常'
                    : overall === 'maintenance'
                      ? '系统处于计划维护窗口'
                      : '状态同步中'}
            </strong>
            <div className="muted small">
              最近更新：{snap?.generated_at ? new Date(snap.generated_at).toLocaleString('zh-CN') : '—'}
            </div>
          </div>
        </div>
        <span className="pill" style={{ color: meta.color, borderColor: meta.color }}>
          {meta.label}
        </span>
      </section>

      {error && <div className="alert-error">状态拉取异常：{error}</div>}

      {snap?.banners && snap.banners.length > 0 && (
        <section className="banner-stack">
          {snap.banners.map((b) => (
            <div key={b.id} className={`notice-banner kind-${b.kind}`}>
              <strong>{b.title}</strong>
              <p>{b.message}</p>
              <span className="muted small">
                有效期至 {new Date(b.ends_at).toLocaleString('zh-CN')}
              </span>
            </div>
          ))}
        </section>
      )}

      <section className="status-list">
        {loading && !snap && <div className="empty-box">正在加载模型状态...</div>}
        {snap && snap.models.length === 0 && <div className="empty-box">暂未配置公开模型目录</div>}
        {snap?.models.map((m) => {
          const mm = STATE_META[m.state];
          return (
            <div key={m.slug} className="status-model-row">
              <div className="status-model-top">
                <div>
                  <span className="model-name">{m.name}</span>
                  {m.group && <span className="tag-muted">{m.group}</span>}
                </div>
                <span className="pill" style={{ color: mm.color, background: mm.bg, borderColor: mm.color }}>
                  {mm.label}
                </span>
              </div>
              <div className="uptime-bars" aria-label="近 24 小时状态条">
                {(m.history ?? []).map((cell, idx) => (
                  <span
                    key={`${m.slug}-${idx}`}
                    className="uptime-cell"
                    style={{ background: STATE_META[cell.state].color }}
                    title={`${cell.label} · ${STATE_META[cell.state].label}`}
                  />
                ))}
              </div>
              <div className="status-model-foot muted small">
                <span>24 小时前</span>
                <span>当前状态持续自 {new Date(m.since).toLocaleTimeString('zh-CN')}</span>
                <span>现在</span>
              </div>
            </div>
          );
        })}
      </section>

      <footer className="status-footer muted small">
        <span>Powered by GatePulse · 物理隔离脱敏公开视图</span>
        <span>单用户异常与已自动容灾的内部线路抖动不会误触发状态变红</span>
      </footer>
    </div>
  );
}
