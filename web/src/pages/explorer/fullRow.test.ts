import { afterEach, describe, expect, it, vi } from "vitest";
import { readFullRow, rowSQL } from "./fullRow";

afterEach(() => vi.unstubAllGlobals());

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

describe("rowSQL", () => {
  it("names with doubled quotes, key as an escaped E'' literal, values as text", () => {
    expect(rowSQL("public", 'Or"der', ["id", "nom"], { id: "4'2\\" })).toBe(
      `SET search_path = pg_catalog, pg_temp; SELECT CAST("id" AS text), CAST("nom" AS text) FROM "public"."Or""der" WHERE "id" = E'4''2\\\\' LIMIT 2`,
    );
  });

  it("composite key: conditions joined by AND", () => {
    expect(rowSQL("s", "t", ["a"], { a: "1", b: "2" })).toBe(`SET search_path = pg_catalog, pg_temp; SELECT CAST("a" AS text) FROM "s"."t" WHERE "a" = E'1' AND "b" = E'2' LIMIT 2`);
  });
});

describe("readFullRow", () => {
  // One result per statement: the SET's (empty), then the SELECT's.
  const set = { command: "SET", rowsAffected: 0, columns: [], rows: [], truncated: false };
  const run = (over: object) => ({ results: [set, { command: "SELECT", rowsAffected: 1, columns: [], rows: [["1", "long"]], truncated: false, ...over }], error: null, elapsedMs: 1, truncated: false });

  it("POST /db/query, returns the whole row", async () => {
    const f = vi.fn(async () => json(run({})));
    vi.stubGlobal("fetch", f);
    expect(await readFullRow("monapp", "public", "t", ["id", "nom"], { id: "1" })).toEqual(["1", "long"]);
    const [url, init] = f.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/api/v1/projects/monapp/db/query");
    expect(JSON.parse(String(init.body)).sql).toBe(`SET search_path = pg_catalog, pg_temp; SELECT CAST("id" AS text), CAST("nom" AS text) FROM "public"."t" WHERE "id" = E'1' LIMIT 2`);
  });

  it("reads the SELECT result (2nd), not the first nor another", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json({ results: [{ ...set, rows: [["trap"]] }, { command: "SELECT", rowsAffected: 1, columns: [], rows: [["1", "good"]], truncated: false }], error: null, elapsedMs: 1, truncated: false })));
    expect(await readFullRow("p", "s", "t", ["id", "nom"], { id: "1" })).toEqual(["1", "good"]);
    // SET missing or unexpected results: refuse rather than guess.
    vi.stubGlobal("fetch", vi.fn(async () => json({ results: [{ command: "SELECT", rowsAffected: 1, columns: [], rows: [["1", "x"]], truncated: false }], error: null, elapsedMs: 1, truncated: false })));
    await expect(readFullRow("p", "s", "t", ["id"], { id: "1" })).rejects.toThrow("Could not read the row");
  });

  it("row gone, result cut, SQL error: readable error", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(run({ rows: [] }))));
    await expect(readFullRow("p", "s", "t", ["id"], { id: "1" })).rejects.toThrow("This row no longer exists: refresh the grid.");
    vi.stubGlobal("fetch", vi.fn(async () => json(run({ truncated: true }))));
    await expect(readFullRow("p", "s", "t", ["id"], { id: "1" })).rejects.toThrow(/too large/);
    vi.stubGlobal("fetch", vi.fn(async () => json({ results: [], error: { message: "permission denied", code: "42501" }, elapsedMs: 0, truncated: false })));
    await expect(readFullRow("p", "s", "t", ["id"], { id: "1" })).rejects.toThrow("permission denied");
  });
});
