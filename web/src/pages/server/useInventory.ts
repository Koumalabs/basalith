import { useEffect, useState } from "react";
import { api, ApiError } from "../../api";
import type { InventoryResponse } from "../../api-types";
import { useVisiblePoll } from "../../useVisiblePoll";

// The inventory is rebuilt every minute as root: one read per minute, tab
// visible. Logs are not part of it (read when a service is expanded).
const POLL_MS = 60_000;
// Beyond this, the inventory timer no longer runs.
const STALE_SECONDS = 180;
// The displayed age moves between two responses, even if reads fail.
const TICK_MS = 15_000;

// Local time, refreshed every `ms`, only while the tab is visible (and
// right away when it becomes visible again).
function useTick(ms: number): [number, (t: number) => void] {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    let timer: ReturnType<typeof setInterval> | null = null;
    const start = () => {
      if (timer === null) timer = setInterval(() => setNow(Date.now()), ms);
    };
    const stop = () => {
      if (timer !== null) clearInterval(timer);
      timer = null;
    };
    const onVisibility = () => {
      if (document.visibilityState === "visible") {
        setNow(Date.now());
        start();
      } else stop();
    };
    if (document.visibilityState === "visible") start();
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      stop();
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [ms]);
  return [now, setNow];
}

export type Inventory = {
  snap: InventoryResponse | null;
  err: string | null;
  // 404: no inventory yet.
  missing: boolean;
  // Inventory too old: the timer no longer runs.
  stale: boolean;
  // Age of the inventory, in seconds.
  age: number;
  // Time of the inventory (ms), moved on by its age: base of the displayed durations.
  now: number;
};

// useInventory reads the inventory (/api/v1/server/inventory) when the page
// opens, then once a minute while the tab is visible. Each inventory page
// (Health, Modules, Services, Configuration) has its own: leaving it stops it.
export function useInventory(): Inventory {
  const [snap, setSnap] = useState<InventoryResponse | null>(null);
  // Local time of the last response received.
  const [receivedAt, setReceivedAt] = useState(0);
  const [tick, setTick] = useTick(TICK_MS);
  const [missing, setMissing] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  useVisiblePoll(async (signal, poll) => {
    try {
      const r = await api.get<InventoryResponse>("/api/v1/server/inventory", { signal, poll });
      if (signal.aborted) return;
      const t = Date.now();
      setSnap(r);
      setReceivedAt(t);
      setTick(t);
      setMissing(false);
      setErr(null);
    } catch (e) {
      if (signal.aborted) return;
      if (e instanceof ApiError && e.status === 404) {
        setSnap(null);
        setMissing(true);
        setErr(null);
      } else {
        setErr(e instanceof ApiError ? e.message : "Unexpected error.");
      }
    }
  }, "server-inventory", true, POLL_MS);

  // Age: the one given by the server, plus the time since its response (it
  // moves even when later reads fail). Durations are measured on the
  // inventory time, not on the browser clock.
  const age = snap ? snap.ageSeconds + Math.max(0, tick - receivedAt) / 1000 : 0;
  const now = snap ? Date.parse(snap.at) + age * 1000 : 0;
  const stale = snap !== null && age > STALE_SECONDS;
  return { snap, err, missing, stale, age, now };
}
