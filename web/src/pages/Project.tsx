import { useState } from "react";
import type { ReactNode } from "react";
import { Activity, Archive, ChevronRight, Database, OctagonAlert, Plug, Snail, SquareTerminal, Table2, TriangleAlert, Users } from "lucide-react";
import { Link, useParams } from "react-router";
import type { BaseHealth, ErrorSummary, PeriodQuery, Project as ProjectT, ServerInfo, StatusRange } from "../api-types";
import { formatAgo, formatBackupDate, formatElapsed, formatInt, formatMs, formatRatio, formatSize, isBackupStale, formatServerClock } from "../format";
import { ActivityCharts, RangeSwitch } from "./base/ActivityCharts";
import { BasePage, baseAddress, Unavailable } from "./base/BasePage";
import CopyButton from "./base/CopyButton";
import ServicesRow from "./base/ServicesRow";
import { useBase } from "./base/useBase";
import { useHealth } from "./base/useHealth";
import { useConnect } from "../connect/ConnectContext";
import { causeLabel } from "./projects/rank";
import { slowDetail } from "./projects/sentence";
import { Button, Card, Fact, PageError, Pill, buttonClass, cn } from "../ui";

const STATE: Record<ProjectT["status"], { text: string; tone: "ok" | "warn" | "err" }> = {
  healthy: { text: "Healthy", tone: "ok" },
  warning: { text: "Warning", tone: "warn" },
  alert: { text: "Alert", tone: "err" },
};

// Tone of the state icon tile.
const STATE_TILE: Record<"ok" | "warn" | "err", "brand" | "warn" | "err"> = { ok: "brand", warn: "warn", err: "err" };

const SEP = <span aria-hidden="true" className="text-t3"> · </span>;
const DETAIL = "mt-0.5 mb-0 text-[12px] text-t3";

// The four boxes of the "Assembled screen" board, on one row (two, then one,
// on narrow screens): state, size, last backup, connections. Late backup that
// the state does not already name: the box turns amber (tile and value),
// `data-state="alert"`.
// Icon of the State box: the pulse when all is well, otherwise the one of the
// cause (snail for slowness, as on Health), failing that the one of the level.
function stateIcon(project: ProjectT): typeof Activity {
  if (project.status === "healthy") return Activity;
  if (project.statusCause === "slow") return Snail;
  if (project.statusCause === "backup" || project.statusCause === "backup-unreadable") return Archive;
  return project.status === "alert" ? OctagonAlert : TriangleAlert;
}

// Reason of the state. For slowness, when the database health is read, the
// console writes it itself with its duration ("Slow for 2 h 19 min: a query
// takes 82% of the time."); the server reason already carries a rounded
// duration and is never completed. Any other cause: the reason as it is.
function stateReason(project: ProjectT, health: BaseHealth | null, now: Date): string {
  const slow = health?.verdict.slow;
  if (project.statusCause !== "slow" || !slow) return project.statusReason;
  const share = health.causes.find((c) => c.code === "slow")?.share ?? null;
  return `Slow for ${formatElapsed(now.getTime() - new Date(slow.since).getTime())}: ${slowDetail(slow, share)}.`;
}

function Facts({ project, server, health, now }: { project: ProjectT; server: ServerInfo; health: BaseHealth | null; now: Date }) {
  // Late backup (backups on): the box turns to alert.
  // Never backed up: only the server knows since when. It says so by the
  // cause code "backup" (never by the wording of the reason); unreadable
  // backups ("backup-unreadable") are not late.
  // When the state already names the backup (pill and reason), the box keeps
  // its data and stays neutral: the problem is said once, on the State box.
  const said = project.status !== "healthy" && (project.statusCause === "backup" || project.statusCause === "backup-unreadable");
  const late = server.backupsEnabled && !said && !!project.lastBackupAt && isBackupStale(project.lastBackupAt, now);
  const state = STATE[project.status];
  const icon = (I: typeof Activity) => <I size={18} strokeWidth={1.6} />;
  return (
    <div className="mb-8 grid grid-cols-4 gap-x-8 gap-y-4 max-[1100px]:grid-cols-2 max-[720px]:grid-cols-1">
      <Fact
        data-tile=""
        icon={icon(stateIcon(project))}
        tone={STATE_TILE[state.tone]}
        label="State"
        value={
          <>
            <Pill tone={state.tone} className="flex w-fit">{project.status !== "healthy" && project.statusCause ? causeLabel(project.statusCause) : state.text}</Pill>
            <p className={DETAIL}>{stateReason(project, health, now) || "no errors in the past hour"}</p>
          </>
        }
      />
      <Fact
        data-tile=""
        icon={icon(Database)}
        label="Size"
        value={
          <>
            <span>{formatSize(project.sizeBytes)}</span>
            {SEP}
            <span className="text-t2">{project.tablesUnknown ? "table count unreadable" : `${project.tables} ${project.tables === 1 ? "table" : "tables"}`}</span>
          </>
        }
      />
      <Fact
        data-tile=""
        data-state={late ? "alert" : undefined}
        icon={icon(Archive)}
        tone={late ? "warn" : undefined}
        label="Last backup"
        value={
          project.lastBackupAt ? (
            <>
              <span className={cn(late && "text-warn")}>{formatBackupDate(project.lastBackupAt)}</span>
              {SEP}
              <span className={late ? "text-warn" : "text-t2"}>{formatAgo(project.lastBackupAt, now)}</span>
              {!server.backupsEnabled && <p className={cn(DETAIL, "text-warn")}>Backups turned off</p>}
            </>
          ) : server.backupsEnabled ? (
            <>
              <span className={cn(late && "text-warn")}>No backup</span>
              <p className={DETAIL}>{`The first one runs tonight at ${formatServerClock(server.backupTime, server.utcOffsetMinutes)}.`}</p>
            </>
          ) : (
            <span className="text-warn">Backups turned off</span>
          )
        }
      />
      <Fact
        data-tile=""
        icon={icon(Users)}
        label="Connections"
        value={<span className="tabular-nums">{`${project.connections} / ${server.maxConnections}`}</span>}
      />
    </div>
  );
}

// List card (mockup `.lcard`): title, "All" link, then the rows.
function ListCard({ title, link, to, empty, children }: { title: string; link: string; to: string; empty: string | null; children: ReactNode }) {
  return (
    <Card className="min-w-0 border-line">
      <div className="flex items-center gap-2.5 border-b border-line py-2 pr-2 pl-4">
        <h3 className="m-0 text-[13px] font-medium">{title}</h3>
        <Link to={to} aria-label={link} className={buttonClass({ variant: "ghost", size: "sm", className: "ml-auto" })}>
          All
          <ChevronRight size={14} strokeWidth={1.7} aria-hidden="true" />
        </Link>
      </div>
      {empty !== null ? <p className="m-0 px-4 py-3 text-t2">{empty}</p> : <ul className="m-0 list-none p-0">{children}</ul>}
    </Card>
  );
}

// A row: the monospace text and its detail on the left, the figures on the right.
function Row({ code, meta, n, sub }: { code: string; meta: string; n: string; sub: string }) {
  return (
    <li className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-4 border-t border-line px-4 py-2.5 first:border-t-0">
      <div className="min-w-0">
        <code title={code} className="block overflow-hidden font-mono text-[12.5px] text-ellipsis whitespace-nowrap">{code}</code>
        <div className="mt-0.5 text-[12px] text-t3 tabular-nums">{meta}</div>
      </div>
      <div data-testid="n" className="text-right text-[13px] whitespace-nowrap tabular-nums">
        {n}
        <small className="block text-[12px] text-t3">{sub}</small>
      </div>
    </li>
  );
}

const SOURCE: Record<string, string> = { postgres: "Postgres", pooler: "Pooler" };

function ErrorsCard({ errors, to, now }: { errors: ErrorSummary[]; to: string; now: Date }) {
  const shown = [...errors].sort((a, b) => b.last.localeCompare(a.last)).slice(0, 5);
  return (
    <ListCard title="Latest errors" link="All errors" to={to} empty={shown.length === 0 ? "No errors in this period." : null}>
      {shown.map((e, i) => (
        <Row
          key={`${e.source}|${e.sqlState}|${e.message}|${i}`}
          code={e.message}
          meta={[SOURCE[e.source] ?? e.source, e.sqlState].filter(Boolean).join(" ")}
          n={formatInt(e.count)}
          sub={formatAgo(e.last, now)}
        />
      ))}
    </ListCard>
  );
}

function SlowCard({ queries, to }: { queries: PeriodQuery[]; to: string }) {
  const shown = [...queries].sort((a, b) => b.meanMs - a.meanMs).slice(0, 5);
  return (
    <ListCard title="Slowest queries" link="All slow queries" to={to} empty={shown.length === 0 ? "No queries in this period." : null}>
      {shown.map((q, i) => (
        <Row
          key={`${q.queryId}|${i}`}
          code={q.query}
          meta={`${formatInt(q.calls)} ${q.calls === 1 ? "call" : "calls"}`}
          n={formatMs(q.meanMs)}
          sub={q.share === null ? "" : `${formatRatio(q.share)} of the time`}
        />
      ))}
    </ListCard>
  );
}

// Shortcuts under the address: what you come to do nine times out of ten.
function Shortcuts({ enc }: { enc: string }) {
  const ic = (I: typeof Table2) => <I size={14} strokeWidth={1.6} aria-hidden="true" />;
  return (
    <nav aria-label="Shortcuts" className="-mt-3 mb-6 flex flex-wrap gap-2">
      <Link to={`/projects/${enc}/tables`} className={buttonClass()}>{ic(Table2)}Open the tables</Link>
      <Link to={`/projects/${enc}/sql`} className={buttonClass()}>{ic(SquareTerminal)}SQL editor</Link>
      <Link to={`/projects/${enc}/backups`} className={buttonClass({ variant: "ghost" })}>{ic(Archive)}Backups</Link>
    </nav>
  );
}

function ProjectView({ name }: { name: string }) {
  const base = useBase(name);
  const { project, server } = base;
  const [range, setRange] = useState<StatusRange>("1h");
  // A single read of the measures: the database health (curves with hours,
  // response time, queries and errors of the period, slowness duration).
  const health = useHealth(name, range, !base.notFound);
  const h: BaseHealth | null = health.data;
  const { openConnect } = useConnect();
  const enc = encodeURIComponent(name);
  const now = new Date();

  return (
    <BasePage
      name={name}
      title={name}
      mono
      base={base}
      addressActions={server && <CopyButton text={baseAddress(server, name)} icon />}
      actions={server && (
        <div className="ml-auto flex gap-2">
          <Button variant="primary" onClick={() => openConnect()}>
            <Plug size={14} strokeWidth={1.6} aria-hidden="true" />
            Connect
          </Button>
        </div>
      )}
    >
      {project && server && (
        <>
          <Shortcuts enc={enc} />
          <Facts project={project} server={server} health={h} now={now} />

          {/* Section title and period. */}
          <div className="mt-8 mb-3 flex flex-wrap items-center justify-between gap-3">
            <h2 className="m-0 text-[15px] font-medium">Activity</h2>
            {!health.unavailable && <RangeSwitch range={range} onRange={setRange} />}
          </div>
          {health.unavailable ? (
            <Unavailable />
          ) : (
            <>
              {health.error && <PageError>{health.error}</PageError>}
              {h && <ActivityCharts health={h} maxConnections={server.maxConnections} />}
              {h && (
                <div className="mt-3 grid grid-cols-2 gap-3 max-[1100px]:grid-cols-1">
                  <SlowCard queries={h.queries.items} to={`/projects/${enc}/health#queries`} />
                  <ErrorsCard errors={h.errors} to={`/projects/${enc}/health#errors`} now={now} />
                </div>
              )}
            </>
          )}
          <ServicesRow server={server} now={now} />
        </>
      )}
    </BasePage>
  );
}

export default function Project() {
  const { name } = useParams();
  if (!name) return null;
  return <ProjectView key={name} name={name} />;
}
