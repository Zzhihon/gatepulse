import type {
  ExplanationResponse,
  InsightsWindow,
  KlineMetric,
  KlineRange,
  KlineResponse,
  OverviewResponse,
  P0InsightsResponse,
  SessionsResponse,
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

  kline: (params: { model?: string; provider?: string; range: KlineRange; metric: KlineMetric }) => {
    const qs = new URLSearchParams();
    if (params.model) qs.set('model', params.model);
    if (params.provider) qs.set('provider', params.provider);
    qs.set('range', params.range);
    qs.set('metric', params.metric);
    return apiFetch<KlineResponse>(`/api/kline?${qs.toString()}`);
  },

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
  }) => {
    const qs = new URLSearchParams();
    if (params.model) qs.set('model', params.model);
    if (params.provider) qs.set('provider', params.provider);
    if (params.from) qs.set('from', params.from);
    if (params.to) qs.set('to', params.to);
    if (params.limit) qs.set('limit', String(params.limit));
    return apiFetch<SessionsResponse>(`/api/sessions?${qs.toString()}`);
  },

  insights: (window: InsightsWindow = '1h') => {
    const qs = new URLSearchParams({ window });
    return apiFetch<P0InsightsResponse>(`/api/insights?${qs.toString()}`);
  },
};
