// @vitest-environment node
// The SQL editor of the demo on real PGlite databases (sql.go).
import { afterAll, beforeAll, expect, test } from "vitest";
import type { DbRunResult, DbTablesResponse } from "../api-types";
import { rowSQL } from "../pages/explorer/fullRow";
import { dispatch } from "./router";
import "./projects";
import "./accounts";
import "./explorer";
import { ensureDatabase, isLoaded, resetDatabases } from "./pg";
import { MAX_CELL_BYTES } from "./rows";
import { commandName, copiesFromStdin, lineColumn } from "./sql";
import { findProject, projectBody, resetState } from "./state";

const call = async <T,>(method: string, url: string, body?: unknown) => {
  const res = await dispatch(method, url, body === undefined ? undefined : typeof body === "string" ? body : JSON.stringify(body));
  const text = await res.text();
  return { status: res.status, body: (text ? JSON.parse(text) : null) as T };
};
const err = (code: string, message: string) => ({ error: { code, message } });
const SHOP = "/api/v1/projects/shop/db";
const run = async (sql: string) => {
  const r = await call<DbRunResult>("POST", `${SHOP}/query`, { sql });
  expect(r.status).toBe(200);
  expect(r.body.elapsedMs).toBeGreaterThanOrEqual(0);
  return r.body;
};

beforeAll(async () => {
  resetState();
  await resetDatabases();
}, 60_000);
afterAll(() => resetDatabases());

test("the size a project shows before its database is loaded is the size PGlite measures once loaded", async () => {
  for (const name of ["shop", "blog", "analytics"]) {
    const p = findProject(name)!;
    expect(isLoaded(name)).toBe(false);
    const seeded = projectBody(p).sizeBytes;
    await ensureDatabase(name);
    const loaded = projectBody(p).sizeBytes;
    expect(p.measured).toHaveLength(1);
    expect(Math.abs(loaded - seeded) / loaded).toBeLessThan(0.01);
  }
}, 60_000);

test("a query: columns with their types, text cells, command and count", async () => {
  const r = await run("select id, status, total_cents, note from orders order by id limit 3");
  expect(r.error).toBeNull();
  expect(r.truncated).toBe(false);
  expect(r.results).toHaveLength(1);
  const [res] = r.results;
  expect(res).toMatchObject({ command: "SELECT", rowsAffected: 3, truncated: false });
  expect(res.columns).toEqual([
    { name: "id", type: "bigint" }, { name: "status", type: "order_status" }, { name: "total_cents", type: "integer" }, { name: "note", type: "text" },
  ]);
  expect(res.rows!.map((row) => row[0])).toEqual(["1", "2", "3"]);
  expect(res.rows!.every((row) => row.every((c) => c === null || typeof c === "string"))).toBe(true);
}, 60_000);

test("two statements: one result each; a statement without rows has empty columns and rows", async () => {
  const r = await run("create temporary table scratch (n int); insert into scratch select generate_series(1, 4); select count(*) from scratch;");
  expect(r.error).toBeNull();
  expect(r.results.map((x) => [x.command, x.rowsAffected])).toEqual([["CREATE TABLE", 0], ["INSERT", 4], ["SELECT", 1]]);
  expect(r.results[0]).toMatchObject({ columns: [], rows: [] });
  expect(r.results[2].rows).toEqual([["4"]]);
  // The editor's session is disposable: the temporary table is gone afterwards.
  const again = await run("select count(*) from scratch");
  expect(again.error).toMatchObject({ code: "42P01", message: 'relation "scratch" does not exist', position: 22, line: 1, column: 22 });
}, 60_000);

test("a syntax error: SQLSTATE, message, position, line and column; nothing of the batch is run", async () => {
  const sql = "insert into products (sku, name, price_cents) values ('SKU-99999', 'Lamp', 1500);\nselect 1;\n  selec 2";
  const r = await run(sql);
  expect(r.results).toEqual([]);
  expect(r.error).toEqual({ code: "42601", message: 'syntax error at or near "selec"', position: sql.indexOf("selec 2") + 1, line: 3, column: 3 });
  expect((await run("select count(*) from products where sku = 'SKU-99999'")).results[0].rows).toEqual([["0"]]);
}, 60_000);

test("a runtime error keeps the results before it, with detail and hint; the implicit transaction is rolled back", async () => {
  const r = await run("select 1 as one; select 1/0; select 2");
  expect(r.results.map((x) => x.rows)).toEqual([[["1"]]]);
  expect(r.error).toEqual({ code: "22012", message: "division by zero" });

  const dup = await run("insert into customers (email, full_name, country) values ('abigail.clark1@example.org', 'A', 'US')");
  expect(dup.error).toMatchObject({ code: "23505", detail: "Key (email)=(abigail.clark1@example.org) already exists." });

  const hint = await run("select 1::int + 'x'::text");
  expect(hint.error).toEqual({
    code: "42883", message: "operator does not exist: integer + text", position: 15, line: 1, column: 15,
    detail: "No operator of that name accepts the given argument types.", hint: "You might need to add explicit type casts.",
  });

  // A transaction the text leaves open is rolled back, as when the connection closes.
  const open = await run("begin; update products set stock = 999 where id = 1; select stock from products where id = 1");
  expect(open.results.at(-1)!.rows).toEqual([["999"]]);
  expect((await run("select stock from products where id = 1")).results[0].rows).not.toEqual([["999"]]);
}, 60_000);

test("caps: 1,000 rows per result, cells not cut, 100 results", async () => {
  const r = await run("select g from generate_series(1, 1500) g; select 'after'");
  expect(r.truncated).toBe(true);
  expect(r.results[0].truncated).toBe(true);
  expect(r.results[0].rows).toHaveLength(1000);
  expect(r.results[0].rowsAffected).toBe(1500);
  expect(r.results[1]).toMatchObject({ rows: [["after"]], truncated: false });

  const long = await run(`select repeat('x', ${MAX_CELL_BYTES * 3})`);
  expect(long.results[0].rows![0][0]).toHaveLength(MAX_CELL_BYTES * 3);
  expect(long.truncated).toBe(false);

  const many = await run(Array.from({ length: 105 }, (_, i) => `select ${i}`).join(";"));
  expect(many.results).toHaveLength(100);
  expect(many.truncated).toBe(true);

  // 5 MB per result.
  const big = await run("select repeat('y', 100000) from generate_series(1, 60)");
  expect(big.results[0].truncated).toBe(true);
  expect(big.results[0].rows!.length).toBe(52);
}, 60_000);

test("refusals before running, as Run does", async () => {
  expect(await call("POST", `${SHOP}/query`, { sql: "  \n" })).toEqual({ status: 400, body: err("bad_request", "write a query before running") });
  expect(await call("POST", `${SHOP}/query`, { sql: "select 1\0" })).toEqual({ status: 400, body: err("bad_request", "the text contains a null character, remove it") });
  expect(await call("POST", `${SHOP}/query`, { sql: `select '${"a".repeat(200 * 1024)}'` }))
    .toEqual({ status: 400, body: err("bad_request", "the text is over 200 KB, split it into several runs") });
  expect(await call("POST", `${SHOP}/query`, { query: "select 1" }))
    .toEqual({ status: 400, body: err("bad_request", "Invalid request: the body is not the expected JSON, check the fields sent.") });
  expect(await call("POST", "/api/v1/projects/nope/db/query", { sql: "select 1" })).toEqual({ status: 404, body: err("project_not_found", "No project nope.") });
  // Empty statements give no result.
  expect((await run(";")).results).toEqual([]);
}, 60_000);

test("COPY FROM STDIN ends as on a real server, without running; the database keeps working", async () => {
  expect(copiesFromStdin("copy orders from stdin")).toBe(true);
  expect(copiesFromStdin("COPY orders (id) FROM\n STDIN WITH (FORMAT csv)")).toBe(true);
  expect(copiesFromStdin("select 'copy x from stdin'")).toBe(false);
  expect(copiesFromStdin("-- copy x from stdin\nselect 1")).toBe(false);
  expect(copiesFromStdin("copy (select 1) to stdout")).toBe(false);
  const r = await run("copy orders from stdin");
  expect(r).toMatchObject({ results: [], error: { code: "57014", message: "The query ran over 30 s and was stopped. Add a LIMIT or an index." } });
  const out = await run("copy (select 1) to stdout");
  expect(out.results).toEqual([{ command: "COPY", rowsAffected: 1, columns: [], rows: [], truncated: false }]);
  expect((await run("select 1")).results[0].rows).toEqual([["1"]]);
}, 60_000);

test("DDL from the editor shows in Tables, the project's table count, relations and size", async () => {
  const r = await run("create table notes (id serial primary key, body text); insert into notes (body) values ('first')");
  expect(r.error).toBeNull();
  const t = await call<DbTablesResponse>("GET", `${SHOP}/tables?schema=public`);
  expect(t.body.tables.map((x) => x.name)).toContain("notes");
  const p = findProject("shop")!;
  expect(p.tables).toBe(5);
  expect(p.relations.map((x) => x.table)).toContain("notes");
  const accounts = await call<{ tables: { table: string }[] }>("GET", "/api/v1/projects/shop/accounts");
  expect(JSON.stringify(accounts.body)).toContain("notes");

  // A DROP takes it back.
  await run("drop table notes");
  expect(findProject("shop")!.tables).toBe(4);
  expect(findProject("shop")!.relations.map((x) => x.table)).not.toContain("notes");
}, 60_000);

test("the full value of a cut cell, read by the grid through the editor (fullRow.ts)", async () => {
  const columns = ["id", "sku", "description"];
  const r = await run(rowSQL("public", "products", columns, { id: "10" }));
  expect(r.error).toBeNull();
  expect(r.results.map((x) => x.command)).toEqual(["SET", "SELECT"]);
  const [row] = r.results[1].rows!;
  expect(row[1]).toBe("SKU-00010");
  expect(row[2]!.length).toBeGreaterThan(MAX_CELL_BYTES);
}, 60_000);

test("helpers: command names and positions", () => {
  expect(commandName("INSERT 0 3")).toBe("INSERT");
  expect(commandName("SELECT 12")).toBe("SELECT");
  expect(commandName("CREATE TABLE")).toBe("CREATE TABLE");
  expect(lineColumn("select 1;\nselec", 11)).toEqual({ line: 2, column: 1 });
  expect(lineColumn("select '\u4e2d';\n  x", 15)).toEqual({ line: 2, column: 3 });
});

test("a contrib extension listed as available installs from the editor", async () => {
  const out = await run("create extension pg_trgm; select similarity('backup', 'backups') > 0.5 as close");
  expect(out.error).toBeNull();
  expect(out.results[1].rows).toEqual([["t"]]);
  await run("drop extension pg_trgm");
}, 60_000);
