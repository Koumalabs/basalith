import { afterEach, beforeEach, expect, test, vi } from "vitest";
import type { BaseHealth, BaseNow, Project } from "../api-types";
import { dispatch } from "./router";
import "./projects";
import "./health";
import { resetState } from "./state";

const get = async <T,>(url: string) => {
  const res = await dispatch("GET", url);
  return { status: res.status, body: (await res.json()) as T };
};

let now = 0;
beforeEach(() => {
  resetState();
  vi.useFakeTimers({ toFake: ["Date"] });
  now = Date.now();
  vi.setSystemTime(now);
});
afterEach(() => vi.useRealTimers());

test("health of a slow database: verdict, main cause, reason equal to the project list", async () => {
  const { status, body } = await get<BaseHealth>("/api/v1/status/bases/analytics");
  expect(status).toBe(200);
  expect(body.verdict.level).toBe("warning");
  expect(body.verdict.slow).not.toBeNull();
  expect(body.verdict.historyShort).toBe(false);
  expect(body.verdict.likely).toMatch(/^a query that takes \d+% of the database's time\.$/);
  expect(body.causes[0]).toMatchObject({ code: "slow", level: "warning", main: true });
  expect(body.causes[0].query).toContain("FROM events");
  expect(body.causes.map((c) => c.code).sort()).toEqual(["connections", "errors", "locks", "server", "slow"]);
  expect(body.bucketSeconds).toBe(60);
  expect(body.series.length).toBe(61);
  expect(body.queries.items.every((q) => !("database" in q) && q.maxMs !== null)).toBe(true);
  expect(body.errorsHourly).toHaveLength(24);
  const p = (await get<{ project: Project }>("/api/v1/projects/analytics")).body.project;
  expect(p.statusReason).toBe(`Slow for 26 min: ${p.statusReason.split(": ")[1]}`);
});

test("health of a healthy database, ranges and refusals", async () => {
  const { body } = await get<BaseHealth>("/api/v1/status/bases/shop?range=24h");
  expect(body.verdict.level).toBe("ok");
  expect(body.verdict.likely).toBe("");
  expect(body.causes.every((c) => c.level === "ok" && !c.main)).toBe(true);
  expect(body.bucketSeconds).toBe(300);
  expect(body.series.length).toBe(289);
  const again = await get<BaseHealth>("/api/v1/status/bases/shop?range=24h");
  expect(again.body).toEqual(body);
  expect((await get("/api/v1/status/bases/shop?range=2h")).body).toEqual({ error: { code: "bad_request", message: "Unknown period: choose 1h, 24h or 7d." } });
  expect((await get("/api/v1/status/bases/ghost")).status).toBe(404);
  expect((await get("/api/v1/status/bases/Bad?range=2h")).status).toBe(400);
});

test("health of a new database: history too short, no traffic", async () => {
  await dispatch("POST", "/api/v1/projects", JSON.stringify({ name: "fresh" }));
  const { body } = await get<BaseHealth>("/api/v1/status/bases/fresh?range=7d");
  expect(body.verdict).toMatchObject({ level: "ok", historyShort: true, meanMs: null, errors: 0 });
  expect(body.causes[0].evidence).toBe("History too short to judge the speed.");
  expect(body.queries.items).toEqual([]);
  expect(body.recent).toEqual([]);
  expect(body.series.slice(0, -1).every((s) => s.queriesPerSec === null)).toBe(true);
});

test("right now: shapes, deterministic within a 5 s slot", async () => {
  const a = await get<BaseNow>("/api/v1/status/bases/analytics/now");
  const b = await get<BaseNow>("/api/v1/status/bases/analytics/now");
  expect(a.body).toEqual(b.body);
  expect(a.body.blocked).toEqual([]);
  for (const s of a.body.running) expect(s.seconds).toBeGreaterThan(1);
  const shop = await get<BaseNow>("/api/v1/status/bases/shop/now");
  expect(shop.body).toEqual({ running: [], blocked: [], readAt: new Date(now).toISOString() });
  expect((await get("/api/v1/status/bases/ghost/now")).status).toBe(404);
});
