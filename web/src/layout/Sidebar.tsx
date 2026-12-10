import { useState, type ReactNode } from "react";
import type { LucideIcon } from "lucide-react";
import { Archive, ArrowDownToLine, ArrowLeft, Bell, Boxes, Cable, Database, DatabaseZap, EthernetPort, Globe, HeartPulse, House, LayoutGrid, ListOrdered, Network, PanelLeft, Plug, Plus, Puzzle, ServerCog, Settings, Shapes, SlidersHorizontal, SquareFunction, SquareTerminal, Table2, Users, Zap } from "lucide-react";
import { NavLink, useMatch } from "react-router";
import { useConnect } from "../connect/ConnectContext";
import { useNewDatabase } from "../pages/NewDatabaseContext";
import { causeWord } from "../pages/projects/rank";
import { cn, Dot, Label } from "../ui";
import { STATE, TONE, baseLabel, type BaseItem } from "./BaseSwitcher";
import { useAccountCount } from "./accountCount";
import { useCacheCount } from "./cacheCount";

// `action`: the entry opens something instead of navigating (button, never
// active); `to` stays its address for the page title and the palette.
// `hint`: long name, in a tooltip and (collapsed sidebar) in the aria-label.
export type Entry = { label: string; to: string; icon: LucideIcon; end?: boolean; action?: "connect" | "new-database"; hint?: string };

// A sidebar group. `title` names the list; `shown` also displays it in small
// type above (expanded sidebar). The last group goes at the bottom of the sidebar.
export type Group = { title?: string; shown?: boolean; entries: Entry[] };

// The pages of a database, in groups. The header also takes the title of the
// current page from here. The server pages are outside a database.
export function baseGroups(name: string): Group[] {
  const base = `/projects/${encodeURIComponent(name)}`;
  return [
    {
      entries: [
        { label: "Overview", to: base, icon: House, end: true },
        { label: "Tables", to: `${base}/tables`, icon: Table2 },
        { label: "SQL editor", to: `${base}/sql`, icon: SquareTerminal, end: true },
      ],
    },
    {
      title: "Structure",
      shown: true,
      entries: [
        { label: "Schema", to: `${base}/structure/schema`, icon: Network, end: true },
        { label: "Indexes", to: `${base}/structure/indexes`, icon: ListOrdered, end: true },
        { label: "Functions", to: `${base}/structure/functions`, icon: SquareFunction, end: true },
        { label: "Triggers", to: `${base}/structure/triggers`, icon: Zap, end: true },
        { label: "Types", to: `${base}/structure/types`, icon: Shapes, end: true },
        { label: "Extensions", to: `${base}/structure/extensions`, icon: Puzzle, end: true },
      ],
    },
    {
      title: "Monitor",
      shown: true,
      entries: [
        { label: "Health", to: `${base}/health`, icon: HeartPulse, end: true },
        { label: "Backups", to: `${base}/backups`, icon: Archive, end: true },
      ],
    },
    {
      title: "Access",
      shown: true,
      entries: [
        { label: "Connect", to: `${base}/connect`, icon: Plug, end: true, action: "connect" },
        { label: "Connection pool", to: `${base}/pool`, icon: Cable, end: true },
        { label: "Accounts", to: `${base}/accounts`, icon: Users, end: true },
        { label: "Settings", hint: "Database settings", to: `${base}/settings`, icon: Settings, end: true },
      ],
    },
    {
      entries: [
        { label: "All projects", to: "/", icon: ArrowLeft, end: true },
      ],
    },
  ];
}

// The server pages, each active on its own address only. The page title
// (Shell) and the palette name them by `hint` when there is one.
export const serverGroup: Group = {
  title: "Server",
  entries: [
    { label: "Cache", hint: "Cache (Valkey)", to: "/cache", icon: DatabaseZap, end: true },
    { label: "Server health", to: "/server", icon: HeartPulse, end: true },
    { label: "Modules", to: "/server/modules", icon: Boxes, end: true },
    { label: "Services", to: "/server/services", icon: ServerCog, end: true },
    { label: "Ports", to: "/server/ports", icon: EthernetPort, end: true },
    { label: "Updates", to: "/server/updates", icon: ArrowDownToLine, end: true },
    { label: "Alerts", to: "/server/alerts", icon: Bell, end: true },
    { label: "Configuration", hint: "Server configuration", to: "/server/configuration", icon: SlidersHorizontal, end: true },
    { label: "Domain", hint: "Domain and certificate", to: "/server/domain", icon: Globe, end: true },
  ],
};

// Outside a database: the server pages first, then the list of databases
// (inserted before the last group), "New database" at the bottom.
export const outsideGroups: Group[] = [
  { title: "Server", entries: [{ label: "Home", to: "/", icon: LayoutGrid, end: true }, ...serverGroup.entries] },
  { entries: [{ label: "New database", to: "/new-database", icon: Plus, end: true, action: "new-database" }] },
];

// Badge of an entry: a word or a number, on the right, in the given
// color; `said` is what is read out (accessible name: "Health, slow").
type Mark = { text: string; said: string; className: string };

const LEVEL_TEXT: Record<BaseItem["status"], string> = { healthy: "text-t3", warning: "text-warn", alert: "text-err-text" };

const STORAGE_KEY = "basalith.sidebar";

// localStorage can be unavailable (private browsing, blocked storage):
// the sidebar then stays expanded and the choice is simply not kept.
function readCollapsed(): boolean {
  try {
    return localStorage.getItem(STORAGE_KEY) === "collapsed";
  } catch {
    return false;
  }
}

function writeCollapsed(collapsed: boolean) {
  try {
    localStorage.setItem(STORAGE_KEY, collapsed ? "collapsed" : "expanded");
  } catch {
    // choice not kept, no consequence
  }
}

/** Classes of the active entry: a fill and the light text, never a stroke. */
export const SIDEBAR_ACTIVE_CLASSES = "aria-[current=page]:bg-surface-3 aria-[current=page]:text-t1";

// Sidebar entry (board: `.nav`), link or button. Collapsed sidebar, or
// narrow screen: icon only, centered.
function entryClass(collapsed: boolean): string {
  return cn(
    "flex h-8 w-full min-w-0 cursor-pointer items-center gap-2.5 rounded-sm border-0 bg-transparent px-2.5 text-left whitespace-nowrap text-t2",
    "hover:bg-surface-2 hover:text-t1 focus-visible:-outline-offset-2",
    SIDEBAR_ACTIVE_CLASSES,
    collapsed && "justify-center px-0",
    "max-[720px]:justify-center max-[720px]:px-0",
  );
}

// Visible name of an entry; under 720 px, read out only.
const LABEL = "min-w-0 truncate max-[720px]:sr-only";

// `updates`: number of bell notices to act on, carried by "Updates".
export default function Sidebar({ bases, updates = 0 }: { bases: BaseItem[] | null; updates?: number }) {
  const name = useMatch("/projects/:name/*")?.params.name;
  const [collapsed, setCollapsed] = useState(readCollapsed);
  const groups = name ? baseGroups(name) : outsideGroups;
  const { openConnect } = useConnect();
  const { openNewDatabase } = useNewDatabase();
  const entry = entryClass(collapsed);
  const current = name ? bases?.find((b) => b.name === name) : undefined;
  const accounts = useAccountCount(name);
  const cacheCount = useCacheCount();

  // Current badges: number of cache accesses, notices to act on, database state, number of accounts.
  const marks: Record<string, Mark> = {};
  if (!name && cacheCount !== null) marks["Cache"] = { text: String(cacheCount), said: `${cacheCount} ${cacheCount === 1 ? "access" : "accesses"}`, className: "text-t3" };
  if (!name && updates > 0) marks["Updates"] = { text: String(updates), said: `${updates} to review`, className: "text-warn" };
  if (current && (current.status === "warning" || current.status === "alert")) {
    const word = causeWord(current.statusCause ?? "");
    marks["Health"] = { text: word, said: word, className: LEVEL_TEXT[current.status] };
  }
  if (name && accounts !== null) marks["Accounts"] = { text: String(accounts), said: String(accounts), className: "text-t3" };

  const toggle = () => {
    const next = !collapsed;
    setCollapsed(next);
    writeCollapsed(next);
  };

  const renderEntries = (entries: Entry[]) =>
    entries.map(({ label, to, icon: Icon, end, action, hint }) => {
      const mark = marks[label];
      const a11y = {
        "aria-label": mark ? `${hint ?? label}, ${mark.said}` : collapsed ? (hint ?? label) : undefined,
        title: hint ?? (collapsed ? label : undefined),
      };
      const inner = (
        <>
          <Icon size={16} strokeWidth={1.5} aria-hidden="true" className="shrink-0" />
          {!collapsed && <span className={LABEL}>{label}</span>}
          {!collapsed && mark && (
            <span aria-hidden="true" className={cn("ml-auto shrink-0 text-[11.5px] tabular-nums max-[720px]:hidden", mark.className)}>{mark.text}</span>
          )}
        </>
      );
      return (
        <li key={label}>
          {action ? (
            <button type="button" className={entry} {...a11y} onClick={() => (action === "connect" ? openConnect() : openNewDatabase())}>
              {inner}
            </button>
          ) : (
            <NavLink to={to} end={end} className={entry} {...a11y}>
              {inner}
            </NavLink>
          )}
        </li>
      );
    });

  // Groups separated by a rule; the first has none. A titled group
  // (expanded sidebar, wide screen) has its title in place of the rule.
  const groupClass = (first: boolean) => cn("flex flex-col gap-px", !first && "mt-1.5 border-t border-line pt-1.5");
  const titledClass = "mt-1.5 flex flex-col gap-px max-[720px]:border-t max-[720px]:border-line max-[720px]:pt-1.5";
  const list = "m-0 flex list-none flex-col gap-px p-0";
  const titleClass = "px-2.5 pt-2 pb-1 max-[720px]:hidden";
  const group = (key: string | number, title: string | undefined, shown: boolean, first: boolean, body: ReactNode, extra?: string) => {
    const id = `nav-${String(key)}`;
    const visible = shown && !collapsed;
    return (
      <div key={key} className={cn(visible ? titledClass : groupClass(first), extra)}>
        {visible && <Label as="h3" id={id} dim className={cn("m-0", titleClass)}>{title}</Label>}
        <ul className={list} {...(visible ? { "aria-labelledby": id } : { "aria-label": title })}>{body}</ul>
      </div>
    );
  };

  const head = groups.slice(0, -1);
  const last = groups[groups.length - 1];
  return (
    <aside
      className={cn(
        "flex min-h-0 w-[200px] flex-none flex-col border-r border-line bg-bg-alt p-2",
        collapsed && "w-[50px] px-1.5",
        "max-[720px]:w-[50px] max-[720px]:px-1.5",
      )}
    >
      <nav aria-label="Navigation" className="flex min-h-0 flex-1 flex-col overflow-y-auto">
        {name && !collapsed && (
          <div data-base-head="" className="mb-1.5 flex min-w-0 items-center gap-2.5 border-b border-line px-2.5 pt-1 pb-2.5 max-[720px]:hidden">
            <Dot tone={current ? TONE[current.status] ?? "off" : "off"} />
            <b className="min-w-0 truncate font-mono text-[13px] font-medium">{name}</b>
          </div>
        )}
        {head.map(({ title, shown, entries }, i) => group(i, title, !!shown, i === 0, renderEntries(entries)))}
        {!name && bases && bases.length > 0 && group("bases", "Databases", true, false, (
              bases.map((b) => {
                const hint = b.statusReason ? `${b.name}: ${b.statusReason}` : b.name;
                return (
                  <li key={b.name}>
                    <NavLink to={`/projects/${encodeURIComponent(b.name)}`} className={entry} title={hint}>
                      {collapsed ? (
                        <>
                          <Database size={16} strokeWidth={1.5} aria-hidden="true" className="shrink-0" />
                          <span className="sr-only">{baseLabel(b.name, b.status)}</span>
                        </>
                      ) : (
                        <>
                          <Dot tone={TONE[b.status] ?? "off"} className="mx-1" />
                          <span className={cn(LABEL, "font-mono")}>{b.name}</span>
                          {STATE[b.status] && <span className="sr-only">, {STATE[b.status]}</span>}
                        </>
                      )}
                    </NavLink>
                  </li>
                );
              })
        ), "min-h-0 overflow-y-auto")}
        <div className={cn(groupClass(false), "mt-auto")} data-bottom="">
          <ul className={list} aria-label={last.title}>{renderEntries(last.entries)}</ul>
        </div>
      </nav>
      {/* Foot (board: "Collapse"); under 720 px the sidebar is always icons only. */}
      <button
        type="button"
        className={cn(entry, "mt-1.5 flex-none text-t3 max-[720px]:hidden")}
        aria-label={collapsed ? "Expand the sidebar" : "Collapse the sidebar"}
        title={collapsed ? "Expand the sidebar" : "Collapse the sidebar"}
        onClick={toggle}
      >
        <PanelLeft size={16} strokeWidth={1.5} aria-hidden="true" className="shrink-0" />
        {!collapsed && <span className={LABEL}>Collapse</span>}
      </button>
    </aside>
  );
}
