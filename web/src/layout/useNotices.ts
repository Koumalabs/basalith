import { useCallback, useEffect, useState } from "react";
import { api } from "../api";
import type { UpdatesResponse } from "../api-types";
import { parseUpdates, UPDATES_PATH } from "../updates";
import { buildNotices, dismissInfo as remember, type Notice } from "./notices";

// The bell notices. One read of the updates when the console opens,
// like the old banner: the file changes a few times a day at most.
// Failed read or unexpected shape: no update notice
// (the disabled backups and the disk are still reported).
export function useNotices(backupsOff: boolean, diskPercent: number | null): { notices: Notice[]; dismissInfo: (version: string) => void } {
  const [r, setR] = useState<UpdatesResponse | null>(null);
  // Versions dismissed in this page: holds even if storage is missing.
  const [hidden, setHidden] = useState<string[]>([]);
  useEffect(() => {
    const ctrl = new AbortController();
    api.get<unknown>(UPDATES_PATH, { signal: ctrl.signal })
      .then((x) => setR(parseUpdates(x)))
      .catch(() => {});
    return () => ctrl.abort();
  }, []);
  const dismissInfo = useCallback((version: string) => {
    remember(version);
    setHidden((h) => [...h, version]);
  }, []);
  const notices = buildNotices(r, backupsOff, new Date(), diskPercent).filter((n) => !n.version || !hidden.includes(n.version));
  return { notices, dismissInfo };
}
