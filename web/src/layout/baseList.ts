import { useEffect, useState } from "react";
import { api } from "../api";
import type { BaseItem } from "./BaseSwitcher";

// "The database list changed" signal for the sidebar. The sidebar never
// polls: it rereads `/api/v1/projects` on mount, on every change
// of database, and once more on every call to refreshBases() (for example
// right after a database is created).
export const BASES_CHANGED_EVENT = "basalith:bases";

export function refreshBases() {
  window.dispatchEvent(new Event(BASES_CHANGED_EVENT));
}

// Database list, read by the shell for the sidebar ("Databases" list) and the
// header switcher (status dot): read on mount, on every change of
// database (on return outside a database: creation and deletion lead back there) and on
// every refreshBases(). Never polled: the Home page already polls the list.
// A slightly old dot is accepted; the Health page is the reference.
export function useBaseList(name: string | undefined): { bases: BaseItem[] | null; failed: boolean } {
  const [bases, setBases] = useState<BaseItem[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [tick, setTick] = useState(0);
  useEffect(() => {
    const again = () => setTick((t) => t + 1);
    window.addEventListener(BASES_CHANGED_EVENT, again);
    return () => window.removeEventListener(BASES_CHANGED_EVENT, again);
  }, []);
  useEffect(() => {
    const ctl = new AbortController();
    api
      .get<{ projects: BaseItem[] }>("/api/v1/projects", { signal: ctl.signal })
      .then((r) => {
        setBases(r.projects);
        setFailed(false);
      })
      .catch(() => {
        if (ctl.signal.aborted) return;
        setBases(null);
        setFailed(true);
      });
    return () => ctl.abort();
  }, [name, tick]);
  return { bases, failed };
}
