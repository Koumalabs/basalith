import { useState } from "react";
import { api, ApiError } from "../../api";
import { useVisiblePoll } from "../../useVisiblePoll";

// The readings change once a minute: no point reading them every 15 s.
const POLL_MS = 60_000;

export type Get = <U>(path: string) => Promise<U>;

export type BaseRead<T> = {
  data: T | null;
  // Key of the read that produced `data`: different from the current key = loading.
  loadedKey: string | null;
  // True on any 404 except `project_not_found`: without a collector, the
  // /status/* routes are not registered and the fallback route answers 404 `bad_request`.
  unavailable: boolean;
  error: string | null;
};

// Polled read (60 s) of a database's readings: the only error classification
// rule. 404 `project_not_found`: neither unavailable nor an error, `BasePage`
// announces it. Other 404: unavailable, and no more polling.
// Other error: message. Changing `key` restarts at once.
export function useBaseRead<T>(read: (get: Get) => Promise<T>, key: string, enabled = true): BaseRead<T> {
  const [state, setState] = useState<{ data: T; key: string } | null>(null);
  const [unavailable, setUnavailable] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useVisiblePoll(async (signal, poll) => {
    try {
      const data = await read(<U,>(path: string) => api.get<U>(path, { signal, poll }));
      if (signal.aborted) return;
      setState({ data, key });
      setError(null);
    } catch (e) {
      if (signal.aborted) return;
      if (e instanceof ApiError && e.status === 404) {
        if (e.code !== "project_not_found") setUnavailable(true);
      } else {
        setError(e instanceof ApiError ? e.message : "Unexpected error.");
      }
    }
  }, key, enabled && !unavailable, POLL_MS);

  return { data: state?.data ?? null, loadedKey: state?.key ?? null, unavailable, error };
}
