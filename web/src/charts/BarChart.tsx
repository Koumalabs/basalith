import { formatNumber } from "../format";
import { cn } from "../ui";
import { Axes, GRID_PROPS, niceTop } from "./Axes";

const W = 320;
const H = 90;

// Bars per slice (for example errors per hour), with axes. A
// slice at 0 has no bar. `starts`: start of each slice.
export default function BarChart({ values, starts, ariaLabel, unit = "", className }: {
  values: number[];
  starts: string[];
  ariaLabel: string;
  unit?: string;
  className?: string;
}) {
  const n = values.length;
  const top = niceTop(Math.max(0, ...values));
  const slot = n === 0 ? W : W / n;
  const y = (v: number) => H - (v / top) * H;
  const total = values.reduce((a, b) => a + b, 0);
  const label = `${ariaLabel}: total ${formatNumber(total)}, maximum ${formatNumber(Math.max(0, ...values))}`;
  return (
    <Axes top={top} unit={unit} starts={starts} at={(i) => (n === 0 ? 0.5 : (i + 0.5) / n)}>
      <svg className={cn("block h-[90px] w-full overflow-visible", className)} viewBox={`0 0 ${W} ${H}`} role="img" aria-label={label} preserveAspectRatio="none">
        {[top, top / 2].map((v) => <line key={v} data-grid="" x1={0} x2={W} y1={y(v)} y2={y(v)} {...GRID_PROPS} />)}
        <line data-axis="" x1={0} x2={W} y1={H} y2={H} stroke="var(--color-t3)" strokeOpacity={0.5} strokeWidth={1} vectorEffect="non-scaling-stroke" />
        {values.map((v, i) => v > 0 && (
          <rect key={i} data-bar="" className="fill-warn" x={i * slot + slot * 0.15} width={slot * 0.7} y={y(v)} height={H - y(v)} />
        ))}
      </svg>
    </Axes>
  );
}
