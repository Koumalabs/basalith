import { beforeEach, expect, test } from "vitest";
import type { CacheCredentials, CacheView, ServerInfo } from "../api-types";
import { dispatch } from "./router";
import "./cache";
import "./server";
import { resetState, state } from "./state";

const call = async <T,>(method: string, url: string, body?: unknown) => {
  const res = await dispatch(method, url, body === undefined ? undefined : JSON.stringify(body));
  const text = await res.text();
  return { status: res.status, body: (text ? JSON.parse(text) : null) as T };
};
const err = (code: string, message: string) => ({ error: { code, message } });
const list = async () => {
  const { body } = await call<Extract<CacheView, { enabled: true }>>("GET", "/api/v1/cache");
  return body.accesses.map((a) => a.name);
};

beforeEach(() => resetState());

test("GET cache: host, port, tls, Valkey numbers and the seeded accesses", async () => {
  const { status, body } = await call<Extract<CacheView, { enabled: true }>>("GET", "/api/v1/cache");
  expect(status).toBe(200);
  expect(body).toMatchObject({ enabled: true, host: "db.example.com", port: 6380, tls: "domain" });
  expect(body.ca).toBeUndefined();
  expect(body.accessesError).toBeUndefined();
  expect(body.valkey.usedBytes!).toBeGreaterThan(0);
  expect(body.valkey.usedBytes!).toBeLessThan(body.valkey.maxBytes!);
  expect(body.valkey.evictedKeys).toBe(0);
  expect(body.valkey.authFailures10m).toBe(0);
  expect(Date.parse(body.valkey.startedAt!)).toBeLessThan(Date.now());
  expect(body.accesses.map((a) => [a.name, a.clients, a.state])).toEqual([
    ["blog-production", 1, "ok"], ["shop-dev", 0, "ok"], ["shop-preview", 1, "ok"], ["shop-production", 2, "ok"],
  ]);
  expect(body.valkey.clients).toBe(4);
  expect(Date.parse(body.accesses[0].createdAt!)).toBeLessThan(Date.parse(body.accesses[1].createdAt!));
});

test("GET cache in IP mode serves the certificate as CA", async () => {
  state.domain.mode = "selfsigned";
  const { body } = await call<Extract<CacheView, { enabled: true }>>("GET", "/api/v1/cache");
  expect(body.tls).toBe("selfsigned");
  expect(body.ca).toContain("BEGIN CERTIFICATE");
});

test("POST accesses: creates, shows the password once, then lists it", async () => {
  const { status, body } = await call<CacheCredentials>("POST", "/api/v1/cache/accesses", { name: "api-prod" });
  expect(status).toBe(201);
  expect(body.name).toBe("api-prod");
  expect(body.url).toMatch(/^rediss:\/\/api-prod:[A-Za-z0-9]{32}@db\.example\.com:6380$/);
  expect(body.keyPrefix).toBe("api-prod:");
  expect(body.ca).toBeUndefined();
  expect(await list()).toContain("api-prod");
  expect(JSON.stringify(state)).not.toContain(body.url.split(":")[2].split("@")[0]);
  const created = (await call<Extract<CacheView, { enabled: true }>>("GET", "/api/v1/cache")).body.accesses.find((a) => a.name === "api-prod");
  expect(created).toMatchObject({ clients: 0, state: "ok" });
});

test("POST accesses: duplicate 409, reserved 422, invalid 400, bad body 400", async () => {
  expect(await call("POST", "/api/v1/cache/accesses", { name: "shop-dev" })).toEqual({
    status: 409, body: err("cache_access_exists", "An access named shop-dev already exists."),
  });
  const reserved = (name: string) => ({
    status: 422,
    body: err("cache_name_reserved", `${name} is reserved: the name default and the names starting with basalith belong to Valkey and Basalith.`),
  });
  expect(await call("POST", "/api/v1/cache/accesses", { name: "default" })).toEqual(reserved("default"));
  expect(await call("POST", "/api/v1/cache/accesses", { name: "basalith-x" })).toEqual(reserved("basalith-x"));
  const invalid = (name: string) => ({
    status: 400,
    body: err("invalid_name", `${name} is not a valid access name: 1 to 48 characters (lowercase letters, digits, - and _), starting with a letter.`),
  });
  expect(await call("POST", "/api/v1/cache/accesses", { name: "Shop" })).toEqual(invalid("Shop"));
  expect(await call("POST", "/api/v1/cache/accesses", { name: "1abc" })).toEqual(invalid("1abc"));
  expect(await call("POST", "/api/v1/cache/accesses", { name: "a".repeat(49) })).toEqual(invalid("a".repeat(49)));
  expect((await call("POST", "/api/v1/cache/accesses", { name: "a".repeat(48) })).status).toBe(201);
  expect((await call("POST", "/api/v1/cache/accesses", { name: "" })).body).toEqual(
    err("invalid_name", "The access name is not valid: 1 to 48 characters (lowercase letters, digits, - and _), starting with a letter."),
  );
  expect((await call("POST", "/api/v1/cache/accesses", "nope")).body).toEqual(err("bad_request", "Invalid request."));
  expect(await list()).toHaveLength(5);
});

test("POST password: a new URL, 404 when absent", async () => {
  const a = await call<CacheCredentials>("POST", "/api/v1/cache/accesses/shop-dev/password");
  const b = await call<CacheCredentials>("POST", "/api/v1/cache/accesses/shop-dev/password");
  expect(a.status).toBe(200);
  expect(a.body.url).toMatch(/^rediss:\/\/shop-dev:[A-Za-z0-9]{32}@db\.example\.com:6380$/);
  expect(a.body.keyPrefix).toBe("shop-dev:");
  expect(b.body.url).not.toBe(a.body.url);
  expect((await call("POST", "/api/v1/cache/accesses/ghost/password")).body).toEqual(err("cache_access_not_found", "No access named ghost."));
});

test("DELETE access: mismatch 400, 204, then 404", async () => {
  const u = "/api/v1/cache/accesses/shop-dev";
  expect((await call("DELETE", u, { confirm: "nope" })).body).toEqual(err("confirm_mismatch", "The retyped name does not match: nothing was deleted."));
  expect(await list()).toContain("shop-dev");
  expect(await call("DELETE", u, { confirm: "shop-dev" })).toEqual({ status: 204, body: null });
  expect(await list()).not.toContain("shop-dev");
  expect(await call("DELETE", u, { confirm: "shop-dev" })).toEqual({ status: 404, body: err("cache_access_not_found", "No access named shop-dev.") });
  expect((await call("DELETE", u, "nope")).body).toEqual(err("bad_request", "Invalid request."));
});

test("GET server: the cache numbers follow the accesses", async () => {
  const { body } = await call<ServerInfo>("GET", "/api/v1/server");
  expect(body.cache).toMatchObject({ enabled: true, port: 6380, clients: 4 });
});
