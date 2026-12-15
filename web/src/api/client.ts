import type {
  CreateTuningPayload,
  ExplanationResponse,
  InsightsWindow,
  KlineMetric,
  KlineRange,
  KlineResponse,
  OpportunitiesResponse,
  OpportunityKind,
  OpportunityTrendRange,
  OpportunityTrendResponse,
  OpportunityWindow,
  OverviewResponse,
  P0InsightsResponse,
  PhenomenonDetailResponse,
  RequestWaterfallResponse,
  SessionMode,
  SessionSort,
  SessionsResponse,
  TuningCheckpointView,
  TuningListResponse,
  TuningWindow,
} from '../types/api';

async function apiFetch<T>(url: string, init?: RequestInit): Promise<T> {
  const resp = await fetch(url, {
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', ...(init?.headers ?? {}) },
    ...init,
  });
  if (!resp.ok) {
    let msg = `HTTP ${resp.status}`;
    try {
      const err = (await resp.json()) as { error?: string };
      if (err.error) msg = err.error;
    } catch {
      // ignore parse failure
    }
    throw new Error(msg);
  }
  return (await resp.json()) as T;
}

export const api = {
  me: () =>
    apiFetch<{ authenticated: boolean; actor: string; auth_mode: string; gateway_type: string }>('/api/auth/me'),

  login: (username: string, password: string) =>
    apiFetch<{ ok: boolean; actor: string }>('/api/auth/login', {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    }),

  logout: () => apiFetch<{ ok: boolean }>('/api/auth/logout', { method: 'POST' }),

  overview: () => apiFetch<OverviewResponse>('/api/overview'),

  kline: (params: { model?: string; provider?: string; family?: string; range: KlineRange; metric: KlineMetric }) => {
    const qs = new URLSearchParams();
    if (params.model) qs.set('model', params.model);
    if (params.provider) qs.set('provider', params.provider);
    if (params.family) qs.set('family', params.family);
    qs.set('range', params.range);
    qs.set('metric', params.metric);
    return apiFetch<KlineResponse>(`/api/kline?${qs.toString()}`);
  },

  phenomenon: (phenomenonId: string) =>
    apiFetch<PhenomenonDetailResponse>(`/api/phenomena/${encodeURIComponent(phenomenonId)}`),

  explain: (phenomenonId: string) =>
    apiFetch<ExplanationResponse>(`/api/phenomena/${encodeURIComponent(phenomenonId)}/explain`, {
      method: 'POST',
    }),

  sessions: (params: {
    model?: string;
    provider?: string;
    from?: string;
    to?: string;
    limit?: number;
    mode?: SessionMode;
    kind?: 'all' | OpportunityKind;
    key?: string;
    sort?: SessionSort;
  }) => {
    const qs = new URLSearchParams();
    if (params.model) qs.set('model', params.model);
    if (params.provider) qs.set('provider', params.provider);
    if (params.from) qs.set('from', params.from);
    if (params.to) qs.set('to', params.to);
    if (params.limit) qs.set('limit', String(params.limit));
    if (params.mode) qs.set('mode', params.mode);
    if (params.kind) qs.set('kind', params.kind);
    if (params.key) qs.set('key', params.key);
    if (params.sort) qs.set('sort', params.sort);
    return apiFetch<SessionsResponse>(`/api/sessions?${qs.toString()}`);
  },

  insights: (window: InsightsWindow = '1h') => {
    const qs = new URLSearchParams({ window });
    return apiFetch<P0InsightsResponse>(`/api/insights?${qs.toString()}`);
  },

  opportunities: (params?: { window?: OpportunityWindow; kind?: 'all' | OpportunityKind }) => {
    const qs = new URLSearchParams();
    if (params?.window) qs.set('window', params.window);
    if (params?.kind && params.kind !== 'all') qs.set('kind', params.kind);
    const suffix = qs.toString();
    return apiFetch<OpportunitiesResponse>(suffix ? `/api/opportunities?${suffix}` : '/api/opportunities');
  },

  opportunityTrend: (params: {
    kind: string;
    model?: string;
    provider?: string;
    key?: string;
    trigger?: string;
    range?: OpportunityTrendRange;
  }) => {
    const qs = new URLSearchParams();
    if (params.kind) qs.set('kind', params.kind);
    if (params.model) qs.set('model', params.model);
    if (params.provider) qs.set('provider', params.provider);
    if (params.key) qs.set('key', params.key);
    if (params.trigger) qs.set('trigger', params.trigger);
    if (params.range) qs.set('range', params.range);
    return apiFetch<OpportunityTrendResponse>(`/api/opportunities/trend?${qs.toString()}`);
  },

  requestAttempts: (requestId: string, startedAt?: string) => {
    const qs = new URLSearchParams();
    if (startedAt) qs.set('started_at', startedAt);
    const suffix = qs.toString();
    return apiFetch<RequestWaterfallResponse>(
      `/api/requests/${encodeURIComponent(requestId)}/attempts${suffix ? `?${suffix}` : ''}`,
    );
  },

  listTuning: (window: TuningWindow = '24h') => {
    const qs = new URLSearchParams({ window });
    return apiFetch<TuningListResponse>(`/api/tuning?${qs.toString()}`);
  },

  createTuning: (payload: CreateTuningPayload) =>
    apiFetch<TuningCheckpointView>('/api/tuning', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  deleteTuning: (id: string) =>
    apiFetch<{ ok: boolean }>(`/api/tuning/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
};
