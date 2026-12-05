import { useMemo, useState } from "react";
import { Link, useParams } from "react-router";
import { ArrowLeft, ArrowRight, CircleDashed, Code, KeyRound, Link as LinkIcon, Network, RefreshCw, Search, Table2, TriangleAlert, X } from "lucide-react";
import type { DbForeignKey, DbRelations, DbRelTable } from "../../api-types";
import { sizeLabel } from "./findings";
import { Button, buttonClass, cn, Input, Label, Select } from "../../ui";
import CopySql from "../explorer/CopySql";
import { DefinitionPane } from "./DefinitionPane";
import { schemaSql, schemaDdlHeader, tableSql } from "./ddl";
import { autoLayout, tableKey, type Places, type Point } from "./layout";
import { clearPlaces, loadPlaces, savePlaces } from "./places";
import { RelationsList } from "./RelationsList";
import { SchemaPlan } from "./SchemaPlan";
import { schemasOf } from "./schemas";
import { pickSchema } from "./ListTools";
import { ReadProblem } from "./StructurePage";
import { useDbRead } from "./useDbRead";
import { formatInt } from "../../format";

// Beyond this, the plan becomes unreadable: the list alone.
export const MAX_PLAN_TABLES = 60;

const plural = (n: number, one: string, many: string) => `${formatInt(n)} ${n === 1 ? one : many}`;

function Summary({ project, table, fks, schema, onClose, onDefinition }: {
  project: string;
  table: DbRelTable;
  fks: DbForeignKey[];
  schema: string;
  onClose: () => void;
  onDefinition: () => void;
}) {
  const label = (s: string, n: string) => (s === schema ? n : `${s}.${n}`);
  const out = fks.filter((f) => f.schema === table.schema && f.table === table.name);
  const into = fks.filter((f) => f.refSchema === table.schema && f.refTable === table.name);
  const item = "flex items-center gap-2 font-mono text-[12px]";
  return (
    <section
      aria-label={`Summary of ${table.name}`}
      className="absolute bottom-3 left-1/2 z-10 w-[460px] max-w-[calc(100%-24px)] -translate-x-1/2 rounded-md border border-line-2 bg-overlay shadow-pop max-[720px]:bottom-auto max-[720px]:top-3"
    >
      <div className="flex items-center gap-2 border-b border-line px-3.5 py-2.5">
        <Table2 size={14} aria-hidden="true" className="shrink-0 text-t3" />
        <b className="min-w-0 truncate font-mono text-[13px] font-medium">{table.name}</b>
        <span className="text-[12px] text-t3">{`${plural(table.rowsEstimate, "row", "rows")}, ${sizeLabel(table.sizeBytes)}`}</span>
        <span className="flex-1" />
        <Button size="sm" variant="ghost" aria-label="Close summary" title="Close" onClick={onClose}><X size={14} aria-hidden="true" /></Button>
      </div>
      <div className="grid grid-cols-2 max-[720px]:grid-cols-1">
        <div className="px-3.5 py-2.5">
          <Label dim className="mb-1.5">It references</Label>
          <ul aria-label="It references" className="m-0 flex list-none flex-col gap-1 p-0">
            {out.length === 0 && <li className="text-[12px] text-t3">no table</li>}
            {out.map((f) => (
              <li key={f.name} className={item}>
                <ArrowRight size={12} aria-hidden="true" className="shrink-0 text-t3" />
                <span className="truncate">{`${label(f.refSchema, f.refTable)}.${f.refColumns.join(", ")}`}</span>
              </li>
            ))}
          </ul>
        </div>
        <div className="border-l border-line px-3.5 py-2.5 max-[720px]:border-t max-[720px]:border-l-0">
          <Label dim className="mb-1.5">It is referenced by</Label>
          <ul aria-label="It is referenced by" className="m-0 flex list-none flex-col gap-1 p-0">
            {into.length === 0 && <li className="text-[12px] text-t3">no table</li>}
            {into.map((f) => (
              <li key={`${f.schema}.${f.table}.${f.name}`} className={item}>
                {f.indexed ? <ArrowLeft size={12} aria-hidden="true" className="shrink-0 text-t3" /> : <TriangleAlert size={12} aria-hidden="true" className="shrink-0 text-warn" />}
                {f.indexed ? <span className="truncate">{label(f.schema, f.table)}</span> : <span className="truncate text-warn">{`${label(f.schema, f.table)}, no index`}</span>}
              </li>
            ))}
          </ul>
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-2 border-t border-line px-3.5 py-2.5">
        <Link className={buttonClass({ size: "sm" })} to={`/projects/${encodeURIComponent(project)}/tables/${encodeURIComponent(table.schema)}/${encodeURIComponent(table.name)}`}>
          <Table2 size={14} aria-hidden="true" />
          Data
        </Link>
        <Button size="sm" onClick={onDefinition}>
          <Code size={14} aria-hidden="true" />
          Definition
        </Button>
        <CopySql sql={`${schemaDdlHeader}\n${tableSql(table, fks)}`} label="Copy as SQL" />
      </div>
    </section>
  );
}

function Legend() {
  const item = "inline-flex items-center gap-1.5";
  return (
    <div aria-hidden="true" className="flex flex-none flex-wrap items-center justify-center gap-x-5 gap-y-1 border-t border-line bg-bg-alt px-4 py-2 text-[12px] text-t2">
      <span className={item}><KeyRound size={12} className="text-pk" />Primary key</span>
      <span className={item}><LinkIcon size={12} className="text-t3" />Foreign key</span>
      <span className={item}><CircleDashed size={12} className="text-t3" />Can be empty</span>
      <span className={item}><svg width={10} height={10} viewBox="0 0 10 10"><rect width={10} height={10} rx={2} className="fill-(--syn-sql-type)" /></svg>Enum type</span>
    </div>
  );
}

function SchemaView({ project, data, schemas, schema, onSchema, onReload, busy }: {
  project: string;
  onReload: () => void;
  busy: boolean;
  data: DbRelations;
  schemas: string[];
  schema: string;
  onSchema: (s: string) => void;
}) {
  const tables = useMemo(() => data.tables.filter((t) => t.schema === schema), [data, schema]);
  const fks = data.foreignKeys;
  const auto = useMemo(() => autoLayout(tables, fks), [tables, fks]);
  const [saved, setSaved] = useState<Places>(() => loadPlaces(project, schema));
  const [live, setLive] = useState<Places>({});
  const [selected, setSelected] = useState<string | null>(null);
  const [definition, setDefinition] = useState(false);
  const [query, setQuery] = useState("");
  const [centerOn, setCenterOn] = useState<{ key: string; n: number } | null>(null);
  // The kept places only apply to tables that still exist.
  const places: Places = { ...auto };
  for (const k of Object.keys(auto)) if (saved[k]) places[k] = saved[k];
  Object.assign(places, live);

  const relationsCount = fks.filter((f) => f.schema === schema).length;
  const tooMany = tables.length > MAX_PLAN_TABLES;
  const q = query.trim().toLowerCase();
  const matches = q ? new Set(tables.filter((t) => t.name.toLowerCase().includes(q)).map((t) => tableKey(t.schema, t.name))) : null;
  const chosen = tables.find((t) => tableKey(t.schema, t.name) === selected) ?? null;

  const place = (key: string, p: Point, commit: boolean) => {
    if (!commit) {
      setLive({ [key]: p });
      return;
    }
    const next = { ...saved, [key]: p };
    setSaved(next);
    setLive({});
    savePlaces(project, schema, next);
  };
  const select = (key: string | null) => {
    setSelected(key);
    if (!key) setDefinition(false);
  };
  const arrange = () => {
    clearPlaces(project, schema);
    setSaved({});
    setLive({});
  };
  const search = () => {
    const first = tables.find((t) => matches?.has(tableKey(t.schema, t.name)));
    if (!first) return;
    const key = tableKey(first.schema, first.name);
    select(key);
    setCenterOn((c) => ({ key, n: (c?.n ?? 0) + 1 }));
  };

  return (
    <>
      <div className="flex flex-none flex-wrap items-center gap-2 border-b border-line bg-bg-alt px-4 py-2.5">
        <Select size="sm" aria-label="Schema" prefix={<span className="text-[12px]">schema</span>} value={schema} onChange={(e) => onSchema(e.target.value)} className="font-mono" frameClassName="w-auto">
          {schemas.map((s) => <option key={s} value={s}>{s}</option>)}
        </Select>
        <Input
          type="search"
          size="sm"
          aria-label="Search for a table"
          placeholder="Search for a table"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); search(); } }}
          prefix={<Search size={14} aria-hidden="true" />}
          frameClassName="w-[200px] max-[720px]:w-full"
        />
        <span className="text-[12px] text-t3">{`${plural(tables.length, "table", "tables")}, ${plural(relationsCount, "relation", "relations")}`}</span>
        <span className="flex-1" />
        {!tooMany && tables.length > 0 && (
          <Button size="sm" onClick={arrange} title="Arrange the tables in layers, following their relations">
            <Network size={14} aria-hidden="true" />
            Arrange
          </Button>
        )}
        {tables.length > 0 && <CopySql sql={schemaSql(tables, fks)} label="Copy as SQL" />}
        <Button size="sm" onClick={onReload} disabled={busy}>
          <RefreshCw size={14} aria-hidden="true" />
          Refresh
        </Button>
      </div>
      {tables.length === 0 ? (
        <p className="m-0 p-6 text-t2">No table in this schema.</p>
      ) : tooMany ? (
        <div className="min-h-0 flex-1 overflow-auto p-6">
          <p className="mt-0 mb-4 text-t2">{`More than ${MAX_PLAN_TABLES} tables in this schema: the plan gives way to the list.`}</p>
          <RelationsList tables={tables} fks={fks} schema={schema} visible />
        </div>
      ) : (
        <div className="relative min-h-0 flex-1">
          <SchemaPlan tables={tables} fks={fks} places={places} onPlace={place} selected={selected} onSelect={select} matches={matches} centerOn={centerOn} />
          <RelationsList tables={tables} fks={fks} schema={schema} />
          {chosen && (
            <Summary project={project} table={chosen} fks={fks} schema={schema} onClose={() => select(null)} onDefinition={() => setDefinition((d) => !d)} />
          )}
          {chosen && definition && (
            <div className="absolute top-3 right-3 z-20 max-h-[calc(100%-24px)] w-[440px] max-w-[calc(100%-24px)] overflow-auto">
              <DefinitionPane title={chosen.name} meta="Rebuilt from the catalog: columns and keys only." sql={tableSql(chosen, fks)} onClose={() => setDefinition(false)} />
            </div>
          )}
        </div>
      )}
      {!tooMany && tables.length > 0 && <Legend />}
    </>
  );
}

function SchemaContent({ project }: { project: string }) {
  const read = useDbRead<DbRelations>(project, "relations");
  const [schema, setSchema] = useState<string | null>(null);
  const data = read.data;
  const schemas = data ? schemasOf(data.tables) : [];
  const current = pickSchema(schemas, schema);
  return (
    <div className="flex h-full min-h-0 flex-col">
      <h1 className="sr-only">Schema</h1>
      <ReadProblem read={read} className={cn("m-4", data && "mb-0")} />
      {!data && !read.error && <p className="m-0 p-6 text-t2">Loading…</p>}
      {data && (
        <SchemaView
          key={current}
          project={project}
          data={data}
          schemas={schemas.length ? schemas : ["public"]}
          schema={current}
          onSchema={setSchema}
          onReload={read.reload}
          busy={read.busy}
        />
      )}
    </div>
  );
}

export default function SchemaPage() {
  const { name } = useParams();
  if (!name) return null;
  return <SchemaContent key={name} project={name} />;
}
