import { useId, useMemo, useState } from "react";
import { EllipsisVertical, Eye, Globe, Layers, Pin, Search, Table2 } from "lucide-react";
import { Link } from "react-router";
import { Button, buttonClass, cn, Input, Menu, PageError, Select } from "../../ui";
import type { DbTable } from "../../api-types";
import { formatSize } from "../../format";
import { formatInt } from "../../format";

const KIND_LABEL: Record<DbTable["kind"], string> = {
  table: "Table",
  view: "View",
  materialized_view: "Materialized view",
  foreign_table: "Foreign table",
  partitioned_table: "Partitioned table",
};

// Table2 for a table (as in the sidebar and the tabs); other objects keep
// a distinct icon, their kind is also in the title.
export function KindIcon({ kind }: { kind: DbTable["kind"] }) {
  const Icon = kind === "view" ? Eye : kind === "materialized_view" ? Layers : kind === "foreign_table" ? Globe : Table2;
  return <Icon size={15} aria-hidden="true" />;
}

export const kindLabel = (k: DbTable["kind"]) => KIND_LABEL[k] ?? "Table";

const rows = (n: number) => (n < 0 ? "—" : `~${formatInt(n)} ${n === 1 ? "row" : "rows"}`);

type Props = {
  project: string;
  schemas: string[];
  schemasCut?: boolean; // schema list cut at 2,000
  schema: string;
  onSchema: (s: string) => void;
  tables: DbTable[] | null;
  tablesCut?: boolean; // table list cut at 2,000
  error: string | null;
  onRetry: () => void;
  activeTable: string | null;
  onOpen: (t: DbTable) => void;
  onPin: (t: DbTable) => void;
};

const MSG = "m-0 px-4 py-2 text-[12.5px] text-t2";
const LINK = "text-t1 underline decoration-line-3 underline-offset-[3px] hover:decoration-t3";

// Secondary panel of the explorer ("Shell" board, .panel2): title, schema, search, list.
export default function TableList({ project, schemas, schemasCut, schema, onSchema, tables, tablesCut, error, onRetry, activeTable, onOpen, onPin }: Props) {
  const uid = useId();
  const [query, setQuery] = useState("");
  const options = schemas.includes(schema) ? schemas : [schema, ...schemas];
  const shown = useMemo(() => {
    const q = query.trim().toLowerCase();
    return (tables ?? []).filter((t) => t.name.toLowerCase().includes(q));
  }, [tables, query]);

  return (
    <aside
      className="flex min-h-0 w-[250px] flex-none flex-col border-r border-line bg-bg-alt max-[720px]:max-h-[280px] max-[720px]:w-auto max-[720px]:border-r-0 max-[720px]:border-b"
      aria-label="Tables"
    >
      <h2 className="m-0 flex h-11 flex-none items-center border-b border-line px-4 text-[14px] font-normal">Tables</h2>
      <div className="flex flex-none flex-col gap-2 p-3">
        <label className="sr-only" htmlFor={`${uid}-schema`}>Schema</label>
        <Select id={`${uid}-schema`} frameClassName="h-[30px]" prefix={<span aria-hidden="true">schema</span>} value={schema} onChange={(e) => onSchema(e.target.value)}>
          {options.map((s) => <option key={s} value={s}>{s}</option>)}
        </Select>
        <Input
          type="search"
          frameClassName="h-[30px]"
          prefix={<Search size={14} aria-hidden="true" />}
          aria-label="Filter tables"
          placeholder="Search for a table…"
          autoComplete="off"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
      </div>
      {schemasCut && <p className={MSG}>More than 2,000 schemas. Only the first 2,000 are offered.</p>}
      {!error && tables !== null && tablesCut && (
        <p className={MSG}>This schema has more than 2,000 tables. Only the first 2,000 are listed. Open the others from the SQL editor.</p>
      )}
      {error && (
        <div className="px-3 pb-2">
          <PageError>
            <span className="flex flex-col items-start gap-2">
              {error}
              <Button size="sm" onClick={onRetry}>Retry</Button>
            </span>
          </PageError>
        </div>
      )}
      {!error && tables === null && <p className={MSG}>Loading…</p>}
      {!error && tables !== null && tables.length === 0 && (
        <p className={MSG}>
          {`No tables in ${schema}. Create one in the `}
          <Link className={LINK} to={`/projects/${encodeURIComponent(project)}/sql`}>SQL editor</Link>.
        </p>
      )}
      {!error && tables !== null && tables.length > 0 && shown.length === 0 && (
        <p className={MSG}>No table matches.</p>
      )}
      <ul className="m-0 min-h-0 flex-1 list-none overflow-auto px-3 pt-0 pb-3">
        {shown.map((t) => {
          const on = t.name === activeTable;
          return (
            <li key={t.name} className="group relative">
              <button
                type="button"
                className={cn(
                  "grid w-full cursor-pointer grid-cols-[16px_1fr] items-center gap-x-2.5 rounded-sm border-0 bg-transparent py-1.5 pr-8 pl-2 text-left text-t2",
                  "hover:bg-surface-2 hover:text-t1 focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-brand",
                  "[&_svg]:text-t3",
                  on && "bg-surface-3 text-t1 hover:bg-surface-3",
                )}
                title={kindLabel(t.kind)}
                aria-current={on ? "true" : undefined}
                onClick={() => onOpen(t)}
                onDoubleClick={() => onPin(t)}
              >
                <KindIcon kind={t.kind} />
                <span className="truncate">{t.name}</span>
                <span className={cn("col-start-2 text-[11.5px]", on ? "text-t2" : "text-t3")}>{`${rows(t.rowsEstimate)} · ${formatSize(t.sizeBytes)}`}</span>
              </button>
              <Menu
                label={`Actions for ${t.name}`}
                className="absolute top-1.5 right-1"
                align="end"
                triggerClassName={cn(
                  buttonClass({ variant: "ghost", size: "sm", icon: true }),
                  "size-6 text-t3 opacity-0 group-hover:opacity-100 focus-visible:opacity-100 aria-expanded:opacity-100",
                  on && "opacity-100",
                )}
                trigger={<EllipsisVertical size={14} aria-hidden="true" />}
                items={[
                  { label: "Open in preview", onSelect: () => onOpen(t) },
                  { label: "Pin the tab", icon: Pin, onSelect: () => onPin(t) },
                ]}
              />
            </li>
          );
        })}
      </ul>
    </aside>
  );
}
