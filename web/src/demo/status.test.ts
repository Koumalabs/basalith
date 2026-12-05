import { afterEach, beforeEach, expect, test, vi } from "vitest";
import type { PeriodResponse, StatusErrorsResponse, StatusResponse } from "../api-types";
import { dispatch } from "./router";
import { resetState } from "./state";
import "./projects";
import "./status";

const get = async <T,>(url: string) => {
  const res = await dispatch("GET", url);
  return { status: res.status, body: (await res.json()) as T };
};

beforeEach(() => {
  resetState();
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(Date.now());
});
afterEach(() => vi.useRealTimers());

test("GET status: series length and slice per range", async () => {
  for (const [range, n, secs] of [["1h", 61, 60], ["24h", 145, 600], ["7d", 169, 3600]] as const) {
    const { status, body } = await get<StatusResponse>(`/api/v1/status?range=${range}`);
    expect(status).toBe(200);
    expect(body.bucketSeconds).toBe(secs);
    expect(body.series.length).toBeGreaterThanOrEqual(n - 1);
    expect(body.series.length).toBeLessThanOrEqual(n);
    const s = body.series.at(-1)!;
    expect(s.cpuPercent).toBeGreaterThan(0);
    expect(s.connections).toBeGreaterThan(0);
    expect(s.maxConnections).toBe(120);
    expect(s.queriesPerSec).toBeGreaterThan(0);
  }
  const def = await get<StatusResponse>("/api/v1/status");
  expect(def.body.bucketSeconds).toBe(60);
});

test("GET status: the same moment gives the same answer; a minute later, one more slice", async () => {
  const a = await get<StatusResponse>("/api/v1/status?range=1h");
  const b = await get<StatusResponse>("/api/v1/status?range=1h");
  expect(b.body).toEqual(a.body);
  vi.setSystemTime(Date.now() + 60_000);
  const c = await get<StatusResponse>("/api/v1/status?range=1h");
  // The closed slices keep their values.
  expect(c.body.series[0]).toEqual(a.body.series[1]);
  expect(c.body.series[30].queriesPerSec).toBe(a.body.series[31].queriesPerSec);
});

test("GET status: verdict ok, analytics first among the databases (slow)", async () => {
  const { body } = await get<StatusResponse>("/api/v1/status");
  expect(body.verdict.level).toBe("ok");
  expect(body.verdict.reasons).toEqual([]);
  expect(Date.now() - Date.parse(body.verdict.sampledAt!)).toBeLessThan(61_000);
  expect(body.bases.map((b) => b.name)).toEqual(["analytics", "blog", "shop"]);
  const a = body.bases[0];
  expect(a.level).toBe("warning");
  expect(a.slow!.meanMs).toBeGreaterThan(3 * a.slow!.baselineMs);
  expect(a.slow!.meanMs).toBeGreaterThan(50);
  expect(a.reason).toMatch(/^Slow for 2\d min: \d+ ms instead of \d+ ms\.$/);
  expect(body.bases[1].slow).toBeNull();
  expect(body.ingest).toEqual({ lostBytes: 0, skippedLines: 0, lagSeconds: 0, statementsEvicted: 0 });
});

test("unknown range, limit, order and source: the Go 400 messages", async () => {
  const bad = await get("/api/v1/status?range=2h");
  expect(bad).toEqual({ status: 400, body: { error: { code: "bad_request", message: "Unknown period: choose 1h, 24h or 7d." } } });
  expect((await get("/api/v1/status/period?range=30d")).status).toBe(400);
  expect((await get("/api/v1/status/projects?range=x")).status).toBe(400);
  expect((await get("/api/v1/status/slow-queries?order=x")).body).toEqual({ error: { code: "bad_request", message: "Unknown sort: choose mean or total." } });
  expect((await get("/api/v1/status/slow-queries?limit=101")).body).toEqual({ error: { code: "bad_request", message: "Invalid limit: give a whole number in the allowed range." } });
  expect((await get("/api/v1/status/errors?source=x")).body).toEqual({ error: { code: "bad_request", message: "Unknown source: choose postgres or pooler, or leave it out." } });
  expect((await get("/api/v1/status/errors?database=Nope")).body).toEqual({
    error: { code: "invalid_name", message: "invalid project name: \"Nope\" must be 1 to 41 characters (lowercase letters, digits, _) and start with a letter" },
  });
  expect(await get("/api/v1/status/errors?database=nope")).toEqual({ status: 404, body: { error: { code: "project_not_found", message: "No project nope." } } });
});

test("GET status/period: queries with their database and share, errors with 24 hourly counts", async () => {
  const { body } = await get<PeriodResponse>("/api/v1/status/period?range=7d");
  const items = body.queries.items;
  expect(items.length).toBeGreaterThan(5);
  for (let i = 1; i < items.length; i++) expect(items[i - 1].totalMs).toBeGreaterThanOrEqual(items[i].totalMs);
  for (const q of items) {
    expect(q.database).toMatch(/^(shop|blog|analytics)$/);
    expect(q.queryId).toMatch(/^-?\d+$/);
    expect(q.share).toBeGreaterThan(0);
    expect(q.share).toBeLessThan(1);
  }
  expect(body.errors.length).toBeGreaterThan(0);
  for (const e of body.errors) {
    expect(e.hourly).toHaveLength(24);
    expect(Date.parse(e.first)).toBeLessThanOrEqual(Date.parse(e.last));
  }
  const timeouts = body.errors.find((e) => e.sqlState === "57014")!;
  expect(timeouts.database).toBe("analytics");
});

test("GET status/projects: per-project calls/s; series only for a named project", async () => {
  const all = await get<{ bucketSeconds: number; projects: Record<string, (number | null)[]>; series?: unknown }>("/api/v1/status/projects?range=24h");
  expect(all.body.bucketSeconds).toBe(3600);
  expect(Object.keys(all.body.projects).sort()).toEqual(["analytics", "blog", "shop"]);
  expect(all.body.projects.shop.length).toBeGreaterThanOrEqual(24);
  expect(all.body.series).toBeUndefined();
  const one = await get<{ projects: Record<string, unknown>; series: Record<string, { sizeBytes: number[] }> }>("/api/v1/status/projects?project=shop&range=7d");
  expect(Object.keys(one.body.projects)).toEqual(["shop"]);
  // The size of the shop seed in PGlite (about 9 MB), grown from an empty database.
  const sizes = one.body.series.shop.sizeBytes.filter((x) => x !== null);
  expect(sizes.at(-1)).toBeGreaterThan(9 * 1024 * 1024);
  expect(sizes[0]).toBeLessThan(sizes.at(-1)!);
  expect((await get("/api/v1/status/projects?project=Bad")).status).toBe(400);
});

test("GET status/errors and slow-queries", async () => {
  const e = await get<StatusErrorsResponse>("/api/v1/status/errors?limit=5");
  expect(e.body.recent.length).toBeLessThanOrEqual(5);
  for (let i = 1; i < e.body.recent.length; i++) expect(Date.parse(e.body.recent[i - 1].at)).toBeGreaterThanOrEqual(Date.parse(e.body.recent[i].at));
  const pooler = await get<StatusErrorsResponse>("/api/v1/status/errors?source=pooler");
  expect(pooler.body.recent.every((r) => r.source === "pooler")).toBe(true);
  const s = await get<{ queries: { database: string; meanMs: number }[] }>("/api/v1/status/slow-queries?database=analytics&limit=2");
  expect(s.body.queries).toHaveLength(2);
  expect(s.body.queries.every((q) => q.database === "analytics")).toBe(true);
  expect(s.body.queries[0].meanMs).toBeGreaterThanOrEqual(s.body.queries[1].meanMs);
});

test("GET projects: the three demo projects, analytics slow", async () => {
  const { body } = await get<{ projects: { name: string; status: string; statusCause: string; lastBackupAt: string | null }[] }>("/api/v1/projects");
  expect(body.projects.map((p) => p.name)).toEqual(["analytics", "blog", "shop"]);
  expect(body.projects[0]).toMatchObject({ status: "warning", statusCause: "slow" });
  expect(body.projects[2]).toMatchObject({ status: "healthy", statusCause: "" });
  for (const p of body.projects) expect(Date.now() - Date.parse(p.lastBackupAt!)).toBeLessThan(25 * 3600_000);
});
