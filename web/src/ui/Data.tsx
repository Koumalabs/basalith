import { Check, Copy } from "lucide-react";
import { useLayoutEffect, useRef, type HTMLAttributes, type ReactNode, type TdHTMLAttributes, type ThHTMLAttributes } from "react";
import { useCopy } from "../useCopy";
import { Button } from "./Button";
import { cn } from "./cn";

// The table scrolls inside its own box on a narrow screen: the page never does. "relative" so
// that the absolutely positioned sr-only labels of the cells are clipped by the box too.
export function Table({ className, ...rest }: HTMLAttributes<HTMLTableElement>) {
  return (
    <div className="relative max-w-full overflow-x-auto">
      <table
        className={cn(
          "w-full border-collapse [&_tbody_tr:hover_td]:bg-surface-2 [&_tbody_tr:last-child_td]:border-b-0",
          className,
        )}
        {...rest}
      />
    </div>
  );
}

type Numeric = { numeric?: boolean };

export function Th({ numeric, className, ...rest }: ThHTMLAttributes<HTMLTableCellElement> & Numeric) {
  return (
    <th
      className={cn(
        "border-b border-line px-3 py-2 text-left text-[12px] font-normal text-t3",
        numeric && "text-right tabular-nums",
        className,
      )}
      {...rest}
    />
  );
}

export function Td({ numeric, className, ...rest }: TdHTMLAttributes<HTMLTableCellElement> & Numeric) {
  return (
    <td
      className={cn("border-b border-line px-3 py-[9px] text-t1", numeric && "text-right tabular-nums", className)}
      {...rest}
    />
  );
}

export function KeyValue({
  rows,
  className,
}: {
  rows: { k: ReactNode; v: ReactNode; action?: ReactNode }[];
  className?: string;
}) {
  // Narrow screens: the label takes its own width and the value wraps
  // instead of being cut; from sm, a 140px label and an ellipsis.
  return (
    <div className={cn("grid grid-cols-[auto_minmax(0,1fr)_auto] sm:grid-cols-[140px_minmax(0,1fr)_auto] overflow-hidden rounded-md border border-line-2", className)}>
      {rows.map((r, i) => {
        const last = i === rows.length - 1;
        const cell = cn("flex items-center px-3 py-[9px]", !last && "border-b border-line");
        return (
          <div key={i} className="contents">
            <div className={cn(cell, "bg-bg-alt text-t2")}>{r.k}</div>
            {/* The cell is flex: the ellipsis goes on the inner element, readable in full on hover. */}
            <div className={cn(cell, "min-w-0 font-mono text-[12px]")}>
              <span className="min-w-0 [overflow-wrap:anywhere] sm:truncate" title={typeof r.v === "string" || typeof r.v === "number" ? String(r.v) : undefined}>
                {r.v}
              </span>
            </div>
            <div className={cell}>{r.action}</div>
          </div>
        );
      })}
    </div>
  );
}

const BAR = { neutral: "bg-t2", warn: "bg-warn", err: "bg-err" } as const;

export function ProgressBar({
  value,
  max = 100,
  tone = "neutral",
  label,
  className,
}: {
  value: number;
  max?: number;
  tone?: keyof typeof BAR;
  label?: string;
  className?: string;
}) {
  const fill = useRef<HTMLElement>(null);
  const pct = max > 0 ? Math.min(100, Math.max(0, (value / max) * 100)) : 0;
  // The CSP forbids the style attribute: the width goes through the DOM, not through JSX.
  useLayoutEffect(() => {
    if (fill.current) fill.current.style.width = `${pct}%`;
  }, [pct]);
  return (
    <div
      role="progressbar"
      aria-valuenow={value}
      aria-valuemin={0}
      aria-valuemax={max}
      aria-label={label}
      className={cn("h-1.5 overflow-hidden rounded-full bg-surface-3", className)}
    >
      <i ref={fill} className={cn("block h-full rounded-[inherit]", BAR[tone])} />
    </div>
  );
}

const COPY_LABEL = { idle: "Copy", ok: "Copied", fail: "Copy failed" } as const;

/**
 * Code block. `code` is the copied text; `children` replaces its display
 * (colored code, masked text). `copy`: false for no button, or a button
 * supplied by the caller in place of the icon button. `copyName`: what the
 * button's accessible name adds after "Copy" (a command among several).
 */
export function CodeBlock({
  code,
  lang,
  header,
  copy = true,
  copyName,
  className,
  children,
}: {
  code: string;
  lang?: string;
  header?: ReactNode;
  copy?: boolean | ReactNode;
  copyName?: string;
  className?: string;
  children?: ReactNode;
}) {
  const { state, copy: doCopy } = useCopy();
  const Icon = state === "ok" ? Check : Copy;
  const button = typeof copy !== "boolean" ? copy : copy ? (
    <Button
      icon
      size="sm"
      variant="ghost"
      copied={state === "ok"}
      aria-label={copyName ? `${COPY_LABEL[state]} ${copyName}` : COPY_LABEL[state]}
      title={COPY_LABEL[state]}
      onClick={() => void doCopy(code)}
    >
      <Icon size={14} strokeWidth={1.7} aria-hidden="true" />
    </Button>
  ) : null;
  return (
    <div
      className={cn(
        "overflow-hidden rounded-md border border-line-2 bg-bg-alt font-mono text-[12.5px] leading-[1.6]",
        className,
      )}
    >
      {header && (
        <div className="flex items-center gap-2 border-b border-line py-1.5 pr-2 pl-3.5 font-sans text-[12px] text-t2">
          {header}
          {button && <span className="ml-auto">{button}</span>}
        </div>
      )}
      {/* Without a header, the button sits to the right of the first line, in its
          own column: it never covers the code and stays on its line. */}
      <div className={cn(button && !header && "flex items-start")}>
        <pre className={cn("m-0 overflow-auto px-3.5 py-3", button && !header && "min-w-0 flex-1")}>
          <code data-lang={lang}>{children ?? code}</code>
        </pre>
        {button && !header && <div className="shrink-0 pt-[9px] pr-2 font-sans">{button}</div>}
      </div>
    </div>
  );
}
