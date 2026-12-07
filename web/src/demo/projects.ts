// Projects of the demo (internal/api/projects.go, pool.go): the list, a
// project, its creation and deletion, its connection URLs and password, and
// its connection pool (engine.Pool). Backups: backups.ts; accounts:
// accounts.ts; Health: health.ts.
import type { CacheConnection, PoolReport } from "../api-types";
import type { LegacyConnection as Connection, LegacyCreatedProject as CreatedProject, LegacyProject as Project } from "./legacyCacheTypes";
import { noise } from "./data/clock";
import { decodeStrict } from "./decode";
import { fail, noContent, ok, route, type DemoRequest, type DemoResponse } from "./router";
import { SELF_SIGNED_PEM, budgetOf } from "./server";
import {
  MIGRATE_POOL_SIZE,
  MIGRATE_SUFFIX,
  RESERVE_TIMEOUT_SECONDS,
  SERVER,
  SERVER_IDLE_TIMEOUT_SECONDS,
  EMPTY_DB_BYTES,
  connectionsAt,
  emitProjectCreated,
  emitProjectDeleted,
  findProject,
  msgProjectExists,
  msgProjectNotFound,
  projectBody,
  projectsByName,
  serverConnectionsAt,
  state,
  validateProjectName,
  type DemoProject,
} from "./state";

const msgInvalidRequest = "Invalid request.";
const msgConfirmMismatch = "The retyped name does not match: nothing was deleted.";
// Placeholder of the password in the URLs given again after creation.
const PASSWORD_PLACEHOLDER = "PASSWORD";

// --- Shared helpers (accounts.ts, backups.ts, health.ts use them) ------------

export const invalidRequest = () => fail(400, "bad_request", msgInvalidRequest);
export const projectNotFound = (name: string) => fail(404, "project_not_found", msgProjectNotFound(name));

// pathName: {name} validated with the engine rules, then the project looked
// up; otherwise the Go answer (400 invalid_name, 404 project_not_found).
export function pathProject(req: DemoRequest): DemoProject | DemoResponse {
  const name = req.params.name;
  const bad = validateProjectName(name);
  if (bad) return fail(400, "invalid_name", bad);
  return findProject(name) ?? projectNotFound(name);
}

// A DemoProject has no status field: a value with one is a response.
export const isResponse = (x: unknown): x is DemoResponse => typeof x === "object" && x !== null && "status" in x;

// engine.GeneratePassword: 32 characters [A-Za-z0-9], drawn without bias.
const ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789";
export function generatePassword(): string {
  const limit = 256 - (256 % ALPHABET.length);
  let out = "";
  const buf = new Uint8Array(64);
  while (out.length < 32) {
    crypto.getRandomValues(buf);
    for (const b of buf) {
      if (b >= limit) continue;
      out += ALPHABET[b % ALPHABET.length];
      if (out.length === 32) break;
    }
  }
  return out;
}

// With a domain, applications verify the certificate and the name
// (install.sslMode); "require" only on an IP address with a self-signed one.
export const sslMode = () => (state.domain.mode === "selfsigned" ? "require" : "verify-full");

// poolerURL of engine/credentials.go: user and password escaped as Go's
// url.UserPassword does for the characters they can hold.
export function poolerURL(user: string, password: string, db: string): string {
  return `postgresql://${encodeURIComponent(user)}:${encodeURIComponent(password)}@${SERVER.host}:${SERVER.poolerPort}/${db}?sslmode=${sslMode()}`;
}

// engine.BuildCacheCredentials: rediss://<name>:<password>@<host>:<cachePort>,
// keys prefixed <name>:. REDIS_CA only on a self-signed server (IP mode).
export function cacheConnection(project: string, password: string, shown: boolean): CacheConnection {
  const c: CacheConnection = {
    url: `rediss://${encodeURIComponent(project)}:${encodeURIComponent(password)}@${SERVER.host}:${SERVER.cachePort}`,
    keyPrefix: `${project}:`,
    passwordShown: shown,
  };
  if (state.domain.mode === "selfsigned") c.ca = SELF_SIGNED_PEM;
  return c;
}

function credentials(project: string, password: string, shown: boolean): Connection {
  return {
    databaseUrl: poolerURL(project, password, project),
    directUrl: poolerURL(project, password, project + MIGRATE_SUFFIX),
    passwordShown: shown,
    mode: state.pool.values.mode === "session" ? "session" : "transaction",
  };
}

// --- Routes --------------------------------------------------------------------

route("GET", "/api/v1/projects", () => {
  const now = Date.now();
  return ok({ projects: projectsByName().map((p) => projectBody(p, now)) });
});

// A database created in the demo: empty (the size of a new Postgres
// database), no table, nothing connected yet.
function newProject(name: string, now: number): DemoProject {
  return {
    name, createdAt: now, sizeBytes: EMPTY_DB_BYTES, growthPerDay: 0, measured: [], peakConnections: 0, tables: 0, share: 0,
    health: { level: "ok", cause: "" }, accounts: [], relations: [], warnings: [], cache: false,
  };
}

route("POST", "/api/v1/projects", (req) => {
  const d = decodeStrict(req.body, { name: "string", cache: "bool" });
  if (!d) return invalidRequest();
  const name = (d.name as string | undefined) ?? "";
  const bad = validateProjectName(name);
  if (bad) return fail(400, "invalid_name", bad);
  const withCache = d.cache === true;
  // engine.Create checks the cache name before anything else: basalith<x>
  // is a valid database name, but Valkey keeps it (default is refused above).
  const reserved = withCache ? validateCacheName(name) : "";
  if (reserved) return fail(422, "cache_name_reserved", reserved);
  if (findProject(name)) return fail(409, "project_exists", msgProjectExists(name));
  const now = Date.now();
  const p = newProject(name, now);
  p.cache = withCache;
  state.projects.push(p);
  emitProjectCreated(name);
  const connection = credentials(name, generatePassword(), true);
  if (withCache) connection.cache = cacheConnection(name, generatePassword(), true);
  const body: CreatedProject = { project: projectBody(p, now), connection };
  return { status: 201, body };
});

route("GET", "/api/v1/projects/{name}", (req) => {
  const p = pathProject(req);
  if (isResponse(p)) return p;
  const project: Project = projectBody(p);
  return ok({ project });
});

route("GET", "/api/v1/projects/{name}/connection", (req) => {
  const p = pathProject(req);
  if (isResponse(p)) return p;
  const c = credentials(p.name, PASSWORD_PLACEHOLDER, false);
  if (p.cache) c.cache = cacheConnection(p.name, PASSWORD_PLACEHOLDER, false);
  return ok(c);
});

route("POST", "/api/v1/projects/{name}/reset-password", (req) => {
  const p = pathProject(req);
  if (isResponse(p)) return p;
  return ok(credentials(p.name, generatePassword(), true));
});

route("DELETE", "/api/v1/projects/{name}", (req) => {
  const name = req.params.name;
  const bad = validateProjectName(name);
  if (bad) return fail(400, "invalid_name", bad);
  const d = decodeStrict(req.body, { confirm: "string", keepBackups: "bool" });
  if (!d) return invalidRequest();
  if ((d.confirm ?? "") !== name) return fail(400, "confirm_mismatch", msgConfirmMismatch);
  const i = state.projects.findIndex((p) => p.name === name);
  if (i < 0) return projectNotFound(name);
  state.projects.splice(i, 1);
  emitProjectDeleted(name);
  return noContent();
});

// --- Cache of a database (internal/api/projects_cache.go) ----------------------

// engine.ValidateCacheName: Valkey keeps "default" and the names starting with basalith.
function validateCacheName(name: string): string {
  return name === "default" || name.startsWith("basalith")
    ? `${name} cannot have a cache: the name default and the names starting with basalith are reserved for Valkey.`
    : "";
}

// {name} for the cache routes: valid, then found, then not reserved (422).
function cacheProject(req: DemoRequest): DemoProject | DemoResponse {
  const p = pathProject(req);
  if (isResponse(p)) return p;
  const reserved = validateCacheName(p.name);
  return reserved ? fail(422, "cache_name_reserved", reserved) : p;
}

route("POST", "/api/v1/projects/{name}/cache", (req) => {
  const p = cacheProject(req);
  if (isResponse(p)) return p;
  if (p.cache) return fail(409, "cache_exists", `Database ${p.name} already has a cache.`);
  p.cache = true;
  return ok(cacheConnection(p.name, generatePassword(), true));
});

route("POST", "/api/v1/projects/{name}/cache/reset-password", (req) => {
  const p = cacheProject(req);
  if (isResponse(p)) return p;
  if (!p.cache) return fail(404, "cache_not_found", `Database ${p.name} has no cache.`);
  return ok(cacheConnection(p.name, generatePassword(), true));
});

// Idempotent like engine.RemoveCache: a database without a cache answers 204.
// As in the Go, the retyped name is checked before the database is looked up.
route("DELETE", "/api/v1/projects/{name}/cache", (req) => {
  const name = req.params.name;
  const bad = validateProjectName(name);
  if (bad) return fail(400, "invalid_name", bad);
  const reserved = validateCacheName(name);
  if (reserved) return fail(422, "cache_name_reserved", reserved);
  const d = decodeStrict(req.body, { confirm: "string" });
  if (!d) return invalidRequest();
  if ((d.confirm ?? "") !== name) return fail(400, "confirm_mismatch", msgConfirmMismatch);
  const p = findProject(name);
  if (!p) return projectNotFound(name);
  p.cache = false;
  return noContent();
});

// --- Pool of a database (engine.Pool) ------------------------------------------

export function poolReport(p: DemoProject, now = Date.now()): PoolReport {
  const v = state.pool.values;
  const minute = Math.floor(now / 60_000);
  const accountsOpen = p.accounts.reduce((n, a) => n + a.openConnections, 0);
  // Server connections of the (database, database) pool: what the
  // application holds, within the pool size.
  const servers = Math.min(v.size, Math.max(0, connectionsAt(p, now) - accountsOpen));
  const active = Math.min(servers, Math.round(servers * (0.35 + 0.4 * noise(`pool-active:${p.name}`, minute))));
  // Clients: each application process keeps a few client connections.
  const clientsOf = (q: DemoProject) => {
    const s = Math.min(v.size, Math.max(0, connectionsAt(q, now) - q.accounts.reduce((n, a) => n + a.openConnections, 0)));
    return s === 0 ? 0 : s * 3 + Math.floor(noise(`pool-clients:${q.name}`, minute) * 4);
  };
  const b = budgetOf(v);
  return {
    port: SERVER.poolerPort,
    tls: state.domain.mode !== "none",
    config: {
      read: true, mode: v.mode, poolSize: v.size, reservePoolSize: v.reserve,
      reserveTimeoutSeconds: RESERVE_TIMEOUT_SECONDS, maxClientConn: v.clients,
      serverIdleTimeoutSeconds: SERVER_IDLE_TIMEOUT_SECONDS,
    },
    pooler: {
      reachable: true, clients: clientsOf(p), waiting: 0, active, idle: servers - active, maxWaitSeconds: 0,
      clientsAll: state.projects.reduce((n, q) => n + clientsOf(q), 0),
    },
    postgres: { open: serverConnectionsAt(now), max: v.maxConnections, superuserReserved: SERVER.superuserReserved, reserved: 0 },
    budget: {
      available: b.available,
      bases: projectsByName().map((q) => ({ name: q.name, size: b.perBase })),
      migrations: b.migrations, accounts: b.accounts, explorer: b.explorer, total: b.total, margin: b.margin,
    },
    accounts: [
      { role: p.name, kind: "application", open: servers, openFrom: "pooler", limit: v.size + v.reserve, reached: false },
      { role: p.name + MIGRATE_SUFFIX, kind: "migrations", open: 0, openFrom: "pooler", limit: MIGRATE_POOL_SIZE + v.reserve, reached: false },
      ...[...p.accounts]
        .sort((x, y) => (x.name < y.name ? -1 : x.name > y.name ? 1 : 0))
        .map((a) => ({
          role: `${p.name}.${a.name}`, kind: "account" as const, open: a.openConnections, openFrom: "postgres" as const,
          limit: a.connLimit, reached: a.openConnections >= a.connLimit,
        })),
    ],
    migratePoolSize: MIGRATE_POOL_SIZE,
  };
}

route("GET", "/api/v1/projects/{name}/pool", (req) => {
  const p = pathProject(req);
  if (isResponse(p)) return p;
  return ok(poolReport(p));
});
