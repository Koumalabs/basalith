// Server status of the demo (internal/api/status.go, health.go): verdict and
// curves, queries and errors of the period, per-project activity, recent
// errors and slow queries. The Health page of a database: health.ts.
import type {
  ErrorSummary,
  PeriodQuery,
  PeriodResponse,
  RecentError,
  SlowQuery,
  StatusBase,
  StatusResponse,
} from "../api-types";
import { DAY, HOUR, MINUTE, bucketStarts } from "./data/clock";
import {
  queryCatalog,
  errorEvents,
  logBytesAt,
  projectPoint,
  queryTime,
  serverSeries,
  type ErrorEvent,
} from "./data/metrics";
import { fail, ok, route, type DemoRequest, type DemoResponse } from "./router";
import {
  findProject,
  iso,
  meanMsAt,
  msgProjectNotFound,
  projectReason,
  projectsByName,
  slowOf,
  state,
  validateProjectName,
  connectionsAt,
} from "./state";

const msgBadRange = "Unknown period: choose 1h, 24h or 7d.";
const msgBadLimit = "Invalid limit: give a whole number in the allowed range.";
const msgBadOrder = "Unknown sort: choose mean or total.";
const msgBadSource = "Unknown source: choose postgres or pooler, or leave it out.";

type Spec = { span: number; bucket: number };
const statusRanges: Record<string, Spec> = {
  "1h": { span: HOUR, bucket: MINUTE },
  "24h": { span: DAY, bucket: 10 * MINUTE },
  "7d": { span: 7 * DAY, bucket: HOUR },
};
const projectRanges: Record<string, Spec> = {
  "1h": { span: HOUR, bucket: MINUTE },
  "24h": { span: DAY, bucket: HOUR },
  "7d": { span: 7 * DAY, bucket: HOUR },
};

// parseRange: ?range= (def when absent); unknown: 400.
export function parseRange(req: DemoRequest, def: string, ranges: Record<string, Spec>): Spec | DemoResponse {
  const v = req.query.get("range") || def;
  return Object.hasOwn(ranges, v) ? ranges[v] : fail(400, "bad_request", msgBadRange);
}

// parseLimit: ?limit= (def when absent); outside [1, max]: 400.
function parseLimit(req: DemoRequest, def: number, max: number): number | DemoResponse {
  const v = req.query.get("limit");
  if (v === null || v === "") return def;
  const n = /^[+-]?\d+$/.test(v) ? Number(v) : NaN;
  if (!Number.isInteger(n) || n < 1 || n > max) return fail(400, "bad_request", msgBadLimit);
  return n;
}

// parseDatabase: ?database= absent is "" (all); invalid name 400; unknown 404.
function parseDatabase(req: DemoRequest): string | DemoResponse {
  const name = req.query.get("database") ?? "";
  if (name === "") return "";
  const bad = validateProjectName(name);
  if (bad) return fail(400, "invalid_name", bad);
  if (!findProject(name)) return fail(404, "project_not_found", msgProjectNotFound(name));
  return name;
}

const isResponse = (x: unknown): x is DemoResponse => typeof x === "object" && x !== null && "status" in x;

// The databases judged, the most worrying first (rankedBases).
export function rankedBases(now: number): StatusBase[] {
  const rank = { ok: 0, warning: 1, alert: 2 } as const;
  const max = state.pool.values.maxConnections;
  return projectsByName()
    .map((p) => ({
      name: p.name,
      level: p.health.level,
      slow: slowOf(p, now),
      reason: projectReason(p, now),
      meanMs: meanMsAt(p, now),
      connections: connectionsAt(p, now),
      maxConnections: max,
    }))
    .sort((a, b) => rank[b.level] - rank[a.level] || (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
}

// The server status (GET /api/v1/status).
export function statusBody(now: number, spec: Spec): StatusResponse {
  return {
    // A sample every minute; the verdict is that of the last 15 minutes.
    // (collector: one sample a minute, at second 4).
    verdict: { level: "ok", reasons: [], sampledAt: iso(Math.floor((now - 4_000) / MINUTE) * MINUTE + 4_000) },
    bucketSeconds: spec.bucket / 1000,
    series: serverSeries(now, spec.span, spec.bucket),
    logBytes: logBytesAt(now),
    ingest: { lostBytes: 0, skippedLines: 0, lagSeconds: 0, statementsEvicted: 0 },
    bases: rankedBases(now),
  };
}

route("GET", "/api/v1/status", (req) => {
  const spec = parseRange(req, "1h", statusRanges);
  if (isResponse(spec)) return spec;
  return ok(statusBody(Date.now(), spec));
});

// --- Period: queries and errors of the whole server ---------------------------

// Queries of the period, the most time first (with the database).
export function periodQueries(from: number, to: number, database = ""): PeriodQuery[] {
  const rows = queryCatalog.filter((q) => (database === "" || q.database === database) && findProject(q.database)).map((q) => ({ q, t: queryTime(q, from, to) }));
  // Time of each database: its statements, plus a little for the ones out of
  // the top (transaction control, catalog reads).
  const dbTime: Record<string, number> = {};
  for (const r of rows) dbTime[r.q.database] = (dbTime[r.q.database] ?? 0) + r.t.totalMs * 1.04;
  return rows
    .filter((r) => r.t.calls > 0)
    .sort((a, b) => b.t.totalMs - a.t.totalMs)
    .map(({ q, t }) => ({
      queryId: q.queryId,
      database: q.database,
      query: q.query,
      calls: t.calls,
      meanMs: t.meanMs,
      totalMs: t.totalMs,
      rows: Math.round(t.calls * q.rowsPerCall),
      share: dbTime[q.database] > 0 ? t.totalMs / dbTime[q.database] : null,
      cacheHit: q.cacheHit,
      maxMs: null,
      minMs: null,
    }));
}

const groupKey = (e: ErrorEvent) => `${e.kind.database}|${e.kind.source}|${e.kind.sqlState}|${e.kind.message}`;

// Error groups of [from, now] (store.ErrorSummaries): count, first, last,
// and 24 hourly counts ending at the current hour ([23]).
export function errorSummaries(events: ErrorEvent[], last24: ErrorEvent[], from: number, now: number, database = ""): ErrorSummary[] {
  const hourStart = Math.floor(now / HOUR) * HOUR;
  const groups = new Map<string, ErrorSummary>();
  for (const e of events) {
    if (e.at < from || (database !== "" && e.kind.database !== database)) continue;
    const k = groupKey(e);
    const g = groups.get(k);
    if (g) {
      g.count++;
      g.last = iso(e.at);
    } else {
      groups.set(k, {
        database: e.kind.database, source: e.kind.source, sqlState: e.kind.sqlState, message: e.kind.message,
        count: 1, first: iso(e.at), last: iso(e.at), hourly: new Array(24).fill(0),
      });
    }
  }
  for (const e of last24) {
    const g = groups.get(groupKey(e));
    const i = 23 - Math.floor((hourStart - Math.floor(e.at / HOUR) * HOUR) / HOUR);
    if (g && i >= 0 && i < 24) g.hourly[i]++;
  }
  return [...groups.values()].sort((a, b) => b.count - a.count || Date.parse(b.last) - Date.parse(a.last)).slice(0, 50);
}

route("GET", "/api/v1/status/period", (req) => {
  const spec = parseRange(req, "1h", statusRanges);
  if (isResponse(spec)) return spec;
  const now = Date.now();
  const from = now - spec.span;
  const hourStart = Math.floor(now / HOUR) * HOUR;
  const events = errorEvents(Math.min(from, hourStart - 23 * HOUR), now);
  const body: PeriodResponse = {
    queries: { items: periodQueries(from, now) },
    errors: errorSummaries(events, events.filter((e) => e.at >= hourStart - 23 * HOUR), from, now),
  };
  return ok(body);
});

// --- Activity of the projects -----------------------------------------------------

route("GET", "/api/v1/status/projects", (req) => {
  const spec = parseRange(req, "24h", projectRanges);
  if (isResponse(spec)) return spec;
  const project = req.query.get("project") ?? "";
  if (project !== "") {
    const bad = validateProjectName(project);
    if (bad) return fail(400, "invalid_name", bad);
  }
  const now = Date.now();
  const starts = bucketStarts(now, spec.span, spec.bucket);
  const projects: Record<string, (number | null)[]> = {};
  const series: Record<string, { queriesPerSec: (number | null)[]; connections: (number | null)[]; sizeBytes: (number | null)[] }> = {};
  for (const p of projectsByName()) {
    if (project !== "" && p.name !== project) continue;
    const pts = starts.map((s) => projectPoint(p, s, Math.min(spec.bucket, Math.max(MINUTE, now - s))));
    projects[p.name] = pts.map((x) => x.queriesPerSec);
    series[p.name] = {
      queriesPerSec: pts.map((x) => x.queriesPerSec),
      connections: pts.map((x) => x.connections),
      sizeBytes: pts.map((x) => x.sizeBytes),
    };
  }
  const body: Record<string, unknown> = { bucketSeconds: spec.bucket / 1000, projects };
  if (project !== "") body.series = series;
  return ok(body);
});

// --- Recent errors and slow queries --------------------------------------------------

export function recentErrors(events: ErrorEvent[], limit: number, source = "", database = ""): RecentError[] {
  const out: RecentError[] = [];
  for (let i = events.length - 1; i >= 0 && out.length < limit; i--) {
    const e = events[i];
    if ((source !== "" && e.kind.source !== source) || (database !== "" && e.kind.database !== database)) continue;
    out.push({
      at: iso(e.at), source: e.kind.source, severity: e.kind.severity, sqlState: e.kind.sqlState,
      database: e.kind.database, user: e.kind.user, message: e.kind.message,
    });
  }
  return out;
}

route("GET", "/api/v1/status/errors", (req) => {
  const source = req.query.get("source") ?? "";
  if (source !== "" && source !== "postgres" && source !== "pooler") return fail(400, "bad_request", msgBadSource);
  const limit = parseLimit(req, 100, 500);
  if (isResponse(limit)) return limit;
  const database = parseDatabase(req);
  if (isResponse(database)) return database;
  const now = Date.now();
  // Recent errors: the store keeps 7 days; groups: the last 24 hours.
  const events = errorEvents(now - 7 * DAY, now);
  const groups = new Map<string, { source: string; sqlState: string; message: string; count: number; last: string }>();
  for (const e of events) {
    if (e.at < now - DAY) continue;
    if ((source !== "" && e.kind.source !== source) || (database !== "" && e.kind.database !== database)) continue;
    const k = `${e.kind.source}|${e.kind.sqlState}|${e.kind.message}`;
    const g = groups.get(k);
    if (g) {
      g.count++;
      g.last = iso(e.at);
    } else groups.set(k, { source: e.kind.source, sqlState: e.kind.sqlState, message: e.kind.message, count: 1, last: iso(e.at) });
  }
  return ok({
    recent: recentErrors(events, limit, source, database),
    groups: [...groups.values()].sort((a, b) => b.count - a.count),
  });
});

route("GET", "/api/v1/status/slow-queries", (req) => {
  const order = req.query.get("order") || "mean";
  if (order !== "mean" && order !== "total") return fail(400, "bad_request", msgBadOrder);
  const limit = parseLimit(req, 20, 100);
  if (isResponse(limit)) return limit;
  const database = parseDatabase(req);
  if (isResponse(database)) return database;
  const now = Date.now();
  // pg_stat_statements: cumulated since the last reset (the server start).
  const queries: SlowQuery[] = queryCatalog.filter((q) => (database === "" || q.database === database) && findProject(q.database))
    .map((q) => {
      const t = queryTime(q, now - 7 * DAY, now);
      return { database: q.database, query: q.query, calls: t.calls, meanMs: t.meanMs, totalMs: t.totalMs, rows: Math.round(t.calls * q.rowsPerCall) };
    })
    .sort((a, b) => (order === "mean" ? b.meanMs - a.meanMs : b.totalMs - a.totalMs))
    .slice(0, limit);
  return ok({ queries });
});
