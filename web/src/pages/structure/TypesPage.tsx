import { useState } from "react";
import { Link, useParams } from "react-router";
import { CircleOff } from "lucide-react";
import type { DbUserType, DbTypeList } from "../../api-types";
import { cn, Table, Td, Th } from "../../ui";
import { AttentionList } from "./Attention";
import { DefinitionPane } from "./DefinitionPane";
import { ListTools, matches, pickSchema, ROW_BUTTON } from "./ListTools";
import { schemasOf } from "./schemas";
import { qualified } from "./sql";
import { StructurePage } from "./StructurePage";
import { useDbRead } from "./useDbRead";

const MONO = "font-mono text-[12px]";
const LINK = "font-mono text-[12px] text-t1 underline decoration-line-3 underline-offset-[3px] hover:decoration-t3";

const key = (t: DbUserType) => `${t.schema}.${t.name}`;
const literal = (v: string) => `'${v.replace(/'/g, "''")}'`;

// The SQL that recreates the type, from the catalog (values and identifiers quoted).
export function typeSql(t: DbUserType): string {
  if (t.kind === "enum") return `CREATE TYPE ${qualified(t.schema, t.name)} AS ENUM (${t.values.map(literal).join(", ")});`;
  return [`CREATE DOMAIN ${qualified(t.schema, t.name)} AS ${t.baseType}`, ...(t.notNull ? ["NOT NULL"] : []), ...t.checks].join(" ") + ";";
}

const details = (t: DbUserType) => (t.kind === "enum" ? t.values : [t.baseType, ...(t.notNull ? ["NOT NULL"] : []), ...t.checks]).join(", ");

function headline(list: DbTypeList): string {
  const n = list.types.length;
  const enums = list.types.filter((t) => t.kind === "enum").length;
  const domains = n - enums;
  const parts = [...(enums ? [`${enums} ${enums === 1 ? "enum" : "enums"}`] : []), ...(domains ? [`${domains} ${domains === 1 ? "domain" : "domains"}`] : [])];
  return n === 0 ? "No enum or domain type." : `${n} ${n === 1 ? "type" : "types"}: ${parts.join(", ")}.`;
}

function TypesView({ project }: { project: string }) {
  const read = useDbRead<DbTypeList>(project, "types");
  const [query, setQuery] = useState("");
  const [schema, setSchema] = useState<string | null>(null);
  const [chosen, setChosen] = useState<string | null>(null);
  const list = read.data;
  const schemas = list ? schemasOf(list.types) : [];
  const current = pickSchema(schemas, schema);
  const shown = (list?.types ?? []).filter((t) => t.schema === current && matches(query, t.name, ...t.values, t.baseType));
  const selected = list?.types.find((t) => key(t) === chosen) ?? null;
  const tables = `/projects/${encodeURIComponent(project)}/tables`;

  return (
    <StructurePage title="Types" line={list ? headline(list) : null} read={read} truncated={list?.truncated}>
      {list && (
        <>
          <AttentionList
            items={list.types.filter((t) => t.usedBy.length === 0).map((t) => ({
              key: key(t), icon: CircleOff, title: "An unused type", target: t.name, text: "no column uses it.",
              action: "View definition", onAction: () => setChosen(key(t)),
            }))}
          />
          <div className={cn("grid gap-4", selected && "min-[1100px]:grid-cols-[minmax(0,1fr)_420px]")}>
            <div className="min-w-0">
              <ListTools search={query} onSearch={setQuery} placeholder="Search for a type" schemas={schemas} schema={current} onSchema={setSchema} />
              {shown.length === 0 ? (
                <p className="m-0 py-3 text-t2">{list.types.length === 0 ? "No enum or domain type in this database." : "No type matches."}</p>
              ) : (
                <div className="overflow-x-auto">
                  <Table aria-label="Types">
                    <thead>
                      <tr>{["Type", "Kind", "Values", "Columns"].map((h) => <Th key={h} scope="col">{h}</Th>)}</tr>
                    </thead>
                    <tbody>
                      {shown.map((t) => (
                        <tr key={key(t)} onClick={() => setChosen(key(t))} className={cn("cursor-pointer align-top", chosen === key(t) && "bg-surface-3")}>
                          <Td className={MONO}>
                            <button type="button" aria-pressed={chosen === key(t)} className={ROW_BUTTON} onClick={(e) => { e.stopPropagation(); setChosen(key(t)); }}>
                              {t.name}
                            </button>
                          </Td>
                          <Td className="text-t2">{t.kind === "enum" ? "enum" : "domain"}</Td>
                          <Td className={cn(MONO, "min-w-[200px] text-(--syn-sql-type)")}>{details(t)}</Td>
                          <Td>
                            {t.usedBy.length === 0 ? (
                              <span className="text-t3">none</span>
                            ) : (
                              <span className="flex flex-wrap gap-x-3 gap-y-1">
                                {t.usedBy.map((c) => (
                                  <Link key={`${c.schema}.${c.table}.${c.column}`} className={LINK} onClick={(e) => e.stopPropagation()}
                                    to={`${tables}/${encodeURIComponent(c.schema)}/${encodeURIComponent(c.table)}`}>
                                    {`${c.schema === "public" ? "" : `${c.schema}.`}${c.table}.${c.column}`}
                                  </Link>
                                ))}
                              </span>
                            )}
                          </Td>
                        </tr>
                      ))}
                    </tbody>
                  </Table>
                </div>
              )}
            </div>
            {selected && (
              <DefinitionPane
                title={selected.name}
                meta={selected.kind === "enum" ? `enum, ${selected.values.length} ${selected.values.length === 1 ? "value" : "values"}` : `domain over ${selected.baseType}`}
                sql={typeSql(selected)}
                onClose={() => setChosen(null)}
              />
            )}
          </div>
        </>
      )}
    </StructurePage>
  );
}

export default function TypesPage() {
  const { name } = useParams();
  if (!name) return null;
  return <TypesView key={name} project={name} />;
}
