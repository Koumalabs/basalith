import { useEffect, useRef } from "react";

export const REFRESH_MS = 15_000;

// Calls `load` on mount then every `intervalMs` (15 s by default), only while the tab
// is visible. Never two calls in parallel; an immediate refresh
// when the tab becomes visible again; cancellation (signal) on unmount.
// `load` must test `signal.aborted` before changing state. `poll` is
// false for the first load (user activity) and true afterwards:
// pass it to api.get so the poll does not extend the session.
// `enabled` false stops everything (request in flight cancelled); going back to
// true restarts a first load.
export function useVisiblePoll(
  load: (signal: AbortSignal, poll: boolean) => Promise<void>,
  key: string,
  enabled = true,
  intervalMs = REFRESH_MS,
): void {
  const latest = useRef(load);
  useEffect(() => {
    latest.current = load;
  });

  useEffect(() => {
    if (!enabled) return;
    let inFlight = false;
    let first = true;
    const ctl = new AbortController();
    const run = async () => {
      if (inFlight) return;
      inFlight = true;
      const poll = !first;
      first = false;
      try {
        await latest.current(ctl.signal, poll);
      } finally {
        inFlight = false;
      }
    };
    let timer: ReturnType<typeof setInterval> | null = null;
    const start = () => {
      if (timer === null) timer = setInterval(() => void run(), intervalMs);
    };
    const stop = () => {
      if (timer !== null) clearInterval(timer);
      timer = null;
    };
    const onVisibility = () => {
      if (document.visibilityState === "visible") {
        void run();
        stop();
        start();
      } else {
        stop();
      }
    };
    if (document.visibilityState === "visible") {
      void run();
      start();
    }
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      ctl.abort();
      stop();
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [key, enabled, intervalMs]);
}
