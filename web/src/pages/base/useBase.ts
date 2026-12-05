import { useState } from "react";
import { api, ApiError } from "../../api";
import type { Project, ServerInfo } from "../../api-types";
import { useVisiblePoll } from "../../useVisiblePoll";

export type Base = {
  project: Project | null;
  server: ServerInfo | null;
  notFound: boolean;
  error: string | null;
  pause: (on: boolean) => void;
};

// Reads the project and the server, polled every 15 s. No more polling after a
// 404, nor during `pause(true)` (for example a deletion in progress: the 404
// that would follow is the one of our own DELETE).
export function useBase(name: string): Base {
  const [project, setProject] = useState<Project | null>(null);
  const [server, setServer] = useState<ServerInfo | null>(null);
  const [notFound, setNotFound] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [paused, setPaused] = useState(false);

  const enc = encodeURIComponent(name);

  useVisiblePoll(async (signal, poll) => {
    try {
      const [s, p] = await Promise.all([
        api.get<ServerInfo>("/api/v1/server", { signal, poll }),
        api.get<{ project: Project }>(`/api/v1/projects/${enc}`, { signal, poll }),
      ]);
      if (signal.aborted) return;
      setServer(s);
      setProject(p.project);
      setNotFound(false);
      setError(null);
    } catch (e) {
      if (signal.aborted) return;
      if (e instanceof ApiError && e.status === 404) {
        setNotFound(true);
        setError(null);
      } else {
        setError(e instanceof ApiError ? e.message : "Unexpected error.");
      }
    }
  }, name, !notFound && !paused);

  return { project, server, notFound, error, pause: setPaused };
}
