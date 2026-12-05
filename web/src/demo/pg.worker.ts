// The Web Worker of one demo database: a PGlite instance, off the main
// thread, answering the calls of db.ts (WorkerDb). PGlite is imported here
// only, when the first explorer request creates the worker.
import type { PGlite } from "@electric-sql/pglite";
import { execBatch } from "./batch";
import { contribExtensions } from "./contrib";
import { serializeError, type WorkerCall, type WorkerReply } from "./wire";

let pg: Promise<PGlite> | null = null;
const open = () =>
  (pg ??= import("@electric-sql/pglite").then(async ({ PGlite }) => {
    const db = new PGlite({ extensions: await contribExtensions() });
    await db.waitReady;
    return db;
  }));

async function answer(c: WorkerCall): Promise<unknown> {
  const db = await open();
  switch (c.op) {
    case "query": {
      const [sql, params, opts] = c.args as [string, unknown[] | undefined, { rowMode?: "array" | "object" } | undefined];
      return db.query(sql, params, opts);
    }
    case "exec":
      return db.exec(c.args[0] as string);
    case "batch":
      return execBatch(db, c.args[0] as string);
    case "close":
      await db.close();
      return null;
  }
}

// One call at a time, in the order they come (one PGlite = one session).
let tail: Promise<unknown> = Promise.resolve();

self.onmessage = (ev: MessageEvent<WorkerCall>) => {
  const c = ev.data;
  tail = tail.then(async () => {
    let reply: WorkerReply;
    try {
      reply = { id: c.id, ok: true, value: await answer(c) };
    } catch (e) {
      reply = { id: c.id, ok: false, error: serializeError(e) };
    }
    (self as unknown as Worker).postMessage(reply);
  });
};
