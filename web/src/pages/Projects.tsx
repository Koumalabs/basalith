import { useEffect, useState, type ReactNode } from "react";
import { Link, useLocation, useNavigate } from "react-router";
import { ChevronRight, Database, LayoutGrid, List, Plus, Search } from "lucide-react";
import { api, ApiError } from "../api";
import type { Project, ServerInfo, StatusBucket, StatusResponse } from "../api-types";
import Sparkline, { activityLabel } from "../charts/Sparkline";
import { useConnect } from "../connect/ConnectContext";
import { useNewDatabase } from "./NewDatabaseContext";
import { formatAgo, formatNumber, formatPercent, formatSize, isBackupStale } from "../format";
import { useActivity } from "../useActivity";
import { useVisiblePoll } from "../useVisiblePoll";
import { usePublishServerStatus } from "../layout/serverStatus";
import NoDomainNotice from "../layout/NoDomainNotice";
import { filterByName, sortByActivity, sortByConcern } from "./projects/rank";
import { BaseCard, CacheMark, NewBaseCard } from "./projects/BaseCard";
import { headerLine, homeSentence } from "./projects/sentence";
import { Button, Callout, Dot, Empty, IconTile, Input, Label, PageError, Pill, Segmented, Table, Td, Th, buttonClass } from "../ui";

// Color of the status dot.
const TONE: Record<Project["status"], "ok" | "warn" | "err"> = { healthy: "ok", warning: "warn", alert: "err" };
const SECTION_H = "m-0 text-[14px] font-semibold";
const STATE_TEXT: Record<Project["status"], string> = { healthy: "Healthy", warning: "Warning", alert: "Alert" };

// View of the databases, remembered in the browser; storage unavailable:
// Cards, and the choice only lasts for the open page.
type View = "cards" | "list";
const VIEW_KEY = "basalith.home.view";

function readView(): View {
  try {
    return localStorage.getItem(VIEW_KEY) === "list" ? "list" : "cards";
  } catch {
    return "cards";
  }
}

function writeView(v: View) {
  try {
    localStorage.setItem(VIEW_KEY, v);
  } catch {
    // choice not remembered, no consequence
  }
}

const VIEWS: { value: View; label: ReactNode }[] = [
  { value: "cards", label: <span className="inline-flex items-center gap-1.5"><LayoutGrid size={13} strokeWidth={1.6} aria-hidden="true" />Cards</span> },
  { value: "list", label: <span className="inline-flex items-center gap-1.5"><List size={13} strokeWidth={1.6} aria-hidden="true" />List</span> },
];

// A server measure: value read from /server (as before), curve of the last
// hour taken from the server status (read already done).
function Vital({ label, value, of, values }: { label: string; value: string; of?: string; values: (number | null)[] }) {
  return (
    <div data-testid="vital" className="min-w-0 pl-5 max-[1100px]:pl-0">
      <Label>{label}</Label>
      <p className="mt-0.5 mb-0 text-[20px] font-medium tracking-[-.01em] tabular-nums">
        {value}
        {of && <small className="ml-1 text-[12px] font-normal tracking-normal text-t3">{`/ ${of}`}</small>}
      </p>
      <Sparkline values={values} ariaLabel={`${label} over the last hour`} className="mt-1.5 h-[22px]" />
    </div>
  );
}

// The status sentence and the four measures (mockup "The home page tells the server state in one sentence").
function ServerSay({ server, projects, status, now }: {
  server: ServerInfo;
  projects: Project[];
  status: StatusResponse | null;
  now: Date;
}) {
  const say = homeSentence({
    level: status?.verdict.level ?? null,
    reasons: status?.verdict.reasons ?? [],
    projects,
    bases: status?.bases ?? [],
    now,
  });
  const series = status?.series ?? [];
  const col = (f: (b: StatusBucket) => number | null) => series.map(f);
  const tone = say.base ? TONE[say.base.status] : null;
  return (
    <section
      aria-label="Server status"
      className="mb-7 grid grid-cols-[minmax(0,1fr)_auto] items-center gap-7 rounded-lg border border-line bg-surface px-6 py-[22px] max-[1100px]:grid-cols-1 max-[720px]:px-4"
    >
      <div className="min-w-0">
        <p className="m-0 max-w-[620px] text-[20px] leading-[1.4] font-medium tracking-[-.015em] [overflow-wrap:anywhere]">
          {say.lead}
          {say.base && (
            <>
              {say.lead && " "}
              <span className="inline-flex items-center gap-2 font-mono text-[18px] underline decoration-line-3 underline-offset-[5px]">
                {tone && <Dot tone={tone} className="size-2" />}
                {say.base.name}
              </span>{" "}
              {say.why ? `${say.rest}: ` : `${say.rest}.`}
              {say.why && <span className="text-t2">{say.why}</span>}
            </>
          )}
        </p>
        {say.link && (
          <Link to={say.link.to} className={buttonClass({ size: "sm", className: "mt-2.5" })}>
            {say.link.label}
            <ChevronRight size={14} strokeWidth={1.7} aria-hidden="true" />
          </Link>
        )}
      </div>
      <div className="grid grid-cols-[repeat(4,128px)] border-l border-line max-[1100px]:grid-cols-4 max-[1100px]:gap-4 max-[1100px]:border-l-0 max-[720px]:grid-cols-2">
        <Vital label="CPU" value={formatPercent(server.cpuPercent)} values={col((b) => b.cpuPercent)} />
        <Vital label="Memory" value={formatPercent(server.memPercent)} values={col((b) => b.memPercent)} />
        <Vital label="Disk" value={formatPercent(server.diskPercent)} values={col((b) => b.diskPercent)} />
        <Vital label="Connections" value={String(server.connections)} of={String(server.maxConnections)} values={col((b) => b.connections)} />
      </div>
    </section>
  );
}

export default function Projects() {
  const location = useLocation();
  const navigate = useNavigate();
  const { openConnect } = useConnect();
  const { openNewDatabase } = useNewDatabase();
  const [projects, setProjects] = useState<Project[] | null>(null);
  const [server, setServer] = useState<ServerInfo | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [query, setQuery] = useState("");
  const [view, setView] = useState<View>(readView);
  const choose = (v: View) => {
    setView(v);
    writeView(v);
  };

  useVisiblePoll(async (signal, poll) => {
    try {
      const [s, p] = await Promise.all([
        api.get<ServerInfo>("/api/v1/server", { signal, poll }),
        api.get<{ projects: Project[] }>("/api/v1/projects", { signal, poll }),
      ]);
      if (signal.aborted) return;
      setServer(s);
      setProjects(p.projects);
      setError(null);
    } catch (e) {
      if (!signal.aborted) setError(e instanceof ApiError ? e.message : "Unexpected error.");
    }
  }, "projects");

  const publishStatus = usePublishServerStatus();
  const activity = useActivity(true, true, publishStatus);

  // Message left by a project deletion: read once, then erased from the
  // history so that a reload does not show it again.
  const [deleted] = useState(() => (location.state as { deleted?: unknown } | null)?.deleted);
  const [warning] = useState(() => (location.state as { warning?: unknown } | null)?.warning);
  useEffect(() => {
    if (typeof deleted === "string") navigate(location.pathname, { replace: true, state: null });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const now = new Date();
  const n = projects?.length ?? 0;
  const max = server?.maxConnections ?? 0;
  const backupsOff = server?.backupsEnabled === false;
  const rows = projects ? filterByName(view === "list" ? sortByActivity(projects, activity.projects) : sortByConcern(projects, activity.projects), query) : [];

  return (
    <div>
      <div className="mb-[22px] flex flex-wrap items-start justify-between gap-4">
        <div>
          <h1 className="m-0 text-[22px] font-semibold tracking-[-.02em] [overflow-wrap:anywhere]">Home</h1>
          {server && projects && <p className="mt-1.5 mb-0 text-[13px] text-t2">{headerLine(projects, server)}</p>}
        </div>
        <Button variant="primary" onClick={openNewDatabase}><Plus size={14} strokeWidth={1.6} aria-hidden="true" />New database</Button>
      </div>
      {typeof deleted === "string" && (
        <Callout tone="ok" role="status" className="mb-3.5">{`${deleted} deleted.`}</Callout>
      )}
      {typeof warning === "string" && <PageError className="mb-3.5">{warning}</PageError>}
      {error && <PageError className="mb-3.5">{error}</PageError>}

      <NoDomainNotice certMode={server?.certificate?.mode} className="mb-3.5" />

      {server && projects && <ServerSay server={server} projects={projects} status={activity.status} now={now} />}

      {projects && n === 0 && (
        <Empty
          icon={<Plus size={18} strokeWidth={1.6} aria-hidden="true" />}
          title="No databases yet."
          actions={<Button variant="primary" size="sm" onClick={openNewDatabase}><Plus size={14} strokeWidth={1.6} aria-hidden="true" />New database</Button>}
          className="p-10"
        />
      )}

      {projects && n > 0 && (
        <section aria-labelledby="all-h">
          <div className="mb-3 flex flex-wrap items-center gap-x-3 gap-y-2.5">
            <h2 id="all-h" className={SECTION_H}>Databases</h2>
            <span className="text-[12px] text-t3">{view === "list" ? "sorted by activity" : "worst first"}</span>
            <div className="ml-auto flex flex-wrap items-center gap-2.5 max-[720px]:ml-0 max-[720px]:w-full">
              <Input
                type="search"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Search databases"
                aria-label="Search databases"
                prefix={<Search size={14} aria-hidden="true" />}
                frameClassName="w-[210px] max-w-full max-[720px]:min-w-0 max-[720px]:flex-1"
              />
              <Segmented options={VIEWS} value={view} onChange={choose} aria-label="View" />
            </div>
          </div>
          {rows.length === 0 ? (
            <div role="status">
              <Empty description={`No database matches "${query.trim()}"`} className="p-10" />
            </div>
          ) : view === "cards" ? (
            <div className="grid grid-cols-1 gap-3 min-[1100px]:grid-cols-2">
              {rows.map((p) => (
                <BaseCard
                  key={p.name}
                  project={p}
                  activity={activity.projects[p.name]}
                  maxConnections={max}
                  backupsOff={backupsOff}
                  now={now}
                  onConnect={() => openConnect(undefined, p.name)}
                />
              ))}
              {query.trim() === "" && <NewBaseCard onOpen={openNewDatabase} />}
            </div>
          ) : (
            <div className="mt-2 overflow-hidden rounded-md border border-line-2 bg-surface">
              <Table className="min-w-[640px]">
                <thead>
                  <tr>
                    <Th>Database</Th>
                    <Th>Activity, 24 h</Th>
                    <Th numeric>Size</Th>
                    <Th numeric className="max-[720px]:hidden">Connections</Th>
                    <Th numeric className="max-[720px]:hidden">Tables</Th>
                    <Th>Backup</Th>
                    <Th><span className="sr-only">Actions</span></Th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((p) => {
                    const alert = p.status === "alert";
                    const label = activityLabel(activity.projects[p.name], formatNumber);
                    const stale = isBackupStale(p.lastBackupAt, now);
                    return (
                      <tr key={p.name}>
                        <Td className="align-middle font-medium">
                          <div className="flex items-center gap-2.5">
                            <IconTile size="sm" icon={<Database size={15} strokeWidth={1.6} />} />
                            <Link
                              to={`/projects/${encodeURIComponent(p.name)}`}
                              className="text-t1 no-underline [overflow-wrap:anywhere] hover:underline hover:underline-offset-[3px]"
                            >
                              {p.name}
                            </Link>
                            <CacheMark project={p} />
                            <span title={p.statusReason || undefined}>
                              <Pill tone={TONE[p.status]}>{STATE_TEXT[p.status]}</Pill>
                            </span>
                          </div>
                        </Td>
                        <Td className="align-middle">
                          {label
                            ? <div className="w-24 [&_svg]:m-0"><Sparkline values={activity.projects[p.name]} ariaLabel={label} /></div>
                            : <span className="text-t2">idle</span>}
                        </Td>
                        <Td numeric className="align-middle font-mono text-[12px]">{formatSize(p.sizeBytes)}</Td>
                        <Td numeric className="align-middle max-[720px]:hidden">{alert && max > 0 ? `${p.connections} / ${max}` : String(p.connections)}</Td>
                        <Td numeric className="align-middle max-[720px]:hidden">
                          {p.tablesUnknown ? <span title="Table count unreadable">?</span> : p.tables}
                        </Td>
                        {backupsOff ? (
                          <Td className="align-middle">turned off</Td>
                        ) : (
                          <Td data-tone={stale ? "warn" : undefined} className={stale ? "align-middle text-warn" : "align-middle"}>
                            {p.lastBackupAt && !stale ? formatAgo(p.lastBackupAt, now) : "none"}
                          </Td>
                        )}
                        <Td className="w-[1%] whitespace-nowrap text-right align-middle">
                          <Button size="sm" aria-label={`Connect to ${p.name}`} onClick={() => openConnect(undefined, p.name)}>Connect</Button>
                        </Td>
                      </tr>
                    );
                  })}
                </tbody>
              </Table>
            </div>
          )}
        </section>
      )}
    </div>
  );
}
