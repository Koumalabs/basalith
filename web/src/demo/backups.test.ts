import { beforeEach, expect, test } from "vitest";
import type { ProjectBackups } from "../api-types";
import { dispatch } from "./router";
import "./backups";
import "./projects";
import { resetState } from "./state";

const get = async <T,>(url: string) => {
  const res = await dispatch("GET", url);
  return { status: res.status, body: (await res.json()) as T };
};

beforeEach(() => resetState());

test("GET backups: nightly dumps, most recent first, within the retention", async () => {
  const { status, body } = await get<ProjectBackups>("/api/v1/projects/shop/backups");
  expect(status).toBe(200);
  expect(body.retentionDays).toBe(14);
  expect(body.enabled).toBe(true);
  expect(body.backups.length).toBeGreaterThanOrEqual(13);
  const times = body.backups.map((b) => Date.parse(b.at));
  expect([...times].sort((a, b) => b - a)).toEqual(times);
  expect(Date.now() - times[0]).toBeLessThan(26 * 3600_000);
  expect(body.backups[0].file).toMatch(/^shop-\d{8}T\d{6}Z\.dump$/);
  expect(body.backups[0].at).toMatch(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/);
});

test("GET backups: a new database has none yet; unknown project 404", async () => {
  await dispatch("POST", "/api/v1/projects", JSON.stringify({ name: "fresh" }));
  expect((await get<ProjectBackups>("/api/v1/projects/fresh/backups")).body.backups).toEqual([]);
  expect(await get("/api/v1/projects/ghost/backups")).toEqual({
    status: 404, body: { error: { code: "project_not_found", message: "No project ghost." } },
  });
});
