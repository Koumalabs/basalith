import { useEffect, useRef, useState, type ReactNode } from "react";
import { api } from "../../api";
import type { ServerInfo } from "../../api-types";
import { Label } from "../../ui";

// Frame of a Server page: "Server" as the overline, the page title (the
// only h1) and the Postgres version as the subline; `aside`, on the right of
// the header (the period choice on Health). Pages are chosen in the sidebar.
// `onServer` receives the server record read for the subline (one read per
// page, never polled), for a page that shows more of it.
export default function ServerFrame({ title, aside, onServer, children }: {
  title: string;
  aside?: ReactNode;
  onServer?: (s: ServerInfo) => void;
  children: ReactNode;
}) {
  const [version, setVersion] = useState<string | null>(null);
  const onServerRef = useRef(onServer);
  useEffect(() => {
    onServerRef.current = onServer;
  });

  useEffect(() => {
    const ctrl = new AbortController();
    api.get<ServerInfo>("/api/v1/server", { signal: ctrl.signal })
      .then((s) => {
        setVersion(s.postgresVersion);
        onServerRef.current?.(s);
      })
      .catch(() => { /* the subline is optional */ });
    return () => ctrl.abort();
  }, []);

  return (
    <div>
      <div data-page-head="" className="mb-[22px] flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <Label as="span" dim className="mb-1">Server</Label>
          <h1 className="m-0 text-[22px] font-medium tracking-[-.015em] [overflow-wrap:anywhere]">{title}</h1>
          {version && <p className="mt-1 mb-0 text-t2">{`Postgres ${version}`}</p>}
        </div>
        {aside}
      </div>
      {children}
    </div>
  );
}
