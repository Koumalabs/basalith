import { useRef } from "react";
import type { KeyboardEvent, PointerEvent, RefObject } from "react";
import { clampSplit, SPLIT_DEFAULT, SPLIT_MAX, SPLIT_MIN, SPLIT_STEP } from "./workspace";

// Split classes, one per allowed proportion (20% to 80% for the editor, 5% steps):
// no inline style (CSP), and Tailwind only generates classes written in full.
// Under 721 px, editor and pane stack: these classes do not apply.
export const SPLIT_ROWS: Record<number, string> = {
  20: "min-[721px]:grid-rows-[minmax(0,20fr)_6px_minmax(0,80fr)]",
  25: "min-[721px]:grid-rows-[minmax(0,25fr)_6px_minmax(0,75fr)]",
  30: "min-[721px]:grid-rows-[minmax(0,30fr)_6px_minmax(0,70fr)]",
  35: "min-[721px]:grid-rows-[minmax(0,35fr)_6px_minmax(0,65fr)]",
  40: "min-[721px]:grid-rows-[minmax(0,40fr)_6px_minmax(0,60fr)]",
  45: "min-[721px]:grid-rows-[minmax(0,45fr)_6px_minmax(0,55fr)]",
  50: "min-[721px]:grid-rows-[minmax(0,50fr)_6px_minmax(0,50fr)]",
  55: "min-[721px]:grid-rows-[minmax(0,55fr)_6px_minmax(0,45fr)]",
  60: "min-[721px]:grid-rows-[minmax(0,60fr)_6px_minmax(0,40fr)]",
  65: "min-[721px]:grid-rows-[minmax(0,65fr)_6px_minmax(0,35fr)]",
  70: "min-[721px]:grid-rows-[minmax(0,70fr)_6px_minmax(0,30fr)]",
  75: "min-[721px]:grid-rows-[minmax(0,75fr)_6px_minmax(0,25fr)]",
  80: "min-[721px]:grid-rows-[minmax(0,80fr)_6px_minmax(0,20fr)]",
};

type Props = {
  value: number;
  // During the gesture: the value follows; at the end (release, key, double-click): commit.
  onChange: (n: number, commit: boolean) => void;
  // The split container, whose height gives the percentages.
  container: RefObject<HTMLElement | null>;
};

// Handle between the editor and the bottom pane (mockup .split): drag, up and
// down arrows, double-click to go back to half.
export default function Splitter({ value, onChange, container }: Props) {
  const drag = useRef<number | null>(null);
  const at = (clientY: number) => {
    const r = container.current?.getBoundingClientRect();
    if (!r || r.height <= 0) return value;
    return clampSplit(((clientY - r.top) / r.height) * 100);
  };
  const down = (e: PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    e.preventDefault();
    drag.current = e.pointerId;
    e.currentTarget.setPointerCapture?.(e.pointerId);
  };
  const move = (e: PointerEvent<HTMLDivElement>) => {
    if (drag.current === null) return;
    const n = at(e.clientY);
    if (n !== value) onChange(n, false);
  };
  const up = (e: PointerEvent<HTMLDivElement>) => {
    if (drag.current === null) return;
    drag.current = null;
    e.currentTarget.releasePointerCapture?.(e.pointerId);
    onChange(at(e.clientY), true);
  };
  const keys = (e: KeyboardEvent<HTMLDivElement>) => {
    const d = e.key === "ArrowUp" ? -SPLIT_STEP : e.key === "ArrowDown" ? SPLIT_STEP : 0;
    if (e.key === "Home" || e.key === "End") {
      e.preventDefault();
      onChange(e.key === "Home" ? SPLIT_MIN : SPLIT_MAX, true);
      return;
    }
    if (!d) return;
    e.preventDefault();
    onChange(clampSplit(value + d), true);
  };
  return (
    <div
      role="separator"
      aria-orientation="horizontal"
      aria-label="Split between the editor and the results"
      aria-valuenow={value}
      aria-valuemin={SPLIT_MIN}
      aria-valuemax={SPLIT_MAX}
      aria-valuetext={`Editor ${value}%`}
      tabIndex={0}
      title="Drag to share the height; double-click to go back to half"
      onPointerDown={down}
      onPointerMove={move}
      onPointerUp={up}
      onPointerCancel={up}
      onKeyDown={keys}
      onDoubleClick={() => onChange(SPLIT_DEFAULT, true)}
      className="group grid cursor-row-resize touch-none place-items-center border-y border-line bg-bg-alt focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand max-[720px]:hidden"
    >
      <i aria-hidden="true" className="block h-0.5 w-9 rounded-xs bg-line-3 group-hover:bg-t3" />
    </div>
  );
}
