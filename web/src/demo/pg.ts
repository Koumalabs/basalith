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
//
// The session runs under the project's role, as the real explorer's
// connections do (internal/explorer/sql.go): the role owns the database and
// every object of the seed, and is no superuser, so CREATE ROLE, ALTER SYSTEM
// and the like are refused with Postgres' own errors. The accounts of the
// Accounts page are roles of that database with their rights (syncAccount).
// What only the server may do (seeding, ANALYZE, account roles, the reads
// that follow a write) goes through asAdmin, which the visitor's requests
// never reach. PGlite's single session is always authenticated as the
// bootstrap superuser, so SET SESSION AUTHORIZATION could climb back: the
// editor refuses it (sql.ts), and every request ends by putting the session
// back under the project's role.
//
// At most MAX_OPEN databases stay open (each holds a PGlite heap of tens of
// MB, a phone tab would not survive many): opening another closes the least
// recently used. A closed database comes back from its seed (empty for a
// database created in the demo) like one ended by Stop: if the visitor had
// changed it, the banner says so.
import { inProcess, inWorker, workersAvailable, type Db } from "./db";
import { findProject, onProjectDeleted, recordSize, type DemoAccount, type DemoProject } from "./state";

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
  // Ended under a request (closed by Stop, the timeout, a crash, or to free
  // memory).
  ended?: boolean;
  // Written to (rows, the SQL editor) since it opened.
  changed?: boolean;
};

// Databases kept open at once; dbs is in order of use, least recent first.
export const MAX_OPEN = 2;
// PGlite's bootstrap superuser, the session's authenticated user.
const ADMIN = "postgres";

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
  const role = ident(name);
  // engine.Create: the project's role, LOGIN and nothing more, owns its
  // database (and so the public schema, owned by pg_database_owner).
  await db.exec(`CREATE ROLE ${role} WITH LOGIN; ALTER DATABASE ${ident(ADMIN)} OWNER TO ${role}`);
  if (entry.seed) {
    // Created by the project's role: every object of the seed is its own.
    await db.exec(`SET SESSION AUTHORIZATION ${role}`);
    await db.exec(await seedSQL(entry.seed));
    await db.exec(`SET SESSION AUTHORIZATION ${ident(ADMIN)}`);
    await publicGrants(db, findProject(name));
    // reltuples: the row estimates the Tables page and the editor show.
    await db.exec("ANALYZE");
  }
  for (const a of findProject(name)?.accounts ?? []) await applyAccount(db, name, a);
  await syncProject(name, db);
  await db.exec(`SET SESSION AUTHORIZATION ${role}`);
  if (entry.dropped) {
    await db.close();
    throw new Error(`database ${name} was dropped while it opened`);
  }
  entry.db = db;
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

// The entry of the database of name, created (open started) on first use, and
// marked as the most recently used; opening one more than MAX_OPEN closes the
// least recently used.
function entryOf(name: string): Entry {
  const e = dbs.get(name);
  if (e) {
    dbs.delete(name);
    dbs.set(name, e);
    return e;
  }
  const entry = { seed: asSeed(name), tail: Promise.resolve(), dropped: false } as Entry;
  entry.ready = open(name, entry);
  // A failed open is not kept: the next request tries again.
  entry.ready.catch(() => {
    if (dbs.get(name) === entry) dbs.delete(name);
  });
  dbs.set(name, entry);
  for (const [other, o] of dbs) {
    if (dbs.size <= MAX_OPEN) break;
    if (other !== name) evict(other, o);
  }
  return entry;
}

// Closes the database of name to free memory, once the requests already
// queued on it are done; the next request opens it again from its seed.
function evict(name: string, e: Entry): void {
  dbs.delete(name);
  e.tail = e.tail.then(async () => {
    if (e.ended) return;
    e.ended = true;
    const db = await e.ready.catch(() => null);
    await db?.close().catch(() => undefined);
    if (e.changed) for (const f of resetListeners) f(name, e.seed, "memory");
  });
}

// The database of project name, created (and seeded) on first use.
export function ensureDatabase(name: string): Promise<Db> {
  return entryOf(name).ready;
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

// Runs fn with the database of name to itself, under the project's role, then
// ends any transaction fn left open and resets the session (search_path,
// temporary tables...), back under the project's role whatever fn did.
export function withDatabase<T>(name: string, fn: (db: Db) => Promise<T>): Promise<T> {
  const e = entryOf(name);
  const run = e.tail.then(async (): Promise<T> => {
    // Ended by a request queued before this one, or closed to free memory:
    // opened again from the seed.
    if (e.ended) return withDatabase(name, fn);
    const db = await e.ready;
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
        await db.exec(`SET SESSION AUTHORIZATION ${ident(name)}`).catch(() => undefined);
      }
    }
  });
  e.tail = run.catch(() => undefined);
  return run;
}

// withDatabase as the server itself (PGlite's superuser): for the demo API's
// own work, never for a visitor's statement.
function asAdmin<T>(name: string, fn: (db: Db) => Promise<T>): Promise<T> {
  return withDatabase(name, async (db) => {
    await db.exec(`SET SESSION AUTHORIZATION ${ident(ADMIN)}`);
    return fn(db);
  });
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
  const e = dbs.get(name);
  if (!e?.db) return Promise.resolve();
  e.changed = true;
  return asAdmin(name, async (db) => {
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

// why: "stop" for a database ended under a request, "memory" for one closed
// to keep MAX_OPEN open (only told when the visitor had written to it).
type ResetListener = (name: string, seed: SeedName | null, why: "stop" | "memory") => void;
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
  for (const f of resetListeners) f(name, e.seed, "stop");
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
  await asAdmin(name, (db) => db.exec(`REVOKE ${privileges.join(", ")} ON ${ident(schema)}.${ident(table)} FROM PUBLIC`));
}

// --- Accounts as roles ----------------------------------------------------------

const lit = (s: string) => `'${s.replaceAll("'", "''")}'`;

// The account a of project as a role of its open database (created, or
// changed: its rights set again), or the role dropped when a is null. A
// database not open yet creates its accounts when it opens.
export async function syncAccount(project: string, name: string, a: DemoAccount | null): Promise<void> {
  if (!dbs.has(project)) return; // opening counts: wait for it
  await asAdmin(project, async (db) => {
    if (a) return applyAccount(db, project, a);
    const role = ident(`${project}.${name}`);
    if (await roleExists(db, `${project}.${name}`)) await db.exec(`DROP OWNED BY ${role}; DROP ROLE ${role}`);
  });
}

async function roleExists(db: Db, role: string): Promise<boolean> {
  return (await db.query("SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = $1", [role])).rows.length > 0;
}

// engine.CreateAccount and grantAccount, as superuser on the session: the
// role (accountRoleSQL), its marker, CONNECT, then the rights of its preset on
// what the project covers (its schemas, tables, views and sequences, not those
// of an extension), and the owner's default privileges for Read and Write.
async function applyAccount(db: Db, project: string, a: DemoAccount): Promise<void> {
  const name = `${project}.${a.name}`;
  const id = ident(name);
  const owner = ident(project);
  const attrs = `LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS NOINHERIT CONNECTION LIMIT ${a.connLimit}`;
  const stmts: string[] = [];
  if (await roleExists(db, name)) stmts.push(`DROP OWNED BY ${id}`, `ALTER ROLE ${id} WITH ${attrs}`);
  else stmts.push(`CREATE ROLE ${id} ${attrs}`);
  stmts.push(
    `COMMENT ON ROLE ${id} IS ${lit(`basalith-account:v2:${project}:${a.preset}`)}`,
    `GRANT CONNECT ON DATABASE ${ident(ADMIN)} TO ${id}`,
  );
  const cov = await coverage(db);
  if (a.preset === "custom") {
    const schemas = new Set<string>();
    const insert = new Set<string>();
    for (const t of a.tables) {
      const privs = (["select", "insert", "update", "delete"] as const).filter((k) => t[k]).map((k) => k.toUpperCase());
      stmts.push(`GRANT ${privs.join(", ")} ON TABLE ${ident(t.schema, t.table)} TO ${id}`);
      schemas.add(t.schema);
      if (t.insert) insert.add(ident(t.schema, t.table));
    }
    for (const s of schemas) stmts.push(`GRANT USAGE ON SCHEMA ${ident(s)} TO ${id}`);
    for (const q of cov.sequences) if (q.table && insert.has(q.table)) stmts.push(`GRANT USAGE, SELECT ON SEQUENCE ${q.name} TO ${id}`);
  } else {
    const write = a.preset === "write";
    const tbl = write ? "SELECT, INSERT, UPDATE, DELETE" : "SELECT";
    const seq = write ? "SELECT, USAGE" : "SELECT";
    for (const s of cov.schemas) stmts.push(`GRANT USAGE ON SCHEMA ${s} TO ${id}`);
    for (const t of cov.tables) stmts.push(`GRANT ${tbl} ON TABLE ${t} TO ${id}`);
    for (const q of cov.sequences) stmts.push(`GRANT ${seq} ON SEQUENCE ${q.name} TO ${id}`);
    stmts.push(
      `ALTER DEFAULT PRIVILEGES FOR ROLE ${owner} GRANT ${tbl} ON TABLES TO ${id}`,
      `ALTER DEFAULT PRIVILEGES FOR ROLE ${owner} GRANT ${seq} ON SEQUENCES TO ${id}`,
      `ALTER DEFAULT PRIVILEGES FOR ROLE ${owner} GRANT USAGE ON SCHEMAS TO ${id}`,
    );
  }
  await db.exec(stmts.join(";\n"));
}

// What an account can cover (engine's readCoverage, simplified): the schemas
// and relations outside the system ones and extensions, quoted; each sequence
// with the table that owns it, if any.
async function coverage(db: Db): Promise<{ schemas: string[]; tables: string[]; sequences: { name: string; table: string | null }[] }> {
  const user = `n.nspname NOT LIKE 'pg\\_%' AND n.nspname <> 'information_schema'`;
  const notExt = (cls: string, oid: string) =>
    `NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.classid = '${cls}'::pg_catalog.regclass AND d.objid = ${oid} AND d.deptype = 'e')`;
  const schemas = await db.query<{ n: string }>(`
SELECT pg_catalog.quote_ident(n.nspname) AS n FROM pg_catalog.pg_namespace n
 WHERE ${user} AND ${notExt("pg_catalog.pg_namespace", "n.oid")} ORDER BY 1`);
  const rels = await db.query<{ n: string; kind: string; owner: string | null }>(`
SELECT pg_catalog.quote_ident(n.nspname) || '.' || pg_catalog.quote_ident(c.relname) AS n, c.relkind::text AS kind,
       (SELECT pg_catalog.quote_ident(tn.nspname) || '.' || pg_catalog.quote_ident(t.relname)
          FROM pg_catalog.pg_depend d JOIN pg_catalog.pg_class t ON t.oid = d.refobjid JOIN pg_catalog.pg_namespace tn ON tn.oid = t.relnamespace
         WHERE d.classid = 'pg_catalog.pg_class'::pg_catalog.regclass AND d.objid = c.oid AND d.refclassid = 'pg_catalog.pg_class'::pg_catalog.regclass
           AND d.deptype IN ('a', 'i') LIMIT 1) AS owner
  FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
 WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S') AND ${user} AND ${notExt("pg_catalog.pg_class", "c.oid")} ORDER BY 1`);
  return {
    schemas: schemas.rows.map((r) => r.n),
    tables: rels.rows.filter((r) => r.kind !== "S").map((r) => r.n),
    sequences: rels.rows.filter((r) => r.kind === "S").map((r) => ({ name: r.n, table: r.owner })),
  };
}
