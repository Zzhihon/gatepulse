import type {
  KlineCandle,
  KlineMetric,
  KlineRange,
  OpportunityItem,
  OpportunityTaxType,
  Phenomenon,
  TuningScopeKind,
  TuningVerdict,
} from '../types/api';

const UUID_RE = /\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b/gi;
const LEGACY_PREFIX_RE = /^(?:\[(?:穿透\s*\d+\s*人|容灾救回[^\]]*|已救回[^\]]*|已容灾[^\]]*|单用户[^\]]*|供给[^\]]*|家族[^\]]*|早鸟[^\]]*|延迟先兆[^\]]*|先兆[^\]]*|候选耗尽[^\]]*)\]\s*)+/;
const ZERO_SHARE_ONE_USER_RE = /[（(]\s*仅\s*1\s*人\s*[，,]\s*占比\s*0+(?:\.0+)?%\s*[）)]/g;
const ZERO_USER_CLAUSE_RE = /[（(]\s*仅\s*0\s*人(?:[^）)]*)[）)]/g;
const ZERO_SHARE_TRAIL_RE = /[，,]\s*(?:单用户)?占比\s*0+(?:\.0+)?%/g;
const LEADING_SEP_RE = /^[\s·•\-—:|：，,、]+/;

function escapeRegExp(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function stripEntityPrefix(raw: string | undefined, p: Phenomenon, prov: string, title: string): string {
  let text = sanitizeText(raw, prov);
  if (!text) return '';

  const entityCandidates = Array.from(
    new Set(
      [
        title,
        sanitizeText(p.entity_display, prov),
        p.entity_display ?? '',
        p.family ? `${p.family} 全系` : '',
        p.family ?? '',
        p.entity_kind === 'family' && p.entity_ref ? `${p.entity_ref} 全系` : '',
        p.entity_kind === 'family' ? (p.entity_ref ?? '') : '',
        p.model_ref && p.provider_ref ? `${p.model_ref} @ ${p.provider_ref}` : '',
        p.model_ref && p.provider_name ? `${p.model_ref} @ ${p.provider_name}` : '',
        p.model_ref ?? '',
        prov,
      ]
        .map((s) => s.trim())
        .filter(Boolean),
    ),
  ).sort((a, b) => b.length - a.length);

  for (let pass = 0; pass < 3; pass++) {
    let changed = false;
    for (const cand of entityCandidates) {
      // Match explicit punctuation separator (including Chinese colon '：'), whitespace after full entity/model, or end of string
      const allowSpaceDelim = cand.includes('@') || cand === p.model_ref || cand === title;
      const delimPattern = allowSpaceDelim
        ? '(?:\\s*[·•\\-—:|：，,、]+\\s*|\\s+|$)'
        : '(?:\\s*[·•\\-—:|：，,、]+\\s*|$)';
      const re = new RegExp(`^${escapeRegExp(cand)}${delimPattern}`, 'i');
      if (re.test(text)) {
        text = text.replace(re, '').replace(LEADING_SEP_RE, '').trim();
        changed = true;
      }
    }
    if (!changed) break;
  }

  // Strip residual leading "model @ oldName/hash：" only when an explicit delimiter follows
  if (p.model_ref) {
    const atPrefixRe = new RegExp(
      `^${escapeRegExp(p.model_ref)}\\s*@\\s*[^·•\\-—:|：]+?\\s*[·•\\-—:|：]\\s*`,
      'i',
    );
    text = text.replace(atPrefixRe, '').replace(LEADING_SEP_RE, '').trim();
  } else if (title.includes('@')) {
    text = text
      .replace(/^[^\s·•：:]+\s*@\s*[^·•\-—:|：]+?\s*[·•\-—:|：]\s*/, '')
      .replace(LEADING_SEP_RE, '')
      .trim();
  }

  return text.replace(LEGACY_PREFIX_RE, '').replace(LEADING_SEP_RE, '').trim();
}

export function isRawUUID(val?: string): boolean {
  if (!val) return false;
  return /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(val.trim());
}

export function sanitizeText(raw?: string, providerName?: string): string {
  if (!raw) return '';
  let out = raw.replace(LEGACY_PREFIX_RE, '').trim();
  if (providerName && !isRawUUID(providerName)) {
    out = out.replace(UUID_RE, providerName);
  } else {
    out = out.replace(UUID_RE, (m) => `渠道(${m.slice(0, 6)})`);
  }
  out = out
    .replace(ZERO_SHARE_ONE_USER_RE, ' · 单用户偶发')
    .replace(ZERO_USER_CLAUSE_RE, '')
    .replace(ZERO_SHARE_TRAIL_RE, '')
    .replace(/(^|[^\w.])(-?\d{1,3}(?:,\d{3})*\.\d{3,}|-?\d+\.\d{3,})/g, (_m, prefix: string, numStr: string) => {
      const hasCommas = numStr.includes(',');
      const parsed = Number(numStr.replace(/,/g, ''));
      if (!Number.isFinite(parsed)) return `${prefix}${numStr}`;
      const formatted = hasCommas
        ? parsed.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
        : parsed.toFixed(2);
      return `${prefix}${formatted}`;
    })
    .replace(/\s*·\s*·\s*/g, ' · ')
    .replace(/\s{2,}/g, ' ')
    .trim();
  return out;
}

export function formatPct(ratio: number, digits = 1): string {
  if (!Number.isFinite(ratio)) return '0.0%';
  return `${(ratio * 100).toFixed(digits)}%`;
}

export function formatSignedPP(deltaRatio: number, digits = 1): string {
  if (!Number.isFinite(deltaRatio)) return '0.0pp';
  const pp = deltaRatio * 100;
  const sign = pp > 0 ? '+' : '';
  return `${sign}${pp.toFixed(digits)}pp`;
}

export function formatLatencyMs(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '—';
  if (ms >= 1000) return `${(ms / 1000).toFixed(2)}s`;
  return `${Math.round(ms)}ms`;
}

export function formatDurationSec(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 60) return '刚刚出现';
  const mins = Math.floor(seconds / 60);
  if (mins < 60) return `持续 ${mins} 分钟`;
  const hrs = Math.floor(mins / 60);
  const remMin = mins % 60;
  if (hrs < 24) return remMin > 0 ? `持续 ${hrs} 小时 ${remMin} 分` : `持续 ${hrs} 小时`;
  const days = Math.floor(hrs / 24);
  const remHr = hrs % 24;
  return remHr > 0 ? `持续 ${days} 天 ${remHr} 小时` : `持续 ${days} 天`;
}

export function formatClock(iso?: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '—';
  return d.toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit' });
}

export function formatShortTime(iso?: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '—';
  return d.toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit' });
}

export function formatBucketLabel(iso: string, range: KlineRange): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '—';
  const pad = (n: number) => String(n).padStart(2, '0');
  if (range === '30d') {
    return `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
  }
  if (range === '7d' || range === '14d') {
    return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:00`;
  }
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export function formatBucketWindow(iso: string, intervalSec: number, range: KlineRange): string {
  const start = new Date(iso);
  if (Number.isNaN(start.getTime())) return '—';
  const end = new Date(start.getTime() + Math.max(60, intervalSec || 300) * 1000);
  const pad = (n: number) => String(n).padStart(2, '0');
  const fmtMD = (d: Date) => `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
  const fmtHM = (d: Date) => `${pad(d.getHours())}:${pad(d.getMinutes())}`;
  if (range === '30d') {
    return `${fmtMD(start)} 全天`;
  }
  if (range === '7d' || range === '14d') {
    if (fmtMD(start) !== fmtMD(end)) {
      return `${fmtMD(start)} ${fmtHM(start)} – ${fmtMD(end)} ${fmtHM(end)}`;
    }
    return `${fmtMD(start)} ${fmtHM(start)} – ${fmtHM(end)}`;
  }
  return `${fmtHM(start)} – ${fmtHM(end)}`;
}

export function formatRPMValue(val?: number): string {
  if (typeof val !== 'number' || !Number.isFinite(val) || val <= 0) return '0';
  if (val >= 1000) return `${(val / 1000).toFixed(1)}K`;
  if (val >= 100) return `${Math.round(val)}`;
  return val.toFixed(1);
}

export function formatRPM(val?: number): string {
  return `${formatRPMValue(val)} rpm`;
}

export function formatMetricValue(val: number, metric: KlineMetric): string {
  if (!Number.isFinite(val)) return '—';
  if (metric === 'latency') return formatLatencyMs(val);
  if (metric === 'rpm') return formatRPM(val);
  return formatPct(val, 1);
}

export function formatCredits(raw?: string): string {
  if (!raw || raw.trim() === '') return '0.00';
  const n = Number(raw);
  if (!Number.isFinite(n)) return raw;
  return n >= 100 ? n.toFixed(1) : n.toFixed(2);
}

export function formatBalanceDisplay(raw?: string): string {
  if (!raw) return '';
  const trimmed = raw.trim();
  if (!trimmed) return '';
  // Round decimal balance numbers (e.g. "388.15526329 USD" -> "388.16 USD", "$1,240.5678" -> "$1,240.57")
  // while leaving clean integers, percentages ("92.5%"), latencies ("4.2s"), and model names ("gpt-6.3") intact.
  return trimmed.replace(
    /(^|[^\w.-])(-?\d{1,3}(?:,\d{3})*\.\d+|-?\d+\.\d+)(?!%|ms\b|s\b)/g,
    (_match, prefix: string, numStr: string) => {
      const hasCommas = numStr.includes(',');
      const parsed = Number(numStr.replace(/,/g, ''));
      if (!Number.isFinite(parsed)) return `${prefix}${numStr}`;
      const formatted = hasCommas
        ? parsed.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
        : parsed.toFixed(2);
      return `${prefix}${formatted}`;
    },
  );
}

export function parseCredits(raw?: string): number {
  if (!raw) return 0;
  const n = Number(raw);
  return Number.isFinite(n) ? n : 0;
}

export function resolveInsightCredits(credits?: string, units?: string): string {
  if (credits && credits.trim() !== '') {
    return formatCredits(credits);
  }
  if (units && units.trim() !== '') {
    const u = Number(units);
    if (Number.isFinite(u)) {
      const cr = u / 1e10;
      return cr >= 100 ? cr.toFixed(1) : cr.toFixed(2);
    }
  }
  return '0.00';
}

export function formatTokensCompact(tokens: number): string {
  if (!Number.isFinite(tokens) || tokens <= 0) return '0';
  if (tokens >= 1e9) return `${(tokens / 1e9).toFixed(2)}B`;
  if (tokens >= 1e6) return `${(tokens / 1e6).toFixed(tokens >= 1e8 ? 1 : 2)}M`;
  if (tokens >= 1e3) return `${(tokens / 1e3).toFixed(tokens >= 1e5 ? 0 : 1)}K`;
  return Math.round(tokens).toLocaleString();
}

export function formatWaitDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '0s';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`;
  if (ms < 3_600_000) return `${(ms / 60_000).toFixed(1)} 分`;
  return `${(ms / 3_600_000).toFixed(2)} 小时`;
}

export function formatWaitAxis(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '0s';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(ms >= 10_000 ? 0 : 1)}s`;
  if (ms < 3_600_000) return `${(ms / 60_000).toFixed(ms >= 600_000 ? 0 : 1)}m`;
  return `${(ms / 3_600_000).toFixed(1)}h`;
}

export function formatTokensShort(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '0';
  if (n >= 1e9) return `${(n / 1e9).toFixed(2)}B`;
  if (n >= 1e6) return `${(n / 1e6).toFixed(1)}M`;
  if (n >= 1e4) return `${Math.round(n / 1e3).toLocaleString()}K`;
  if (n >= 1e3) return `${(n / 1e3).toFixed(1)}K`;
  return Math.round(n).toLocaleString();
}

export function formatUSD(v: number): string {
  if (!Number.isFinite(v) || v <= 0) return '$0.00';
  if (v < 0.0001) return '<$0.0001';
  if (v < 0.1) return `$${v.toFixed(4)}`;
  if (v >= 1000) {
    return `$${v.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
  }
  return `$${v.toFixed(2)}`;
}

export function opportunityTaxInfo(taxType: OpportunityTaxType): {
  label: string;
  tone: 'amber' | 'jade' | 'cobalt';
  badgeCls: 'warn' | 'ok' | 'cobalt';
} {
  switch (taxType) {
    case 'cache':
      return { label: '缓存税', tone: 'jade', badgeCls: 'ok' };
    case 'cost':
      return { label: '成本税', tone: 'cobalt', badgeCls: 'cobalt' };
    case 'wait':
    default:
      return { label: '等待税', tone: 'amber', badgeCls: 'warn' };
  }
}

export function opportunitySeverityInfo(severity?: string): { label: string; cls: 'crit' | 'warn' | 'neutral' } {
  switch (severity) {
    case 'high':
      return { label: '高优先', cls: 'crit' };
    case 'medium':
      return { label: '中优先', cls: 'warn' };
    default:
      return { label: '观察', cls: 'neutral' };
  }
}

export function cleanProviderDisplay(name?: string, ref?: string): string {
  if (name && !isRawUUID(name) && name !== '_all') return name;
  if (ref && !isRawUUID(ref) && ref !== '_all' && ref !== 'unassigned') return ref;
  if (ref && isRawUUID(ref)) return `渠道(${ref.slice(0, 6)})`;
  return '全渠道';
}

export function formatOpportunityTitle(item: Pick<OpportunityItem, 'model_ref' | 'provider_ref' | 'provider_name' | 'key_ref' | 'key_name'>): string {
  const prov = cleanProviderDisplay(item.provider_name, item.provider_ref);
  const key =
    item.key_name && !isRawUUID(item.key_name) && item.key_name !== '_all'
      ? item.key_name
      : item.key_ref && !isRawUUID(item.key_ref) && item.key_ref !== '_all'
        ? item.key_ref
        : '';
  const model = item.model_ref && item.model_ref !== '_all' ? item.model_ref : '';
  const base = model && prov ? `${model} @ ${prov}` : model || prov;
  if (key && key !== prov) {
    return `${base} · ${key}`;
  }
  return base;
}

export function formatOpportunityTrigger(item: OpportunityItem): { label: string; cls: 'crit' | 'warn' | 'cobalt' | 'neutral' } {
  if (item.kind === 'cache_truth') {
    if (item.cache_gap_pp > 0.5) {
      return {
        label: `假低缓 -${item.cache_gap_pp.toFixed(1)}pp`,
        cls: item.cache_gap_pp >= 18 ? 'crit' : 'warn',
      };
    }
    return {
      label: item.trigger_label || '缓存撕裂',
      cls: 'warn',
    };
  }
  if (item.kind === 'rejected_pingpong') {
    if (item.trigger_code.includes('404')) {
      return { label: '404 映射', cls: 'crit' };
    }
    return { label: '400 乒乓', cls: 'warn' };
  }
  if (item.kind === 'timeout_switch') {
    const sec = item.avg_wait_ms > 0 ? Math.round(item.avg_wait_ms / 1000) : 0;
    return { label: sec >= 10 ? `TIMEOUT ${sec}s` : (item.trigger_label || '慢超时切流'), cls: 'crit' };
  }
  if (item.kind === 'hedge_sunk_cost') {
    return {
      label: item.trigger_code === 'PRIMARY_HEDGE_LOST' ? '主路对冲落败' : '对冲落败',
      cls: 'cobalt',
    };
  }
  if (item.kind === 'midstream_retry') {
    return {
      label: item.trigger_code === 'midstream_backup_failed' ? '流中重试失败' : '流中重试',
      cls: item.trigger_code === 'midstream_backup_failed' ? 'crit' : 'warn',
    };
  }
  return {
    label: item.trigger_label || item.trigger_code || '串行重试',
    cls: 'warn',
  };
}

export function formatOpportunityBillCompact(item: OpportunityItem): { primary: string; sub: string; primaryCls: string } {
  if (item.kind === 'cache_truth') {
    const hasGuarantee =
      (item.guarantee_applied_requests ?? 0) > 0 || (item.platform_subsidy_usd ?? 0) > 0;
    const hasUserBilled = hasGuarantee && (item.user_billed_cache_ratio ?? 0) > 0;
    const primaryCls =
      item.margin_inverted || item.cache_gap_pp >= 18 || item.cache_hit_ratio < 0.55
        ? 'text-crit'
        : 'text-warn';
    const hasBest = item.model_best_cache_ratio > 0;
    const primary = hasUserBilled
      ? `实测 ${formatPct(item.cache_hit_ratio, 1)} · 保底 ${formatPct(item.user_billed_cache_ratio ?? 0, 1)}`
      : hasBest
        ? `实测 ${formatPct(item.cache_hit_ratio, 1)} vs ${formatPct(item.model_best_cache_ratio, 1)}`
        : `实测缓存 ${formatPct(item.cache_hit_ratio, 1)}`;
    const subParts: string[] = [];
    if ((item.platform_subsidy_usd ?? 0) > 0) {
      subParts.push(`补贴 ${formatUSD(item.platform_subsidy_usd ?? 0)}`);
    } else if (item.cache_gap_tokens > 0) {
      subParts.push(`缺口 ${formatTokensShort(item.cache_gap_tokens)}`);
    }
    if (hasBest && (item.model_best_sample_count ?? 0) > 0) {
      subParts.push(
        `最优 ${formatPct(item.model_best_cache_ratio, 1)} · ${(item.model_best_sample_count ?? 0).toLocaleString()} 次`,
      );
    } else if ((item.platform_subsidy_usd ?? 0) > 0 && item.cache_gap_tokens > 0) {
      subParts.push(`缺口 ${formatTokensShort(item.cache_gap_tokens)}`);
    } else if (item.severe_tear_requests > 0) {
      subParts.push(`撕裂 ${item.severe_tear_requests} 次`);
    } else if (item.failover_requests > 0) {
      subParts.push(`切流 ${item.failover_requests} 次`);
    }
    return { primary, sub: subParts.join(' · ') || `${item.requests.toLocaleString()} 次样本`, primaryCls };
  }
  if (item.kind === 'hedge_sunk_cost') {
    const primaryCls = item.sunk_cost_usd >= 20 ? 'text-crit' : 'text-cobalt';
    const primary = `落败 ${formatUSD(item.sunk_cost_usd)} · ${item.attempts.toLocaleString()} 次`;
    const sub =
      item.platform_cost_usd > 0
        ? `平台实付 ${formatUSD(item.platform_cost_usd)} · 均耗 ${formatLatencyMs(item.avg_wait_ms)}`
        : `关联 ${item.requests.toLocaleString()} 次请求`;
    return { primary, sub, primaryCls };
  }
  if (item.kind === 'midstream_retry') {
    const primaryCls =
      item.trigger_code === 'midstream_backup_failed' || item.severity === 'high'
        ? 'text-crit'
        : 'text-warn';
    const primary =
      item.wasted_wait_ms > 0
        ? `重试空等 ${formatWaitDuration(item.wasted_wait_ms)} · ${item.attempts.toLocaleString()} 次`
        : `流中重试 ${item.attempts.toLocaleString()} 次`;
    const subParts: string[] = [];
    if (item.avg_wait_ms > 0) subParts.push(`均 ${formatWaitDuration(item.avg_wait_ms)}`);
    if (item.max_wait_ms > 0) subParts.push(`峰 ${formatWaitDuration(item.max_wait_ms)}`);
    subParts.push(`${item.requests.toLocaleString()} 次请求`);
    return { primary, sub: subParts.join(' · '), primaryCls };
  }
  // wait kinds: timeout_switch, rejected_pingpong, serial_retry_wait
  const primaryCls = item.wasted_wait_ms >= 1_800_000 || item.severity === 'high' ? 'text-crit' : 'text-warn';
  const primary = `白等 ${formatWaitDuration(item.wasted_wait_ms)} · ${item.requests.toLocaleString()} 次`;
  const subParts: string[] = [];
  if (item.avg_wait_ms > 0) subParts.push(`均 ${formatWaitDuration(item.avg_wait_ms)}`);
  if (item.max_wait_ms > 0) subParts.push(`峰 ${formatWaitDuration(item.max_wait_ms)}`);
  if (item.sunk_cost_usd > 0.01) subParts.push(`沉没 ${formatUSD(item.sunk_cost_usd)}`);
  return { primary, sub: subParts.join(' · '), primaryCls };
}

export function formatOpportunityKindLabel(kind?: string): string {
  switch (kind) {
    case 'cache_truth':
      return '假低缓 / 缓存撕裂';
    case 'timeout_switch':
      return '慢超时切流';
    case 'rejected_pingpong':
      return '400/404 乒乓重试';
    case 'serial_retry_wait':
      return '串行重试空等';
    case 'hedge_sunk_cost':
      return '对冲沉没成本';
    case 'midstream_retry':
      return '流中重试';
    default:
      return kind || '效能损耗';
  }
}

export function tuningVerdictInfo(verdict?: TuningVerdict | string): {
  label: string;
  cls: 'ok' | 'crit' | 'neutral' | 'cobalt';
} {
  switch (verdict) {
    case 'improved':
      return { label: '已见效', cls: 'ok' };
    case 'regressed':
      return { label: '效果回退', cls: 'crit' };
    case 'neutral':
      return { label: '持平', cls: 'neutral' };
    case 'collecting':
    default:
      return { label: '采集中', cls: 'cobalt' };
  }
}

export function tuningScopeLabel(scope?: TuningScopeKind | string): string {
  switch (scope) {
    case 'key_model':
      return '模型×密钥';
    case 'provider_model':
      return '模型×渠道';
    case 'provider':
      return '渠道级';
    case 'model':
      return '模型级';
    case 'global':
      return '全局策略';
    default:
      return scope || '定向调优';
  }
}

export function formatSignedPct(val: number, digits = 1): string {
  if (!Number.isFinite(val)) return '0.0%';
  const sign = val > 0 ? '+' : '';
  return `${sign}${val.toFixed(digits)}%`;
}

export function formatSignedPPValue(pp: number, digits = 1): string {
  if (!Number.isFinite(pp)) return '0.0pp';
  const sign = pp > 0 ? '+' : '';
  return `${sign}${pp.toFixed(digits)}pp`;
}

export function formatDateTimeShort(iso?: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '—';
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export function abbreviateId(id?: string, head = 10, tail = 4): string {
  if (!id) return '';
  const s = id.trim();
  if (s.length <= head + tail + 2) return s;
  return `${s.slice(0, head)}…${s.slice(-tail)}`;
}

export function formatClockDate(iso?: string): { time: string; date: string } {
  if (!iso) return { time: '—', date: '' };
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return { time: '—', date: '' };
  const pad = (n: number) => String(n).padStart(2, '0');
  return {
    time: `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`,
    date: `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`,
  };
}

export function sessionFaultInfo(sample: {
  status?: string;
  http_status?: number;
  error_category?: string;
  ttft_ms?: number;
}): { label: string; cls: 'crit' | 'warn' | 'cobalt' | 'neutral' } {
  const status = (sample.status ?? '').toLowerCase();
  const cat = (sample.error_category ?? '').toLowerCase();
  const code = sample.http_status ?? 0;

  const catLabel = (() => {
    if (!cat) return '';
    if (cat.includes('rate_limit') || cat.includes('quota') || cat.includes('429')) return '上游限流';
    if (cat.includes('auth') || cat.includes('401') || cat.includes('403') || cat.includes('key')) return '鉴权失败';
    if (cat.includes('timeout') || cat.includes('timed_out')) return '请求超时';
    if (cat.includes('interrupt') || cat.includes('abort') || cat.includes('cancel') || cat.includes('eof')) return '中途中断';
    if (cat.includes('overload') || cat.includes('capacity') || cat.includes('529') || cat.includes('503')) return '上游过载';
    if (cat.includes('5xx') || cat.includes('upstream') || cat.includes('server') || cat.includes('bad_gateway')) return '上游报错';
    if (cat.includes('network') || cat.includes('connect') || cat.includes('tls') || cat.includes('egress')) return '链路异常';
    if (cat.includes('context') || cat.includes('token') || cat.includes('400')) return '参数/上下文';
    if (cat.includes('empty')) return '空输出';
    if (cat.includes('balance') || cat.includes('billing') || cat.includes('credit')) return '余额/计费';
    return sample.error_category ?? '';
  })();

  if (status === 'interrupted') {
    return { label: code >= 400 ? `${code} · 中途中断` : '中途中断', cls: 'warn' };
  }
  if (status === 'timed_out') {
    return { label: code >= 400 ? `${code} · 请求超时` : '请求超时', cls: 'crit' };
  }
  if (code === 401 || code === 403) {
    return { label: `${code} · ${catLabel || '鉴权失败'}`, cls: 'crit' };
  }
  if (code === 429) {
    return { label: `429 · ${catLabel || '上游限流'}`, cls: 'warn' };
  }
  if (code >= 500) {
    return { label: `${code} · ${catLabel || '上游错误'}`, cls: 'crit' };
  }
  if (code >= 400) {
    return { label: `${code} · ${catLabel || '请求异常'}`, cls: 'warn' };
  }
  if (catLabel) {
    return { label: catLabel, cls: 'warn' };
  }
  if ((sample.ttft_ms ?? 0) >= 15000) {
    return { label: '首字极慢', cls: 'warn' };
  }
  if (status && status !== 'ok' && status !== 'completed' && status !== 'succeeded') {
    return { label: status, cls: 'warn' };
  }
  return { label: '波动样本', cls: 'neutral' };
}

export function resolveIssueProviderName(p: Phenomenon): string {
  if (p.provider_name && !isRawUUID(p.provider_name)) return p.provider_name;
  if (p.provider_ref && !isRawUUID(p.provider_ref)) return p.provider_ref;
  if (p.entity_display && p.entity_display.includes('@')) {
    const parts = p.entity_display.split('@');
    const cand = parts[1]?.trim();
    if (cand && !isRawUUID(cand)) return cand;
  }
  return p.provider_ref ? `渠道(${p.provider_ref.slice(0, 6)})` : '平台全通道';
}

export function formatFamilyDisplay(name?: string): string {
  const raw = (name ?? '').trim();
  if (!raw) return '模型家族';
  if (raw.includes('全系') || raw.includes('家族')) return raw;
  return `${raw} 全系`;
}

export function formatMinutesAgo(minutesAgo?: number, iso?: string): string {
  let mins = typeof minutesAgo === 'number' && Number.isFinite(minutesAgo) ? minutesAgo : NaN;
  if (!Number.isFinite(mins) && iso) {
    const ts = new Date(iso).getTime();
    if (Number.isFinite(ts)) {
      mins = Math.max(0, (Date.now() - ts) / 60_000);
    }
  }
  if (!Number.isFinite(mins) || mins < 1) return '刚刚';
  const rounded = Math.round(mins);
  if (rounded < 60) return `${rounded} 分钟前`;
  const hrs = Math.floor(rounded / 60);
  const rem = rounded % 60;
  return rem > 0 ? `${hrs} 小时 ${rem} 分前` : `${hrs} 小时前`;
}

export function formatShockDuration(seconds?: number): string {
  if (!Number.isFinite(seconds) || (seconds ?? 0) < 60) return '不足 1 分钟';
  const mins = Math.max(1, Math.round((seconds ?? 0) / 60));
  if (mins < 60) return `${mins} 分钟`;
  const hrs = Math.floor(mins / 60);
  const rem = mins % 60;
  return rem > 0 ? `${hrs} 小时 ${rem} 分` : `${hrs} 小时`;
}

export function familyStatusInfo(status?: string): {
  label: string;
  cls: 'ok' | 'warn' | 'degraded' | 'crit';
  badgeCls: 'ok' | 'warn' | 'crit';
} {
  switch (status) {
    case 'outage':
      return { label: '家族中断', cls: 'crit', badgeCls: 'crit' };
    case 'degraded':
      return { label: '通道受损', cls: 'degraded', badgeCls: 'warn' };
    case 'precursor':
      return { label: '黄灯先兆', cls: 'warn', badgeCls: 'warn' };
    case 'healthy':
    default:
      return { label: '通道健康', cls: 'ok', badgeCls: 'ok' };
  }
}

export function issueSpecialBadges(
  issue: Pick<Phenomenon, 'is_precursor' | 'cause'>,
): Array<{ label: string; cls: 'warn' | 'crit' }> {
  const badges: Array<{ label: string; cls: 'warn' | 'crit' }> = [];
  if (issue.cause === 'gateway_pool_exhausted') {
    badges.push({ label: '候选耗尽 20002', cls: 'crit' });
  }
  if (issue.cause === 'family_supply_outage') {
    badges.push({ label: '家族级波动', cls: 'crit' });
  }
  if (issue.is_precursor || issue.cause === 'family_supply_precursor') {
    badges.push({ label: '黄灯先兆', cls: 'warn' });
  }
  return badges;
}

export function displayIssueTitle(p: Phenomenon): string {
  if (p.entity_kind === 'family') {
    const raw = (p.entity_display || p.family || p.entity_ref || '').trim();
    if (raw) {
      return formatFamilyDisplay(raw);
    }
  }
  const prov = resolveIssueProviderName(p);
  if (p.model_ref && p.provider_ref) {
    return `${p.model_ref} @ ${prov}`;
  }
  if (p.model_ref) return p.model_ref;
  if (p.provider_ref) return prov;
  const cleaned = sanitizeText(p.entity_display, prov);
  return cleaned || sanitizeText(p.headline, prov) || '未知异常';
}

export function displayIssueSubtitle(p: Phenomenon): string {
  const prov = resolveIssueProviderName(p);
  const title = displayIssueTitle(p);
  let cause = causeLabel(p.cause);
  if (p.cause === 'confirmed_quota_exhaustion' && p.quota_window_label) {
    const resetText = p.quota_resets_at ? `（${formatShortTime(p.quota_resets_at)} 重置）` : '';
    cause = `${p.quota_window_label} 周期额度已打满${resetText}`;
  }

  let text = stripEntityPrefix(p.headline, p, prov, title);

  if (!text) {
    text = stripEntityPrefix(p.summary, p, prov, title);
  }

  if (!text) {
    if (p.entity_kind === 'family') {
      return p.is_precursor || p.cause === 'family_supply_precursor'
        ? `${cause} · 多通道首字或配额压力抬头`
        : `${cause} · 家族级可用通道受影响`;
    }
    if (p.single_user_loop && p.affected_users <= 1) return `${cause} · 单用户偶发`;
    return cause;
  }

  // Ensure cause context is present without duplicating it
  if (text === cause || text.startsWith(cause) || text.includes(cause) || (p.quota_window_label && text.includes(`${p.quota_window_label} 周期额度`))) {
    return text;
  }
  return `${cause} · ${text}`;
}

export function prevalenceInfo(level?: string): { label: string; cls: 'crit' | 'warn' | 'cobalt' | 'ok' | 'neutral' } {
  switch (level) {
    case 'widespread':
      return { label: '普遍', cls: 'crit' };
    case 'frequent':
      return { label: '较常见', cls: 'warn' };
    case 'localized':
      return { label: '局部', cls: 'cobalt' };
    case 'rescued':
      return { label: '已容灾', cls: 'ok' };
    case 'isolated':
      return { label: '个别', cls: 'neutral' };
    default:
      return { label: '观察中', cls: 'neutral' };
  }
}

export function isRescuedIssue(issue: Pick<Phenomenon, 'impact_tier' | 'prevalence_level' | 'entity_kind' | 'has_exact_impact' | 'user_visible_affected_users' | 'affected_users' | 'failover_rescued' | 'rescued_ratio' | 'confirmed_fact' | 'eligible_requests' | 'failed_requests'>): boolean {
  if (issue.impact_tier === 'rescued' || issue.prevalence_level === 'rescued') return true;
  if (issue.entity_kind !== 'provider') return false;
  if (issue.has_exact_impact) {
    const visible = issue.user_visible_affected_users ?? issue.affected_users;
    return visible === 0 && Boolean(issue.failover_rescued || issue.rescued_ratio >= 0.99 || issue.failed_requests === 0 || (issue.confirmed_fact && issue.eligible_requests === 0));
  }
  return Boolean(
    (issue.failover_rescued && (issue.rescued_ratio >= 0.95 || issue.affected_users === 0)) ||
    (issue.confirmed_fact && issue.eligible_requests === 0 && issue.failed_requests === 0),
  );
}

export interface IssueUserImpactDisplay {
  primary: string;
  detail?: string;
  tooltip: string;
  isCrit: boolean;
  isRescuedZero: boolean;
  visibleUsers: number;
  touchedUsers: number;
  activeUsers: number;
}

export function formatIssueUserImpact(issue: Phenomenon): IssueUserImpactDisplay {
  const rescuedZero = isRescuedIssue(issue);
  const visible = issue.has_exact_impact
    ? (issue.user_visible_affected_users ?? issue.affected_users ?? 0)
    : rescuedZero
      ? 0
      : (issue.affected_users ?? 0);
  const touched = issue.attempt_affected_users ?? (rescuedZero ? (issue.affected_users ?? 0) : visible);
  const active = issue.active_users_5m ?? 0;

  if (rescuedZero) {
    const detail = touched > 0 ? `兜底 ${touched} 人` : '用户无感';
    const pct = issue.rescued_ratio > 0 ? `（容灾救回 ${formatPct(issue.rescued_ratio, 0)}）` : '';
    const tooltip = touched > 0
      ? `近 5 分钟用户侧 0 人报错；${touched} 位用户触发上游异常并已由容灾切流兜底${pct}`
      : `近 5 分钟用户侧 0 人报错，当前仅为渠道侧隐患${pct}`;
    return {
      primary: '0 人报错',
      detail,
      tooltip,
      isCrit: false,
      isRescuedZero: true,
      visibleUsers: 0,
      touchedUsers: touched,
      activeUsers: active,
    };
  }

  const primary = visible > 0 && active > 0 ? `${visible}/${active} 人` : `${visible} 人`;
  const detail = issue.entity_kind === 'provider' && touched > visible ? `触及 ${touched} 人` : undefined;
  let tooltip = `近 5 分钟真实报错用户 ${visible} 人`;
  if (active > 0) {
    tooltip += ` / 活跃用户 ${active} 人`;
  }
  if (detail) {
    tooltip += `（共 ${touched} 人触发该渠道失败，其中 ${touched - visible} 人被容灾救回）`;
  }
  return {
    primary,
    detail,
    tooltip,
    isCrit: visible >= 5,
    isRescuedZero: false,
    visibleUsers: visible,
    touchedUsers: touched,
    activeUsers: active,
  };
}

export function impactDomainLabel(domain?: string): string {
  switch (domain) {
    case 'cache':
      return '缓存成本';
    case 'latency':
      return '响应时延';
    case 'quota':
      return '配额限流';
    case 'cost':
      return '供给成本';
    case 'auth':
      return '鉴权异常';
    case 'experience':
    default:
      return '用户体验';
  }
}

export function causeLabel(cause?: string): string {
  switch (cause) {
    case 'confirmed_quota_exhaustion':
      return '订阅额度已打满';
    case 'confirmed_balance_paused':
      return '上游余额暂停';
    case 'confirmed_zero_balance':
      return '预付余额归零';
    case 'confirmed_local_supply_credit_limit':
      return '渠道信用额度触顶';
    case 'local_supply_capacity_limit':
    case 'confirmed_local_supply_capacity_limit':
      return '渠道并发容量触顶';
    case 'suspected_subscription_exhaustion':
      return '疑似订阅打满';
    case 'possible_quota_pressure':
      return '额度压力抬头';
    case 'gateway_pool_exhausted':
      return '候选耗尽 20002';
    case 'family_supply_precursor':
      return '家族供给先兆';
    case 'family_supply_outage':
      return '家族级波动';
    case 'model_supply_incident':
      return '模型级供给波动';
    case 'provider_outage':
      return '上游服务波动';
    case 'proxy_egress_failure':
      return '出口链路异常';
    case 'upstream_auth_failure':
      return '上游鉴权失效';
    case 'latency_or_stream_degradation':
      return '时延或断流恶化';
    case 'caller_quota_or_billing':
      return '调用方限额或余额不足';
    case 'single_user_loop':
      return '单用户高频重试';
    default:
      return '运行波动';
  }
}

export function keyStateInfo(raw?: string): { label: string; cls: 'ok' | 'warn' | 'crit' | 'neutral' } {
  if (!raw) return { label: '未知', cls: 'neutral' };
  const s = raw.trim().toLowerCase();
  if (s === 'unknown' || s === 'none' || s === '-') {
    return { label: '未知', cls: 'neutral' };
  }
  if (s === 'active' || s === 'healthy' || s === 'normal' || s === 'ok') {
    return { label: '正常服役', cls: 'ok' };
  }
  if (s === 'disabled') {
    return { label: '已停用', cls: 'neutral' };
  }
  if (s === 'no_active_key' || s.includes('no_active')) {
    return { label: '无可用密钥', cls: 'warn' };
  }
  if (s.includes('balance_paused') || s.includes('zero_balance') || s.includes('balance')) {
    return { label: '余额暂停', cls: 'crit' };
  }
  if (s.includes('suppressed') || s.includes('cooldown')) {
    return { label: '自动抑制', cls: 'crit' };
  }
  if (s.includes('auth') || s.includes('invalid') || s.includes('401') || s.includes('403')) {
    return { label: '鉴权失效', cls: 'crit' };
  }
  if (s.includes('limit') || s.includes('429') || s.includes('quota')) {
    return { label: '周期限流', cls: 'warn' };
  }
  if (s.includes('degraded') || s.includes('warn') || s.includes('5xx')) {
    return { label: '上游波动', cls: 'warn' };
  }
  if (/^[a-z0-9_:-]+$/.test(s)) {
    return { label: '状态异常', cls: 'warn' };
  }
  return { label: raw, cls: 'neutral' };
}

export function modelStatusInfo(status?: string): { label: string; cls: 'ok' | 'warn' | 'crit' } {
  switch (status) {
    case 'critical':
      return { label: '明显异常', cls: 'crit' };
    case 'degraded':
      return { label: '需关注', cls: 'warn' };
    default:
      return { label: '运行平稳', cls: 'ok' };
  }
}

export function buildGroupNotice(
  issue: Phenomenon | null,
  candle: KlineCandle | null,
  metric: KlineMetric,
  fallbackTitle: string,
  aiHint?: string,
): string {
  if (aiHint && aiHint.trim()) return aiHint.trim();
  if (issue?.public_draft && issue.public_draft.trim()) {
    return sanitizeText(issue.public_draft, resolveIssueProviderName(issue));
  }
  const title = issue ? displayIssueTitle(issue) : fallbackTitle;
  const cause = issue
    ? causeLabel(issue.cause)
    : metric === 'cache'
      ? '缓存命中率波动'
      : metric === 'latency'
        ? '响应时延偏高'
        : metric === 'rpm'
          ? '请求吞吐波动'
          : '通道波动';
  const sliceLine = candle
    ? `近时段观测失败 ${candle.failed}/${candle.requests} 次，波及约 ${candle.affected_users} 位用户${candle.rescued > 0 ? `（容灾自动兜底 ${candle.rescued} 次）` : ''}。`
    : '';
  return `【服务体验简报】当前 ${title} 出现${cause}。${sliceLine}我们正在优先保障主线路稳定性并平滑切流，偶发报错重试即可恢复，失败请求不计费。`;
}

export async function copyToClipboard(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // fallback below
  }
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    ta.remove();
    return ok;
  } catch {
    return false;
  }
}
