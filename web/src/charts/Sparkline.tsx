import { cn } from "../ui";
import { LINE_PROPS, LINE_STROKES, segmentPaths } from "./LineChart";

// className: height or margins chosen by the page (28 px by default).
// tone: stroke in the color of a state, with a light area below.
type Props = { values: (number | null)[]; ariaLabel: string; className?: string; tone?: "ok" | "warn" | "err" };

const TONE_COLOR = { ok: "var(--color-brand)", warn: "var(--color-warn)", err: "var(--color-err)" } as const;

const W = 120;
const H = 28;
const PAD = 2;

// Small plot without an axis. A null value cuts the line; nothing to plot = nothing shown.
export default function Sparkline({ values, ariaLabel, className, tone }: Props) {
  const known = values.filter((v): v is number => v !== null);
  if (known.length === 0) return null;
  const top = Math.max(...known) || 1;
  const n = values.length;
  const x = (i: number) => (n <= 1 ? W / 2 : PAD + (i * (W - 2 * PAD)) / (n - 1));
  const y = (v: number) => H - PAD - (v / top) * (H - 2 * PAD);
  return (
    <svg className={cn("mt-2.5 block h-7 w-full", className)} viewBox={`0 0 ${W} ${H}`} role="img" aria-label={ariaLabel} preserveAspectRatio="none">
      {tone && segmentPaths(values, x, y).filter((seg) => seg.length > 1).map((seg, k) => {
        // The area of a segment: its line, then the base of the plot, closed.
        const first = seg[0].slice(1).split(" ")[0];
        const last = seg[seg.length - 1].slice(1).split(" ")[0];
        return <path key={`a${k}`} data-area="" d={`${seg.join("")}L${last} ${H}L${first} ${H}Z`} fill={TONE_COLOR[tone]} fillOpacity={0.12} stroke="none" />;
      })}
      {segmentPaths(values, x, y).map((seg, k) => (
        <path key={k} data-line="" d={seg.length === 1 ? `${seg[0]}h0` : seg.join("")} stroke={tone ? TONE_COLOR[tone] : LINE_STROKES[0]} {...LINE_PROPS} />
      ))}
    </svg>
  );
}

export function activityLabel(values: (number | null)[] | undefined, format: (n: number) => string): string | null {
  const known = (values ?? []).filter((v): v is number => v !== null);
  if (known.length === 0) return null;
  return `Activity over 24 h: maximum ${format(Math.max(...known))} queries/s`;
}
