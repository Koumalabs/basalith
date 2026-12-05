import { useEffect, useRef, useState, type ReactNode } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";
import { Link, useParams, useLocation, useSearchParams } from "react-router";
import type { BaseCause, BaseHealth, StatusRange } from "../../api-types";
import LineChart from "../../charts/LineChart";
import BarChart from "../../charts/BarChart";
import { formatAgo, formatMs, formatNumber, formatSince } from "../../format";
import { Button, PageError, buttonClass } from "../../ui";
import ErrorList from "../health/ErrorList";
import QueryList, { DEFAULT_VIEW, displayed, queryKey, type QueryView } from "../health/QueryList";
import SectionCard from "../health/SectionCard";
import SqlBlock from "../health/SqlBlock";
import Tiles, { SERVER_PAGE, errorsHourly } from "../health/Tiles";
import { VerdictLine } from "../health/Verdict";
import { LEVELS, RANGES } from "../status/levels";
import { RangeSwitch } from "./ActivityCharts";
import { BasePage, Unavailable } from "./BasePage";
import NowCard from "./NowCard";
import { useBase } from "./useBase";
import { useHealth } from "./useHealth";
import { formatInt } from "../../format";

const DEFAULT_RANGE: StatusRange = "1h";

// Sections of the page that an address or a cause can point to.
const SECTIONS = ["time", "queries-s", "connections", "queries", "errors", "now"] as const;

function readRange(raw: string | null): StatusRange {
  return RANGES.find((r) => r.value === raw)?.value ?? DEFAULT_RANGE;
}

function reveal(id: string) {
  document.getElementById(id)?.scrollIntoView({ block: "start" });
}

// Link of the verdict to the detail of the main cause: a section of the page
// (scroll) or another page.
type CauseLink = { label: string; section: string } | { label: string; to: string };
function causeLink(c: BaseCause, base: string): CauseLink | null {
  switch (c.code) {
    case "slow": return { label: "See the response time", section: "time" };
    case "errors": return { label: "See the errors", section: "errors" };
    case "connections": return { label: "See the connections", section: "connections" };
    case "locks": return { label: "See the locks", section: "now" };
    case "server": return { label: "See the server", to: SERVER_PAGE };
    case "backup":
    case "backup-unreadable": return { label: "See the backups", to: `${base}/backups` };
    default: return null;
  }
}

// Big value of a chart card, and its qualifier.
const BIG = "m-0 mb-2.5 text-[18px] tabular-nums";
const BIG_S = "ml-1 text-[12px] text-t3";
const NONE = "–";
// Cards of a row at the same height, whatever their content.
const CHART_CARD = "h-full";

function bucketText(seconds: number): string {
  if (seconds === 60) return "average per minute";
  if (seconds === 3600) return "average per hour";
  return `average per ${Math.round(seconds / 60)} min`;
}

function known(values: (number | null)[]): number[] {
  return values.filter((v): v is number => v !== null);
}

// Slice that contains `iso`; the first one if the moment comes before it.
function bucketOf(starts: string[], iso: string): number | undefined {
  if (starts.length === 0) return undefined;
  const t = new Date(iso).getTime();
  let at = 0;
  starts.forEach((s, i) => {
    if (new Date(s).getTime() <= t) at = i;
  });
  return at;
}

// Text of the verdict line: the likely cause (finding of the main cause,
// otherwise the verdict's), otherwise the summary of the readings; then the
// caveats (short history, reading missing).
function verdictText(h: BaseHealth, now: Date): ReactNode {
  const v = h.verdict;
  const main = h.causes.find((c) => c.main && c.level !== "ok");
  const notes: string[] = [];
  if (v.historyShort) notes.push("History too short to judge the speed.");
  if (v.sampledAt === null) {
    notes.push(v.lastSampleAt ? `Last reading ${formatAgo(v.lastSampleAt, now)}.` : "No reading yet.");
  }
  let head: ReactNode;
  if (main) head = main.evidence;
  else if (v.likely) head = <>Most likely cause: <b>{v.likely}</b></>;
  else {
    // The verdict's error count is the one of the last hour.
    const errs = `${formatInt(v.errors)} ${v.errors === 1 ? "error" : "errors"} in the last hour`;
    const mean = v.meanMs === null ? [] : [`Mean time ${formatMs(v.meanMs)}`];
    head = [...mean, errs, `${h.connections} / ${h.maxConnections} connections`].join(" · ");
  }
  return notes.length === 0 ? head : <>{head} {notes.join(" ")}</>;
}

const HOUR = 3_600_000;

// Start of the 24 hourly slices of the errors: [23] is the current hour.
function hourStarts(now: Date): string[] {
  const cur = Math.floor(now.getTime() / HOUR) * HOUR;
  return Array.from({ length: 24 }, (_, i) => new Date(cur - (23 - i) * HOUR).toISOString());
}

// Charts with axes, two per row (one under 900 px).
function Charts({ h, now }: { h: BaseHealth; now: Date }) {
  const starts = h.series.map((p) => p.start);
  const mean = h.series.map((p) => p.meanMs);
  const qps = h.series.map((p) => p.queriesPerSec);
  const conn = h.series.map((p) => p.connections);
  const slow = h.verdict.slow;
  const qk = known(qps);
  // Errors of the database per hour over 24 h, whatever the period;
  // absent: neither a chart nor zeros.
  const hourly = errorsHourly(h);
  const meanMs = h.verdict.meanMs;
  return (
    <div className="grid grid-cols-2 gap-3 max-[900px]:grid-cols-1">
      <SectionCard id="time" cardClassName={CHART_CARD} title="Response time" aside={bucketText(h.bucketSeconds)}>
        <div className="px-4 py-3.5">
          <p className={BIG}>{meanMs === null ? NONE : formatMs(meanMs)}</p>
          <LineChart
            series={[{ label: "Response time", values: mean, unit: "ms" }]}
            starts={starts}
            ariaLabel="Response time"
            className="h-[150px]"
            axes
            markAt={slow ? bucketOf(starts, slow.since) : undefined}
            markLabel={slow ? `${formatSince(slow.since, now)} · slowdown started` : undefined}
          />
        </div>
      </SectionCard>
      <SectionCard id="queries-s" cardClassName={CHART_CARD} title="Queries per second" aside={qk.length > 0 ? `max ${formatNumber(Math.max(...qk))}` : undefined}>
        <div className="px-4 py-3.5">
          <p className={BIG}>
            {qk.length === 0 ? NONE : formatNumber(qk.reduce((a, b) => a + b, 0) / qk.length)}
            {qk.length > 0 && <small className={BIG_S}>average</small>}
          </p>
          <LineChart series={[{ label: "Queries per second", values: qps, unit: "" }]} starts={starts} ariaLabel="Queries per second" className="h-[150px]" axes />
        </div>
      </SectionCard>
      <SectionCard id="connections" cardClassName={CHART_CARD} title="Connections" aside={`limit ${h.maxConnections}`}>
        <div className="px-4 py-3.5">
          <p className={BIG}>{h.connections}<small className={BIG_S}>{`/ ${h.maxConnections}`}</small></p>
          <LineChart series={[{ label: "Connections", values: conn, unit: "" }]} starts={starts} ariaLabel="Connections" className="h-[150px]" axes />
        </div>
      </SectionCard>
      <SectionCard id="errors-chart" cardClassName={CHART_CARD} title="Errors per hour" aside="over 24 h">
        <div className="px-4 py-3.5">
          {hourly ? (
            <>
              <p className={BIG}>{formatInt(hourly.reduce((a, b) => a + b, 0))}<small className={BIG_S}>over 24 h</small></p>
              <BarChart values={hourly} starts={hourStarts(now)} ariaLabel="Errors per hour over 24 h" className="h-[150px]" />
            </>
          ) : (
            <p className={BIG}>{NONE}</p>
          )}
        </div>
      </SectionCard>
    </div>
  );
}

function HealthView({ name }: { name: string }) {
  const base = useBase(name);
  const [params, setParams] = useSearchParams();
  const { hash } = useLocation();
  const range = readRange(params.get("period"));
  const { data, loadedKey, unavailable, error } = useHealth(name, range, !base.notFound);
  const [openQ, setOpenQ] = useState<ReadonlySet<string>>(new Set());
  const [view, setView] = useState<QueryView>(DEFAULT_VIEW);
  // Query to bring into view once its row is rendered (the filter may have hidden it).
  const pendingRow = useRef<string | null>(null);
  // The cause's query, absent from the period's list: its SQL is shown under
  // the verdict.
  const [causeSql, setCauseSql] = useState(false);
  const scrolled = useRef(false);
  const hasData = data !== null;

  // On the first render of the data, the section the address points to comes into view.
  useEffect(() => {
    if (!hasData || scrolled.current) return;
    scrolled.current = true;
    const id = hash.slice(1);
    if ((SECTIONS as readonly string[]).includes(id)) reveal(id);
  }, [hasData, hash]);

  useEffect(() => {
    const key = pendingRow.current;
    if (key === null) return;
    pendingRow.current = null;
    const row = Array.from(document.querySelectorAll<HTMLElement>("#queries tr[data-query]")).find((r) => r.dataset.query === key);
    if (row) row.scrollIntoView({ block: "start" });
    else reveal("queries");
  });

  const setRange = (r: StatusRange) => {
    const next = new URLSearchParams(params);
    next.set("period", r);
    setParams(next, { replace: true });
  };
  const onOpen = (key: string, open: boolean) => {
    const s = new Set(openQ);
    if (open) s.add(key);
    else s.delete(key);
    setOpenQ(s);
  };

  const basePath = `/projects/${encodeURIComponent(name)}`;
  const now = new Date();
  const first = data?.causes[0];
  const showQuery = first?.code === "slow" && first.main && data !== null && (data.queries.items.length > 0 || Boolean(first.query));
  // Opens the cause's query (without an ID: the most expensive in total time,
  // whatever sort is chosen) and brings it into view. Absent from the list: its SQL under the verdict.
  const seeQuery = () => {
    if (!data || !first) return;
    // Without an ID: the most expensive in total time, whatever sort is chosen.
    const top = first.queryId
      ? data.queries.items.find((q) => q.queryId === first.queryId)
      : displayed(data.queries.items, DEFAULT_VIEW)[0];
    if (!top) {
      if (!first.query) return;
      setCauseSql(true);
      reveal("verdict");
      return;
    }
    const key = queryKey(top);
    // Hidden by the filter: the filter is cleared to show it.
    if (!displayed(data.queries.items, view).includes(top)) setView({ ...view, filter: "" });
    setOpenQ(new Set(openQ).add(key));
    pendingRow.current = key;
  };

  // Link of the verdict line to the main cause: the query when it is
  // readable, otherwise its section or its page.
  const main = data?.causes.find((c) => c.main && c.level !== "ok");
  const link = main && causeLink(main, basePath);
  const chevron = (Icon: typeof ChevronDown) => <Icon size={14} strokeWidth={1.7} aria-hidden="true" />;
  let verdictAction: ReactNode = null;
  if (showQuery) {
    verdictAction = <Button variant="ghost" size="sm" onClick={seeQuery}>See the query{chevron(ChevronDown)}</Button>;
  } else if (link && "to" in link) {
    verdictAction = <Link to={link.to} className={buttonClass({ variant: "ghost", size: "sm" })}>{link.label}{chevron(ChevronRight)}</Link>;
  } else if (link) {
    verdictAction = <Button variant="ghost" size="sm" onClick={() => reveal(link.section)}>{link.label}{chevron(ChevronDown)}</Button>;
  }

  return (
    <BasePage name={name} title="Health" base={base} actions={!unavailable && <RangeSwitch range={range} onRange={setRange} />}>
      {unavailable ? (
        <Unavailable />
      ) : (
        <>
          {error && <PageError className="mb-4">{error}</PageError>}
          <div className="flex flex-col gap-5" aria-busy={loadedKey !== `${name}|${range}`}>
            {data && (
              <div id="verdict" className="flex flex-col gap-3.5">
                <VerdictLine
                  level={data.verdict.level}
                  title={data.verdict.slow ? `Running slow since ${formatSince(data.verdict.slow.since, now)}` : LEVELS[data.verdict.level]}
                  text={verdictText(data, now)}
                  action={verdictAction}
                />
                {causeSql && first?.query && <SqlBlock sql={first.query} />}
                <Tiles h={data} server={base.server} onGo={reveal} />
              </div>
            )}

            {/* Live: visible while the period is read, and even if the read fails. */}
            <NowCard name={name} id="now" />

            {data && (
              <>
                <Charts h={data} now={now} />

                <QueryList
                  id="queries" titleId="queries-title"
                  items={data.queries.items} others={data.queries.others} partial={data.queries.partial} statsSince={data.queries.statsSince}
                  open={openQ} onOpen={onOpen} view={view} onView={setView}
                />

                <SectionCard id="errors" titleId="errors-title" title="Errors" aside="count over the period · bars per hour over 24 h">
                  <ErrorList groups={data.errors} recent={data.recent} empty="No errors in this period." />
                </SectionCard>
              </>
            )}
          </div>
        </>
      )}
    </BasePage>
  );
}

export default function Health() {
  const { name } = useParams();
  if (!name) return null;
  return <HealthView key={name} name={name} />;
}
