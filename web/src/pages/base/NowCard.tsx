import { useState } from "react";
import { Lock } from "lucide-react";
import { api, ApiError } from "../../api";
import type { BaseNow, NowSession } from "../../api-types";
import { formatNumber } from "../../format";
import { useVisiblePoll } from "../../useVisiblePoll";
import { Card, CardHeader, Count, Dot, Label, cn } from "../../ui";

// Live: the server keeps the reading 2 s in cache, shared by everyone.
const NOW_MS = 5000;

const SUB = "m-0 flex items-center gap-2 px-4 pt-3.5 pb-1.5";
const LIST = "m-0 list-none p-0";
const SESSION = "min-w-0 rounded-sm border border-line bg-bg-alt px-3 py-2.5";
const WHO = "mt-1 block text-[13px] tabular-nums";
const SQL = "block overflow-hidden font-mono text-ellipsis whitespace-nowrap text-t2";

// "14.2 s", "2 min 10 s", "1 h 05 min".
export function formatSeconds(s: number): string {
  if (s < 60) return `${formatNumber(s)} s`;
  const t = Math.round(s);
  if (t < 3600) {
    const r = t % 60;
    return r === 0 ? `${Math.floor(t / 60)} min` : `${Math.floor(t / 60)} min ${r} s`;
  }
  return `${Math.floor(t / 3600)} h ${String(Math.floor((t % 3600) / 60)).padStart(2, "0")} min`;
}

// "session 4182 · app · api", without the unknown parts.
function who(s: NowSession): string {
  return [`session ${s.pid}`, s.user, s.application].filter(Boolean).join(" · ");
}

// What the blocking session is doing: a transaction left open, or its query.
function blockerDoing(s: NowSession): string {
  if (s.state.startsWith("idle in transaction")) return `transaction open, idle for ${formatSeconds(Math.round(s.stateSeconds))}`;
  return s.query;
}

const liveText = "live, every 5 s";

// "Right now": queries over 1 s and locks, read again every 5 s while the tab
// is visible. A 404 stops the reading. Nothing running or waiting (or not read
// yet, or the read failed): a single line; otherwise the detailed card.
export default function NowCard({ name, id }: { name: string; id?: string }) {
  const [now, setNow] = useState<BaseNow | null>(null);
  const [failed, setFailed] = useState(false);
  const [gone, setGone] = useState(false);
  const db = encodeURIComponent(name);

  useVisiblePoll(async (signal, poll) => {
    try {
      const r = await api.get<BaseNow>(`/api/v1/status/bases/${db}/now`, { signal, poll });
      if (signal.aborted) return;
      setNow(r);
      setFailed(false);
    } catch (e) {
      if (signal.aborted) return;
      setFailed(true);
      if (e instanceof ApiError && e.status === 404) setGone(true);
    }
  }, name, !gone, NOW_MS);

  const running = !failed && now !== null && now.running.length > 0;
  const blocked = !failed && now !== null && now.blocked.length > 0;
  if (!running && !blocked) {
    const calm = !failed && now !== null;
    return (
      <section id={id} aria-labelledby="now-title" className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 px-0.5 text-[12px] text-t2">
        <Dot tone={calm ? "ok" : "off"} />
        <h2 id="now-title" className="m-0 text-[12px] font-medium text-t2">Right now</h2>
        {failed && <span className="text-[12px] text-t2">Reading failed</span>}
        {calm && <span>Nothing running for more than a second, no lock waiting.</span>}
        <span className="ml-auto text-t3">{liveText}</span>
      </section>
    );
  }
  return (
    <section id={id} aria-labelledby="now-title" className="min-w-0">
      <Card>
        <CardHeader titleAs="h2" id="now-title" title="Right now" actions={<><Dot tone="ok" />{liveText}</>} />
        {running && (
          <>
            <Label as="h3" dim className={SUB}>Queries running for over 1 s <Count>{now.running.length}</Count></Label>
            <ul className={LIST}>
              {now.running.map((s) => (
                <li key={s.pid} className="grid grid-cols-[64px_1fr] items-center gap-3.5 border-t border-line px-4 py-2.5 first:border-t-0">
                  <span className="font-mono text-[14px] font-semibold text-warn tabular-nums">{formatSeconds(s.seconds)}</span>
                  <span className="block min-w-0">
                    <code title={s.query} className={cn(SQL, "text-[13px]")}>{s.query}</code>
                    <span className="mt-0.5 block text-[12px] text-t3 tabular-nums">{who(s)}</span>
                  </span>
                </li>
              ))}
            </ul>
          </>
        )}
        {blocked && (
          <>
            <Label as="h3" dim className={cn(SUB, running && "mt-1 border-t border-line pt-4")}>
              Queries blocked by a lock <Count>{now.blocked.length}</Count>
            </Label>
            <ul className={LIST}>
              {now.blocked.map((b) => (
                <li
                  key={`${b.blocker.pid}|${b.waiting.pid}`}
                  className="grid grid-cols-[1fr_28px_1fr] items-center gap-3 px-4 pt-1.5 pb-4 max-[720px]:grid-cols-1"
                >
                  <div data-session="" className={SESSION}>
                    <Label dim className="text-err-text">Blocking</Label>
                    <span className={WHO}>{who(b.blocker)}</span>
                    {blockerDoing(b.blocker) && <code className={cn(SQL, "mt-0.5 text-[12px]")}>{blockerDoing(b.blocker)}</code>}
                  </div>
                  <span className="grid place-items-center text-t3 max-[720px]:hidden" aria-hidden="true"><Lock size={16} strokeWidth={1.7} /></span>
                  <div data-session="" className={SESSION}>
                    <Label dim>{`Waiting for ${formatSeconds(Math.round(b.waitSeconds))}`}</Label>
                    <span className={WHO}>{who(b.waiting)}</span>
                    <code title={b.waiting.query} className={cn(SQL, "mt-0.5 text-[12px]")}>{b.waiting.query}</code>
                  </div>
                </li>
              ))}
            </ul>
          </>
        )}
      </Card>
    </section>
  );
}
