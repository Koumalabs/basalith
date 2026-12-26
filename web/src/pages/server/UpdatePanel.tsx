import { useState, type ReactNode } from "react";
import { AlertTriangle, ArrowRight, Check, CheckCircle2, CircleArrowUp, Copy, MinusCircle } from "lucide-react";
import type { UpdatesResponse, UpdateWhy } from "../../api-types";
import { newer, runOutcome, securityLead, UPGRADE_CMD } from "../../updates";
import { useCopy } from "../../useCopy";
import { Button, cn, Pill } from "../../ui";
import CommandBlock from "./CommandBlock";
import { COMPONENT_LABELS, effects } from "./effects";
import { InstallDialog } from "./InstallDialog";
import { LostOutcome, RunOutcome, UpdateRun } from "./UpdateRun";
import type { Install } from "./useInstall";

const TONES = {
  ok: { Icon: CheckCircle2, className: "text-brand" },
  new: { Icon: CircleArrowUp, className: "text-t1" },
  warn: { Icon: AlertTriangle, className: "text-warn" },
  mute: { Icon: MinusCircle, className: "text-t3" },
} as const;

type Head = { tone: keyof typeof TONES; title: string; detail?: string };

function head(r: UpdatesResponse, available: boolean): Head {
  const b = r.state?.basalith;
  if (!b) return { tone: "mute", title: "Not checked yet", detail: "The first check follows the install or update, then one a day." };
  if (available) return { tone: b.security ? "warn" : "new", title: `Basalith ${b.latest} is available` };
  // The version in place may be the new one with half of its settings.
  if (r.install?.why === "interrupted") return { tone: "warn", title: "Basalith needs attention" };
  switch (b.status) {
    case "ok": return { tone: "ok", title: "Basalith is up to date" };
    case "warning": return { tone: "warn", title: "Basalith needs attention", detail: b.error };
    case "error": return { tone: "warn", title: "The check for a new version failed", detail: b.error };
    case "not-configured": return { tone: "mute", title: "No version source configured", detail: "This server does not know whether a new version exists." };
    case "disabled": return { tone: "mute", title: "Network check turned off", detail: "This server does not look for new versions." };
  }
  return { tone: "mute", title: "Basalith: unknown state" };
}

// Why there is no button, and what to do instead.
function whyNot(why: UpdateWhy): { text: string; cmd?: string } | undefined {
  switch (why) {
    case "unpublished": return { text: "This build is not a published version: the console cannot replace it. On the server:", cmd: UPGRADE_CMD };
    case "settings": return { text: "The settings are unreadable (/etc/basalith/basalith.conf): nothing can be installed. On the server:", cmd: "sudo basalith doctor" };
    case "network": return { text: "The network check is turned off (BASALITH_UPDATES_NETWORK=off): the console installs nothing. On the server:", cmd: UPGRADE_CMD };
    case "running": return { text: "Another Basalith command is changing the server: the update can start once it has finished." };
    case "interrupted": return { text: "An earlier update was interrupted. On the server, this puts everything back in order, then installs the update:", cmd: UPGRADE_CMD };
    case "none": return undefined;
  }
}

// The version of Basalith and its services: what is installed, what the next
// version changes and what the applications see of it, one button for all of it.
export function UpdatePanel({ r, install }: { r: UpdatesResponse; install: Install }) {
  const [asking, setAsking] = useState<string | null>(null);
  const b = r.state?.basalith;
  const available = !!b && newer(b.latest, b.installed);
  const components = r.components ?? [];

  if (install.phase === "running") {
    const run = r.run?.id === install.id ? r.run : null;
    return (
      <div data-upd-panel="">
        <UpdateRun install={install} run={run} version={run?.version || b?.latest || ""} />
      </div>
    );
  }

  const outcome = install.phase === "lost" ? null : runOutcome(r, new Date());
  const h = head(r, available);
  const { Icon, className } = TONES[h.tone];
  const offered = available && r.install?.ready === true;
  const reason = r.install?.why;
  // Said only when there is something to install, except what has to be put back
  // in order anyway. An interrupted run already gives the command.
  const shown = reason === "unpublished" || (reason === "interrupted" && !outcome) || (available && reason !== "interrupted");
  const why = shown && reason ? whyNot(reason) : undefined;
  const seen = new Map(available ? effects(components, r.poolMode).map((e) => [e.name, e]) : []);
  const installed = b?.installed || (r.build ? `${r.build} (not a published version)` : "unknown");
  const lead = securityLead(r, new Date());
  const close = () => {
    setAsking(null);
    install.forget();
  };

  return (
    <div data-upd-panel="">
      <div aria-live="polite" className="empty:hidden">
        {install.phase === "lost" && <div data-upd-outcome="" className="mx-2 mt-2"><LostOutcome /></div>}
        {outcome && <div data-upd-outcome="" className="mx-2 mt-2"><RunOutcome run={outcome} /></div>}
      </div>

      <div className="grid grid-cols-[16px_minmax(0,1fr)_auto] items-start gap-x-3 px-4 pt-3.5 pb-3 max-[720px]:grid-cols-[16px_minmax(0,1fr)]">
        <Icon data-tone={h.tone} size={16} strokeWidth={1.8} aria-hidden="true" className={cn("mt-[3px]", className)} />
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
            <h3 className="m-0 text-[15px] font-medium">{h.title}</h3>
            {available && b.security && <Pill tone="warn">security update</Pill>}
          </div>
          {h.detail && <p className="mt-0.5 mb-0 text-t2 [overflow-wrap:anywhere]">{h.detail}</p>}
          {available && b.summary && <p data-upd-sum="" className="mt-0.5 mb-0 text-t2 [overflow-wrap:anywhere]">{b.summary}</p>}
          {available && lead && <p className="mt-0.5 mb-0 text-t1 [overflow-wrap:anywhere]">{lead}</p>}
          {why && (
            <div className="mt-2">
              <p className="m-0 text-t2">{why.text}</p>
              {why.cmd && <CommandBlock cmd={why.cmd} />}
            </div>
          )}
        </div>
        {offered && (
          <Button variant="primary" onClick={() => setAsking(b.latest)} className="max-[720px]:col-start-2 max-[720px]:mt-3 max-[720px]:justify-self-start">
            {`Install ${b.latest}`}
          </Button>
        )}
      </div>

      <div className="mx-2 mb-2 rounded-sm bg-bg-alt p-3">
        <ul className="m-0 grid list-none gap-2 p-0 max-[720px]:gap-2.5">
          {b && (
            <Component label="Basalith" from={installed} to={available ? b.latest : undefined} seen={seen.get("basalith")?.short} />
          )}
          {components.map((c) => {
            const e = seen.get(c.name);
            return (
              <Component
                key={c.name}
                label={COMPONENT_LABELS[c.name]}
                from={c.installed || "unknown"}
                to={available && c.kind === "new" ? c.latest : undefined}
                rebuilt={available && c.kind === "rebuilt"}
                seen={e?.short ?? (available ? "no new version" : undefined)}
                tone={!e ? "none" : e.cut ? "cut" : "held"}
              />
            );
          })}
        </ul>
        {available && !why && reason !== "interrupted" && <OnTheServer cmd={UPGRADE_CMD} />}
      </div>

      {asking && (
        <InstallDialog
          version={asking}
          from={installed}
          components={components}
          poolMode={r.poolMode}
          busy={install.phase === "sending"}
          error={install.error}
          onClose={close}
          onInstall={() => void install.start(asking).then((ok) => ok && setAsking(null))}
        />
      )}
    </div>
  );
}

type RowProps = { label: string; from: string; to?: string; rebuilt?: boolean; seen?: string; tone?: "none" | "held" | "cut" };

function Component({ label, from, to, rebuilt, seen, tone = "held" }: RowProps) {
  return (
    <li data-upd-comp="" className="grid grid-cols-[96px_minmax(0,200px)_minmax(0,1fr)] items-baseline gap-x-3 max-[720px]:grid-cols-[96px_minmax(0,1fr)] max-[720px]:gap-y-0.5">
      <b className="font-medium text-t1">{label}</b>
      <span className="font-mono text-[12.5px] [overflow-wrap:anywhere] tabular-nums">
        <span className={to ? "text-t3" : "text-t2"}>{from}</span>
        {to && (
          <>
            <ArrowRight size={12} strokeWidth={1.8} aria-hidden="true" className="mx-1.5 inline align-[-1px] text-t3" />
            <span className="sr-only"> to </span>
            <span className="text-t1">{to}</span>
          </>
        )}
        {rebuilt && <span className="ml-1.5 font-sans text-[13px] text-t2"> rebuilt</span>}
      </span>
      {seen && <Seen tone={tone}>{seen}</Seen>}
    </li>
  );
}

// Lost connections are the only effect that stands out.
function Seen({ tone, children }: { tone: "none" | "held" | "cut"; children: ReactNode }) {
  return <span className={cn("max-[720px]:col-start-2", tone === "cut" ? "text-warn" : tone === "none" ? "text-t3" : "text-t2")}>{children}</span>;
}

// The same update without the console.
function OnTheServer({ cmd }: { cmd: string }) {
  const { state, copy } = useCopy();
  const Icon = state === "ok" ? Check : Copy;
  const label = { idle: "Copy", ok: "Copied", fail: "Copy failed" }[state];
  return (
    <p className="mt-2.5 mb-0 flex flex-wrap items-center gap-x-1.5 text-[12px] text-t3">
      Or on the server:
      <span className="inline-flex items-center gap-x-1 whitespace-nowrap">
        <code className="font-mono text-t2">{cmd}</code>
        <Button icon size="sm" variant="ghost" copied={state === "ok"} aria-label={`${label} ${cmd}`} title={label} onClick={() => void copy(cmd)}>
          <Icon size={13} strokeWidth={1.7} aria-hidden="true" />
        </Button>
      </span>
    </p>
  );
}

