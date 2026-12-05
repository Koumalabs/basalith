// @vitest-environment node
import { afterAll, beforeAll, expect, test } from "vitest";
import { ensureDatabase, isLoaded, resetDatabases, withDatabase } from "./pg";
import { resetState } from "./state";

// The demo's first paint must not fetch PGlite: only a dynamic import of it.
const sources = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.{ts,tsx}"], { query: "?raw", import: "default", eager: true });

beforeAll(async () => {
  resetState();
  await resetDatabases();
});
afterAll(() => resetDatabases());

test("PGlite is only imported dynamically, the seed scripts too", () => {
  const offenders = Object.entries(sources)
    .filter(([, text]) => /^\s*import\s+(?!type\b)[^;]*from\s+["']@electric-sql\/pglite["']/m.test(text) || /^\s*import\s+(?!type\b)[^;]*from\s+["']\.\/seed["']/m.test(text))
    .map(([file]) => file);
  expect(offenders).toEqual([]);
  expect(sources["./pg.ts"]).toContain('import("@electric-sql/pglite")');
});

test("concurrent first requests share one database; the seed is the same on every load", async () => {
  const [a, b] = await Promise.all([ensureDatabase("shop"), ensureDatabase("shop")]);
  expect(a).toBe(b);
  expect(isLoaded("shop")).toBe(true);
  const first = await withDatabase("shop", async (db) =>
    (await db.query<{ email: string; full_name: string }>("SELECT email, full_name FROM customers ORDER BY id LIMIT 2")).rows);
  expect(first).toEqual([
    { email: "abigail.clark1@example.org", full_name: "Abigail Clark" },
    { email: "hannah.robinson2@example.net", full_name: "Hannah Robinson" },
  ]);
  const counts = await withDatabase("shop", async (db) =>
    (await db.query<{ n: number; items: number }>("SELECT (SELECT count(*) FROM orders)::int AS n, (SELECT count(*) FROM order_items)::int AS items")).rows[0]);
  expect(counts).toEqual({ n: 2000, items: 4220 });
}, 60_000);

test("withDatabase serializes the requests and resets the session after each", async () => {
  const order: string[] = [];
  const [, seen] = await Promise.all([
    withDatabase("shop", async (db) => {
      await db.exec("SET search_path = pg_catalog");
      await new Promise((r) => setTimeout(r, 20));
      order.push("a");
    }),
    withDatabase("shop", async (db) => {
      order.push("b");
      return (await db.query<{ search_path: string }>("SHOW search_path")).rows[0].search_path;
    }),
  ]);
  expect(order).toEqual(["a", "b"]);
  // PGlite's default, not the pg_catalog the first request set.
  expect(seen).toBe("public");
  // A failed request does not stop the next one, and its transaction is rolled back.
  await expect(withDatabase("shop", async (db) => {
    await db.exec("BEGIN; DELETE FROM order_items;");
    throw new Error("boom");
  })).rejects.toThrow("boom");
  const items = await withDatabase("shop", async (db) => (await db.query<{ n: number }>("SELECT count(*)::int AS n FROM order_items")).rows[0].n);
  expect(items).toBe(4220);
}, 60_000);
