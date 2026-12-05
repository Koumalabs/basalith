import type { BaseHealth, StatusRange } from "../../api-types";
import { clockLabel, timeTicks } from "../../charts/Axes";
import Sparkline from "../../charts/Sparkline";
import { formatMs, formatNumber } from "../../format";
import { Card, Segmented, cn } from "../../ui";
import { RANGES } from "../status/levels";

const known = (values: (number | null)[]) => values.filter((v): v is number => v !== null);

function lastKnown(values: (number | null)[]): number | null {
  for (let i = values.length - 1; i >= 0; i--) {
    const v = values[i];
    if (v !== null) return v;
  }
  return null;
}

const mean = (k: number[]) => k.reduce((a, b) => a + b, 0) / k.length;

// Chart card (mockup `.mcard`): title and mark, big value, the curve from two
// readings on, and the hours below.
function Chart({ title, mark, value, unit, warn, values, starts }: {
  title: string;
  mark: string;
  value: string;
  unit: string;
  warn?: boolean;
  values: (number | null)[];
  starts: string[];
}) {
  const curve = known(values).length >= 2;
  return (
    <Card data-chart="" className="min-w-0 border-line px-4 pt-3.5 pb-3">
      <div className="flex items-baseline gap-2">
        <h3 className="m-0 text-[13px] font-medium">{title}</h3>
        <span className="ml-auto text-[12px] text-t3">{mark}</span>
      </div>
      <p className="mt-1 mb-0 text-[20px] font-medium tabular-nums">
        <span className={cn(warn && "text-warn")}>{value}</span>
        <small className="ml-1 text-[12px] font-normal text-t3">{unit}</small>
      </p>
      {curve && (
        <>
          <Sparkline values={values} ariaLabel={`${title} over the period`} className="mt-2 h-[70px]" />
          <div aria-hidden="true" className="mt-1 flex justify-between font-mono text-[10.5px] text-t4 tabular-nums">
            {timeTicks(starts.length).map((i) => <span key={i} data-testid="hour">{clockLabel(starts[i])}</span>)}
          </div>
        </>
      )}
    </Card>
  );
}

// The three charts of a database, on its overview, drawn from its health.
// With no reading at all, a single quiet line.
export function ActivityCharts({ health, maxConnections }: { health: BaseHealth; maxConnections: number }) {
  const starts = health.series.map((p) => p.start);
  const qps = health.series.map((p) => p.queriesPerSec);
  const ms = health.series.map((p) => p.meanMs);
  const conn = health.series.map((p) => p.connections);
  const [kq, km, kc] = [known(qps), known(ms), known(conn)];
  if (kq.length + km.length + kc.length === 0) {
    return <p className="m-0 text-[12px] text-t2">No readings yet: the charts appear after a few minutes of activity.</p>;
  }
  const slow = health.verdict.slow;
  const lastConn = lastKnown(conn);
  return (
    <div className="grid grid-cols-3 gap-3 max-[1100px]:grid-cols-1">
      <Chart
        title="Queries per second"
        mark={kq.length ? `max ${formatNumber(Math.max(...kq))}` : ""}
        value={kq.length ? formatNumber(mean(kq)) : "–"}
        unit="average"
        values={qps}
        starts={starts}
      />
      <Chart
        title="Response time"
        mark={slow ? `usual ${formatMs(slow.baselineMs)}` : km.length ? `max ${formatMs(Math.max(...km))}` : ""}
        value={km.length ? formatMs(mean(km)) : "–"}
        unit="average"
        warn={slow !== null}
        values={ms}
        starts={starts}
      />
      <Chart
        title="Connections"
        mark={`limit ${maxConnections}`}
        value={lastConn === null ? "–" : formatNumber(lastConn)}
        unit="open"
        values={conn}
        starts={starts}
      />
    </div>
  );
}

// Period of the readings: segmented control, the active option on surface-3 (no colored stroke).
export function RangeSwitch({ range, onRange }: { range: StatusRange; onRange: (r: StatusRange) => void }) {
  return <Segmented options={RANGES} value={range} onChange={onRange} aria-label="Period" />;
}
