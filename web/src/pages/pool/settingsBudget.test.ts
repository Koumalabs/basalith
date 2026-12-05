import { describe, expect, it } from "vitest";
import type { PoolUsage, PoolValues } from "../../api-types";
import { poolSettingsView } from "./fixtures";
import { budgetWith, refusalOf } from "./settingsBudget";

// The same file as the Go test (internal/poolsettings/budget_test.go): the
// two computations cannot diverge. No @types/node: typed import by hand.
type FS = { readFileSync(path: string, enc: "utf8"): string };
const fs = (await import(/* @vite-ignore */ "node:" + "fs")) as FS;
// Relative to this file, not to the folder vitest is launched from. The path,
// not the URL: under jsdom, URL is jsdom's, which fs refuses. In two steps:
// Vite rewrites the literal form new URL("…", import.meta.url) into an asset.
const HERE = import.meta.url;
const CASES = decodeURIComponent(new URL("../../../../internal/poolsettings/testdata/budget-cases.json", HERE).pathname);
type Case = { nom: string; values: PoolValues; usage: PoolUsage; total: number; available: number };
const cases = JSON.parse(fs.readFileSync(CASES, "utf8")) as Case[];

const view = poolSettingsView();
const cur = view.values!;
const usage = view.usage!;
const want = (o: Partial<PoolValues>): PoolValues => ({ ...cur, ...o });

describe("budgetWith: the cases shared with Go", () => {
  it("reads the cases", () => expect(cases.length).toBeGreaterThanOrEqual(5));
  for (const c of cases) {
    it(c.nom, () => {
      expect(budgetWith(c.values, c.usage)).toEqual({ total: c.total, available: c.available });
    });
  }
  it("null lists (empty Go slices): counted empty", () => {
    expect(budgetWith(cur, { bases: null, accountLimits: null, explorerLimits: null, superuserReserved: 3, reserved: 0 })).toEqual({ total: 0, available: 97 });
  });
  it("the page fixture: 73 of 97, 83 with a size of 15", () => {
    expect(budgetWith(cur, usage)).toEqual({ total: 73, available: 97 });
    expect(budgetWith(want({ size: 15 }), usage)).toEqual({ total: 83, available: 97 });
  });
});

describe("refusalOf: the messages of poolsettings.Validate, word for word", () => {
  it("accepts a change within the bounds and the budget", () => {
    expect(refusalOf(cur, want({ size: 15 }), usage, view)?.message ?? null).toBeNull();
  });
  it("bounds, all together, in Go's order", () => {
    expect(refusalOf(cur, { size: 0, reserve: 101, mode: "statement", clients: 9, maxConnections: 1001 }, usage, view)?.message ?? null).toBe(
      "the pool size must be between 1 and 500; the reserve must be between 0 and 100; the maximum number of clients must be between 10 and 3000; the Postgres maximum must be between 20 and 1000; the mode must be transaction or session",
    );
  });
  it("an empty or non-integer field counts as out of bounds", () => {
    expect(refusalOf(cur, want({ size: Number.NaN }), usage, view)?.message ?? null).toBe("the pool size must be between 1 and 500");
    expect(refusalOf(cur, want({ reserve: 2.5 }), usage, view)?.message ?? null).toBe("the reserve must be between 0 and 100");
  });
  it("nothing to change", () => {
    expect(refusalOf(cur, { ...cur }, usage, view)?.message ?? null).toBe("nothing to change");
  });
  it("PgBouncer file descriptors", () => {
    expect(refusalOf(cur, want({ clients: 3000, size: 500, reserve: 100 }), usage, view)?.message ?? null).toBe(
      "PgBouncer would need 4533 file descriptors (3000 clients, 1433 pool connections, 100 margin), it has 4096: lower the maximum number of clients",
    );
  });
  it("budget exceeded", () => {
    expect(refusalOf(cur, want({ size: 30, reserve: 10 }), usage, view)?.message ?? null).toBe(
      "the pools could open 133 connections, Postgres accepts 97: lower the size or the reserve, or raise the Postgres maximum",
    );
  });
  it("already exceeded: a change that reduces the overrun passes, another does not", () => {
    const over = want({ size: 30, reserve: 10 }); // 133 of 97, over by 36
    expect(refusalOf(over, { ...over, size: 25 }, usage, view)?.message ?? null).toBeNull(); // 123 of 97
    expect(refusalOf(over, { ...over, clients: 900 }, usage, view)?.message ?? null).toBe(
      "the pools could open 133 connections, Postgres accepts 97: lower the size or the reserve, or raise the Postgres maximum",
    );
    expect(refusalOf(over, { ...over, size: 31 }, usage, view)?.message ?? null).toMatch(/^the pools could open 135 connections/);
  });
  it("each refusal has its kind: bounds, nothing, descriptors, budget", () => {
    expect(refusalOf(cur, want({ size: 0 }), usage, view)?.kind).toBe("bounds");
    expect(refusalOf(cur, { ...cur }, usage, view)?.kind).toBe("nothing");
    expect(refusalOf(cur, want({ clients: 3000, size: 500, reserve: 100 }), usage, view)?.kind).toBe("descriptors");
    expect(refusalOf(cur, want({ size: 30, reserve: 10 }), usage, view)?.kind).toBe("budget");
  });
  it("bounds and modes come from the view (the mode message is Go's)", () => {
    const v = poolSettingsView({ bounds: { ...view.bounds, size: { min: 1, max: 12 } }, modes: ["transaction"] });
    expect(refusalOf(cur, want({ size: 13, mode: "session" }), usage, v)?.message ?? null).toBe("the pool size must be between 1 and 12; the mode must be transaction or session");
  });
});
