// Row writes of the demo explorer (POST, PATCH, DELETE .../rows), ported
// from internal/explorer/mutate.go and the handlers of internal/api/explorer.go:
// the same checks, the same SQL (every identifier from the catalog, every value
// a parameter cast to the column's bare type), one transaction per write, and
// the same messages, which never quote Postgres's text (it may quote a value).
import type { DbDeleteResponse, DbRowResponse, DbStructure, DbValue } from "../api-types";
import { catalogSearchPath, structureOf } from "./catalog";
import { badQuery, ExplorerError, failure, q, sqlState } from "./exerr";
import { ident, type Db } from "./pg";
import { baseTypes, cellLimit, cutRow, pinTypePath, selectCell, tableDetails } from "./rows";

// maxDeleteKeys of mutate.go.
export const MAX_DELETE_KEYS = 500;

const msgNoPrimaryKey = "this table has no primary key: add one to edit its rows";
const msgRowGone = "This row no longer exists: refresh the grid.";
const msgNoKeys = "No row to delete: name at least one key.";
const msgDefaultMustBeTrue = 'the value {"default":true} is the only object form accepted';

const noPrimaryKey = () => new ExplorerError(400, "no_primary_key", msgNoPrimaryKey);
const rowGone = (msg = msgRowGone) => new ExplorerError(409, "row_gone", msg);
const notUnique = (msg: string) => new ExplorerError(409, "not_unique", `the key does not identify a single row: ${msg}`);
const readOnlyColumn = (name: string) =>
  new ExplorerError(400, "read_only_column", `column cannot be edited: column ${q(name)} is computed by Postgres, remove it from your input`);

// --- Body decoding (cellValue and the map fields of explorer.go) -------------

// A Go decoding error: the handler answers msgBadBody.
export class BodyError extends Error {}

// cellValue.UnmarshalJSON: null, a string, or exactly {"default": true}.
function cellValue(v: unknown): DbValue {
  if (v === null || typeof v === "string") return v;
  if (typeof v === "object" && !Array.isArray(v)) {
    let def: unknown = undefined;
    for (const [k, x] of Object.entries(v as Record<string, unknown>)) {
      if (k.toLowerCase() !== "default") throw new BodyError("unknown field");
      if (x !== null && typeof x !== "boolean") throw new BodyError("not a bool");
      def = x;
    }
    if (def !== true) throw new BodyError(msgDefaultMustBeTrue);
    return { default: true };
  }
  throw new BodyError('a value is a string, null or {"default":true}');
}

// map[string]cellValue; absent or null is an empty map.
export function valuesMap(v: unknown): Map<string, DbValue> {
  const out = new Map<string, DbValue>();
  if (v === undefined || v === null) return out;
  if (typeof v !== "object" || Array.isArray(v)) throw new BodyError("not an object");
  for (const [k, x] of Object.entries(v as Record<string, unknown>)) out.set(k, cellValue(x));
  return out;
}

// map[string]string; a null value is the empty string, as encoding/json leaves it.
export function stringMap(v: unknown): Map<string, string> {
  const out = new Map<string, string>();
  if (v === undefined || v === null) return out;
  if (typeof v !== "object" || Array.isArray(v)) throw new BodyError("not an object");
  for (const [k, x] of Object.entries(v as Record<string, unknown>)) {
    if (x !== null && typeof x !== "string") throw new BodyError("not a string");
    out.set(k, x ?? "");
  }
  return out;
}

// []map[string]string.
export function keyList(v: unknown): Map<string, string>[] {
  if (v === undefined || v === null) return [];
  if (!Array.isArray(v)) throw new BodyError("not an array");
  return v.map(stringMap);
}

export { msgNoKeys };

// --- The target table --------------------------------------------------------

type Target = {
  st: DbStructure;
  byName: Map<string, DbStructure["columns"][number]>;
  editable: Map<string, boolean>;
  base: Record<string, string>;
  from: string;
};

// loadTarget: the table resolved, refused without a primary key, search_path
// pinned like the rows read (pg_catalog, the type schemas, pg_temp).
async function loadTarget(db: Db, schema: string, table: string): Promise<Target> {
  await db.exec(catalogSearchPath);
  const { st, oid } = await structureOf(db, schema, table);
  if (st.primaryKey.length === 0) throw noPrimaryKey();
  const { alwaysIdentity, typeSchemas } = await tableDetails(db, oid);
  const base = await baseTypes(db, oid);
  await pinTypePath(db, typeSchemas);
  const t: Target = { st, byName: new Map(), editable: new Map(), base, from: ident(schema, table) };
  for (const col of st.columns) {
    t.byName.set(col.name, col);
    t.editable.set(col.name, col.generated === "");
  }
  for (const n of alwaysIdentity) t.editable.set(n, false);
  return t;
}

const cast = (n: number, typ: string) => `CAST(CAST($${n} AS text) AS ${typ})`;

function valueSQL(t: Target, v: DbValue, name: string, args: unknown[]): string {
  if (v === null) return "NULL";
  if (typeof v === "object") return "DEFAULT";
  args.push(v);
  return cast(args.length, t.base[name]);
}

// checkValues: every column known and editable, in alphabetical order so that
// the messages are stable.
function checkValues(t: Target, values: Map<string, DbValue>): string[] {
  const names = [...values.keys()].sort();
  for (const n of names) {
    if (!t.byName.has(n)) throw badQuery(`column ${q(n)} does not exist in this table`);
    if (!t.editable.get(n)) throw readOnlyColumn(n);
  }
  return names;
}

function returning(t: Target): string {
  const lim = cellLimit(t.st.columns.length);
  return " RETURNING " + t.st.columns.map((c) => selectCell(c.name, lim)).join(", ");
}

function cutReturned(t: Target, row: (string | null)[]): boolean[] {
  return cutRow(row, cellLimit(t.st.columns.length)).cut ?? row.map(() => false);
}

// keyWhere: the whole primary key, and nothing else.
function keyWhere(t: Target, key: Map<string, string>, args: unknown[]): string {
  const pk = t.st.primaryKey;
  for (const n of key.keys()) {
    if (!pk.includes(n)) throw badQuery(`the key contains ${q(n)}, which is not a column of the primary key (${pk.join(", ")})`);
  }
  return pk
    .map((k) => {
      const v = key.get(k);
      if (v === undefined) throw badQuery(`the key must name the whole primary key (${pk.join(", ")}): ${q(k)} is missing`);
      args.push(v);
      return `${ident(k)} = ${cast(args.length, t.base[k])}`;
    })
    .join(" AND ");
}

// --- Transaction and failures ---------------------------------------------------

// run: loadTarget, then fn in a transaction, committed if it succeeds. A
// Postgres failure is described after the rollback, with the faulty value
// looked up on the released session.
async function run<T>(db: Db, schema: string, table: string, verb: string, probe: Map<string, DbValue> | null,
  fn: (t: Target) => Promise<T>): Promise<T> {
  const t = await loadTarget(db, schema, table);
  await db.exec("BEGIN");
  let out: T;
  try {
    out = await fn(t);
  } catch (err) {
    await db.exec("ROLLBACK");
    if (err instanceof ExplorerError) throw err;
    throw await writeFailure(db, err, verb, t, probe);
  }
  try {
    await db.exec("COMMIT");
  } catch (err) {
    await db.exec("ROLLBACK").catch(() => undefined);
    throw await writeFailure(db, err, verb, t, probe);
  }
  return out;
}

type PgFields = { column?: string; constraint?: string };

async function writeFailure(db: Db, err: unknown, verb: string, t: Target, probe: Map<string, DbValue> | null): Promise<unknown> {
  const code = sqlState(err);
  if (code === "") return new Error(`${verb}: unexpected error, try again; if it persists, check the server logs`);
  const pg = err as PgFields;
  const constraint = pg.constraint ?? "";
  let column = pg.column && t.byName.has(pg.column) ? pg.column : "";
  if (code.startsWith("22")) {
    if (column === "") column = await invalidColumn(db, t, probe, code === "22001");
    if (column !== "") {
      return badQuery(`invalid value for column ${q(column)}, of type ${t.byName.get(column)!.type}: fix the value you entered`, code);
    }
    return badQuery("an entered value is invalid for the type of its column: fix it", code);
  }
  switch (code) {
    case "23502":
      if (column !== "") return badQuery(`column ${q(column)} cannot be NULL: enter a value or use its default value`, code);
      return badQuery("a column cannot be NULL: enter a value or use its default value", code);
    case "23505":
      return badQuery(`the uniqueness constraint ${q(constraint)} refuses this value, already present in another row: enter a different value`, code);
    case "23503":
      return badQuery(`the foreign key ${q(constraint)} refuses the operation: the value does not exist in the referenced table, or linked rows depend on it; fix the value or delete the linked rows first`, code);
    case "23514":
      return badQuery(`the constraint ${q(constraint)} refuses this value: enter a value that satisfies it`, code);
    case "42501":
      return failure(code, `${verb}: insufficient rights on this table, check the rights of the project's role`);
    case "57014":
      return failure(code, `${verb}: the operation timed out, try again`);
    case "55P03":
      return failure(code, `${verb}: the table is locked by another operation, try again in a moment`);
  }
  if (code.startsWith("23")) return badQuery(`the constraint ${q(constraint)} refuses this write: fix the values you entered`, code);
  return failure(code, `${verb}: SQL error ${code}, try again; if it persists, check the server logs`);
}

// invalidColumn: the column whose value its type refuses, one conversion at a
// time; for 22001 (too long), the one whose value changes through its exact type.
async function invalidColumn(db: Db, t: Target, probe: Map<string, DbValue> | null, tooLong: boolean): Promise<string> {
  for (const n of [...(probe?.keys() ?? [])].sort()) {
    const v = probe!.get(n);
    const col = t.byName.get(n);
    if (typeof v !== "string" || !col) continue;
    try {
      const r = await db.query<[boolean]>(
        `SELECT CAST(CAST($1 AS text) AS ${t.base[n]})::text IS DISTINCT FROM CAST(CAST($1 AS text) AS ${col.type})::text`,
        [v], { rowMode: "array" });
      if (tooLong && r.rows[0][0]) return n;
    } catch (err) {
      if (sqlState(err).startsWith("22")) return n;
    }
  }
  return "";
}

async function returnedRows(db: Db, sql: string, args: unknown[]): Promise<(string | null)[][]> {
  return (await db.query<(string | null)[]>(sql, args, { rowMode: "array" })).rows;
}

// --- The three writes -------------------------------------------------------------

export function insertRow(db: Db, schema: string, table: string, values: Map<string, DbValue>): Promise<DbRowResponse> {
  return run(db, schema, table, "inserting the row", values, async (t) => {
    const names = checkValues(t, values);
    const args: unknown[] = [];
    let sql = "INSERT INTO " + t.from;
    if (names.length === 0) sql += " DEFAULT VALUES";
    else {
      const cols = names.map((n) => ident(n));
      const vals = names.map((n) => valueSQL(t, values.get(n)!, n, args));
      sql += ` (${cols.join(", ")}) VALUES (${vals.join(", ")})`;
    }
    const all = await returnedRows(db, sql + returning(t), args);
    if (all.length !== 1) throw new Error("inserting the row: no row returned");
    return { row: all[0], truncated: cutReturned(t, all[0]) };
  });
}

export function updateRow(db: Db, schema: string, table: string, key: Map<string, string>, set: Map<string, DbValue>): Promise<DbRowResponse> {
  return run(db, schema, table, "updating the row", set, async (t) => {
    const names = checkValues(t, set);
    if (names.length === 0) throw badQuery("no column to update");
    const args: unknown[] = [];
    const assigns = names.map((n) => `${ident(n)} = ${valueSQL(t, set.get(n)!, n, args)}`);
    const where = keyWhere(t, key, args);
    const all = await returnedRows(db, `UPDATE ${t.from} SET ${assigns.join(", ")} WHERE ${where}${returning(t)}`, args);
    if (all.length === 0) throw rowGone();
    if (all.length > 1) {
      throw notUnique(`${all.length} rows have this key (inherited table?), nothing was changed; make the key unique across the whole hierarchy`);
    }
    return { row: all[0], truncated: cutReturned(t, all[0]) };
  });
}

// deleteRows: all or nothing; checked before the database, as Explorer.Delete.
export function checkDeleteKeys(keys: Map<string, string>[]): void {
  if (keys.length === 0) throw badQuery("no row to delete");
  if (keys.length > MAX_DELETE_KEYS) throw badQuery(`you cannot delete more than ${MAX_DELETE_KEYS} rows at once: select fewer`);
}

export function deleteRows(db: Db, schema: string, table: string, keys: Map<string, string>[]): Promise<DbDeleteResponse> {
  checkDeleteKeys(keys);
  return run(db, schema, table, "deleting rows", null, async (t) => {
    const pk = t.st.primaryKey;
    const cols: string[][] = pk.map(() => []);
    const seen = new Set<string>();
    for (const key of keys) {
      const scratch: string[] = [];
      keyWhere(t, key, scratch);
      const id = JSON.stringify(scratch);
      if (seen.has(id)) continue;
      seen.add(id);
      scratch.forEach((v, i) => cols[i].push(v));
    }
    const pkSQL = pk.map((k) => ident(k));
    const sel = pk.map((k, i) => `CAST(u.k${i} AS ${t.base[k]})`);
    const un = pk.map((_, i) => `CAST($${i + 1} AS text[])`);
    const as = pk.map((_, i) => `k${i}`);
    const r = await db.query(
      `DELETE FROM ${t.from} WHERE (${pkSQL.join(", ")}) IN (SELECT ${sel.join(", ")} FROM unnest(${un.join(", ")}) AS u(${as.join(", ")}))`,
      cols);
    const got = r.affectedRows ?? 0;
    if (got < seen.size) throw rowGone("Some rows no longer exist: refresh the grid, nothing was deleted.");
    if (got > seen.size) {
      throw notUnique(`the deletion targeted ${seen.size} rows but would have touched ${got} (inherited table?), nothing was deleted; make the key unique across the whole hierarchy`);
    }
    return { deleted: got };
  });
}
