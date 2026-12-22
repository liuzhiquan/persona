import type { Todo } from "./todos";

/**
 * Owner -> task id -> last enriched detail. The entry is keyed by the summary's `updated_at` so a changed round
 * refetches; writes to projections stored outside the task row (`decision_later`, decision-review dismissals) do not
 * move `updated_at`, so confirmed writes and external change signals call {@link invalidateDomainDetailCache}.
 */
export interface DomainDetailCacheEntry {
  updatedAt: string;
  at: number;
  todo: Todo;
}

const domainDetailCache = new Map<string, Map<string, DomainDetailCacheEntry>>();
// Monotonic invalidation generations let a detail read that was in flight when a write landed refuse to store its
// (possibly pre-write) answer. A full invalidation bumps the global epoch; a single-id invalidation bumps only that id.
let globalGeneration = 0;
const domainDetailGenerations = new Map<string, number>();

export function domainDetailOwnerCache(owner: string): Map<string, DomainDetailCacheEntry> {
  let cache = domainDetailCache.get(owner);
  if (!cache) {
    cache = new Map();
    domainDetailCache.set(owner, cache);
  }
  return cache;
}

/** Generation a reader captures before issuing its detail request. */
export function domainDetailGeneration(id: string): { global: number; id: number } {
  return { global: globalGeneration, id: domainDetailGenerations.get(id) ?? 0 };
}

/** Whether no invalidation raced the captured generation since the read started. */
export function domainDetailGenerationCurrent(id: string, generation: { global: number; id: number }): boolean {
  return globalGeneration === generation.global && (domainDetailGenerations.get(id) ?? 0) === generation.id;
}

/**
 * Drop enriched details after a confirmed write or an external change signal. With an id only that row is dropped
 * across owners (a write is owner-scoped but the cache map is partitioned by credential); without an id the whole
 * cache is dropped for a push-triggered or explicit invalidating refresh.
 */
export function invalidateDomainDetailCache(id?: string): void {
  if (!id) {
    domainDetailCache.clear();
    globalGeneration += 1;
    return;
  }
  for (const cache of domainDetailCache.values()) cache.delete(id);
  domainDetailGenerations.set(id, (domainDetailGenerations.get(id) ?? 0) + 1);
}

export function resetDomainDetailCache(): void {
  domainDetailCache.clear();
  domainDetailGenerations.clear();
  globalGeneration = 0;
}
