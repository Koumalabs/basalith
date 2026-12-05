// Health of a database (internal/api/health.go getBaseHealth, getBaseNow,
// and the judgement of internal/status/basejudge.go JudgeBase): verdict and
// causes, curves, queries, errors, and the queries running right now. Every
// value derives from the same model as the server status (data/metrics.ts),
// so the Health page, the project list and the server page agree.
import type { BaseCause, BaseHealth, BaseNow, NowSession, PeriodQuery, StatusLevel } from "../api-types";
import { DAY, HOUR, MINUTE, bucketStarts, noise, round2, sliceMean } from "./data/clock";
import {
  cpuAt,
  diskAt,
  errorEvents,
  memAt,
  projectPoint,
  queryCatalog,
  queryTime,
  queriesOf,
  unused,
} from "./data/metrics";
import { isResponse, pathProject } from "./projects";
import { ok, route } from "./router";
import {
  SERVER,
  backupsOf,
  connectionsAt,
  fmtMs,
  iso,
  meanMsAt,
  slowOf,
  staleFor,
  state,
  usualMeanMs,
  type DemoProject,
} from "./state";
import { errorSummaries, parseRange, periodQueries, recentErrors } from "./status";

// healthRanges: finer than the server's (1 min over 1 h, 5 min over 24 h,
// 1 h over 7 d).
const healthRanges = {
  "1h": { span: HOUR, bucket: MINUTE },
  "24h": { span: DAY, bucket: 5 * MINUTE },
  "7d": { span: 7 * DAY, bucket: HOUR },
};

// Thresholds of status/basejudge.go.
const SPEED_WINDOW = 15 * MINUTE;
const MIN_HISTORY = DAY;
const MAIN_SHARE = 0.5;
const ALERT_RATIO = 0.8;
const BACKUP_MAX_AGE = 26 * HOUR;

const rank = (l: StatusLevel) => ({ ok: 0, warning: 1, alert: 2 })[l];
const causeOrder: Record<string, number> = { slow: 0, locks: 1, connections: 2, errors: 3, server: 4, backup: 5, "backup-unreadable": 6 };
const reasonOrder = ["slow", "connections", "backup", "backup-unreadable", "errors", "locks", "server"];
const pct = (v: number) => String(Math.round(v));

// The last sample of the collector (one a minute, at second 4); null for a
// database created after it.
function sampledAt(p: DemoProject, now: number): number | null {
  const t = Math.floor((now - 4_000) / MINUTE) * MINUTE + 4_000;
  return t >= p.createdAt ? t : null;
}

// The heaviest query of a project since t, and its share of the time.
function topQuery(p: DemoProject, from: number, now: number) {
  const rows = queriesOf(p.name).map((q) => ({ q, ms: queryTime(q, from, now).totalMs }));
  const total = rows.reduce((n, r) => n + r.ms, 0);
  if (total <= 0) return null;
  const top = rows.reduce((a, b) => (b.ms > a.ms ? b : a));
  return { query: top.q.query, queryId: top.q.queryId, share: top.ms / total };
}

// Postgres errors of the database in the past hour, and their most frequent
// message.
function lastHourErrors(p: DemoProject, now: number) {
  const counts = new Map<string, number>();
  let n = 0;
  for (const e of errorEvents(now - HOUR, now)) {
    if (e.kind.database !== p.name || e.kind.source !== "postgres") continue;
    n++;
    counts.set(e.kind.message, (counts.get(e.kind.message) ?? 0) + 1);
  }
  let top = "";
  let best = 0;
  for (const [m, c] of counts) {
    if (c > best) [top, best] = [m, c];
  }
  return { n, top };
}

// Mean time of the queries of a project over [from, to]: the expected
// value of its statements (meanMsAt), minute by minute with a light noise, so
// that the rare slow statements count even over a one-minute slice (counted
// calls would round them to zero). null without traffic.
function meanOver(p: DemoProject, from: number, to: number): number | null {
  if (unused(p) || to <= from) return null;
  const m = meanMsAt(p, from);
  if (m === null) return null;
  return sliceMean(from, to - from, (t) => (meanMsAt(p, t) ?? m) * (0.9 + 0.2 * noise(`mean:${p.name}`, Math.floor(t / MINUTE))));
}

// status.JudgeBase for a demo project.
export function judge(p: DemoProject, now: number) {
  const max = state.pool.values.maxConnections;
  const conns = connectionsAt(p, now);
  const windowMean = meanOver(p, now - SPEED_WINDOW, now);
  const historyShort = now - p.createdAt < MIN_HISTORY;
  const causes: BaseCause[] = [];
  let level: StatusLevel = "ok";
  const add = (c: Omit<BaseCause, "main">) => {
    causes.push({ ...c, main: false });
    if (rank(c.level) > rank(level)) level = c.level;
  };

  // Speed.
  const slow = historyShort ? null : slowOf(p, now);
  const top = slow ? topQuery(p, Date.parse(slow.since), now) : null;
  const base = usualMeanMs(p);
  if (historyShort || base === null) {
    add({ code: "slow", level: "ok", title: "Slow queries", evidence: "History too short to judge the speed." });
  } else if (slow) {
    let evidence = `Average time ${fmtMs(slow.meanMs)} instead of ${fmtMs(slow.baselineMs)}.`;
    const extra: Partial<BaseCause> = {};
    if (top) {
      evidence += ` A single query takes ${pct(top.share * 100)}% of the time.`;
      Object.assign(extra, { query: top.query, queryId: top.queryId, share: top.share });
    }
    add({ code: "slow", level: p.health.level === "alert" ? "alert" : "warning", title: "Slow queries", evidence, ...extra });
  } else if (windowMean === null) {
    add({ code: "slow", level: "ok", title: "Slow queries", evidence: `No query in 15 min, usually ${fmtMs(base)}.` });
  } else {
    add({ code: "slow", level: "ok", title: "Slow queries", evidence: `Average time ${fmtMs(windowMean)} over 15 min, usually ${fmtMs(base)}.` });
  }

  add({ code: "locks", level: "ok", title: "Locks", evidence: "No query is waiting for a lock." });

  add({
    code: "connections", level: conns >= ALERT_RATIO * max ? "alert" : "ok", title: "Connections",
    evidence: `${conns} out of ${max}, no client waiting at the pooler.`,
  });

  const errs = lastHourErrors(p, now);
  add({
    code: "errors", level: errs.n >= 1 ? "warning" : "ok", title: "Errors",
    evidence: errs.n === 0 ? "None in the past hour." : errs.top ? `${errs.n} in the past hour, mostly "${errs.top}".` : `${errs.n} in the past hour.`,
  });

  add({
    code: "server", level: "ok", title: "Server",
    evidence: `CPU ${pct(cpuAt(now))}%, memory ${pct(memAt(now))}%, disk ${pct(diskAt(now))}%.`,
  });

  if (state.modules.backups) {
    const last = backupsOf(p, now)[0];
    if (last && now - Date.parse(last.at) > BACKUP_MAX_AGE) {
      add({ code: "backup", level: "warning", title: "Backups", evidence: "No backup for more than 26 h." });
    }
  }

  causes.sort((a, b) => rank(b.level) - rank(a.level) || causeOrder[a.code] - causeOrder[b.code]);
  const dominant = slow !== null && top !== null && top.share > MAIN_SHARE;
  if (dominant && causes[0].code !== "slow") {
    const i = causes.findIndex((c) => c.code === "slow");
    causes.unshift(...causes.splice(i, 1));
  }
  causes[0].main = causes[0].level !== "ok";

  let likely = "";
  let reason = "";
  if (level !== "ok") {
    likely = dominant && causes[0].code === "slow" ? `a query that takes ${pct(top!.share * 100)}% of the database's time.` : causes[0].evidence;
    for (const code of reasonOrder) {
      const c = causes.find((x) => x.code === code);
      if (!c || c.level !== level) continue;
      if (code === "slow" && slow) {
        reason = `Slow for ${staleFor(now - Date.parse(slow.since))}: ${fmtMs(slow.meanMs)} instead of ${fmtMs(slow.baselineMs)}.`;
      } else if (code === "connections") reason = `${conns} connections out of ${max}: the database is close to the limit.`;
      else if (code === "errors") reason = errs.n === 1 ? "1 Postgres error in the past hour." : `${errs.n} Postgres errors in the past hour.`;
      else reason = c.evidence;
      break;
    }
  }
  // The mean shown is the one the verdict judged.
  return { level, slow, historyShort, likely, reason, windowMean: slow ? slow.meanMs : windowMean, errors: errs.n, causes, conns, max };
}

// Extremes of a statement since the statistics were reset (liveExtremes):
// fixed per statement.
function extremes(q: PeriodQuery) {
  const c = queryCatalog.find((x) => x.queryId === q.queryId);
  const worst = c?.slowMs ?? c?.meanMs ?? q.meanMs;
  const best = c?.meanMs ?? q.meanMs;
  return {
    maxMs: round2(worst * (5 + noise(`max:${q.queryId}`, 0) * 7)),
    minMs: round2(best * (0.12 + noise(`min:${q.queryId}`, 0) * 0.2)),
  };
}

function withoutDatabase<T extends { database?: string }>(x: T): T {
  const y = { ...x };
  delete y.database;
  return y;
}

export function baseHealth(p: DemoProject, now: number, spec: { span: number; bucket: number }): BaseHealth {
  const j = judge(p, now);
  const from = now - spec.span;
  const sample = sampledAt(p, now);

  const series = bucketStarts(now, spec.span, spec.bucket).map((s) => {
    const b = Math.min(spec.bucket, Math.max(MINUTE, now - s));
    const pt = projectPoint(p, s, b);
    const existed = s + b > p.createdAt;
    const mean = existed ? meanOver(p, Math.max(s, p.createdAt), s + b) : null;
    return {
      start: iso(s),
      meanMs: mean === null ? null : round2(mean),
      queriesPerSec: pt.queriesPerSec,
      connections: pt.connections,
      partial: false,
    };
  });

  // A database's own page: no database field (queryBodies(..., false)).
  const items = periodQueries(from, now, p.name).map((q) => ({ ...withoutDatabase(q), ...extremes(q) }));
  const shares = items.reduce((n, q) => n + (q.share ?? 0), 0);

  const hourStart = Math.floor(now / HOUR) * HOUR;
  const first24 = hourStart - 23 * HOUR;
  const events = errorEvents(Math.min(from, first24), now);
  const last24 = events.filter((e) => e.at >= first24);
  const errors = errorSummaries(events, last24, from, now, p.name).map(withoutDatabase);
  const hourly = new Array<number>(24).fill(0);
  for (const e of last24) {
    if (e.kind.database !== p.name) continue;
    const i = 23 - Math.floor((hourStart - Math.floor(e.at / HOUR) * HOUR) / HOUR);
    if (i >= 0 && i < 24) hourly[i]++;
  }
  // Recent errors: the store keeps 7 days, the page shows the last 100.
  const recent = recentErrors(errorEvents(now - 7 * DAY, now), 100, "", p.name);

  return {
    verdict: {
      level: j.level, slow: j.slow, historyShort: j.historyShort, likely: j.likely,
      meanMs: j.windowMean, errors: j.errors, sampledAt: sample === null ? null : iso(sample), lastSampleAt: null,
    },
    causes: j.causes,
    connections: j.conns,
    maxConnections: j.max,
    bucketSeconds: spec.bucket / 1000,
    series,
    queries: {
      items,
      others: items.length > 0 && shares > 0 ? Math.max(0, 1 - shares) : null,
      partial: false,
      statsSince: iso(SERVER.bootedAt),
    },
    errors,
    errorsHourly: hourly,
    recent,
  };
}

route("GET", "/api/v1/status/bases/{name}", (req) => {
  // Go order: the name, the period, then the project.
  const name = pathProject(req);
  if (isResponse(name) && name.status === 400) return name;
  const spec = parseRange(req, "1h", healthRanges);
  if (isResponse(spec)) return spec;
  if (isResponse(name)) return name;
  return ok(baseHealth(name, Date.now(), spec));
});

// --- Right now ------------------------------------------------------------------

// Slots of the "Right now" card (it reads every 5 s).
const NOW_SLOT = 5_000;

// What pg_stat_activity shows of a project at time now: the analytics
// dashboards (Metabase) often have their slow aggregate running; the other
// projects answer in milliseconds, nothing runs for more than a second.
export function baseNow(p: DemoProject, now: number): BaseNow {
  const running: NowSession[] = [];
  const slot = Math.floor(now / NOW_SLOT);
  if (p.name === "analytics" && !unused(p) && p.accounts.some((a) => a.name === "metabase") && noise("now:analytics", slot) < 0.35) {
    const day = new Date(now - DAY).toISOString().slice(0, 10);
    const seconds = round2(1.1 + noise("now:analytics:s", slot) * 1.3);
    running.push({
      pid: 40_000 + Math.floor(noise("now:analytics:pid", slot) * 9_000),
      user: "analytics.metabase",
      application: "Metabase v0.52.4",
      state: "active",
      seconds,
      stateSeconds: seconds,
      query: `SELECT name, count(*) FROM events WHERE occurred_at >= '${day}' GROUP BY name ORDER BY count(*) DESC`,
    });
  }
  return { running, blocked: [], readAt: iso(now) };
}

route("GET", "/api/v1/status/bases/{name}/now", (req) => {
  const p = pathProject(req);
  if (isResponse(p)) return p;
  return ok(baseNow(p, Date.now()));
});
