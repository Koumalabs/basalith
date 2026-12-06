import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { Navigate, useLocation, useMatch, useNavigate, useParams } from "react-router";
import type { CacheConnection, Connection } from "../api-types";
import ConnectPanel from "./ConnectPanel";
import type { SettingsSection } from "./ConnectPanel";

type ConnectApi = {
  openConnect: (connection?: Connection, name?: string) => void;
  // Opens the panel of the current database with the cache connection
  // received on its add or regeneration (password shown once).
  openCache: (cache: CacheConnection) => void;
};

const ConnectContext = createContext<ConnectApi | null>(null);

// Opens the Connect panel of the current database, or of database `name` (from
// the project list, outside a database page). `connection`: the one received on
// regeneration (password in clear, shown once).
export function useConnect(): ConnectApi {
  const api = useContext(ConnectContext);
  if (!api) throw new Error("useConnect outside ConnectProvider");
  return api;
}

type Opened = { name: string; connection: Connection | null; cache: CacheConnection | null; seq: number };

export function ConnectProvider({ children }: { children: ReactNode }) {
  const name = useMatch("/projects/:name/*")?.params.name;
  const location = useLocation();
  const navigate = useNavigate();
  const [opened, setOpened] = useState<Opened | null>(null);
  const seq = useRef(0);

  // The panel closes on any page change (without reopening on the
  // way back): state adjusted during render, never shown on another page.
  // The hash and the state alone (clearing `state.connect`) close nothing.
  const [shownAt, setShownAt] = useState(location.pathname);
  if (shownAt !== location.pathname) {
    setShownAt(location.pathname);
    setOpened(null);
  }

  const openConnect = useCallback((connection?: Connection, named?: string) => {
    const target = named ?? name;
    if (!target) return;
    seq.current += 1;
    setOpened({ name: target, connection: connection ?? null, cache: null, seq: seq.current });
  }, [name]);
  const openCache = useCallback((cache: CacheConnection) => {
    if (!name) return;
    seq.current += 1;
    setOpened({ name, connection: null, cache, seq: seq.current });
  }, [name]);
  const close = useCallback(() => setOpened(null), []);
  // Leads to the "Password" or "Cache" section of the Settings (anchor, no
  // secret); the page puts the focus there after the panel closes.
  // Those of the panel's database, even when opened from the list.
  const toSettings = useCallback((base: string, section: SettingsSection = "password") => {
    setOpened(null);
    navigate(`/projects/${encodeURIComponent(base)}/settings#${section}`);
  }, [navigate]);

  // Arrival through the /connect route (`state.connect`): open, then
  // clear the state (same address: the panel stays open). A `connection`
  // left in the state (old creation path, removed) opens nothing anymore
  // and is not read: only cleared, so the password survives
  // neither a reload nor a back navigation. The other states (filter of the
  // Tables…) stay intact.
  const handled = useRef<string | null>(null);
  useEffect(() => {
    const st = location.state as { connect?: unknown; connection?: unknown } | null;
    const connect = st?.connect === true;
    if (!name || (!connect && st?.connection === undefined)) return;
    if (handled.current === location.key) return;
    handled.current = location.key;
    if (connect) openConnect();
    navigate(location.pathname + location.search + location.hash, { replace: true, state: null });
  }, [name, location, navigate, openConnect]);

  const api = useMemo(() => ({ openConnect, openCache }), [openConnect, openCache]);
  return (
    <ConnectContext.Provider value={api}>
      {children}
      {/* Page of this database, or a page outside a database (project list…). */}
      {opened && (opened.name === name || name === undefined) && (
        // key: a new connection (regeneration) remounts the panel.
        <ConnectPanel
          key={`${opened.name}:${opened.seq}`}
          name={opened.name}
          connection={opened.connection}
          cache={opened.cache}
          onClose={close}
          onSettings={(section) => toSettings(opened.name, section)}
        />
      )}
    </ConnectContext.Provider>
  );
}

// Route /projects/:name/connect: the database home, with the panel open.
export function ConnectRedirect() {
  const { name = "" } = useParams();
  return <Navigate to={`/projects/${encodeURIComponent(name)}`} replace state={{ connect: true }} />;
}
