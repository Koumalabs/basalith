import { formatNumber } from "../format";
import { cn } from "../ui";
import { Axes, GRID_PROPS, niceTop } from "./Axes";

export type ChartSeries = { label: string; values: (number | null)[]; unit: string };

type Props = {
  series: ChartSeries[];
  starts: string[];
  max?: number;
  ariaLabel: string;
  // Vertical mark at slice markAt (index), with its label above.
  markAt?: number;
  markLabel?: string;
  // Height or margins chosen by the page (90 px by default).
  className?: string;
  // Axes: 3 value ticks (0, middle, rounded top) with the unit
  // of the first series, and 4 time marks taken from `starts`.
  axes?: boolean;
};

// Strokes on tokens: as presentation attributes (the CSP forbids `style`).
export const LINE_STROKES = ["var(--color-t2)", "var(--color-t3)"];
export const LINE_PROPS = {
  fill: "none",
  strokeWidth: 1.5,
  strokeLinecap: "round",
  strokeLinejoin: "round",
  vectorEffect: "non-scaling-stroke",
} as const;

const W = 320;
const H = 90;
const PAD = 4;

function withUnit(n: number, unit: string): string {
  if (!unit) return formatNumber(n);
  return unit === "%" ? `${formatNumber(n)}%` : `${formatNumber(n)} ${unit}`;
}

function known(values: (number | null)[]): number[] {
  return values.filter((v): v is number => v !== null);
}

// Plot segments: a null value cuts the line, no interpolation.
export function segmentPaths(values: (number | null)[], x: (i: number) => number, y: (v: number) => number): string[][] {
  const segments: string[][] = [];
  let cur: string[] | null = null;
  values.forEach((v, i) => {
    if (v === null) {
      cur = null;
      return;
    }
    const pt = `${x(i).toFixed(1)} ${y(v).toFixed(1)}`;
    if (cur === null) {
      cur = [`M${pt}`];
      segments.push(cur);
    } else cur.push(`L${pt}`);
  });
  return segments;
}

// Plain SVG chart. A null value cuts the line: no interpolation.
export default function LineChart({ series, starts, max, ariaLabel, markAt, markLabel, className, axes = false }: Props) {
  const all = series.flatMap((s) => known(s.values));
  if (all.length === 0) return <p className="m-0 text-[12px] text-t2">No readings yet.</p>;

  // With axes, the plot touches the edges: the ticks fall on the
  // top, middle and bottom of the SVG (which lets its strokes overflow).
  const pad = axes ? 0 : PAD;
  const top = axes ? niceTop(Math.max(max ?? 0, ...all)) : Math.max(max ?? 0, ...all) || 1;
  const n = Math.max(starts.length, ...series.map((s) => s.values.length));
  const x = (i: number) => (n <= 1 ? W / 2 : pad + (i * (W - 2 * pad)) / (n - 1));
  const y = (v: number) => H - pad - (v / top) * (H - 2 * pad);

  const parts = series.map((s) => {
    const k = known(s.values);
    if (k.length === 0) return `${s.label} no readings`;
    const mean = k.reduce((a, b) => a + b, 0) / k.length;
    const stats = `average ${withUnit(mean, s.unit)}, maximum ${withUnit(Math.max(...k), s.unit)}`;
    return series.length === 1 ? stats : `${s.label} ${stats}`;
  });
  const label = `${ariaLabel}: ${parts.join("; ")}${markLabel ? `; mark ${markLabel}` : ""}`;

  const svg = (
    <svg className={cn("block h-[90px] w-full", axes && "overflow-visible", className)} viewBox={`0 0 ${W} ${H}`} role="img" aria-label={label} preserveAspectRatio="none">
      {axes && [top, top / 2].map((v) => <line key={v} data-grid="" x1={0} x2={W} y1={y(v)} y2={y(v)} {...GRID_PROPS} />)}
      <line data-axis="" x1={pad} x2={W - pad} y1={H - pad} y2={H - pad} stroke="var(--color-t3)" strokeOpacity={0.5} strokeWidth={1} vectorEffect="non-scaling-stroke" />
      {max !== undefined && (
        <line x1={pad} x2={W - pad} y1={y(max)} y2={y(max)} stroke="var(--color-t3)" strokeOpacity={0.6} strokeWidth={1} strokeDasharray="4 3" vectorEffect="non-scaling-stroke" />
      )}
      {markAt !== undefined && (
        <line data-mark="" x1={x(markAt)} x2={x(markAt)} y1={0} y2={H - pad} stroke="var(--color-warn)" strokeWidth={1} strokeDasharray="3 3" vectorEffect="non-scaling-stroke" />
      )}
      {series.map((s, si) => {
        const segments = segmentPaths(s.values, x, y);
        return segments.map((seg, k) => (
          // An isolated point becomes a zero-length segment (round thanks to the linecap).
          <path key={`${si}-${k}`} d={seg.length === 1 ? `${seg[0]}h0` : seg.join("")} stroke={LINE_STROKES[si % LINE_STROKES.length]} {...LINE_PROPS} />
        ));
      })}
    </svg>
  );
  const plot = axes
    ? <Axes top={top} unit={series[0]?.unit ?? ""} starts={starts} at={(i) => x(i) / W}>{svg}</Axes>
    : svg;
  if (markAt === undefined || !markLabel) return plot;
  // The label stays outside the plot: SVG text would be distorted by preserveAspectRatio.
  return (
    <div>
      <p className="m-0 mb-1.5 text-[12px] text-warn" aria-hidden="true">{markLabel}</p>
      {plot}
    </div>
  );
}
