import { useState, type ReactNode } from "react";
import { Link } from "react-router";
import { Activity, ChevronRight, Gauge, OctagonAlert, TriangleAlert } from "lucide-react";
import { api, ApiError } from "../../api";
import type { PeriodResponse, StatusBase, StatusBucket, StatusRange, StatusResponse } from "../../api-types";
import Sparkline from "../../charts/Sparkline";
import { formatMs, formatPercent, formatSize } from "../../format";
import { useVisiblePoll } from "../../useVisiblePoll";
import { usePublishServerStatus } from "../../layout/serverStatus";
import ErrorList from "../health/ErrorList";
import QueryList from "../health/QueryList";
import StateFact from "../health/StateFact";
import ServerChecks from "../server/ServerChecks";
import ServerFrame from "../server/ServerFrame";
import { Card, Label, PageError, Pill, buttonClass } from "../../ui";
import { RangeSwitch } from "../base/ActivityCharts";
import SectionCard from "../health/SectionCard";
import { LEVELS, TONES } from "./levels";
import { formatInt } from "../../format";

// One read per route and per minute, tab visible.
const POLL_MS = 60_000;

// Measure reliability: collapsed when nothing is missing; the summary lights up on hover.
const FI_SUMMARY =
  "flex cursor-pointer list-none items-center gap-2.5 rounded-md px-4 py-3 text-[14px] transition-colors duration-100 [&::-webkit-details-marker]:hidden " +
  "hover:bg-surface-2 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand";

function msg(e: unknown): string {
  return e instanceof ApiError ? e.message : "Unexpected error.";
}

// Reading lag: seconds, minutes, then hours.
function lag(seconds: number): string {
  if (seconds < 60) return `${seconds} s`;
  if (seconds < 7200) return `${Math.floor(seconds / 60)} min`;
  return `${Math.floor(seconds / 3600)} h`;
}

// What the reading of the logs did not pick up; empty if nothing is lost.
function journalText(i: StatusResponse["ingest"]): string {
  const parts: string[] = [];
  if (i.lostBytes > 0) parts.push(`${formatSize(i.lostBytes)} of log lost unread`);
  if (i.skippedLines > 0) parts.push(`${i.skippedLines} ${i.skippedLines === 1 ? "line skipped" : "lines skipped"}`);
  if (i.lagSeconds > 0) parts.push(`reading lag ${lag(i.lagSeconds)}`);
  return parts.join(", ");
}

// Last known value of a column of the series.
function last<T>(series: StatusBucket[], f: (b: StatusBucket) => T | null): T | null {
  for (let i = series.length - 1; i >= 0; i--) {
    const v = f(series[i]);
    if (v !== null) return v;
  }
  return null;
}

function Tile({ label, value, of, values }: { label: string; value: string; of?: string; values: (number | null)[] }) {
  return (
    <Card data-tile="" className="min-w-0 px-4 py-3.5">
      <Label><span data-tile-label="">{label}</span></Label>
      <p data-tile-value="" className="mt-1.5 mb-0 text-[22px] font-semibold tracking-[-.02em] tabular-nums">
        {value}
        {of && <small className="text-[14px] font-normal tracking-normal text-t3">{` / ${of}`}</small>}
      </p>
      <Sparkline values={values} ariaLabel={`${label} over the period`} />
    </Card>
  );
}

// Database, reason, two measures, chevron; under 720 px, the measures go below, on the left.
const ROW =
  "grid grid-cols-[minmax(0,1fr)_110px_130px_16px] items-center gap-4 px-4 py-3.5 text-inherit no-underline transition-colors duration-100 " +
  "hover:bg-surface-2 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand " +
  "max-[720px]:grid-cols-2";
const METRIC = "block text-right tabular-nums max-[720px]:text-left";

function BaseRow({ b }: { b: StatusBase }) {
  return (
    <li className="border-t border-line first:border-t-0">
      <Link className={ROW} to={`/projects/${encodeURIComponent(b.name)}/health`}>
        <span className="block min-w-0 max-[720px]:col-span-full">
          <span className="flex flex-wrap items-center gap-2.5">
            <code className="font-mono text-[13px] font-semibold [overflow-wrap:anywhere]">{b.name}</code>
            <Pill tone={TONES[b.level]}>{b.slow ? "Slow" : LEVELS[b.level]}</Pill>
          </span>
          <span className="mt-1 block text-[13px] text-t2">{b.reason || "Nothing to report."}</span>
        </span>
        <span className={METRIC}><b className="block text-[14px] font-semibold">{b.meanMs === null ? "–" : formatMs(b.meanMs)}</b><small className="block text-[12px] text-t3">mean time</small></span>
        <span className={METRIC}><b className="block text-[14px] font-semibold">{`${b.connections} / ${b.maxConnections}`}</b><small className="block text-[12px] text-t3">connections</small></span>
        <ChevronRight className="flex-none text-t3 max-[720px]:hidden" size={16} strokeWidth={1.7} aria-hidden="true" />
      </Link>
    </li>
  );
}

// A line of the measure reliability: what is measured, what is missing.
function Measure({ what, children }: { what: string; children: ReactNode }) {
  return (
    <p className="m-0 grid grid-cols-[260px_minmax(0,1fr)] gap-4 border-t border-line px-4 py-2.5 text-[13px] max-[720px]:grid-cols-1 max-[720px]:gap-0.5">
      <span className="font-medium">{what}</span>
      <span className="text-t2 [overflow-wrap:anywhere]">{children}</span>
    </p>
  );
}

// Icon of the Health box: the pulse when all is well, then the alert of its level.
const HEALTH_ICON = { ok: Activity, warning: TriangleAlert, alert: OctagonAlert } as const;

export default function Status() {
  const [range, setRange] = useState<StatusRange>("1h");
  const [status, setStatus] = useState<StatusResponse | null>(null);
  const [period, setPeriod] = useState<PeriodResponse | null>(null);
  // Period of the last response received: different from the current choice = loading.
  const [statusFor, setStatusFor] = useState<string | null>(null);
  const [statusErr, setStatusErr] = useState<string | null>(null);
  const [periodErr, setPeriodErr] = useState<string | null>(null);

  // The verdict does not depend on the period (last 15 minutes): published
  // for the shell dot, which does not read the status on this page.
  const publishStatus = usePublishServerStatus();

  // Two independent reads, each every 60 s: a failure of one does not remove
  // the other.
  useVisiblePoll(async (signal, poll) => {
    try {
      const r = await api.get<StatusResponse>(`/api/v1/status?range=${range}`, { signal, poll });
      if (signal.aborted) return;
      setStatus(r);
      publishStatus(r);
      setStatusFor(range);
      setStatusErr(null);
    } catch (e) {
      if (signal.aborted) return;
      setStatusErr(msg(e));
      // The shell dot does not keep a stale level.
      publishStatus(null);
    }
  }, `status-${range}`, true, POLL_MS);

  useVisiblePoll(async (signal, poll) => {
    try {
      const r = await api.get<PeriodResponse>(`/api/v1/status/period?range=${range}`, { signal, poll });
      if (signal.aborted) return;
      setPeriod(r);
      setPeriodErr(null);
    } catch (e) {
      if (!signal.aborted) setPeriodErr(msg(e));
    }
  }, `period-${range}`, true, POLL_MS);

  const series = status?.series ?? [];
  const col = (f: (b: StatusBucket) => number | null) => series.map(f);
  const bases = status?.bases ?? [];
  const worst = bases[0];
  const toWatch = bases.filter((b) => b.level !== "ok").length;
  const verdict = status?.verdict;

  const lines: ReactNode[] = [];
  if (verdict) {
    for (const r of verdict.reasons) lines.push(r.message);
    if (verdict.level === "ok" && toWatch > 0) {
      lines.push(`The server is holding up; ${toWatch} ${toWatch === 1 ? "database" : "databases"} to look at below.`);
    }
    if (verdict.sampledAt === null) lines.push("No reading yet.");
  }

  const conn = last(series, (b) => b.connections);
  const maxConn = last(series, (b) => b.maxConnections);
  const ing = status?.ingest;
  const journal = ing ? journalText(ing) : "";
  const lost = ing !== undefined && (ing.lostBytes > 0 || ing.skippedLines > 0 || ing.lagSeconds > 0 || ing.statementsEvicted > 0);

  const periods = <RangeSwitch range={range} onRange={setRange} />;

  return (
    <ServerFrame title="Health" aside={periods}>
      {statusErr && <PageError className="mb-4">{statusErr}</PageError>}
      {periodErr && <PageError className="mb-4">{periodErr}</PageError>}

      <div data-health="" className="flex flex-col gap-5" aria-busy={status !== null && statusFor !== range}>
        {/* Two state boxes side by side, in the template of the database page. */}
        <div data-states="" className="grid grid-cols-2 items-start gap-x-8 gap-y-5 max-[860px]:grid-cols-1">
          {status && verdict ? (
            <StateFact
              label="Verdict"
              kicker="State"
              level={verdict.level}
              title={LEVELS[verdict.level]}
              icon={HEALTH_ICON[verdict.level]}
              lines={lines.length > 0 ? lines : ["Nothing to report in this period."]}
              list={lines.length > 0}
              busy={statusFor !== range}
              action={worst && worst.level !== "ok" && (
                <Link className={buttonClass({ size: "sm" })} to={`/projects/${encodeURIComponent(worst.name)}/health`}>
                  {`See ${worst.name}`}
                  <ChevronRight size={16} strokeWidth={1.7} aria-hidden="true" />
                </Link>
              )}
            />
          ) : <div />}
          {/* Checks of the reading, read separately: present even if Health fails. */}
          <div className="min-w-0"><ServerChecks /></div>
        </div>

        {status && (
          <SectionCard titleId="bases-title" title="Databases" aside="from the worst to the healthiest">
            {bases.length === 0
              ? <p className="m-0 px-4 py-3 text-t2">No databases.</p>
              : <ul className="m-0 list-none p-0">{bases.map((b) => <BaseRow key={b.name} b={b} />)}</ul>}
          </SectionCard>
        )}

        {status && (
          <div data-tiles="" className="grid grid-cols-4 gap-3 max-[860px]:grid-cols-2">
            <Tile label="CPU" value={formatPercent(last(series, (b) => b.cpuPercent))} values={col((b) => b.cpuPercent)} />
            <Tile label="Memory" value={formatPercent(last(series, (b) => b.memPercent))} values={col((b) => b.memPercent)} />
            <Tile label="Disk" value={formatPercent(last(series, (b) => b.diskPercent))} values={col((b) => b.diskPercent)} />
            <Tile
              label="Connections"
              value={conn === null ? "–" : String(conn)}
              of={conn !== null && maxConn !== null ? String(maxConn) : undefined}
              values={col((b) => b.connections)}
            />
          </div>
        )}

        {period && (
          <>
            <QueryList
              titleId="req-title" scope="From the whole server" showDatabase
              items={period.queries.items} others={period.queries.others ?? null} partial={period.queries.partial ?? false}
            />
            <SectionCard titleId="err-title" title="Errors" aside="count over the period · bars per hour over 24 h">
              <ErrorList groups={period.errors} showDatabase empty="No errors in this period." />
            </SectionCard>
          </>
        )}

        {status && ing && (
          <details className="group rounded-md border border-line-2 bg-surface" open={lost}>
            <summary className={FI_SUMMARY}>
              <Gauge className="flex-none text-t3" size={16} strokeWidth={1.7} aria-hidden="true" />
              <b className="font-semibold">Measure reliability</b>
              <span className="text-[12px] text-t3">{lost ? "Measures are missing in this period" : "Nothing lost in this period"}</span>
              <ChevronRight className="ml-auto flex-none text-t3 transition-transform duration-150 group-open:rotate-90" size={16} strokeWidth={1.7} aria-hidden="true" />
            </summary>
            <div>
              <Measure what="Postgres log">{journal === "" ? "Nothing lost." : `${journal}.`}</Measure>
              <Measure what="Queries evicted from pg_stat_statements">
                {ing.statementsEvicted === 0 ? "None." : formatInt(ing.statementsEvicted)}
              </Measure>
              <Measure what="Log size">{formatSize(status.logBytes)}</Measure>
            </div>
          </details>
        )}
      </div>
    </ServerFrame>
  );
}
