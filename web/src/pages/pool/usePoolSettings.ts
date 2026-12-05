import { useCallback, useEffect, useRef, useState } from "react";
import { api, ApiError } from "../../api";
import type { PoolResult, PoolSettingsInput, PoolSettingsView, PoolValues } from "../../api-types";

export const SETTINGS_PATH = "/api/v1/pool/settings";
// After a send only: one read every 2 s, one after the other.
export const WAIT_STEP_MS = 2_000;
// Beyond the unit's TimeoutStartSec (6 min): the request will never finish.
export const WAIT_MAX_MS = 7 * 60_000;
// poolsettings.MaxRequestAge + 15 s: root drops a request older than
// 2 min; with no result at all for the ID after this delay, nothing was done.
export const NO_RESULT_MS = 135_000;

export const JOURNAL_CMD = "sudo journalctl -u basalith-pool-request";
export const NO_ANSWER = `No answer from the server, nothing was done: look at "${JOURNAL_CMD}"`;
// The reads fail: the page does not know whether the request was taken.
export const unreachableText = "The console can no longer reach the server: we do not know whether the request was taken. Check with \"sudo basalith pool show\".";
const UNEXPECTED = "Unexpected error: reload the page.";

export type SettingsPhase = "idle" | "sending" | "waiting" | "done" | "lost";

// What the page shows above the block: the final result of the request,
// "interrupted" (7 minutes with no final state, or said by the server), a
// sending error (400, 409...), no result for the ID while the reads succeed
// ("lost": nothing was done), or failing reads at the end of the delay
// ("unreachable": we do not know).
export type SettingsOutcome =
  | { kind: "result"; result: PoolResult }
  | { kind: "interrupted" }
  | { kind: "error"; message: string }
  | { kind: "lost" }
  | { kind: "unreachable" };

// The request being awaited: restart or not, maximum before and after (null if
// unknown, request picked up again on load).
export type SettingsWait = { id: string; restart: boolean; fromMax: number | null; toMax: number | null };

export type PoolSettingsState = {
  view: PoolSettingsView | null;
  error: string | null;
  // True if the request is filed (202): the form closes.
  submit(want: PoolValues, restart: boolean): Promise<boolean>;
  phase: SettingsPhase;
  // A request with a restart is waiting for its result: read errors on the
  // rest of the page are normal.
  restarting: boolean;
  wait: SettingsWait | null;
  outcome: SettingsOutcome | null;
};

type Wait = SettingsWait & { since: number };

const errorText = (e: unknown) => (e instanceof ApiError ? e.message : UNEXPECTED);

// Pool settings: one read on mount, none afterwards when idle. After a send
// (or a request of this console found pending), one read every 2 s until the
// first final state carrying the ID, 7 minutes at most; everything stops on
// unmount.
export function usePoolSettings(): PoolSettingsState {
  const [view, setView] = useState<PoolSettingsView | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [phase, setPhase] = useState<SettingsPhase>("idle");
  const [wait, setWait] = useState<Wait | null>(null);
  const [outcome, setOutcome] = useState<SettingsOutcome | null>(null);
  // True from a send until the result: never two requests.
  const busy = useRef(false);

  useEffect(() => {
    const ctl = new AbortController();
    void (async () => {
      try {
        const v = await api.get<PoolSettingsView>(SETTINGS_PATH, { signal: ctl.signal });
        if (ctl.signal.aborted) return;
        setView(v);
        setError(null);
        // A request of this console (tab reloaded): we wait for its result.
        if (v.pending && !busy.current) {
          busy.current = true;
          const l = v.last?.id === v.pending ? v.last : null;
          setWait({ id: v.pending, since: Date.now(), restart: l?.restart ?? false, fromMax: l?.before?.maxConnections ?? null, toMax: null });
          setPhase("waiting");
        }
      } catch (e) {
        if (ctl.signal.aborted || (e as Error)?.name === "AbortError") return;
        setError(errorText(e));
      }
    })();
    return () => ctl.abort();
  }, []);

  useEffect(() => {
    if (!wait) return;
    const ctl = new AbortController();
    let timer: ReturnType<typeof setTimeout> | null = null;
    // A result (even "running") for the ID: the request was taken.
    let seen = false;
    // The last read failed: the absence of a result proves nothing.
    let failed = false;
    const finish = (o: SettingsOutcome, p: SettingsPhase) => {
      busy.current = false;
      setWait(null);
      setOutcome(o);
      setPhase(p);
    };
    const step = async () => {
      try {
        const v = await api.get<PoolSettingsView>(SETTINGS_PATH, { signal: ctl.signal, poll: true });
        if (ctl.signal.aborted) return;
        setView(v);
        setError(null);
        failed = false;
        const l = v.last;
        if (l && l.id === wait.id) {
          seen = true;
          if (l.state === "interrupted") return finish({ kind: "interrupted" }, "done");
          if (l.state !== "running") return finish({ kind: "result", result: l }, "done");
        }
      } catch (e) {
        if (ctl.signal.aborted || (e as Error)?.name === "AbortError") return;
        failed = true;
        setError(errorText(e));
      }
      const elapsed = Date.now() - wait.since;
      if (!seen && elapsed >= NO_RESULT_MS) return finish({ kind: failed ? "unreachable" : "lost" }, "lost");
      if (elapsed >= WAIT_MAX_MS) return finish({ kind: "interrupted" }, "done");
      timer = setTimeout(() => void step(), WAIT_STEP_MS);
    };
    timer = setTimeout(() => void step(), WAIT_STEP_MS);
    return () => {
      ctl.abort();
      if (timer !== null) clearTimeout(timer);
    };
  }, [wait]);

  const submit = useCallback(async (want: PoolValues, restart: boolean) => {
    if (busy.current || !view?.digests) return false;
    busy.current = true;
    setPhase("sending");
    setOutcome(null);
    const body: PoolSettingsInput = { values: want, digests: view.digests, restart };
    try {
      const r = await api.post<{ id: string }>(SETTINGS_PATH, body);
      setWait({ id: r.id, since: Date.now(), restart, fromMax: view.values?.maxConnections ?? null, toMax: want.maxConnections });
      setPhase("waiting");
      return true;
    } catch (e) {
      busy.current = false;
      setOutcome({ kind: "error", message: errorText(e) });
      setPhase("done");
      return false;
    }
  }, [view]);

  const last = view?.last;
  const restarting = phase === "waiting" && wait !== null && (wait.restart || (last?.id === wait.id && last.restart));
  const shown = wait ? { id: wait.id, restart: restarting, fromMax: wait.fromMax, toMax: wait.toMax } : null;
  return { view, error, submit, phase, restarting, wait: shown, outcome };
}
