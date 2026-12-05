import { useEffect, useId, useRef, useState } from "react";
import { ChevronRight } from "lucide-react";
import { api, ApiError } from "../../api";
import type { InventoryLog, InventoryService } from "../../api-types";
import { formatDateTime } from "../../format";
import { Button, PageError, Pill, cn } from "../../ui";
import CopyButton from "../base/CopyButton";
import { LOG_ERR, stateText, tone, toneLabel } from "./services";

const LOG_ERRORS: Record<string, string> = {
  journal_unreadable: "Log unreadable at the time of the inventory.",
  docker_unreachable: "Docker is not responding; log unreadable.",
};

// Date of a line in browser time: "Nov 14, 09:59:30". journalctl writes
// "+0000", which Date does not read everywhere: put back as "+00:00".
// Unreadable date: shown as it is.
function lineDate(at: string): string {
  const d = new Date(at.replace(/([+-]\d{2})(\d{2})$/, "$1:$2"));
  if (Number.isNaN(d.getTime())) return at;
  return formatDateTime(d.getTime());
}

// A row takes the full width of the card, separated by a neutral line
// (never a grid, shadow or margin on the <li>: regression of 2026-11-16).
const ITEM = "border-t border-line";
const ROW =
  "grid w-full grid-cols-[minmax(0,1fr)_auto_16px] items-center gap-4 border-0 bg-transparent px-4 py-3 text-left text-inherit max-[720px]:grid-cols-[minmax(0,1fr)_16px]";
const NOTE = "m-0 text-t3";

// Row of a service. Expanded, it reads its log (on opening and on
// "Refresh" only, never polled). The log text never leaves the component
// state: no URL, no storage, no console.
export default function ServiceRow({ s, all, now }: { s: InventoryService; all: InventoryService[]; now: number }) {
  const [open, setOpen] = useState(false);
  const [log, setLog] = useState<InventoryLog | null>(null);
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const ctl = useRef<AbortController | null>(null);
  const lines = useRef<HTMLOListElement>(null);
  const panel = useId();
  const t = tone(s, all);

  useEffect(() => () => ctl.current?.abort(), []);
  // The most recent line is at the bottom: scroll down to it on each read.
  useEffect(() => {
    if (lines.current) lines.current.scrollTop = lines.current.scrollHeight;
  }, [log]);

  async function load() {
    ctl.current?.abort();
    const c = new AbortController();
    ctl.current = c;
    setLoading(true);
    setErr(null);
    try {
      const r = await api.get<InventoryLog>(`/api/v1/server/inventory/logs/${encodeURIComponent(s.id)}`, { signal: c.signal });
      if (c.signal.aborted) return;
      setLog(r);
    } catch (e) {
      if (!c.signal.aborted) setErr(e instanceof ApiError ? e.message : "Unexpected error.");
    } finally {
      if (!c.signal.aborted) setLoading(false);
    }
  }

  function toggle() {
    if (open) {
      ctl.current?.abort();
      setLoading(false);
      setOpen(false);
      return;
    }
    setOpen(true);
    void load();
  }

  const head = (
    <>
      <span className="block min-w-0">
        <span className="flex flex-wrap items-baseline gap-x-2.5">
          <b className="text-[14px] font-medium">{s.label}</b>
          <code data-svc-id="" className="font-mono text-[12px] text-t3 [overflow-wrap:anywhere]">{s.id}</code>
        </span>
        <span className="mt-0.5 block text-t2">{stateText(s, all, now)}</span>
      </span>
      <Pill tone={t} className="max-[720px]:col-start-1 max-[720px]:row-start-2 max-[720px]:justify-self-start">{toneLabel(s, all)}</Pill>
    </>
  );

  // No unit on the machine, no log: the row does not expand.
  if (!s.present) {
    return <li className={ITEM}><div className={ROW}>{head}<span aria-hidden="true" /></div></li>;
  }

  const copyText = log ? log.lines.map((l) => `${l.at} ${l.text}`).join("\n") : "";
  return (
    <li className={ITEM}>
      <button
        type="button"
        className={cn(ROW, "group cursor-pointer transition-colors duration-100 hover:bg-surface-2 aria-expanded:bg-surface-2 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand")}
        aria-expanded={open}
        aria-controls={panel}
        onClick={toggle}
      >
        {head}
        <ChevronRight className="shrink-0 text-t3 transition-transform duration-150 group-aria-expanded:rotate-90" size={16} strokeWidth={1.7} aria-hidden="true" />
      </button>
      {open && (
        <div id={panel} className="bg-surface-2 px-4 pt-1 pb-4" aria-busy={loading}>
          <div className="mb-2 flex gap-2">
            <Button size="sm" onClick={() => void load()} disabled={loading}>Refresh</Button>
            {log && log.lines.length > 0 && <CopyButton text={copyText} label="Copy log" />}
          </div>
          {err && <PageError>{err}</PageError>}
          {!log && loading && <p className={NOTE}>Reading the log…</p>}
          {log && log.error && <p className={NOTE}>{LOG_ERRORS[log.error] ?? `Log unreadable (${log.error}).`}</p>}
          {log && !log.error && log.lines.length === 0 && <p className={NOTE}>Log is empty.</p>}
          {log && log.filtered && <p className="mt-0 mb-1.5 text-[12px] text-t3 italic">Detail lines removed</p>}
          {log && log.lines.length > 0 && (
            <ol
              className="m-0 max-h-[360px] list-none overflow-auto rounded-sm border border-line-2 bg-bg-alt px-3 py-2.5 font-mono text-[12px] leading-[1.6] text-t2"
              ref={lines}
              tabIndex={0}
              aria-label={`Log of ${s.label}`}
            >
              {log.lines.map((l, i) => {
                const bad = LOG_ERR.test(l.text);
                return (
                  <li
                    key={i}
                    data-err={bad ? "" : undefined}
                    className={cn("grid grid-cols-[auto_minmax(0,1fr)] gap-3 max-[720px]:grid-cols-1 max-[720px]:gap-0", bad && "bg-err-soft text-err-text")}
                  >
                    <time className="whitespace-nowrap text-t3 tabular-nums">{lineDate(l.at)}</time>
                    <span className="whitespace-pre-wrap [overflow-wrap:anywhere]">{l.text}</span>
                  </li>
                );
              })}
            </ol>
          )}
        </div>
      )}
    </li>
  );
}
