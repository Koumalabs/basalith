import { useCallback, useEffect, useState } from "react";
import { api, ApiError } from "../../api";

export type DbRead<T> = {
  data: T | null;
  error: string | null;
  busy: boolean;
  reload: () => void;
};

// A read of the Structure section (`/db/<path>`): when the page opens, then on
// "Refresh" or "Retry". Never a timer: these reads walk the whole catalog of
// the database.
export function useDbRead<T>(project: string, path: string): DbRead<T> {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [tick, setTick] = useState(0);
  // A read is in progress while the last finished one is not the requested one.
  const key = `${project}\n${path}\n${tick}`;
  const [doneKey, setDoneKey] = useState<string | null>(null);

  useEffect(() => {
    const ctl = new AbortController();
    api
      .get<T>(`/api/v1/projects/${encodeURIComponent(project)}/db/${path}`, { signal: ctl.signal })
      .then((v) => {
        if (ctl.signal.aborted) return;
        setData(v);
        setError(null);
      })
      .catch((e) => {
        if (ctl.signal.aborted || (e as Error)?.name === "AbortError") return;
        setError(e instanceof ApiError ? e.message : "Unexpected error: reload the page.");
      })
      .finally(() => {
        if (!ctl.signal.aborted) setDoneKey(key);
      });
    return () => ctl.abort();
  }, [project, path, key]);

  const reload = useCallback(() => setTick((n) => n + 1), []);
  return { data, error, busy: doneKey !== key, reload };
}
