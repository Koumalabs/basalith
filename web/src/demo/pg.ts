// The demo's Postgres: one PGlite database per project, in the browser, each
// in its own Web Worker (db.ts; in process in the tests). PGlite (its wasm
// and data files, ~16 MB before compression) is imported on the first
// explorer request only, never on the first paint. The seed
// databases (shop, blog, analytics) are filled on first use; a database
// created in the demo starts empty; a deleted one is closed and dropped.
//
// Each explorer request runs inside withDatabase, which gives it the
// database alone (a PGlite instance is one session) and then puts the session
// back as a fresh connection would find it, like the Go explorer that opens
// one connection per request.
//
// A database ended under a request (the editor's Stop or timeout ends its
// worker, PGlite cannot cancel a statement) is forgotten: the next request
// opens it again from its seed, and the visitor's changes to it are gone.
// onDatabaseReset tells the demo banner.
import { inProcess, inWorker, workersAvailable, type Db } from "./db";
import { findProject, onProjectDeleted, recordSize, type DemoProject } from "./state";

export type { Db };
export type SeedName = "shop" | "blog" | "analytics";

type Entry = {
  ready: Promise<Db>;
  db?: Db;
  // The seed this database was filled with, null for an empty one.
  seed: SeedName | null;
  // Tail of the requests of this database: each waits for the previous one.
  tail: Promise<unknown>;
  dropped: boolean;
  // Ended under a request (closed by Stop, the timeout or a crash).
  ended?: boolean;
};

const SEEDS: readonly SeedName[] = ["shop", "blog", "analytics"];
const dbs = new Map<string, Entry>();
// Seed projects whose database has never been dropped: a project deleted and
// created again under the same name is a new, empty database.
const seedable = new Set<SeedName>(SEEDS);

let lib: Promise<typeof import("@electric-sql/pglite")> | null = null;
const loadLib = () => (lib ??= import("@electric-sql/pglite"));

async function seedSQL(seed: SeedName): Promise<string> {
  const m = await import("./seed");
  return m.seedSQL(seed);
}

function asSeed(name: string): SeedName | null {
  return seedable.has(name as SeedName) ? (name as SeedName) : null;
}

// A worker in the browser; in process in the tests (Node has no Web Worker).
// Outside the tests the in-process branch is dead code, so the build does not
// emit a second PGlite chunk for the main thread.
async function engine(): Promise<Db> {
  if (workersAvailable() || import.meta.env.MODE !== "test") return inWorker();
  const { PGlite } = await loadLib();
  const { contribExtensions } = await import("./contrib");
  const pg = new PGlite({ extensions: await contribExtensions() });
  await pg.waitReady;
  return inProcess(pg);
}

async function open(name: string, entry: Entry): Promise<Db> {
  const db = await engine();
  if (entry.seed) {
    await db.exec(await seedSQL(entry.seed));
    await publicGrants(db, findProject(name));
    // reltuples: the row estimates the Tables page and the editor show.
    await db.exec("ANALYZE");
  }
  if (entry.dropped) {
    await db.close();
    throw new Error(`database ${name} was dropped while it opened`);
  }
  entry.db = db;
  await syncProject(name, db);
  return db;
}

// The GRANT ... TO PUBLIC the Accounts page reports for a seed project, while
// the warning has not been restricted (accounts.ts revokes it otherwise).
async function publicGrants(db: Db, p: DemoProject | undefined): Promise<void> {
  for (const w of p?.warnings ?? []) {
    if (w.kind !== "public_grant") continue;
    const [schema, table] = w.object.split(".");
    await db.exec(`GRANT ${w.privileges.join(", ")} ON ${ident(schema)}.${ident(table)} TO PUBLIC`);
  }
}

// The database of project name, created (and seeded) on first use.
export function ensureDatabase(name: string): Promise<Db> {
  let e = dbs.get(name);
  if (!e) {
    const entry = { seed: asSeed(name), tail: Promise.resolve(), dropped: false } as Entry;
    entry.ready = open(name, entry);
    // A failed open is not kept: the next request tries again.
    entry.ready.catch(() => {
      if (dbs.get(name) === entry) dbs.delete(name);
    });
    dbs.set(name, entry);
    e = entry;
  }
  return e.ready;
}

// True once the database of name is open (no load is started).
export function isLoaded(name: string): boolean {
  return dbs.get(name)?.db !== undefined;
}

// The seed held by the database of name, null for an empty one.
export function seedOf(name: string): SeedName | null {
  return dbs.get(name)?.seed ?? asSeed(name);
}

// Closes and forgets the database of name; a seed project dropped this way
// comes back empty if it is created again.
export async function dropDatabase(name: string): Promise<void> {
  seedable.delete(name as SeedName);
  const e = dbs.get(name);
  if (!e) return;
  dbs.delete(name);
  e.dropped = true;
  await e.tail.catch(() => undefined);
  await e.db?.close();
}

// Runs fn with the database of name to itself, then ends any transaction fn
// left open and resets the session (search_path, temporary tables...).
export async function withDatabase<T>(name: string, fn: (db: Db) => Promise<T>): Promise<T> {
  const db = await ensureDatabase(name);
  const e = dbs.get(name)!;
  const run = e.tail.then(async (): Promise<T> => {
    // Ended by a request queued before this one: opened again from the seed.
    if (e.ended) return withDatabase(name, fn);
    try {
      return await fn(db);
    } finally {
      if (db.closed && !e.dropped) ended(name, e);
      // As a closed connection: open transaction rolled back, then settings,
      // temporary tables, prepared statements and LISTENs gone (DISCARD ALL
      // cannot run in the same message as the ROLLBACK).
      if (!db.closed) {
        await db.exec("ROLLBACK").catch(() => undefined);
        await db.exec("DISCARD ALL").catch(() => undefined);
      }
    }
  });
  e.tail = run.catch(() => undefined);
  return run;
}

// pgx.Identifier.Sanitize: double quotes, inner quotes doubled, NUL removed.
export function ident(...parts: string[]): string {
  return parts.map((p) => `"${p.replaceAll("\0", "").replaceAll('"', '""')}"`).join(".");
}

// The covered relations (engine.AccountTables) and the table count
// (engine.countTables) of the project, read from its database: what the
// Accounts page offers and the project list shows. Call it again after a
// statement that can change the structure.
export async function syncProject(name: string, db: Db): Promise<void> {
  const p = findProject(name);
  if (!p) return;
  const rel = await db.query<{ schema: string; table: string }>(`
SELECT n.nspname::text AS schema, c.relname::text AS table
  FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
 WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND NOT c.relispartition
   AND n.nspname NOT LIKE 'pg\\_%' AND n.nspname <> 'information_schema'
   AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.classid = 'pg_catalog.pg_class'::pg_catalog.regclass AND d.objid = c.oid AND d.deptype = 'e')
 ORDER BY n.nspname COLLATE "C", c.relname COLLATE "C"`);
  const cnt = await db.query<{ n: number }>(`
SELECT pg_catalog.count(*)::int AS n FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace ns ON ns.oid = c.relnamespace
 WHERE c.relkind IN ('r', 'p') AND ns.nspname NOT IN ('pg_catalog', 'information_schema') AND ns.nspname NOT LIKE 'pg_toast%'`);
  const size = await db.query<{ n: number }>("SELECT pg_catalog.pg_database_size(pg_catalog.current_database())::float8 AS n");
  p.relations = rel.rows.map((r) => ({ schema: r.schema, table: r.table }));
  p.tables = cnt.rows[0]?.n ?? 0;
  recordSize(p, size.rows[0].n);
}

// autovacuum's analyze rule (threshold 50 rows, scale factor 0.1): the tables
// changed enough since their last ANALYZE are analyzed, so the row estimates
// of the Tables page follow the writes as on a real server (where it happens
// within a minute).
async function autoAnalyze(db: Db): Promise<void> {
  await db.query("SELECT pg_catalog.pg_stat_force_next_flush()");
  const due = await db.query<{ name: string }>(`
SELECT pg_catalog.quote_ident(s.schemaname::text) || '.' || pg_catalog.quote_ident(s.relname::text) AS name
  FROM pg_catalog.pg_stat_user_tables s JOIN pg_catalog.pg_class c ON c.oid = s.relid
 WHERE c.relkind = 'r' AND s.n_mod_since_analyze > 50 + 0.1 * GREATEST(c.reltuples, 0)`);
  for (const r of due.rows) await db.exec(`ANALYZE ${r.name}`);
}

// After a write (rows or SQL editor), once its session is closed: what the
// server would notice (row estimates, then table count, relations and size).
export function afterWrite(name: string): Promise<void> {
  if (!dbs.get(name)?.db) return Promise.resolve();
  return withDatabase(name, async (db) => {
    await autoAnalyze(db);
    await syncProject(name, db);
  });
}

// The database of name stopped under a request (PGlite exited): forgotten, so
// that the next request opens it again (a seed database comes back seeded).
export async function forgetDatabase(name: string): Promise<void> {
  const e = dbs.get(name);
  if (!e) return;
  ended(name, e);
  await e.db?.close().catch(() => undefined);
}

// --- Databases ended under a request --------------------------------------------

type ResetListener = (name: string, seed: SeedName | null) => void;
const resetListeners = new Set<ResetListener>();

// Called when the database of a project was ended (Stop, timeout, crash) and
// will come back from its seed (or empty) on the next request.
export function onDatabaseReset(f: ResetListener): () => void {
  resetListeners.add(f);
  return () => resetListeners.delete(f);
}

function ended(name: string, e: Entry): void {
  if (e.ended) return;
  e.ended = true;
  if (dbs.get(name) === e) dbs.delete(name);
  for (const f of resetListeners) f(name, e.seed);
}

onProjectDeleted((name) => void dropDatabase(name));

// Tests: closes every database and puts the seeds back.
export async function resetDatabases(): Promise<void> {
  const all = [...dbs.keys()];
  await Promise.all(all.map((n) => dropDatabase(n)));
  for (const s of SEEDS) seedable.add(s);
}

// RestrictPublic of a public grant: REVOKE on the open database (a database
// not open yet is seeded without the grant, the warning being gone).
export async function revokePublic(name: string, object: string, privileges: string[]): Promise<void> {
  if (!dbs.has(name)) return; // opening counts: wait for it
  const [schema, table] = object.split(".");
  await withDatabase(name, (db) => db.exec(`REVOKE ${privileges.join(", ")} ON ${ident(schema)}.${ident(table)} FROM PUBLIC`));
}
