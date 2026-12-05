import type { DbForeignKey, DbIndexInfo, DbIndexList } from "../../api-types";
import { formatSize } from "../../format";
import { ident, qualified } from "./sql";
import { formatDay } from "../../format";

// Findings of the Indexes page (spec, step 4): computed here, from the
// /db/indexes read alone. Each one offers its query, never executed.

export type Finding = {
  kind: "unused" | "duplicate" | "fk";
  key: string; // unique in the list
  title: string;
  target: string; // name of the index, or table.columns of the key
  text: string;
  sql: string;
  index?: DbIndexInfo;
  fk?: DbForeignKey;
};

// Statistics too recent to say that an index is not used.
export const UNUSED_AFTER_DAYS = 7;
const DAY = 86_400_000;

// Displayed name of a table: the schema only shows outside public.
export const tableLabel = (schema: string, name: string) => (schema === "public" ? name : `${schema}.${name}`);

export const statsDays = (since: string, now: Date) => Math.floor((now.getTime() - new Date(since).getTime()) / DAY);

// Size read, or "size unknown" when the table was locked.
export const sizeLabel = (bytes: number | null) => (bytes === null ? "size unknown" : formatSize(bytes));

// On a partitioned table, neither DROP nor CREATE INDEX CONCURRENTLY: the
// proposed SQL does without and says the lock it takes.
const dropSql = (i: DbIndexInfo) =>
  i.partitioned
    ? `-- Partitioned table: DROP INDEX CONCURRENTLY is not possible there; this drop takes an\n-- ACCESS EXCLUSIVE lock on the table and its partitions (reads and writes wait).\nDROP INDEX ${qualified(i.schema, i.name)};`
    : `DROP INDEX CONCURRENTLY ${qualified(i.schema, i.name)};`;

export const createIndexSql = (schema: string, table: string, columns: string[], partitioned = false) =>
  partitioned
    ? `-- Partitioned table: CREATE INDEX CONCURRENTLY is not possible there; the build blocks\n-- writes on the table and its partitions until it ends.\nCREATE INDEX ON ${qualified(schema, table)} (${columns.map(ident).join(", ")});`
    : `CREATE INDEX CONCURRENTLY ON ${qualified(schema, table)} (${columns.map(ident).join(", ")});`;

const day = formatDay;

const isUnused = (i: DbIndexInfo) => i.scans === 0 && !i.unique && !i.backsConstraint;

// Duplicate indexes, named; the value is the index that is kept. The
// signature comes from Go: same method, columns and expressions, operator
// classes, collations, order, INCLUDE, predicate and NULLS NOT DISTINCT.
function duplicates(indexes: DbIndexInfo[]): Map<DbIndexInfo, DbIndexInfo> {
  const groups = new Map<string, DbIndexInfo[]>();
  for (const i of indexes) {
    const k = i.signature;
    groups.set(k, [...(groups.get(k) ?? []), i]);
  }
  const out = new Map<DbIndexInfo, DbIndexInfo>();
  for (const g of groups.values()) {
    if (g.length < 2) continue;
    // Keep the primary key, otherwise a unique one, otherwise the most read (then the first name).
    const kept = [...g].sort((a, b) =>
      Number(b.primary) - Number(a.primary) || Number(b.unique) - Number(a.unique) || b.scans - a.scans || a.name.localeCompare(b.name),
    )[0];
    for (const i of g) if (i !== kept && !i.unique && !i.backsConstraint) out.set(i, kept);
  }
  return out;
}

function fkTarget(fk: DbForeignKey): string {
  const t = tableLabel(fk.schema, fk.table);
  return fk.columns.length === 1 ? `${t}.${fk.columns[0]}` : `${t} (${fk.columns.join(", ")})`;
}

export function findings(list: DbIndexList, now: Date): Finding[] {
  const out: Finding[] = [];
  const doubles = duplicates(list.indexes);
  if (statsDays(list.statsSince, now) >= UNUSED_AFTER_DAYS) {
    // Careful: an index created after the reset has not had time to be used.
    for (const i of list.indexes) {
      if (!isUnused(i) || doubles.has(i)) continue;
      out.push({ kind: "unused", key: `u-${i.schema}.${i.name}`, title: "An index never read", target: tableLabel(i.schema, i.name), index: i,
        text: `${sizeLabel(i.sizeBytes)}, no read since ${day(list.statsSince)}; unless it is recent, no query uses it.`, sql: dropSql(i) });
    }
  }
  for (const [i, kept] of doubles) {
    const what = i.columns.length === 1 ? "the same column" : "the same columns";
    const that = kept.primary ? `the primary key of ${tableLabel(kept.schema, kept.table)}` : kept.name;
    out.push({ kind: "duplicate", key: `d-${i.schema}.${i.name}`, title: "A duplicate index", target: tableLabel(i.schema, i.name), index: i,
      text: `covers ${what} as ${that}.`, sql: dropSql(i) });
  }
  for (const fk of list.unindexedForeignKeys) {
    out.push({ kind: "fk", key: `f-${fk.schema}.${fk.table}.${fk.name}`, title: "A foreign key without an index", target: fkTarget(fk), fk,
      text: `each delete in ${tableLabel(fk.refSchema, fk.refTable)} scans all of ${tableLabel(fk.schema, fk.table)}.`,
      sql: createIndexSql(fk.schema, fk.table, fk.columns, fk.partitioned) });
  }
  return out;
}

// What the Usage column says: role of the index, or its finding.
export function usage(i: DbIndexInfo, found: Finding[]): string {
  const f = found.find((x) => x.index === i);
  if (f?.kind === "duplicate") return "duplicate";
  if (f?.kind === "unused") return "never read";
  if (i.primary) return "primary key";
  if (i.backsConstraint) return i.unique ? "unique constraint" : "exclusion constraint";
  return "";
}
