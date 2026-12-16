import { beforeEach, expect, test } from "vitest";
import type { AccountsResponse, CreatedAccount, ResetAccountPassword, RestrictResponse, UpdatedAccount } from "../api-types";
import { dispatch } from "./router";
import "./accounts";
import { resetState, state } from "./state";

const call = async <T,>(method: string, url: string, body?: unknown) => {
  const res = await dispatch(method, url, body === undefined ? undefined : JSON.stringify(body));
  const text = await res.text();
  return { status: res.status, body: (text ? JSON.parse(text) : null) as T };
};
const err = (code: string, message: string) => ({ error: { code, message } });
const A = "/api/v1/projects/shop/accounts";

beforeEach(() => resetState());

test("GET accounts: owner, accounts sorted, tables, warnings", async () => {
  const { status, body } = await call<AccountsResponse>("GET", A);
  expect(status).toBe(200);
  expect(body.owner).toEqual({ role: "shop" });
  expect(body.accounts.map((a) => [a.role, a.preset, a.allTables, a.connLimit])).toEqual([
    ["shop.reporting", "read", true, 2],
    ["shop.worker", "write", true, 5],
  ]);
  expect(body.tables.map((t) => t.table)).toEqual(["customers", "order_items", "order_summaries", "orders", "products"]);
  expect(body.warnings).toEqual([]);
  const blog = await call<AccountsResponse>("GET", "/api/v1/projects/blog/accounts");
  expect(blog.body.warnings.map((w) => [w.kind, w.object, w.restrictable])).toEqual([["public_grant", "public.posts", true]]);
  expect((await call("GET", "/api/v1/projects/ghost/accounts")).body).toEqual(err("project_not_found", "No project ghost."));
});

test("POST accounts: a restricted (custom) account, credentials once", async () => {
  const { status, body } = await call<CreatedAccount>("POST", A, {
    name: "support", preset: "custom", connLimit: 3,
    tables: [{ schema: "public", table: "orders", select: true, insert: false, update: true, delete: false }, { schema: "public", table: "customers", select: true, insert: false, update: false, delete: false }],
  });
  expect(status).toBe(201);
  const pw = body.credentials.password;
  expect(pw).toMatch(/^[A-Za-z0-9]{32}$/);
  expect(body.credentials).toEqual({
    role: "shop.support",
    password: pw,
    appUrl: `postgresql://shop.support:${pw}@db.example.com:6432/shop?sslmode=verify-full`,
    sessionUrl: `postgresql://shop.support:${pw}@db.example.com:6432/shop_migrate?sslmode=verify-full&sslrootcert=system`,
    pgDump: `pg_dump --format=custom --file=shop.dump "postgresql://shop.support:${pw}@db.example.com:6432/shop_migrate?sslmode=verify-full&sslrootcert=system"`,
  });
  expect(body.account).toMatchObject({ name: "support", preset: "custom", marked: "custom", allTables: false, connLimit: 3, openConnections: 0 });
  expect(body.account!.tables.map((t) => t.table)).toEqual(["customers", "orders"]);
  // Counted by the pool budget.
  expect(state.projects.find((p) => p.name === "shop")!.accounts.map((a) => a.connLimit)).toContain(3);
  // The list never shows the password.
  const list = await call<AccountsResponse>("GET", A);
  expect(JSON.stringify(list.body)).not.toContain(pw);
});

test("POST accounts: Go refusals, in Go order", async () => {
  expect(await call("POST", A, { name: "Bad", preset: "read" })).toEqual({
    status: 400, body: err("invalid_account_name", 'invalid account name: "Bad" must be 1 to 21 characters (lowercase letters, digits, _) and start with a letter'),
  });
  expect(await call("POST", A, { name: "x", preset: "read", connLimit: 21 })).toEqual({
    status: 400, body: err("invalid_account_spec", "invalid account description: the connection cap must be between 1 and 20 (got 21)"),
  });
  expect((await call("POST", A, { name: "x", preset: "admin" })).body).toEqual(
    err("invalid_account_spec", 'create account "shop.x": invalid account description: unknown ready-made role "admin"'),
  );
  expect((await call("POST", A, { name: "x", preset: "custom" })).body).toEqual(
    err("invalid_account_spec", 'create account "shop.x": invalid account description: a custom account must have at least one table'),
  );
  expect((await call("POST", A, { name: "x", preset: "read", tables: [{ schema: "public", table: "orders", select: true }] })).body).toEqual(
    err("invalid_account_spec", 'create account "shop.x": invalid account description: role read covers all tables, without a table list'),
  );
  expect((await call("POST", A, { name: "x", preset: "custom", tables: [{ schema: "public", table: "orders" }] })).body).toEqual(
    err("invalid_account_spec", 'create account "shop.x": invalid account description: table public.orders has no right'),
  );
  expect((await call("POST", A, { name: "x", preset: "custom", tables: [{ schema: "public", table: "nope", select: true }] })).body).toEqual(
    err("invalid_account_spec", 'create account "shop.x": invalid account description: unknown table public.nope'),
  );
  expect(await call("POST", A, { name: "worker", preset: "read" })).toEqual({
    status: 409, body: err("account_exists", 'create account "shop.worker": the account already exists: a role "shop.worker" already exists'),
  });
  expect(await call("POST", A, { name: "x", preset: "read", connLimit: 1.5 })).toEqual({ status: 400, body: err("bad_request", "Invalid request.") });
  expect(await call("POST", A, { name: "x", preset: "read", role: "x" })).toEqual({ status: 400, body: err("bad_request", "Invalid request.") });
  expect(state.projects.find((p) => p.name === "shop")!.accounts).toHaveLength(2);
});

test("PUT, reset-password and DELETE of an account", async () => {
  const up = await call<UpdatedAccount>("PUT", `${A}/reporting`, { preset: "write", connLimit: 4 });
  expect(up.status).toBe(200);
  expect(up.body.account).toMatchObject({ preset: "write", connLimit: 4 });
  expect((await call("PUT", `${A}/ghost`, { preset: "read" })).body).toEqual(
    err("account_not_found", 'change account "shop.ghost": account not found: "shop.ghost"'),
  );

  const r = await call<ResetAccountPassword>("POST", `${A}/worker/reset-password`);
  expect(r.status).toBe(200);
  expect(r.body.credentials.role).toBe("shop.worker");
  expect(r.body.credentials.appUrl).toContain(r.body.credentials.password);

  expect(await call("DELETE", `${A}/worker`, { confirm: "work" })).toEqual({
    status: 400, body: err("confirm_mismatch", "The retyped name does not match: the account was not deleted."),
  });
  expect(await call("DELETE", `${A}/worker`, { confirm: "worker" })).toEqual({ status: 204, body: null });
  expect((await call("DELETE", `${A}/worker`, { confirm: "worker" })).body).toEqual(
    err("account_not_found", 'delete account "shop.worker": account not found: "shop.worker"'),
  );
  expect((await call("DELETE", `${A}/Worker`, { confirm: "Worker" })).status).toBe(400);
});

test("POST restrict: removes the warning; unknown or rls refused", async () => {
  const B = "/api/v1/projects/blog/accounts/restrict";
  expect((await call("POST", B, { kind: "rls", object: "public.posts" })).body).toEqual(
    err("invalid_account_spec", 'restrict "public.posts": invalid account description: row-level security cannot be restricted (no PUBLIC right to remove)'),
  );
  const r = await call<RestrictResponse>("POST", B, { kind: "public_grant", object: "public.posts" });
  expect(r).toEqual({ status: 200, body: { warnings: [] } });
  expect(await call("POST", B, { kind: "public_grant", object: "public.posts" })).toEqual({
    status: 404,
    body: err("warning_not_found", 'restrict "public.posts": detour path not found: already restricted or never reported: public_grant "public.posts"'),
  });
});
