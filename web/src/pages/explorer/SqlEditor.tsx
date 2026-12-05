import { memo, useCallback, useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { useLocation, useNavigate, useParams } from "react-router";
import { basicSetup } from "codemirror";
import { EditorSelection, EditorState, Prec, StateEffect, StateField } from "@codemirror/state";
import { Decoration, EditorView, keymap } from "@codemirror/view";
import type { DecorationSet } from "@codemirror/view";
import { syntaxHighlighting } from "@codemirror/language";
import { autocompletion } from "@codemirror/autocomplete";
import { classHighlighter } from "@lezer/highlight";
import { PostgreSQL, sql } from "@codemirror/lang-sql";
import { Bookmark, CircleAlert, CircleCheck, History, LoaderCircle, PanelLeft, PanelLeftClose, Play, Plus, Rows3 } from "lucide-react";
import { api, ApiError } from "../../api";
import { Button, Callout, cn, Dialog, Field, FileTab, FileTabs, Input, moveTabFocus, PageError } from "../../ui";
import { useSession } from "../../session";
import { useServerInfoValue } from "../../layout/serverInfo";
import type { DbCatalog, DbRunResult, DbSqlError } from "../../api-types";
import Results from "./Results";
import HistoryList from "./HistoryList";
import SchemaTree from "./SchemaTree";
import SavedList from "./SavedList";
import Splitter, { SPLIT_ROWS } from "./Splitter";
import { clearHistory, loadHistory, pushHistory, sqlKey, wipeCount } from "./history";
import type { HistoryEntry } from "./history";
import { hasExplicitCommit, isDestructive, utf16Offset } from "./sqlText";
import { sqlCompletion } from "./complete";
import { changeOf, shownIndex } from "./outcome";
import { formatCount } from "./cells";
import { addSaved, changeSaved, closeTab, isDirty, loadSaved, loadSplit, loadTabs, mergeTabs, NAME_MAX, needsConfirm, newTab, parseSaved, parseTabs, ranWith, readTabs, removeSaved, renameSaved, saveSplit, saveTabs, TEXT_MAX } from "./workspace";
import type { Saved, Tabs } from "./workspace";
import { mergeDraft, takeEditorText } from "../structure/openInEditor";

const roleTip =
  "Your queries run under this project's role: the console opens a dedicated connection, then runs SET ROLE. They only have privileges on its database. A RESET ROLE in your text gives no access to any other database.";

// CSP nonce of the response: set by the console in index.html. CodeMirror applies it to
// its <style> tags, which "style-src" refuses without it.
export function readCspNonce(): string {
  return document.querySelector<HTMLMetaElement>('meta[name="csp-nonce"]')?.content ?? "";
}

// The editor fills its area with no frame: focus reads as the focus ring, drawn inside.
export const EDITOR_FOCUS_CLASS = "focus-within:outline-2 focus-within:-outline-offset-2 focus-within:outline-brand";

const SAVE_DELAY_MS = 500;

const aborted = (e: unknown) => (e as Error)?.name === "AbortError";

// Underline of the faulty line: set by the run, cleared as soon as the text changes.
const setErrorLine = StateEffect.define<number | null>();
const errorLine = StateField.define<DecorationSet>({
  create: () => Decoration.none,
  update(deco, tr) {
    if (tr.docChanged) return Decoration.none;
    for (const e of tr.effects) {
      if (e.is(setErrorLine)) {
        deco = e.value === null ? Decoration.none : Decoration.set([Decoration.line({ class: "sql-errline" }).range(e.value)]);
      }
    }
    return deco;
  },
  provide: (f) => EditorView.decorations.from(f),
});

// Replacing a selection with the keyboard lets Chrome put a style="color: ..." on the line,
// which "style-src" refuses (style-src-attr violation reported in the console) and which
// CodeMirror removes right away: no visible effect. We leave it rather than work around
// CodeMirror's input handling (IME, bracket closing, undo grouping).

// "SQL editor" mockup: bg background, line numbers in t4, mono 13 px / 1.75.
// Colors come from the theme tokens (index.css); the syntax ones
// (tok-* classes) are there too, so as not to depend on any inline style.
const theme = EditorView.theme(
  {
    "&": { color: "var(--color-t1)", backgroundColor: "var(--color-bg)", fontSize: "13px", height: "100%" },
    "&.cm-focused": { outline: "none" },
    ".cm-scroller": { fontFamily: "var(--font-mono)", lineHeight: "1.75", paddingTop: "10px" },
    ".cm-content": { caretColor: "var(--color-brand)" },
    ".cm-cursor, .cm-dropCursor": { borderLeftColor: "var(--color-brand)" },
    "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground": { backgroundColor: "var(--color-brand-line)" },
    ".cm-gutters": { backgroundColor: "var(--color-bg)", color: "var(--color-t4)", border: "none" },
    ".cm-lineNumbers .cm-gutterElement": { minWidth: "40px", paddingRight: "14px" },
    ".cm-activeLine": { backgroundColor: "var(--color-surface)" },
    // The faulty line keeps its background even when the cursor is on it (common case).
    ".cm-activeLine.sql-errline": { backgroundColor: "var(--color-err-soft)" },
    ".cm-activeLineGutter": { backgroundColor: "transparent", color: "var(--color-t2)" },
    ".cm-tooltip": { backgroundColor: "var(--color-overlay)", border: "1px solid var(--color-line-2)", borderRadius: "var(--radius-md)", boxShadow: "var(--shadow-pop)", color: "var(--color-t1)" },
    ".cm-tooltip.cm-tooltip-autocomplete > ul": { fontFamily: "var(--font-mono)", fontSize: "12.5px", minWidth: "300px", maxHeight: "16em" },
    ".cm-tooltip.cm-tooltip-autocomplete > ul > li": { padding: "4px 10px", display: "flex", alignItems: "center", gap: "8px" },
    // Chosen suggestion: a tint, no stroke.
    ".cm-tooltip-autocomplete > ul > li[aria-selected]": { backgroundColor: "var(--color-surface-3)", color: "var(--color-t1)" },
    // Kind marker (mockup .ac .k): a letter in a tile, C column, T table, M keyword.
    ".cm-completionIcon": { width: "20px", height: "20px", padding: "0", marginRight: "0", display: "inline-grid", placeItems: "center", borderRadius: "var(--radius-xs)", backgroundColor: "var(--color-surface-2)", color: "var(--color-t2)", fontFamily: "var(--font-mono)", fontSize: "10px", fontWeight: "600", opacity: "1", boxSizing: "border-box" },
    ".cm-completionIcon-property::after": { content: '"C"', color: "var(--syn-sql-num)" },
    ".cm-completionIcon-class::after": { content: '"T"', color: "var(--syn-sql-type)" },
    ".cm-completionIcon-keyword::after": { content: '"M"', color: "var(--color-t3)" },
    ".cm-completionIcon-type::after": { content: '"Y"', color: "var(--syn-sql-type)" },
    ".cm-completionMatchedText": { textDecoration: "none", color: "var(--color-brand)", fontWeight: "500" },
    ".cm-completionDetail": { marginLeft: "auto", paddingLeft: "16px", color: "var(--color-t3)", fontStyle: "normal", fontSize: "11.5px" },
    // Help line under the list (positionInfo), not beside it.
    ".cm-tooltip.cm-completionInfo.sql-ac-doc": {
      top: "100%", left: "-1px", right: "-1px", width: "auto", maxWidth: "none", margin: "0", padding: "7px 10px",
      backgroundColor: "var(--color-bg-alt)", border: "1px solid var(--color-line-2)", borderTop: "1px solid var(--color-line)",
      borderRadius: "0 0 var(--radius-md) var(--radius-md)", boxShadow: "none", color: "var(--color-t2)", fontFamily: "var(--font-sans)", fontSize: "12px",
    },
  },
  { dark: true },
);

// Text sent: the selection if it is not empty, otherwise everything. base: offset
// of this text in the document, to put an error position back.
function toSend(state: EditorState): { text: string; base: number; selection: boolean } {
  const r = state.selection.main;
  if (!r.empty) {
    const text = state.sliceDoc(r.from, r.to);
    if (text.trim() !== "") return { text, base: r.from, selection: true };
  }
  return { text: state.doc.toString(), base: 0, selection: false };
}

// A batch in the simple protocol without a COMMIT that stops is rolled back entirely.
function rollbackNote(text: string): string {
  return hasExplicitCommit(text)
    ? "This batch contains a COMMIT: what precedes it may have been committed. Check the state of your data."
    : "Nothing was committed: the batch stopped before the end and was rolled back entirely.";
}

type Problem = { message: string; detail?: string; hint?: string; code?: string; where?: string; note?: string; stopped?: boolean };
// What a tab's run produced; seq changes on every run (the pane starts from scratch).
// shown: the statement chosen in the pane's selector (otherwise the one from shownIndex).
type Outcome = { run: DbRunResult | null; problem: Problem | null; seq: number; shown?: number };

function problemOf(e: DbSqlError, text: string): Problem {
  return {
    message: e.message,
    detail: e.detail,
    hint: e.hint,
    code: e.code,
    where: e.line ? `Line ${e.line}${e.column ? `, column ${e.column}` : ""}` : undefined,
    note: rollbackNote(text),
  };
}

// Starting tabs: the kept ones, and the text received through "Open in the editor"
// (openInEditor.ts) in a new tab; with 20 tabs open, added under
// the active tab and selected. Computed once.
type Start = { tabs: Tabs; received: boolean; select: { from: number; to: number } | null; full: boolean };
function startOf(owner: string, project: string, state: unknown): Start {
  const tabs = loadTabs(owner, project);
  const text = takeEditorText(state);
  if (text === null) return { tabs, received: false, select: null, full: false };
  const added = newTab(tabs, text);
  if (added) return { tabs: added, received: true, select: null, full: false };
  const cur = tabs.tabs.find((t) => t.id === tabs.active)!;
  const m = mergeDraft(cur.text, text);
  return {
    tabs: { ...tabs, tabs: tabs.tabs.map((t) => (t.id === cur.id ? { ...t, text: m.doc } : t)) },
    received: true,
    select: { from: m.from, to: m.to },
    full: true,
  };
}

const savedFull = "Browser storage is full: the change to the saved queries was not stored.";

const plural = (n: number, one: string, many: string) => `${formatCount(n)} ${n === 1 ? one : many}`;

// The bottom pane does not redraw on every keystroke.
const ResultsPane = memo(function ResultsPane({ outcome, actionsIn, onIndex }: { outcome: Outcome | undefined; actionsIn: HTMLElement | null; onIndex: (i: number) => void }) {
  const problem = outcome?.problem ?? null;
  const run = outcome?.run ?? null;
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-auto">
      {problem && (
        <Callout tone="err" role="alert" className="m-2.5" title={<span className="text-err-text [overflow-wrap:anywhere]">{problem.message}</span>}>
          {(problem.where || problem.detail || problem.hint || problem.note || problem.code) && (
            <span className="mt-1 flex flex-col gap-1 [overflow-wrap:anywhere]">
              {problem.where && <span>{problem.where}</span>}
              {problem.detail && <span className="text-t1">{problem.detail}</span>}
              {problem.hint && <span className="text-t1">{`Hint: ${problem.hint}`}</span>}
              {problem.note && <span className="text-warn">{problem.note}</span>}
              {problem.code && <span className="font-mono text-[12px]">{`SQLSTATE ${problem.code}`}</span>}
            </span>
          )}
        </Callout>
      )}
      {run && run.results.length > 0 && <Results key={outcome!.seq} run={run} actionsIn={actionsIn} index={outcome!.shown} onIndex={onIndex} />}
      {!problem && !run && <p className="m-0 p-3.5 text-t2">Run a query (⌘ ↵ or Ctrl ↵). Its result will appear here.</p>}
    </div>
  );
});

function StatusBar({ outcome, running, cursor, version }: { outcome: Outcome | undefined; running: boolean; cursor: { line: number; col: number }; version: string | null }) {
  const run = outcome?.run ?? null;
  const problem = outcome?.problem ?? null;
  let state: ReactNode = <span className="text-t3">Not run yet</span>;
  if (running) {
    state = <span className="flex items-center gap-1.5 text-t2"><LoaderCircle size={13} aria-hidden="true" className="animate-spin motion-reduce:animate-none" />In progress…</span>;
  } else if (problem?.stopped) {
    state = <span className="flex items-center gap-1.5 text-warn"><CircleAlert size={13} aria-hidden="true" />Stopped</span>;
  } else if (problem) {
    state = <span className="flex items-center gap-1.5 text-err-text"><CircleAlert size={13} aria-hidden="true" />Error</span>;
  } else if (run) {
    state = <span className="flex items-center gap-1.5 text-brand"><CircleCheck size={13} aria-hidden="true" />Executed</span>;
  }
  const at = outcome?.shown ?? (run ? shownIndex(run) : 0);
  const shown = run && !running && run.results.length > 0 ? run.results[Math.min(at, run.results.length - 1)] : null;
  const change = run && !running ? changeOf(run) : null;
  return (
    <footer
      aria-label="Status bar"
      className="flex min-w-0 flex-none flex-wrap items-center gap-x-[18px] gap-y-0.5 border-t border-line bg-bg-alt px-3.5 py-1.5 text-[12px] text-t3"
    >
      <span role="status">{state}</span>
      {shown?.columns && shown.rows && (
        <b className="font-medium text-t1">
          {shown.truncated ? `First ${formatCount(shown.rows.length)} rows` : plural(shown.rows.length, "row", "rows")}
        </b>
      )}
      {run && !running && <b className="font-medium text-t1">{`${formatCount(run.elapsedMs)} ms`}</b>}
      {change && <span>{change}</span>}
      <span className="ml-auto flex gap-[18px]">
        <span>{`line ${cursor.line}, column ${cursor.col}`}</span>
        {version && <span>{`PostgreSQL ${version}`}</span>}
      </span>
    </footer>
  );
}

function Editor({ project, owner }: { project: string; owner: string }) {
  const location = useLocation();
  const navigate = useNavigate();
  const server = useServerInfoValue();
  const [start] = useState(() => startOf(owner, project, location.state));
  const prefix = `/api/v1/projects/${encodeURIComponent(project)}/db`;
  const host = useRef<HTMLDivElement>(null);
  const split = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  // The state of each tab (text, undo, selection), the displayed tab being in the view.
  const states = useRef(new Map<string, EditorState>());
  const ctl = useRef<AbortController | null>(null);
  const run = useRef<() => void>(() => {});
  const saveTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const catRef = useRef<DbCatalog | null>(null);

  const [tabs, setTabs] = useState<Tabs>(start.tabs);
  const tabsRef = useRef(tabs);
  const [saved, setSaved] = useState<Saved[]>(() => loadSaved(owner, project));
  const [sideTab, setSideTab] = useState<"schema" | "saved">("schema");
  // Left bar: collapsed by hand (large screens), opened by "Schema" (under 900 px).
  const [collapsed, setCollapsed] = useState(false);
  const [drawer, setDrawer] = useState(false);
  const [keeping, setKeeping] = useState<{ name: string; error: string | null } | null>(null);
  const [outcomes, setOutcomes] = useState<Record<string, Outcome>>({});
  const [runningTab, setRunningTab] = useState<string | null>(null);
  const [history, setHistory] = useState<HistoryEntry[]>(() => loadHistory(owner, project));
  const [sel, setSel] = useState({ selection: false, destructive: false });
  const [cursor, setCursor] = useState({ line: 1, col: 1 });
  const [cat, setCat] = useState<DbCatalog | null>(null);
  const [catFail, setCatFail] = useState<string | null>(null);
  const [catBusy, setCatBusy] = useState(true);
  const [split_, setSplit] = useState(loadSplit);
  const [pane, setPane] = useState<"results" | "history">("results");
  const [actionsIn, setActionsIn] = useState<HTMLElement | null>(null);
  const [closing, setClosing] = useState<string | null>(null);
  const [notice, setNotice] = useState(start.full ? "20 tabs open: the received text is added under this tab's text. Close a tab to open another." : null);
  // The tabs could not be written (full or blocked storage).
  const [unsaved, setUnsaved] = useState(false);
  const catCtl = useRef<AbortController | null>(null);
  const seq = useRef(0);

  // Two windows on the same database share their tabs (mergeTabs):
  // touched, those changed here since the last write; closed, those closed here.
  const touched = useRef(new Set<string>(start.received ? [start.tabs.active] : []));
  const closed = useRef(new Set<string>());
  // Shows merged tabs (defined further down, once the view is ready).
  const applyTabs = useRef<(t: Tabs) => void>(() => {});
  // The tab whose state is in the view (it may differ for a moment from tabs.active).
  const shownId = useRef(start.tabs.active);

  // Writes the tabs (deferred by 500 ms, or right away), merged with
  // those another window may have written in the meantime.
  const gen = useRef(wipeCount());
  const flush = useCallback(() => {
    if (saveTimer.current) clearTimeout(saveTimer.current);
    saveTimer.current = null;
    if (gen.current !== wipeCount()) return;
    const merged = mergeTabs(tabsRef.current, readTabs(owner, project), touched.current, closed.current);
    if (merged !== tabsRef.current) applyTabs.current(merged);
    const ok = saveTabs(owner, project, merged, gen.current);
    if (ok) {
      touched.current.clear();
      closed.current.clear();
    }
    setUnsaved(!ok);
  }, [owner, project]);
  const commitTabs = useCallback((next: Tabs, now = false) => {
    const cur = tabsRef.current;
    for (const t of next.tabs) if (cur.tabs.find((x) => x.id === t.id) !== t) touched.current.add(t.id);
    for (const t of cur.tabs) {
      if (next.tabs.some((x) => x.id === t.id)) continue;
      closed.current.add(t.id);
      touched.current.delete(t.id);
    }
    tabsRef.current = next;
    setTabs(next);
    if (now) return flush();
    if (saveTimer.current) clearTimeout(saveTimer.current);
    saveTimer.current = setTimeout(flush, SAVE_DELAY_MS);
  }, [flush]);

  // The catalog serves autocomplete and the schema: read on open, then on "Refresh schema".
  const fetchCatalog = useCallback(() => {
    catCtl.current?.abort();
    const c = new AbortController();
    catCtl.current = c;
    api
      .get<DbCatalog>(`${prefix}/catalog`, { signal: c.signal })
      .then((v) => { if (!c.signal.aborted) { catRef.current = v; setCat(v); } })
      .catch((e) => {
        if (aborted(e)) return;
        setCatFail(e instanceof ApiError ? e.message : "Unexpected error.");
      })
      .finally(() => { if (!c.signal.aborted) setCatBusy(false); });
  }, [prefix]);

  useEffect(() => {
    fetchCatalog();
    return () => catCtl.current?.abort();
  }, [fetchCatalog]);

  const reloadCatalog = useCallback(() => {
    setCatBusy(true);
    setCatFail(null);
    fetchCatalog();
  }, [fetchCatalog]);

  const refreshSel = useCallback((s: EditorState) => {
    const x = toSend(s);
    setSel({ selection: x.selection, destructive: isDestructive(x.text) });
    const head = s.selection.main.head;
    const line = s.doc.lineAt(head);
    setCursor({ line: line.number, col: head - line.from + 1 });
  }, []);

  // The CodeMirror state of a tab: each state knows which tab it belongs to.
  const makeState = useCallback((id: string, doc: string, select?: { from: number; to: number } | null) => {
    const nonce = readCspNonce();
    return EditorState.create({
      doc,
      selection: select ? EditorSelection.single(select.from, select.to) : EditorSelection.cursor(doc.length),
      extensions: [
        Prec.highest(keymap.of([
          { key: "Mod-Enter", run: () => { run.current(); return true; } },
          { key: "Ctrl-Enter", run: () => { run.current(); return true; } },
        ])),
        basicSetup,
        sql({ dialect: PostgreSQL, upperCaseKeywords: true }),
        autocompletion({
          override: [sqlCompletion(() => catRef.current)],
          icons: true,
          // The help line goes under the list (theme: .sql-ac-doc).
          positionInfo: () => ({ class: "sql-ac-doc" }),
        }),
        syntaxHighlighting(classHighlighter),
        theme,
        errorLine,
        ...(nonce ? [EditorView.cspNonce.of(nonce)] : []),
        EditorView.contentAttributes.of({ "aria-label": "SQL editor" }),
        EditorView.updateListener.of((u) => {
          if (u.docChanged) {
            const text = u.state.doc.toString();
            const cur = tabsRef.current;
            commitTabs({ ...cur, tabs: cur.tabs.map((t) => (t.id === id ? { ...t, text } : t)) });
          }
          if ((u.docChanged || u.selectionSet) && tabsRef.current.active === id) refreshSel(u.state);
        }),
      ],
    });
  }, [commitTabs, refreshSel]);

  const stateOf = useCallback((id: string) => {
    let s = states.current.get(id);
    if (!s) {
      const t = tabsRef.current.tabs.find((x) => x.id === id);
      const text = t?.text ?? "";
      // The starting selection only holds if the text has not changed elsewhere since.
      const sel0 = id === start.tabs.active && start.select && start.select.to <= text.length ? start.select : null;
      s = makeState(id, text, sel0);
      states.current.set(id, s);
    }
    return s;
  }, [makeState, start]);

  // Tabs merged with those of another window: texts changed
  // elsewhere replace the state of their tab, tabs closed elsewhere
  // disappear. Nothing is written here.
  useEffect(() => {
    applyTabs.current = (merged: Tabs) => {
      const v = view.current;
      const cur = tabsRef.current;
      const was = new Map(cur.tabs.map((t) => [t.id, t]));
      for (const t of merged.tabs) if (was.has(t.id) && was.get(t.id)!.text !== t.text) states.current.delete(t.id);
      for (const t of cur.tabs) if (!merged.tabs.some((x) => x.id === t.id)) states.current.delete(t.id);
      const shown = shownId.current;
      const stay = merged.tabs.find((t) => t.id === shown);
      const rebuilt = !stay || stay.text !== was.get(shown)?.text;
      if (v && !rebuilt) states.current.set(shown, v.state);
      tabsRef.current = merged;
      setTabs(merged);
      if (v && shown === cur.active && (merged.active !== cur.active || rebuilt)) {
        v.setState(stateOf(merged.active));
        shownId.current = merged.active;
        refreshSel(v.state);
      }
    };
  }, [refreshSel, stateOf]);

  // Another window wrote the tabs or the saved queries of this database.
  useEffect(() => {
    const kTabs = sqlKey("tabs", owner, project);
    const kSaved = sqlKey("kept", owner, project);
    const on = (e: StorageEvent) => {
      if (gen.current !== wipeCount()) return;
      if (e.key === kTabs) {
        const theirs = parseTabs(e.newValue);
        if (theirs) applyTabs.current(mergeTabs(tabsRef.current, theirs, touched.current, closed.current));
      } else if (e.key === kSaved) {
        setSaved(parseSaved(e.newValue));
      }
    };
    window.addEventListener("storage", on);
    return () => window.removeEventListener("storage", on);
  }, [owner, project]);

  useEffect(() => {
    const kept = states.current;
    const v = new EditorView({ parent: host.current!, state: stateOf(tabsRef.current.active) });
    shownId.current = tabsRef.current.active;
    view.current = v;
    refreshSel(v.state);
    if (start.received) {
      flush();
      v.focus();
    }
    // Page close: pending tabs are written right away.
    const onHide = () => { if (saveTimer.current) flush(); };
    window.addEventListener("pagehide", onHide);
    window.addEventListener("beforeunload", onHide);
    return () => {
      window.removeEventListener("pagehide", onHide);
      window.removeEventListener("beforeunload", onHide);
      ctl.current?.abort();
      ctl.current = null;
      kept.set(tabsRef.current.active, v.state);
      if (saveTimer.current) flush();
      v.destroy();
      view.current = null;
    };
  }, [flush, refreshSel, start, stateOf]);

  // The received text is taken: the navigation state is cleared, a reload
  // of the page does not add it again.
  useEffect(() => {
    if (start.received) navigate(location.pathname, { replace: true, state: null });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [start]);

  function activate(id: string) {
    const v = view.current;
    const cur = tabsRef.current;
    if (!v || id === cur.active) return;
    states.current.set(cur.active, v.state);
    commitTabs({ ...cur, active: id });
    v.setState(stateOf(id));
    shownId.current = id;
    refreshSel(v.state);
    setNotice(null);
  }

  function addTab() {
    const v = view.current;
    const next = newTab(tabsRef.current);
    if (!v || !next) return;
    states.current.set(tabsRef.current.active, v.state);
    commitTabs(next, true);
    v.setState(stateOf(next.active));
    shownId.current = next.active;
    refreshSel(v.state);
    setNotice(null);
    v.focus();
  }

  function close(id: string) {
    const v = view.current;
    const cur = tabsRef.current;
    if (!v) return;
    if (cur.active === id) states.current.set(id, v.state);
    const next = closeTab(cur, id);
    states.current.delete(id);
    setOutcomes((o) => {
      const rest = { ...o };
      delete rest[id];
      return rest;
    });
    commitTabs(next, true);
    if (next.active !== cur.active || !next.tabs.some((t) => t.id === cur.active)) {
      v.setState(stateOf(next.active));
      shownId.current = next.active;
      refreshSel(v.state);
    }
  }

  function askClose(id: string) {
    const t = tabsRef.current.tabs.find((x) => x.id === id);
    if (!t) return;
    if (needsConfirm(t, saved)) setClosing(id);
    else close(id);
  }

  // Schema: the name goes at the cursor (replaces the selection).
  const insert = useCallback((text: string) => {
    const v = view.current;
    if (!v) return;
    v.dispatch(v.state.replaceSelection(text));
    v.focus();
  }, []);

  // Applied to the re-read list (changeSaved); shown only if it could be
  // written: otherwise the page would not show what a reload will find.
  const storeSaved = useCallback((op: (l: Saved[]) => Saved[] | string) => {
    const r = changeSaved(owner, project, saved, op, gen.current);
    if (typeof r === "string") return;
    if (!r.ok) {
      setNotice(savedFull);
      return;
    }
    setSaved(r.list);
  }, [owner, project, saved]);

  const openSaved = useCallback((q: Saved) => {
    const v = view.current;
    const next = newTab(tabsRef.current, q.text, q.name, true);
    if (!v) return;
    if (!next) {
      setNotice("20 tabs open: close a tab first.");
      return;
    }
    states.current.set(tabsRef.current.active, v.state);
    commitTabs(next, true);
    v.setState(stateOf(next.active));
    shownId.current = next.active;
    refreshSel(v.state);
    setNotice(null);
    v.focus();
  }, [commitTabs, refreshSel, stateOf]);
  const renameQuery = useCallback((id: string, name: string) => storeSaved((l) => renameSaved(l, id, name)), [storeSaved]);
  const removeQuery = useCallback((id: string) => storeSaved((l) => removeSaved(l, id)), [storeSaved]);

  function keep() {
    const v = view.current;
    if (!v || !keeping) return;
    const text = v.state.doc.toString();
    const r = changeSaved(owner, project, saved, (l) => addSaved(l, keeping.name, text, Date.now()), gen.current);
    if (typeof r === "string") {
      setKeeping({ ...keeping, error: r });
      return;
    }
    if (!r.ok) {
      setKeeping({ ...keeping, error: "Browser storage is full: the query could not be saved. Delete some saved queries or free up space." });
      return;
    }
    const list = r.list;
    setSaved(list);
    const cur = tabsRef.current;
    commitTabs({ ...cur, tabs: cur.tabs.map((t) => (t.id === cur.active ? { ...t, title: list[0].name } : t)) }, true);
    setKeeping(null);
  }

  const exec = useCallback(async () => {
    const v = view.current;
    if (!v || ctl.current) return;
    const tabId = tabsRef.current.active;
    const { text, base } = toSend(v.state);
    const n = ++seq.current;
    const put = (o: Omit<Outcome, "seq">) => setOutcomes((all) => ({ ...all, [tabId]: { ...o, seq: n } }));
    // The result or the error must be seen: the pane goes back to Results.
    setPane("results");
    if (text.trim() === "") {
      put({ run: null, problem: { message: "Write a query before running." } });
      return;
    }
    const whole = v.state.doc.toString();
    const g = wipeCount();
    const c = new AbortController();
    ctl.current = c;
    setRunningTab(tabId);
    put({ run: null, problem: null });
    v.dispatch({ effects: setErrorLine.of(null) });
    const cur = tabsRef.current;
    commitTabs({ ...cur, tabs: cur.tabs.map((t) => (t.id === tabId ? ranWith(t, whole) : t)) });
    const record = (ok: boolean, stopped = false) =>
      setHistory(pushHistory(owner, project, { sql: text, at: Date.now(), ok, ...(stopped ? { stopped } : {}) }, g));
    try {
      const res = await api.post<DbRunResult>(`${prefix}/query`, { sql: text }, { signal: c.signal });
      if (ctl.current !== c) return;
      const e = res.error;
      put({ run: res, problem: e ? problemOf(e, text) : null });
      record(e === null);
      // The position holds for the text sent: put back only if the tab's text has not moved.
      const shown = tabsRef.current.active === tabId;
      const st = shown ? v.state : states.current.get(tabId);
      if (e?.line && st && st.sliceDoc(base, base + text.length) === text) {
        const at = Math.min(base + utf16Offset(text, e.line, e.column ?? 1), st.doc.length);
        const spec = { selection: { anchor: at }, effects: [setErrorLine.of(st.doc.lineAt(at).from), EditorView.scrollIntoView(at, { y: "center" })] };
        if (shown) {
          v.dispatch(spec);
          v.focus();
        } else {
          states.current.set(tabId, st.update(spec).state);
        }
      }
    } catch (e) {
      if (ctl.current !== c) return;
      if (aborted(e)) {
        put({ run: null, problem: { message: "Query stopped.", note: rollbackNote(text), stopped: true } });
      } else {
        put({ run: null, problem: { message: e instanceof ApiError ? e.message : "Unexpected error. Reload the page." } });
      }
      // Session expired: storage has just been wiped, we put nothing back.
      if (!(e instanceof ApiError && e.status === 401)) record(false, aborted(e));
    } finally {
      if (ctl.current === c) {
        ctl.current = null;
        setRunningTab(null);
      }
    }
  }, [prefix, owner, project, commitTabs]);
  useEffect(() => { run.current = exec; }, [exec]);

  // History: the query replaces the current tab's text.
  const pick = useCallback((text: string) => {
    const v = view.current;
    if (!v) return;
    v.dispatch({ changes: { from: 0, to: v.state.doc.length, insert: text }, selection: { anchor: text.length } });
    v.focus();
  }, []);
  const clear = useCallback(() => {
    clearHistory(owner, project);
    setHistory([]);
  }, [owner, project]);

  // The statement chosen in the pane is followed by the status bar.
  const pickShown = useCallback((i: number) => {
    const id = tabsRef.current.active;
    setOutcomes((all) => (all[id] ? { ...all, [id]: { ...all[id], shown: i } } : all));
  }, []);

  const active = tabs.tabs.find((t) => t.id === tabs.active) ?? tabs.tabs[0];
  const outcome = outcomes[active.id];
  const running = runningTab !== null;
  const closingTab = tabs.tabs.find((t) => t.id === closing) ?? null;
  const tooLong = active.text.length > TEXT_MAX;

  const untitledTab = /^Untitled \d+$/.test(active.title);
  return (
    <div className="relative flex min-h-full min-[721px]:h-full">
      <aside
        aria-label="Schema and saved queries"
        className={cn(
          "flex w-[260px] flex-none flex-col border-r border-line bg-bg-alt",
          collapsed && "min-[901px]:hidden",
          drawer ? "max-[900px]:absolute max-[900px]:inset-y-0 max-[900px]:left-0 max-[900px]:z-30 max-[900px]:shadow-pop" : "max-[900px]:hidden",
        )}
      >
        <div className="flex h-[38px] flex-none items-center gap-0.5 border-b border-line px-2">
          <div role="tablist" aria-label="Left bar" className="flex items-center gap-0.5" onKeyDown={moveTabFocus}>
            {([["schema", "Schema"], ["saved", "Saved"]] as const).map(([id, label]) => (
              <button
                key={id}
                type="button"
                role="tab"
                id={`sqlside-${id}`}
                aria-selected={sideTab === id}
                aria-controls="sql-side"
                tabIndex={sideTab === id ? 0 : -1}
                onClick={() => setSideTab(id)}
                className="inline-flex h-7 cursor-pointer items-center rounded-sm border-0 bg-transparent px-2.5 text-[12.5px] text-t3 hover:text-t1 aria-selected:bg-surface-2 aria-selected:text-t1 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand"
              >
                {label}
              </button>
            ))}
          </div>
          <span className="flex-1" />
          <button
            type="button"
            aria-label="Collapse the bar"
            title="Collapse the bar"
            onClick={() => { setCollapsed(true); setDrawer(false); }}
            className="grid size-7 cursor-pointer place-items-center rounded-sm border-0 bg-transparent text-t3 hover:bg-surface-2 hover:text-t1 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand"
          >
            <PanelLeftClose size={15} aria-hidden="true" />
          </button>
        </div>
        <div id="sql-side" role="tabpanel" aria-labelledby={`sqlside-${sideTab}`} className="flex min-h-0 flex-1 flex-col">
          {sideTab === "schema" ? (
            <SchemaTree cat={cat} busy={catBusy} failed={catFail !== null} onInsert={insert} onRefresh={reloadCatalog} />
          ) : (
            <SavedList saved={saved} onOpen={openSaved} onRename={renameQuery} onRemove={removeQuery} />
          )}
        </div>
      </aside>
    <div className="flex min-w-0 flex-1 flex-col">
      {/* Tab row and editor bar (mockup .tabs). */}
      <div className="flex min-h-[38px] flex-none flex-wrap items-stretch border-b border-line bg-bg-alt">
        <button
          type="button"
          aria-expanded={collapsed ? false : drawer}
          onClick={() => { setCollapsed(false); setDrawer((d) => !d); }}
          className={cn(
            "flex shrink-0 cursor-pointer items-center gap-1.5 border-0 border-r border-line bg-transparent px-3 text-[12.5px] text-t2 hover:text-t1 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand",
            !collapsed && "min-[901px]:hidden",
          )}
        >
          <PanelLeft size={14} aria-hidden="true" />
          Schema
        </button>
        <FileTabs aria-label="Queries" className="h-auto min-h-[38px] min-w-0 flex-1 border-b-0">
          {tabs.tabs.map((t) => (
            <FileTab
              key={t.id}
              id={`sqltab-${t.id}`}
              controls="sql-editor"
              active={t.id === tabs.active}
              label={t.title}
              closeLabel={`Close ${t.title}`}
              onSelect={() => activate(t.id)}
              onClose={() => askClose(t.id)}
              marker={isDirty(t) ? (
                <>
                  <span aria-hidden="true" className="size-1.5 shrink-0 rounded-full bg-t3" />
                  <span className="sr-only">, modified</span>
                </>
              ) : undefined}
            />
          ))}
        </FileTabs>
        <button
          type="button"
          aria-label="New tab"
          title={tabs.tabs.length >= 20 ? "20 tabs at most: close a tab first" : "New tab"}
          disabled={tabs.tabs.length >= 20}
          onClick={addTab}
          className="grid w-10 shrink-0 cursor-pointer place-items-center border-0 bg-transparent text-t3 hover:text-t1 disabled:cursor-not-allowed disabled:opacity-50 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand"
        >
          <Plus size={14} aria-hidden="true" />
        </button>
        <div className="flex flex-none items-center gap-2.5 px-2.5 py-1">
          {sel.destructive && <span className="text-[12px] font-medium text-warn">Destructive action</span>}
          <span className="cursor-help text-[12px] text-t3" title={roleTip} aria-describedby="xrole-tip">
            as <b className="font-mono font-normal text-t2">{project}</b>
            <span id="xrole-tip" className="sr-only">{roleTip}</span>
          </span>
          <Button size="sm" variant="ghost" onClick={() => setKeeping({ name: untitledTab ? "" : active.title, error: null })}>
            <Bookmark size={13} aria-hidden="true" />
            Save
          </Button>
          <span className="rounded-xs border border-line-2 px-[5px] py-px font-mono text-[11px] text-t3 max-[720px]:hidden" aria-hidden="true">⌘ ↵</span>
          {running ? (
            <Button size="sm" onClick={() => ctl.current?.abort()}>Stop</Button>
          ) : (
            <Button size="sm" variant="primary" aria-keyshortcuts="Control+Enter Meta+Enter" onClick={() => void exec()}>
              <Play size={13} aria-hidden="true" />
              {sel.selection ? "Run selection" : "Run"}
            </Button>
          )}
        </div>
      </div>

      {/* Editor, handle, bottom pane. */}
      <div ref={split} className={cn("flex min-h-0 flex-1 flex-col min-[721px]:grid", SPLIT_ROWS[split_])}>
        <div className="flex min-h-0 flex-col max-[720px]:h-[45vh]">
          {catFail && (
            <PageError className="m-2.5">{`Could not read the schema: ${catFail} Autocomplete for tables and columns is unavailable. Click "Refresh schema" to try again.`}</PageError>
          )}
          {cat?.truncated && <Callout tone="info" className="m-2.5">Your database has more than 2,000 tables. Autocomplete only offers some of them.</Callout>}
          {notice && <Callout tone="info" className="m-2.5">{notice}</Callout>}
          {unsaved && <Callout tone="warn" className="m-2.5">Browser storage is full: these tabs will not be found again after a reload.</Callout>}
          {tooLong && <Callout tone="warn" className="m-2.5">Text too long to keep in full: only the first 50,000 characters will be kept.</Callout>}
          <div
            id="sql-editor"
            role="tabpanel"
            aria-labelledby={`sqltab-${active.id}`}
            className={cn("min-h-0 flex-1 overflow-hidden bg-bg", EDITOR_FOCUS_CLASS)}
            ref={host}
          />
        </div>
        <Splitter
          value={split_}
          container={split}
          onChange={(n, commit) => {
            setSplit(n);
            if (commit) saveSplit(n);
          }}
        />
        <section aria-label="Bottom pane" className="flex min-h-0 flex-col max-[720px]:min-h-[50vh] max-[720px]:border-t max-[720px]:border-line">
          <div className="flex min-h-9 flex-none flex-wrap items-center gap-0.5 border-b border-line px-2.5 py-0.5">
            <div role="tablist" aria-label="Bottom pane" className="flex items-center gap-0.5" onKeyDown={moveTabFocus}>
              {([
                ["results", "Results", Rows3],
                ["history", "History", History],
              ] as const).map(([id, label, Icon]) => (
                <button
                  key={id}
                  type="button"
                  role="tab"
                  id={`sqlpane-${id}`}
                  aria-selected={pane === id}
                  aria-controls="sql-pane"
                  tabIndex={pane === id ? 0 : -1}
                  onClick={() => setPane(id)}
                  className="inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-sm border-0 bg-transparent px-2.5 text-[12.5px] text-t3 hover:text-t1 aria-selected:bg-surface-2 aria-selected:text-t1 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand"
                >
                  <Icon size={14} aria-hidden="true" />
                  {label}
                </button>
              ))}
            </div>
            <span className="flex-1" />
            <div ref={setActionsIn} className={cn("flex items-center", pane !== "results" && "hidden")} />
          </div>
          <div id="sql-pane" role="tabpanel" aria-labelledby={`sqlpane-${pane}`} className="flex min-h-0 flex-1 flex-col">
            {pane === "results" ? (
              <ResultsPane outcome={outcome} actionsIn={actionsIn} onIndex={pickShown} />
            ) : (
              <HistoryList history={history} onPick={pick} onClear={clear} />
            )}
          </div>
        </section>
      </div>

      <StatusBar outcome={outcome} running={running && runningTab === active.id} cursor={cursor} version={server?.postgresVersion ?? null} />
    </div>

      <Dialog
        open={keeping !== null}
        onClose={() => setKeeping(null)}
        title="Save the query"
        description="It joins your saved queries for this database, in the left bar."
        footer={
          <>
            <Button onClick={() => setKeeping(null)}>Cancel</Button>
            <Button variant="primary" type="submit" form="sql-keep">Save</Button>
          </>
        }
      >
        <form id="sql-keep" onSubmit={(e) => { e.preventDefault(); keep(); }}>
          <Field label="Name" error={keeping?.error ?? undefined}>
            <Input autoFocus maxLength={NAME_MAX} value={keeping?.name ?? ""} onChange={(e) => setKeeping((k) => (k ? { name: e.target.value, error: null } : k))} />
          </Field>
        </form>
      </Dialog>

      <Dialog
        open={closingTab !== null}
        onClose={() => setClosing(null)}
        tone="danger"
        title={closingTab ? `Close "${closingTab.title}"?` : ""}
        description="Its text is not in your saved queries: it will be lost."
        footer={
          <>
            <Button onClick={() => setClosing(null)}>Cancel</Button>
            <Button
              variant="danger-solid"
              onClick={() => {
                const id = closing;
                setClosing(null);
                if (id) close(id);
              }}
            >
              Close tab
            </Button>
          </>
        }
      />
    </div>
  );
}

export default function SqlEditor() {
  const { name } = useParams();
  const { email } = useSession();
  if (!name) return null;
  return <Editor key={`${email ?? ""}|${name}`} project={name} owner={email ?? ""} />;
}
