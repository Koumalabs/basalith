import { useCallback, useEffect, useState } from "react";
import { api, ApiError } from "../../api";
import type { DbStructure } from "../../api-types";

export type StructureState = {
  data: DbStructure | null;
  error: string | null;
  reload: () => void;
};

// A single read of the structure per table, shared by Data, Structure and Indexes:
// on open, then on demand (reload). Never a timer.
export function useStructure(base: string): StructureState {
  const [data, setData] = useState<DbStructure | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [tick, setTick] = useState(0);

  useEffect(() => {
    const ctl = new AbortController();
    api
      .get<DbStructure>(`${base}/structure`, { signal: ctl.signal })
      .then((s) => {
        if (ctl.signal.aborted) return;
        setData(s);
        setError(null);
      })
      .catch((e) => {
        if (ctl.signal.aborted || (e as Error)?.name === "AbortError") return;
        setError(e instanceof ApiError ? e.message : "Unexpected error. Reload the page.");
      });
    return () => ctl.abort();
  }, [base, tick]);

  const reload = useCallback(() => setTick((n) => n + 1), []);
  return { data, error, reload };
}
