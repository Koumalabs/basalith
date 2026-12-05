import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { useMatch, useNavigate } from "react-router";
import type { LucideIcon } from "lucide-react";
import { ArrowRight, Database, FileText, Plug, Search, Table2 } from "lucide-react";
import { api } from "../api";
import type { Project } from "../api-types";
import { useTableIndex } from "../pages/explorer/tableIndex";
import { useConnect } from "../connect/ConnectContext";
import { useNewDatabase } from "../pages/NewDatabaseContext";
import { cn, Kbd, menuItemClass } from "../ui";
import { baseGroups, serverGroup } from "./Sidebar";

// `connect`: opens the Connect panel instead of navigating to `to`.
type Item = { id: string; label: string; hint: string; to: string; connect?: boolean; newDatabase?: boolean };

const isMac = typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform ?? "");
export const paletteShortcut = isMac ? "⌘K" : "Ctrl K";

const MAX_EMPTY_TABLES = 50;

export const OPEN_PALETTE_EVENT = "basalith:palette";

// Icon for each kind of result.
const ICON: Record<string, LucideIcon> = { Project: Database, Table: Table2, Page: FileText, Action: ArrowRight };

// Chosen option (keyboard or mouse): a fill and the light text, never a stroke.
// `group`: the hint turns t2 on the chosen option (t3 on surface-3 does not reach 4.5:1).
const OPTION = cn(menuItemClass(), "group aria-selected:bg-surface-3 aria-selected:text-t1");

// Old words of a server page: Health was called "Server status".
const OLD_WORDS: Record<string, string[]> = { "/server": ["status"] };

// Server pages, the same list as the sidebar, under their long name;
// also found by "server" and by their old words.
const SERVER_PAGES = serverGroup.entries.map(({ label, hint, to }) => {
  const name = hint ?? label;
  return { id: `server-${to}`, label: name, to, words: [name, "server", ...(OLD_WORDS[to] ?? [])].map((w) => w.toLowerCase()) };
});

export default function CommandPalette() {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [projects, setProjects] = useState<Project[]>([]);
  const [active, setActive] = useState(0);
  const { openNewDatabase } = useNewDatabase();
  const navigate = useNavigate();
  const { openConnect } = useConnect();
  const current = useMatch("/projects/:name/*")?.params.name;
  const loadedTables = useTableIndex(current);
  const origin = useRef<HTMLElement | null>(null);
  const input = useRef<HTMLInputElement>(null);
  const uid = useId();

  const openRef = useRef(false);

  const show = useCallback(() => {
    if (openRef.current) return;
    openRef.current = true;
    origin.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setQuery("");
    setActive(0);
    setOpen(true);
  }, []);
  const close = useCallback(() => {
    openRef.current = false;
    setOpen(false);
  }, []);

  // Return the focus in a single place, whatever the way of closing.
  const wasOpen = useRef(false);
  useEffect(() => {
    if (wasOpen.current && !open && origin.current?.isConnected) origin.current.focus();
    wasOpen.current = open;
  }, [open]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        show();
      }
    };
    document.addEventListener("keydown", onKey);
    document.addEventListener(OPEN_PALETTE_EVENT, show);
    return () => {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener(OPEN_PALETTE_EVENT, show);
    };
  }, [show]);

  // One request per opening, no timer.
  useEffect(() => {
    if (!open) return;
    const ctl = new AbortController();
    api
      .get<{ projects: Project[] }>("/api/v1/projects", { signal: ctl.signal })
      .then((r) => setProjects(r.projects))
      .catch(() => {
        if (!ctl.signal.aborted) setProjects([]);
      });
    return () => ctl.abort();
  }, [open]);

  useEffect(() => {
    if (open) input.current?.focus();
  }, [open]);

  const items = useMemo<Item[]>(() => {
    const q = query.trim().toLowerCase();
    const list: Item[] = projects
      .filter((p) => p.name.toLowerCase().includes(q))
      .map((p) => ({ id: `p-${p.name}`, label: p.name, hint: "Project", to: `/projects/${encodeURIComponent(p.name)}` }));
    if (current) {
      // The pages of the database, with the same list as the sidebar.
      const prefix = `/projects/${encodeURIComponent(current)}`;
      for (const { label, to, action } of baseGroups(current).flatMap((g) => g.entries)) {
        if (!to.startsWith(prefix)) continue;
        const full = `${label} of ${current}`;
        if (!full.toLowerCase().includes(q)) continue;
        list.push({ id: `b-${to}`, label: full, hint: action ? "Action" : "Page", to, connect: action === "connect" });
      }
      const base = `/projects/${encodeURIComponent(current)}/tables`;
      let shown = 0;
      for (const { schema, table } of loadedTables) {
        const label = `${schema}.${table.name}`;
        if (!label.toLowerCase().includes(q)) continue;
        if (q === "" && shown >= MAX_EMPTY_TABLES) break;
        shown++;
        list.push({ id: `t-${encodeURIComponent(JSON.stringify([schema, table.name]))}`, label, hint: "Table", to: `${base}/${encodeURIComponent(schema)}/${encodeURIComponent(table.name)}` });
      }
    }
    if ("new database".includes(q)) {
      list.push({ id: "new", label: "New database", hint: "Action", to: "/new-database", newDatabase: true });
    }
    for (const page of SERVER_PAGES) {
      if (page.words.some((w) => w.includes(q))) list.push({ id: page.id, label: page.label, hint: "Page", to: page.to });
    }
    return list;
  }, [projects, query, current, loadedTables]);

  if (!open) return null;

  const idx = Math.min(active, Math.max(items.length - 1, 0));
  const choose = (it: Item) => {
    close();
    if (it.connect) openConnect();
    else if (it.newDatabase) openNewDatabase();
    else navigate(it.to);
  };
  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === "Escape") {
      e.preventDefault();
      close();
    } else if (e.key === "ArrowDown") {
      e.preventDefault();
      setActive(Math.max(Math.min(idx + 1, items.length - 1), 0));
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setActive(Math.max(idx - 1, 0));
    } else if (e.key === "Enter") {
      e.preventDefault();
      if (items[idx]) choose(items[idx]);
    } else if (e.key === "Tab") {
      // The field is the only focusable element: the focus stays trapped.
      e.preventDefault();
      input.current?.focus();
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center bg-veil pt-[14vh]"
      onMouseDown={(e) => e.target === e.currentTarget && close()}
    >
      <div
        className="w-[560px] max-w-[calc(100%-32px)] overflow-hidden rounded-lg border border-line-2 bg-overlay text-t1 shadow-dlg"
        role="dialog"
        aria-modal="true"
        aria-labelledby={`${uid}-t`}
        onKeyDown={onKeyDown}
        onMouseDown={(e) => e.target !== input.current && e.preventDefault()}
      >
        <label id={`${uid}-t`} htmlFor={`${uid}-i`} className="sr-only">Search for a project or an action</label>
        <div className="flex h-12 items-center gap-2.5 border-b border-line px-4">
          <Search size={16} strokeWidth={1.5} aria-hidden="true" className="shrink-0 text-t3" />
          {/* The field always has the focus: no ring. */}
          <input
            id={`${uid}-i`}
            ref={input}
            className="min-w-0 flex-1 border-0 bg-transparent text-[15px] text-t1 placeholder:text-t3 focus-visible:outline-none"
            role="combobox"
            aria-expanded="true"
            aria-controls={`${uid}-l`}
            aria-activedescendant={items[idx] ? `${uid}-${items[idx].id}` : undefined}
            aria-autocomplete="list"
            placeholder="Search…"
            autoComplete="off"
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setActive(0);
            }}
          />
          <span aria-hidden="true" className="shrink-0"><Kbd>Esc</Kbd></span>
        </div>
        <ul id={`${uid}-l`} role="listbox" aria-label="Results" className="m-0 max-h-[320px] list-none overflow-auto p-1.5">
          {items.map((it, i) => {
            const Icon = it.connect ? Plug : (ICON[it.hint] ?? FileText);
            return (
              <li
                key={it.id}
                id={`${uid}-${it.id}`}
                role="option"
                aria-selected={i === idx}
                className={OPTION}
                onMouseMove={() => setActive(i)}
                onClick={() => choose(it)}
              >
                <Icon size={16} strokeWidth={1.5} aria-hidden="true" />
                <span className="min-w-0 truncate">{it.label}</span>
                <span data-hint="" className="ml-auto pl-3 text-[12px] text-t3 group-aria-selected:text-t2">{it.hint}</span>
              </li>
            );
          })}
        </ul>
        {items.length === 0 && <p className="m-0 px-4 pb-3 text-t2">No results.</p>}
        <div className="flex gap-3.5 border-t border-line px-3.5 py-2 text-[12px] text-t3">
          <span>↑↓ navigate</span>
          <span>↵ open</span>
          <span>Esc close</span>
        </div>
      </div>
    </div>
  );
}
