// Shared in-memory state of the demo server: the fictional machine, its
// projects, modules, alerts, pool settings, domain and updates. Every domain
// module of the fake API reads and changes this state; nothing outlives a
// reload. Values are fixed (seeded); times are relative to the page load
// (`loadedAt`) or to the time of the request.
import type {
  AccountTableGrant,
  AccountTableRef,
  AccountWarning,
  AlertsOutcome,
  CertMode,
  DomainResult,
  PoolResult,
  PoolValues,
  Project,
  StatusLevel,
  UpdateRun,
} from "../api-types";
import { DAY, HOUR, MINUTE, daily, hex64, noise } from "./data/clock";
import { queriesOf } from "./data/queries";

// Time of the page load: the past events of the demo (installs, backups,
// attempts) are placed relative to it.
export const loadedAt = Date.now();

// The fictional server.
export const SERVER = {
  host: "db.example.com",
  ip: "203.0.113.10",
  version: "v0.4.2",
  postgresVersion: "18.7",
  pgbouncerVersion: "1.25.1",
  valkeyVersion: "9.2.1",
  // The version offered on the Updates page: it brings a new Postgres.
  next: { version: "v0.4.3", postgresVersion: "18.8", pgbouncerVersion: "1.25.1", valkeyVersion: "9.2.1" },
  postgresPort: 5432,
  poolerPort: 6432,
  cachePort: 6380,
  // Valkey maxmemory (785 MiB here).
  cacheMaxBytes: 823_132_160,
  consolePort: 7400,
  adminEmail: "admin@example.com",
  acmeEmail: "ops@example.com",
  vercelRegion: "fra1",
  backupDir: "/var/lib/basalith/backups",
  backupRetentionDays: 14,
  // Server time is UTC: the backup runs at 03:00 UTC (RandomizedDelaySec 30 min).
  backupTime: "03:00",
  updatesHour: "04:00",
  icuLocale: "en-US",
  sharedBuffers: "1GB",
  effectiveCacheSize: "3GB",
  // Postgres reserves these for superusers (superuser_reserved_connections).
  superuserReserved: 3,
  // Connections Basalith itself keeps open (collector, console, pooler admin).
  systemConnections: 4,
  // Machine started 23 days before the load (last kernel update reboot).
  bootedAt: loadedAt - 23 * DAY - 5 * HOUR,
};

// --- Projects -------------------------------------------------------------

// What the health judgement of a database says (status.JudgeBase), fixed for
// the demo. slowForMs: the slowdown started that long before the load; the
// times themselves come from its queries (usualMeanMs, meanMsAt).
export type DemoHealth = {
  level: StatusLevel;
  cause: "" | "slow" | "locks" | "connections" | "errors" | "server" | "backup";
  slowForMs?: number;
};

// A database account (routes in accounts.ts; the pool budget counts their
// connection caps here). tables: the rights of a custom account (empty for
// read and write, which cover every table).
export type DemoAccount = {
  name: string;
  preset: "read" | "write" | "custom";
  tables: AccountTableGrant[];
  connLimit: number;
  openConnections: number;
  createdAt: number;
};

export type DemoProject = {
  name: string;
  createdAt: number;
  // Size at the load; grows slowly with time (sizeAt). Equal to what the
  // PGlite seed measures (pg_database_size), so the size shown before the
  // database is loaded is the one the SQL editor finds afterwards.
  sizeBytes: number;
  // Bytes per day of growth (from an empty database at createdAt).
  growthPerDay: number;
  // Sizes read from the project's PGlite database (pg.ts syncProject), oldest
  // first: from the first one on, they are the size (sizeAt).
  measured: { at: number; bytes: number }[];
  // Average open connections at the busiest hour (connectionsAt).
  peakConnections: number;
  tables: number;
  // Share of the server's queries per second.
  share: number;
  health: DemoHealth;
  accounts: DemoAccount[];
  // Tables and views an account can be given (engine.AccountTables), sorted
  // by schema then name. Equal to what the PGlite seed (seed/*.ts) holds, so
  // the Accounts page is right before the database is loaded; pg.ts reads it
  // again from the database once it is open (syncProject).
  relations: AccountTableRef[];
  // Paths by which an account has more than its rights (AccountWarnings).
  warnings: AccountWarning[];
};

// pg_database_size of an empty PGlite database, and of each seed once
// loaded (seed/*.ts, then ANALYZE): a new project starts at EMPTY_DB_BYTES.
export const EMPTY_DB_BYTES = 7_627_707;
const SEED_BYTES = { shop: 9_470_479, blog: 8_495_631, analytics: 13_640_207 };
// The growth that leads from an empty database at its creation to its size now.
const growth = (bytes: number, ageDays: number) => (bytes - EMPTY_DB_BYTES) / ageDays;

const tableRefs = (...names: string[]): AccountTableRef[] => names.map((table) => ({ schema: "public", table }));

function seedProjects(): DemoProject[] {
  return [
    {
      name: "shop", createdAt: loadedAt - 142 * DAY, sizeBytes: SEED_BYTES.shop, growthPerDay: growth(SEED_BYTES.shop, 142), measured: [],
      peakConnections: 12, tables: 4, share: 0.56,
      health: { level: "ok", cause: "" },
      accounts: [
        { name: "reporting", preset: "read", tables: [], connLimit: 2, openConnections: 1, createdAt: loadedAt - 61 * DAY },
        { name: "worker", preset: "write", tables: [], connLimit: 5, openConnections: 2, createdAt: loadedAt - 97 * DAY },
      ],
      relations: tableRefs("customers", "order_items", "order_summaries", "orders", "products"),
      warnings: [],
    },
    {
      name: "blog", createdAt: loadedAt - 118 * DAY, sizeBytes: SEED_BYTES.blog, growthPerDay: growth(SEED_BYTES.blog, 118), measured: [],
      peakConnections: 4, tables: 3, share: 0.13,
      health: { level: "ok", cause: "" },
      accounts: [],
      relations: tableRefs("authors", "comments", "posts"),
      // Someone ran GRANT SELECT ON posts TO PUBLIC by hand: the Accounts
      // page reports it and offers to restrict it.
      warnings: [
        {
          kind: "public_grant", object: "public.posts", privileges: ["SELECT"], restrictable: true,
          text: "On public.posts, any account can read rows",
        },
      ],
    },
    {
      name: "analytics", createdAt: loadedAt - 74 * DAY, sizeBytes: SEED_BYTES.analytics, growthPerDay: growth(SEED_BYTES.analytics, 74), measured: [],
      peakConnections: 7, tables: 1, share: 0.31,
      health: { level: "warning", cause: "slow", slowForMs: 26 * MINUTE },
      accounts: [
        { name: "metabase", preset: "read", tables: [], connLimit: 3, openConnections: 1, createdAt: loadedAt - 40 * DAY },
      ],
      relations: tableRefs("events"),
      warnings: [],
    },
  ];
}

// Size of a project at time t: the last size read from its database at or
// before t, otherwise the slow growth of its data.
export function sizeAt(p: DemoProject, t: number): number {
  for (let i = p.measured.length - 1; i >= 0; i--) if (p.measured[i].at <= t) return p.measured[i].bytes;
  return Math.max(EMPTY_DB_BYTES, Math.round(p.sizeBytes + ((t - loadedAt) / DAY) * p.growthPerDay));
}

// At most this many sizes are kept per project, one per minute.
const MAX_MEASURED = 240;

// recordSize: the size read from the project's database now.
export function recordSize(p: DemoProject, bytes: number, now = Date.now()): void {
  const last = p.measured.at(-1);
  if (last && Math.floor(last.at / MINUTE) === Math.floor(now / MINUTE)) p.measured.pop();
  p.measured.push({ at: now, bytes });
  if (p.measured.length > MAX_MEASURED) p.measured.shift();
}

// Average open connections of a project at minute t (daily cycle); none
// for a database nothing uses yet (created in the demo).
export function connectionsAt(p: DemoProject, t: number): number {
  if (p.peakConnections === 0) return 0;
  const m = Math.floor(t / MINUTE);
  // At least one for the application (its pool always holds one while it
  // has traffic), on top of what the accounts hold.
  const accounts = p.accounts.reduce((n, x) => n + x.openConnections, 0);
  return Math.max(1 + accounts, Math.round(p.peakConnections * (0.35 + 0.65 * daily(t)) + (noise(`conn:${p.name}`, m) - 0.5) * 2));
}

// Basalith project name rules (internal/engine/names.go): null when valid,
// otherwise the text of the Go error (engine.ErrInvalidName wrapped).
const NAME_RE = /^[a-z][a-z0-9_]{0,40}$/;
// default: the Valkey cache refuses it as a user name.
const RESERVED = new Set(["postgres", "template0", "template1", "pgbouncer", "pgbouncer_auth", "pgbouncer_admin", "basalith", "default"]);
const RESERVED_PREFIXES = ["basalith_", "pgbouncer_"];
export const MIGRATE_SUFFIX = "_migrate";

// Go's %q for the names that reach here (JSON quoting is the same for them).
const q = (s: string) => JSON.stringify(s);

export function validateProjectName(name: string): string | null {
  const head = "invalid project name: ";
  if (!NAME_RE.test(name)) return `${head}${q(name)} must be 1 to 41 characters (lowercase letters, digits, _) and start with a letter`;
  if (RESERVED.has(name)) return `${head}${q(name)} is a reserved name`;
  for (const p of RESERVED_PREFIXES) {
    if (name.startsWith(p)) return `${head}${q(name)} starts with ${p}, a prefix reserved for Basalith`;
  }
  if (name.startsWith("pg_")) return `${head}${q(name)} starts with pg_, a prefix reserved for Postgres`;
  if (name.endsWith(MIGRATE_SUFFIX)) return `${head}${q(name)} ends with ${MIGRATE_SUFFIX}`;
  return null;
}

// writeEngineError texts (internal/api/projects.go).
export const msgProjectNotFound = (name: string) => `No project ${name}.`;
export const msgProjectExists = (name: string) => `Project ${name} already exists.`;

// --- Backups ----------------------------------------------------------------

export type DemoBackup = { file: string; at: string; sizeBytes: number };

const pad = (n: number) => String(n).padStart(2, "0");

// Nightly backups of a project, the most recent first: one per night at
// 03:00 UTC plus a few minutes, kept backupRetentionDays days, none before
// the project existed.
export function backupsOf(p: DemoProject, now = Date.now()): DemoBackup[] {
  const out: DemoBackup[] = [];
  const today = Math.floor(now / DAY) * DAY;
  for (let d = 0; d < SERVER.backupRetentionDays + 1; d++) {
    const night = today - d * DAY;
    const minutes = 2 + Math.floor(noise(`backup:${p.name}`, night / DAY) * 24);
    const at = night + 3 * HOUR + minutes * MINUTE + Math.floor(noise(`backup-s:${p.name}`, night / DAY) * 60) * 1000;
    if (at > now || at < p.createdAt) continue;
    if (now - at > SERVER.backupRetentionDays * DAY) continue;
    const dt = new Date(at);
    const stamp = `${dt.getUTCFullYear()}${pad(dt.getUTCMonth() + 1)}${pad(dt.getUTCDate())}T${pad(dt.getUTCHours())}${pad(dt.getUTCMinutes())}${pad(dt.getUTCSeconds())}Z`;
    // A compressed dump is about a fifth of the database on disk.
    const size = Math.round(sizeAt(p, at) * (0.19 + noise(`backup-z:${p.name}`, night / DAY) * 0.02));
    out.push({ file: `${p.name}-${stamp}.dump`, at: new Date(at).toISOString().replace(/\.\d{3}Z$/, "Z"), sizeBytes: size });
  }
  return out;
}

// --- Modules --------------------------------------------------------------

export const MODULE_NAMES = ["certificate", "firewall", "protection", "backups", "console", "alerts", "updates"] as const;
export type ModuleName = (typeof MODULE_NAMES)[number];

// --- Pool settings ----------------------------------------------------------

// Bounds and constants of internal/poolsettings.
export const POOL_BOUNDS = {
  size: { min: 1, max: 500 },
  reserve: { min: 0, max: 100 },
  clients: { min: 10, max: 3000 },
  maxConnections: { min: 20, max: 1000 },
};
export const POOL_MODES = ["transaction", "session"];
export const MIGRATE_POOL_SIZE = 3;
export const POOLER_NOFILE = 4096;
export const NOFILE_MARGIN = 100;
// Connection cap of each explorer role (basalith_x_<project>), engine.ExplorerConnLimit.
export const EXPLORER_CONN_LIMIT = 10;
// pgbouncer.ini settings that the console does not change.
export const RESERVE_TIMEOUT_SECONDS = 5;
export const SERVER_IDLE_TIMEOUT_SECONDS = 600;

// Request of the console being processed by "root": the result moves from
// running to its end state at doneAt.
export type PoolJob = {
  id: string;
  before: PoolValues;
  after: PoolValues;
  restart: boolean;
  startedAt: number;
  runningAt: number;
  doneAt: number;
  downtimeSeconds: number;
};

// An update started from the page: its steps follow the time (server.ts).
export type UpdateJob = { id: string; startedAt: number };

// --- Alerts -----------------------------------------------------------------

export type AlertsJob = {
  id: string;
  at: number;
  doneAt: number;
  outcome: Omit<AlertsOutcome, "at">;
  // What the request changes once applied.
  apply: () => void;
  test: boolean;
};

// --- The state ------------------------------------------------------------

type State = {
  projects: DemoProject[];
  modules: Record<ModuleName, boolean>;
  // Accesses to the shared Valkey. Names, dates and clients only: the
  // passwords are never kept, they are shown once in the answer.
  cacheAccesses: DemoCacheAccess[];
  alerts: {
    channels: string[];
    last: AlertsOutcome | null;
    tests: Record<string, AlertsOutcome>;
    job: AlertsJob | null;
  };
  pool: {
    values: PoolValues;
    // Revision of the files: each applied change makes new digests.
    revision: number;
    last: PoolResult | null;
    job: PoolJob | null;
  };
  // installed: v0.4.3 took the place of v0.4.2, until the page is reloaded.
  updates: {
    installed: boolean;
    last: UpdateRun | null;
    job: UpdateJob | null;
  };
  domain: {
    mode: CertMode;
    certNotAfter: number;
    last: DomainResult | null;
  };
};

export type DemoCacheAccess = { name: string; clients: number; createdAt: number };

function seedCacheAccesses(): DemoCacheAccess[] {
  return [
    { name: "blog-production", clients: 1, createdAt: loadedAt - 9 * DAY },
    { name: "shop-dev", clients: 0, createdAt: loadedAt - 5 * DAY },
    { name: "shop-preview", clients: 1, createdAt: loadedAt - 5 * DAY + HOUR },
    { name: "shop-production", clients: 2, createdAt: loadedAt - 5 * DAY + 2 * HOUR },
  ];
}

const iso = (t: number) => new Date(t).toISOString();

function seedState(): State {
  return {
    projects: seedProjects(),
    cacheAccesses: seedCacheAccesses(),
    modules: { certificate: true, firewall: true, protection: true, backups: true, console: true, alerts: true, updates: true },
    alerts: {
      channels: ["discord"],
      last: {
        id: "6f1c0e9a2b7d4e5f8a1b3c5d7e9f0a2b", action: "test", channel: "discord", ok: true,
        message: "Test message sent on Discord", at: iso(loadedAt - 52 * DAY + 3 * MINUTE),
      },
      tests: {
        discord: {
          id: "6f1c0e9a2b7d4e5f8a1b3c5d7e9f0a2b", action: "test", channel: "discord", ok: true,
          message: "Test message sent on Discord", at: iso(loadedAt - 52 * DAY + 3 * MINUTE),
        },
      },
      job: null,
    },
    pool: {
      values: { size: 8, reserve: 2, mode: "transaction", clients: 1000, maxConnections: 120 },
      revision: 1,
      last: {
        id: "c2d81f0e7a654b3c9d0e1f2a3b4c5d6e", source: "console", state: "applied",
        message: "Settings applied; requests through PgBouncer waited 2.3 s, none refused",
        before: { size: 10, reserve: 5, mode: "transaction", clients: 1000, maxConnections: 100 },
        after: { size: 8, reserve: 2, mode: "transaction", clients: 1000, maxConnections: 120 },
        restart: true, downtimeSeconds: 2.3, held: true,
        startedAt: iso(loadedAt - 66 * DAY - 2 * HOUR), at: iso(loadedAt - 66 * DAY - 2 * HOUR + 9_000),
      },
      job: null,
    },
    updates: { installed: false, last: null, job: null },
    domain: {
      mode: "letsencrypt",
      // Let's Encrypt: 90 days, renewed 30 days before the end.
      certNotAfter: loadedAt + 61 * DAY + 7 * HOUR,
      last: null,
    },
  };
}

export const state: State = seedState();

// What the server runs now.
export const running = () => (state.updates.installed ? SERVER.next : SERVER);

// Puts the seed back (tests).
export function resetState(): void {
  Object.assign(state, seedState());
}

// --- Project events (Task 4 creates and drops the PGlite databases) ----------

type ProjectListener = (name: string) => void;
const created = new Set<ProjectListener>();
const deleted = new Set<ProjectListener>();

export function onProjectCreated(f: ProjectListener): () => void {
  created.add(f);
  return () => created.delete(f);
}
export function onProjectDeleted(f: ProjectListener): () => void {
  deleted.add(f);
  return () => deleted.delete(f);
}
export function emitProjectCreated(name: string): void {
  for (const f of created) f(name);
}
export function emitProjectDeleted(name: string): void {
  for (const f of deleted) f(name);
}

// --- Derived values ---------------------------------------------------------

export function findProject(name: string): DemoProject | undefined {
  return state.projects.find((p) => p.name === name);
}

// Projects sorted by name, as engine.List returns them.
export function projectsByName(): DemoProject[] {
  return [...state.projects].sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
}

export const fmtMs = (ms: number) => (ms < 0.95 ? `${ms.toFixed(1)} ms` : Math.round(ms) < 1000 ? `${Math.round(ms)} ms` : `${(ms / 1000).toFixed(1)} s`);
// status.staleFor: minutes, then hours beyond 120 min.
export const staleFor = (ms: number) => (ms > 120 * MINUTE ? `${Math.floor(ms / HOUR)} h` : `${Math.floor(ms / MINUTE)} min`);

// Start of the slowdown of a project (null if it is not slow).
export function slowSince(p: DemoProject): number | null {
  return p.health.cause === "slow" && p.health.slowForMs ? loadedAt - p.health.slowForMs : null;
}

// Usual mean time of the queries of a project (its baseline), in ms; null
// without known queries.
export function usualMeanMs(p: DemoProject): number | null {
  const qs = queriesOf(p.name);
  const calls = qs.reduce((n, q) => n + q.perHour, 0);
  return calls > 0 ? qs.reduce((n, q) => n + q.perHour * q.meanMs, 0) / calls : null;
}

// Mean time of the queries of a project at time t (slow queries count
// their slow time after the slowdown started).
export function meanMsAt(p: DemoProject, t: number): number | null {
  const since = slowSince(p);
  const qs = queriesOf(p.name);
  const calls = qs.reduce((n, q) => n + q.perHour, 0);
  if (calls === 0) return null;
  const slow = since !== null && t >= since;
  return qs.reduce((n, q) => n + q.perHour * (slow && q.slowMs !== undefined ? q.slowMs : q.meanMs), 0) / calls;
}

// The slowdown of a project (status.Slow), null if it is not slow.
export function slowOf(p: DemoProject, now = Date.now()): { since: string; meanMs: number; baselineMs: number } | null {
  const since = slowSince(p);
  const mean = meanMsAt(p, now);
  const base = usualMeanMs(p);
  if (since === null || mean === null || base === null) return null;
  return { since: iso(since), meanMs: mean, baselineMs: base };
}

// The verdict reason of a project (status.JudgeBase), "" when healthy.
export function projectReason(p: DemoProject, now = Date.now()): string {
  const s = slowOf(p, now);
  if (s) return `Slow for ${staleFor(now - Date.parse(s.since))}: ${fmtMs(s.meanMs)} instead of ${fmtMs(s.baselineMs)}.`;
  return "";
}

// The Project body of the API (projectBody in internal/api/projects.go).
export function projectBody(p: DemoProject, now = Date.now()): Project {
  const last = backupsOf(p, now)[0];
  const level = p.health.level;
  return {
    name: p.name,
    sizeBytes: sizeAt(p, now),
    connections: connectionsAt(p, now),
    tables: p.tables,
    status: level === "ok" ? "healthy" : level,
    statusReason: projectReason(p, now),
    statusCause: level === "ok" ? "" : p.health.cause,
    // time.RFC3339, seconds only.
    lastBackupAt: last ? last.at : null,
  };
}

// Connections open on the whole server at minute t.
export function serverConnectionsAt(t: number): number {
  return SERVER.systemConnections + state.projects.reduce((n, p) => n + connectionsAt(p, t), 0);
}

// What the pool budget counts besides the settings (poolsettings.Usage).
export function poolUsage() {
  const names = projectsByName().map((p) => p.name);
  return {
    bases: names,
    accountLimits: projectsByName().flatMap((p) => p.accounts.map((a) => a.connLimit)),
    explorerLimits: names.map(() => EXPLORER_CONN_LIMIT),
    superuserReserved: SERVER.superuserReserved,
    reserved: 0,
  };
}

// Digests of pgbouncer.ini and basalith.conf for the current revision.
export function poolDigests() {
  return {
    pgbouncer: hex64(`pgbouncer.ini#${state.pool.revision}#${JSON.stringify(state.pool.values)}`),
    postgres: hex64(`basalith.conf#${state.pool.revision}#${state.pool.values.maxConnections}`),
  };
}

// A new request id: 32 hexadecimal characters (newRequestID).
export function requestId(): string {
  const b = new Uint8Array(16);
  crypto.getRandomValues(b);
  return Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
}

export { iso };
