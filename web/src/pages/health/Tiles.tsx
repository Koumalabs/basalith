import { useId, type ReactNode } from "react";
import { ChevronRight } from "lucide-react";
import { Link } from "react-router";
import type { BaseCause, BaseHealth, ServerInfo } from "../../api-types";
import Sparkline from "../../charts/Sparkline";
import { formatMs, formatNumber } from "../../format";
import { Dot, cn } from "../../ui";
import { TONES } from "../status/levels";
import { formatInt } from "../../format";

// Sections of the page targeted by the tiles (absent: the click does nothing).
// The Server tile leads to the Server page.
export type TileSection = "time" | "queries-s" | "connections" | "errors";
export const SERVER_PAGE = "/server";

type Server = Pick<ServerInfo, "cpuPercent" | "memPercent" | "diskPercent"> | null;

const NONE = "–";

const TILE =
  "block min-w-0 rounded-md border border-line-2 bg-surface px-3 pt-[11px] pb-2 text-left text-inherit transition-colors duration-100 " +
  "hover:bg-surface-2 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand";

function pct(n: number | null | undefined): string {
  return n === null || n === undefined ? NONE : `${Math.round(n)}%`;
}

function known(values: (number | null)[]): number[] {
  return values.filter((v): v is number => v !== null);
}

// Errors of the database per hour over 24 h ([23] = the current hour), whatever
// the period; null if absent or malformed (no curve, never NaN).
export function errorsHourly(h: Pick<BaseHealth, "errorsHourly">): number[] | null {
  const v: unknown = h.errorsHourly;
  if (!Array.isArray(v) || v.length !== 24) return null;
  return v.every((n) => typeof n === "number" && Number.isFinite(n)) ? (v as number[]) : null;
}

// Cause of a connections tile: locks show there when they are the main cause,
// or when they alone are doing badly.
function connectionCause(causes: BaseCause[]): BaseCause | undefined {
  const locks = causes.find((c) => c.code === "locks");
  const conn = causes.find((c) => c.code === "connections");
  if (locks?.main) return locks;
  if (conn?.main) return conn;
  if (locks && locks.level !== "ok" && (!conn || conn.level === "ok")) return locks;
  return conn;
}

function Tile({ section, to, label, value, unit, note, cause, curve, onGo }: {
  section?: TileSection;
  // Given: the tile is a link to this page, not a scroll.
  to?: string;
  label: string;
  value: string;
  unit?: string;
  note: string;
  cause?: BaseCause;
  curve?: ReactNode;
  onGo?: (section: TileSection) => void;
}) {
  const id = useId();
  const marked = cause !== undefined && cause.level !== "ok";
  const common = {
    className: cn(TILE, section === undefined && "max-[900px]:col-span-2 max-[520px]:col-span-1"),
    "data-section": section,
    "data-cause": cause?.main && marked ? "main" : undefined,
    "aria-labelledby": `${id}-k`,
    "aria-describedby": `${id}-v ${id}-n`,
  };
  const body = (
    <>
      <span className="flex items-center gap-1.5 text-[12px] text-t2">
        {marked && <Dot tone={TONES[cause.level]} />}
        <span id={`${id}-k`}>{label}</span>
        <ChevronRight className="ml-auto flex-none text-t3" size={14} strokeWidth={1.7} aria-hidden="true" />
      </span>
      <span id={`${id}-v`} className="mt-1 block text-[20px] tabular-nums">
        {value}
        {unit && <small className="ml-1 text-[12px] text-t3">{unit}</small>}
      </span>
      <span id={`${id}-n`} className="mt-px block truncate text-[11.5px] text-t3">{note}</span>
      {curve}
    </>
  );
  if (to) return <Link to={to} {...common}>{body}</Link>;
  return <button type="button" {...common} onClick={() => section && onGo?.(section)}>{body}</button>;
}

const CURVE = "mt-1.5 h-7";

// Five measure tiles, clickable to their section. The tile of a cause that is
// not doing well carries a dot of its level (never an outline); the one of the
// main cause also carries data-cause="main".
export default function Tiles({ h, server, onGo }: { h: BaseHealth; server: Server; onGo: (section: TileSection) => void }) {
  const cause = (code: BaseCause["code"]) => h.causes.find((c) => c.code === code);
  const v = h.verdict;
  const slow = cause("slow");
  const conn = connectionCause(h.causes);
  const errs = cause("errors");
  const srv = cause("server");

  const qps = h.series.map((p) => p.queriesPerSec);
  const qk = known(qps);
  const types = h.errors.length;
  const hourly = errorsHourly(h);

  // Tile notes: the context of the measure, not the finding of the verdict.
  const timeNote = v.slow ? `${formatMs(v.slow.baselineMs)} usually` : "over the period";
  const errNote = types === 0 ? "none in this period" : `${types} ${types === 1 ? "error type" : "error types"} in this period`;
  const cpu = server?.cpuPercent ?? null;
  const srvNote = `memory ${pct(server?.memPercent)} · disk ${pct(server?.diskPercent)}`;

  return (
    <div className="grid grid-cols-5 gap-2.5 max-[900px]:grid-cols-2 max-[520px]:grid-cols-1">
      <Tile
        section="time" label="Response time" onGo={onGo} cause={slow}
        value={v.meanMs === null ? NONE : formatMs(v.meanMs)} unit={v.meanMs === null ? undefined : "mean"}
        note={timeNote}
        curve={<Sparkline values={h.series.map((p) => p.meanMs)} ariaLabel="Response time" className={CURVE} />}
      />
      <Tile
        section="queries-s" label="Queries / s" onGo={onGo}
        value={qk.length === 0 ? NONE : formatNumber(qk.reduce((a, b) => a + b, 0) / qk.length)}
        unit={qk.length === 0 ? undefined : `max ${formatNumber(Math.max(...qk))}`}
        note="on average over the period"
        curve={<Sparkline values={qps} ariaLabel="Queries per second" className={CURVE} />}
      />
      <Tile
        section="connections" label="Connections" onGo={onGo} cause={conn}
        value={String(h.connections)} unit={`/ ${h.maxConnections}`}
        note={`limit ${h.maxConnections}`}
        curve={<Sparkline values={h.series.map((p) => p.connections)} ariaLabel="Connections" className={CURVE} />}
      />
      <Tile
        section="errors" label="Errors" onGo={onGo} cause={errs}
        value={formatInt(v.errors)} unit="past hour"
        note={errNote}
        curve={hourly && (
          // Value over the hour, note over the period, curve over 24 h: each one
          // says its window.
          <span className="mt-1.5 flex items-end gap-1.5">
            <Sparkline values={hourly} ariaLabel="Errors per hour over 24 h" className="mt-0 h-7 min-w-0 flex-1" />
            <span aria-hidden="true" className="flex-none text-[10.5px] leading-none text-t3">24 h</span>
          </span>
        )}
      />
      <Tile
        to={SERVER_PAGE} label="Server" cause={srv}
        value={cpu === null ? NONE : String(Math.round(cpu))}
        unit={cpu === null ? undefined : "% CPU"}
        note={srvNote}
      />
    </div>
  );
}
