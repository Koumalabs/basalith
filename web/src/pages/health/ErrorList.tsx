import { useId, useState, type ReactNode } from "react";
import type { ErrorSummary, RecentError, StatusErrorSource } from "../../api-types";
import { formatSince } from "../../format";
import { Table, Td, Th, cn } from "../../ui";
import { EMPTY } from "./rows";
import { formatInt } from "../../format";

const SOURCES: Record<StatusErrorSource, string> = { postgres: "Postgres", pooler: "Pooler" };

const groupKey = (g: ErrorSummary) => `${g.database ?? ""}|${g.source}|${g.sqlState}|${g.message}`;

// Message cut with an ellipsis; the detail is under the row.
const MESSAGE_CELL = "max-w-[420px] max-[1100px]:max-w-[260px]";
const MESSAGE_BUTTON =
  "block w-full cursor-pointer truncate border-0 bg-transparent p-0 text-left font-mono text-[12px] text-t1 " +
  "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand";
const OPEN_ROW = "[&>td]:bg-surface-2";
const NUM = "whitespace-nowrap";
const DETAIL = "block text-[11px] text-t3";

// 24 bars per hour (the last is the current hour), in SVG: the CSP forbids
// heights in inline style.
function Hourly({ hourly }: { hourly: number[] }) {
  const top = Math.max(1, ...hourly);
  return (
    <svg data-hourly="" className="block h-6 w-28" viewBox="0 0 24 24" preserveAspectRatio="none" aria-hidden="true">
      {hourly.map((n, i) => {
        const h = n === 0 ? 1 : Math.max(2, (n / top) * 24);
        return <rect key={i} className={n === 0 ? "fill-line-2" : "fill-warn"} x={i + 0.1} width={0.8} y={24 - h} height={h} />;
      })}
    </svg>
  );
}

// Errors of the period, grouped by message, as a table: Count, Last and
// first in the period, bars over the last 24 hours; with `recent`, a row
// opens on its recent occurrences (same source, same code, same message).
// Each row carries data-error = key of the group.
export default function ErrorList({ groups, recent, showDatabase = false, empty = "No errors in this period." }: {
  groups: ErrorSummary[];
  recent?: RecentError[];
  showDatabase?: boolean;
  empty?: string;
}) {
  const uid = useId();
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set());
  const now = new Date();
  if (groups.length === 0) return <p className={EMPTY}>{empty}</p>;
  const toggle = (key: string) => {
    const s = new Set(open);
    if (s.has(key)) s.delete(key);
    else s.add(key);
    setOpen(s);
  };
  const heads: { label: string; numeric?: boolean }[] = [
    { label: "Message" }, { label: "Code" }, { label: "Count", numeric: true }, { label: "Last", numeric: true }, { label: "24 h" },
  ];
  return (
    // The table scrolls inside the card, not the page.
    <div className="overflow-x-auto">
      <Table className="text-[13px]">
        <thead>
          <tr>
            {heads.map((h) => <Th key={h.label} numeric={h.numeric} className="whitespace-nowrap">{h.label}</Th>)}
          </tr>
        </thead>
        <tbody>
          {groups.flatMap((g, n) => {
            const key = groupKey(g);
            const isOpen = recent !== undefined && open.has(key);
            const detailId = `${uid}-err-${n}`;
            const where = showDatabase && g.database ? `${g.database} · ` : "";
            const message: ReactNode = recent ? (
              <button type="button" aria-expanded={isOpen} aria-controls={isOpen ? detailId : undefined} className={MESSAGE_BUTTON} title={g.message}>
                <code>{g.message}</code>
              </button>
            ) : (
              <code className="block truncate font-mono text-[12px]" title={g.message}>{g.message}</code>
            );
            const row = (
              <tr key={key} data-error={key} className={cn(recent && "cursor-pointer", isOpen && OPEN_ROW)} onClick={recent ? () => toggle(key) : undefined}>
                <Td className={MESSAGE_CELL}>{message}</Td>
                <Td className={cn(NUM, "text-t2")}>{`${where}${SOURCES[g.source]}${g.sqlState ? ` ${g.sqlState}` : ""}`}</Td>
                <Td numeric className={cn(NUM, "font-semibold")}>{formatInt(g.count)}</Td>
                <Td numeric className={NUM}>
                  {formatSince(g.last, now)}
                  <span className={DETAIL}>{`first ${formatSince(g.first, now)}`}</span>
                </Td>
                <Td className={NUM}><Hourly hourly={g.hourly} /></Td>
              </tr>
            );
            if (!isOpen) return [row];
            const occ = (recent ?? []).filter((r) => r.source === g.source && r.sqlState === g.sqlState && r.message === g.message
              && (!showDatabase || g.database === undefined || r.database === g.database));
            return [
              row,
              <tr key={`${key}|occ`} id={detailId} className={OPEN_ROW}>
                <Td colSpan={heads.length} className="px-4 pt-1 pb-3.5 text-t2">
                  {occ.length === 0 ? (
                    <p className="m-0 text-[12px]">No recent occurrence kept.</p>
                  ) : (
                    <ul className="m-0 list-none p-0 text-[13px]">
                      {occ.map((r, i) => (
                        <li key={`${r.at}|${i}`} className="py-1 tabular-nums">{`${formatSince(r.at, now)} · ${r.user || "unknown user"} · ${SOURCES[r.source]}`}</li>
                      ))}
                    </ul>
                  )}
                </Td>
              </tr>,
            ];
          })}
        </tbody>
      </Table>
    </div>
  );
}
