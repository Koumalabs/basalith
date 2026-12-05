// @vitest-environment node
// A database's worker ended by the editor's Stop or timeout (db.ts), the
// editor's answer (sql.ts), and the database opened again from its seed (pg.ts).
import { afterAll, beforeAll, expect, test, vi } from "vitest";
import type { DbRunResult } from "../api-types";
import { DbStopped, WorkerDb, type Db } from "./db";
import { onDatabaseReset, resetDatabases, withDatabase } from "./pg";
import { runSQL } from "./sql";
import { resetState } from "./state";
import type { WorkerCall } from "./wire";

// A worker that answers query and exec at once and never ends a batch.
function fakeWorker() {
  const w = {
    onmessage: null as ((ev: MessageEvent) => void) | null,
    onerror: null as ((ev: ErrorEvent) => void) | null,
    terminate: vi.fn(),
    postMessage(c: WorkerCall) {
      if (c.op === "batch") return;
      queueMicrotask(() => w.onmessage?.({ data: { id: c.id, ok: true, value: { rows: [], fields: [] } } } as MessageEvent));
    },
  };
  return w;
}

beforeAll(async () => {
  resetState();
  await resetDatabases();
});
afterAll(() => resetDatabases());

test("Stop ends the worker: the run and every later call fail", async () => {
  const w = fakeWorker();
  const db = new WorkerDb(w as unknown as Worker);
  await expect(db.query("SELECT 1")).resolves.toEqual({ rows: [], fields: [] });
  const ctl = new AbortController();
  const run = db.batch("SELECT pg_sleep(100)", { signal: ctl.signal });
  ctl.abort();
  await expect(run).rejects.toEqual(new DbStopped("abort"));
  expect(w.terminate).toHaveBeenCalledOnce();
  expect(db.closed).toBe(true);
  await expect(db.query("SELECT 1")).rejects.toBeInstanceOf(DbStopped);
});

test("the editor's timeout ends the worker too", async () => {
  vi.useFakeTimers();
  try {
    const w = fakeWorker();
    const db = new WorkerDb(w as unknown as Worker);
    const run = db.batch("SELECT pg_sleep(100)", { timeoutMs: 30_000 });
    const seen = expect(run).rejects.toEqual(new DbStopped("timeout"));
    await vi.advanceTimersByTimeAsync(30_000);
    await seen;
    expect(w.terminate).toHaveBeenCalledOnce();
  } finally {
    vi.useRealTimers();
  }
});

test("the editor answers a stopped run with the Go texts", async () => {
  const stoppedBy = (reason: "abort" | "timeout"): Db => ({
    query: () => Promise.reject(new Error("closed")),
    exec: () => Promise.reject(new Error("closed")),
    batch: () => Promise.reject(new DbStopped(reason)),
    close: () => Promise.resolve(),
    closed: true,
  });
  const shape = (r: DbRunResult) => ({ results: r.results, truncated: r.truncated, error: r.error });
  expect(shape(await runSQL(stoppedBy("timeout"), "select 1"))).toEqual({
    results: [], truncated: false,
    error: { message: "The query ran over 30 s and was stopped. Add a LIMIT or an index.", code: "57014" },
  });
  expect(shape(await runSQL(stoppedBy("abort"), "select 1"))).toEqual({
    results: [], truncated: false, error: { message: "Query stopped.", code: "57014" },
  });
});

test("a database ended under a request comes back from its seed, without the visitor's changes", async () => {
  const resets: string[] = [];
  const off = onDatabaseReset((name, seed) => resets.push(`${name}:${seed}`));
  const tableCount = () => withDatabase("shop", async (db) =>
    (await db.query<{ n: number }>("SELECT count(*)::int AS n FROM pg_tables WHERE schemaname = 'public'")).rows[0].n);
  expect(await tableCount()).toBe(4);
  // A request queued behind the one that ends the database runs on the new one.
  const [, queued] = await Promise.all([
    withDatabase("shop", async (db) => {
      await db.exec("CREATE TABLE notes (id int)");
      await db.close(); // as a worker ended by Stop
    }),
    tableCount(),
  ]);
  expect(queued).toBe(4);
  expect(resets).toEqual(["shop:shop"]);
  expect(await tableCount()).toBe(4);
  off();
}, 60_000);
