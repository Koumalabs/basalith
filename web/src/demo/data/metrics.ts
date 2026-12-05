// What the demo server measures: queries (pg_stat_statements), Postgres and
// pooler errors, the machine, minute by minute. Everything derives from the
// time of the minute and fixed seeds (see clock.ts), so that the server
// status, the home page and the Health pages of the projects tell the same
// story.
import type { StatusBucket } from "../../api-types";
import { queryCatalog, queriesOf, type DemoQuery } from "./queries";
import { DAY, HOUR, MINUTE, bucketStarts, daily, noise, round1, round2, sliceMean } from "./clock";
import {
  SERVER,
  connectionsAt,
  findProject,
  loadedAt,
  serverConnectionsAt,
  sizeAt,
  slowSince,
  state,
  type DemoProject,
} from "../state";

// --- Queries ------------------------------------------------------------------

export { queryCatalog, queriesOf, type DemoQuery };

// Activity factor of minute t: 1 on average over a day.
function load(key: string, t: number): number {
  const m = Math.floor(t / MINUTE);
  return (0.3 + 1.4 * daily(t)) * (0.9 + 0.2 * noise(key, m));
}

// Queries per second of a project at minute t (0 before it existed).
export function projectQpsAt(p: DemoProject, t: number): number {
  // Before it existed, or a database created in the demo: no traffic.
  if (t < p.createdAt || unused(p)) return 0;
  const perHour = queriesOf(p.name).reduce((n, q) => n + q.perHour, 0);
  return (perHour / 3600) * load(`qps:${p.name}`, t);
}

export function serverQpsAt(t: number): number {
  return state.projects.reduce((n, p) => n + projectQpsAt(p, t), 0);
}

// Mean time of a query at minute t: its slow time after the slowdown of its
// project started.
export function queryMeanAt(q: DemoQuery, t: number): number {
  const p = findProject(q.database);
  const since = p ? slowSince(p) : null;
  if (q.slowMs !== undefined && since !== null && t >= since) return q.slowMs;
  return q.meanMs;
}

// A database that nothing uses yet: created in the demo (even under the name
// of a deleted seed project).
export const unused = (p: DemoProject) => p.peakConnections === 0;

// Calls of a query over [from, to].
export function queryCalls(q: DemoQuery, from: number, to: number): number {
  const p = findProject(q.database);
  if (p && unused(p)) return 0;
  const start = Math.max(from, p?.createdAt ?? from);
  if (to <= start) return 0;
  const f = sliceMean(start, to - start, (t) => load(`qps:${q.database}`, t));
  return Math.round((q.perHour * (to - start) * f) / HOUR);
}

// Time spent by a query over [from, to], in ms, and its mean.
export function queryTime(q: DemoQuery, from: number, to: number): { calls: number; totalMs: number; meanMs: number } {
  const p = findProject(q.database);
  const since = p ? slowSince(p) : null;
  if (q.slowMs === undefined || since === null || since <= from) {
    const calls = queryCalls(q, from, to);
    const mean = queryMeanAt(q, to);
    return { calls, totalMs: calls * mean, meanMs: mean };
  }
  if (since >= to) {
    const calls = queryCalls(q, from, to);
    return { calls, totalMs: calls * q.meanMs, meanMs: q.meanMs };
  }
  const before = queryCalls(q, from, since);
  const after = queryCalls(q, since, to);
  const totalMs = before * q.meanMs + after * q.slowMs;
  const calls = before + after;
  return { calls, totalMs, meanMs: calls > 0 ? totalMs / calls : q.meanMs };
}

// Mean time of all the queries of a project over [from, to] (null: no call).
export function projectMeanMs(p: DemoProject, from: number, to: number): number | null {
  let calls = 0;
  let total = 0;
  for (const q of queriesOf(p.name)) {
    const x = queryTime(q, from, to);
    calls += x.calls;
    total += x.totalMs;
  }
  return calls > 0 ? total / calls : null;
}

// --- Errors -----------------------------------------------------------------

// A kind of error. Its occurrences are the minutes of its windows where the
// seeded noise falls under perHour / 60.
export type ErrorKind = {
  key: string;
  source: "postgres" | "pooler";
  severity: string;
  sqlState: string;
  database: string;
  user: string;
  message: string;
  perHour: number;
  // Windows [from, to) of the kind; `to` absent: until now.
  windows: { from: number; to?: number }[];
};

function errorKinds(): ErrorKind[] {
  const analyticsSlow = findProject("analytics");
  const since = analyticsSlow ? slowSince(analyticsSlow) : null;
  const kinds: ErrorKind[] = [
    {
      key: "shop-dup", source: "postgres", severity: "ERROR", sqlState: "23505", database: "shop", user: "shop",
      message: "duplicate key value violates unique constraint \"customers_email_key\"", perHour: 24,
      windows: [{ from: loadedAt - 27 * HOUR, to: loadedAt - 26 * HOUR - 25 * MINUTE }, { from: loadedAt - 4 * DAY - 3 * HOUR, to: loadedAt - 4 * DAY - 2 * HOUR }],
    },
    {
      key: "shop-deadlock", source: "postgres", severity: "ERROR", sqlState: "40P01", database: "shop", user: "shop.worker",
      message: "deadlock detected", perHour: 40,
      windows: [{ from: loadedAt - 5 * DAY - 7 * HOUR, to: loadedAt - 5 * DAY - 7 * HOUR + 3 * MINUTE }],
    },
    {
      key: "blog-col", source: "postgres", severity: "ERROR", sqlState: "42703", database: "blog", user: "blog",
      message: "column \"published\" does not exist", perHour: 45,
      windows: [{ from: loadedAt - 3 * DAY - 2 * HOUR, to: loadedAt - 3 * DAY - HOUR - 38 * MINUTE }],
    },
    {
      key: "blog-auth", source: "pooler", severity: "WARNING", sqlState: "", database: "blog", user: "blog",
      message: "pooler error: password authentication failed", perHour: 50,
      windows: [{ from: loadedAt - 9 * HOUR, to: loadedAt - 8 * HOUR - 46 * MINUTE }],
    },
    {
      key: "analytics-timeout", source: "postgres", severity: "ERROR", sqlState: "57014", database: "analytics", user: "analytics.metabase",
      message: "canceling statement due to statement timeout", perHour: 0.35,
      windows: [{ from: loadedAt - 8 * DAY, to: since ?? undefined }],
    },
  ];
  if (since !== null) {
    kinds.push({ ...kinds[4], key: "analytics-timeout-slow", perHour: 5, windows: [{ from: since }] });
  }
  return kinds.filter((k) => {
    const p = findProject(k.database);
    return p !== undefined && !unused(p);
  });
}

export type ErrorEvent = { at: number; kind: ErrorKind };

// The errors that occurred in [from, to), the oldest first.
export function errorEvents(from: number, to: number): ErrorEvent[] {
  const out: ErrorEvent[] = [];
  for (const k of errorKinds()) {
    const p = k.perHour / 60;
    for (const w of k.windows) {
      const a = Math.max(from, w.from);
      const b = Math.min(to, w.to ?? to);
      for (let m = Math.floor(a / MINUTE); m * MINUTE < b; m++) {
        if (noise(k.key, m) >= p) continue;
        const at = m * MINUTE + Math.floor(noise(`${k.key}:s`, m) * 59_000) + 113;
        if (at >= a && at < b) out.push({ at, kind: k });
      }
    }
  }
  return out.sort((x, y) => x.at - y.at);
}

// --- Machine and server series ----------------------------------------------

// The machine at minute t.
export function cpuAt(t: number): number {
  const m = Math.floor(t / MINUTE);
  const d = new Date(t);
  // The nightly backup (03:00 UTC) shows on the CPU.
  const backup = d.getUTCHours() === 3 && d.getUTCMinutes() < 14 ? 21 : 0;
  return 4 + 22 * daily(t) + noise("cpu", m) * 6 + backup;
}
export function memAt(t: number): number {
  return 43 + 7 * daily(t) + noise("mem", Math.floor(t / MINUTE)) * 1.4;
}
export function diskAt(t: number): number {
  return 37.8 + ((t - loadedAt) / DAY) * 0.06 + noise("disk", Math.floor(t / HOUR)) * 0.04;
}

// One slice of the server status (store.Series). errors: the events of the
// slice, already counted by the caller.
export function serverBucket(start: number, bucket: number, events: ErrorEvent[]): StatusBucket {
  let pg = 0;
  let pooler = 0;
  for (const e of events) {
    if (e.at < start || e.at >= start + bucket) continue;
    if (e.kind.source === "postgres") pg++;
    else pooler++;
  }
  const qps = sliceMean(start, bucket, serverQpsAt);
  let conns = 0;
  const steps = Math.max(1, Math.min(60, Math.round(bucket / MINUTE)));
  for (let i = 0; i < steps; i++) conns = Math.max(conns, serverConnectionsAt(start + (i * bucket) / steps));
  const calls = qps * (bucket / 1000);
  return {
    start: new Date(start).toISOString(),
    cpuPercent: round1(sliceMean(start, bucket, cpuAt)),
    memPercent: round1(sliceMean(start, bucket, memAt)),
    diskPercent: round1(diskAt(start)),
    connections: conns,
    maxConnections: state.pool.values.maxConnections,
    queriesPerSec: round2(qps),
    transactionsPerSec: round2(qps * 0.43),
    pgErrors: pg,
    poolerErrors: pooler,
    errorRate: pg + calls > 0 ? pg / (pg + calls) : null,
    poolerWaiting: 0,
  };
}

export function serverSeries(now: number, span: number, bucket: number): StatusBucket[] {
  const starts = bucketStarts(now, span, bucket);
  const events = errorEvents(starts[0], now);
  // The current slice only holds the samples taken so far.
  return starts.map((s) => serverBucket(s, Math.min(bucket, Math.max(MINUTE, now - s)), events));
}

// Point of a project over a slice (store.ProjectPoint): null before it existed.
export function projectPoint(p: DemoProject, start: number, bucket: number) {
  if (start + bucket <= p.createdAt) return { queriesPerSec: null, connections: null, sizeBytes: null };
  return {
    queriesPerSec: round2(sliceMean(start, bucket, (t) => projectQpsAt(p, t))),
    connections: round1(sliceMean(start, bucket, (t) => connectionsAt(p, t))),
    sizeBytes: sizeAt(p, start + bucket),
  };
}

// Size of the Postgres logs folder (what the status page calls the log size).
export function logBytesAt(t: number): number {
  return Math.round(14.2 * 1024 * 1024 + ((t - SERVER.bootedAt) % DAY) / DAY * 6 * 1024 * 1024);
}
