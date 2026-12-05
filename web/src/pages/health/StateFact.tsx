import { useState, type ReactNode } from "react";
import type { LucideIcon } from "lucide-react";
import type { StatusLevel } from "../../api-types";
import { IconTile, Pill, cn } from "../../ui";
import { TONES } from "../status/levels";

const TILE: Record<StatusLevel, "brand" | "warn" | "err"> = { ok: "brand", warning: "warn", alert: "err" };

// State box in the template of the database page boxes (Fact): icon tile
// tinted with the level, small discreet label, level as a pill, then the
// detail lines. The icon comes from the caller, chosen for its subject and
// its level. `label`: name of the region. Only a level change is announced
// (separate role="status" zone).
export default function StateFact({ label, kicker, level, title, icon: Icon, lines, list = false, action, busy, children }: {
  label: string;
  kicker: string;
  level: StatusLevel;
  title: string;
  icon: LucideIcon;
  lines: ReactNode[];
  // Lines as a list (one reason per bullet), not as paragraphs.
  list?: boolean;
  action?: ReactNode;
  busy?: boolean;
  children?: ReactNode;
}) {
  const [said, setSaid] = useState({ level, text: "" });
  if (said.level !== level) setSaid({ level, text: title });
  return (
    <section aria-label={label} aria-busy={busy} data-level={level} className="flex min-w-0 items-start gap-3.5">
      <p className="sr-only" role="status">{said.text}</p>
      <span data-verdict-icon="" aria-hidden="true">
        <IconTile icon={<Icon size={18} strokeWidth={1.6} />} tone={TILE[level]} />
      </span>
      <div className="min-w-0 flex-1">
        <div className="text-[12px] text-t2">{kicker}</div>
        <h2 className="m-0 mt-0.5 text-[15px] font-normal">
          <Pill tone={TONES[level]} className="flex w-fit">{title}</Pill>
        </h2>
        {list
          ? lines.length > 0 && (
            <ul className="mt-1 mb-0 list-disc pl-[18px] text-[13px] text-t2">
              {lines.map((l, i) => <li key={i}>{l}</li>)}
            </ul>
          )
          : lines.map((l, i) => <p key={i} className={cn("mt-1 mb-0 text-[13px] text-t2")}>{l}</p>)}
        {action && <div className="mt-2">{action}</div>}
        {children}
      </div>
    </section>
  );
}
