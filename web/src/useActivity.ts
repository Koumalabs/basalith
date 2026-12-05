import { useState } from "react";
import { api } from "./api";
import type { StatusResponse } from "./api-types";
import { useVisiblePoll } from "./useVisiblePoll";

// The status data changes once a minute: no point reading it every 15 s.
const STATUS_POLL_MS = 60_000;

// `status`: the whole server status response (home charts).
export type Activity = { projects: Record<string, (number | null)[]>; verdict: StatusResponse["verdict"] | null; status: StatusResponse | null };

// One read of the 24 h activity (shared by all the cards) and, if requested,
// of the verdict. An error (404 without a collector, network) shows nothing and blocks nothing.
// `onStatus` receives the server status response (null on failure) on
// every read: the page publishes it for the shell's status dot.
export function useActivity(withVerdict: boolean, enabled = true, onStatus?: (s: StatusResponse | null) => void): Activity {
  const [projects, setProjects] = useState<Activity["projects"]>({});
  const [verdict, setVerdict] = useState<Activity["verdict"]>(null);
  const [status, setStatus] = useState<StatusResponse | null>(null);

  useVisiblePoll(async (signal, poll) => {
    const [a, v] = await Promise.allSettled([
      api.get<{ projects: Activity["projects"] }>("/api/v1/status/projects?range=24h", { signal, poll }),
      withVerdict ? api.get<StatusResponse>("/api/v1/status?range=1h", { signal, poll }) : Promise.reject(new Error("off")),
    ]);
    if (signal.aborted) return;
    // An error clears the data concerned: no stale value is shown.
    setProjects(a.status === "fulfilled" ? (a.value.projects ?? {}) : {});
    if (withVerdict) {
      setVerdict(v.status === "fulfilled" ? v.value.verdict : null);
      setStatus(v.status === "fulfilled" ? v.value : null);
      onStatus?.(v.status === "fulfilled" ? v.value : null);
    }
  }, `activity-${withVerdict}`, enabled, STATUS_POLL_MS);

  return { projects, verdict, status };
}
