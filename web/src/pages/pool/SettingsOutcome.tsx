import type { PoolValues } from "../../api-types";
import { Callout, Spinner } from "../../ui";
import { num } from "./num";
import { NO_ANSWER, unreachableText, type PoolSettingsState } from "./usePoolSettings";
import { formatNumber } from "../../format";

// A reason coming from Go ("the settings changed...") as a sentence: capital
// and final period.
export function sentence(s: string): string {
  const t = s.trim();
  if (t === "") return t;
  const c = t[0].toUpperCase() + t.slice(1);
  return /[.!?]$/.test(c) ? c : `${c}.`;
}

// "4.2 s", "1 min 18 s".
export function duration(sec: number): string {
  if (sec < 60) return `${formatNumber(sec)} s`;
  const s = Math.round(sec);
  return `${Math.floor(s / 60)} min ${s % 60} s`;
}

const CHANGE: { key: keyof PoolValues; label: string; inSentence: string }[] = [
  { key: "size", label: "Pool size", inSentence: "pool size" },
  { key: "reserve", label: "Reserve", inSentence: "reserve" },
  { key: "mode", label: "Mode", inSentence: "mode" },
  { key: "clients", label: "Max clients", inSentence: "max clients" },
  { key: "maxConnections", label: "Postgres maximum", inSentence: "Postgres maximum" },
];
const shown = (v: string | number) => (typeof v === "number" ? num(v) : v);

function changes(before: PoolValues, after: PoolValues): string {
  return CHANGE.filter((c) => before[c.key] !== after[c.key])
    .map((c, i) => `${i === 0 ? c.label : c.inSentence} changed from ${shown(before[c.key])} to ${shown(after[c.key])}`)
    .join("; ");
}

// A result with no message: the page does not invent one, it says where to look.
const noReasonText = "The server gave no reason: look at \"sudo journalctl -u basalith-pool-request\".";
const noCauseText = "The server gave no cause: check with \"sudo basalith pool show\" and \"sudo basalith doctor\".";

const CMD = "mt-1.5 inline-block rounded-xs border border-line bg-bg-alt px-2 py-0.5 font-mono text-[12px] text-t1";

// The result of a request, in a box above the block: the wait (with
// "Postgres is restarting" during the cut), then "Applied", the refusal,
// the failure, "interrupted", or the sending error. Announced to the screen reader.
export function SettingsOutcome({ settings }: { settings: PoolSettingsState }) {
  const { phase, wait, outcome, error } = settings;
  return (
    <div aria-live="polite" className="empty:absolute">
      {phase === "waiting" && wait && (
        <div className="flex items-start gap-2.5 rounded-md border border-line-2 bg-surface px-3 py-2.5">
          <span className="mt-0.5 text-t2"><Spinner /></span>
          <div className="min-w-0">
            <b className="block font-medium">{wait.restart ? "Postgres is restarting" : "Applying the change"}</b>
            <p className="m-0 text-t2">
              {wait.restart
                ? `${wait.fromMax !== null && wait.toMax !== null ? `The maximum goes from ${num(wait.fromMax)} to ${num(wait.toMax)}. ` : ""}The databases come back in a few seconds; read errors on the page during that time are normal.`
                : "PgBouncer is reloading its configuration; nobody is cut off."}
            </p>
            {error && <p className="mt-1 mb-0 text-warn">Could not read the result: {error}</p>}
          </div>
        </div>
      )}
      {phase !== "waiting" && outcome && <Outcome outcome={outcome} />}
    </div>
  );
}

function Outcome({ outcome: o }: { outcome: NonNullable<PoolSettingsState["outcome"]> }) {
  switch (o.kind) {
    case "lost":
      return <Callout tone="err">{NO_ANSWER}</Callout>;
    case "unreachable":
      return <Callout tone="warn">{unreachableText}</Callout>;
    case "error":
      return <Callout tone="err">{sentence(o.message)}</Callout>;
    case "interrupted":
      return (
        <Callout tone="warn" title="Interrupted: the request did not finish">
          <p className="m-0">
            The request returned no final result. We do not know whether the change was applied: check with the two commands below.
          </p>
          <div><code className={CMD}>sudo basalith pool show</code></div>
          <div><code className={CMD}>sudo basalith doctor</code></div>
          <p className="mt-1.5 mb-0">You can send a new request.</p>
        </Callout>
      );
    case "result": {
      const r = o.result;
      const cut = r.downtimeSeconds && r.downtimeSeconds > 0 ? r.downtimeSeconds : 0;
      if (r.state === "applied") {
        const what = r.before && r.after ? changes(r.before, r.after) : "";
        const how = !r.restart
          ? "Reloaded by PgBouncer without a cut."
          : cut <= 0
            ? "Postgres restarted."
            : r.held
              ? `Requests waited ${duration(cut)}, none refused.`
              : `Postgres was cut off for ${duration(cut)}.`;
        return (
          <Callout tone="ok" title="Applied">
            <p className="m-0">{what ? `${what}. ${how}` : sentence(r.message) || "Settings applied."}</p>
          </Callout>
        );
      }
      if (r.state === "refused") {
        return (
          <Callout tone="err" title="Refused, nothing changed">
            <p className="m-0">{sentence(r.message) || noReasonText}</p>
          </Callout>
        );
      }
      return (
        <Callout tone="err" title="Failed">
          <p className="m-0 whitespace-pre-wrap [overflow-wrap:anywhere]">{sentence(r.message) || noCauseText}</p>
          {cut > 0 && (
            <dl className="mt-1.5 mb-0 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-0.5 text-[12.5px]">
              <dt className="text-t3">downtime</dt>
              <dd className="m-0 text-t1">{duration(cut)}</dd>
            </dl>
          )}
        </Callout>
      );
    }
  }
}
