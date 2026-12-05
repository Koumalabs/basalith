// @vitest-environment node
// The demo's SQL runs under the project's role, as the real editor does
// (internal/explorer/sql.go): the role owns the seed, what it may not do is
// refused with Postgres' own errors, and the accounts of the Accounts page are
// real roles of the project's database.
import { afterAll, beforeAll, expect, test } from "vitest";
import type { DbRunResult } from "../api-types";
import { dispatch } from "./router";
import "./projects";
import "./accounts";
import "./explorer";
import { isLoaded, onDatabaseReset, resetDatabases, withDatabase } from "./pg";
import { resetState } from "./state";

const call = async <T,>(method: string, url: string, body?: unknown) => {
  const res = await dispatch(method, url, body === undefined ? undefined : JSON.stringify(body));
  const text = await res.text();
  return { status: res.status, body: (text ? JSON.parse(text) : null) as T };
};
const run = async (sql: string, project = "shop") => {
  const r = await call<DbRunResult>("POST", `/api/v1/projects/${project}/db/query`, { sql });
  expect(r.status).toBe(200);
  return r.body;
};
const one = async (sql: string, project = "shop") => {
  const r = await run(sql, project);
  expect(r.error).toBeNull();
  return r.results.at(-1)!.rows!;
};

beforeAll(async () => {
  resetState();
  await resetDatabases();
}, 60_000);
afterAll(() => resetDatabases());

test("the editor's session is the project's role, which owns the seed", async () => {
  expect(await one("select current_user, session_user")).toEqual([["shop", "shop"]]);
  expect(await one("select count(*) from pg_class c join pg_namespace n on n.oid = c.relnamespace where n.nspname = 'public' and pg_get_userbyid(c.relowner) <> 'shop'")).toEqual([["0"]]);
  expect(await one("select rolsuper::text, rolcreaterole::text, rolcreatedb::text from pg_roles where rolname = current_user")).toEqual([["false", "false", "false"]]);
  // The project can still do what an owner does.
  expect((await run("create table notes (id int); drop table notes")).error).toBeNull();
}, 60_000);

test("what the project's role may not do is refused with Postgres' errors", async () => {
  expect((await run("create role intruder")).error).toMatchObject({ code: "42501", message: "permission denied to create role" });
  expect((await run("alter system set work_mem = '1GB'")).error).toMatchObject({ code: "42501", message: 'permission denied to set parameter "work_mem"' });
  expect((await run("drop table pg_catalog.pg_class")).error).toMatchObject({ code: "42501" });
  expect((await run("set session authorization postgres")).error).toEqual({ code: "42501", message: 'permission denied to set session authorization "postgres"' });
  expect((await run("SELECT pg_catalog.set_config('session_authorization', 'postgres', false)")).error)
    .toEqual({ code: "42501", message: 'permission denied to set session authorization "postgres"' });
  // RESET goes back to the session's own role, never above it.
  expect(await one("reset session authorization; select current_user")).toEqual([["shop"]]);
  expect(await one("select current_user")).toEqual([["shop"]]);
}, 60_000);

test("a text that escaped the guard does not keep the superuser past its request", async () => {
  // Built at run time, the statement is not seen before running: the session
  // is put back under the project's role afterwards all the same.
  await run("do $$ begin execute 'set session ' || 'authorization postgres'; end $$");
  expect(await one("select current_user, session_user")).toEqual([["shop", "shop"]]);
}, 60_000);

test("the accounts of the Accounts page are roles with their rights", async () => {
  const priv = (role: string, table: string, p: string) =>
    one(`select has_table_privilege('${role}', 'public.${table}', '${p}')::text`).then((r) => r[0][0]);
  // Seed accounts exist once the database is open.
  expect(await one("select rolname from pg_roles where rolname like 'shop.%' order by 1")).toEqual([["shop.reporting"], ["shop.worker"]]);
  expect(await priv("shop.reporting", "orders", "SELECT")).toBe("true");
  expect(await priv("shop.reporting", "orders", "INSERT")).toBe("false");
  expect(await priv("shop.worker", "orders", "INSERT")).toBe("true");
  expect(await one("select rolconnlimit::text, rolsuper::text from pg_roles where rolname = 'shop.worker'")).toEqual([["5", "false"]]);

  // Created: a custom account with one table.
  const created = await call("POST", "/api/v1/projects/shop/accounts", {
    name: "support", preset: "custom", connLimit: 3,
    tables: [{ schema: "public", table: "orders", select: true, insert: false, update: true, delete: false }],
  });
  expect(created.status).toBe(201);
  expect(await priv("shop.support", "orders", "UPDATE")).toBe("true");
  expect(await priv("shop.support", "customers", "SELECT")).toBe("false");
  // The editor can now grant to it (the project owns the tables).
  expect((await run('grant select on customers to "shop.support"')).error).toBeNull();
  expect(await priv("shop.support", "customers", "SELECT")).toBe("true");

  // Changed: read on every table; the earlier rights are gone.
  expect((await call("PUT", "/api/v1/projects/shop/accounts/support", { preset: "read", connLimit: 4 })).status).toBe(200);
  expect(await priv("shop.support", "orders", "UPDATE")).toBe("false");
  expect(await priv("shop.support", "products", "SELECT")).toBe("true");
  expect(await one("select rolconnlimit::text from pg_roles where rolname = 'shop.support'")).toEqual([["4"]]);

  // Deleted: the role is gone.
  expect((await call("DELETE", "/api/v1/projects/shop/accounts/support", { confirm: "support" })).status).toBe(204);
  expect(await one("select count(*) from pg_roles where rolname = 'shop.support'")).toEqual([["0"]]);
}, 60_000);

test("restricting a public grant revokes it in the database", async () => {
  const pub = () => one("select has_table_privilege('public', 'public.posts', 'SELECT')::text", "blog").then((r) => r[0][0]);
  expect(await pub()).toBe("true");
  expect((await call("POST", "/api/v1/projects/blog/accounts/restrict", { kind: "public_grant", object: "public.posts" })).status).toBe(200);
  expect(await pub()).toBe("false");
}, 60_000);

test("a project created in the demo has its own role; a database reopened from its seed runs under it again", async () => {
  expect((await call("POST", "/api/v1/projects", { name: "notes" })).status).toBe(201);
  expect(await one("select current_user, session_user", "notes")).toEqual([["notes", "notes"]]);
  expect(await one("create table t (id int); select pg_get_userbyid(relowner) from pg_class where relname = 't'", "notes")).toEqual([["notes"]]);
  await call("DELETE", "/api/v1/projects/notes", { confirm: "notes" });

  // As after the editor's Stop: the database ends and comes back from its seed.
  await withDatabase("shop", (db) => db.close());
  expect(await one("select current_user, session_user")).toEqual([["shop", "shop"]]);
  expect((await run("create role intruder")).error).toMatchObject({ code: "42501" });
}, 60_000);

test("at most two databases stay open; one closed with the visitor's changes is announced", async () => {
  const resets: string[] = [];
  const off = onDatabaseReset((name, seed, why) => resets.push(`${name}:${seed}:${why}`));
  await run("select 1", "blog"); // blog: an editor run counts as a change
  await one("select 1", "shop");
  await one("select 1", "analytics"); // blog, the least recent, is closed
  expect([isLoaded("shop"), isLoaded("analytics"), isLoaded("blog")]).toEqual([true, true, false]);
  expect(resets).toEqual(["blog:blog:memory"]);
  // Reopened from its seed, under its role.
  expect(await one("select current_user", "blog")).toEqual([["blog"]]);
  expect(isLoaded("shop")).toBe(false);
  off();
}, 120_000);

test("the guard reads SET SESSION AUTHORIZATION in its spellings, not in comments", async () => {
  const { sessionAuthorizationTarget: t } = await import("./sql");
  expect(t("SET SESSION AUTHORIZATION postgres")).toBe("postgres");
  expect(t('set local session authorization "Postgres"')).toBe("Postgres");
  expect(t("set session_authorization = 'shop.worker'")).toBe("shop.worker");
  expect(t("set session_authorization to postgres")).toBe("postgres");
  expect(t("do $$ begin execute 'set session authorization postgres'; end $$")).toBe("postgres");
  expect(t("select set_config('session_authorization', 'postgres', false)")).toBe("postgres");
  expect(t("set session authorization default")).toBeNull();
  expect(t("reset session authorization")).toBeNull();
  expect(t("-- set session authorization postgres\nselect 1")).toBeNull();
  expect(t("select current_setting('session_authorization')")).toBeNull();
});
