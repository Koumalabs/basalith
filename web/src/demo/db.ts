// A project's database as the demo explorer sees it: one PGlite instance,
// either in a Web Worker (the browser: a heavy query does not freeze the tab,
// and the editor's Stop and its 30 s timeout can end it) or in process (the
// tests, where Node has no Web Worker). The explorer code only uses this
// interface: query (extended protocol, one statement), exec (simple
// protocol, several statements) and batch (the editor's run, batch.ts).
import type { PGlite, Results } from "@electric-sql/pglite";
import { execBatch, type Batch } from "./batch";
import { revive, type WorkerCall, type WorkerReply } from "./wire";

export type { Results };
export type QueryOptions = { rowMode?: "array" | "object" };

export interface Db {
  query<T>(sql: string, params?: unknown[], opts?: QueryOptions): Promise<Results<T>>;
  exec(sql: string): Promise<Results[]>;
  // The editor's run of a text. A signal that aborts, or the timeout, ends
  // the database (DbStopped) when PGlite cannot stop the statement itself.
  batch(sql: string, stop?: { signal?: AbortSignal; timeoutMs?: number }): Promise<Batch>;
  close(): Promise<void>;
  // True once closed, ended by stop() or crashed: every call fails.
  readonly closed: boolean;
}

// The database was ended under a run: the visitor pressed Stop ("abort") or
// the editor's timeout expired ("timeout"). Its content is gone.
export class DbStopped extends Error {
  constructor(readonly reason: "abort" | "timeout") {
    super(reason === "abort" ? "the query was stopped" : "the query ran over the editor's timeout");
  }
}

// --- In process (tests) -----------------------------------------------------------

export function inProcess(pg: PGlite): Db {
  return {
    query: (sql, params, opts) => pg.query(sql, params, opts),
    exec: (sql) => pg.exec(sql),
    // In process, PGlite blocks the thread: nothing can stop it.
    batch: (sql) => execBatch(pg, sql),
    close: () => pg.close(),
    get closed() {
      return pg.closed;
    },
  };
}

// --- Web Worker (browser) ----------------------------------------------------------

type Pending = { resolve: (v: unknown) => void; reject: (e: unknown) => void };

export class WorkerDb implements Db {
  private readonly pending = new Map<number, Pending>();
  private seq = 0;
  private ended: Error | null = null;

  constructor(private readonly worker: Worker) {
    worker.onmessage = (ev: MessageEvent<WorkerReply>) => {
      const r = ev.data;
      const p = this.pending.get(r.id);
      if (!p) return;
      this.pending.delete(r.id);
      if (r.ok) p.resolve(r.value);
      else p.reject(revive(r.error));
    };
    worker.onerror = (ev) => {
      ev.preventDefault();
      this.end(new Error(`the database worker failed: ${ev.message}`));
    };
  }

  get closed(): boolean {
    return this.ended !== null;
  }

  // Ends the worker: the calls in flight fail with err, and every later one.
  end(err: Error): void {
    if (this.ended) return;
    this.ended = err;
    this.worker.terminate();
    for (const p of this.pending.values()) p.reject(err);
    this.pending.clear();
  }

  private call<T>(op: WorkerCall["op"], args: unknown[]): Promise<T> {
    if (this.ended) return Promise.reject(this.ended);
    const id = ++this.seq;
    return new Promise<T>((resolve, reject) => {
      this.pending.set(id, { resolve: resolve as (v: unknown) => void, reject });
      this.worker.postMessage({ id, op, args } satisfies WorkerCall);
    });
  }

  query<T>(sql: string, params?: unknown[], opts?: QueryOptions): Promise<Results<T>> {
    return this.call("query", [sql, params, opts]);
  }

  exec(sql: string): Promise<Results[]> {
    return this.call("exec", [sql]);
  }

  async batch(sql: string, stop: { signal?: AbortSignal; timeoutMs?: number } = {}): Promise<Batch> {
    const { signal, timeoutMs } = stop;
    if (signal?.aborted) throw new DbStopped("abort");
    const onAbort = () => this.end(new DbStopped("abort"));
    signal?.addEventListener("abort", onAbort, { once: true });
    const timer = timeoutMs ? setTimeout(() => this.end(new DbStopped("timeout")), timeoutMs) : undefined;
    try {
      return await this.call<Batch>("batch", [sql]);
    } finally {
      signal?.removeEventListener("abort", onAbort);
      clearTimeout(timer);
    }
  }

  async close(): Promise<void> {
    if (this.ended) return;
    await this.call("close", []).catch(() => undefined);
    this.end(new Error("the database is closed"));
  }
}

export function inWorker(): Db {
  const w = new Worker(new URL("./pg.worker.ts", import.meta.url), { type: "module", name: "basalith-demo-postgres" });
  return new WorkerDb(w);
}

export const workersAvailable = () => typeof Worker === "function";
