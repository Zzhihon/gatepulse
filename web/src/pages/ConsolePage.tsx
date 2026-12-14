import { useEffect, useState } from 'react';
import {
  Activity,
  AlertOctagon,
  Check,
  Copy,
  ExternalLink,
  History,
  LogOut,
  Radio,
  RefreshCw,
  ShieldAlert,
  Sliders,
  Sparkles,
  Users,
} from 'lucide-react';
import { api } from '../api/client';
import type { AuditLog, ExplanationResponse, OverviewResponse, Phenomenon } from '../types/api';

type Tab = 'radar' | 'subscriptions' | 'status-admin' | 'history' | 'audit';

export function ConsolePage({ actor, onLogout }: { actor: string; onLogout: () => void }) {
  const [tab, setTab] = useState<Tab>('radar');
  const [data, setData] = useState<OverviewResponse | null>(null);
  const [auditLogs, setAuditLogs] = useState<AuditLog[]>([]);
  const [sseLive, setSseLive] = useState(false);
  const [toast, setToast] = useState<string>('');
  const [explainingId, setExplainingId] = useState<string | null>(null);
  const [explanations, setExplanations] = useState<Record<string, ExplanationResponse>>({});

  // Profile form state
  const [poolID, setPoolID] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [providerRef, setProviderRef] = useState('');
  const [resetRule, setResetRule] = useState('5h 滚动窗口');
  const [manualCredits, setManualCredits] = useState('150');

  // Banner form state
  const [bannerTitle, setBannerTitle] = useState('');
  const [bannerMsg, setBannerMsg] = useState('');
  const [bannerKind, setBannerKind] = useState<'info' | 'warning' | 'maintenance'>('info');
  const [bannerHours, setBannerHours] = useState(4);

  const flash = (msg: string) => {
    setToast(msg);
    window.setTimeout(() => setToast(''), 3200);
  };

  const loadOverview = async () => {
    try {
      const ov = await api.overview();
      setData(ov);
    } catch (e) {
      flash(`刷新失败: ${e instanceof Error ? e.message : String(e)}`);
    }
  };

  useEffect(() => {
    void loadOverview();
    const es = new EventSource('/api/events');
    es.addEventListener('ready', () => setSseLive(true));
    es.addEventListener('tick', () => void loadOverview());
    es.onerror = () => setSseLive(false);
    return () => es.close();
  }, []);

  useEffect(() => {
    if (tab === 'audit') {
      void api.listAudit().then((res) => setAuditLogs(res.items));
    }
  }, [tab]);

  const handleFeedback = async (p: Phenomenon, verdict: string, label: string) => {
    try {
      await api.submitFeedback(p.id, verdict, label);
      flash(`已记录核实「${label}」并重算 30 天额度校准基线`);
      await loadOverview();
    } catch (e) {
      flash(`提交反馈失败: ${e instanceof Error ? e.message : String(e)}`);
    }
  };

  const handleExplain = async (p: Phenomenon) => {
    setExplainingId(p.id);
    try {
      const res = await api.explain(p.id);
      setExplanations((prev) => ({ ...prev, [p.id]: res }));
      flash(`已完成按需解读（${res.model}）`);
    } catch (e) {
      flash(`按需解读失败: ${e instanceof Error ? e.message : String(e)}`);
    } finally {
      setExplainingId(null);
    }
  };

  const copyDraft = async (text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      flash('已复制脱敏用户通告草稿到剪贴板');
    } catch {
      flash('复制失败，请手动选中复制');
    }
  };

  const saveProfile = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!poolID.trim() || !providerRef.trim()) return;
    const creditsNum = Number(manualCredits);
    const units = Number.isFinite(creditsNum) && creditsNum > 0 ? String(Math.round(creditsNum)) + '0000000000' : '0';
    try {
      await api.upsertProfile({
        pool_id: poolID.trim(),
        display_name: displayName.trim() || poolID.trim(),
        provider_ref: providerRef.trim(),
        billing_mode: 'subscription',
        window_kind: 'rolling',
        window_seconds: 18000,
        timezone: 'Asia/Shanghai',
        reset_rule: resetRule.trim(),
        consumption: 'supplier_cost',
        manual_ceiling: units,
        member_keys: [],
      });
      setPoolID('');
      setDisplayName('');
      setProviderRef('');
      flash('已保存渠道订阅画像并记入审计日志');
      await loadOverview();
    } catch (err) {
      flash(`保存失败: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  const saveBanner = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!bannerTitle.trim() || !bannerMsg.trim()) return;
    const now = new Date();
    const ends = new Date(now.getTime() + bannerHours * 3600 * 1000);
    try {
      await api.upsertBanner({
        title: bannerTitle.trim(),
        message: bannerMsg.trim(),
        kind: bannerKind,
        starts_at: now.toISOString(),
        ends_at: ends.toISOString(),
      });
      setBannerTitle('');
      setBannerMsg('');
      flash('已发布公开状态页公告并原子刷新 /status 快照');
      await loadOverview();
    } catch (err) {
      flash(`发布失败: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  return (
    <div className="console-shell">
      <header className="topbar">
        <div className="topbar-left">
          <div className="brand-badge">
            <Activity size={18} color="#38bdf8" />
            <strong>GatePulse</strong>
          </div>
          <span className="pill-subtle">
            数据源: {data?.source_id ?? '—'} ({data?.gateway_type ?? '—'})
          </span>
          <span className={`live-dot ${sseLive ? 'on' : 'off'}`}>
            <Radio size={12} /> {sseLive ? 'SSE 实时连接' : '轮询同步'}
          </span>
          {data?.data_stale && <span className="pill-danger">采集陈旧</span>}
        </div>
        <div className="topbar-right">
          <a className="btn-ghost" href="/status" target="_blank" rel="noreferrer">
            <ExternalLink size={14} /> 公开状态页 /status
          </a>
          {data?.links?.srenautix_url && (
            <a className="btn-ghost" href={data.links.srenautix_url} target="_blank" rel="noreferrer">
              <ExternalLink size={14} /> SreNautix
            </a>
          )}
          <button className="btn-ghost" onClick={() => void loadOverview()}>
            <RefreshCw size={14} /> 刷新
          </button>
          <span className="muted small">{actor}</span>
          <button className="btn-ghost" onClick={onLogout} title="退出登录">
            <LogOut size={14} />
          </button>
        </div>
      </header>

      <nav className="tabs">
        <button className={tab === 'radar' ? 'active' : ''} onClick={() => setTab('radar')}>
          <AlertOctagon size={15} /> 实时态势雷达
        </button>
        <button className={tab === 'subscriptions' ? 'active' : ''} onClick={() => setTab('subscriptions')}>
          <Sliders size={15} /> 订阅画像与额度校准
        </button>
        <button className={tab === 'status-admin' ? 'active' : ''} onClick={() => setTab('status-admin')}>
          <ShieldAlert size={15} /> 公开状态页管理
        </button>
        <button className={tab === 'history' ? 'active' : ''} onClick={() => setTab('history')}>
          <History size={15} /> 历史归档 ({data?.resolved_feed.length ?? 0})
        </button>
        <button className={tab === 'audit' ? 'active' : ''} onClick={() => setTab('audit')}>
          <Users size={15} /> 治理审计
        </button>
      </nav>

      {toast && <div className="toast">{toast}</div>}

      {data && tab === 'radar' && (
        <main className="main-grid">
          {/* KPI Strip */}
          <section className="kpi-strip">
            <div className="kpi">
              <span className="muted small">近 5m 有效请求</span>
              <strong>{data.kpis.requests_5m.toLocaleString()}</strong>
            </div>
            <div className="kpi">
              <span className="muted small">近 5m 终态失败</span>
              <strong className={data.kpis.failed_5m > 20 ? 'text-danger' : ''}>{data.kpis.failed_5m.toLocaleString()}</strong>
            </div>
            <div className="kpi">
              <span className="muted small">Failover 救回</span>
              <strong className="text-info">{data.kpis.rescued_5m.toLocaleString()}</strong>
            </div>
            <div className="kpi">
              <span className="muted small">穿透用户热点</span>
              <strong className={data.kpis.active_phenomena > 0 ? 'text-danger' : 'text-ok'}>
                {data.kpis.active_phenomena}
              </strong>
            </div>
            <div className="kpi">
              <span className="muted small">供给侧风险</span>
              <strong className={data.kpis.supply_risks > 0 ? 'text-warn' : ''}>{data.kpis.supply_risks}</strong>
            </div>
            <div className="kpi">
              <span className="muted small">单用户循环（已降权）</span>
              <strong>{data.kpis.single_user_loops}</strong>
            </div>
          </section>

          {/* Upper Split: Hot Phenomena Feed + Supply Risk / Single-User Sidebar */}
          <section className="split-2col">
            <div className="panel">
              <div className="panel-head">
                <h2>实时热点现象流（按用户穿透痛感排序）</h2>
                <span className="muted small">确定性规则分钟级产出 · 单用户与已救回自动降权</span>
              </div>
              {data.hot_feed.length === 0 ? (
                <div className="empty-box">当前无多用户穿透异常，全站模型体验平稳。</div>
              ) : (
                <div className="phenom-list">
                  {data.hot_feed.map((p) => (
                    <article key={p.id} className={`phenom-card state-${p.lifecycle}`}>
                      <div className="phenom-top">
                        <div className="phenom-badges">
                          <span className={`badge badge-${p.lifecycle}`}>{p.lifecycle}</span>
                          <span className={`badge badge-conf-${p.confidence}`}>{p.confidence}</span>
                          {p.failover_rescued && <span className="badge badge-rescued">已救回 {(p.rescued_ratio * 100).toFixed(0)}%</span>}
                          {p.latest_verdict && <span className="badge badge-verdict">已核实: {p.latest_verdict}</span>}
                        </div>
                        <span className="score-chip">热度 {p.hot_score.toFixed(0)} · 证据 {p.cause_score}/100</span>
                      </div>
                      <h3>{p.headline}</h3>
                      <p className="muted">{p.summary}</p>

                      {/* Deterministic evidence checklist */}
                      <div className="evidence-list">
                        {p.evidence.map((ev) => (
                          <div key={ev.code} className={`ev-row ${ev.passed ? 'passed' : 'missed'}`}>
                            <span className="ev-dot">{ev.passed ? '✓' : '·'}</span>
                            <div>
                              <strong>{ev.title}</strong>
                              {ev.points ? <span className="ev-pts">+{ev.points}</span> : null}
                              <span className="muted"> — {ev.detail}</span>
                            </div>
                          </div>
                        ))}
                      </div>

                      {/* Error signatures */}
                      {p.error_signatures && p.error_signatures.length > 0 && (
                        <div className="sig-strip">
                          {p.error_signatures.map((s) => (
                            <span key={s.signature + s.http_status} className="sig-chip" title={s.sample}>
                              HTTP {s.http_status} · {s.error_kind} ({s.count})
                            </span>
                          ))}
                        </div>
                      )}

                      {/* Phase-2 External Signal Slot */}
                      <div className="ext-slot muted small">
                        外部舆情对照（Phase 2 预留位）：
                        {p.external_signals.length === 0
                          ? ' 未接入外部群聊源（当前纯内部遥测独立判定）'
                          : ` ${p.external_signals.length} 条关联讨论簇`}
                      </div>

                      {/* On-demand LLM Explanation Box */}
                      {(explanations[p.id] || p.llm_explanation) && (
                        <div className="explain-box">
                          <div className="phenom-top">
                            <strong><Sparkles size={13} /> 按需只读解读</strong>
                            {explanations[p.id]?.model && (
                              <span className="muted small">
                                模型: {explanations[p.id].model}
                                {explanations[p.id].tokens_used ? ` · ${explanations[p.id].tokens_used} tokens` : ''}
                              </span>
                            )}
                          </div>
                          <p>{explanations[p.id]?.summary || p.llm_explanation}</p>
                          {explanations[p.id]?.likely_mechanism && (
                            <p className="muted small">{explanations[p.id].likely_mechanism}</p>
                          )}
                          {explanations[p.id]?.suggested_checks && explanations[p.id].suggested_checks.length > 0 && (
                            <ul>
                              {explanations[p.id].suggested_checks.map((c, idx) => (
                                <li key={idx}>{c}</li>
                              ))}
                            </ul>
                          )}
                          {explanations[p.id]?.public_notice_hint && (
                            <p className="muted small">
                              <strong>建议对外通告：</strong>
                              {explanations[p.id].public_notice_hint}
                            </p>
                          )}
                        </div>
                      )}

                      {/* Action bar */}
                      <div className="action-bar">
                        <div className="feedback-group">
                          <span className="muted small">核实校准:</span>
                          <button className="btn-xs btn-ok" onClick={() => void handleFeedback(p, 'confirmed_quota', '确认：订阅额度打满')}>
                            <Check size={12} /> 确认为订阅打满
                          </button>
                          <button className="btn-xs" onClick={() => void handleFeedback(p, 'upstream_outage', '实际为上游波动')}>
                            上游波动
                          </button>
                          <button className="btn-xs" onClick={() => void handleFeedback(p, 'false_positive', '误报')}>
                            误报
                          </button>
                        </div>
                        <div className="utility-group">
                          <button
                            className="btn-xs"
                            disabled={explainingId === p.id}
                            onClick={() => void handleExplain(p)}
                          >
                            <Sparkles size={12} /> {explainingId === p.id ? '解读中...' : '按需解读'}
                          </button>
                          <button className="btn-xs" onClick={() => void copyDraft(p.public_draft)}>
                            <Copy size={12} /> 复制脱敏通告
                          </button>
                        </div>
                      </div>
                    </article>
                  ))}
                </div>
              )}
            </div>

            <aside className="side-stack">
              <div className="panel">
                <div className="panel-head">
                  <h2>供给侧风险榜（含已救回）</h2>
                  <span className="muted small">发现“用户成功但渠道在炸”</span>
                </div>
                {data.supply_feed.length === 0 ? (
                  <div className="empty-box small">暂无供给侧隐患</div>
                ) : (
                  <ul className="compact-list">
                    {data.supply_feed.map((p) => (
                      <li key={p.id}>
                        <div className="row-between">
                          <strong>{p.entity_display}</strong>
                          <span className="badge badge-conf-confirmed">风险 {p.supply_risk.toFixed(0)}</span>
                        </div>
                        <div className="muted small">
                          失败率 {(p.failure_ratio * 100).toFixed(1)}% · 救回 {(p.rescued_ratio * 100).toFixed(0)}% · {p.cause}
                        </div>
                      </li>
                    ))}
                  </ul>
                )}
              </div>

              <div className="panel">
                <div className="panel-head">
                  <h2>单用户异常 / 本地限额（已降权）</h2>
                  <span className="muted small">绝不误触公开状态页红灯</span>
                </div>
                {data.single_user_feed.length === 0 ? (
                  <div className="empty-box small">暂无单用户重试风暴</div>
                ) : (
                  <ul className="compact-list">
                    {data.single_user_feed.map((p) => (
                      <li key={p.id}>
                        <div className="row-between">
                          <strong>{p.entity_display}</strong>
                          <span className="tag-muted">仅 {p.affected_users} 人</span>
                        </div>
                        <div className="muted small">
                          单人占失败 {(p.dominant_user_share * 100).toFixed(0)}%（{p.failed_requests}/{p.eligible_requests}）
                        </div>
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            </aside>
          </section>

          {/* Lower Split: Model x Provider Matrix + Top Anomalous Users */}
          <section className="split-2col">
            <div className="panel">
              <div className="panel-head">
                <h2>Model × Provider 实时健康矩阵（近 5 分钟）</h2>
                <span className="muted small">独立区分尝试质量、Failover 救回与真实余额状态</span>
              </div>
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th>模型</th>
                      <th>供应商</th>
                      <th>尝试数</th>
                      <th>失败率</th>
                      <th>受影响人</th>
                      <th>救回率</th>
                      <th>消费(Credits)</th>
                      <th>密钥 / 余额状态</th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.matrix.map((m) => (
                      <tr key={`${m.model_ref}|${m.provider_ref}`}>
                        <td><code>{m.model_ref}</code></td>
                        <td>{m.provider_name}</td>
                        <td>{m.eligible}</td>
                        <td className={m.failure_ratio >= 0.4 ? 'text-danger' : m.failure_ratio >= 0.1 ? 'text-warn' : 'text-ok'}>
                          {(m.failure_ratio * 100).toFixed(1)}%
                        </td>
                        <td>{m.affected_users}</td>
                        <td>{m.rescued_ratio > 0 ? `${(m.rescued_ratio * 100).toFixed(0)}%` : '—'}</td>
                        <td>{m.supplier_credits}</td>
                        <td>
                          <span className={`state-tag ${m.active_key_state !== 'active' ? 'warn' : ''}`}>
                            {m.active_key_state}
                          </span>{' '}
                          <span className="muted small">{m.balance_display}</span>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>

            <div className="panel">
              <div className="panel-head">
                <h2>匿名用户高频报错与限额榜（Top 20）</h2>
                <span className="muted small">零 PII 匿名编号 U01..U20 · 拆出 local_quota vs upstream</span>
              </div>
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th>排名</th>
                      <th>模型</th>
                      <th>失败/总数</th>
                      <th>本地限额</th>
                      <th>余额拒绝</th>
                      <th>维度 / 归类</th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.top_users.map((u) => (
                      <tr key={`${u.rank}-${u.model_ref}`}>
                        <td><code>{u.user_ref}</code></td>
                        <td><code>{u.model_ref}</code></td>
                        <td>
                          {u.failed}/{u.requests} ({(u.failure_ratio * 100).toFixed(0)}%)
                        </td>
                        <td>{u.local_quota_count}</td>
                        <td>{u.billing_rejected_count}</td>
                        <td className="small">
                          {u.quota_metric ? `${u.quota_scope_type}:${u.quota_metric}` : u.dominant_error}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          </section>
        </main>
      )}

      {data && tab === 'subscriptions' && (
        <main className="main-grid">
          <section className="split-2col">
            <div className="panel">
              <div className="panel-head">
                <h2>已登记订阅计划画像与 30 天校准基线</h2>
                <span className="muted small">人工标注 + MAD/14天半衰期加权中位数自动校准</span>
              </div>
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th>订阅池 ID</th>
                      <th>名称 / 供应商</th>
                      <th>周期与重置规则</th>
                      <th>参考上限(Credits)</th>
                      <th>版本</th>
                      <th>操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.profiles.map((pr) => (
                      <tr key={pr.pool_id}>
                        <td><code>{pr.pool_id}</code></td>
                        <td>{pr.display_name} <span className="muted small">({pr.provider_ref})</span></td>
                        <td>{pr.window_kind} / {pr.reset_rule}</td>
                        <td>{pr.manual_ceiling ? (Number(pr.manual_ceiling) / 1e10).toFixed(0) : '自动校准'}</td>
                        <td>v{pr.version}</td>
                        <td>
                          <button
                            className="btn-xs"
                            onClick={async () => {
                              await api.deleteProfile(pr.pool_id);
                              flash('已删除订阅画像');
                              await loadOverview();
                            }}
                          >
                            删除
                          </button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              {data.baselines.length > 0 && (
                <div style={{ marginTop: 16 }}>
                  <h3 style={{ marginBottom: 8 }}>30 天经验上限基线</h3>
                  <div className="table-wrap">
                    <table>
                      <thead>
                        <tr>
                          <th>池 ID</th>
                          <th>有效样本数</th>
                          <th>置信等级</th>
                          <th>隔离态</th>
                          <th>计算时间</th>
                        </tr>
                      </thead>
                      <tbody>
                        {data.baselines.map((b) => (
                          <tr key={`${b.pool_id}-${b.version}`}>
                            <td><code>{b.pool_id}</code></td>
                            <td>{b.sample_count}</td>
                            <td><span className="badge badge-conf-confirmed">{b.confidence}</span></td>
                            <td>{b.quarantined ? `隔离中 (${b.quarantine_count}/3)` : '已生效'}</td>
                            <td className="small">{new Date(b.computed_at).toLocaleString('zh-CN')}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </div>
              )}
            </div>

            <div className="panel">
              <div className="panel-head">
                <h2>新增 / 更新渠道订阅画像</h2>
                <span className="muted small">落库 srenautix/gatepulse 本地库并写审计，无需改 Git</span>
              </div>
              <form className="form-stack" onSubmit={(e) => void saveProfile(e)}>
                <label>
                  <span>订阅池 ID (pool_id)</span>
                  <input value={poolID} onChange={(e) => setPoolID(e.target.value)} placeholder="如 pool-glm-coding-2" required />
                </label>
                <label>
                  <span>展示名称</span>
                  <input value={displayName} onChange={(e) => setDisplayName(e.target.value)} placeholder="如 智谱 GLM Pro 订阅池" />
                </label>
                <label>
                  <span>对应 Provider Ref</span>
                  <input value={providerRef} onChange={(e) => setProviderRef(e.target.value)} placeholder="如 prov-zhipu-coding" required />
                </label>
                <label>
                  <span>周期重置说明</span>
                  <input value={resetRule} onChange={(e) => setResetRule(e.target.value)} placeholder="5h 滚动窗口 / 每日 00:00" />
                </label>
                <label>
                  <span>参考额度上限（Credits，选填）</span>
                  <input type="number" value={manualCredits} onChange={(e) => setManualCredits(e.target.value)} />
                </label>
                <button className="btn-primary" type="submit">保存订阅画像</button>
              </form>
            </div>
          </section>
        </main>
      )}

      {data && tab === 'status-admin' && (
        <main className="main-grid">
          <section className="split-2col">
            <div className="panel">
              <div className="panel-head">
                <h2>当前生效公开状态页快照</h2>
                <a className="btn-xs" href="/status" target="_blank" rel="noreferrer">在新标签打开 /status</a>
              </div>
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th>公开 Slug</th>
                      <th>展示名</th>
                      <th>当前公开状态</th>
                      <th>持续自</th>
                    </tr>
                  </thead>
                  <tbody>
                    {(data.public_snapshot?.models ?? []).map((m) => (
                      <tr key={m.slug}>
                        <td><code>{m.slug}</code></td>
                        <td>{m.name}</td>
                        <td><strong>{m.state}</strong></td>
                        <td className="small">{new Date(m.since).toLocaleString('zh-CN')}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>

              <h3 style={{ marginTop: 18, marginBottom: 8 }}>当前生效公告 / 维护横幅</h3>
              {data.public_banners.length === 0 ? (
                <div className="empty-box small">当前无对外公告横幅</div>
              ) : (
                <ul className="compact-list">
                  {data.public_banners.map((b) => (
                    <li key={b.id} className="row-between">
                      <div>
                        <strong>[{b.kind}] {b.title}</strong>
                        <div className="muted small">{b.message}（截止 {new Date(b.ends_at).toLocaleString('zh-CN')}）</div>
                      </div>
                      <button
                        className="btn-xs"
                        onClick={async () => {
                          await api.deleteBanner(b.id);
                          flash('已撤回公告并刷新 /status');
                          await loadOverview();
                        }}
                      >
                        撤回
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </div>

            <div className="panel">
              <div className="panel-head">
                <h2>发布公开状态页公告 / 维护横幅</h2>
                <span className="muted small">选择 maintenance 将优先覆写 /status 为维护中</span>
              </div>
              <form className="form-stack" onSubmit={(e) => void saveBanner(e)}>
                <label>
                  <span>公告类型</span>
                  <select value={bannerKind} onChange={(e) => setBannerKind(e.target.value as 'info' | 'warning' | 'maintenance')}>
                    <option value="info">提示通告 (info)</option>
                    <option value="warning">波动说明 (warning)</option>
                    <option value="maintenance">计划维护 (maintenance，覆写状态灯)</option>
                  </select>
                </label>
                <label>
                  <span>标题</span>
                  <input value={bannerTitle} onChange={(e) => setBannerTitle(e.target.value)} placeholder="如：GLM 系列上游线路维护通告" required />
                </label>
                <label>
                  <span>正文（仅写对终端用户可见的脱敏文案）</span>
                  <textarea rows={3} value={bannerMsg} onChange={(e) => setBannerMsg(e.target.value)} required />
                </label>
                <label>
                  <span>有效时长（小时）</span>
                  <input type="number" min={1} max={72} value={bannerHours} onChange={(e) => setBannerHours(Number(e.target.value))} />
                </label>
                <button className="btn-primary" type="submit">立即发布到 /status</button>
              </form>
            </div>
          </section>
        </main>
      )}

      {data && tab === 'history' && (
        <main className="main-grid">
          <div className="panel">
            <div className="panel-head">
              <h2>已恢复历史现象归档（近 30 天）</h2>
              <span className="muted small">用于复盘断崖周期与核实历史误报</span>
            </div>
            {data.resolved_feed.length === 0 ? (
              <div className="empty-box">暂无已恢复的历史归档记录</div>
            ) : (
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th>对象</th>
                      <th>判定原因</th>
                      <th>受影响人</th>
                      <th>核实结论</th>
                      <th>开始 / 恢复时间</th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.resolved_feed.map((p) => (
                      <tr key={p.id}>
                        <td>{p.entity_display}</td>
                        <td>{p.cause}</td>
                        <td>{p.affected_users}</td>
                        <td>{p.latest_verdict || '未核实'}</td>
                        <td className="small">
                          {new Date(p.opened_at).toLocaleString('zh-CN')} →{' '}
                          {p.resolved_at ? new Date(p.resolved_at).toLocaleString('zh-CN') : '—'}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        </main>
      )}

      {tab === 'audit' && (
        <main className="main-grid">
          <div className="panel">
            <div className="panel-head">
              <h2>控制台治理审计链</h2>
              <span className="muted small">记录所有人工反馈、渠道画像、公告与覆写操作</span>
            </div>
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th>时间</th>
                    <th>操作者</th>
                    <th>动作</th>
                    <th>目标</th>
                    <th>详情</th>
                    <th>摘要哈希</th>
                  </tr>
                </thead>
                <tbody>
                  {auditLogs.map((a) => (
                    <tr key={a.id}>
                      <td className="small">{new Date(a.ts).toLocaleString('zh-CN')}</td>
                      <td>{a.actor_ref}</td>
                      <td><code>{a.action}</code></td>
                      <td><code>{a.target_ref}</code></td>
                      <td className="small">{a.detail || '—'}</td>
                      <td><code>{a.diff_hash}</code></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        </main>
      )}
    </div>
  );
}
