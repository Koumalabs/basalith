import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { useLocation, useNavigate } from "react-router";
import { api, ApiError } from "./api";
import { clearSqlStorage } from "./pages/explorer/history";

type SessionInfo = { email: string; csrfToken: string };

type SessionValue = {
  email: string | null;
  ready: boolean;
  login: (email: string, password: string) => Promise<void>;
  logout: () => Promise<void>;
};

const Ctx = createContext<SessionValue | null>(null);

export function SessionProvider({ children }: { children: ReactNode }) {
  const [email, setEmail] = useState<string | null>(null);
  const [ready, setReady] = useState(false);
  const navigate = useNavigate();
  const location = useLocation();
  const where = useRef(location);
  useEffect(() => {
    where.current = location;
  }, [location]);

  const loggedIn = useRef(false);
  const nav = useRef(navigate);
  useEffect(() => {
    nav.current = navigate;
  }, [navigate]);

  // Only once: navigate changes identity on every navigation.
  useEffect(() => {
    let cancelled = false;
    api.onUnauthorized(() => {
      clearSqlStorage();
      setEmail(null);
      loggedIn.current = false;
      const l = where.current;
      if (l.pathname !== "/login") {
        const next = encodeURIComponent(l.pathname + l.search);
        nav.current(`/login?next=${next}`, { replace: true });
      }
    });
    // Initial check: its 401 is handled here, and ignored if it arrives
    // after a successful login.
    api
      .get<SessionInfo>("/api/v1/session", { skipUnauthorized: true })
      .then((s) => {
        if (cancelled || loggedIn.current) return;
        api.setCsrf(s.csrfToken);
        loggedIn.current = true;
        setEmail(s.email);
      })
      .catch((err) => {
        if (cancelled || loggedIn.current) return;
        if (err instanceof ApiError && err.status === 401) {
          clearSqlStorage();
          const l = where.current;
          if (l.pathname !== "/login") {
            const next = encodeURIComponent(l.pathname + l.search);
            nav.current(`/login?next=${next}`, { replace: true });
          }
        }
      })
      .finally(() => {
        if (!cancelled) setReady(true);
      });
    return () => {
      cancelled = true;
      api.onUnauthorized(null);
    };
  }, []);

  const login = useCallback(async (mail: string, password: string) => {
    const s = await api.post<SessionInfo>("/api/v1/session", { email: mail, password });
    api.setCsrf(s.csrfToken);
    loggedIn.current = true;
    setEmail(s.email);
  }, []);

  const logout = useCallback(async () => {
    try {
      await api.del("/api/v1/session");
    } finally {
      clearSqlStorage();
      api.setCsrf(null);
      loggedIn.current = false;
      setEmail(null);
      navigate("/login", { replace: true });
    }
  }, [navigate]);

  const value = useMemo(() => ({ email, ready, login, logout }), [email, ready, login, logout]);
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useSession(): SessionValue {
  const v = useContext(Ctx);
  if (!v) throw new Error("useSession outside SessionProvider");
  return v;
}
