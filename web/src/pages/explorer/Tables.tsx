import { useCallback, useEffect, useId, useState } from "react";
import { Table2 } from "lucide-react";
import { cn, Empty, FileTab, FileTabs, moveTabFocus } from "../../ui";
import { Link, useLocation, useNavigate, useParams } from "react-router";
import { api, ApiError } from "../../api";
import type { DbSchemasResponse, DbTable, DbTablesResponse } from "../../api-types";
import DataGrid from "./DataGrid";
import Indexes from "./Indexes";
import Structure from "./Structure";
import { useStructure } from "./useStructure";
import TableList from "./TableList";
import { linkedFilter } from "./cells";
import { clearTableIndex, setTableIndex } from "./tableIndex";
import { closeTab, loadTabs, openPreview, pinTab, saveTabs, sameTab, tabKey } from "./tabs";
import type { ExplorerTab } from "./tabs";

const SUBTABS = ["Data", "Structure", "Indexes"] as const;
type Sub = (typeof SUBTABS)[number];

// Options of the segmented control (board .seg): the active one reads by its background, no stroke.
const SEG = cn(
  "h-6 cursor-pointer rounded-xs border-0 bg-transparent px-2.5 text-[12px] text-t2 hover:text-t1",
  "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand",
  "aria-selected:bg-surface-3 aria-selected:text-t1",
);
const PANE = "min-h-0 flex-1 overflow-auto px-4 py-3";

const msg = (e: unknown) => (e instanceof ApiError ? e.message : "Unexpected error. Reload the page.");

type ViewProps = {
  uid: string;
  project: string;
  schema: string;
  table: string;
  kind?: string;
  sub: Sub;
  onSub: (s: Sub) => void;
  onChange: () => void;
};

// View of a table: the structure is read once and shared by the three sub-tabs.
// The three panels stay mounted (hidden), so every aria-controls targets an existing panel.
function TableView({ uid, project, schema, table, kind, sub, onSub, onChange }: ViewProps) {
  const base = `/api/v1/projects/${encodeURIComponent(project)}/db/tables/${encodeURIComponent(schema)}/${encodeURIComponent(table)}`;
  const structure = useStructure(base);
  // Slot for the grid pagination in the footer (portal): a single footer.
  const [slot, setSlot] = useState<HTMLElement | null>(null);
  return (
    <>
      {/* View footer ("Data grid" board, .gfoot): Data / Structure / Indexes switch,
          drawn as a segmented control, with the earlier tab semantics, then the count and
          the grid pagination. Before the panels in the DOM (reading order), at the bottom of
          the screen (order-last); the switch on the left, outside the row panel. */}
      <div className="order-last flex min-h-10 flex-none flex-wrap items-center justify-start gap-x-3 gap-y-1 border-t border-line bg-bg-alt px-3 py-1">
        <div
          role="tablist"
          aria-label="Table view"
          className="inline-flex gap-0.5 rounded-sm border border-line-2 bg-bg-alt p-0.5"
          onKeyDown={moveTabFocus}
        >
          {SUBTABS.map((s) => (
            <button
              key={s}
              type="button"
              role="tab"
              id={`${uid}-sub-${s}`}
              aria-selected={s === sub}
              aria-controls={`${uid}-subpanel-${s}`}
              tabIndex={s === sub ? 0 : -1}
              className={SEG}
              onClick={() => onSub(s)}
            >
              {s}
            </button>
          ))}
        </div>
        {/* Filled by DataGrid; hidden outside "Data", like the grid. */}
        <div ref={setSlot} className="flex min-w-0 flex-1 items-center gap-2" hidden={sub !== "Data"} />
      </div>
      {/* The grid stays mounted (hidden) outside "Data": filters, sort and page are kept, with no new request. */}
      <div role="tabpanel" id={`${uid}-subpanel-Data`} aria-labelledby={`${uid}-sub-Data`} className="flex min-h-0 flex-1 flex-col px-4 py-3" hidden={sub !== "Data"}>
        <DataGrid project={project} schema={schema} table={table} kind={kind} structure={structure} onChange={onChange} footer={slot} />
      </div>
      <div role="tabpanel" id={`${uid}-subpanel-Structure`} aria-labelledby={`${uid}-sub-Structure`} className={PANE} hidden={sub !== "Structure"}>
        <Structure project={project} schema={schema} table={table} state={structure} />
      </div>
      <div role="tabpanel" id={`${uid}-subpanel-Indexes`} aria-labelledby={`${uid}-sub-Indexes`} className={PANE} hidden={sub !== "Indexes"}>
        <Indexes state={structure} />
      </div>
    </>
  );
}

function Explorer({ name }: { name: string }) {
  const { schema: paramSchema, table: paramTable } = useParams();
  const navigate = useNavigate();
  const location = useLocation();
  const uid = useId();
  const enc = encodeURIComponent(name);
  const base = `/projects/${enc}/tables`;

  const [schema, setSchema] = useState(paramSchema ?? "public");
  const [schemas, setSchemas] = useState<string[]>([]);
  const [schemasCut, setSchemasCut] = useState(false);
  const [tables, setTables] = useState<DbTable[] | null>(null);
  const [tablesCut, setTablesCut] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [reload, setReload] = useState(0);
  const [tabs, setTabs] = useState<ExplorerTab[]>(() => loadTabs(name));
  const [subs, setSubs] = useState<Record<string, Sub>>({});

  // The URL names the active table: we open it as a preview when the URL changes
  // (state adjusted during render, not in an effect).
  const urlKey = paramSchema && paramTable ? tabKey({ schema: paramSchema, table: paramTable }) : null;
  const [seenKey, setSeenKey] = useState<string | null>(null);
  if (urlKey !== seenKey) {
    setSeenKey(urlKey);
    if (paramSchema && paramTable) {
      setTabs((t) => openPreview(t, { schema: paramSchema, table: paramTable }));
      // The selector and the list follow the URL's schema.
      if (paramSchema !== schema) {
        setSchema(paramSchema);
        setTables(null);
        setError(null);
      }
    }
  }

  // Arrival through the arrow button of a foreign key: the grid (which applies the filter) is shown,
  // even if the table was left on "Structure" or "Indexes".
  const [seenNav, setSeenNav] = useState<string | null>(null);
  if (urlKey && linkedFilter(location.state) && location.key !== seenNav) {
    setSeenNav(location.key);
    setSubs((m) => (m[urlKey] && m[urlKey] !== "Data" ? { ...m, [urlKey]: "Data" } : m));
  }

  useEffect(() => saveTabs(name, tabs), [name, tabs]);

  // One request on open: the schemas.
  useEffect(() => {
    const ctl = new AbortController();
    api
      .get<DbSchemasResponse>(`/api/v1/projects/${enc}/db/schemas`, { signal: ctl.signal })
      .then((r) => {
        if (ctl.signal.aborted) return;
        setSchemas(r.schemas);
        setSchemasCut(r.truncated === true);
      })
      .catch(() => {
        // The selector keeps the current schema; the useful error is the tables one.
      });
    return () => ctl.abort();
  }, [enc]);

  // One request per chosen schema (or "Retry"), never a timer.
  useEffect(() => {
    const ctl = new AbortController();
    api
      .get<DbTablesResponse>(`/api/v1/projects/${enc}/db/tables?schema=${encodeURIComponent(schema)}`, { signal: ctl.signal })
      .then((r) => {
        // Response for a schema abandoned in the meantime: ignored.
        if (ctl.signal.aborted) return;
        setTables(r.tables);
        setTablesCut(r.truncated === true);
        setError(null);
        setTableIndex(name, schema, r.tables);
      })
      .catch((e) => {
        if (!ctl.signal.aborted) setError(msg(e));
      });
    return () => ctl.abort();
  }, [enc, name, schema, reload]);

  useEffect(() => () => clearTableIndex(name), [name]);

  const chooseSchema = (s: string) => {
    if (s === schema) return;
    setTables(null);
    setError(null);
    setSchema(s);
  };

  const go = useCallback(
    (t: { schema: string; table: string }) => navigate(`${base}/${encodeURIComponent(t.schema)}/${encodeURIComponent(t.table)}`),
    [navigate, base],
  );

  const active = paramSchema && paramTable ? { schema: paramSchema, table: paramTable } : null;

  const close = (t: ExplorerTab) => {
    const i = tabs.findIndex((x) => sameTab(x, t));
    const rest = closeTab(tabs, t);
    setTabs(rest);
    if (active && sameTab(active, t)) {
      const next = rest[Math.min(i, rest.length - 1)];
      if (next) go(next);
      else navigate(base);
    }
  };

  const sub: Sub = (active && subs[tabKey(active)]) || "Data";

  return (
    <div className="flex h-full min-h-[360px] max-[720px]:h-auto max-[720px]:flex-col">
      <TableList
        project={name}
        schemas={schemas}
        schemasCut={schemasCut}
        schema={schema}
        onSchema={chooseSchema}
        tables={tables}
        tablesCut={tablesCut}
        error={error}
        onRetry={() => {
          setError(null);
          setReload((n) => n + 1);
        }}
        activeTable={active && active.schema === schema ? active.table : null}
        onOpen={(t) => go({ schema, table: t.name })}
        onPin={(t) => {
          setTabs((x) => pinTab(x, { schema, table: t.name }));
          go({ schema, table: t.name });
        }}
      />
      <section className="flex min-w-0 flex-1 flex-col bg-bg">
        {tabs.length > 0 && (
          <FileTabs aria-label="Open tables">
            {tabs.map((t, i) => {
              const on = active !== null && sameTab(t, active);
              const label = t.schema === "public" ? t.table : `${t.schema}.${t.table}`;
              const focusable = on || ((active === null || !tabs.some((x) => sameTab(x, active))) && i === 0);
              return (
                <FileTab
                  key={tabKey(t)}
                  id={`${uid}-tab-${i}`}
                  active={on}
                  preview={!t.pinned}
                  controls={on ? `${uid}-panel` : undefined}
                  tabIndex={focusable ? 0 : -1}
                  icon={<Table2 size={14} aria-hidden="true" className="text-t3" />}
                  label={label}
                  onSelect={() => go(t)}
                  onDoubleClick={() => setTabs((x) => pinTab(x, t))}
                  onClose={() => close(t)}
                  closeLabel={`Close ${label}`}
                />
              );
            })}
          </FileTabs>
        )}
        {active ? (
          <div
            className="flex min-h-0 flex-1 flex-col"
            role="tabpanel"
            id={`${uid}-panel`}
            aria-labelledby={`${uid}-tab-${tabs.findIndex((x) => sameTab(x, active))}`}
          >
            <h1 className="m-0 flex-none px-4 pt-3 text-[15px] font-medium tracking-[-.02em]">{`${active.schema}.${active.table}`}</h1>
            <TableView
              key={tabKey(active)}
              uid={uid}
              project={name}
              schema={active.schema}
              table={active.table}
              kind={tables?.find((t) => active.schema === schema && t.name === active.table)?.kind}
              sub={sub}
              onSub={(s) => setSubs((m) => ({ ...m, [tabKey(active)]: s }))}
              onChange={() => setTabs((x) => pinTab(x, active))}
            />
          </div>
        ) : (
          // Centered in the pane, no frame: the whole pane is the empty state.
          <div className="flex flex-1 items-center justify-center p-6">
            <Empty
              className="max-w-[520px] border-0"
              icon={<Table2 size={18} aria-hidden="true" />}
              title="Pick a table in the list."
              description={
                <>
                  {"One click opens it as a preview, a double-click pins it. "}
                  <span className="block">
                    {"To write SQL: "}
                    <Link className="text-t1 underline decoration-line-3 underline-offset-[3px] hover:decoration-t3" to={`/projects/${enc}/sql`}>SQL editor</Link>.
                  </span>
                </>
              }
            />
          </div>
        )}
      </section>
    </div>
  );
}

export default function Tables() {
  const { name } = useParams();
  if (!name) return null;
  return <Explorer key={name} name={name} />;
}
