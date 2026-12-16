import type { Phenomenon } from '../types/api';
import { isRescuedIssue, resolveIssueProviderName } from './format';

export interface IssueGroup {
  key: string;
  kind: 'single' | 'family' | 'provider';
  primary: Phenomenon;
  children: Phenomenon[];
  providerLabel?: string;
  foldedLabel?: string;
}

export interface SurfaceIssueSections {
  penetrating: IssueGroup[];
  rescued: IssueGroup[];
  penetratingRawCount: number;
  rescuedRawCount: number;
  rescuedProviderSummary: string;
}

function normalizedFamilyKey(p: Phenomenon): string {
  if (p.entity_kind === 'family') {
    return (p.family || p.entity_ref || '').trim().toLowerCase();
  }
  return (p.family || '').trim().toLowerCase();
}

function providerGroupKey(p: Phenomenon): string {
  if (p.entity_kind !== 'provider') return '';
  return (p.provider_ref || p.provider_name || '').trim().toLowerCase();
}

/**
 * Groups an already-sorted list of active phenomena within one impact tier:
 * 1. When a family-level phenomenon is present, folds same-family child model/provider
 *    phenomena under it so family-wide events occupy one expandable row.
 * 2. When the same provider fails across >= 2 distinct models, collapses them into one
 *    expandable provider group while preserving the highest-ranked model as primary.
 */
export function groupIssuesForDisplay(items: Phenomenon[]): IssueGroup[] {
  if (items.length === 0) return [];

  // 1. Identify active family parents in this section
  const familyParents = new Map<string, Phenomenon>();
  for (const it of items) {
    if (it.entity_kind === 'family') {
      const fk = normalizedFamilyKey(it);
      if (fk && !familyParents.has(fk)) {
        familyParents.set(fk, it);
      }
    }
  }

  const childrenByFamily = new Map<string, Phenomenon[]>();
  const remainingAfterFamily: Phenomenon[] = [];
  for (const it of items) {
    if (it.entity_kind === 'family') {
      remainingAfterFamily.push(it);
      continue;
    }
    const fk = normalizedFamilyKey(it);
    if (fk && familyParents.has(fk)) {
      const list = childrenByFamily.get(fk) ?? [];
      list.push(it);
      childrenByFamily.set(fk, list);
      continue;
    }
    remainingAfterFamily.push(it);
  }

  // 2. Group remaining provider phenomena sharing the exact same provider_ref (>=2 models)
  const byProvider = new Map<string, Phenomenon[]>();
  for (const it of remainingAfterFamily) {
    const pk = providerGroupKey(it);
    if (!pk) continue;
    const list = byProvider.get(pk) ?? [];
    list.push(it);
    byProvider.set(pk, list);
  }

  const emittedProviders = new Set<string>();
  const groups: IssueGroup[] = [];

  for (const it of remainingAfterFamily) {
    if (it.entity_kind === 'family') {
      const fk = normalizedFamilyKey(it);
      const children = childrenByFamily.get(fk) ?? [];
      groups.push({
        key: `fam:${it.id}`,
        kind: children.length > 0 ? 'family' : 'single',
        primary: it,
        children,
        foldedLabel: children.length > 0 ? `${children.length} 条关联通道` : undefined,
      });
      continue;
    }

    const pk = providerGroupKey(it);
    if (pk) {
      if (emittedProviders.has(pk)) continue;
      const provItems = byProvider.get(pk) ?? [it];
      emittedProviders.add(pk);
      if (provItems.length >= 2) {
        const provLabel = resolveIssueProviderName(provItems[0]);
        groups.push({
          key: `prov:${pk}:${provItems[0].id}`,
          kind: 'provider',
          primary: provItems[0],
          children: provItems,
          providerLabel: provLabel,
          foldedLabel: `影响 ${provItems.length} 个模型`,
        });
        continue;
      }
    }

    groups.push({
      key: `single:${it.id}`,
      kind: 'single',
      primary: it,
      children: [],
    });
  }

  return groups;
}

export function buildSurfaceIssueSections(items: Phenomenon[]): SurfaceIssueSections {
  const penetratingRaw: Phenomenon[] = [];
  const rescuedRaw: Phenomenon[] = [];

  for (const it of items) {
    if (isRescuedIssue(it)) {
      rescuedRaw.push(it);
    } else {
      penetratingRaw.push(it);
    }
  }

  const provNames: string[] = [];
  const seenProv = new Set<string>();
  for (const it of rescuedRaw) {
    const name = resolveIssueProviderName(it);
    if (name && !seenProv.has(name)) {
      seenProv.add(name);
      provNames.push(name);
    }
  }
  const rescuedProviderSummary =
    provNames.length === 0
      ? ''
      : provNames.length <= 3
        ? provNames.join('、')
        : `${provNames.slice(0, 3).join('、')} 等 ${provNames.length} 家渠道`;

  return {
    penetrating: groupIssuesForDisplay(penetratingRaw),
    rescued: groupIssuesForDisplay(rescuedRaw),
    penetratingRawCount: penetratingRaw.length,
    rescuedRawCount: rescuedRaw.length,
    rescuedProviderSummary,
  };
}
