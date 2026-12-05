// Explorer routes of the demo (internal/api/explorer.go): the reads of the
// Tables page, the Structure section and the editor's catalog, answered by
// the project's PGlite database (pg.ts). Same routes, parameter checks, error
// codes and messages, and empty arrays as the Go. The row writes (mutate.ts)
// and the SQL editor (sql.ts) too; after them, the project's row estimates,
// table count, relations and size are read again (pg.ts afterWrite), as the
// Go invalidates the table count.
import type { DbIndexList, DbRowsQuery, DbStructure } from "../api-types";
import * as cat from "./catalog";
import { decodeStrict, type Fields } from "./decode";
import { ExplorerError } from "./exerr";
import { BodyError, checkDeleteKeys, deleteRows, insertRow, keyList, msgNoKeys, stringMap, updateRow, valuesMap } from "./mutate";
import { afterWrite, forgetDatabase, seedOf, withDatabase, type Db } from "./pg";
import { fail, ok, route, type DemoRequest, type DemoResponse } from "./router";
import { readRows, rowsQuery } from "./rows";
import { checkText, LostDatabase, runSQL } from "./sql";
import { SERVER, findProject, loadedAt, msgProjectNotFound, validateProjectName } from "./state";

export const DB = "/api/v1/projects/{name}/db";
export const TBL = `${DB}/tables/{schema}/{table}`;

// msgBadBody of explorer.go (not the "Invalid request." of the other routes).
export const msgBadBody = "Invalid request: the body is not the expected JSON, check the fields sent.";
const msgSchemaRequired = "Specify the schema in the URL, for example ?schema=public.";
// maxDBBodyBytes and msgBodyTooLarge (the /db routes).
const MAX_DB_BODY_BYTES = 1 << 20;
const msgBodyTooLarge = "The request body is over 1 MB: send less data at a time.";

// Thrown by a handler for an answer decided before the database (bad body,
// missing parameter): the Go httpErr.
export const httpErr = (status: number, code: string, message: string) => new ExplorerError(status, code, message);

// decodeBody: decodeJSON + badBody of explorer.go.
export function decodeBody(req: DemoRequest, fields: Fields): Record<string, unknown> {
  if (req.body !== undefined && new TextEncoder().encode(JSON.stringify(req.body)).length > MAX_DB_BODY_BYTES) {
    throw httpErr(413, "body_too_large", msgBodyTooLarge);
  }
  const d = decodeStrict(req.body, fields);
  if (!d) throw httpErr(400, "bad_request", msgBadBody);
  return d;
}

type ExHandler = (req: DemoRequest, project: string) => Promise<unknown>;

// explore: the project name checked (400 invalid_name), the handler run, its
// error translated (explorerError). The project is looked up when the
// database is needed, after the body, as the Go connection does.
export function explore(h: ExHandler): (req: DemoRequest) => Promise<DemoResponse> {
  return async (req) => {
    const name = req.params.name;
    const bad = validateProjectName(name);
    if (bad) return fail(400, "invalid_name", bad);
    try {
      return ok(await h(req, name));
    } catch (err) {
      if (err instanceof ExplorerError) return fail(err.status, err.code, err.message);
      throw err; // 500 internal, as writeInternal
    }
  };
}

// The database of an existing project, to itself for the request.
export function onProject<T>(project: string, fn: (db: Db) => Promise<T>): Promise<T> {
  if (!findProject(project)) throw new ExplorerError(404, "project_not_found", msgProjectNotFound(project));
  return withDatabase(project, fn);
}

// --- Index reads of the demo server's past ------------------------------------
//
// pg_stat_user_indexes counts the reads since the server started; the demo
// server has been up for days but its PGlite databases since the page load.
// Each seed index gets the reads of those days (per day below, 0 for the one
// no query uses), on top of what PGlite counted since. The indexes behind the
// statements of data/queries.ts read as often as those statements run.
const READS_PER_DAY: Record<string, Record<string, number>> = {
  shop: {
    "public.customers_pkey": 41_200, "public.customers_email_key": 1_000, "public.customers_country_idx": 0,
    "public.customers_lower_name_idx": 184, "public.products_pkey": 52_300, "public.products_sku_key": 912,
    "public.products_tags_idx": 263, "public.orders_pkey": 38_100, "public.orders_customer_id_idx": 2_160,
    "public.orders_placed_at_idx": 2_090, "public.orders_open_status_idx": 1_310, "public.order_items_pkey": 61_400,
  },
  blog: {
    "public.authors_pkey": 100_800, "public.authors_email_key": 38, "public.posts_pkey": 9_830, "public.posts_slug_key": 100_800,
    "public.posts_author_id_idx": 307, "public.posts_published_at_idx": 74_400, "public.comments_pkey": 905,
    "public.comments_post_id_idx": 93_600,
  },
  analytics: {
    "public.events_pkey": 118, "public.events_occurred_at_idx": 31_000, "public.events_name_occurred_at_idx": 2_420,
    "public.events_properties_idx": 86,
  },
};
const upDays = (loadedAt - SERVER.bootedAt) / 86_400_000;

export function pastReads(project: string, schema: string, index: string): number {
  const seed = seedOf(project);
  const perDay = seed ? READS_PER_DAY[seed][`${schema}.${index}`] : undefined;
  return perDay ? Math.round(perDay * upDays) : 0;
}

// --- Routes -------------------------------------------------------------------

route("GET", `${DB}/schemas`, explore((_req, p) => onProject(p, cat.schemas)));

route("GET", `${DB}/tables`, explore((req, p) => {
  const schema = req.query.get("schema") ?? "";
  if (schema === "") throw httpErr(400, "bad_request", msgSchemaRequired);
  return onProject(p, (db) => cat.tables(db, schema));
}));

route("GET", `${DB}/catalog`, explore((_req, p) => onProject(p, cat.catalog)));

route("GET", `${DB}/relations`, explore((_req, p) => onProject(p, cat.relations)));

route("GET", `${DB}/indexes`, explore(async (_req, p) => {
  const list: DbIndexList = await onProject(p, (db) => cat.indexes(db, new Date(SERVER.bootedAt)));
  for (const i of list.indexes) i.scans += pastReads(p, i.schema, i.name);
  return list;
}));

route("GET", `${DB}/functions`, explore((_req, p) => onProject(p, cat.functions)));
route("GET", `${DB}/triggers`, explore((_req, p) => onProject(p, cat.triggers)));
route("GET", `${DB}/types`, explore((_req, p) => onProject(p, cat.types)));
route("GET", `${DB}/extensions`, explore((_req, p) => onProject(p, cat.extensions)));

route("GET", `${TBL}/structure`, explore(async (req, p) => {
  const { schema, table } = req.params;
  const st: DbStructure = await onProject(p, (db) => cat.structure(db, schema, table));
  for (const i of st.indexes) i.scans += pastReads(p, schema, i.name);
  return st;
}));

const filterFields: Fields = { column: "string", op: "string", value: "string" };
const sortFields: Fields = { column: "string", desc: "bool" };

route("POST", `${TBL}/rows/query`, explore((req, p) => {
  const body = decodeBody(req, { filters: { array: filterFields }, sort: { array: sortFields }, limit: "int", offset: "int" });
  const q = rowsQuery(body as DbRowsQuery);
  const { schema, table } = req.params;
  return onProject(p, (db) => readRows(db, schema, table, q));
}));

// --- Writes ---------------------------------------------------------------------

// decodeWith: the body decoded, then its map fields (cellValue, key maps);
// any Go decoding error is the same 400.
function decodeWith<T>(req: DemoRequest, fields: Fields, read: (body: Record<string, unknown>) => T): T {
  const body = decodeBody(req, fields);
  try {
    return read(body);
  } catch (err) {
    if (err instanceof BodyError) throw httpErr(400, "bad_request", msgBadBody);
    throw err;
  }
}

// A write on the project's database, then what the server notices after it,
// failed or not. A database that stopped under the request is forgotten.
async function write<T>(project: string, fn: (db: Db) => Promise<T>): Promise<T> {
  let out: T;
  try {
    out = await onProject(project, fn);
  } catch (err) {
    if (err instanceof LostDatabase) await forgetDatabase(project);
    else if (findProject(project)) await afterWrite(project);
    throw err;
  }
  await afterWrite(project);
  return out;
}

route("POST", `${TBL}/rows`, explore((req, p) => {
  const values = decodeWith(req, { values: "any" }, (b) => valuesMap(b.values));
  const { schema, table } = req.params;
  return write(p, (db) => insertRow(db, schema, table, values));
}));

route("PATCH", `${TBL}/rows`, explore((req, p) => {
  const { key, set } = decodeWith(req, { key: "any", set: "any" }, (b) => ({ key: stringMap(b.key), set: valuesMap(b.set) }));
  const { schema, table } = req.params;
  return write(p, (db) => updateRow(db, schema, table, key, set));
}));

route("DELETE", `${TBL}/rows`, explore((req, p) => {
  const keys = decodeWith(req, { keys: "any" }, (b) => keyList(b.keys));
  if (keys.length === 0) throw httpErr(400, "bad_request", msgNoKeys);
  checkDeleteKeys(keys);
  const { schema, table } = req.params;
  return write(p, (db) => deleteRows(db, schema, table, keys));
}));

// --- SQL editor -----------------------------------------------------------------

route("POST", `${DB}/query`, explore(async (req, p) => {
  const body = decodeBody(req, { sql: "string" });
  const sql = (body.sql as string | undefined) ?? "";
  checkText(sql);
  // The text can change the structure even when it fails midway: the
  // project is read again in every case (write).
  return write(p, (db) => runSQL(db, sql, req.signal));
}));
