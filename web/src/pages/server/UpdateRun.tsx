import { useEffect, useRef, useState } from "react";
import { Check, Circle, TriangleAlert } from "lucide-react";
import type { UpdateRun as Run, UpdateStep } from "../../api-types";
import { formatDowntime, UPGRADE_CMD } from "../../updates";
import { Callout, cn, Spinner } from "../../ui";
import CommandBlock from "./CommandBlock";
import type { Install } from "./useInstall";

const REQUEST_LOG_CMD = "sudo journalctl -u basalith-updates-request";
// The console is back in a few seconds. Beyond this, the page says where to look.
const DOWN_MS = 120_000;

type Stage = { key: UpdateStep; todo: string; doing: string; done: string };
const STAGES: Stage[] = [
  { key: "prepare", todo: "Download and check the version", doing: "Downloading the version and checking its signature", done: "Version downloaded, signature checked" },
  { key: "backup", todo: "Back up all databases", doing: "Backing up all databases", done: "All databases backed up" },
  { key: "install", todo: "Install", doing: "Installing, services that change restart now", done: "Installed" },
  { key: "verify", todo: "Check that everything works", doing: "Checking that everything works", done: "Everything works" },
];

type Mark = "done" | "doing" | "todo" | "failed";
type Line = { key: string; mark: Mark; text: string };

function lines(step: UpdateStep, from: string): Line[] {
  if (step === "rollback") {
    return [
      ...STAGES.slice(0, 2).map((s): Line => ({ key: s.key, mark: "done", text: s.done })),
      { key: "install", mark: "failed", text: "The new version did not pass its checks" },
      { key: "rollback", mark: "doing", text: `Putting ${from ? `Basalith ${from}` : "the previous version"} back` },
    ];
  }
  const at = STAGES.findIndex((s) => s.key === step);
  return STAGES.map((s, i) => {
    const mark = i < at ? "done" : i === at ? "doing" : "todo";
    return { key: s.key, mark, text: s[mark] };
  });
}

function useNow(everyMs: number): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), everyMs);
    return () => clearInterval(t);
  }, [everyMs]);
  return now;
}

// An update in progress: what it does, since when. The console restarts on the
// way: said as such, never as an error.
export function UpdateRun({ install, run, version }: { install: Install; run: Run | null; version: string }) {
  const now = useNow(1000);
  const list = lines(run?.step ?? "prepare", run?.from ?? "");
  const down = install.downSince !== null;
  const stuck = install.downSince !== null && now - install.downSince >= DOWN_MS;
  const back = run?.step === "rollback";
  const title = useRef<HTMLHeadingElement>(null);
  // The button that had the focus is gone.
  useEffect(() => {
    if (document.activeElement === document.body) title.current?.focus({ preventScroll: true });
  }, []);
  return (
    <>
      <div className="grid grid-cols-[16px_minmax(0,1fr)_auto] items-start gap-3 px-4 pt-3.5 pb-3">
        <span className="mt-[3px] text-t2"><Spinner size={16} /></span>
        <div className="min-w-0">
          <h3 ref={title} tabIndex={-1} className="m-0 text-[15px] font-medium outline-none">
            {back ? `Going back to ${run.from ? `Basalith ${run.from}` : "the previous version"}` : `Installing Basalith ${version}`}
          </h3>
          <p className="mt-0.5 mb-0 text-t2">
            {down ? "The console is restarting: this page waits for it." : "You can leave this page, the update goes on."}
          </p>
          {stuck && (
            <div className="mt-2">
              <p className="m-0 text-t2">It takes longer than expected. Look at it on the server:</p>
              <CommandBlock cmd="sudo basalith status" />
            </div>
          )}
        </div>
        <span className="text-[12px] whitespace-nowrap text-t3 tabular-nums">
          <span className="sr-only">Elapsed: </span>{formatDowntime(Math.floor((now - install.began) / 1000))}
        </span>
      </div>
      <ol aria-label="Steps of the update" className="mx-2 mt-0 mb-2 flex list-none flex-col gap-2 rounded-sm bg-bg-alt p-3">
        {list.map((l) => (
          <li
            key={l.key}
            aria-current={l.mark === "doing" ? "step" : undefined}
            className={cn("flex items-center gap-2.5", l.mark === "todo" && "text-t3", l.mark === "done" && "text-t2", l.mark === "doing" && "font-medium text-t1", l.mark === "failed" && "text-warn")}
          >
            <StageIcon mark={l.mark} />
            {l.text}
            {l.mark === "done" && <span className="sr-only"> (done)</span>}
          </li>
        ))}
      </ol>
      <p aria-live="polite" className="sr-only">{down ? "The console is restarting" : list.find((l) => l.mark === "doing")?.text}</p>
    </>
  );
}

function StageIcon({ mark }: { mark: Mark }) {
  switch (mark) {
    case "done": return <Check size={14} strokeWidth={2} aria-hidden="true" className="shrink-0 text-brand" />;
    case "failed": return <TriangleAlert size={14} strokeWidth={1.8} aria-hidden="true" className="shrink-0" />;
    case "doing": return <Spinner />;
    case "todo": return <Circle size={14} strokeWidth={1.6} aria-hidden="true" className="shrink-0 text-t4" />;
  }
}

const sentence = (s: string) => (/[.!?]$/.test(s) ? s : `${s}.`);

function installedText(r: Run): string {
  const out: string[] = [];
  if (r.downtimeSeconds) out.push(r.held ? `Requests waited ${formatDowntime(r.downtimeSeconds)}, none was refused.` : `Downtime: ${formatDowntime(r.downtimeSeconds)}.`);
  if (r.cache === "kept") out.push("The cache keys were kept.");
  if (r.cache === "emptied") out.push(sentence(`The cache was emptied${r.cacheWhy ? `: ${r.cacheWhy}` : ""}`));
  return out.length > 0 ? out.join(" ") : "No downtime was measured.";
}

// The result of the last update started from the console.
export function RunOutcome({ run: r }: { run: Run }) {
  const name = `Basalith ${r.version}`.trim();
  // The title already says it.
  const why = (r.message ?? "").replace(/\s*Nothing was changed\.$/i, "");
  const text = why && <p className="m-0 [overflow-wrap:anywhere]">{why}</p>;
  switch (r.state) {
    case "running":
      return null;
    case "installed":
      return <Callout tone="ok" title={`${name} is installed`}>{installedText(r)}</Callout>;
    case "refused":
      return <Callout tone="warn" title={`${name} was not installed: nothing was changed`}>{text}</Callout>;
    case "failed":
      return r.inconsistent ? (
        <Callout tone="err" title="The update failed, and the previous version could not be put back">
          {text}
          <CommandBlock cmd="sudo basalith doctor" />
        </Callout>
      ) : (
        <Callout tone="err" title={`${name} was not installed: the previous version was put back`}>{text}</Callout>
      );
    case "interrupted":
      return (
        <Callout tone="warn" title="The update was interrupted">
          <p className="m-0">It stopped before its end. On the server, this puts everything back in order, then installs the update:</p>
          <CommandBlock cmd={UPGRADE_CMD} />
        </Callout>
      );
  }
}

export function LostOutcome() {
  return (
    <Callout tone="err" title="No answer from the server, nothing was done">
      <p className="m-0">The log of the server says why:</p>
      <CommandBlock cmd={REQUEST_LOG_CMD} />
    </Callout>
  );
}
