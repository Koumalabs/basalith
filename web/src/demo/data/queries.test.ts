// @vitest-environment node
// Every statement the Health and server pages show for a seed project runs
// on that project's database: same tables, same columns (pg_stat_statements
// of the fictional server and the PGlite seed tell one story).
import { afterAll, beforeAll, expect, test } from "vitest";
import { resetDatabases, withDatabase } from "../pg";
import { resetState } from "../state";
import { queryCatalog } from "./queries";

beforeAll(async () => {
  resetState();
  await resetDatabases();
});
afterAll(() => resetDatabases());

test("each statement of the catalog prepares on its seed database", async () => {
  const failed: string[] = [];
  for (const [i, q] of queryCatalog.entries()) {
    await withDatabase(q.database, async (db) => {
      try {
        await db.exec(`PREPARE s${i} AS ${q.query}`);
      } catch (e) {
        failed.push(`${q.database}: ${(e as Error).message}: ${q.query}`);
      }
    });
  }
  expect(failed).toEqual([]);
}, 60_000);

// Rows a day that the catalog's inserts add, and that the seed holds for the
// last week: within a third of each other.
test("the insert rates of the catalog match the recent rows of the seeds", async () => {
  const perDay = (db: string, table: string) => queryCatalog
    .filter((q) => q.database === db && q.query.startsWith(`INSERT INTO ${table} `))
    .reduce((n, q) => n + q.perHour * q.rowsPerCall * 24, 0);
  const seeded = async (db: string, sql: string) =>
    withDatabase(db, async (d) => (await d.query<{ n: number }>(sql)).rows[0].n / 7);
  const cases: [string, string, string][] = [
    ["shop", "orders", "SELECT count(*)::int AS n FROM orders WHERE placed_at > now() - interval '7 days'"],
    ["shop", "order_items", "SELECT count(*)::int AS n FROM order_items i JOIN orders o ON o.id = i.order_id WHERE o.placed_at > now() - interval '7 days'"],
    ["blog", "comments", "SELECT count(*)::int AS n FROM comments WHERE created_at > now() - interval '7 days'"],
    ["analytics", "events", "SELECT count(*)::int AS n FROM events WHERE occurred_at > now() - interval '7 days'"],
  ];
  for (const [db, table, sql] of cases) {
    const want = await seeded(db, sql);
    const got = perDay(db, table);
    expect({ db, table, got, want, ok: Math.abs(got / want - 1) < 1 / 3 }).toMatchObject({ db, table, ok: true });
  }
}, 60_000);
