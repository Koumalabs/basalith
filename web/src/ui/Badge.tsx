import type { ReactNode } from "react";
import { cn } from "./cn";

// Values taken from the "Badges" section of systeme-design-v2.html.
const TAG: Record<"neutral" | "new" | "prod", string> = {
  neutral: "border-line-3 text-t2",
  new: "border-brand-line bg-brand-soft text-brand rounded-full",
  prod: "border-warn-line bg-warn-soft text-warn rounded-full",
};

export function Tag({
  tone = "neutral",
  round,
  className,
  children,
}: {
  tone?: "neutral" | "new" | "prod";
  round?: boolean;
  className?: string;
  children: ReactNode;
}) {
  return (
    <span
      className={cn(
        "inline-flex h-[18px] items-center rounded-sm border px-1.5 text-[11px] leading-none font-medium",
        TAG[tone],
        round && "rounded-full",
        className,
      )}
    >
      {children}
    </span>
  );
}

const PILL = {
  ok: "bg-brand-soft text-brand",
  warn: "bg-warn-soft text-warn",
  err: "bg-err-soft text-err-text",
  mute: "bg-surface-2 text-t3",
} as const;

export function Pill({ tone, className, children }: { tone: keyof typeof PILL; className?: string; children: ReactNode }) {
  return (
    <span
      data-tone={tone}
      className={cn(
        "inline-flex h-[22px] items-center gap-1.5 rounded-full px-2 text-[12px] font-medium",
        PILL[tone],
        className,
      )}
    >
      {tone !== "mute" && <i aria-hidden="true" className="size-1.5 rounded-full bg-current" />}
      {children}
    </span>
  );
}

const DOT = { ok: "bg-brand", warn: "bg-warn", err: "bg-err", off: "bg-t4" } as const;

export function Dot({ tone, label, className }: { tone: keyof typeof DOT; label?: string; className?: string }) {
  const a11y = label ? { role: "img", "aria-label": label } : { "aria-hidden": true as const };
  return <span {...a11y} data-tone={tone} className={cn("inline-block size-[7px] shrink-0 rounded-full", DOT[tone], className)} />;
}

export function Count({ className, children }: { className?: string; children: ReactNode }) {
  return (
    <span
      className={cn(
        "inline-grid h-[18px] min-w-[18px] place-items-center rounded-full bg-surface-3 px-[5px] text-[11px] text-t2 tabular-nums",
        className,
      )}
    >
      {children}
    </span>
  );
}

export function Kbd({ className, children }: { className?: string; children: ReactNode }) {
  return (
    <kbd
      className={cn(
        "inline-grid h-5 min-w-5 place-items-center rounded-xs border border-line-2 bg-surface px-[5px] font-mono text-[11px] text-t2",
        className,
      )}
    >
      {children}
    </kbd>
  );
}
