import { useSyncExternalStore } from "react";
import { api } from "../api";
import type { CacheView } from "../api-types";

// Number of cache accesses, for the sidebar: read once by the shell, then
// published again by the Cache page on each of its reads. null: unknown or
// module off (no number shown). Never polled.
let count: number | null = null;
let version = 0;
const listeners = new Set<() => void>();

export function publishCacheCount(n: number | null) {
  version += 1;
  if (count === n) return;
  count = n;
  for (const l of listeners) l();
}

// The number a GET /api/v1/cache gives: null when off or when the list could not be read.
export function countOf(v: CacheView): number | null {
  return v.enabled && !v.accessesError ? v.accesses.length : null;
}

// The shell's one read. A number published meanwhile (by the Cache page) is
// newer: the read then leaves it.
export async function readCacheCount(signal?: AbortSignal): Promise<void> {
  const seen = version;
  let n: number | null = null;
  try {
    n = countOf(await api.get<CacheView>("/api/v1/cache", { signal }));
  } catch {
    if (signal?.aborted) return;
  }
  if (version === seen) publishCacheCount(n);
}

// Something was published (by the page or a read) since the session started.
export function cacheCountPublished(): boolean {
  return version > 0;
}

// Tests only: back to the start of a session.
export function resetCacheCount() {
  version = 0;
  count = null;
  for (const l of listeners) l();
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => listeners.delete(l);
}

export function useCacheCount(): number | null {
  return useSyncExternalStore(subscribe, () => count);
}
