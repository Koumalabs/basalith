import { useEffect, useRef, useState } from "react";
import { LogOut, Plug, Search, Server } from "lucide-react";
import { Link, Navigate, Outlet, useLocation, useMatch } from "react-router";
import { api } from "../api";
import type { ServerInfo } from "../api-types";
import { LEVELS, TONES } from "../pages/status/levels";
import { useSession } from "../session";
import { ConnectProvider, useConnect } from "../connect/ConnectContext";
import { NewDatabaseProvider } from "../pages/NewDatabaseContext";
import { Button, cn, Dot, Kbd, menuItemClass, menuPanelClass } from "../ui";
import BaseSwitcher, { CRUMB } from "./BaseSwitcher";
import CommandPalette, { OPEN_PALETTE_EVENT, paletteShortcut } from "./CommandPalette";
import Sidebar, { baseGroups, serverGroup } from "./Sidebar";
import Notifications from "./Notifications";
import SecurityLine from "./SecurityLine";
import { useNotices } from "./useNotices";
import { useBaseList } from "./baseList";
import { ServerStatusProvider, useServerStatus } from "./serverStatus";
import { ServerInfoContext } from "./serverInfo";
import { cacheCountPublished, readCacheCount } from "./cacheCount";

// Initials of the session address: before the @, the first letter of
// each piece (separated by . - _ +), two at most.
export function initials(email: string): string {
  const local = email.split("@")[0] ?? "";
  return local
    .split(/[._+-]+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((w) => w[0].toUpperCase())
    .join("");
}

// Title of the current page, shown at the end of the breadcrumb; nothing for a
// home page (the database name is in the switcher).
function pageTitle(pathname: string, name: string | undefined): string | null {
  if (!name) {
    const page = serverGroup.entries.find((p) => p.to === pathname);
    if (page) return page.hint ?? page.label;
    if (pathname.startsWith("/server/")) return "Server";
    return null;
  }
  // The pages specific to the database (not the home page, nor the global links).
  const base = `/projects/${encodeURIComponent(name)}`;
  const pages = baseGroups(name).flatMap((g) => g.entries).filter((p) => p.to.startsWith(`${base}/`));
  const hit = pages.find((p) => pathname === p.to || (!p.end && pathname.startsWith(`${p.to}/`)));
  return hit?.label ?? null;
}

function AccountMenu() {
  const { email, logout } = useSession();
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const close = (e: MouseEvent) => {
      if (!box.current?.contains(e.target as Node)) setOpen(false);
    };
    const esc = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    document.addEventListener("mousedown", close);
    document.addEventListener("keydown", esc);
    return () => {
      document.removeEventListener("mousedown", close);
      document.removeEventListener("keydown", esc);
    };
  }, [open]);
  return (
    <div className="relative shrink-0" ref={box}>
      <button
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={`Account, ${email ?? ""}`}
        className="grid size-[30px] cursor-pointer place-items-center rounded-full border-0 bg-surface-3 text-[12px] font-semibold text-t2 hover:text-t1 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand"
        onClick={() => setOpen((o) => !o)}
      >
        {initials(email ?? "")}
      </button>
      {open && (
        <div role="menu" className={cn(menuPanelClass, "absolute top-[calc(100%+4px)] right-0 z-50 min-w-[200px] text-t1")}>
          <div className="px-2 py-1.5 text-[12px] text-t2 wrap-anywhere">{email}</div>
          <button type="button" role="menuitem" className={menuItemClass()} onClick={() => void logout()}>
            <LogOut size={16} strokeWidth={1.5} aria-hidden="true" />
            Sign out
          </button>
        </div>
      )}
    </div>
  );
}

// Server record, read once per session (changing a module
// restarts the console): the server name in the breadcrumb and the notice
// about disabled backups.
function useServerInfo(): ServerInfo | null {
  const [info, setInfo] = useState<ServerInfo | null>(null);
  useEffect(() => {
    const ctrl = new AbortController();
    api.get<ServerInfo>("/api/v1/server", { signal: ctrl.signal })
      .then(setInfo)
      .catch(() => {});
    return () => ctrl.abort();
  }, []);
  return info;
}

// Number of cache accesses for the sidebar: one read per session, then the
// Cache page publishes it again after each of its reads. Never polled.
// On the Cache page, the page's own read gives it: the shell waits, and reads
// once on leaving only if nothing was published (page read aborted early).
// Not aborted: the result goes to the shared count, harmless after an unmount,
// and StrictMode's second run of the effect then reads nothing more.
function useCacheCountRead(pathname: string) {
  const done = useRef(false);
  useEffect(() => {
    if (done.current || pathname === "/cache") return;
    done.current = true;
    if (!cacheCountPublished()) void readCacheCount();
  }, [pathname]);
}

function ConnectButton() {
  const { openConnect } = useConnect();
  return (
    <Button size="sm" aria-label="Connect" className="ml-1.5 shrink-0" onClick={() => openConnect()}>
      <Plug size={16} strokeWidth={1.5} aria-hidden="true" />
      <span className="max-[720px]:sr-only">Connect</span>
    </Button>
  );
}

// Search (board: `.searchbtn`): opens the palette.
function SearchButton() {
  return (
    <button
      type="button"
      aria-label="Search or act"
      className={cn(
        "inline-flex h-7 min-w-[190px] shrink-0 cursor-pointer items-center gap-2 rounded-sm border border-line-2 bg-surface pr-2 pl-2.5 text-t3",
        "hover:border-line-3 hover:text-t2",
        "max-[720px]:min-w-0 max-[720px]:px-1.5",
      )}
      onClick={() => document.dispatchEvent(new Event(OPEN_PALETTE_EVENT))}
    >
      <Search size={16} strokeWidth={1.5} aria-hidden="true" className="shrink-0" />
      <span className="max-[720px]:sr-only">Search or act</span>
      <Kbd className="ml-auto max-[720px]:hidden">{paletteShortcut}</Kbd>
    </button>
  );
}

function Slash({ className }: { className?: string }) {
  return <span aria-hidden="true" className={cn("shrink-0 text-[16px] text-line-3", className)}>/</span>;
}

// Dot of the server state, in front of its name; the server icon while it is unknown.
// Under 720 px, it disappears and stays in the link's accessible name.
// It takes the place of the server icon (mockup).
function ServerMark() {
  const level = useServerStatus()?.verdict?.level;
  if (!level || !(level in LEVELS)) return <Server size={16} strokeWidth={1.5} aria-hidden="true" className="shrink-0 text-t3" />;
  // Under 720 px, the server name is hidden: the icon comes back, the dot is still read.
  return (
    <>
      <Server size={16} strokeWidth={1.5} aria-hidden="true" className="shrink-0 text-t3 min-[721px]:hidden" />
      <Dot tone={TONES[level]} label={`Server status: ${LEVELS[level]}`} className="max-[720px]:sr-only" />
    </>
  );
}

// The shell of an open session: header, sidebar, content. The server
// status is read by the page on Home and on Server health, which
// publish it; elsewhere, by the shell.
function Frame() {
  const { pathname } = useLocation();
  return (
    <ServerStatusProvider enabled={pathname !== "/" && pathname !== "/server"}>
      <FrameBody />
    </ServerStatusProvider>
  );
}

function FrameBody() {
  const { pathname } = useLocation();
  const name = useMatch("/projects/:name/*")?.params.name;
  // One read for the sidebar ("Databases" list) and the switcher (status dot).
  const { bases, failed } = useBaseList(name);
  const server = useServerInfo();
  useCacheCountRead(pathname);
  const title = pageTitle(pathname, name);
  // The notices (updates, disabled backups): in the bell, and the due
  // security notice in one line under the header. No banner in the page anymore.
  const { notices, dismissInfo } = useNotices(server?.backupsEnabled === false, server?.diskPercent ?? null);
  // The explorer follows the board ("Shell"): its secondary panel touches the sidebar, no margin.
  // The schema map and the SQL editor too: they fill the whole surface.
  const inTables = useMatch("/projects/:name/tables/*") !== null;
  const inPlan = useMatch("/projects/:name/structure/schema") !== null;
  const inSql = useMatch("/projects/:name/sql") !== null;
  const flush = inTables || inPlan || inSql;
  return (
    <div className="flex h-full flex-col text-[13px] text-t1">
      <header className="flex h-11 flex-none items-center gap-2 border-b border-line bg-bg-alt px-3 max-[720px]:gap-1.5 max-[720px]:px-2.5">
        <Link to="/" className="flex shrink-0 items-center gap-2 rounded-sm" aria-label="Basalith, home">
          <img src={`${import.meta.env.BASE_URL}logo.svg`} alt="" width={28} height={20} />
          <b className="font-semibold max-[720px]:hidden">Basalith</b>
        </Link>
        <Slash />
        {/* A single server: a link, no switcher. */}
        <Link to="/server" className={cn(CRUMB, "shrink")} data-crumb="">
          <ServerMark />
          <span className="min-w-0 truncate max-[720px]:sr-only">{server?.publicHost || "Server"}</span>
        </Link>
        {name && (
          <>
            <Slash />
            <BaseSwitcher name={name} bases={bases} failed={failed} />
          </>
        )}
        {title && (
          <>
            <Slash className="max-[720px]:hidden" />
            <span data-page-title="" className="min-w-0 truncate text-t2 max-[720px]:hidden">{title}</span>
          </>
        )}
        {name && <ConnectButton />}
        <span className="flex-1" />
        <SearchButton />
        <Notifications notices={notices} onDismissInfo={dismissInfo} />
        <AccountMenu />
      </header>
      <SecurityLine notice={notices.find((n) => n.kind === "security")} />
      <div className="flex min-h-0 flex-1">
        <Sidebar bases={bases} updates={notices.filter((n) => n.actionable).length} />
        <main
          className={cn(
            "min-w-0 flex-1 overflow-auto",
            flush ? "flex flex-col" : "px-10 py-7 max-[720px]:px-4 max-[720px]:py-5",
          )}
        >
          <ServerInfoContext.Provider value={server}>
            {flush ? (
              <div className="min-h-0 flex-1">
                <Outlet />
              </div>
            ) : (
              <Outlet />
            )}
          </ServerInfoContext.Provider>
        </main>
      </div>
      <CommandPalette />
    </div>
  );
}

export default function Shell() {
  const { email, ready } = useSession();
  const { pathname, search } = useLocation();
  if (!ready) return null;
  if (!email) {
    return <Navigate to={`/login?next=${encodeURIComponent(pathname + search)}`} replace />;
  }
  return (
    <ConnectProvider>
      <NewDatabaseProvider>
        <Frame />
      </NewDatabaseProvider>
    </ConnectProvider>
  );
}
