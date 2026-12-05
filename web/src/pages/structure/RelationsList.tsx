import type { DbForeignKey, DbRelTable } from "../../api-types";
import { cn } from "../../ui";

// The plan as text: each table, what it points to and what points to it.
// Read by the screen reader next to the plan; shown alone beyond 60 tables.
export function RelationsList({ tables, fks, schema, visible }: { tables: DbRelTable[]; fks: DbForeignKey[]; schema: string; visible?: boolean }) {
  const label = (s: string, n: string) => (s === schema ? n : `${s}.${n}`);
  const line = (t: DbRelTable) => {
    const n = t.columns.length;
    const parts = [`${t.name}: ${n} ${n === 1 ? "column" : "columns"}`];
    const out = fks.filter((f) => f.schema === t.schema && f.table === t.name);
    const into = fks.filter((f) => f.refSchema === t.schema && f.refTable === t.name);
    if (out.length) parts.push(`references ${out.map((f) => `${label(f.refSchema, f.refTable)} (${f.columns.join(", ")})`).join(", ")}`);
    if (into.length) parts.push(`referenced by ${into.map((f) => `${label(f.schema, f.table)} (${f.columns.join(", ")}${f.indexed ? "" : ", no index"})`).join(", ")}`);
    return `${parts.join("; ")}.`;
  };
  return (
    <ul aria-label="Tables and relations" className={cn(visible ? "m-0 flex list-none flex-col gap-1.5 p-0 font-mono text-[12px] text-t2" : "sr-only")}>
      {tables.map((t) => <li key={`${t.schema}.${t.name}`}>{line(t)}</li>)}
    </ul>
  );
}
