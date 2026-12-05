import { createContext, useCallback, useContext, useRef, useState, type ReactNode } from "react";
import { api, ApiError } from "../api";
import type { StatusResponse } from "../api-types";
import { useVisiblePoll } from "../useVisiblePoll";

// The server status changes once a minute.
const POLL_MS = 60_000;
// A response published more recently than this is not read again.
const FRESH_MS = 30_000;

type Ctx = { status: StatusResponse | null; publish: (s: StatusResponse | null) => void };

const ServerStatusContext = createContext<Ctx | null>(null);

const noop = () => {};

// Server status (`/api/v1/status?range=1h`), shared by the shell (breadcrumb
// dot) and the pages that already read it (Home, Server
// health): they publish it here. The shell reads it itself only if
// `enabled` (the other pages), every 60 s, and skips the read when
// a response under 30 s old is already there: no double read when
// moving from one page to another. An error clears the state; a 404 (no
// collector) also stops the reads, like useBaseRead.
export function ServerStatusProvider({ enabled, children }: { enabled: boolean; children: ReactNode }) {
  const [status, setStatus] = useState<StatusResponse | null>(null);
  const at = useRef(0);
  // Without a collector, /status does not exist (404): no more reads for the session.
  const [unavailable, setUnavailable] = useState(false);
  const publish = useCallback((s: StatusResponse | null) => {
    at.current = Date.now();
    setStatus(s);
  }, []);

  useVisiblePoll(async (signal, poll) => {
    if (Date.now() - at.current < FRESH_MS) return;
    try {
      const r = await api.get<StatusResponse>("/api/v1/status?range=1h", { signal, poll });
      if (!signal.aborted) publish(r);
    } catch (e) {
      if (signal.aborted) return;
      publish(null);
      if (e instanceof ApiError && e.status === 404) setUnavailable(true);
    }
  }, "server-status", enabled && !unavailable, POLL_MS);

  return <ServerStatusContext.Provider value={{ status, publish }}>{children}</ServerStatusContext.Provider>;
}

export function useServerStatus(): StatusResponse | null {
  return useContext(ServerStatusContext)?.status ?? null;
}

// Without a provider (a page mounted alone, in a test): an empty function.
export function usePublishServerStatus(): (s: StatusResponse | null) => void {
  return useContext(ServerStatusContext)?.publish ?? noop;
}
