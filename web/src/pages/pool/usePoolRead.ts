import { useState } from "react";
import { api, ApiError } from "../../api";
import type { PoolReport } from "../../api-types";
import { useVisiblePoll } from "../../useVisiblePoll";

// The pool changes from one second to the next: read again every 10 s, tab visible.
export const POOL_POLL_MS = 10_000;

export type PoolRead = { data: PoolReport | null; error: string | null; notFound: boolean };

// Polled read of a database's pool. 404 `project_not_found`: no more reads,
// the page says so. Other error: its message, the previous numbers stay shown.
export function usePoolRead(name: string): PoolRead {
  const [data, setData] = useState<{ key: string; report: PoolReport } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notFound, setNotFound] = useState<string | null>(null);

  useVisiblePoll(async (signal, poll) => {
    try {
      const report = await api.get<PoolReport>(`/api/v1/projects/${encodeURIComponent(name)}/pool`, { signal, poll });
      if (signal.aborted) return;
      setData({ key: name, report });
      setError(null);
    } catch (e) {
      if (signal.aborted || (e as Error)?.name === "AbortError") return;
      if (e instanceof ApiError && e.status === 404 && e.code === "project_not_found") {
        setNotFound(name);
        return;
      }
      setError(e instanceof ApiError ? e.message : "Unexpected error: reload the page.");
    }
  }, name, notFound !== name, POOL_POLL_MS);

  return { data: data?.key === name ? data.report : null, error, notFound: notFound === name };
}
