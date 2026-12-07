import { afterEach, beforeEach, expect, test, vi } from "vitest";
import type { PoolReport } from "../api-types";
import type { LegacyConnection as Connection, LegacyCreatedProject as CreatedProject, LegacyProject as Project } from "./legacyCacheTypes";
import { dispatch } from "./router";
import "./projects";
import { onProjectCreated, onProjectDeleted, resetState, state } from "./state";

const call = async <T,>(method: string, url: string, body?: unknown) => {
  const res = await dispatch(method, url, body === undefined ? undefined : typeof body === "string" ? body : JSON.stringify(body));
  const text = await res.text();
  return { status: res.status, body: (text ? JSON.parse(text) : null) as T };
};
const err = (code: string, message: string) => ({ error: { code, message } });

beforeEach(() => {
  resetState();
  vi.useFakeTimers({ toFake: ["Date"] });
});
afterEach(() => vi.useRealTimers());

const URL_RE = (user: string, db: string, pw: string) =>
  new RegExp(`^postgresql://${user.replace(".", "\\.")}:${pw}@db\\.example\\.com:6432/${db}\\?sslmode=verify-full$`);

test("POST projects: creates the database, shows its password once, emits the hook", async () => {
  const seen: string[] = [];
  const off = onProjectCreated((n) => seen.push(n));
  const { status, body } = await call<CreatedProject>("POST", "/api/v1/projects", { name: "billing" });
  off();
  expect(status).toBe(201);
  expect(seen).toEqual(["billing"]);
  expect(body.project).toMatchObject({ name: "billing", tables: 0, connections: 0, status: "healthy", statusReason: "", statusCause: "", lastBackupAt: null });
  expect(body.connection.passwordShown).toBe(true);
  expect(body.connection.mode).toBe("transaction");
  expect(body.connection.databaseUrl).toMatch(URL_RE("billing", "billing", "[A-Za-z0-9]{32}"));
  expect(body.connection.directUrl).toMatch(URL_RE("billing", "billing_migrate", "[A-Za-z0-9]{32}"));

  const list = await call<{ projects: Project[] }>("GET", "/api/v1/projects");
  expect(list.body.projects.map((p) => p.name)).toEqual(["analytics", "billing", "blog", "shop"]);

  // Afterwards the URLs carry the placeholder.
  const c = await call<Connection>("GET", "/api/v1/projects/billing/connection");
  expect(c.body).toEqual({
    databaseUrl: "postgresql://billing:PASSWORD@db.example.com:6432/billing?sslmode=verify-full",
    directUrl: "postgresql://billing:PASSWORD@db.example.com:6432/billing_migrate?sslmode=verify-full",
    passwordShown: false,
    mode: "transaction",
  });
});

test("POST projects: duplicate, invalid and reserved names, bad bodies refused as in Go", async () => {
  expect(await call("POST", "/api/v1/projects", { name: "shop" })).toEqual({ status: 409, body: err("project_exists", "Project shop already exists.") });
  expect(await call("POST", "/api/v1/projects", { name: "Shop" })).toEqual({
    status: 400,
    body: err("invalid_name", 'invalid project name: "Shop" must be 1 to 41 characters (lowercase letters, digits, _) and start with a letter'),
  });
  expect((await call("POST", "/api/v1/projects", { name: "postgres" })).body).toEqual(err("invalid_name", 'invalid project name: "postgres" is a reserved name'));
  expect((await call("POST", "/api/v1/projects", { name: "app_migrate" })).body).toEqual(err("invalid_name", 'invalid project name: "app_migrate" ends with _migrate'));
  expect((await call("POST", "/api/v1/projects", {})).body).toEqual(
    err("invalid_name", 'invalid project name: "" must be 1 to 41 characters (lowercase letters, digits, _) and start with a letter'),
  );
  const bad = err("bad_request", "Invalid request.");
  expect(await call("POST", "/api/v1/projects", { name: "x", extra: 1 })).toEqual({ status: 400, body: bad });
  expect(await call("POST", "/api/v1/projects", { name: 3 })).toEqual({ status: 400, body: bad });
  expect(await call("POST", "/api/v1/projects", [])).toEqual({ status: 400, body: bad });
  expect(await call("POST", "/api/v1/projects")).toEqual({ status: 400, body: bad });
  expect(state.projects).toHaveLength(3);
});

test("DELETE project: wrong confirmation refused, then deleted with the hook", async () => {
  expect(await call("DELETE", "/api/v1/projects/blog", { confirm: "blo" })).toEqual({
    status: 400, body: err("confirm_mismatch", "The retyped name does not match: nothing was deleted."),
  });
  expect(await call("DELETE", "/api/v1/projects/blog")).toEqual({ status: 400, body: err("bad_request", "Invalid request.") });
  expect(await call("DELETE", "/api/v1/projects/nope", { confirm: "nope" })).toEqual({ status: 404, body: err("project_not_found", "No project nope.") });
  const seen: string[] = [];
  const off = onProjectDeleted((n) => seen.push(n));
  expect(await call("DELETE", "/api/v1/projects/blog", { confirm: "blog", keepBackups: false })).toEqual({ status: 204, body: null });
  off();
  expect(seen).toEqual(["blog"]);
  expect((await call("GET", "/api/v1/projects/blog")).status).toBe(404);
  expect((await call("GET", "/api/v1/projects/blog/connection")).body).toEqual(err("project_not_found", "No project blog."));
});

test("GET project: body, invalid name, unknown", async () => {
  const { body } = await call<{ project: Project }>("GET", "/api/v1/projects/analytics");
  expect(body.project).toMatchObject({ name: "analytics", tables: 1, status: "warning", statusCause: "slow" });
  expect(body.project.statusReason).toMatch(/^Slow for \d+ min: \d+ ms instead of \d+ ms\.$/);
  expect((await call("GET", "/api/v1/projects/Bad")).status).toBe(400);
  expect((await call("GET", "/api/v1/projects/ghost")).status).toBe(404);
});

test("POST reset-password: a new password every time, shown", async () => {
  const a = await call<Connection>("POST", "/api/v1/projects/shop/reset-password");
  const b = await call<Connection>("POST", "/api/v1/projects/shop/reset-password");
  expect(a.status).toBe(200);
  expect(a.body.passwordShown).toBe(true);
  expect(a.body.databaseUrl).toMatch(URL_RE("shop", "shop", "[A-Za-z0-9]{32}"));
  expect(a.body.databaseUrl).not.toBe(b.body.databaseUrl);
});

test("GET pool: settings, budget and the accounts of the database", async () => {
  const { status, body } = await call<PoolReport>("GET", "/api/v1/projects/shop/pool");
  expect(status).toBe(200);
  expect(body.port).toBe(6432);
  expect(body.config).toMatchObject({ read: true, mode: "transaction", poolSize: 8, reservePoolSize: 2, maxClientConn: 1000 });
  expect(body.budget!.bases.map((b) => b.name)).toEqual(["analytics", "blog", "shop"]);
  expect(body.budget!.total).toBe(3 * 10 + 3 * 5 + 10 + 30);
  expect(body.accounts.map((a) => [a.role, a.kind, a.limit])).toEqual([
    ["shop", "application", 10],
    ["shop_migrate", "migrations", 5],
    ["shop.reporting", "account", 2],
    ["shop.worker", "account", 5],
  ]);
  expect(body.pooler.active + body.pooler.idle).toBe(body.accounts[0].open);
  expect(body.postgres.max).toBe(120);
});

// --- Cache ---------------------------------------------------------------------

const CACHE_URL = /^rediss:\/\/([a-z_0-9]+):([A-Za-z0-9]{32}|PASSWORD)@db\.example\.com:6380$/;

test("cache: two seeded databases have one, the list says so", async () => {
  const list = await call<{ projects: Project[] }>("GET", "/api/v1/projects");
  expect(list.body.projects.map((p) => [p.name, p.cache])).toEqual([["analytics", true], ["blog", false], ["shop", true]]);
  const c = await call<Connection>("GET", "/api/v1/projects/shop/connection");
  expect(c.body.cache).toEqual({ url: "rediss://shop:PASSWORD@db.example.com:6380", keyPrefix: "shop:", passwordShown: false });
  expect((await call<Connection>("GET", "/api/v1/projects/blog/connection")).body.cache).toBeUndefined();
});

test("POST projects with cache: the URL shows its password once", async () => {
  const { status, body } = await call<CreatedProject>("POST", "/api/v1/projects", { name: "billing", cache: true });
  expect(status).toBe(201);
  expect(body.project.cache).toBe(true);
  expect(body.connection.cache).toMatchObject({ keyPrefix: "billing:", passwordShown: true });
  expect(body.connection.cache?.url).toMatch(CACHE_URL);
  expect(body.connection.cache?.ca).toBeUndefined();
  expect((await call<CreatedProject>("POST", "/api/v1/projects", { name: "plain" })).body.connection.cache).toBeUndefined();
});

test("cache in IP mode carries the served certificate", async () => {
  state.domain.mode = "selfsigned";
  const { body } = await call<CreatedProject>("POST", "/api/v1/projects", { name: "billing", cache: true });
  expect(body.connection.cache?.ca).toContain("BEGIN CERTIFICATE");
});

test("cache routes: add, regenerate, remove", async () => {
  expect((await call("POST", "/api/v1/projects/shop/cache")).body).toEqual(err("cache_exists", "Database shop already has a cache."));
  const add = await call<{ url: string; keyPrefix: string; passwordShown: boolean }>("POST", "/api/v1/projects/blog/cache");
  expect(add.status).toBe(200);
  expect(add.body).toMatchObject({ keyPrefix: "blog:", passwordShown: true });
  expect(add.body.url).toMatch(CACHE_URL);
  const reset = await call<{ url: string }>("POST", "/api/v1/projects/blog/cache/reset-password");
  expect(reset.status).toBe(200);
  expect(reset.body.url).not.toBe(add.body.url);

  expect((await call("DELETE", "/api/v1/projects/blog/cache", { confirm: "nope" })).body).toEqual(err("confirm_mismatch", "The retyped name does not match: nothing was deleted."));
  expect(await call("DELETE", "/api/v1/projects/blog/cache", { confirm: "blog" })).toEqual({ status: 204, body: null });
  expect((await call("POST", "/api/v1/projects/blog/cache/reset-password")).body).toEqual(err("cache_not_found", "Database blog has no cache."));
  expect((await call("DELETE", "/api/v1/projects/blog/cache", { confirm: "blog" })).status).toBe(204);
  expect((await call("DELETE", "/api/v1/projects/ghost/cache", { confirm: "nope" })).status).toBe(400);
  expect((await call("DELETE", "/api/v1/projects/ghost/cache", { confirm: "ghost" })).status).toBe(404);
  expect((await call<{ projects: Project[] }>("GET", "/api/v1/projects")).body.projects.find((p) => p.name === "blog")?.cache).toBe(false);
  expect((await call("POST", "/api/v1/projects/ghost/cache")).status).toBe(404);
});

test("POST projects: reserved for the cache as in Go (default refused, basalith<x> with a cache 422)", async () => {
  expect(await call("POST", "/api/v1/projects", { name: "default" })).toEqual({
    status: 400, body: err("invalid_name", 'invalid project name: "default" is a reserved name'),
  });
  expect(await call("POST", "/api/v1/projects", { name: "basalithx", cache: true })).toEqual({
    status: 422, body: err("cache_name_reserved", "basalithx cannot have a cache: the name default and the names starting with basalith are reserved for Valkey."),
  });
  expect(state.projects).toHaveLength(3);
  // Without a cache, basalithx is a valid database name.
  expect((await call("POST", "/api/v1/projects", { name: "basalithx" })).status).toBe(201);
});
