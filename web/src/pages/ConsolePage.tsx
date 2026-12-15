import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Activity, AlertTriangle, Bell, LogOut, Moon, Pause, RefreshCw, Sun } from 'lucide-react';
import { api } from '../api/client';
import type {
  FamilyHealthRow,
  KlineMetric,
  KlineRange,
  KlineResponse,
  ModelHealthRow,
  OpportunitiesResponse,
  OpportunityItem,
  OpportunityTaxType,
  OpportunityWindow,
  OverviewResponse,
  Phenomenon,
  ProviderHealthRow,
  RecentShock,
  TuningCheckpointView,
  TuningListResponse,
  TuningWindow,
} from '../types/api';
import { HealthStrip } from '../components/HealthStrip';
import { RecentShockBanner } from '../components/RecentShockBanner';
import { FamilyHealthStrip } from '../components/FamilyHealthStrip';
import { RecoverableLedgerBar } from '../components/RecoverableLedgerBar';
import {
  HotIssueSurface,
  type OppCompanionView,
  type OppSubFilter,
  type SurfaceTab,
} from '../components/HotIssueSurface';
import { PlatformPulseCard } from '../components/PlatformPulseCard';
import { ProviderHealthCard } from '../components/ProviderHealthCard';
import { ModelHealthTable } from '../components/ModelHealthTable';
import { EventTrendView, type TrendTarget } from '../components/EventTrendView';
import { SliceDiagnosticDrawer } from '../components/SliceDiagnosticDrawer';
import { P0InsightsBand } from '../components/P0InsightsBand';
import {
  causeLabel,
  cleanProviderDisplay,
  displayIssueSubtitle,
  displayIssueTitle,
  formatClock,
  formatFamilyDisplay,
  formatLatencyMs,
  formatMinutesAgo,
  formatOpportunityTitle,
  formatPct,
  formatShockDuration,
  keyStateInfo,
  resolveIssueProviderName,
  sanitizeText,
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
  const [pendingUpdate, setPendingUpdate] = useState(false);
  const [toast, setToast] = useState('');
  const [dismissedShockKeys, setDismissedShockKeys] = useState<Record<string, boolean>>({});
  const deepLinkResolvedRef = useRef<string | null>(null);

  // Opportunities / Recoverable Ledger state (shared across RecoverableLedgerBar, HotIssueSurface, Level-2)
  const [oppWindow, setOppWindow] = useState<OpportunityWindow>('24h');
  const [oppCache, setOppCache] = useState<Partial<Record<OpportunityWindow, OpportunitiesResponse>>>({});
  const [oppLoading, setOppLoading] = useState(true);
  const [oppError, setOppError] = useState('');
  const [oppReloadNonce, setOppReloadNonce] = useState(0);

  // Unified HotIssueSurface tab, companion view & opportunity sub-filter
  const [surfaceTab, setSurfaceTab] = useState<SurfaceTab>('focus');
  const [oppSubFilter, setOppSubFilter] = useState<OppSubFilter>('all');
  const [oppView, setOppView] = useState<OppCompanionView>('ranking');

  // Tuning checkpoints & before/after verification state
  const [tuningWindow, setTuningWindow] = useState<TuningWindow>('24h');
  const [tuningCache, setTuningCache] = useState<Partial<Record<TuningWindow, TuningListResponse>>>({});
  const [tuningLoading, setTuningLoading] = useState<boolean>(false);
  const [tuningError, setTuningError] = useState<string>('');
  const [tuningReloadNonce, setTuningReloadNonce] = useState<number>(0);

  // Level 2 & Level 3 progressive disclosure state
  const [trendTarget, setTrendTarget] = useState<TrendTarget | null>(null);
  const trendOpenRef = useRef(false);
  trendOpenRef.current = Boolean(trendTarget);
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

  const handleDismissShock = useCallback((key: string) => {
    setDismissedShockKeys((prev) => ({ ...prev, [key]: true }));
  }, []);

  const syncPhenomenonQueryParam = useCallback((phenomenonId?: string) => {
    try {
      const url = new URL(window.location.href);
      const cur = url.searchParams.get('phenomenon');
      if (phenomenonId) {
        if (cur === phenomenonId) return;
        url.searchParams.set('phenomenon', phenomenonId);
      } else {
        if (!cur) return;
        url.searchParams.delete('phenomenon');
      }
      window.history.replaceState(null, '', `${url.pathname}${url.search}${url.hash}`);
    } catch {
      // ignore history API restrictions
    }
  }, []);

  const loadOverview = useCallback(
    async (manual = false) => {
      try {
        const ov = await api.overview();
        setData(ov);
        setLoadError('');
        setPendingUpdate(false);
        setRefreshTick((t) => t + 1);
        if (manual) {
          flash(trendOpenRef.current ? '已刷新当前趋势与样本' : '已刷新最新业务遥测');
        }
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        setLoadError(msg);
        if (manual) flash(`刷新失败：${msg}`);
      } finally {
        setLoading(false);
      }
    },
    [flash],
  );

  useEffect(() => {
    void loadOverview(false);

    // Live SSE push + reliable 15s fallback poll (both paused while inspecting Level-2/3 trend views)
    const es = new EventSource('/api/events');
    es.addEventListener('ready', () => setSseLive(true));
    es.addEventListener('tick', () => {
      setSseLive(true);
      if (trendOpenRef.current) {
        setPendingUpdate(true);
        return;
      }
      void loadOverview(false);
    });
    es.onerror = () => setSseLive(false);

    const timer = window.setInterval(() => {
      if (trendOpenRef.current) return;
      void loadOverview(false);
    }, 15000);

    return () => {
      es.close();
      window.clearInterval(timer);
    };
  }, [loadOverview]);

  // Fetch opportunities when window switches or refreshTick updates (paused automatically when Level-2 is open)
  useEffect(() => {
    let cancelled = false;
    setOppLoading(true);
    setOppError('');

    api
      .opportunities({ window: oppWindow })
      .then((res) => {
        if (cancelled) return;
        setOppCache((prev) => ({ ...prev, [oppWindow]: res }));
      })
      .catch((err) => {
        if (cancelled) return;
        setOppError(err instanceof Error ? err.message : '加载可回收账单失败');
      })
      .finally(() => {
        if (!cancelled) setOppLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [oppWindow, refreshTick, oppReloadNonce]);

  const oppData = oppCache[oppWindow] ?? null;
  const oppSupported = oppData ? oppData.supported !== false : true;
  const oppItems = useMemo(() => (oppSupported ? oppData?.items ?? [] : []), [oppData, oppSupported]);
  const cacheMatrix = useMemo(
    () => (oppSupported ? oppData?.cache_matrix ?? [] : []),
    [oppData, oppSupported],
  );
  const clientProtocols = useMemo(
    () => (oppSupported ? oppData?.client_protocols ?? [] : []),
    [oppData, oppSupported],
  );
  const failoverPairs = useMemo(
    () => (oppSupported ? oppData?.failover_pairs ?? [] : []),
    [oppData, oppSupported],
  );
  const providerCrossModel = useMemo(
    () => (oppSupported ? oppData?.provider_cross_model ?? [] : []),
    [oppData, oppSupported],
  );
  const stageTimings = oppSupported ? oppData?.stage_timings : undefined;

  // Fetch tuning checkpoints for before/after impact verification
  useEffect(() => {
    let cancelled = false;
    setTuningLoading(true);
    setTuningError('');

    api
      .listTuning(tuningWindow)
      .then((res) => {
        if (cancelled) return;
        setTuningCache((prev) => ({ ...prev, [tuningWindow]: res }));
      })
      .catch((err) => {
        if (cancelled) return;
        setTuningError(err instanceof Error ? err.message : '加载调优验效记录失败');
      })
      .finally(() => {
        if (!cancelled) setTuningLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [tuningWindow, refreshTick, tuningReloadNonce]);

  const tuningData = tuningCache[tuningWindow] ?? null;

  const handleTuningCreated = useCallback((cp: TuningCheckpointView) => {
    setTuningCache((prev) => {
      const next = { ...prev };
      for (const win of ['24h', '7d'] as TuningWindow[]) {
        const cur = next[win];
        if (cur) {
          next[win] = {
            ...cur,
            items: [cp, ...cur.items.filter((x) => x.id !== cp.id)],
          };
        }
      }
      return next;
    });
    setTuningReloadNonce((n) => n + 1);
  }, []);

  const handleDeleteTuning = useCallback(
    async (id: string) => {
      try {
        await api.deleteTuning(id);
        setTuningCache((prev) => {
          const next = { ...prev };
          for (const win of ['24h', '7d'] as TuningWindow[]) {
            const cur = next[win];
            if (cur) {
              next[win] = { ...cur, items: cur.items.filter((x) => x.id !== id) };
            }
          }
          return next;
        });
        flash('已删除该条调优验效记录');
        setTuningReloadNonce((n) => n + 1);
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        flash(`删除失败：${msg}`);
      }
    },
    [flash],
  );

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

  // Keep selected issue / family / opportunity fresh whenever overview or opportunities refresh manually
  const liveTrendTarget: TrendTarget | null = useMemo(() => {
    if (!trendTarget) return null;
    if (trendTarget.kind === 'issue' && trendTarget.issue) {
      const fresh =
        rankedIssues.find((p) => p.id === trendTarget.issue!.id) ??
        data?.resolved_feed.find((p) => p.id === trendTarget.issue!.id) ??
        trendTarget.issue;
      const freshFamKey = fresh.entity_kind === 'family' ? (fresh.family || fresh.entity_ref) : '';
      const freshFamilyRow = freshFamKey
        ? data?.family_health?.find((f) => f.family.toLowerCase() === freshFamKey.toLowerCase()) ?? trendTarget.familyRow
        : trendTarget.familyRow;
      return {
        ...trendTarget,
        issue: fresh,
        family: freshFamKey || trendTarget.family,
        familyRow: freshFamilyRow,
        title: displayIssueTitle(fresh),
        subtitle: displayIssueSubtitle(fresh),
      };
    }
    if (trendTarget.kind === 'family' && trendTarget.family) {
      const freshFamilyRow =
        data?.family_health?.find((f) => f.family.toLowerCase() === trendTarget.family!.toLowerCase()) ??
        trendTarget.familyRow;
      return {
        ...trendTarget,
        familyRow: freshFamilyRow,
      };
    }
    if (trendTarget.kind === 'opportunity' && trendTarget.opportunity) {
      const freshOpp =
        oppItems.find((o) => o.id === trendTarget.opportunity!.id) ?? trendTarget.opportunity;
      const freshRow =
        cacheMatrix.find((r) => r.model_ref === freshOpp.model_ref) ?? trendTarget.cacheMatrixRow;
      return {
        ...trendTarget,
        opportunity: freshOpp,
        cacheMatrixRow: freshRow,
        opportunitySummary: oppData?.summary ?? trendTarget.opportunitySummary,
        opportunityWindow: oppWindow,
        title: formatOpportunityTitle(freshOpp),
        subtitle: freshOpp.headline,
      };
    }
    return trendTarget;
  }, [trendTarget, rankedIssues, data, oppItems, cacheMatrix, oppData?.summary, oppWindow]);

  const handleSelectLedgerTax = (tax: OpportunityTaxType) => {
    setSurfaceTab('opportunities');
    setOppView('ranking');
    setOppSubFilter(tax);
    const el = document.getElementById('hot-issue-surface');
    if (el) {
      const rect = el.getBoundingClientRect();
      if (rect.top < 54 || rect.top > window.innerHeight * 0.65) {
        el.scrollIntoView({ behavior: 'smooth', block: 'start' });
      }
    }
  };

  const openOpportunityTrend = (item: OpportunityItem) => {
    trendOpenRef.current = true;
    syncPhenomenonQueryParam(undefined);
    const matchedRow = cacheMatrix.find((r) => r.model_ref === item.model_ref);
    setPendingUpdate(false);
    setSliceState({ idx: null, kline: null, metric: 'failure', range: '24h' });
    setTrendTarget({
      kind: 'opportunity',
      opportunity: item,
      cacheMatrixRow: matchedRow,
      opportunitySummary: oppData?.summary,
      opportunityWindow: oppWindow,
      model: item.model_ref,
      provider: item.provider_ref,
      providerName: cleanProviderDisplay(item.provider_name, item.provider_ref),
      title: formatOpportunityTitle(item),
      subtitle: item.headline,
    });
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const openIssueTrend = useCallback(
    (issue: Phenomenon, opts?: { initialRange?: KlineRange; recentShock?: RecentShock; preserveUrl?: boolean }) => {
      trendOpenRef.current = true;
      const defaultMetric: KlineMetric =
        issue.impact_domain === 'latency'
          ? 'latency'
          : issue.impact_domain === 'cache'
            ? 'cache'
            : 'failure';
      const initRange: KlineRange = opts?.initialRange ?? '24h';
      const isFamilyIssue = issue.entity_kind === 'family';
      const famName = isFamilyIssue ? (issue.family || issue.entity_ref || '') : '';
      const matchedFam = famName
        ? data?.family_health?.find((f) => f.family.toLowerCase() === famName.toLowerCase())
        : undefined;
      if (!opts?.preserveUrl) {
        const curParam = new URLSearchParams(window.location.search).get('phenomenon');
        if (curParam && curParam !== issue.id) {
          syncPhenomenonQueryParam(issue.id);
        }
      }
      setPendingUpdate(false);
      setTrendMetric(defaultMetric);
      setSliceState({ idx: null, kline: null, metric: defaultMetric, range: initRange });
      setTrendTarget({
        kind: 'issue',
        issue,
        family: famName || undefined,
        familyRow: matchedFam,
        recentShock: opts?.recentShock,
        model: isFamilyIssue ? '' : (issue.model_ref ?? ''),
        provider: isFamilyIssue ? '' : (issue.provider_ref ?? ''),
        providerName: isFamilyIssue ? '' : resolveIssueProviderName(issue),
        initialRange: initRange,
        title: displayIssueTitle(issue),
        subtitle: displayIssueSubtitle(issue),
      });
      window.scrollTo({ top: 0, behavior: 'smooth' });
    },
    [data?.family_health, syncPhenomenonQueryParam],
  );

  // Support ?phenomenon=<id> URL deep-link (e.g. from Telegram early-warning pushes)
  useEffect(() => {
    if (!data) return;
    const phId = new URLSearchParams(window.location.search).get('phenomenon')?.trim() ?? '';
    if (!phId || deepLinkResolvedRef.current === phId) return;

    const matched =
      rankedIssues.find((p) => p.id === phId) ??
      (data.resolved_feed ?? []).find((p) => p.id === phId);
    if (matched) {
      deepLinkResolvedRef.current = phId;
      openIssueTrend(matched, { preserveUrl: true });
      return;
    }

    let cancelled = false;
    api
      .phenomenon(phId)
      .then((res) => {
        if (cancelled) return;
        deepLinkResolvedRef.current = phId;
        if (res?.phenomenon) {
          openIssueTrend(res.phenomenon, { preserveUrl: true });
        } else {
          syncPhenomenonQueryParam(undefined);
          flash('未找到对应预警事件，已展示实时大盘');
        }
      })
      .catch(() => {
        if (cancelled) return;
        deepLinkResolvedRef.current = phId;
        syncPhenomenonQueryParam(undefined);
        flash('未找到对应预警事件，已展示实时大盘');
      });

    return () => {
      cancelled = true;
    };
  }, [data, rankedIssues, openIssueTrend, syncPhenomenonQueryParam, flash]);

  const openFamilyTrend = (row: FamilyHealthRow) => {
    trendOpenRef.current = true;
    syncPhenomenonQueryParam(undefined);
    const defaultMetric: KlineMetric =
      row.status === 'precursor' && row.ttft_slope_ratio >= 1.8 && row.failure_ratio_5m < 0.05
        ? 'latency'
        : 'failure';
    const initRange: KlineRange =
      row.status === 'precursor' || row.status === 'degraded' || row.status === 'outage' ? '6h' : '24h';
    setPendingUpdate(false);
    setTrendMetric(defaultMetric);
    setSliceState({ idx: null, kline: null, metric: defaultMetric, range: initRange });
    const subParts: string[] = [
      `近 5 分钟 ${row.eligible_5m.toLocaleString()} 次请求`,
      row.active_providers > 0 ? `通道 ${row.healthy_providers}/${row.active_providers}` : '通道待采集',
    ];
    if (row.p95_ttft_ms > 0) subParts.push(`P95 首字 ${formatLatencyMs(row.p95_ttft_ms)}`);
    if (row.exhausted_5m > 0) subParts.push(`20002 ×${row.exhausted_5m}`);
    if (row.cooldown_transitions_3m > 0) subParts.push(`3m 冷却 ×${row.cooldown_transitions_3m}`);
    setTrendTarget({
      kind: 'family',
      family: row.family,
      familyRow: row,
      model: '',
      provider: '',
      initialRange: initRange,
      title: `${formatFamilyDisplay(row.family)} · 模型家族趋势`,
      subtitle: subParts.join(' · '),
    });
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const openShockTrend = (shock: RecentShock) => {
    const initRange: KlineRange = shock.minutes_ago <= 45 ? '1h' : '6h';
    const matchedIssue =
      rankedIssues.find((p) => p.id === shock.id) ??
      (data?.resolved_feed ?? []).find((p) => p.id === shock.id);
    if (matchedIssue) {
      openIssueTrend(matchedIssue, { initialRange: initRange, recentShock: shock });
      return;
    }

    trendOpenRef.current = true;
    syncPhenomenonQueryParam(undefined);
    const defaultMetric: KlineMetric =
      shock.peak_failure_ratio > 0 ? 'failure' : shock.p95_ttft_ms > 0 ? 'latency' : 'failure';
    setPendingUpdate(false);
    setTrendMetric(defaultMetric);
    setSliceState({ idx: null, kline: null, metric: defaultMetric, range: initRange });

    const fallbackSub = `${formatMinutesAgo(shock.minutes_ago, shock.resolved_at)} 曾发生 ${formatShockDuration(shock.duration_seconds)} 波动 · ${shock.cause_label || causeLabel(shock.cause)}`;
    const subtitle = sanitizeText(shock.headline) || fallbackSub;

    if (shock.entity_kind === 'family' || (shock.family && !shock.model_ref)) {
      const fam = shock.family || shock.entity_ref || shock.entity_display;
      const matchedFam = data?.family_health?.find((f) => f.family.toLowerCase() === fam.toLowerCase());
      setTrendTarget({
        kind: 'family',
        family: fam,
        familyRow: matchedFam,
        recentShock: shock,
        model: '',
        provider: '',
        initialRange: initRange,
        title: `${formatFamilyDisplay(shock.entity_display || fam)} · 震荡复盘`,
        subtitle,
      });
    } else if (shock.model_ref) {
      setTrendTarget({
        kind: 'model',
        model: shock.model_ref,
        provider: shock.provider_ref ?? '',
        recentShock: shock,
        initialRange: initRange,
        title: `${sanitizeText(shock.entity_display) || shock.model_ref} · 震荡复盘`,
        subtitle,
      });
    } else if (shock.provider_ref) {
      setTrendTarget({
        kind: 'provider',
        model: '',
        provider: shock.provider_ref,
        providerName: sanitizeText(shock.entity_display) || shock.provider_ref,
        recentShock: shock,
        initialRange: initRange,
        title: `${sanitizeText(shock.entity_display) || shock.provider_ref} · 震荡复盘`,
        subtitle,
      });
    } else {
      setTrendTarget({
        kind: 'platform',
        model: '',
        provider: '',
        recentShock: shock,
        initialRange: initRange,
        title: `${sanitizeText(shock.entity_display) || '全站通道'} · 震荡复盘`,
        subtitle,
      });
    }
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const openModelTrend = (row: ModelHealthRow, preferredMetric?: KlineMetric) => {
    trendOpenRef.current = true;
    syncPhenomenonQueryParam(undefined);
    const defaultMetric: KlineMetric =
      preferredMetric ??
      (row.success_ratio < 0.96
        ? 'failure'
        : (row.has_cache_data ?? row.cache_hit_ratio > 0) && row.cache_hit_ratio < 0.55
          ? 'cache'
          : 'latency');
    setPendingUpdate(false);
    setTrendMetric(defaultMetric);
    setSliceState({ idx: null, kline: null, metric: defaultMetric, range: '24h' });
    setTrendTarget({
      kind: 'model',
      model: row.model_ref,
      provider: '',
      title: `${row.model_ref} · 全渠道趋势`,
      subtitle: `近 5 分钟 ${row.eligible.toLocaleString()} 次请求（${(row.rpm ?? row.eligible / 5).toFixed(1)} rpm）· 成功率 ${formatPct(row.success_ratio, 1)} · 可切换失败率 / 时延 / 缓存 / RPM`,
    });
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const openModelByRef = (modelRef: string, preferredMetric: KlineMetric = 'failure') => {
    trendOpenRef.current = true;
    syncPhenomenonQueryParam(undefined);
    const matched = data?.business_health?.model_health_grid?.find((m) => m.model_ref === modelRef);
    if (matched) {
      openModelTrend(matched, preferredMetric);
      return;
    }
    setPendingUpdate(false);
    setTrendMetric(preferredMetric);
    setSliceState({ idx: null, kline: null, metric: preferredMetric, range: '24h' });
    setTrendTarget({
      kind: 'model',
      model: modelRef,
      provider: '',
      title: `${modelRef} · 全渠道趋势`,
      subtitle: '聚合该模型全部上游通道的历史趋势与异常请求样本，可切换失败率 / 时延 / 缓存 / RPM',
    });
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const openProviderTrend = (row: ProviderHealthRow) => {
    trendOpenRef.current = true;
    syncPhenomenonQueryParam(undefined);
    const defaultMetric: KlineMetric =
      row.success_ratio < 0.97 || row.active_issue_count > 0 ? 'failure' : 'latency';
    setPendingUpdate(false);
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

  const openProviderByRef = (providerRef: string, providerName: string, defaultMetric: KlineMetric = 'cache') => {
    trendOpenRef.current = true;
    syncPhenomenonQueryParam(undefined);
    const matched = data?.business_health?.provider_health_grid?.find((p) => p.provider_ref === providerRef);
    setPendingUpdate(false);
    setTrendMetric(defaultMetric);
    setSliceState({ idx: null, kline: null, metric: defaultMetric, range: '24h' });
    const resolvedName = matched?.provider_name || providerName || providerRef;
    const keySt = matched ? keyStateInfo(matched.active_key_state) : null;
    setTrendTarget({
      kind: 'provider',
      model: '',
      provider: providerRef,
      providerName: resolvedName,
      title: `${resolvedName} · 上游渠道趋势`,
      subtitle: matched
        ? `近 5 分钟 ${matched.eligible.toLocaleString()} 次请求 · 成功率 ${formatPct(matched.success_ratio, 1)}${matched.rescued > 0 ? ` · 容灾兜底 ${matched.rescued} 次` : ''}${keySt ? ` · 密钥${keySt.label}` : ''}`
        : '聚合该上游渠道全部模型的历史趋势与异常请求样本，可切换失败率 / 时延 / 缓存命中率',
    });
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const openPlatformTrend = (metric: KlineMetric = 'failure') => {
    trendOpenRef.current = true;
    syncPhenomenonQueryParam(undefined);
    setPendingUpdate(false);
    setTrendMetric(metric);
    setSliceState({ idx: null, kline: null, metric, range: '24h' });
    const titleMap: Record<KlineMetric, string> = {
      failure: '全站请求失败率趋势',
      latency: '全站 P95 时延趋势',
      cache: '全站 Prompt 缓存命中率趋势',
      rpm: '全站实时请求速率 (RPM) 趋势',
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
    const wasOpen = trendOpenRef.current;
    trendOpenRef.current = false;
    syncPhenomenonQueryParam(undefined);
    setTrendTarget(null);
    setPendingUpdate(false);
    setSliceState({ idx: null, kline: null, metric: 'failure', range: '24h' });
    if (wasOpen) {
      void loadOverview(false);
    }
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const updatedClock = formatClock(data?.last_poll_ok_at || data?.generated_at);
  const isStale = Boolean(data?.data_stale);
  const activeLedgerTax: OpportunityTaxType | null =
    surfaceTab === 'opportunities' && oppSubFilter !== 'all' ? oppSubFilter : null;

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

          {liveTrendTarget ? (
            <span
              className="freshness-pill paused"
              title="查看趋势图期间已暂停自动刷新，避免重置悬停与图表抖动；点击右侧刷新按钮可手动更新"
            >
              <Pause size={11} />
              <span>已暂停自动刷新 · 查看趋势中</span>
              {pendingUpdate && (
                <button
                  type="button"
                  className="freshness-update-btn"
                  onClick={() => void loadOverview(true)}
                  title="检测到新数据，点击手动刷新"
                >
                  有更新
                </button>
              )}
            </span>
          ) : isStale ? (
            <span className="freshness-pill stale" title={data?.last_error || '数据采集存在延迟'}>
              <AlertTriangle size={12} /> 数据延迟 · {updatedClock}
            </span>
          ) : (
            <span className="freshness-pill live">
              <span className={`pulse-dot ${sseLive ? 'on' : ''}`} />
              实时 · 更新于 <span className="mono">{updatedClock}</span>
            </span>
          )}

          {data?.early_warning?.telegram_enabled && (
            <span
              className="topbar-tg-pill"
              title={`Telegram 主动预警已开启${
                data.early_warning.last_push_at
                  ? ` · 最近推送 ${formatClock(data.early_warning.last_push_at)}`
                  : ''
              }`}
            >
              <Bell size={11} />
              <span>TG 预警</span>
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

            {/* 近 30 分钟突发震荡记忆条 (invisible when calm) */}
            <RecentShockBanner
              shocks={data.recent_shocks ?? []}
              dismissedKeys={dismissedShockKeys}
              onDismiss={handleDismissShock}
              onOpenShockTrend={openShockTrend}
              onNotify={flash}
            />

            {/* 模型家族实时弹性条 */}
            <FamilyHealthStrip
              families={data.family_health ?? []}
              earlyWarning={data.early_warning}
              onSelectFamily={openFamilyTrend}
            />

            {/* Compact 3-Card Recoverable Ledger Strip (Wait Tax / Cache Gap / Hedge Sunk Cost) */}
            <RecoverableLedgerBar
              data={oppData}
              window={oppWindow}
              loading={oppLoading}
              error={oppError}
              activeTaxFilter={activeLedgerTax}
              onWindowChange={setOppWindow}
              onSelectTax={handleSelectLedgerTax}
              onRetry={() => setOppReloadNonce((n) => n + 1)}
            />

            {/* Balanced 2-Column Executive Workspace */}
            <div className="exec-workspace">
              <div className="exec-left-col">
                <HotIssueSurface
                  activeIssues={rankedIssues}
                  resolvedIssues={data.resolved_feed ?? []}
                  opportunities={oppItems}
                  cacheMatrix={cacheMatrix}
                  clientProtocols={clientProtocols}
                  failoverPairs={failoverPairs}
                  providerCrossModel={providerCrossModel}
                  stageTimings={stageTimings}
                  opportunitiesSupported={oppSupported}
                  opportunityWindow={oppWindow}
                  activeTab={surfaceTab}
                  oppSubFilter={oppSubFilter}
                  oppView={oppView}
                  tuningData={tuningData}
                  tuningWindow={tuningWindow}
                  tuningLoading={tuningLoading}
                  tuningError={tuningError}
                  onTabChange={setSurfaceTab}
                  onOppSubFilterChange={setOppSubFilter}
                  onOppViewChange={setOppView}
                  onTuningWindowChange={setTuningWindow}
                  onDeleteTuning={handleDeleteTuning}
                  onRetryTuning={() => setTuningReloadNonce((n) => n + 1)}
                  onSelectIssue={openIssueTrend}
                  onSelectOpportunity={openOpportunityTrend}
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

            {/* Streamlined 2-Column Companion Band: IDE Experience & VIP Customer Health */}
            <P0InsightsBand refreshTick={refreshTick} onNotify={flash} />
          </div>
        ) : data && liveTrendTarget ? (
          /* ===================== LEVEL 2: EVENT / OPPORTUNITY INVESTIGATION VIEW ===================== */
          <EventTrendView
            target={liveTrendTarget}
            activeIssues={rankedIssues}
            opportunities={oppItems}
            modelGrid={data.business_health?.model_health_grid ?? []}
            providerGrid={data.business_health?.provider_health_grid ?? []}
            matrix={data.matrix ?? []}
            initialMetric={trendMetric}
            refreshTick={refreshTick}
            selectedSliceIdx={sliceState.idx}
            onBack={closeTrend}
            onSwitchIssue={openIssueTrend}
            onSwitchOpportunity={openOpportunityTrend}
            onTuningCreated={handleTuningCreated}
            onPivotProvider={openProviderByRef}
            onPivotModel={openModelTrend}
            onPivotModelByRef={openModelByRef}
            onSelectSlice={(idx, klineData, metric, range) =>
              setSliceState({ idx, kline: klineData, metric, range })
            }
            onNotify={flash}
          />
        ) : null}
      </main>

      {/* ===================== LEVEL 3: TIME-SLICE DIAGNOSTIC DRAWER ===================== */}
      <SliceDiagnosticDrawer
        open={Boolean(liveTrendTarget && liveTrendTarget.kind !== 'opportunity' && sliceState.idx !== null && sliceState.kline)}
        issue={liveTrendTarget?.issue ?? null}
        targetTitle={liveTrendTarget?.title ?? ''}
        targetFamily={liveTrendTarget?.family}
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
