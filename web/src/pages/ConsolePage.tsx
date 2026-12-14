import { useCallback, useEffect, useMemo, useState } from 'react';
import { Activity, AlertTriangle, LogOut, Moon, RefreshCw, Sun } from 'lucide-react';
import { api } from '../api/client';
import type {
  KlineMetric,
  KlineRange,
  KlineResponse,
  ModelHealthRow,
  OverviewResponse,
  Phenomenon,
  ProviderHealthRow,
} from '../types/api';
import { HealthStrip } from '../components/HealthStrip';
import { HotIssueSurface } from '../components/HotIssueSurface';
import { PlatformPulseCard } from '../components/PlatformPulseCard';
import { ProviderHealthCard } from '../components/ProviderHealthCard';
import { ModelHealthTable } from '../components/ModelHealthTable';
import { EventTrendView, type TrendTarget } from '../components/EventTrendView';
import { SliceDiagnosticDrawer } from '../components/SliceDiagnosticDrawer';
import {
  displayIssueSubtitle,
  displayIssueTitle,
  formatClock,
  formatPct,
  keyStateInfo,
  resolveIssueProviderName,
} from '../utils/format';

interface ConsolePageProps {
  actor: string;
  theme: 'light' | 'dark';
  onToggleTheme: () => void;
  onLogout: () => void;
}

export function ConsolePage({ actor, theme, onToggleTheme, onLogout }: ConsolePageProps) {
  const [data, setData] = useState<OverviewResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [sseLive, setSseLive] = useState(false);
  const [refreshTick, setRefreshTick] = useState(0);
  const [toast, setToast] = useState('');

  // Level 2 & Level 3 progressive disclosure state
  const [trendTarget, setTrendTarget] = useState<TrendTarget | null>(null);
  const [trendMetric, setTrendMetric] = useState<KlineMetric>('failure');
  const [sliceState, setSliceState] = useState<{
    idx: number | null;
    kline: KlineResponse | null;
    metric: KlineMetric;
    range: KlineRange;
  }>({
    idx: null,
    kline: null,
    metric: 'failure',
    range: '24h',
  });

  const flash = useCallback((msg: string) => {
    setToast(msg);
    window.setTimeout(() => {
      setToast((cur) => (cur === msg ? '' : cur));
    }, 2800);
  }, []);

  const loadOverview = useCallback(async (manual = false) => {
    try {
      const ov = await api.overview();
      setData(ov);
      setLoadError('');
      setRefreshTick((t) => t + 1);
      if (manual) flash('已刷新最新业务遥测');
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setLoadError(msg);
      if (manual) flash(`刷新失败：${msg}`);
    } finally {
      setLoading(false);
    }
  }, [flash]);

  useEffect(() => {
    void loadOverview(false);

    // Live SSE push + reliable 15s fallback poll
    const es = new EventSource('/api/events');
    es.addEventListener('ready', () => setSseLive(true));
    es.addEventListener('tick', () => {
      setSseLive(true);
      void loadOverview(false);
    });
    es.onerror = () => setSseLive(false);

    const timer = window.setInterval(() => {
      void loadOverview(false);
    }, 15000);

    return () => {
      es.close();
      window.clearInterval(timer);
    };
  }, [loadOverview]);

  // Unified ranked active issues (prefer backend ranked_issues, deduplicated fallback if legacy)
  const rankedIssues: Phenomenon[] = useMemo(() => {
    if (!data) return [];
    if (data.ranked_issues && data.ranked_issues.length > 0) return data.ranked_issues;
    const seen = new Set<string>();
    const merged: Phenomenon[] = [];
    for (const list of [data.hot_feed, data.supply_feed, data.single_user_feed]) {
      for (const p of list ?? []) {
        if (!seen.has(p.id)) {
          seen.add(p.id);
          merged.push(p);
        }
      }
    }
    return merged;
  }, [data]);

  // Keep selected issue fresh whenever overview ticks
  const liveTrendTarget: TrendTarget | null = useMemo(() => {
    if (!trendTarget) return null;
    if (trendTarget.kind === 'issue' && trendTarget.issue) {
      const fresh =
        rankedIssues.find((p) => p.id === trendTarget.issue!.id) ??
        data?.resolved_feed.find((p) => p.id === trendTarget.issue!.id) ??
        trendTarget.issue;
      return {
        ...trendTarget,
        issue: fresh,
        title: displayIssueTitle(fresh),
        subtitle: displayIssueSubtitle(fresh),
      };
    }
    return trendTarget;
  }, [trendTarget, rankedIssues, data]);

  const openIssueTrend = (issue: Phenomenon) => {
    const defaultMetric: KlineMetric =
      issue.impact_domain === 'latency'
        ? 'latency'
        : issue.impact_domain === 'cache'
          ? 'cache'
          : 'failure';
    setTrendMetric(defaultMetric);
    setSliceState({ idx: null, kline: null, metric: defaultMetric, range: '24h' });
    setTrendTarget({
      kind: 'issue',
      issue,
      model: issue.model_ref ?? '',
      provider: issue.provider_ref ?? '',
      providerName: resolveIssueProviderName(issue),
      title: displayIssueTitle(issue),
      subtitle: displayIssueSubtitle(issue),
    });
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const openModelTrend = (row: ModelHealthRow) => {
    const defaultMetric: KlineMetric =
      row.success_ratio < 0.96
        ? 'failure'
        : (row.has_cache_data ?? row.cache_hit_ratio > 0) && row.cache_hit_ratio < 0.55
          ? 'cache'
          : 'latency';
    setTrendMetric(defaultMetric);
    setSliceState({ idx: null, kline: null, metric: defaultMetric, range: '24h' });
    setTrendTarget({
      kind: 'model',
      model: row.model_ref,
      provider: '',
      title: `${row.model_ref} · 全渠道趋势`,
      subtitle: `近 5 分钟 ${row.eligible.toLocaleString()} 次请求 · 成功率 ${formatPct(row.success_ratio, 1)} · 可切换失败率 / 时延 / 缓存命中率`,
    });
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const openProviderTrend = (row: ProviderHealthRow) => {
    const defaultMetric: KlineMetric =
      row.success_ratio < 0.97 || row.active_issue_count > 0 ? 'failure' : 'latency';
    setTrendMetric(defaultMetric);
    setSliceState({ idx: null, kline: null, metric: defaultMetric, range: '24h' });
    const keySt = keyStateInfo(row.active_key_state);
    setTrendTarget({
      kind: 'provider',
      model: '',
      provider: row.provider_ref,
      providerName: row.provider_name,
      title: `${row.provider_name} · 上游渠道趋势`,
      subtitle: `近 5 分钟 ${row.eligible.toLocaleString()} 次请求 · 成功率 ${formatPct(row.success_ratio, 1)}${row.rescued > 0 ? ` · 容灾兜底 ${row.rescued} 次` : ''} · 密钥${keySt.label}`,
    });
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const openPlatformTrend = (metric: KlineMetric = 'failure') => {
    setTrendMetric(metric);
    setSliceState({ idx: null, kline: null, metric, range: '24h' });
    const titleMap: Record<KlineMetric, string> = {
      failure: '全站请求失败率趋势',
      latency: '全站 P95 时延趋势',
      cache: '全站 Prompt 缓存命中率趋势',
    };
    setTrendTarget({
      kind: 'platform',
      model: '',
      provider: '',
      title: titleMap[metric],
      subtitle: '聚合全部模型与上游通道的历史趋势，点击任意时间点可查看该时段请求量与错误拆解',
    });
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const closeTrend = () => {
    setTrendTarget(null);
    setSliceState({ idx: null, kline: null, metric: 'failure', range: '24h' });
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const updatedClock = formatClock(data?.last_poll_ok_at || data?.generated_at);
  const isStale = Boolean(data?.data_stale);

  return (
    <div className="app-root">
      {/* Minimalist Warm Editorial Top Bar */}
      <header className="topbar">
        <div className="topbar-left">
          <button type="button" className="brand-btn" onClick={closeTrend} title="返回大盘总览">
            <span className="brand-mark" aria-hidden="true">
              <Activity size={17} strokeWidth={2.2} />
            </span>
            <span className="brand-name">GatePulse</span>
          </button>

          <span className="topbar-divider" />

          {isStale ? (
            <span className="freshness-pill stale" title={data?.last_error || '数据采集存在延迟'}>
              <AlertTriangle size={12} /> 数据延迟 · {updatedClock}
            </span>
          ) : (
            <span className="freshness-pill live">
              <span className={`pulse-dot ${sseLive ? 'on' : ''}`} />
              实时 · 更新于 <span className="mono">{updatedClock}</span>
            </span>
          )}
        </div>

        <div className="topbar-right">
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => void loadOverview(true)}
            title="立即拉取最新遥测"
          >
            <RefreshCw size={13} /> 刷新
          </button>

          <button
            type="button"
            className="btn btn-sm"
            onClick={onToggleTheme}
            title="切换浅色 / 深色主题"
          >
            {theme === 'dark' ? <Sun size={13} /> : <Moon size={13} />}
            <span>{theme === 'dark' ? '暖瓷浅色' : '炭墨深色'}</span>
          </button>

          <span className="actor-pill">{actor || '值班'}</span>

          <button type="button" className="btn btn-sm btn-icon" onClick={onLogout} title="退出登录" aria-label="退出登录">
            <LogOut size={13} />
          </button>
        </div>
      </header>

      {/* Main Content Canvas */}
      <main className="page-container">
        {loading && !data ? (
          <div className="loading-shell">
            <RefreshCw size={18} className="spin-icon" />
            <span>正在加载实时经营与体验数据…</span>
          </div>
        ) : loadError && !data ? (
          <div className="panel error-banner-panel">
            <div className="alert-error">获取实时数据失败：{loadError}</div>
            <button type="button" className="btn btn-primary btn-sm" onClick={() => void loadOverview(true)}>
              重试加载
            </button>
          </div>
        ) : data && !liveTrendTarget ? (
          /* ===================== LEVEL 1: MULTI-VIEW EXECUTIVE OVERVIEW ===================== */
          <div className="overview-stack">
            <HealthStrip
              health={data.business_health}
              kpis={data.kpis}
              onOpenPlatformTrend={openPlatformTrend}
            />

            {/* Balanced 2-Column Executive Workspace Above the Fold */}
            <div className="exec-workspace">
              <div className="exec-left-col">
                <HotIssueSurface
                  activeIssues={rankedIssues}
                  resolvedIssues={data.resolved_feed ?? []}
                  onSelectIssue={openIssueTrend}
                  onOpenPlatformTrend={() => openPlatformTrend('failure')}
                />

                <ModelHealthTable
                  rows={data.business_health?.model_health_grid ?? []}
                  onSelectModel={openModelTrend}
                />
              </div>

              <div className="exec-right-col">
                <PlatformPulseCard
                  health={data.business_health}
                  kpis={data.kpis}
                  onOpenPlatformTrend={openPlatformTrend}
                />

                <ProviderHealthCard
                  providers={data.business_health?.provider_health_grid}
                  matrix={data.matrix ?? []}
                  activeIssues={rankedIssues}
                  onSelectProvider={openProviderTrend}
                />
              </div>
            </div>
          </div>
        ) : data && liveTrendTarget ? (
          /* ===================== LEVEL 2: EVENT TREND TIMELINE ===================== */
          <EventTrendView
            target={liveTrendTarget}
            activeIssues={rankedIssues}
            modelGrid={data.business_health?.model_health_grid ?? []}
            providerGrid={data.business_health?.provider_health_grid ?? []}
            matrix={data.matrix ?? []}
            initialMetric={trendMetric}
            refreshTick={refreshTick}
            selectedSliceIdx={sliceState.idx}
            onBack={closeTrend}
            onSwitchIssue={openIssueTrend}
            onSelectSlice={(idx, klineData, metric, range) =>
              setSliceState({ idx, kline: klineData, metric, range })
            }
          />
        ) : null}
      </main>

      {/* ===================== LEVEL 3: TIME-SLICE DIAGNOSTIC DRAWER ===================== */}
      <SliceDiagnosticDrawer
        open={Boolean(liveTrendTarget && sliceState.idx !== null && sliceState.kline)}
        issue={liveTrendTarget?.issue ?? null}
        targetTitle={liveTrendTarget?.title ?? ''}
        targetModel={liveTrendTarget?.model}
        targetProvider={liveTrendTarget?.provider}
        kline={sliceState.kline}
        sliceIdx={sliceState.idx}
        metric={sliceState.metric}
        range={sliceState.range}
        matrix={data?.matrix ?? []}
        onClose={() => setSliceState((s) => ({ ...s, idx: null }))}
        onStepSlice={(nextIdx) => setSliceState((s) => ({ ...s, idx: nextIdx }))}
        onNotify={flash}
      />

      {toast && (
        <div className="toast-stack" role="status" aria-live="polite">
          <div className="toast">{toast}</div>
        </div>
      )}
    </div>
  );
}
