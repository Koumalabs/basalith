import { useSyncExternalStore } from "react";

// Number of accounts of each database, published by the Accounts page when it
// reads them: the sidebar shows it once known, without a read of its own. Kept for the
// session (the page republishes it on every read).
const counts = new Map<string, number>();
const listeners = new Set<() => void>();

export function publishAccountCount(base: string, n: number) {
  if (counts.get(base) === n) return;
  counts.set(base, n);
  for (const l of listeners) l();
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => listeners.delete(l);
}

export function useAccountCount(base: string | undefined): number | null {
  return useSyncExternalStore(subscribe, () => (base === undefined ? null : counts.get(base) ?? null));
}
