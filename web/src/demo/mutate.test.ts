// @vitest-environment node
// Row writes of the demo explorer on real PGlite databases (mutate.go).
import { afterAll, beforeAll, expect, test } from "vitest";
import type { DbDeleteResponse, DbRowResponse, DbRowsResult, DbTablesResponse } from "../api-types";
import { dispatch } from "./router";
import "./projects";
import "./explorer";
import { resetDatabases, withDatabase } from "./pg";
import { MAX_CELL_BYTES } from "./rows";
import { findProject, projectBody, resetState } from "./state";

const call = async <T,>(method: string, url: string, body?: unknown) => {
  const res = await dispatch(method, url, body === undefined ? undefined : typeof body === "string" ? body : JSON.stringify(body));
  const text = await res.text();
  return { status: res.status, body: (text ? JSON.parse(text) : null) as T };
};
const err = (code: string, message: string) => ({ error: { code, message } });
const SHOP = "/api/v1/projects/shop/db";
const ROWS = (table: string) => `${SHOP}/tables/public/${table}/rows`;
const sql = <T,>(text: string) => withDatabase("shop", async (db) => (await db.query<T>(text)).rows);

beforeAll(async () => {
  resetState();
  await resetDatabases();
}, 60_000);
afterAll(() => resetDatabases());

test("insert, update and delete a row by its primary key", async () => {
  const ins = await call<DbRowResponse>("POST", ROWS("products"), {
    values: { sku: "SKU-90001", name: "Field Kettle", price_cents: "2450", stock: { default: true }, description: null },
  });
  expect(ins.status).toBe(200);
  const cols = ["id", "sku", "name", "description", "price_cents", "stock", "tags", "updated_at"];
  expect(ins.body.row).toHaveLength(cols.length);
  expect(ins.body.row.slice(1, 7)).toEqual(["SKU-90001", "Field Kettle", null, "2450", "0", "{}"]);
  expect(ins.body.truncated).toEqual(cols.map(() => false));
  const id = ins.body.row[0]!;

  const upd = await call<DbRowResponse>("PATCH", ROWS("products"), { key: { id }, set: { stock: "12", name: "Field Kettle 1 L" } });
  expect(upd.status).toBe(200);
  expect(upd.body.row.slice(0, 6)).toEqual([id, "SKU-90001", "Field Kettle 1 L", null, "2450", "12"]);

  // The Tables page reads the new data at once.
  const page = await call<DbRowsResult>("POST", `${ROWS("products")}/query`, { filters: [{ column: "id", op: "eq", value: id }] });
  expect(page.body.rows.map((r) => r[2])).toEqual(["Field Kettle 1 L"]);

  const del = await call<DbDeleteResponse>("DELETE", ROWS("products"), { keys: [{ id }, { id }] });
  expect(del).toEqual({ status: 200, body: { deleted: 1 } });
  expect(await sql(`SELECT 1 FROM products WHERE id = ${Number(id)}`)).toEqual([]);

  // Gone: update and delete say so, nothing changes.
  expect(await call("PATCH", ROWS("products"), { key: { id }, set: { stock: "1" } }))
    .toEqual({ status: 409, body: err("row_gone", "This row no longer exists: refresh the grid.") });
  const other = (await call<DbRowResponse>("POST", ROWS("products"), { values: { sku: "SKU-90002", name: "Mug", price_cents: "900" } })).body.row[0]!;
  expect(await call("DELETE", ROWS("products"), { keys: [{ id }, { id: other }] }))
    .toEqual({ status: 409, body: err("row_gone", "Some rows no longer exist: refresh the grid, nothing was deleted.") });
  expect(await sql(`SELECT 1 FROM products WHERE id = ${Number(other)}`)).toHaveLength(1);
}, 60_000);

test("composite key, cascade trigger and a long value cut in the returned row", async () => {
  // order_items: the trigger refreshes the order's total (its search_path is set).
  const before = await sql<{ total_cents: number }>("SELECT total_cents FROM orders WHERE id = 1");
  const ins = await call<DbRowResponse>("POST", ROWS("order_items"), { values: { order_id: "1", line: "9", product_id: "2", quantity: "3", unit_price_cents: "100" } });
  expect(ins.status).toBe(200);
  expect(ins.body.row).toEqual(["1", "9", "2", "3", "100", "300"]);
  expect((await sql<{ total_cents: number }>("SELECT total_cents FROM orders WHERE id = 1"))[0].total_cents).toBe(before[0].total_cents + 300);
  expect(await call("DELETE", ROWS("order_items"), { keys: [{ order_id: "1", line: "9" }] })).toEqual({ status: 200, body: { deleted: 1 } });

  const long = "x".repeat(MAX_CELL_BYTES + 50);
  const upd = await call<DbRowResponse>("PATCH", ROWS("products"), { key: { id: "3" }, set: { description: long } });
  expect(upd.status).toBe(200);
  expect(upd.body.row[3]).toHaveLength(MAX_CELL_BYTES);
  expect(upd.body.truncated).toEqual([false, false, false, true, false, false, false, false]);
}, 60_000);

test("refusals with the Go codes and messages", async () => {
  // No primary key (a view), unknown table.
  expect(await call("POST", ROWS("order_summaries"), { values: {} }))
    .toEqual({ status: 400, body: err("no_primary_key", "this table has no primary key: add one to edit its rows") });
  expect(await call("POST", ROWS("nope"), { values: {} }))
    .toEqual({ status: 404, body: err("not_found", 'schema or table not found: "public"."nope" does not exist, refresh the list') });
  // Columns.
  expect(await call("POST", ROWS("customers"), { values: { id: "5", email: "a@b.co" } }))
    .toEqual({ status: 400, body: err("read_only_column", 'column cannot be edited: column "id" is computed by Postgres, remove it from your input') });
  expect(await call("POST", ROWS("order_items"), { values: { line_total_cents: "5" } }))
    .toEqual({ status: 400, body: err("read_only_column", 'column cannot be edited: column "line_total_cents" is computed by Postgres, remove it from your input') });
  expect(await call("POST", ROWS("products"), { values: { colour: "red" } }))
    .toEqual({ status: 400, body: err("bad_request", 'column "colour" does not exist in this table') });
  // Keys.
  expect(await call("PATCH", ROWS("products"), { key: { id: "1" }, set: {} }))
    .toEqual({ status: 400, body: err("bad_request", "no column to update") });
  expect(await call("PATCH", ROWS("products"), { key: { sku: "SKU-00001" }, set: { stock: "1" } }))
    .toEqual({ status: 400, body: err("bad_request", 'the key contains "sku", which is not a column of the primary key (id)') });
  expect(await call("PATCH", ROWS("order_items"), { key: { order_id: "1" }, set: { quantity: "1" } }))
    .toEqual({ status: 400, body: err("bad_request", 'the key must name the whole primary key (order_id, line): "line" is missing') });
  expect(await call("DELETE", ROWS("products"), { keys: [] }))
    .toEqual({ status: 400, body: err("bad_request", "No row to delete: name at least one key.") });
  expect(await call("DELETE", ROWS("products"), { keys: Array.from({ length: 501 }, (_, i) => ({ id: String(i) })) }))
    .toEqual({ status: 400, body: err("bad_request", "you cannot delete more than 500 rows at once: select fewer") });
  // Values refused by Postgres: the message names the column or constraint, never the value.
  expect(await call("PATCH", ROWS("products"), { key: { id: "1" }, set: { price_cents: "abc" } }))
    .toEqual({ status: 400, body: err("bad_request", 'invalid value for column "price_cents", of type integer: fix the value you entered') });
  expect(await call("PATCH", ROWS("customers"), { key: { id: "1" }, set: { country: "FRA" } }))
    .toEqual({ status: 400, body: err("bad_request", 'invalid value for column "country", of type character(2): fix the value you entered') });
  expect(await call("PATCH", ROWS("products"), { key: { id: "1" }, set: { name: null } }))
    .toEqual({ status: 409, body: err("constraint_violation", 'column "name" cannot be NULL: enter a value or use its default value') });
  expect(await call("PATCH", ROWS("products"), { key: { id: "1" }, set: { sku: "SKU-00002" } }))
    .toEqual({ status: 409, body: err("constraint_violation", 'the uniqueness constraint "products_sku_key" refuses this value, already present in another row: enter a different value') });
  expect(await call("PATCH", ROWS("products"), { key: { id: "1" }, set: { price_cents: "0" } }))
    .toEqual({ status: 409, body: err("constraint_violation", 'the constraint "products_price_positive" refuses this value: enter a value that satisfies it') });
  expect(await call("DELETE", ROWS("customers"), { keys: [{ id: "1" }] }))
    .toEqual({ status: 409, body: err("constraint_violation", 'the foreign key "orders_customer_id_fkey" refuses the operation: the value does not exist in the referenced table, or linked rows depend on it; fix the value or delete the linked rows first') });
  // Bodies.
  const bad = err("bad_request", "Invalid request: the body is not the expected JSON, check the fields sent.");
  expect(await call("POST", ROWS("products"), { values: { stock: 5 } })).toEqual({ status: 400, body: bad });
  expect(await call("POST", ROWS("products"), { values: { stock: { default: false } } })).toEqual({ status: 400, body: bad });
  expect(await call("POST", ROWS("products"), { values: {}, extra: 1 })).toEqual({ status: 400, body: bad });
  expect(await call("PATCH", ROWS("products"), { key: { id: 1 }, set: { stock: "1" } })).toEqual({ status: 400, body: bad });
  expect(await call("DELETE", ROWS("products"))).toEqual({ status: 400, body: bad });
  // Nothing was written by the refusals.
  expect(await sql("SELECT name, price_cents, sku FROM products WHERE id = 1")).toEqual([
    expect.objectContaining({ sku: "SKU-00001" }),
  ]);
}, 60_000);

test("insert with default values only; a table created by SQL can be written, and shows in Tables with its rows", async () => {
  await withDatabase("shop", (db) => db.exec("CREATE TABLE notes (id serial PRIMARY KEY, body text)"));
  const ins = await call<DbRowResponse>("POST", ROWS("notes"), { values: {} });
  expect(ins).toEqual({ status: 200, body: { row: ["1", null], truncated: [false, false] } });
  // Over autovacuum's threshold (50 rows), the row estimate follows.
  await withDatabase("shop", (db) => db.exec("INSERT INTO notes (body) SELECT 'n' || g FROM generate_series(1, 60) g"));
  await call("POST", ROWS("notes"), { values: { body: "last" } });
  const t = await call<DbTablesResponse>("GET", `${SHOP}/tables?schema=public`);
  expect(t.body.tables.find((x) => x.name === "notes")?.rowsEstimate).toBe(62);
  // A text key with quotes, commas and braces goes through the unnest of the deletion.
  await withDatabase("shop", (db) => db.exec(`CREATE TABLE labels (name text PRIMARY KEY); INSERT INTO labels VALUES ('a,"b"}'), ('{c\\d}'), ('e')`));
  expect(await call("DELETE", ROWS("labels"), { keys: [{ name: 'a,"b"}' }, { name: "{c\\d}" }] })).toEqual({ status: 200, body: { deleted: 2 } });
  expect(await sql("SELECT name FROM labels")).toEqual([{ name: "e" }]);
  // The project follows its database: tables and size.
  const p = findProject("shop")!;
  expect(p.tables).toBe(6);
  const [{ n }] = await sql<{ n: number }>("SELECT pg_database_size(current_database())::float8 AS n");
  expect(projectBody(p).sizeBytes).toBe(n);
}, 60_000);
