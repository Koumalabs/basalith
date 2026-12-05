import { Fragment, lazy, Suspense, useState, type ReactNode } from "react";
import { ArrowDown, ArrowUp, Search } from "lucide-react";
import type { PeriodQuery } from "../../api-types";
import { formatDay, formatMs } from "../../format";
import { Input, Table, Tabs, Td, Th, cn } from "../../ui";
import CopyButton from "../base/CopyButton";
import { formatSql } from "./formatSql";
import { EMPTY } from "./rows";
import SectionCard from "./SectionCard";
import ShareBar, { formatShare } from "./ShareBar";
import { SQL_BLOCK } from "./sqlFrame";
import { formatInt } from "../../format";

// The SQL parser is heavy: it only loads when a query is opened.
const SqlBlock = lazy(() => import("./SqlBlock"));

// Sortable columns of the table.
export type Column = "query" | "database" | "calls" | "totalMs" | "meanMs" | "maxMs" | "minMs" | "rows" | "cacheHit" | "share";
export type Sort = { col: Column; dir: "asc" | "desc" };
export type Tab = "time" | "frequent" | "slowest";
// View of the table: column sort, SQL filter. The chosen tab is read from the sort.
export type QueryView = { sort: Sort; filter: string };

// Each tab sorts by its column, from the largest value to the smallest.
const TABS: { id: Tab; label: string; col: Column }[] = [
  { id: "time", label: "Most time", col: "totalMs" },
  { id: "frequent", label: "Most frequent", col: "calls" },
  { id: "slowest", label: "Slowest", col: "meanMs" },
];

export const DEFAULT_VIEW: QueryView = { sort: { col: "totalMs", dir: "desc" }, filter: "" };

// Tab of the sort: its column, from largest to smallest; otherwise none.
export function tabOf(sort: Sort): Tab | undefined {
  return sort.dir === "desc" ? TABS.find((t) => t.col === sort.col)?.id : undefined;
}

const NONE = "–";

// Key of a query: its queryid only holds within its database.
export const queryKey = (q: PeriodQuery) => `${q.database ?? ""}|${q.queryId}`;

// Missing or non-numeric measure (missing field, NaN): unknown, never "NaN".
const known = (v: number | null | undefined): number | null => (typeof v === "number" && Number.isFinite(v) ? v : null);

function value(q: PeriodQuery, col: Column): string | number | null {
  switch (col) {
    case "query": return q.query;
    case "database": return q.database ?? null;
    case "calls": return q.calls;
    case "totalMs": return q.totalMs;
    case "meanMs": return q.meanMs;
    case "maxMs": return known(q.maxMs);
    case "minMs": return known(q.minMs);
    case "rows": return q.rows;
    case "cacheHit": return known(q.cacheHit);
    case "share": return q.share;
  }
}

// Queries shown: filtered on the SQL (case-insensitive), then sorted. An
// unknown value goes last, in both directions.
export function displayed(items: PeriodQuery[], view: QueryView): PeriodQuery[] {
  const needle = view.filter.trim().toLowerCase();
  const kept = needle === "" ? items : items.filter((q) => q.query.toLowerCase().includes(needle));
  const sign = view.sort.dir === "asc" ? 1 : -1;
  return [...kept].sort((a, b) => {
    const x = value(a, view.sort.col);
    const y = value(b, view.sort.col);
    if (x === null || y === null) return x === y ? 0 : x === null ? 1 : -1;
    const c = typeof x === "string" && typeof y === "string" ? x.localeCompare(y, "en") : Number(x) - Number(y);
    return sign * c;
  });
}

// "since Nov 12": start day of the extremes, in browser time.
function sinceDay(iso: string): string {
  return `since ${formatDay(iso)}`;
}

const ms = (v: number | null | undefined) => { const k = known(v); return k === null ? NONE : formatMs(k); };
const count = (v: number) => formatInt(v);

// Sortable header: a button in the cell, aria-sort on the cell.
const SORT_BUTTON =
  "inline-flex cursor-pointer items-center gap-1 rounded-xs border-0 bg-transparent p-0 text-[12px] whitespace-nowrap text-inherit hover:text-t1 " +
  "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand";
// Query cell: cut with an ellipsis, the full SQL is under the row.
const QUERY_CELL = "max-w-[420px] max-[1100px]:max-w-[260px]";
const QUERY_BUTTON =
  "block w-full cursor-pointer truncate border-0 bg-transparent p-0 text-left font-mono text-[12px] text-t2 " +
  "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand";
const OPEN_ROW = "[&>td]:bg-surface-2";
const DETAIL = "block font-sans text-[11px] tracking-normal normal-case text-t3";
// Values on one line: the table scrolls rather than cutting "0.5 ms".
const NUM = "whitespace-nowrap";

// Queries of the period as a table: tabs, SQL filter, sortable columns; a
// click on a row shows the full SQL below.
// Opening (`open`, `onOpen`) and view (`view`, `onView`) either controlled or
// left to the table. Each row carries data-query = queryKey.
export default function QueryList({
  id, titleId, title = "Queries", scope, items, others, partial, statsSince = null, showDatabase = false,
  open, onOpen, view: viewProp, onView,
}: {
  id?: string;
  titleId: string;
  title?: string;
  // Scope written at the start of the footer ("From the whole server").
  scope?: string;
  items: PeriodQuery[];
  others: number | null;
  partial: boolean;
  statsSince?: string | null;
  showDatabase?: boolean;
  open?: ReadonlySet<string>;
  onOpen?: (key: string, open: boolean) => void;
  view?: QueryView;
  onView?: (v: QueryView) => void;
}) {
  const [ownView, setOwnView] = useState<QueryView>(DEFAULT_VIEW);
  const view = viewProp ?? ownView;
  const setView = (v: QueryView) => {
    if (onView) onView(v);
    if (!viewProp) setOwnView(v);
  };
  const [own, setOwn] = useState<ReadonlySet<string>>(new Set());
  const opened = open ?? own;
  const toggle = (key: string) => {
    const next = !opened.has(key);
    if (onOpen) onOpen(key, next);
    if (!open) {
      const s = new Set(own);
      if (next) s.add(key);
      else s.delete(key);
      setOwn(s);
    }
  };

  const panelId = `${titleId}-panel`;
  const tabPrefix = `${titleId}-tab`;
  // Extremes not read for all queries (whole server): no columns.
  const extremes = items.some((q) => known(q.maxMs) !== null || known(q.minMs) !== null);
  const since = statsSince ? sinceDay(statsSince) : undefined;
  // Date of the extremes under the title, in small letters, so as not to widen the column.
  const columns: { col: Column; label: string; detail?: string; numeric?: boolean; first?: "asc" }[] = [
    { col: "query", label: "Query", first: "asc" },
    ...(showDatabase ? [{ col: "database" as const, label: "Database", first: "asc" as const }] : []),
    { col: "calls", label: "Calls", numeric: true },
    { col: "totalMs", label: "Total time", numeric: true },
    { col: "meanMs", label: "Mean", numeric: true },
    ...(extremes
      ? [
          { col: "maxMs" as const, label: "Max", detail: since, numeric: true },
          { col: "minMs" as const, label: "Min", detail: since, numeric: true },
        ]
      : []),
    { col: "rows", label: "Rows", numeric: true },
    { col: "cacheHit", label: "Cache", numeric: true },
    { col: "share", label: "Share of time", numeric: true },
  ];

  // First click: from the largest value to the smallest (text, from A to Z);
  // second click on the same column: the reverse order.
  const sortBy = (col: Column, first: "asc" | "desc") => {
    const dir = view.sort.col === col ? (view.sort.dir === "asc" ? "desc" : "asc") : first;
    setView({ ...view, sort: { col, dir } });
  };
  const pickTab = (t: string) => {
    const tab = TABS.find((x) => x.id === t);
    if (tab) setView({ ...view, sort: { col: tab.col, dir: "desc" } });
  };

  const rows = displayed(items, view);
  const tab = tabOf(view.sort);
  const sqlId = (q: PeriodQuery) => `${titleId}-sql-${items.indexOf(q)}`;
  const has = items.length > 0;
  const cells = (q: PeriodQuery): ReactNode[] => [
    ...(showDatabase ? [<Td key="db" className="whitespace-nowrap text-t2">{q.database ?? NONE}</Td>] : []),
    <Td key="calls" numeric className={NUM}>{count(q.calls)}</Td>,
    <Td key="total" numeric className={NUM}>{formatMs(q.totalMs)}</Td>,
    <Td key="mean" numeric className={NUM}>{formatMs(q.meanMs)}</Td>,
    ...(extremes ? [<Td key="max" numeric className={NUM}>{ms(q.maxMs)}</Td>, <Td key="min" numeric className={NUM}>{ms(q.minMs)}</Td>] : []),
    <Td key="rows" numeric className={NUM}>{count(q.rows)}</Td>,
    <Td key="cache" numeric className={NUM}>{known(q.cacheHit) === null ? NONE : formatShare(known(q.cacheHit)!)}</Td>,
    <Td key="share" numeric className={NUM}><ShareBar share={q.share} className="ml-auto w-28" /></Td>,
  ];

  const foot = [
    has ? scope : undefined,
    rows.length > 0 ? "Click a row: the full SQL" : undefined,
    others !== null ? `Other queries: ${formatShare(others)} of the time` : undefined,
    partial ? "Partial measure: queries were evicted from pg_stat_statements." : undefined,
  ].filter((t): t is string => t !== undefined);

  return (
    <SectionCard
      id={id}
      titleId={titleId}
      title={title}
      headerClassName="flex-wrap"
      tools={has && (
        <Tabs
          aria-label="Query view"
          className="ml-3 max-[700px]:ml-0"
          items={TABS}
          value={tab ?? ""}
          onChange={pickTab}
          idPrefix={tabPrefix}
          controls={panelId}
        />
      )}
      aside={has && (
        <Input
          type="search"
          size="sm"
          aria-label="Filter the SQL"
          placeholder="Filter the SQL…"
          value={view.filter}
          onChange={(e) => setView({ ...view, filter: e.target.value })}
          prefix={<Search size={14} aria-hidden="true" />}
          frameClassName="w-[220px] text-left max-[700px]:w-full"
        />
      )}
    >
      {!has ? (
        <p className={EMPTY}>No queries in this period.</p>
      ) : (
        <div id={panelId} role="tabpanel" aria-labelledby={tab ? `${tabPrefix}-${tab}` : undefined}>
          {rows.length === 0 ? (
            <p className={EMPTY}>No queries match.</p>
          ) : (
            // Too many columns for the card: the table scrolls inside the card, not the page.
            <div className="overflow-x-auto">
              <Table className="text-[13px]">
                <thead>
                  <tr>
                    {columns.map((c) => {
                      const on = view.sort.col === c.col;
                      const Arrow = view.sort.dir === "asc" ? ArrowUp : ArrowDown;
                      return (
                        <Th
                          key={c.col}
                          numeric={c.numeric}
                          className="whitespace-nowrap"
                          aria-sort={on ? (view.sort.dir === "asc" ? "ascending" : "descending") : undefined}
                        >
                          <button type="button" className={cn(SORT_BUTTON, on && "text-t1")} onClick={() => sortBy(c.col, c.first ?? "desc")}>
                            {c.label}
                            {on && <Arrow size={12} strokeWidth={1.7} aria-hidden="true" />}
                          </button>
                          {c.detail && <>{" "}<span className={DETAIL}>{c.detail}</span></>}
                        </Th>
                      );
                    })}
                  </tr>
                </thead>
                <tbody>
                  {rows.flatMap((q) => {
                    const key = queryKey(q);
                    const isOpen = opened.has(key);
                    const row = (
                      <tr key={key} data-query={key} className={cn("cursor-pointer", isOpen && OPEN_ROW)} onClick={() => toggle(key)}>
                        <Td className={QUERY_CELL}>
                          {/* A click on the row goes through this button on the keyboard. */}
                          <button type="button" aria-expanded={isOpen} aria-controls={isOpen ? sqlId(q) : undefined} className={QUERY_BUTTON} title={q.query}>
                            <code>{q.query}</code>
                          </button>
                        </Td>
                        {cells(q)}
                      </tr>
                    );
                    if (!isOpen) return [row];
                    return [
                      row,
                      <tr key={`${key}|sql`} id={sqlId(q)} data-sql={key} className={OPEN_ROW}>
                        <Td colSpan={columns.length} className="max-w-0 px-4 pt-1 pb-[18px]">
                          <div className="grid gap-3">
                            <Suspense fallback={<pre className={SQL_BLOCK}>{formatSql(q.query)}</pre>}>
                              <SqlBlock sql={q.query} />
                            </Suspense>
                            <div className="flex gap-2"><CopyButton text={q.query} /></div>
                          </div>
                        </Td>
                      </tr>,
                    ];
                  })}
                </tbody>
              </Table>
            </div>
          )}
        </div>
      )}
      {foot.length > 0 && (
        <p data-foot="" className="m-0 flex flex-wrap gap-x-1.5 border-t border-line px-4 py-2 text-[12px] text-t3">
          {foot.map((t, i) => (
            <Fragment key={t}>
              {i > 0 && <span aria-hidden="true">·</span>}
              <span>{t}</span>
            </Fragment>
          ))}
        </p>
      )}
    </SectionCard>
  );
}
