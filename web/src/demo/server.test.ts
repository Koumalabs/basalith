import { afterEach, beforeEach, expect, test, vi } from "vitest";
import type {
  AlertsResponse,
  DomainView,
  InventoryLog,
  InventoryResponse,
  PoolSettingsView,
  ServerInfo,
  UpdatesResponse,
} from "../api-types";
import { dispatch } from "./router";
import { ALERTS_DELAY_MS, POOL_PICKUP_MS, POOL_RELOAD_MS, POOL_RESTART_MS, SELF_SIGNED_PEM, UPDATE_MS, UPDATE_PICKUP_MS, budgetOf, normalizeValues } from "./server";
import { resetState, state } from "./state";
import { toneLabel } from "../pages/server/services";

const call = async <T,>(method: string, url: string, body?: unknown) => {
  const res = await dispatch(method, url, body === undefined ? undefined : JSON.stringify(body));
  const text = await res.text();
  return { status: res.status, body: (text ? JSON.parse(text) : null) as T };
};
const get = <T,>(url: string) => call<T>("GET", url);
const err = (code: string, message: string) => ({ error: { code, message } });

let now = 0;
const advance = (ms: number) => {
  now += ms;
  vi.setSystemTime(now);
};

beforeEach(() => {
  resetState();
  vi.useFakeTimers({ toFake: ["Date"] });
  now = Date.now();
  vi.setSystemTime(now);
});
afterEach(() => vi.useRealTimers());

test("GET server: the fictional server", async () => {
  const { body } = await get<ServerInfo>("/api/v1/server");
  expect(body).toMatchObject({
    publicHost: "db.example.com", poolerPort: 6432, poolerTLS: true, postgresVersion: "18.7", maxConnections: 120,
    backupsEnabled: true, backupTime: "03:00", utcOffsetMinutes: 0, backupRetentionDays: 14, certificate: { mode: "letsencrypt" },
  });
  expect(Date.parse(body.certificate.notAfter!)).toBeGreaterThan(Date.now() + 30 * 86400_000);
  expect(body.cpuPercent).toBeGreaterThan(0);
  expect(body.connections).toBeGreaterThan(4);
});

test("GET server: the cache is enabled with plausible numbers", async () => {
  const { body } = await get<ServerInfo>("/api/v1/server");
  expect(body.cache).toMatchObject({ enabled: true, port: 6380 });
  expect(body.cache!.usedBytes!).toBeGreaterThan(0);
  expect(body.cache!.usedBytes!).toBeLessThan(body.cache!.maxBytes!);
  expect(body.cache!.clients!).toBeGreaterThan(0);
});

test("GET inventory: modules, services, checks and config; a log per present service", async () => {
  const { body } = await get<InventoryResponse>("/api/v1/server/inventory");
  expect(body.version).toBe("v0.4.2");
  expect(body.ageSeconds).toBeLessThan(61);
  expect(body.modules.map((m) => m.name)).toEqual(["certificate", "firewall", "protection", "backups", "console", "alerts", "updates"]);
  expect(body.modules.find((m) => m.name === "alerts")!.channels).toEqual(["discord"]);
  // The only remark: the version offered on the Updates page. It blocks nothing.
  expect(body.checks.filter((c) => c.status !== "ok")).toEqual([{
    id: "updates", title: "Updates", status: "failed", blocking: false,
    detail: "Postgres 18.8 is out, Basalith ships 18.7: install v0.4.3 (sudo basalith upgrade)", fix: "Run sudo basalith upgrade.",
  }]);
  expect(body.services.slice(0, 2).map((s) => s.id)).toEqual(["basalith-postgres", "basalith-pgbouncer"]);
  expect(body.config.map((g) => g.id)).toEqual(["server", "postgres", "pooler", "console", "backups", "firewall", "certificate"]);
  for (const s of body.services) {
    const log = await call<InventoryLog>("GET", `/api/v1/server/inventory/logs/${encodeURIComponent(s.id)}`);
    expect(log.status, s.id).toBe(200);
    expect(log.body.id).toBe(s.id);
  }
  expect(await get("/api/v1/server/inventory/logs/nope.service")).toEqual({ status: 404, body: err("not_found", "No log for this service.") });
});

test("GET inventory: the firewall units, none of them Stopped", async () => {
  const { body } = await get<InventoryResponse>("/api/v1/server/inventory");
  const fw = body.services.filter((s) => s.module === "firewall");
  expect(fw.map((s) => s.id)).toEqual([
    "basalith-firewall.service", "basalith-firewall-nftables.service", "basalith-firewall-ssh.path", "basalith-firewall-ssh.service",
  ]);
  expect(fw.map((s) => toneLabel(s, body.services))).toEqual(["Active", "Waiting for nftables", "Active", "Waiting"]);
  expect(body.modules.find((m) => m.name === "firewall")!.units).toEqual(fw.map((s) => s.id));
});

test("GET inventory: plausible ports, one kept nginx, one Docker 8080, one blocked node 3000", async () => {
  const { body } = await get<InventoryResponse>("/api/v1/server/inventory");
  const p = body.ports!;
  expect(p.mode).toBe("nftables");
  expect(p.note).toBe("");
  expect(p.open.find((e) => e.port === 443)).toEqual({ port: 443, proto: "tcp", program: "nginx", origin: "kept open", command: "sudo basalith firewall close 443/tcp" });
  expect(p.open.find((e) => e.port === 22)).toMatchObject({ origin: "SSH", command: "" });
  expect(p.open.find((e) => e.port === 6432)).toMatchObject({ program: "pgbouncer", origin: "Basalith" });
  expect(p.docker).toEqual([{ port: 8080, proto: "tcp", program: "docker-proxy", origin: "published by Docker", command: "" }]);
  expect(p.blocked).toEqual([{ port: 3000, proto: "tcp", program: "node", origin: "", command: "sudo basalith firewall open 3000/tcp" }]);
  const ports = p.open.map((e) => e.port);
  expect(ports).toEqual([...ports].sort((a, b) => a - b));
});

test("GET updates: v0.4.2 installed, v0.4.3 available, automatic updates on", async () => {
  const { body } = await get<UpdatesResponse>("/api/v1/server/updates");
  expect(body.state!.basalith).toMatchObject({ status: "ok", installed: "v0.4.2", latest: "v0.4.3", security: false });
  expect(body.auto).toBe(true);
  expect(body.hour).toBe("04:00");
  expect(body.attempts[0].version).toBe("v0.4.2");
  for (let i = 1; i < body.attempts.length; i++) expect(Date.parse(body.attempts[i - 1].at)).toBeGreaterThan(Date.parse(body.attempts[i].at));
});

test("GET updates: v0.4.3 brings a new Postgres and can be installed from the page", async () => {
  const { body } = await get<UpdatesResponse>("/api/v1/server/updates");
  expect(body.components).toEqual([
    { name: "postgres", installed: "18.7", latest: "18.8", kind: "new" },
    { name: "pgbouncer", installed: "1.25.1", latest: "1.25.1", kind: "none" },
    { name: "valkey", installed: "9.2.1", latest: "9.2.1", kind: "none" },
  ]);
  expect(body).toMatchObject({ poolMode: "transaction", install: { ready: true }, run: null, pending: null });
  expect(body.state!.postgres).toMatchObject({ status: "warning", detail: "Postgres 18.8 is out, Basalith ships 18.7: install v0.4.3 (sudo basalith upgrade)." });
});

test("install v0.4.3: the steps in about 12 s, then installed everywhere", async () => {
  const read = async () => (await get<UpdatesResponse>("/api/v1/server/updates")).body;
  const post = (version: unknown) => call<{ id: string }>("POST", "/api/v1/server/updates/install", { version });
  expect((await post("latest")).status).toBe(400);
  expect((await post("v0.4.2")).status).toBe(409);
  const r = await post("v0.4.3");
  expect(r.status).toBe(202);
  expect(await read()).toMatchObject({ pending: r.body.id, run: null, install: { ready: false, why: "running" } });
  expect(await post("v0.4.3")).toEqual({ status: 409, body: err("request_pending", "An update is already in progress.") });

  const steps = new Set<string>();
  advance(UPDATE_PICKUP_MS);
  for (let t = UPDATE_PICKUP_MS; t < UPDATE_MS; t += 500) {
    const { run } = await read();
    expect(run).toMatchObject({ id: r.body.id, state: "running", from: "v0.4.2", version: "v0.4.3" });
    steps.add(run!.step!);
    advance(500);
  }
  expect([...steps]).toEqual(["prepare", "backup", "install", "verify"]);
  expect(UPDATE_MS).toBe(12_000);

  const done = await read();
  expect(done.run).toMatchObject({ id: r.body.id, state: "installed", downtimeSeconds: 3, held: true });
  expect(done).toMatchObject({ pending: null, install: { ready: false, why: "none" }, state: { basalith: { installed: "v0.4.3", latest: "v0.4.3" }, postgres: { status: "ok", embedded: "18.8" } } });
  expect(done.components!.every((c) => c.kind === "none")).toBe(true);
  expect(done.attempts[0]).toMatchObject({ version: "v0.4.3", source: "console" });
  expect((await get<ServerInfo>("/api/v1/server")).body.postgresVersion).toBe("18.8");
  expect((await get<InventoryResponse>("/api/v1/server/inventory")).body.version).toBe("v0.4.3");
  expect((await post("v0.4.3")).status).toBe(409);
});

test("certificate.pem: 404 with a domain, the PEM file when self-signed", async () => {
  expect(await get("/api/v1/server/certificate.pem")).toEqual({ status: 404, body: err("not_found", "No self-signed certificate on this server.") });
  state.domain.mode = "selfsigned";
  const res = await dispatch("GET", "/api/v1/server/certificate.pem");
  expect(res.status).toBe(200);
  expect(res.headers.get("Content-Type")).toBe("application/x-pem-file");
  expect(await res.text()).toBe(SELF_SIGNED_PEM);
});

test("domain: the server already has one; check and change refused like the Go", async () => {
  const { body } = await get<DomainView>("/api/v1/server/domain");
  expect(body).toMatchObject({ mode: "letsencrypt", host: "db.example.com", canAdd: false, records: [], last: null, pending: null });
  const invalid = err("invalid_domain", "Give the full domain name, for example db.example.com.");
  expect(await call("POST", "/api/v1/server/domain/check", { domain: "localhost" })).toEqual({ status: 400, body: invalid });
  expect(await call("POST", "/api/v1/server/domain/check", { domain: "a.b", x: 1 })).toEqual({ status: 400, body: invalid });
  const refused = await call("POST", "/api/v1/server/domain", { domain: "New.Example.org." });
  expect(refused).toEqual({
    status: 409,
    body: err("domain_refused", "This server already has a domain (db.example.com). Changing it is not supported. Keep db.example.com, or install Basalith again on a blank server with the new domain."),
  });
});

test("alerts: a request is pending, then done about 2 s later; one at a time", async () => {
  const a0 = await get<AlertsResponse>("/api/v1/server/alerts");
  expect(a0.body).toMatchObject({ watch: true, channels: ["discord"], pending: null, viewUnreadable: false });
  expect(a0.body.tests.discord.ok).toBe(true);

  const r = await call<{ id: string }>("POST", "/api/v1/server/alerts/requests", { action: "test", channel: "discord" });
  expect(r.status).toBe(202);
  expect(r.body.id).toMatch(/^[0-9a-f]{32}$/);
  expect((await get<AlertsResponse>("/api/v1/server/alerts")).body.pending).toBe(r.body.id);
  expect(await call("POST", "/api/v1/server/alerts/requests", { action: "watch", watch: false })).toEqual({
    status: 409, body: err("request_pending", "A request is already in progress: wait for its result."),
  });

  advance(ALERTS_DELAY_MS);
  const a1 = (await get<AlertsResponse>("/api/v1/server/alerts")).body;
  expect(a1.pending).toBeNull();
  expect(a1.last).toMatchObject({ id: r.body.id, action: "test", channel: "discord", ok: true, message: "Test message sent on Discord" });
  expect(a1.tests.discord.id).toBe(r.body.id);
});

test("alerts: configure Telegram, invalid values come back as a failed result", async () => {
  const bad = await call<{ id: string }>("POST", "/api/v1/server/alerts/requests", { action: "configure", channel: "telegram", values: ["nope", "@chan"] });
  expect(bad.status).toBe(202);
  advance(ALERTS_DELAY_MS);
  const a = (await get<AlertsResponse>("/api/v1/server/alerts")).body;
  expect(a.last).toMatchObject({ ok: false, message: "the Telegram token must look like 123456789:AAH… (the one @BotFather gives you)" });
  expect(a.channels).toEqual(["discord"]);

  await call("POST", "/api/v1/server/alerts/requests", { action: "configure", channel: "telegram", values: [" 123456:ABC-def ", "-1001234567890"] });
  advance(ALERTS_DELAY_MS);
  const b = (await get<AlertsResponse>("/api/v1/server/alerts")).body;
  expect(b.last).toMatchObject({ ok: true, message: "Telegram saved" });
  expect(b.channels).toEqual(["telegram", "discord"]);
});

test("alerts: removing the last channel with watch false turns monitoring off", async () => {
  await call("POST", "/api/v1/server/alerts/requests", { action: "remove", channel: "discord", watch: false });
  advance(ALERTS_DELAY_MS);
  const a = (await get<AlertsResponse>("/api/v1/server/alerts")).body;
  expect(a.last!.message).toBe("Discord removed; monitoring turned off");
  expect(a.watch).toBe(false);
  expect(a.channels).toEqual([]);
  expect(a.tests).toEqual({});
});

test("alerts: shapes root refuses are 400 invalid_request", async () => {
  const invalid = { status: 400, body: err("invalid_request", "Invalid request.") };
  for (const body of [
    { action: "explode", channel: "discord" },
    { action: "test", channel: "slack" },
    { action: "watch" },
    { action: "watch", channel: "discord", watch: true },
    { action: "test", channel: "discord", watch: true },
    { action: "configure", channel: "telegram", values: ["only one"] },
    { action: "remove", channel: "discord", values: ["x"] },
    { action: "test", channel: "discord", extra: 1 },
  ]) {
    expect(await call("POST", "/api/v1/server/alerts/requests", body), JSON.stringify(body)).toEqual(invalid);
  }
});

test("normalizeValues: the rules and texts of internal/alerts", () => {
  expect(normalizeValues("discord", ["https://discord.com/api/webhooks/1/abc"])).toEqual({ values: ["https://discord.com/api/webhooks/1/abc"] });
  expect(normalizeValues("discord", ["http://discord.com/api/webhooks/1"])).toHaveProperty("error");
  expect(normalizeValues("discord", ["https://example.com/api/webhooks/1"])).toHaveProperty("error");
  expect(normalizeValues("discord", ["\"https://discord.com/api/webhooks/1\""])).toEqual({ error: "the value contains quotation marks: paste it without quotation marks" });
  expect(normalizeValues("telegram", ["1:a", "abc"])).toEqual({ error: "the Telegram chat ID must be a number (for example -1001234567890) or a channel name (@mychannel)" });
});

const settings = async () => (await get<PoolSettingsView>("/api/v1/pool/settings")).body;

test("pool settings: values, bounds, usage of the three databases, budget within Postgres", async () => {
  const v = await settings();
  expect(v.values).toEqual({ size: 8, reserve: 2, mode: "transaction", clients: 1000, maxConnections: 120 });
  expect(v.bounds).toEqual({ size: { min: 1, max: 500 }, reserve: { min: 0, max: 100 }, clients: { min: 10, max: 3000 }, maxConnections: { min: 20, max: 1000 } });
  expect(v.usage!.bases).toEqual(["analytics", "blog", "shop"]);
  expect(v.digests!.pgbouncer).toMatch(/^[0-9a-f]{64}$/);
  expect(v.host).toBe("db.example.com");
  expect(budgetOf(v.values!).margin).toBeGreaterThan(0);
});

test("pool settings refusals: stale digests, restart not confirmed, bounds, nothing to change, budget", async () => {
  const v = await settings();
  const post = (values: object, restart = false, digests = v.digests) => call("POST", "/api/v1/pool/settings", { values: { ...v.values, ...values }, digests, restart });
  const refused = (m: string) => ({ status: 400, body: err("settings_refused", m) });

  expect(await post({ size: 9 }, false, { pgbouncer: "a".repeat(64), postgres: v.digests!.postgres })).toEqual(refused("the settings changed since the page was opened, reload it"));
  expect(await post({ maxConnections: 150 })).toEqual(refused("the Postgres maximum changes: the request must confirm the restart"));
  expect(await post({ size: 0, reserve: 101 })).toEqual(refused("the pool size must be between 1 and 500; the reserve must be between 0 and 100"));
  expect(await post({ mode: "statement" })).toEqual(refused("the mode must be transaction or session"));
  expect(await post({})).toEqual(refused("nothing to change"));
  expect(await post({ clients: 3000, size: 320 })).toEqual(refused(
    "PgBouncer would need 4121 file descriptors (3000 clients, 1021 pool connections, 100 margin), it has 4096: lower the maximum number of clients",
  ));
  expect(await post({ size: 30 })).toEqual(refused("the pools could open 151 connections, Postgres accepts 117: lower the size or the reserve, or raise the Postgres maximum"));
  expect(await call("POST", "/api/v1/pool/settings", { values: v.values, digests: v.digests, restart: false, x: 1 })).toEqual({ status: 400, body: err("invalid_request", "Invalid request.") });
  expect(await post({ size: 9.5 })).toEqual({ status: 400, body: err("invalid_request", "Invalid request.") });
});

test("pool settings: a change goes pending, running, then applied with new digests", async () => {
  const v = await settings();
  const r = await call<{ id: string }>("POST", "/api/v1/pool/settings", { values: { ...v.values, size: 10 }, digests: v.digests, restart: false });
  expect(r.status).toBe(202);
  expect((await settings()).pending).toBe(r.body.id);
  expect((await call("POST", "/api/v1/pool/settings", { values: { ...v.values, size: 11 }, digests: v.digests, restart: false })).status).toBe(409);

  advance(POOL_PICKUP_MS);
  const running = await settings();
  expect(running.last).toMatchObject({ id: r.body.id, state: "running", message: "PgBouncer is reloading its settings", restart: false });
  expect(running.pending).toBe(r.body.id);

  advance(POOL_RELOAD_MS);
  const done = await settings();
  expect(done.pending).toBeNull();
  expect(done.last).toMatchObject({ id: r.body.id, state: "applied", message: "Settings applied", before: v.values, after: { ...v.values, size: 10 } });
  expect(done.values!.size).toBe(10);
  expect(done.digests).not.toEqual(v.digests);
});

test("pool settings: raising the Postgres maximum restarts it, requests held", async () => {
  const v = await settings();
  const r = await call<{ id: string }>("POST", "/api/v1/pool/settings", { values: { ...v.values, maxConnections: 150 }, digests: v.digests, restart: true });
  expect(r.status).toBe(202);
  advance(POOL_PICKUP_MS);
  expect((await settings()).last!.message).toBe("Postgres is restarting");
  advance(POOL_RESTART_MS);
  const done = (await settings()).last!;
  expect(done.state).toBe("applied");
  expect(done.held).toBe(true);
  expect(done.message).toBe(`Settings applied; requests through PgBouncer waited ${done.downtimeSeconds!.toFixed(1)} s, none refused`);
  expect((await get<ServerInfo>("/api/v1/server")).body.maxConnections).toBe(150);
});
