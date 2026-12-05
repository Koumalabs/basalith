import type { AriaRole, ReactNode } from "react";
import { CircleAlert, CircleCheck, Info, TriangleAlert } from "lucide-react";
import { cn } from "./cn";

const CALLOUT = {
  info: { box: "border-line-2 bg-surface", icon: "text-t2", Icon: Info },
  warn: { box: "border-transparent bg-warn-soft", icon: "text-warn", Icon: TriangleAlert },
  err: { box: "border-transparent bg-err-soft", icon: "text-err-text", Icon: CircleAlert },
  ok: { box: "border-transparent bg-brand-soft", icon: "text-brand", Icon: CircleCheck },
} as const;

export function Callout({
  tone,
  title,
  actions,
  role,
  className,
  children,
}: {
  tone: keyof typeof CALLOUT;
  title?: ReactNode;
  actions?: ReactNode;
  role?: AriaRole;
  className?: string;
  children?: ReactNode;
}) {
  const { box, icon, Icon } = CALLOUT[tone];
  // The stroke is added only for "info": the other tones are a soft fill.
  return (
    <div
      role={role}
      data-tone={tone}
      className={cn("flex items-start gap-2.5 rounded-md px-3 py-2.5", tone === "info" && "border", box, className)}
    >
      <Icon size={16} strokeWidth={1.7} aria-hidden="true" className={cn("mt-px shrink-0", icon)} />
      <div className="min-w-0">
        {title && <b className="block font-medium">{title}</b>}
        {/* A block: it can hold a command (CodeBlock) or a paragraph. */}
        {children && <div className="text-t2">{children}</div>}
      </div>
      {actions && <div className="ml-auto flex shrink-0 gap-1.5">{actions}</div>}
    </div>
  );
}

export function Toast({ role = "status", className, children }: { role?: AriaRole; className?: string; children: ReactNode }) {
  return (
    <div
      role={role}
      className={cn(
        "flex w-[340px] max-w-full items-center gap-2.5 rounded-md border border-line-2 bg-overlay px-3 py-2.5 shadow-pop",
        className,
      )}
    >
      <CircleCheck size={16} strokeWidth={1.7} aria-hidden="true" className="shrink-0 text-brand" />
      <span className="flex-1">{children}</span>
    </div>
  );
}

export function Skeleton({ className }: { className?: string }) {
  return (
    <div
      aria-hidden="true"
      className={cn(
        "h-3 rounded-xs bg-[linear-gradient(90deg,var(--color-surface)_0%,var(--color-surface-2)_50%,var(--color-surface)_100%)] bg-[size:200%_100%] animate-[sk_1.4s_infinite]",
        className,
      )}
    />
  );
}

export function PageError({ className, children }: { className?: string; children: ReactNode }) {
  return (
    <div
      role="alert"
      className={cn("flex items-start gap-2.5 rounded-md bg-err-soft px-3 py-2.5 text-err-text", className)}
    >
      <CircleAlert size={16} strokeWidth={1.7} aria-hidden="true" className="mt-px shrink-0" />
      <div className="min-w-0">{children}</div>
    </div>
  );
}
