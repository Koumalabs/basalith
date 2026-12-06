import type { ReactNode } from "react";
import { Link } from "react-router";
import { ChevronRight, DatabaseZap, MemoryStick, Plug, SquareTerminal, Table2 } from "lucide-react";
import type { Project } from "../../api-types";
import Sparkline, { activityLabel } from "../../charts/Sparkline";
import { formatAgo, formatNumber, formatSize, isBackupStale } from "../../format";
import { Label, Pill, cn } from "../../ui";
import { causeLabel } from "./rank";

const TONE: Record<Project["status"], "ok" | "warn" | "err"> = { healthy: "ok", warning: "warn", alert: "err" };

// Link or button in the card footer.
const FOOT =
  "inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-sm border-0 bg-transparent px-2 text-[12px] text-t2 no-underline " +
  "hover:bg-surface-2 hover:text-t1 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand";

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div data-testid="fact" className="min-w-0">
      <Label>{label}</Label>
      <div className="mt-px text-[13.5px] tabular-nums [overflow-wrap:anywhere]">{children}</div>
    </div>
  );
}

// The database has a Valkey cache: a small icon after its name, named for
// screen readers. Valkey unreachable: "unknown", never "no cache".
export function CacheMark({ project: p }: { project: Project }) {
  if (!p.cache && !p.cacheUnknown) return null;
  const label = p.cacheUnknown ? "Cache unknown: Valkey did not answer" : "Valkey cache";
  return (
    <span role="img" aria-label={label} title={label} className={cn("inline-flex shrink-0 items-center gap-px", p.cacheUnknown ? "text-t3" : "text-t2")}>
      <MemoryStick size={14} strokeWidth={1.6} aria-hidden="true" />
      {p.cacheUnknown && <span aria-hidden="true" className="text-[11px] leading-none">?</span>}
    </span>
  );
}

const icon = (I: typeof Table2) => <I size={14} strokeWidth={1.6} aria-hidden="true" />;

// A database on the home page (mockup: `.bcard`). The card is not a link:
// its name is, to the database overview; the footer leads to the tables and
// the SQL editor, and opens Connect.
export function BaseCard({ project: p, activity, maxConnections, backupsOff, now, onConnect }: {
  project: Project;
  activity: (number | null)[] | undefined;
  maxConnections: number;
  backupsOff: boolean;
  now: Date;
  onConnect: () => void;
}) {
  const enc = encodeURIComponent(p.name);
  const id = `base-${enc}`;
  const label = activityLabel(activity, formatNumber);
  // The pill and the reason already say a backup problem: the Backup fact
  // then stays plain, so the card says it once.
  const backupSaid = p.status !== "healthy" && (p.statusCause === "backup" || p.statusCause === "backup-unreadable");
  const stale = isBackupStale(p.lastBackupAt, now) && !backupSaid;
  const tone = TONE[p.status] ?? "ok";
  return (
    <article data-base={p.name} aria-labelledby={id} className="flex min-w-0 flex-col rounded-lg border border-line bg-surface px-4 pt-4">
      <div className="flex min-w-0 items-center gap-2.5">
        <Link id={id} to={`/projects/${enc}`} className="min-w-0 font-mono text-[14.5px] font-medium text-t1 no-underline [overflow-wrap:anywhere] hover:underline hover:underline-offset-[3px]">
          {p.name}
        </Link>
        <CacheMark project={p} />
        <Pill tone={tone} className="ml-auto shrink-0">{p.status === "healthy" ? "Healthy" : causeLabel(p.statusCause)}</Pill>
      </div>
      <p className={cn("mt-1 mb-0 min-h-[19px] text-[12.5px]", p.statusReason ? "text-t2" : "text-t3")}>{p.statusReason || "Nothing to report."}</p>
      {/* Label and value on one line; idle keeps the chart's height with a
          flat baseline, so cards in a row stay level without a hole. */}
      <div className="mt-3 flex flex-col">
        <div className="flex items-baseline justify-between gap-3 text-[11.5px] text-t3">
          <span>Queries per second, 24 h</span>
          {!label && <span>idle</span>}
        </div>
        {label
          ? <Sparkline values={activity ?? []} ariaLabel={label} tone={tone} className="mt-1 h-[46px]" />
          : <div aria-hidden="true" className="mt-1 flex h-[46px] items-end"><div className="h-px w-full bg-line-2" /></div>}
      </div>
      <div className="mt-3 grid grid-cols-3 gap-2 pb-3.5">
        <Fact label="Size">{formatSize(p.sizeBytes)}</Fact>
        <Fact label="Connections">{maxConnections > 0 ? `${p.connections} / ${maxConnections}` : String(p.connections)}</Fact>
        <Fact label="Backup">
          {backupsOff
            ? <span>turned off</span>
            : <span data-tone={stale ? "warn" : undefined} className={cn(stale && "text-warn")}>{p.lastBackupAt ? formatAgo(p.lastBackupAt, now) : "none"}</span>}
        </Fact>
      </div>
      <div className="-mx-4 mt-auto flex items-center gap-0.5 border-t border-line px-2 py-1.5">
        <Link to={`/projects/${enc}/tables`} className={FOOT} aria-label={`Tables of ${p.name}`}>{icon(Table2)}Tables</Link>
        <Link to={`/projects/${enc}/sql`} className={FOOT} aria-label={`SQL editor of ${p.name}`}>{icon(SquareTerminal)}SQL</Link>
        <button type="button" className={FOOT} aria-label={`Connect to ${p.name}`} onClick={onConnect}>{icon(Plug)}Connect</button>
        <Link to={`/projects/${enc}`} className={cn(FOOT, "ml-auto")} aria-label={`Overview of ${p.name}`}>{icon(ChevronRight)}</Link>
      </div>
    </article>
  );
}

// Last card: create a database.
export function NewBaseCard({ onOpen }: { onOpen: () => void }) {
  return (
    <article className="min-w-0">
      <button
        type="button"
        onClick={onOpen}
        className="flex h-full w-full cursor-pointer bg-transparent min-h-[236px] flex-col items-center justify-center gap-2 rounded-lg border border-dashed border-line-2 px-4 text-center text-[13px] text-t2 no-underline hover:border-line-3 hover:text-t1 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand"
      >
        <DatabaseZap size={20} strokeWidth={1.5} aria-hidden="true" />
        New database
        <span className="max-w-[220px] text-[12px] text-t3">A database, its role, migrations access and backups, in a minute.</span>
      </button>
    </article>
  );
}
