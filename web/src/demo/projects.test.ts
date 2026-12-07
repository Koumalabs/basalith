import { afterEach, beforeEach, expect, test, vi } from "vitest";
import type { Connection, CreatedProject, PoolReport, Project } from "../api-types";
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

