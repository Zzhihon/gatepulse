import type {
  AuditLog,
  ExplanationResponse,
  OverviewResponse,
  PublicBanner,
  PublicSnapshot,
  StatusOverride,
  SubscriptionProfile,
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
      // ignore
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

  submitFeedback: (phenomenonId: string, verdict: string, note = '') =>
    apiFetch<{ ok: boolean }>(`/api/phenomena/${encodeURIComponent(phenomenonId)}/feedback`, {
      method: 'POST',
      body: JSON.stringify({ verdict, note }),
    }),

  explain: (phenomenonId: string) =>
    apiFetch<ExplanationResponse>(`/api/phenomena/${encodeURIComponent(phenomenonId)}/explain`, {
      method: 'POST',
    }),

  upsertProfile: (profile: Partial<SubscriptionProfile>) =>
    apiFetch<SubscriptionProfile>('/api/profiles', {
      method: 'POST',
      body: JSON.stringify(profile),
    }),

  deleteProfile: (poolId: string) =>
    apiFetch<{ ok: boolean }>(`/api/profiles/${encodeURIComponent(poolId)}`, { method: 'DELETE' }),

  upsertBanner: (banner: Partial<PublicBanner>) =>
    apiFetch<PublicBanner>('/api/public-admin/banners', {
      method: 'POST',
      body: JSON.stringify(banner),
    }),

  deleteBanner: (id: string) =>
    apiFetch<{ ok: boolean }>(`/api/public-admin/banners/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  createOverride: (ov: Partial<StatusOverride>) =>
    apiFetch<StatusOverride>('/api/public-admin/overrides', {
      method: 'POST',
      body: JSON.stringify(ov),
    }),

  deleteOverride: (id: string) =>
    apiFetch<{ ok: boolean }>(`/api/public-admin/overrides/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  listAudit: () => apiFetch<{ items: AuditLog[] }>('/api/audit'),

  fetchPublicStatus: async (lastEtag?: string): Promise<{ snapshot?: PublicSnapshot; etag?: string; notModified?: boolean }> => {
    const headers: Record<string, string> = {};
    if (lastEtag) headers['If-None-Match'] = lastEtag;
    const resp = await fetch('/api/public/status.json', { headers });
    if (resp.status === 304) {
      return { notModified: true, etag: lastEtag };
    }
    if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
    const etag = resp.headers.get('ETag') ?? undefined;
    const snapshot = (await resp.json()) as PublicSnapshot;
    return { snapshot, etag };
  },
};
