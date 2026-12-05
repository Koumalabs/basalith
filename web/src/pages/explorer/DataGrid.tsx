import { useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import type { KeyboardEvent } from "react";
import { getCoreRowModel, useReactTable } from "@tanstack/react-table";
import type { ColumnDef } from "@tanstack/react-table";
import { useVirtualizer } from "@tanstack/react-virtual";
import { ArrowDown, ArrowUp, ChevronLeft, ChevronRight, KeyRound, Link as LinkIcon, Maximize2, RefreshCw } from "lucide-react";
import { useLocation, useNavigate } from "react-router";
import { api, ApiError } from "../../api";
import type { DbColumn, DbDeleteResponse, DbRowResponse, DbRowsQuery, DbRowsResult, DbValue } from "../../api-types";
import { useCopy } from "../../useCopy";
import type { StructureState } from "./useStructure";
import { Button, Callout, Checkbox, cn, PageError, Select } from "../../ui";
import Cell, { CELL } from "./Cell";
import type { Editing } from "./Cell";
import ColumnMenu from "./ColumnMenu";
import RowPanel from "./RowPanel";
import SelectionBar, { ConfirmDelete } from "./SelectionBar";
import Toolbar from "./Toolbar";
import type { Sort } from "./Toolbar";
import { columnMeta, fkLabel, footerText, formatCount, hasNext, isReadOnlyKind, linkedFilter, readOnlyBanner, rowKey } from "./cells";
import type { FkTarget, Filter } from "./cells";
import { csvFileName, download, toCSV, toJSONRows } from "./csv";
import { readFullRow } from "./fullRow";
import { initialWidth } from "./widths";

// "Data grid" board: 32 px rows (34 px header).
const ROW_H = 32;
const CHECK_W = 40;
const NO_ROWS: (string | null)[][] = [];
const PAGE_SIZES = [50, 100, 500];
const MENU_W = 220; // width of the column menu (CSS min-width + margin)

type Props = {
  project: string;
  schema: string;
  table: string;
  kind?: string;
  // Structure shared with the Structure and Indexes tabs: a single read per table.
  structure: StructureState;
  // Called after a successful write (edit, insert, delete): pins the tab.
  onChange?: () => void;
  // Footer of the view (Tables): the pagination is rendered there, next to the
  // Data / Structure / Indexes switch, to have a single footer. null: not mounted yet.
  // Absent: the grid draws its own footer.
  footer?: HTMLElement | null;
};

// Grid: 34 px headers in bg-alt, then the rows; widths in CSS variables.
const ROW = "grid w-(--total) grid-cols-(--cols)";

type Problem = { text: string; gone: boolean };
// Side panel: new row (empty or duplicated) or reading a row.
// n changes on every opening: the panel starts from scratch (fields, focus).
type Panel = { mode: "insert" | "view"; initial?: Record<string, DbValue>; note?: string | null; n: number };

// New result: the reading panel is stale, the insert one stays.
const closeView = (p: Panel | null) => (p?.mode === "view" ? null : p);

const cutNote = "Values that are too long are cut to 10 KB here. Read them in full in the SQL editor.";

// An input field keeps its shortcuts (⌘I does not open the panel from a cell editor).
function typing(t: EventTarget): boolean {
  if (t instanceof HTMLTextAreaElement || t instanceof HTMLSelectElement) return true;
  if (t instanceof HTMLInputElement) return !["checkbox", "radio", "button"].includes(t.type);
  return t instanceof HTMLElement && t.isContentEditable;
}

const aborted = (e: unknown) => (e as Error)?.name === "AbortError";
const problem = (e: unknown): Problem => ({
  text: e instanceof ApiError ? e.message : "Unexpected error. Reload the page.",
  gone: e instanceof ApiError && e.status === 409 && e.code === "row_gone",
});

export default function DataGrid({ project, schema, table, kind, structure: structState, onChange, footer }: Props) {
  const { data: structure, error: structFail, reload: reloadStructure } = structState;
  const enc = encodeURIComponent(project);
  const base = `/api/v1/projects/${enc}/db/tables/${encodeURIComponent(schema)}/${encodeURIComponent(table)}`;

  const location = useLocation();
  const navigate = useNavigate();
  // Filter brought by the arrow button of another grid: applied from the first request.
  const incoming = linkedFilter(location.state);
  const [filters, setFilters] = useState<Filter[]>(() => (incoming ? [incoming] : []));
  const [seenNav, setSeenNav] = useState<string | null>(incoming ? location.key : null);
  const [sort, setSort] = useState<Sort[]>([]);
  const [limit, setLimit] = useState(100);
  const [offset, setOffset] = useState(0);
  // Foreign key to the same table: the grid stays mounted, we apply the filter here.
  if (incoming && location.key !== seenNav) {
    setSeenNav(location.key);
    setFilters([incoming]);
    setOffset(0);
  }
  const [addFilter, setAddFilter] = useState<{ column: string; n: number } | null>(null);
  const [tick, setTick] = useState(0);
  const [result, setResult] = useState<DbRowsResult | null>(null);
  const [loading, setLoading] = useState(true);
  const [fail, setFail] = useState<Problem | null>(null);
  const [selected, setSelected] = useState<Set<number>>(new Set());
  const [editing, setEditing] = useState<Editing | null>(null);
  const [pending, setPending] = useState<{ r: number; c: number } | null>(null);
  const [panel, setPanel] = useState<Panel | null>(null);
  const [insertBusy, setInsertBusy] = useState(false);
  const [insertFail, setInsertFail] = useState<string | null>(null);
  const [rowBusy, setRowBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const { state: copied, copy } = useCopy();
  const [confirmDel, setConfirmDel] = useState(false);
  const [delBusy, setDelBusy] = useState(false);
  const [cur, setCur] = useState({ r: 0, c: 0 });
  const scroller = useRef<HTMLDivElement>(null);
  // Number of the displayed result: changes on every request sent or received, so as
  // not to apply the response of a write to a result that has become another.
  const ver = useRef(0);
  const wantFocus = useRef(false);
  const panelSeq = useRef(0);
  // Insert panel whose input has changed: it is not replaced without warning.
  const dirty = useRef(false);
  const [nudge, setNudge] = useState(0);
  // Synchronous guard: two quick clicks do not start two inserts.
  const inserting = useRef(false);

  // Once applied, the filter leaves the history: a reload does not reapply an
  // invisible filter (it stays active and visible in "Filter").
  useEffect(() => {
    if (!linkedFilter(location.state)) return;
    navigate({ pathname: location.pathname, search: location.search, hash: location.hash }, { replace: true, state: null });
  }, [location, navigate]);

  const refresh = () => {
    setTick((n) => n + 1);
    reloadStructure();
  };

  // One request per user action; the last one wins (the others are canceled).
  useEffect(() => {
    const ctl = new AbortController();
    ver.current++;
    setLoading(true);
    const body: DbRowsQuery = { limit, offset };
    if (filters.length > 0) body.filters = filters;
    if (sort.length > 0) body.sort = sort;
    api
      .post<DbRowsResult>(`${base}/rows/query`, body, { signal: ctl.signal })
      .then((r) => {
        if (ctl.signal.aborted) return;
        ver.current++;
        setResult(r);
        // A row read in the panel comes from the old result: it closes.
        // An insert panel stays (its input does not depend on the result).
        setPanel(closeView);
        setSelected(new Set());
        setEditing(null);
        setFail(null);
        setNotice(null);
        setLoading(false);
      })
      .catch((e) => {
        if (ctl.signal.aborted || aborted(e)) return;
        setFail(problem(e));
        setLoading(false);
      });
    return () => ctl.abort();
  }, [base, filters, sort, limit, offset, tick]);

  // Starting widths computed once per set of columns (not on every page),
  // from the first 50 values already loaded.
  const sig = result ? result.columns.map((c) => `${c.name}:${c.type}`).join("\n") : "";
  const [sized, setSized] = useState<{ sig: string; widths: number[] }>({ sig: "", widths: [] });
  if (result && sig !== sized.sig) {
    setSized({ sig, widths: result.columns.map((c, i) => initialWidth(c.type, result.rows.slice(0, 50).map((row) => row[i]), c.name)) });
  }
  const columns = useMemo<ColumnDef<(string | null)[]>[]>(
    () =>
      (result?.columns ?? []).map((c, i) => ({
        id: c.name,
        accessorFn: (row) => row[i],
        header: c.name,
        size: sized.widths[i] ?? 160,
        minSize: 60,
      })),
    [result?.columns, sized.widths],
  );
  const rows = result?.rows ?? NO_ROWS;
  // TanStack Table returns functions that cannot be memoized: the compiler skips this component, with no consequence here.
  // eslint-disable-next-line react-hooks/incompatible-library
  const rt = useReactTable({ data: rows, columns, getCoreRowModel: getCoreRowModel(), columnResizeMode: "onChange" });
  const headers = rt.getHeaderGroups()[0]?.headers ?? [];

  const readOnly = !result || isReadOnlyKind(kind) || result.key.length === 0;
  const banner = result ? readOnlyBanner(kind, result.key) : null;

  const virt = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scroller.current,
    estimateSize: () => ROW_H,
    overscan: 8,
  });

  // Row number column: just wide enough for the largest number on the page.
  // Plus the room for the "open the row" button.
  const numW = Math.max(60, String(offset + rows.length).length * 8 + 40);
  const widths = headers.map((h) => `${h.getSize()}px`);
  const cols = `${readOnly ? "" : `${CHECK_W}px `}${numW}px ${widths.join(" ")}`;
  const total = headers.reduce((n, h) => n + h.getSize(), (readOnly ? 0 : CHECK_W) + numW);
  const metas = (result?.columns ?? []).map((c) => columnMeta(structure, c.name));

  const follow = (fk: FkTarget, value: string) =>
    navigate(`/projects/${enc}/tables/${encodeURIComponent(fk.schema)}/${encodeURIComponent(fk.table)}`, {
      state: { filter: { column: fk.column, op: "eq", value } },
    });

  function sortBy(name: string, desc: boolean) {
    setSort([{ column: name, desc }]);
    setOffset(0);
  }

  function toggleSort(name: string, additive: boolean) {
    const cur = sort.find((s) => s.column === name);
    const next: Sort | null = !cur ? { column: name, desc: false } : !cur.desc ? { column: name, desc: true } : null;
    let out: Sort[];
    if (additive) out = cur ? sort.flatMap((s) => (s.column !== name ? [s] : next ? [next] : [])) : [...sort, next!];
    else out = next ? [next] : [];
    setSort(out);
    setOffset(0);
  }

  async function save(r: number, c: number, value: string | null) {
    if (!result) return;
    const k = rowKey(result, r);
    if (!k) return;
    wantFocus.current = true;
    if (value === result.rows[r][c]) {
      setEditing(null);
      return;
    }
    const sent = ver.current;
    setPending({ r, c });
    setEditing(null);
    setFail(null);
    try {
      const res = await api.patch<DbRowResponse>(`${base}/rows`, { key: k, set: { [result.columns[c].name]: value } });
      onChange?.();
      // The result has changed (page, filter, sort, refresh): it already comes from the server.
      if (ver.current !== sent) return;
      // Postgres rounds on write (numeric(p,s), timestamp(p)): we show what the database kept.
      // The row is found by its key, not by its position.
      setResult((old) => {
        if (!old) return old;
        const at = old.rows.findIndex((_, i) => {
          const ok = rowKey(old, i);
          return ok !== null && Object.keys(k).every((n) => ok[n] === k[n]);
        });
        if (at < 0) return old;
        // The row's cut flags follow the returned row (the server cuts it like a page).
        const cut = res.truncated?.some(Boolean) ? res.truncated : undefined;
        const truncated = old.truncated || cut ? old.rows.map((_, i) => (i === at ? cut ?? [] : old.truncated?.[i] ?? [])) : undefined;
        return { ...old, rows: old.rows.map((row, i) => (i === at ? res.row : row)), truncated };
      });
      setPanel(closeView);
    } catch (e) {
      setFail(problem(e));
      // The input is not lost: the editor reopens with the typed text.
      if (ver.current === sent) {
        wantFocus.current = false;
        setEditing({ r, c, value });
      }
    } finally {
      setPending(null);
    }
  }

  const canInsert = !readOnly && structure !== null && !insertBusy && !rowBusy;

  // True if an input in progress prevents replacing the panel (the panel says so).
  function keepsPanel(): boolean {
    if (panel?.mode !== "insert" || !dirty.current) return false;
    setNudge((k) => k + 1);
    return true;
  }

  function openPanel(p: Omit<Panel, "n">) {
    if (keepsPanel()) return;
    dirty.current = false;
    setNudge(0);
    setInsertFail(null);
    setPanel({ ...p, n: ++panelSeq.current });
  }

  function closePanel() {
    dirty.current = false;
    setNudge(0);
    setPanel(null);
    wantFocus.current = true;
  }

  async function insert(values: Record<string, DbValue>, again: boolean) {
    if (inserting.current || !panel) return;
    const n = panel.n;
    inserting.current = true;
    setInsertBusy(true);
    setInsertFail(null);
    try {
      await api.post<DbRowResponse>(`${base}/rows`, { values });
      onChange?.();
      // The structure does not change: only the rows are re-read.
      setTick((t) => t + 1);
      // "Save and new": an empty panel, still open.
      setPanel((p) => {
        if (p?.n !== n) return p;
        dirty.current = false;
        return again ? { mode: "insert", n: ++panelSeq.current } : null;
      });
      setNudge(0);
    } catch (e) {
      setInsertFail(problem(e).text);
    } finally {
      inserting.current = false;
      setInsertBusy(false);
    }
  }

  // Row r with its full values: re-read by its key if a cell is cut.
  // null: read impossible (error shown) or result changed in the meantime.
  async function fullRow(r: number): Promise<{ row: (string | null)[]; cut: boolean } | null> {
    if (!result) return null;
    const row = result.rows[r];
    const k = rowKey(result, r);
    if (!result.truncated?.[r]?.some(Boolean)) return { row, cut: false };
    if (!k) return { row, cut: true };
    const sent = ver.current;
    setRowBusy(true);
    setFail(null);
    try {
      const full = await readFullRow(project, schema, table, result.columns.map((c) => c.name), k);
      return ver.current === sent ? { row: full, cut: false } : null;
    } catch (e) {
      setFail(problem(e));
      return null;
    } finally {
      setRowBusy(false);
    }
  }

  // Duplicate: primary key, identity and generated columns set to "default", the rest copied.
  async function duplicate() {
    const [r] = [...selected];
    if (r === undefined || !result || !structure || !canInsert || keepsPanel()) return;
    const got = await fullRow(r);
    if (!got) return;
    const initial: Record<string, DbValue> = {};
    for (const c of structure.columns) {
      const i = result.columns.findIndex((x) => x.name === c.name);
      if (structure.primaryKey.includes(c.name) || c.identity !== "" || c.generated !== "") initial[c.name] = { default: true };
      else if (i >= 0) initial[c.name] = got.row[i];
    }
    openPanel({ mode: "insert", initial });
  }

  async function openRow(r: number) {
    if (!result || insertBusy || rowBusy || keepsPanel()) return;
    const names = result.columns.map((c) => c.name);
    const got = await fullRow(r);
    if (!got) return;
    openPanel({ mode: "view", initial: Object.fromEntries(names.map((n, i) => [n, got.row[i]])), note: got.cut ? cutNote : null });
  }

  const hasCut = (rs: number[]) => rs.some((r) => result?.truncated?.[r]?.some(Boolean));

  function exportCSV() {
    if (!result) return;
    download(csvFileName(table), toCSV(result.columns.map((c) => c.name), rows));
    setNotice(hasCut(rows.map((_, r) => r)) ? `Export done. ${cutNote}` : null);
  }

  function copyJSON() {
    if (!result) return;
    const picked = [...selected].sort((a, b) => a - b);
    void copy(toJSONRows(result.columns.map((c) => c.name), picked.map((r) => rows[r])));
    setNotice(hasCut(picked) ? `JSON copied. ${cutNote}` : null);
  }

  const markDirty = (d: boolean) => {
    dirty.current = d;
  };

  // ⌘I / Ctrl+I from the grid (outside an input field): new row.
  function gridKeys(e: KeyboardEvent<HTMLDivElement>) {
    if (!(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey || e.key.toLowerCase() !== "i" || typing(e.target)) return;
    if (!canInsert) return;
    e.preventDefault();
    openPanel({ mode: "insert" });
  }

  async function remove() {
    if (!result) return;
    const keys = [...selected].map((r) => rowKey(result, r)).filter((k): k is Record<string, string> => k !== null);
    setDelBusy(true);
    try {
      await api.del<DbDeleteResponse>(`${base}/rows`, { keys });
      setConfirmDel(false);
      onChange?.();
      // The last page is empty: we go back to the last non-empty page.
      if (offset > 0 && selected.size >= rows.length) setOffset(Math.max(0, offset - limit));
      else refresh();
    } catch (e) {
      setConfirmDel(false);
      setFail(problem(e));
    } finally {
      setDelBusy(false);
    }
  }

  // Gives focus back to the requested cell once it is in the DOM (virtualized row included).
  useEffect(() => {
    if (!wantFocus.current || editing) return;
    const el = scroller.current?.querySelector<HTMLElement>(`[data-cell="${cur.r}:${cur.c}"]`);
    if (el) {
      wantFocus.current = false;
      el.focus();
    }
  });

  function nav(key: string, r: number, c: number): boolean {
    const maxR = rows.length - 1;
    const maxC = headers.length - 1;
    let nr = r;
    let nc = c;
    switch (key) {
      case "ArrowUp": nr = Math.max(0, r - 1); break;
      case "ArrowDown": nr = Math.min(maxR, r + 1); break;
      case "ArrowLeft": nc = Math.max(0, c - 1); break;
      case "ArrowRight": nc = Math.min(maxC, c + 1); break;
      case "Home": nc = 0; break;
      case "End": nc = maxC; break;
      default: return false;
    }
    wantFocus.current = true;
    setCur({ r: nr, c: nc });
    virt.scrollToIndex(nr);
    return true;
  }

  function resizeBy(id: string, delta: number) {
    rt.setColumnSizing((old) => {
      const h = headers.find((x) => x.id === id);
      const now = old[id] ?? h?.getSize() ?? 160;
      return { ...old, [id]: Math.max(60, now + delta) };
    });
  }

  const selectable = (r: number) => !readOnly && result !== null && rowKey(result, r) !== null;
  const allOn = rows.length > 0 && rows.every((_, r) => !selectable(r) || selected.has(r));

  const canNext = !loading && result !== null && (result.pageTruncated || hasNext(offset, rows.length, limit, result.total, result.totalExact));
  // Footer (board .gfoot): selection, row count, then rows per page and pages.
  const foot = (
    <>
      {selected.size > 0 && (
        <SelectionBar
          count={selected.size}
          busy={delBusy || rowBusy}
          copied={copied}
          onDuplicate={duplicate}
          onCopyJSON={copyJSON}
          onDelete={() => setConfirmDel(true)}
        />
      )}
      <span className="text-[12px] whitespace-nowrap text-t2" title={result ? totalHint(result) : undefined}>
        {result ? footerText(offset, rows.length, result.total, result.totalExact) : ""}
      </span>
      <span className="flex-1" />
      <label className="flex items-center gap-1.5 text-[12px] whitespace-nowrap text-t3">
        Rows per page
        <Select
          size="sm"
          value={limit}
          onChange={(e) => {
            setLimit(Number(e.target.value));
            setOffset(0);
          }}
        >
          {PAGE_SIZES.map((n) => (
            <option key={n} value={n}>{formatCount(n)}</option>
          ))}
        </Select>
      </label>
      <Button size="sm" icon aria-label="Previous" title="Previous page" disabled={offset === 0 || loading} onClick={() => setOffset(Math.max(0, offset - limit))}>
        <ChevronLeft size={14} aria-hidden="true" />
      </Button>
      <Button size="sm" icon aria-label="Next" title="Next page" disabled={!canNext} onClick={() => setOffset(offset + rows.length)}>
        <ChevronRight size={14} aria-hidden="true" />
      </Button>
    </>
  );

  const messages = structFail || banner || notice || fail;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* Board frame (.grid): toolbar, messages, rows. Without overflow-hidden,
          so that the filters panel overflows the frame. */}
      <div className="flex min-h-0 flex-1 flex-col rounded-md border border-line-2 bg-bg">
        <div className="rounded-t-md border-b border-line bg-bg-alt px-2.5 py-2">
          <Toolbar
            columns={(result?.columns ?? []).map((c) => c.name)}
            filters={filters}
            addFilter={addFilter}
            onFilters={(f) => { setFilters(f); setOffset(0); }}
            sort={sort}
            onSort={(s) => { setSort(s); setOffset(0); }}
            loading={loading}
            onRefresh={refresh}
            canExport={result !== null}
            onExport={exportCSV}
            insert={readOnly ? null : { disabled: !canInsert, canDuplicate: selected.size === 1, onNew: () => openPanel({ mode: "insert" }), onDuplicate: duplicate }}
          />
        </div>

        {messages && (
          <div className="flex flex-col gap-2 border-b border-line px-2.5 py-2">
            {structFail && <PageError>{`${structure ? "Structure not refreshed" : "Could not read the structure"}: ${structFail} Click "Refresh" to try again.`}</PageError>}
            {banner && <Callout tone="info" role="note">{banner}</Callout>}
            {notice && <Callout tone="info" role="note">{notice}</Callout>}
            {fail && (
              <PageError className="items-center">
                <span className="flex flex-wrap items-center gap-2.5">
                  {fail.text}
                  {fail.gone && (
                    <Button size="sm" onClick={refresh}>
                      <RefreshCw size={14} aria-hidden="true" />
                      Refresh
                    </Button>
                  )}
                </span>
              </PageError>
            )}
          </div>
        )}

        <div className="min-h-[120px] flex-1 overflow-auto rounded-b-md" ref={scroller} aria-busy={loading} onKeyDown={gridKeys}>
          {result && (
            <div
              className="w-(--total) min-w-full"
              role="grid"
              aria-label={`Data of ${table}`}
              aria-multiselectable={readOnly ? undefined : true}
              aria-rowcount={rows.length + 1}
              aria-colcount={headers.length + 1 + (readOnly ? 0 : 1)}
              ref={(el) => {
                if (!el) return;
                el.style.setProperty("--cols", cols);
                el.style.setProperty("--total", `${total}px`);
                el.style.setProperty("--body-h", `${virt.getTotalSize()}px`);
              }}
            >
              <div className={cn(ROW, "sticky top-0 z-4 h-[34px] border-b border-line-2 bg-bg-alt")} role="row">
                {!readOnly && (
                  <div className={cn(CELL, "justify-center p-0")} role="columnheader">
                    <Checkbox
                      aria-label="Select all"
                      checked={allOn}
                      indeterminate={!allOn && selected.size > 0}
                      onChange={(e) => setSelected(e.target.checked ? new Set(rows.flatMap((_, r) => (selectable(r) ? [r] : []))) : new Set())}
                    />
                  </div>
                )}
                <div className={cn(CELL, "justify-end")} role="columnheader">
                  <span className="sr-only">N°</span>
                </div>
                {headers.map((h, i) => {
                  const col = result.columns[i];
                  const meta = metas[i];
                  const si = sort.findIndex((s) => s.column === col.name);
                  const dir = si < 0 ? undefined : sort[si].desc ? "descending" : "ascending";
                  const Arrow = dir === "descending" ? ArrowDown : ArrowUp;
                  // Right edge of the column: near the left edge, the menu opens to the right (otherwise it would be cut).
                  const right = headers.slice(0, i + 1).reduce((n, x) => n + x.getSize(), (readOnly ? 0 : CHECK_W) + numW);
                  return (
                    <div className={cn(CELL, "relative p-0")} role="columnheader" key={h.id} aria-sort={dir ?? "none"}>
                      <button
                        type="button"
                        className="flex h-full min-w-0 flex-1 cursor-pointer items-center gap-1.5 border-0 bg-transparent py-0 pr-1 pl-2.5 text-left text-t1 focus-visible:-outline-offset-2"
                        onClick={(e) => toggleSort(col.name, e.shiftKey)}
                        title="Click: sort. Shift-click: add to the sort."
                      >
                        {meta.pk && (
                          <span className="inline-flex flex-none items-center text-pk" title="Primary key" role="img" aria-label="Primary key">
                            <KeyRound size={14} />
                          </span>
                        )}
                        {meta.fk && (
                          <span className="inline-flex flex-none items-center text-t2" title={`Foreign key to ${fkLabel(meta.fk)}`} role="img" aria-label={`Foreign key to ${fkLabel(meta.fk)}`}>
                            <LinkIcon size={14} />
                          </span>
                        )}
                        {/* The name comes before the type: the type shrinks (and is cut) first. */}
                        <span className="min-w-0 shrink truncate font-medium">{col.name}</span>
                        <span className="min-w-0 shrink-[1000] truncate font-mono text-[11px] text-t3" title={col.type}>{col.type}</span>
                        {dir && (
                          <span className="inline-flex flex-none items-center gap-px text-[12px] text-t1" aria-hidden="true">
                            <Arrow size={13} />
                            {sort.length > 1 ? si + 1 : ""}
                          </span>
                        )}
                      </button>
                      <ColumnMenu
                        name={col.name}
                        toRight={right < MENU_W}
                        onSort={(desc) => sortBy(col.name, desc)}
                        onFilter={() => setAddFilter((a) => ({ column: col.name, n: (a?.n ?? 0) + 1 }))}
                      />
                      <div
                        className={cn(
                          "absolute inset-y-0 -right-[3px] z-1 w-[7px] cursor-col-resize touch-none hover:bg-line-3",
                          "focus-visible:bg-line-3 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand",
                          h.column.getIsResizing() && "bg-line-3",
                        )}
                        role="separator"
                        aria-orientation="vertical"
                        aria-label={`Width of ${col.name}`}
                        aria-valuenow={h.getSize()}
                        tabIndex={0}
                        onKeyDown={(e) => {
                          if (e.key === "ArrowLeft" || e.key === "ArrowRight") {
                            e.preventDefault();
                            resizeBy(h.id, e.key === "ArrowRight" ? 10 : -10);
                          }
                        }}
                        onMouseDown={h.getResizeHandler()}
                        onTouchStart={h.getResizeHandler()}
                      />
                    </div>
                  );
                })}
              </div>
              <div className="relative h-(--body-h)">
                {virt.getVirtualItems().map((v) => {
                  const r = v.index;
                  const row = rows[r];
                  const key = rowKey(result, r);
                  return (
                    <div
                      // Selected row: surface-2 background, no stroke.
                      className={cn(
                        ROW,
                        "group/row absolute top-0 left-0 h-8 border-b border-line transition-colors duration-100 hover:bg-surface",
                        "aria-selected:bg-surface-2 aria-selected:hover:bg-surface-2",
                        // Each row (transform) is a stacking context: the one being edited goes
                        // above the next ones, so the overflowing input area stays visible,
                        // and under the sticky header (z-4) and its column menu.
                        "has-data-[state=editing]:z-3",
                      )}
                      role="row"
                      aria-rowindex={r + 2}
                      aria-selected={selectable(r) ? selected.has(r) : undefined}
                      key={key ? JSON.stringify(key) : `i${offset + r}`}
                      ref={(el) => {
                        if (el) el.style.transform = `translateY(${v.start}px)`;
                      }}
                    >
                      {!readOnly && (
                        <div className={cn(CELL, "justify-center p-0")} role="gridcell">
                          <Checkbox
                            aria-label={`Select row ${offset + r + 1}`}
                            disabled={!selectable(r)}
                            checked={selected.has(r)}
                            onChange={(e) =>
                              setSelected((s) => {
                                const n = new Set(s);
                                if (e.target.checked) n.add(r);
                                else n.delete(r);
                                return n;
                              })
                            }
                          />
                        </div>
                      )}
                      {/* Row numbers: position in the result, neither sortable nor selectable. */}
                      <div className={cn(CELL, "justify-end text-[12px] text-t3 tabular-nums select-none")} role="rowheader">
                        <button
                          type="button"
                          className="mr-auto inline-flex cursor-pointer rounded-xs border-0 bg-transparent p-0.5 text-t2 opacity-0 group-hover/row:opacity-100 hover:bg-surface-3 hover:text-t1 focus-visible:opacity-100"
                          tabIndex={-1}
                          aria-label={`Open row ${offset + r + 1}`}
                          title="Open the row (Space from a cell)"
                          disabled={rowBusy}
                          onClick={() => openRow(r)}
                        >
                          <Maximize2 size={13} />
                        </button>
                        {formatCount(offset + r + 1)}
                      </div>
                      {row.map((val, c) => (
                        <Cell
                          key={c}
                          value={val}
                          type={result.columns[c].type}
                          name={result.columns[c].name}
                          fk={metas[c]?.fk ?? null}
                          onFollow={follow}
                          truncated={result.truncated?.[r]?.[c] === true}
                          editable={result.columns[c].editable && key !== null && !(pending?.r === r && pending.c === c)}
                          pending={pending?.r === r && pending.c === c}
                          pos={`${r}:${c}`}
                          tabbable={cur.r === r && cur.c === c}
                          onFocusCell={() => setCur({ r, c })}
                          onNav={(k) => nav(k, r, c)}
                          editor={editing?.r === r && editing.c === c ? editing : null}
                          onEdit={() => !pending && setEditing({ r, c, value: val })}
                          onDraft={(value) => setEditing((e) => (e ? { ...e, value } : e))}
                          onCommit={(value) => save(r, c, value)}
                          onCancel={() => {
                            wantFocus.current = true;
                            setEditing(null);
                          }}
                          onOpen={() => openRow(r)}
                        />
                      ))}
                    </div>
                  );
                })}
              </div>
            </div>
          )}
          {!result && loading && <p className="m-0 p-3 text-t2">Loading…</p>}
        </div>
        {result?.pageTruncated && (
          <div className="border-t border-line px-2.5 py-2">
            <Callout tone="info">{`Page cut to ${formatCount(rows.length)} ${rows.length === 1 ? "row" : "rows"}: it exceeds 5 MB. Reduce the number of rows per page or filter the table.`}</Callout>
          </div>
        )}
      </div>

      {footer === undefined ? (
        <div className="flex min-h-10 flex-none flex-wrap items-center gap-2 py-1">{foot}</div>
      ) : (
        footer && createPortal(foot, footer)
      )}

      {panel && (panel.mode === "view" || structure) && (
        <RowPanel
          key={panel.n}
          table={table}
          columns={panel.mode === "view" ? viewColumns(result, structure?.columns) : structure!.columns}
          initial={panel.initial}
          mode={panel.mode}
          note={panel.note}
          error={panel.mode === "insert" ? insertFail : null}
          busy={panel.mode === "insert" && insertBusy}
          onSubmit={insert}
          onClose={closePanel}
          onDirty={markDirty}
          nudge={nudge}
        />
      )}
      {confirmDel && (
        <ConfirmDelete table={table} count={selected.size} busy={delBusy} onConfirm={remove} onClose={() => setConfirmDel(false)} />
      )}
    </div>
  );
}

function totalHint(r: DbRowsResult): string | undefined {
  if (r.total < 0) return "Total unknown: counting timed out. Narrow it down with a filter.";
  if (!r.totalExact) return "Postgres estimate: the exact total is not counted on a big table.";
  return undefined;
}

// Columns of the row read: those of the result, with their description when the structure is read.
function viewColumns(r: DbRowsResult | null, st: DbColumn[] | undefined): DbColumn[] {
  return (r?.columns ?? []).map(
    (c) => st?.find((x) => x.name === c.name) ?? { name: c.name, type: c.type, nullable: true, default: null, comment: null, identity: "", generated: "", expression: null },
  );
}
