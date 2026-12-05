import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { Navigate, useLocation, useNavigate } from "react-router";
import NewDatabase from "./NewDatabase";

type NewDatabaseApi = { openNewDatabase: () => void };

const NewDatabaseContext = createContext<NewDatabaseApi | null>(null);

// Opens the "New database" panel over the current page (sidebar, palette,
// home page buttons).
export function useNewDatabase(): NewDatabaseApi {
  const api = useContext(NewDatabaseContext);
  if (!api) throw new Error("useNewDatabase outside NewDatabaseProvider");
  return api;
}

export function NewDatabaseProvider({ children }: { children: ReactNode }) {
  const location = useLocation();
  const navigate = useNavigate();
  // A new opening remounts the panel at step 1 (nothing is kept from before).
  const [opened, setOpened] = useState<number | null>(null);
  const seq = useRef(0);

  // The panel closes on any page change ("Open the database" included):
  // state adjusted during render, never shown on another page.
  const [shownAt, setShownAt] = useState(location.pathname);
  if (shownAt !== location.pathname) {
    setShownAt(location.pathname);
    setOpened(null);
  }

  const openNewDatabase = useCallback(() => {
    seq.current += 1;
    setOpened(seq.current);
  }, []);
  const close = useCallback(() => setOpened(null), []);

  // Arrival through the /new-database address (`state.newDatabase`): open,
  // then clear the state (same address: the panel stays open).
  const handled = useRef<string | null>(null);
  useEffect(() => {
    const st = location.state as { newDatabase?: unknown } | null;
    if (st?.newDatabase !== true || handled.current === location.key) return;
    handled.current = location.key;
    openNewDatabase();
    navigate(location.pathname + location.search + location.hash, { replace: true, state: null });
  }, [location, navigate, openNewDatabase]);

  const api = useMemo(() => ({ openNewDatabase }), [openNewDatabase]);
  return (
    <NewDatabaseContext.Provider value={api}>
      {children}
      {opened !== null && <NewDatabase key={opened} onClose={close} />}
    </NewDatabaseContext.Provider>
  );
}

// Route /new-database (bookmarks, old links): the home page, with the panel open.
export function NewDatabaseRedirect() {
  return <Navigate to="/" replace state={{ newDatabase: true }} />;
}
