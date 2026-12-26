import { useCallback, useEffect, useRef, useState } from "react";
import { api, ApiError } from "../../api";
import type { UpdatesResponse } from "../../api-types";
import { parseUpdates, UPDATES_PATH } from "../../updates";
import { useVisiblePoll } from "../../useVisiblePoll";

export const INSTALL_PATH = `${UPDATES_PATH}/install`;
// While an update runs only.
export const READ_MS = 2_000;
// updates.MaxRequestAge + 15 s: root drops a request older than 2 min. Nothing
// about it after this delay, while the reads work: nothing was done.
export const NO_RESULT_MS = 135_000;

// The console restarts on the new version: the page takes the new interface.
// Replaced by the demo and by the tests.
export const page = { reload: () => window.location.reload() };

export type InstallPhase = "idle" | "sending" | "running" | "lost";
export type Install = {
  phase: InstallPhase;
  // The request that is followed, and when it began, on the clock of the browser.
  id: string | null;
  began: number;
  // Since when the reads fail; null: the last one worked.
  downSince: number | null;
  // Why the request was not taken.
  error: string | null;
  start: (version: string) => Promise<boolean>;
  forget: () => void;
};

type Wait = { id: string; since: number; began: number };

const errorText = (e: unknown) => (e instanceof ApiError ? e.message : "Unexpected error: reload the page.");

// useInstall sends the request to install a version, then follows it, as well
// as one found in progress in `r` (page opened during an update): one read
// every 2 s, one after the other, the tab visible, until the result. An
// install seen through to its end reloads the page, once.
export function useInstall(r: UpdatesResponse | null, onRead: (r: UpdatesResponse) => void): Install {
  const [sending, setSending] = useState(false);
  const [wait, setWait] = useState<Wait | null>(null);
  const [lost, setLost] = useState(false);
  const [downSince, setDownSince] = useState<number | null>(null);
  const [error, setError] = useState<string | null>(null);
  // From the click to the result: never two requests.
  const busy = useRef(false);

  const follow = useCallback((id: string, elapsedSeconds: number) => {
    busy.current = true;
    const now = Date.now();
    setWait({ id, since: now, began: now - elapsedSeconds * 1000 });
    setLost(false);
    setDownSince(null);
  }, []);

  const running = r?.run?.state === "running" ? r.run : null;
  const current = running?.id ?? r?.pending ?? null;
  const elapsed = running?.elapsedSeconds ?? 0;
  useEffect(() => {
    if (current && !busy.current) follow(current, elapsed);
  }, [current, elapsed, follow]);

  useVisiblePoll(async (signal) => {
    if (!wait) return;
    let x: UpdatesResponse | null = null;
    try {
      x = parseUpdates(await api.get<unknown>(UPDATES_PATH, { signal, poll: true }));
    } catch {
      /* the console restarts during the update */
    }
    if (signal.aborted) return;
    if (!x) {
      const now = Date.now();
      setDownSince((t) => t ?? now);
      return;
    }
    setDownSince(null);
    onRead(x);
    const mine = x.run?.id === wait.id ? x.run : null;
    if (mine?.state === "running") {
      // The earliest start seen: the time shown never goes back.
      const began = Date.now() - mine.elapsedSeconds * 1000;
      if (began < wait.began) setWait({ ...wait, began });
      return;
    }
    const gone = !mine && x.pending !== wait.id && Date.now() - wait.since >= NO_RESULT_MS;
    if (!mine && !gone) return;
    busy.current = false;
    setWait(null);
    setLost(gone);
    if (mine?.state === "installed") page.reload();
  }, `updates-run-${wait?.id}`, wait !== null, READ_MS);

  const start = useCallback(async (version: string) => {
    if (busy.current) return false;
    busy.current = true;
    setSending(true);
    setLost(false);
    setError(null);
    try {
      const { id } = await api.post<{ id: string }>(INSTALL_PATH, { version });
      follow(id, 0);
      return true;
    } catch (e) {
      busy.current = false;
      setError(errorText(e));
      // What the page shows is no longer true, or the answer was lost.
      try {
        const x = parseUpdates(await api.get<unknown>(UPDATES_PATH, { poll: true }));
        if (x) onRead(x);
      } catch {
        /* the message above already says it */
      }
      return false;
    } finally {
      setSending(false);
    }
  }, [follow, onRead]);

  const forget = useCallback(() => setError(null), []);

  const phase: InstallPhase = sending ? "sending" : wait ? "running" : lost ? "lost" : "idle";
  return { phase, id: wait?.id ?? null, began: wait?.began ?? 0, downSince, error, start, forget };
}
