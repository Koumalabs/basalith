// @vitest-environment node
// The explorer reads on real PGlite databases (vitest runs PGlite in Node).
import { afterAll, beforeAll, expect, test } from "vitest";
import type {
  DbCatalog,
  DbExtensionList,
  DbFunctionList,
  DbIndexList,
  DbRelations,
  DbRowsResult,
  DbSchemasResponse,
  DbStructure,
  DbTablesResponse,
  DbTriggerList,
  DbTypeList,
} from "../api-types";
import { dispatch } from "./router";
import "./projects";
import "./accounts";
import "./explorer";
import { pastReads } from "./explorer";
import { isLoaded, resetDatabases, withDatabase } from "./pg";
import { cutRow, MAX_CELL_BYTES } from "./rows";
import { findProject, resetState } from "./state";

const call = async <T,>(method: string, url: string, body?: unknown) => {
  const res = await dispatch(method, url, body === undefined ? undefined : typeof body === "string" ? body : JSON.stringify(body));
  const text = await res.text();
  return { status: res.status, body: (text ? JSON.parse(text) : null) as T };
};
const err = (code: string, message: string) => ({ error: { code, message } });
const SHOP = "/api/v1/projects/shop/db";
const rowsOf = (table: string, q: unknown) => call<DbRowsResult>("POST", `${SHOP}/tables/public/${table}/rows/query`, q);

beforeAll(async () => {
  resetState();
  await resetDatabases();
}, 60_000);
afterAll(() => resetDatabases());

test("schemas and tables of the shop seed", async () => {
  expect(isLoaded("shop")).toBe(false);
  const s = await call<DbSchemasResponse>("GET", `${SHOP}/schemas`);
  expect(s).toEqual({ status: 200, body: { schemas: ["public"], truncated: false } });
  expect(isLoaded("shop")).toBe(true);

  const t = await call<DbTablesResponse>("GET", `${SHOP}/tables?schema=public`);
  expect(t.status).toBe(200);
  expect(t.body.truncated).toBe(false);
  expect(t.body.tables.map((x) => [x.name, x.kind])).toEqual([
    ["customers", "table"], ["order_items", "table"], ["order_summaries", "view"], ["orders", "table"], ["products", "table"],
  ]);
  const orders = t.body.tables.find((x) => x.name === "orders")!;
  expect(orders.rowsEstimate).toBe(2000);
  expect(orders.sizeBytes).toBeGreaterThan(100_000);

  // The project's relations and table count now come from the database.
  expect(findProject("shop")!.relations.map((r) => r.table)).toEqual(["customers", "order_items", "order_summaries", "orders", "products"]);
  expect(findProject("shop")!.tables).toBe(4);
}, 60_000);

test("tables: schema required, unknown schema, unknown and invalid project", async () => {
  expect(await call("GET", `${SHOP}/tables`)).toEqual({ status: 400, body: err("bad_request", "Specify the schema in the URL, for example ?schema=public.") });
  expect(await call("GET", `${SHOP}/tables?schema=sales`)).toEqual({
    status: 404, body: err("not_found", 'schema or table not found: schema "sales" does not exist, refresh the list'),
  });
  expect(await call("GET", "/api/v1/projects/nope/db/schemas")).toEqual({ status: 404, body: err("project_not_found", "No project nope.") });
  const bad = await call<{ error: { code: string } }>("GET", "/api/v1/projects/Bad-Name/db/schemas");
  expect(bad.status).toBe(400);
  expect(bad.body.error.code).toBe("invalid_name");
});

test("structure of orders: columns, primary key, foreign keys, indexes, constraints", async () => {
  const { status, body } = await call<DbStructure>("GET", `${SHOP}/tables/public/orders/structure`);
  expect(status).toBe(200);
  expect(body.kind).toBe("table");
  expect(body.columns.map((c) => c.name)).toEqual(["id", "customer_id", "status", "total_cents", "shipping_address", "note", "placed_at", "updated_at"]);
  expect(body.columns[0]).toMatchObject({ type: "bigint", nullable: false, identity: "by_default", generated: "", default: null });
  expect(body.columns[2]).toMatchObject({ type: "public.order_status", default: "'pending'::public.order_status" });
  expect(body.primaryKey).toEqual(["id"]);
  expect(body.foreignKeys).toEqual([
    { name: "orders_customer_id_fkey", columns: ["customer_id"], refSchema: "public", refTable: "customers", refColumns: ["id"] },
  ]);
  expect(body.indexes.map((i) => i.name)).toEqual(["orders_customer_id_idx", "orders_open_status_idx", "orders_pkey", "orders_placed_at_idx"]);
  const pkey = body.indexes.find((i) => i.name === "orders_pkey")!;
  expect(pkey).toMatchObject({ unique: true, primary: true, backsConstraint: true, definition: "CREATE UNIQUE INDEX orders_pkey ON public.orders USING btree (id)" });
  expect(pkey.scans).toBeGreaterThanOrEqual(pastReads("shop", "public", "orders_pkey"));
  expect(pastReads("shop", "public", "orders_pkey")).toBeGreaterThan(100_000);
  expect(body.constraints.map((c) => [c.name, c.type])).toEqual([["orders_pkey", "primary_key"], ["orders_customer_id_fkey", "foreign_key"]]);
  expect(body.checks).toEqual([]);

  const items = await call<DbStructure>("GET", `${SHOP}/tables/public/order_items/structure`);
  expect(items.body.primaryKey).toEqual(["order_id", "line"]);
  expect(items.body.columns.find((c) => c.name === "line_total_cents")).toMatchObject({
    generated: "stored", expression: "(quantity * unit_price_cents)", default: null,
  });
  expect(items.body.checks).toEqual([{ name: "order_items_quantity_positive", definition: "CHECK ((quantity > 0))" }]);

  expect(await call("GET", `${SHOP}/tables/public/invoices/structure`)).toEqual({
    status: 404, body: err("not_found", 'schema or table not found: "public"."invoices" does not exist, refresh the list'),
  });
});

test("rows: default page, sort, filter, pagination and totals", async () => {
  const first = await rowsOf("orders", {});
  expect(first.status).toBe(200);
  expect(first.body.rows).toHaveLength(100);
  expect(first.body).toMatchObject({ total: 2000, totalExact: true, key: ["id"], pageTruncated: false });
  expect(first.body.truncated).toBeUndefined();
  expect(first.body.rows[0][0]).toBe("1");
  expect(first.body.columns.map((c) => c.editable)).toEqual([true, true, true, true, true, true, true, true]);

  const sorted = await rowsOf("orders", { sort: [{ column: "total_cents", desc: true }], limit: 5 });
  const totals = sorted.body.rows.map((r) => Number(r[3]));
  expect(totals).toEqual([...totals].sort((a, b) => b - a));

  const pending = await rowsOf("orders", { filters: [{ column: "status", op: "eq", value: "pending" }], limit: 500 });
  expect(pending.body.rows.every((r) => r[2] === "pending")).toBe(true);
  expect(pending.body.total).toBe(pending.body.rows.length);
  expect(pending.body.totalExact).toBe(true);

  const page2 = await rowsOf("orders", { limit: 10, offset: 10 });
  expect(page2.body.rows.map((r) => r[0])).toEqual(["11", "12", "13", "14", "15", "16", "17", "18", "19", "20"]);

  const like = await rowsOf("customers", { filters: [{ column: "email", op: "contains", value: "clark1@" }] });
  expect(like.body.rows.length).toBeGreaterThan(0);
  expect(like.body.rows.every((r) => r[1]!.includes("clark1"))).toBe(true);
  // GENERATED ALWAYS identity: read-only.
  expect(like.body.columns[0]).toEqual({ name: "id", type: "bigint", editable: false });

  const nulls = await rowsOf("orders", { filters: [{ column: "note", op: "is_not_null" }], limit: 500 });
  expect(nulls.body.rows.length).toBeGreaterThan(50);
  expect(nulls.body.rows.every((r) => r[5] !== null)).toBe(true);

  // A view: no key, nothing editable.
  const view = await rowsOf("order_summaries", { limit: 3 });
  expect(view.body.key).toEqual([]);
  expect(view.body.columns.every((c) => !c.editable)).toBe(true);
  expect(view.body.total).toBe(2000);
});

test("rows: a long value is cut at the Go limit and marked", async () => {
  const { body } = await rowsOf("products", { filters: [{ column: "sku", op: "eq", value: "SKU-00010" }] });
  expect(body.rows).toHaveLength(1);
  const d = body.columns.findIndex((c) => c.name === "description");
  expect(new TextEncoder().encode(body.rows[0][d]!).length).toBe(MAX_CELL_BYTES);
  expect(body.truncated).toEqual([body.columns.map((_, i) => i === d)]);

  // Cut on a character boundary.
  const cells = ["e".repeat(9) + "é" + "x".repeat(20)];
  expect(cutRow(cells, 10)).toEqual({ cut: [true], size: 16 + 9 });
  expect(cells[0]).toBe("e".repeat(9));
});

test("rows: refusals with the Go codes and messages", async () => {
  const bad = (message: string) => ({ status: 400, body: err("bad_request", message) });
  expect(await rowsOf("orders", { limit: 501 })).toEqual(bad("the page must hold from 1 to 500 rows"));
  expect(await rowsOf("orders", { offset: -1 })).toEqual(bad("the offset cannot be negative"));
  expect(await rowsOf("orders", { filters: [{ column: "nope", op: "eq", value: "1" }] })).toEqual(bad('column "nope" does not exist in this table'));
  expect(await rowsOf("orders", { sort: [{ column: "nope", desc: false }] })).toEqual(bad('column "nope" does not exist in this table'));
  expect(await rowsOf("orders", { filters: [{ column: "id", op: "like", value: "1" }] })).toEqual(
    bad('operator "like" does not exist: use eq, neq, lt, lte, gt, gte, contains, is_null or is_not_null'),
  );
  expect(await rowsOf("orders", { filters: [{ column: "id", op: "eq" }] })).toEqual(bad('the filter on "id" needs a value'));
  expect(await rowsOf("orders", { filters: [{ column: "total_cents", op: "gt", value: "lots" }] })).toEqual(
    bad("Invalid value for column total_cents: it must be of type integer"),
  );
  expect(await rowsOf("orders", { filters: [{ column: "status", op: "eq", value: "lost" }] })).toEqual(
    bad("Invalid value for column status: it must be of type public.order_status"),
  );
  const tooMany = Array.from({ length: 51 }, () => ({ column: "id", op: "is_null" }));
  expect(await rowsOf("orders", { filters: tooMany })).toEqual(bad("too many filters or sorts (50 filters and 10 sorts at most)"));
  const badBody = { status: 400, body: err("bad_request", "Invalid request: the body is not the expected JSON, check the fields sent.") };
  expect(await rowsOf("orders", { limit: "ten" })).toEqual(badBody);
  expect(await rowsOf("orders", { extra: 1 })).toEqual(badBody);
  expect(await call("POST", `${SHOP}/tables/public/orders/rows/query`)).toEqual(badBody);
  expect(await rowsOf("invoices", {})).toEqual({
    status: 404, body: err("not_found", 'schema or table not found: "public"."invoices" does not exist, refresh the list'),
  });
});

test("Structure section of shop: relations, indexes, functions, triggers, types, extensions", async () => {
  const rel = await call<DbRelations>("GET", `${SHOP}/relations`);
  expect(rel.body.tables.map((t) => t.name)).toEqual(["customers", "order_items", "orders", "products"]);
  expect(rel.body.tables.find((t) => t.name === "orders")!.columns.find((c) => c.name === "status")).toEqual({
    name: "status", type: "public.order_status", nullable: false, primaryKey: false, enum: true,
  });
  expect(rel.body.foreignKeys.map((f) => [f.name, f.indexed])).toEqual([
    ["order_items_order_id_fkey", true], ["order_items_product_id_fkey", false], ["orders_customer_id_fkey", true],
  ]);

  const ix = await call<DbIndexList>("GET", `${SHOP}/indexes`);
  expect(ix.body.indexes).toHaveLength(12);
  expect(ix.body.unindexedForeignKeys.map((f) => f.name)).toEqual(["order_items_product_id_fkey"]);
  const unused = ix.body.indexes.filter((i) => i.scans === 0).map((i) => i.name);
  expect(unused).toEqual(["customers_country_idx"]);
  expect(ix.body.indexes.find((i) => i.name === "customers_lower_name_idx")!.columns).toEqual(["lower(full_name)"]);
  expect(ix.body.indexes.find((i) => i.name === "orders_open_status_idx")!.predicate).toContain("pending");
  expect(Date.now() - Date.parse(ix.body.statsSince)).toBeGreaterThan(20 * 86_400_000);

  const fn = await call<DbFunctionList>("GET", `${SHOP}/functions`);
  expect(fn.body.functions.map((f) => [f.key, f.kind, f.language, f.volatility])).toEqual([
    ["public.order_total(bigint)", "function", "sql", "stable"],
    ["public.refresh_order_total()", "function", "plpgsql", "volatile"],
    ["public.restock(bigint, integer)", "procedure", "plpgsql", "volatile"],
    ["public.set_updated_at()", "function", "plpgsql", "volatile"],
  ]);
  expect(fn.body.functions[0].definition).toContain("CREATE OR REPLACE FUNCTION public.order_total(p_order_id bigint)");

  const tr = await call<DbTriggerList>("GET", `${SHOP}/triggers`);
  expect(tr.body.triggers.map((t) => [t.table, t.name, t.timing, t.events.join(","), t.forEach, t.functionKey])).toEqual([
    ["order_items", "order_items_refresh_total", "AFTER", "INSERT,DELETE,UPDATE", "ROW", "public.refresh_order_total()"],
    ["orders", "orders_set_updated_at", "BEFORE", "UPDATE", "ROW", "public.set_updated_at()"],
    ["products", "products_set_updated_at", "BEFORE", "UPDATE", "ROW", "public.set_updated_at()"],
  ]);

  const ty = await call<DbTypeList>("GET", `${SHOP}/types`);
  expect(ty.body.types.map((t) => [t.name, t.kind])).toEqual([["email_address", "domain"], ["order_status", "enum"]]);
  expect(ty.body.types[1].values).toEqual(["pending", "paid", "shipped", "delivered", "cancelled", "refunded"]);
  expect(ty.body.types[1].usedBy).toEqual([
    { schema: "public", table: "order_summaries", column: "status" },
    { schema: "public", table: "orders", column: "status" },
  ]);
  expect(ty.body.types[0]).toMatchObject({
    baseType: "text",
    checks: ["CHECK ((VALUE ~ '^[^@ ]+@[^@ ]+[.][a-z]+$'::text))"],
    usedBy: [{ schema: "public", table: "customers", column: "email" }, { schema: "public", table: "order_summaries", column: "email" }],
  });

  const ex = await call<DbExtensionList>("GET", `${SHOP}/extensions`);
  expect(ex.body.installed.map((e) => e.name)).toEqual(["plpgsql"]);
  // The contrib subset of contrib.ts, as a real server lists its contrib.
  expect(ex.body.available.map((e) => e.name)).toEqual([
    "btree_gin", "btree_gist", "citext", "fuzzystrmatch", "hstore", "ltree", "pg_trgm", "tablefunc", "unaccent", "uuid-ossp",
  ]);
  expect(ex.body.truncated).toBe(false);

  const c = await call<DbCatalog>("GET", `${SHOP}/catalog`);
  expect(c.body.schemas[0].tables.map((t) => t.name)).toEqual(["customers", "order_items", "order_summaries", "orders", "products"]);
  expect(c.body.schemas[0].tables[0].columns[0]).toEqual({ name: "id", type: "bigint", nullable: false, default: null, primaryKey: true });
});

test("blog grants SELECT on posts to PUBLIC until the warning is restricted; analytics has 20,000 events", async () => {
  const grant = () => withDatabase("blog", async (db) => (await db.query<{ g: boolean }>("SELECT has_table_privilege('public', 'public.posts', 'SELECT') AS g")).rows[0].g);
  expect(await grant()).toBe(true);
  const r = await call("POST", "/api/v1/projects/blog/accounts/restrict", { kind: "public_grant", object: "public.posts" });
  expect(r.status).toBe(200);
  expect(await grant()).toBe(false);

  const t = await call<DbTablesResponse>("GET", "/api/v1/projects/analytics/db/tables?schema=public");
  expect(t.body.tables).toHaveLength(1);
  expect(t.body.tables[0].rowsEstimate).toBeGreaterThan(19_000);
  expect(t.body.tables[0].rowsEstimate).toBeLessThan(21_000);
  const ev = await call<DbRowsResult>("POST", "/api/v1/projects/analytics/db/tables/public/events/rows/query", {
    filters: [{ column: "name", op: "eq", value: "purchase" }], limit: 1,
  });
  expect(JSON.parse(ev.body.rows[0][6]!)).toMatchObject({ currency: "USD" });
}, 60_000);

test("a database created in the demo is empty; a deleted one is dropped and comes back empty", async () => {
  expect((await call("POST", "/api/v1/projects", { name: "billing" })).status).toBe(201);
  expect(isLoaded("billing")).toBe(false);
  expect(await call("GET", "/api/v1/projects/billing/db/tables?schema=public")).toEqual({ status: 200, body: { tables: [], truncated: false } });
  expect((await call<DbRelations>("GET", "/api/v1/projects/billing/db/relations")).body).toEqual({ tables: [], foreignKeys: [], truncated: false });

  expect((await call("DELETE", "/api/v1/projects/shop", { confirm: "shop" })).status).toBe(204);
  await new Promise((r) => setTimeout(r, 0));
  expect(isLoaded("shop")).toBe(false);
  expect(await call("GET", `${SHOP}/schemas`)).toEqual({ status: 404, body: err("project_not_found", "No project shop.") });
  expect((await call("POST", "/api/v1/projects", { name: "shop" })).status).toBe(201);
  expect(await call("GET", `${SHOP}/tables?schema=public`)).toEqual({ status: 200, body: { tables: [], truncated: false } });
  expect(findProject("shop")!.tables).toBe(0);
}, 60_000);
