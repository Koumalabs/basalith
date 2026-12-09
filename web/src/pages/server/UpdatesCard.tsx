import { useState, type ReactNode } from "react";
import { AlertTriangle, CheckCircle2, Info, MinusCircle } from "lucide-react";
import { api, ApiError } from "../../api";
import type { UpdateAttempt, UpdatesResponse, UpdatesState } from "../../api-types";
import {
  formatDowntime, dayLabel, whenLabel, newer, parseUpdates, REBOOT_WARN_MS, securityLine, ubuntuLine,
  UPDATES_ANCHOR, UPDATES_PATH, UPGRADE_CMD,
} from "../../updates";
import { useVisiblePoll } from "../../useVisiblePoll";
import { Label, cn } from "../../ui";
import Card from "./Card";
import CommandBlock from "./CommandBlock";

// Same pace as the page inventory, tab visible only: no polling faster than
// the rest of the console. The file changes a few times a day at most.
const POLL_MS = 60_000;

type Tone = "ok" | "warn" | "mute";
const ICONS = { ok: CheckCircle2, warn: AlertTriangle, mute: MinusCircle, info: Info } as const;

type Line = { label: string; tone: Tone | "info"; status: string; detail?: ReactNode };
// The state is read from the icon and the text: no border, stroke, shadow or outline.
const TONE_TEXT = { ok: "text-brand", warn: "text-warn", mute: "text-t3", info: "text-t1" } as const;
const SECT = "mx-2 mb-2 rounded-sm bg-bg-alt p-3 empty:hidden";
const EMPTY = "m-0 px-4 py-3 text-t2";

const RESULTS: Record<UpdateAttempt["result"], string> = {
  installed: "installed",
  failed: "failed",
  blocked: "blocked",
  restarted: "restart started",
  announced: "install it yourself",
};

function basalithLine(s: UpdatesState, build?: string): Line {
  const b = s.basalith;
  const installed = b.installed || (build ? `${build} (not a published version)` : "unknown");
  const detail = `Installed: ${installed}${b.latest ? ` · available: ${b.latest}` : ""}`;
  const withErr = b.error ? <>{detail}<br />{b.error}</> : detail;
  switch (b.status) {
    case "warning":
      return { label: "Basalith", tone: "warn", status: b.security ? "security update available" : "needs attention", detail: withErr };
    case "ok":
      return newer(b.latest, b.installed)
        ? { label: "Basalith", tone: "info", status: `${b.latest} available`, detail }
        : { label: "Basalith", tone: "ok", status: "up to date", detail };
    case "error":
      return { label: "Basalith", tone: "warn", status: "check failed", detail: withErr };
    case "not-configured":
      return { label: "Basalith", tone: "mute", status: "no version source configured", detail };
    case "disabled":
      return { label: "Basalith", tone: "mute", status: "network check turned off", detail };
  }
  return { label: "Basalith", tone: "mute", status: "unknown state", detail };
}

function postgresLine(s: UpdatesState): Line {
  const p = s.postgres;
  const versions = `Bundled: ${p.embedded || "unknown"}${p.upstream ? ` · latest minor: ${p.upstream}` : ""}`;
  const detail = p.detail ? <>{versions}<br />{p.detail}</> : versions;
  switch (p.status) {
    case "ok": return { label: "Postgres", tone: "ok", status: "up to date", detail };
    case "warning": return { label: "Postgres", tone: "warn", status: "needs attention", detail };
    case "error": return { label: "Postgres", tone: "warn", status: "check failed", detail };
    case "disabled": return { label: "Postgres", tone: "mute", status: "network check turned off", detail };
    case "not-configured": return { label: "Postgres", tone: "mute", status: "no version source configured", detail };
  }
  return { label: "Postgres", tone: "mute", status: "unknown state", detail };
}

function rebootLine(s: UpdatesState, now: Date): Line {
  const r = s.reboot;
  if (!r.required) return { label: "Restart", tone: "ok", status: "none requested" };
  const since = r.since && !Number.isNaN(Date.parse(r.since)) ? r.since : undefined;
  const old = since !== undefined && now.getTime() - Date.parse(since) > REBOOT_WARN_MS;
  const pkgs = r.packages ?? [];
  return {
    label: "Restart",
    tone: old ? "warn" : "info",
    status: since ? `requested since ${dayLabel(since, now)}` : "requested",
    detail: pkgs.length > 0 ? `Requested by: ${pkgs.slice(0, 5).join(", ")}${pkgs.length > 5 ? "…" : ""}` : undefined,
  };
}

function ubuntuRow(s: UpdatesState, now: Date): Line {
  const u = s.ubuntu;
  const blocked = ubuntuLine(s, now);
  if (blocked) return { label: "Ubuntu fixes", tone: "warn", status: "blocked", detail: <>{blocked.text} <code>{blocked.cmd}</code></> };
  switch (u.status) {
    case "ok": {
      const n = u.securityPending;
      return { label: "Ubuntu fixes", tone: "ok", status: "installed on their own by unattended-upgrades", detail: n > 0 ? `${n} waiting for the next run` : undefined };
    }
    case "error": return { label: "Ubuntu fixes", tone: "warn", status: "fix count unreadable" };
  }
  return { label: "Ubuntu fixes", tone: "mute", status: "unknown state" };
}

// Automatic restart: shown, never changed from here (the owner runs the command).
function restartRow(r: UpdatesResponse): Line {
  if (r.settingsUnreadable) return { label: "Automatic restart", tone: "mute", status: "unknown (settings unreadable)" };
  if (r.autoReboot !== true)
    return { label: "Automatic restart", tone: "mute", status: "Off", detail: "Basalith never restarts the server by itself: you restart it." };
  // Allowed, but the nightly run that restarts is off (module or network check).
  if (!r.auto)
    return { label: "Automatic restart", tone: "mute", status: "On", detail: "Allowed, but automatic updates are off: nothing restarts the server." };
  return { label: "Automatic restart", tone: "info", status: "On", detail: "Basalith restarts the server at night when Ubuntu asks for it." };
}

function Row({ l, checkedAt, now }: { l: Line; checkedAt?: string; now: Date }) {
  const Icon = ICONS[l.tone];
  return (
    <li data-upd-row="" className="grid grid-cols-[16px_minmax(0,1fr)_auto] items-start gap-3 px-4 py-2.5 max-[720px]:grid-cols-[16px_minmax(0,1fr)]">
      <Icon data-tone={l.tone} className={cn("mt-0.5", TONE_TEXT[l.tone])} size={16} strokeWidth={1.8} aria-hidden="true" />
      <div>
        <b className="mr-2 text-[14px] font-medium">{l.label}</b> <span className={TONE_TEXT[l.tone]}>{l.status}</span>
        {l.detail && <span className="mt-0.5 block text-t2 [overflow-wrap:anywhere] [&_code]:font-mono [&_code]:text-[12px] [&_code]:text-t1">{l.detail}</span>}
      </div>
      {checkedAt && <time className="text-[12px] whitespace-nowrap text-t3 tabular-nums max-[720px]:col-start-2" dateTime={checkedAt}>{whenLabel(checkedAt, now)}</time>}
    </li>
  );
}

function Body({ r }: { r: UpdatesResponse }) {
  const now = new Date();
  const s = r.state;
  const b = s?.basalith;
  const sec = s ? securityLine(r, now) : null;
  const normal = b && !b.security && b.status === "ok" && newer(b.latest, b.installed);
  return (
    <div data-upd-body="">
      {s ? (
        <ul data-upd-rows="" className="m-0 list-none px-0 py-1">
          {[basalithLine(s, r.build), postgresLine(s), rebootLine(s, now), ubuntuRow(s, now)].map((l) => (
            <Row key={l.label} l={l} checkedAt={s.checkedAt} now={now} />
          ))}
        </ul>
      ) : (
        <p className={EMPTY}>Not checked yet: the first check follows the install or update, then one a day.</p>
      )}

      <ul data-upd-rows="" className="m-0 list-none px-0 py-1">
        <Row l={restartRow(r)} checkedAt={s?.checkedAt} now={now} />
      </ul>

      {/* Summary and actions: 10 px between them. */}
      <div data-upd-sect="" className={cn(SECT, "flex flex-col gap-2.5")}>
        {b?.latest && b.summary && (
          <p data-upd-sum="" className="text-t2 [overflow-wrap:anywhere]"><Label className="mr-2 inline">{`Basalith ${b.latest}`}</Label>{b.summary}</p>
        )}
        {sec && (
          <div>
            <p className="text-t1">{`${sec.title}. ${sec.text}`}</p>
            {sec.cmd && <CommandBlock cmd={sec.cmd} />}
          </div>
        )}
        {normal && (
          <div>
            <p className="text-t1">{`Basalith ${b.latest} is available (no security fix). To install it:`}</p>
            <CommandBlock cmd={UPGRADE_CMD} />
          </div>
        )}
      </div>

      <div data-upd-sect="" className={SECT}>
        <Label as="h3" className="mt-0 mb-1.5">Schedule</Label>
        {!r.settingsUnreadable && (
          <div className="mb-2.5">
            <p className="text-t2">{r.autoReboot ? "Automatic restart is on. To turn it off:" : "Automatic restart is off. To allow it:"}</p>
            <CommandBlock cmd={`sudo basalith updates auto-reboot ${r.autoReboot ? "off" : "on"}`} />
          </div>
        )}
        {r.settingsUnreadable ? (
          <p className="text-t2">Settings unreadable (/etc/basalith/basalith.conf): the console cannot tell whether security updates install on their own. Look at sudo basalith doctor.</p>
        ) : r.auto ? (
          <>
            <p className="text-t2">{`Security updates install on their own every night at ${r.hour} (server time). To stop installing them on their own:`}</p>
            <CommandBlock cmd="sudo basalith module disable updates" />
          </>
        ) : !r.network ? (
          <p className="text-t2">Network check turned off (BASALITH_UPDATES_NETWORK=off): nothing installs on its own.</p>
        ) : (
          <>
            <p className="text-t2">{`Security updates do not install on their own. To install them every night at ${r.hour} (server time):`}</p>
            <CommandBlock cmd="sudo basalith module enable updates" />
          </>
        )}
      </div>

      <div data-upd-sect="" className={SECT}>
        <Label as="h3" className="mt-0 mb-1.5">Latest attempts</Label>
        {r.attemptsUnreadable ? (
          <p className="text-t3">Attempt history unreadable: it will be rewritten on the next automatic run.</p>
        ) : r.attempts.length === 0 ? (
          <p className="text-t3">No automatic attempt yet.</p>
        ) : (
          <ul data-upd-hist="" className="m-0 grid list-none gap-1.5 p-0">
            {r.attempts.slice(0, 10).map((a, i) => (
              <li key={`${a.at}-${i}`} className="grid grid-cols-[120px_150px_minmax(0,1fr)] items-baseline gap-3 max-[720px]:grid-cols-1 max-[720px]:gap-0">
                <time className="whitespace-nowrap text-t3 tabular-nums" dateTime={a.at}>{whenLabel(a.at, now)}</time>
                <span className="font-medium text-t1">{RESULTS[a.result]}</span>
                <span className="text-t2 [overflow-wrap:anywhere]">
                  {[a.version, a.reason, a.downtimeSeconds ? `${a.held ? "requests waited" : "downtime:"} ${formatDowntime(a.downtimeSeconds)}` : ""].filter(Boolean).join(" · ")}
                </span>
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  );
}

// UpdatesCard: card of the Server Updates page (/server/updates, target of
// the "Details" link of the banner): each check with its state and date,
// versions, summary, slot, latest attempts, and the command to run when you
// must act by hand.
export default function UpdatesCard() {
  const [r, setR] = useState<UpdatesResponse | null>(null);
  const [err, setErr] = useState<string | null>(null);

  useVisiblePoll(async (signal, poll) => {
    try {
      const x = await api.get<unknown>(UPDATES_PATH, { signal, poll });
      if (signal.aborted) return;
      const parsed = parseUpdates(x);
      setR(parsed);
      setErr(parsed ? null : "unexpected response.");
    } catch (e) {
      if (signal.aborted) return;
      setErr(e instanceof ApiError ? e.message : "unexpected error.");
    }
  }, "server-updates", true, POLL_MS);

  const aside = r?.state?.checkedAt ? `checked ${whenLabel(r.state.checkedAt, new Date())}` : undefined;
  return (
    <Card id={UPDATES_ANCHOR} title="Updates" aside={aside}>
      {err && !r && <div data-upd-body=""><p className={EMPTY}>{`Could not read: ${err}`}</p></div>}
      {err && r && <p className={EMPTY}>{`Last read failed: ${err}`}</p>}
      {r && <Body r={r} />}
    </Card>
  );
}
