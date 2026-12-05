import { useLayoutEffect, useRef, type ReactNode } from "react";
import { cn } from "../ui";
import { LOCALE } from "../format";

// Rounded top of the value axis: 2, 4, 6, 8 or 10 times a power
// of 10. The middle (the half) stays a round number: 1, 2, 3, 4 or 5 times.
export function niceTop(v: number): number {
  if (!(v > 0)) return 2;
  const e = 10 ** Math.floor(Math.log10(v));
  const f = v / e;
  const k = [2, 4, 6, 8, 10].find((s) => s >= f - 1e-9) ?? 10;
  return k * e;
}

// Exact tick: the decimals follow the step (half the top),
// en-US thousands separator and decimal point. In ms, from a step
// of one second, the axis switches to seconds ("20 s", "10 s").
export function tick(v: number, step: number, unit: string): string {
  if (v === 0) return "0";
  let value = v;
  let u = unit;
  let s = step;
  if (unit === "ms" && step >= 1000) {
    value = v / 1000;
    s = step / 1000;
    u = "s";
  }
  const d = Math.max(0, -Math.floor(Math.log10(s) + 1e-9));
  const text = value.toLocaleString(LOCALE, { minimumFractionDigits: 0, maximumFractionDigits: d });
  if (!u) return text;
  return u === "%" ? `${text}%` : `${text} ${u}`;
}

// Time in the browser's time zone: "23:05".
export function clockLabel(iso: string): string {
  const d = new Date(iso);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// Four time marks, evenly spaced among the slices (fewer
// if there are fewer slices).
export function timeTicks(n: number): number[] {
  if (n <= 0) return [];
  const idx = [0, 1, 2, 3].map((k) => Math.round((k * (n - 1)) / 3));
  return [...new Set(idx)];
}

const TICK = "text-[10px] leading-[10px] text-t3 tabular-nums whitespace-nowrap";

// Time mark placed at `at` (fraction of the width): the CSP forbids
// the style attribute, the position goes through the DOM.
function TimeTick({ at, label, align }: { at: number; label: string; align: "start" | "mid" | "end" }) {
  const el = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    if (el.current) el.current.style.left = `${at * 100}%`;
  }, [at]);
  const shift = align === "start" ? "" : align === "end" ? "-translate-x-full" : "-translate-x-1/2";
  return <span ref={el} data-time-tick="" className={cn("absolute top-0", TICK, shift)}>{label}</span>;
}

// Axes around an SVG plot: the labels are HTML, outside the SVG, so they
// are not distorted by its stretching (preserveAspectRatio="none").
// On the left: 0, middle and top; below: the times of the slices.
// `at(i)` gives the horizontal position (0 to 1) of slice i.
export function Axes({ top, unit, starts, at, children }: {
  top: number;
  unit: string;
  starts: string[];
  at: (i: number) => number;
  children: ReactNode;
}) {
  const ticks = timeTicks(starts.length);
  return (
    <div data-axes="" className="grid min-w-0 grid-cols-[3.25rem_minmax(0,1fr)] gap-x-2 gap-y-1.5">
      <div aria-hidden="true" className="-my-[5px] flex flex-col justify-between text-right">
        {[top, top / 2, 0].map((v, i) => <span key={i} data-value-tick="" className={TICK}>{tick(v, top / 2, unit)}</span>)}
      </div>
      <div className="min-w-0">{children}</div>
      {ticks.length > 0 && (
        <div aria-hidden="true" className="relative col-start-2 h-[10px]">
          {ticks.map((i, k) => (
            <TimeTick
              key={i}
              at={at(i)}
              label={clockLabel(starts[i])}
              align={ticks.length === 1 ? "mid" : k === 0 ? "start" : k === ticks.length - 1 ? "end" : "mid"}
            />
          ))}
        </div>
      )}
    </div>
  );
}

// Value grid lines: top and middle (the base is the axis).
export const GRID_PROPS = {
  stroke: "var(--color-line-2)",
  strokeWidth: 1,
  vectorEffect: "non-scaling-stroke",
} as const;
