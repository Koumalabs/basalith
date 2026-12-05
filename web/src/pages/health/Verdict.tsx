import { useState, type ReactNode } from "react";
import { Check, OctagonAlert, Snail, TriangleAlert } from "lucide-react";
import type { StatusLevel } from "../../api-types";
import { Dot, cn } from "../../ui";
import { TONES } from "../status/levels";

// Flat tint of each level (soft background, outline of the same family); the
// icon tile stays on the surface, the icon takes the color of the level.
const TINT: Record<StatusLevel, { box: string; tile: string }> = {
  ok: { box: "border-brand-line bg-brand-soft", tile: "border-brand-line text-brand" },
  warning: { box: "border-warn-line bg-warn-soft", tile: "border-warn-line text-warn" },
  alert: { box: "border-err-line bg-err-soft", tile: "border-err-line text-err-text" },
};

// Verdict at the top of the page, flat-tinted with its level. `slow`: slowness
// icon in place of the alert. `action`: at most one main button.
// `children`: placed under the lines (detailed list, Server page).
// `label`: name of the region, when a page has two.
// Only a level change is announced (separate role="status" zone): a refresh
// that changes a figure says nothing.
export default function Verdict({ level, title, lines, action, slow = false, busy, list = false, label = "Verdict", children }: {
  level: StatusLevel;
  title: string;
  lines: ReactNode[];
  action?: ReactNode;
  slow?: boolean;
  busy?: boolean;
  // Lines as a list (one reason per bullet), not as paragraphs.
  list?: boolean;
  label?: string;
  children?: ReactNode;
}) {
  const Icon = level === "ok" ? Check : slow ? Snail : level === "alert" ? OctagonAlert : TriangleAlert;
  const [said, setSaid] = useState({ level, text: "" });
  if (said.level !== level) setSaid({ level, text: title });
  const tint = TINT[level];
  return (
    <section
      aria-label={label}
      aria-busy={busy}
      data-level={level}
      className={cn("flex items-center gap-4 rounded-md border px-[22px] py-5 max-[720px]:flex-wrap", tint.box)}
    >
      <p className="sr-only" role="status">{said.text}</p>
      <span
        data-verdict-icon=""
        aria-hidden="true"
        className={cn("grid size-10 flex-none place-items-center rounded-md border bg-surface", tint.tile)}
      >
        <Icon size={20} strokeWidth={1.8} />
      </span>
      <div className="min-w-0">
        <h2 className="m-0 text-[22px] font-semibold tracking-[-.02em]">{title}</h2>
        {list
          ? lines.length > 0 && (
            <ul className="mt-1.5 mb-0 list-disc pl-[18px] text-[14px] text-t2">
              {lines.map((l, i) => <li key={i}>{l}</li>)}
            </ul>
          )
          : lines.map((l, i) => <p key={i} className="mt-1 mb-0 text-[14px] text-t2 [&_b]:font-medium [&_b]:text-t1">{l}</p>)}
        {children}
      </div>
      {action && <div className="ml-auto flex-none max-[720px]:ml-14">{action}</div>}
    </section>
  );
}

// Tint of the verdict line: soft background of the level, level written in its color.
const LINE: Record<StatusLevel, { box: string; ink: string }> = {
  ok: { box: "bg-brand-soft", ink: "text-brand" },
  warning: { box: "bg-warn-soft", ink: "text-warn" },
  alert: { box: "bg-err-soft", ink: "text-err-text" },
};

// Verdict in one line (Health page of a database): level dot, level, likely
// cause, then at most one link to the section of the cause.
// Like Verdict, only a level change is announced (separate role="status"
// zone): a refresh that changes the text says nothing.
export function VerdictLine({ level, title, text, action, label = "Verdict" }: {
  level: StatusLevel;
  title: string;
  text?: ReactNode;
  action?: ReactNode;
  label?: string;
}) {
  const [said, setSaid] = useState({ level, text: "" });
  if (said.level !== level) setSaid({ level, text: title });
  const tint = LINE[level];
  return (
    <section
      aria-label={label}
      data-level={level}
      className={cn("flex items-center gap-2.5 rounded-md px-3 py-1.5 text-[13px] max-[720px]:flex-wrap", tint.box)}
    >
      <p className="sr-only" role="status">{said.text}</p>
      <Dot tone={TONES[level]} />
      <b className={cn("flex-none font-medium", tint.ink)}>{title}</b>
      {text && <span className="min-w-0 text-t2 [&_b]:font-medium [&_b]:text-t1">{text}</span>}
      {action && <span className="ml-auto flex-none">{action}</span>}
    </section>
  );
}
