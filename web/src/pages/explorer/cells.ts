import type { DbColumn, DbRowsQuery, DbRowsResult, DbStructure } from "../../api-types";
import { formatInt, formatNumber } from "../../format";

export type Filter = NonNullable<DbRowsQuery["filters"]>[number];
export type Op = Filter["op"];

export const OPS: { op: Op; label: string }[] = [
  { op: "eq", label: "equals" },
  { op: "neq", label: "not equal" },
  { op: "contains", label: "contains" },
  { op: "is_null", label: "is empty (NULL)" },
  { op: "is_not_null", label: "is not empty" },
  { op: "lt", label: "<" },
  { op: "lte", label: "≤" },
  { op: "gt", label: ">" },
  { op: "gte", label: "≥" },
];

export const needsValue = (op: Op) => op !== "is_null" && op !== "is_not_null";

export const truncatedHint = "Value too long for the grid. Edit it in the SQL editor.";

// Integer with thousands commas ("1,234"), through formatInt.
export function formatCount(n: number): string {
  return formatInt(Math.trunc(n));
}

// 1,234 stays "1,234"; from 10,000 up, a rounded value ("1.2 M").
export function formatApprox(n: number): string {
  if (n >= 1_000_000) return `${formatNumber(n / 1_000_000)} M`;
  if (n >= 10_000) return `${formatNumber(n / 1000)} k`;
  return formatCount(n);
}

export function footerText(offset: number, shown: number, total: number, exact: boolean): string {
  if (shown === 0) return "No rows";
  const range = `Rows ${formatCount(offset + 1)}–${formatCount(offset + shown)}`;
  if (total < 0) return range;
  return exact ? `${range} of ${formatCount(total)}` : `${range} of about ${formatApprox(total)}`;
}

// Is there a next page? An approximate total does not decide it.
export function hasNext(offset: number, shown: number, limit: number, total: number, exact: boolean): boolean {
  if (shown < limit) return false;
  if (total >= 0 && exact) return offset + shown < total;
  return true;
}

const LONG_TYPES = /^(json|jsonb|text|xml)$/;

// Multiline editor for JSON, long texts and anything that already contains line breaks.
export function wantsTextarea(type: string, value: string | null): boolean {
  return LONG_TYPES.test(type) || (value !== null && (value.includes("\n") || value.length > 80));
}

// Primary key values of a row, or null if the row cannot be addressed
// (missing, NULL or truncated key).
export function rowKey(result: DbRowsResult, r: number): Record<string, string> | null {
  if (result.key.length === 0) return null;
  const out: Record<string, string> = {};
  for (const k of result.key) {
    const i = result.columns.findIndex((c) => c.name === k);
    const v = i < 0 ? null : result.rows[r][i];
    if (v === null || result.truncated?.[r]?.[i]) return null;
    out[k] = v;
  }
  return out;
}

export function isReadOnlyKind(kind: string | undefined): boolean {
  return kind === "view" || kind === "materialized_view";
}

export function readOnlyBanner(kind: string | undefined, key: string[]): string | null {
  if (isReadOnlyKind(kind)) return "Read-only: this is a view.";
  if (key.length === 0) {
    return "Read-only: this table has no primary key. Edit it in the SQL editor. Sorting follows the physical order of the rows, which is slow on a big table.";
  }
  return null;
}

// Target of a foreign key. `single`: single-column key, the only kind we can follow
// (one value is enough to find the linked row).
export type FkTarget = { schema: string; table: string; column: string; single: boolean };
export type ColumnMeta = { pk: boolean; fk: FkTarget | null };

export function columnMeta(st: DbStructure | null, name: string): ColumnMeta {
  if (!st) return { pk: false, fk: null };
  const fk = st.foreignKeys.find((f) => f.columns.includes(name));
  const target = fk
    ? { schema: fk.refSchema, table: fk.refTable, column: fk.refColumns[fk.columns.indexOf(name)] ?? "", single: fk.columns.length === 1 }
    : null;
  return { pk: st.primaryKey.includes(name), fk: target };
}

export const fkLabel = (fk: FkTarget) => `${fk.schema}.${fk.table}(${fk.column})`;

// Filter passed by the arrow button of a foreign key (location.state), never by the URL.
// Any other content is ignored.
export function linkedFilter(state: unknown): Filter | null {
  const f = (state as { filter?: unknown } | null)?.filter as Partial<Filter> | undefined;
  if (!f || typeof f !== "object" || typeof f.column !== "string" || f.op !== "eq" || typeof f.value !== "string") return null;
  return { column: f.column, op: "eq", value: f.value };
}

// Columns that can be written on insert: a generated column refuses any value.
export const insertable = (cols: DbColumn[]) => cols.filter((c) => c.generated === "");
