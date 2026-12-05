import { Check } from "lucide-react";
import { cn } from "./cn";

// Steps of a flow: done (check), current (aria-current), upcoming.
// The state is also spelled out for screen readers: never color alone.
export function Steps({
  steps,
  current,
  className,
  "aria-label": ariaLabel,
}: {
  steps: string[];
  current: number;
  className?: string;
  "aria-label"?: string;
}) {
  return (
    <ol aria-label={ariaLabel} className={cn("m-0 flex list-none flex-wrap items-center gap-2.5 p-0 max-[480px]:gap-1.5", className)}>
      {steps.map((s, i) => {
        const done = i < current;
        const on = i === current;
        return (
          <li
            key={s}
            aria-current={on ? "step" : undefined}
            className={cn(
              // Under 480 px, shorter rules: the three steps hold on one line.
              "flex items-center gap-2 text-t3 not-first:before:h-px not-first:before:w-7 not-first:before:bg-line-3 not-first:before:content-[''] max-[480px]:gap-1.5 max-[480px]:not-first:before:w-3",
              on && "text-t1",
              done && "text-t2",
            )}
          >
            <b
              aria-hidden="true"
              className={cn(
                "grid size-[22px] place-items-center rounded-full border border-line-3 text-[11px] font-medium",
                on && "border-t3 bg-surface-3",
                done && "border-transparent bg-brand-soft text-brand",
              )}
            >
              {done ? <Check size={12} /> : i + 1}
            </b>
            <span>{s}</span>
            {(on || done) && <span className="sr-only">{on ? " (current)" : " (done)"}</span>}
          </li>
        );
      })}
    </ol>
  );
}
