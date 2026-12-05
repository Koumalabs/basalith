// A page of rows (POST .../rows/query), ported from internal/explorer/rows.go:
// the same checks and messages, the same query (every identifier from the
// catalog, every value a parameter), the same cuts (cell, row, page) and the
// same total (exact count, or the estimate on a large table).
import type { DbRowsQuery, DbRowsResult, DbStructure } from "../api-types";
import { structureOf } from "./catalog";
import { badQuery, readFailure, sqlState } from "./exerr";
import { ident, type Db } from "./pg";

export const MAX_PAGE_SIZE = 500;
export const DEFAULT_PAGE_SIZE = 100;
export const MAX_CELL_BYTES = 10240;
// sql.go: each result of the editor (and a grid page) stops at 5 MB.
export const MAX_RESULT_BYTES = 5 << 20;
export const MAX_ROW_BYTES = MAX_RESULT_BYTES / 10;
// sql.go: fixed cost of a cell, NULL included.
export const CELL_OVERHEAD = 16;
const ESTIMATE_ABOVE = 100000;
const MAX_FILTERS = 50;
const MAX_SORTS = 10;

export type RowsQuery = {
  filters: { column: string; op: string; value: string | null }[];
  sort: { column: string; desc: boolean }[];
  limit: number;
  offset: number;
};

const compareOps: Record<string, string> = { eq: "=", neq: "<>", lt: "<", lte: "<=", gt: ">", gte: ">=" };

// escapeLike protects %, _ and \ for an ILIKE with the default escape.
const escapeLike = (s: string) => s.replace(/[\\%_]/g, (c) => "\\" + c);

const enc = new TextEncoder();
const dec = new TextDecoder();

// cutRow cuts each cell beyond lim bytes (UTF-8), on a character boundary,
// in place; returns the cut matrix (null when nothing is cut) and the
// counted size of the row.
export function cutRow(cells: (string | null)[], lim: number): { cut: boolean[] | null; size: number } {
  let cut: boolean[] | null = null;
  let size = 0;
  cells.forEach((cell, i) => {
    size += CELL_OVERHEAD;
    if (cell === null) return;
    // A JS string has at most 3 bytes per UTF-16 unit: no need to encode a short one.
    if (cell.length * 3 <= lim) {
      size += enc.encode(cell).length;
      return;
    }
    const bytes = enc.encode(cell);
    if (bytes.length <= lim) {
      size += bytes.length;
      return;
    }
    let n = lim;
    while (n > 0 && (bytes[n] & 0xc0) === 0x80) n--;
    cells[i] = dec.decode(bytes.subarray(0, n));
    cut ??= cells.map(() => false);
    cut[i] = true;
    size += n;
  });
  return { cut, size };
}

// cellLimit: bytes kept per cell for a table of n columns.
export function cellLimit(n: number): number {
  if (n > 0 && Math.floor(MAX_ROW_BYTES / n) < MAX_CELL_BYTES) return Math.floor(MAX_ROW_BYTES / n);
  return MAX_CELL_BYTES;
}

// selectCell reads a column as text, bounded in Postgres to lim+1 characters.
export const selectCell = (name: string, lim: number) => `left(CAST(${ident(name)} AS text), ${lim + 1})`;

// baseTypes (mutate.go): the type of each column without modifier, domains
// and arrays followed down to their base, for the casts of the filters.
export async function baseTypes(db: Db, oid: number): Promise<Record<string, string>> {
  const r = await db.query<[string, string]>(`
WITH RECURSIVE r(attname, oid, arr, depth) AS (
	SELECT a.attname::text, a.atttypid, false, 0
	  FROM pg_attribute a WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped
	UNION ALL
	SELECT r.attname, CASE WHEN t.typtype = 'd' THEN t.typbasetype ELSE t.typelem END,
	       r.arr OR t.typtype <> 'd', r.depth + 1
	  FROM r JOIN pg_type t ON t.oid = r.oid
	 WHERE t.typtype = 'd'
	    OR (t.typelem <> 0 AND (SELECT e.typarray FROM pg_type e WHERE e.oid = t.typelem) = t.oid)
)
SELECT DISTINCT ON (attname) attname,
	CASE oid WHEN 'pg_catalog.bpchar'::regtype THEN 'pg_catalog.bpchar'
	         WHEN 'pg_catalog.bit'::regtype THEN 'pg_catalog.varbit'
	         ELSE format_type(oid, NULL) END || CASE WHEN arr THEN '[]' ELSE '' END
  FROM r ORDER BY attname, depth DESC`, [oid], { rowMode: "array" });
  return Object.fromEntries(r.rows);
}

// The table's details that the read and the writes need besides its structure.
export async function tableDetails(db: Db, oid: number): Promise<{ relkind: string; estimate: number; alwaysIdentity: string[]; typeSchemas: string[] }> {
  const r = await db.query<[string, number, string[], string[]]>(`
SELECT c.relkind::text,
       CASE WHEN c.relkind = 'p'
            THEN (SELECT coalesce(sum(greatest(l.reltuples, 0)), 0) FROM pg_partition_tree(c.oid) t
                    JOIN pg_class l ON l.oid = t.relid WHERE t.isleaf)
            ELSE greatest(c.reltuples, 0) END::bigint,
       ARRAY(SELECT a.attname::text FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attidentity = 'a'),
       ARRAY(SELECT DISTINCT n.nspname::text FROM pg_attribute a
               JOIN pg_type t ON t.oid = a.atttypid JOIN pg_namespace n ON n.oid = t.typnamespace
              WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
                AND n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast'))
  FROM pg_class c WHERE c.oid = $1`, [oid], { rowMode: "array" });
  const [relkind, estimate, alwaysIdentity, typeSchemas] = r.rows[0];
  return { relkind, estimate, alwaysIdentity, typeSchemas };
}

// The read follows the table's types: pg_catalog, their schemas, pg_temp.
export async function pinTypePath(db: Db, typeSchemas: string[]): Promise<void> {
  const path = ["pg_catalog", ...typeSchemas.map((s) => ident(s)), "pg_temp"].join(", ");
  await db.query(`SELECT set_config('search_path', $1, false)`, [path]);
}

// Checks of the query before any read (rows.go, top of Rows).
function checkQuery(q: RowsQuery): void {
  if (q.limit < 1 || q.limit > MAX_PAGE_SIZE) throw badQuery(`the page must hold from 1 to ${MAX_PAGE_SIZE} rows`);
  if (q.offset < 0) throw badQuery("the offset cannot be negative");
  if (q.filters.length > MAX_FILTERS || q.sort.length > MAX_SORTS) {
    throw badQuery(`too many filters or sorts (${MAX_FILTERS} filters and ${MAX_SORTS} sorts at most)`);
  }
}

// The request body as the Go decodes it: missing lists are empty, limit 0
// is the default page.
export function rowsQuery(body: DbRowsQuery): RowsQuery {
  return {
    filters: (body.filters ?? []).map((f) => ({ column: f.column ?? "", op: f.op ?? "", value: f.value ?? null })),
    sort: (body.sort ?? []).map((s) => ({ column: s.column ?? "", desc: s.desc ?? false })),
    limit: body.limit || DEFAULT_PAGE_SIZE,
    offset: body.offset ?? 0,
  };
}

export async function readRows(db: Db, schema: string, table: string, q: RowsQuery): Promise<DbRowsResult> {
  checkQuery(q);
  await db.exec("SET search_path = pg_catalog, pg_temp");
  // A catalog error other than "not found" stays as it is: 500 internal, as in Go.
  const { st, oid } = await structureOf(db, schema, table);
  const { relkind, estimate, alwaysIdentity, typeSchemas } = await tableDetails(db, oid);
  const base = await baseTypes(db, oid);
  const byName = new Map(st.columns.map((c) => [c.name, c]));
  await pinTypePath(db, typeSchemas);

  const args: unknown[] = [];
  const param = (v: unknown) => {
    args.push(v);
    return `$${args.length}`;
  };
  const where: string[] = [];
  for (const f of q.filters) {
    const col = byName.get(f.column);
    if (!col) throw badQuery(`column ${JSON.stringify(f.column)} does not exist in this table`);
    const id = ident(col.name);
    if (f.op === "is_null") where.push(`${id} IS NULL`);
    else if (f.op === "is_not_null") where.push(`${id} IS NOT NULL`);
    else if (f.op === "contains") {
      if (f.value === null) throw badQuery(`the filter on ${JSON.stringify(f.column)} needs a value`);
      where.push(`CAST(${id} AS text) ILIKE '%' || ${param(escapeLike(f.value))} || '%'`);
    } else {
      const op = compareOps[f.op];
      if (!op) throw badQuery(`operator ${JSON.stringify(f.op)} does not exist: use eq, neq, lt, lte, gt, gte, contains, is_null or is_not_null`);
      if (f.value === null) throw badQuery(`the filter on ${JSON.stringify(f.column)} needs a value`);
      where.push(`${id} ${op} CAST(CAST(${param(f.value)} AS text) AS ${base[col.name]})`);
    }
  }
  const whereSQL = where.length > 0 ? ` WHERE ${where.join(" AND ")}` : "";

  const order: string[] = [];
  const inSort = new Set<string>();
  for (const s of q.sort) {
    const col = byName.get(s.column);
    if (!col) throw badQuery(`column ${JSON.stringify(s.column)} does not exist in this table`);
    inSort.add(col.name);
    order.push(ident(col.name) + (s.desc ? " DESC" : ""));
  }
  // Tie-break: without it, two pages of the same sort could overlap.
  if (st.primaryKey.length > 0) {
    for (const k of st.primaryKey) if (!inSort.has(k)) order.push(ident(k));
  } else if (relkind === "r" || relkind === "m" || relkind === "p") {
    order.push("ctid");
  }
  const orderSQL = order.length > 0 ? ` ORDER BY ${order.join(", ")}` : "";

  const readOnly = relkind === "v" || relkind === "m" || st.primaryKey.length === 0;
  const always = new Set(alwaysIdentity);
  const cellBytes = cellLimit(st.columns.length);
  const sel = st.columns.map((c) => selectCell(c.name, cellBytes));
  const res: DbRowsResult = {
    columns: st.columns.map((c) => ({ name: c.name, type: c.type, editable: !readOnly && c.generated === "" && !always.has(c.name) })),
    rows: [],
    pageTruncated: false,
    total: 0,
    totalExact: false,
    key: [...st.primaryKey],
  };
  if (sel.length === 0) throw badQuery("this table has no columns");

  const from = ident(schema, table);
  let page: (string | null)[][];
  try {
    const r = await db.query<(string | null)[]>(
      `SELECT ${sel.join(", ")} FROM ${from}${whereSQL}${orderSQL} LIMIT $${args.length + 1} OFFSET $${args.length + 2}`,
      [...args, q.limit, q.offset],
      { rowMode: "array" },
    );
    page = r.rows;
  } catch (err) {
    throw await queryFailure(db, err, q, byName, base);
  }
  const cuts: (boolean[] | null)[] = [];
  let anyCut = false;
  let size = 0;
  for (const cells of page) {
    const { cut, size: rowSize } = cutRow(cells, cellBytes);
    if (size + rowSize > MAX_RESULT_BYTES) {
      res.pageTruncated = true;
      break;
    }
    size += rowSize;
    res.rows.push(cells);
    cuts.push(cut);
    anyCut ||= cut !== null;
  }
  if (anyCut) res.truncated = cuts.map((c) => c ?? sel.map(() => false));

  // Total.
  if (estimate > ESTIMATE_ABOVE) {
    res.total = q.filters.length > 0 ? -1 : estimate;
    return res;
  }
  res.total = -1;
  try {
    const r = await db.query<[number]>(`SELECT count(*) FROM ${from}${whereSQL}`, args, { rowMode: "array" });
    res.total = r.rows[0][0];
    res.totalExact = true;
  } catch (err) {
    if (sqlState(err) !== "57014") throw readFailure(err);
  }
  return res;
}

// queryFailure: a filter value invalid for its type, or an operator that
// does not apply, is a query error; the rest is a read failure.
async function queryFailure(
  db: Db,
  err: unknown,
  q: RowsQuery,
  cols: Map<string, DbStructure["columns"][number]>,
  base: Record<string, string>,
): Promise<unknown> {
  const code = sqlState(err);
  if (code.startsWith("22")) {
    for (const f of q.filters) {
      const col = cols.get(f.column);
      if (!col || f.value === null || !compareOps[f.op]) continue;
      try {
        await db.query(`SELECT CAST(CAST($1 AS text) AS ${base[col.name]})`, [f.value]);
      } catch (perr) {
        if (sqlState(perr).startsWith("22")) return badQuery(`Invalid value for column ${col.name}: it must be of type ${col.type}`, code);
      }
    }
    return badQuery("a filter value is invalid: check the values of your filters", code);
  }
  if (code === "42883" || code === "42804") {
    return badQuery(`a filter or a sort does not apply to the type of its column: use "contains", "is NULL", or change the column`, code);
  }
  return readFailure(err);
}
