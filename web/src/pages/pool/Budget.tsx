import { useId } from "react";
import type { PoolReport } from "../../api-types";
import { Card, cn } from "../../ui";
import { connections, num } from "./num";

type Part = { key: string; label: React.ReactNode; text: string; value: number; fill: string; swatch: string; mono?: boolean };

const H = 26;

// The server's connection budget (mockup "Connection budget"): the most the
// pools can open, against Postgres's maximum. An SVG bar (each segment is a
// nested svg, which clips its label), and the same breakdown as a list,
// visible on a narrow screen and for the screen reader.
export function Budget({ name, report }: { name: string; report: PoolReport }) {
  const id = useId();
  const { budget: b, postgres: pg, config: c } = report;
  return (
    <Card role="region" aria-labelledby={id} className="mt-3.5 px-[18px] py-4">
      <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-1">
        <h2 id={id} className="m-0 text-[14px] font-medium">Server connection budget</h2>
        {b && (
          <span className="text-[12px] text-t3">
            the most the pools can open, against the {num(b.available)} {b.available === 1 ? "slot" : "slots"} Postgres leaves to accounts
          </span>
        )}
        {b && (
          <span className="ml-auto text-[12.5px] text-t2 tabular-nums">
            {num(b.total)} of {num(b.available)}
            {b.margin < 0 && <>, <span className="text-warn">over by {num(-b.margin)}</span></>}
          </span>
        )}
      </div>
      {b ? <BudgetBar name={name} report={report} /> : (
        <p className="mt-2 mb-0 text-t2">Settings unreadable: pgbouncer.ini could not be read, so the budget cannot be computed.</p>
      )}
      {b && (
        <p className="mt-2.5 mb-0 text-[12px] text-t3">
          PgBouncer opens one pool per database and per account. The role of each database: a pool of {num(c.poolSize)} plus a reserve of {num(c.reservePoolSize)}. The migrations access opens at most {connections(report.migratePoolSize)} in session mode per database, plus the reserve. Each account has its own pool, bounded by its limit: it is counted at its limit, and so is the console's explorer. Basalith's internal connections (console, collector, pooler authentication) are not counted. {pg.superuserReserved + pg.reserved === 1 ? "The last Postgres slot stays reserved." : `The last ${num(pg.superuserReserved + pg.reserved)} Postgres slots stay reserved.`}
        </p>
      )}
    </Card>
  );
}

function BudgetBar({ name, report }: { name: string; report: PoolReport }) {
  const b = report.budget!;
  const pg = report.postgres;
  const reserved = pg.superuserReserved + pg.reserved;
  const parts: Part[] = [
    ...[...b.bases].sort((a, z) => Number(z.name === name) - Number(a.name === name)).map((x) => ({
      key: `base-${x.name}`, label: <span className="font-mono">{x.name}</span>, text: x.name, value: x.size, mono: true,
      fill: x.name === name ? "fill-brand-line" : "fill-brand-soft", swatch: x.name === name ? "bg-brand-line" : "bg-brand-soft",
    })),
    { key: "migr", label: "migrations", text: "migrations", value: b.migrations, fill: "fill-surface-3", swatch: "bg-surface-3" },
    { key: "accounts", label: "accounts", text: "accounts", value: b.accounts, fill: "fill-surface-3", swatch: "bg-surface-3" },
    { key: "explorer", label: "explorer", text: "explorer", value: b.explorer, fill: "fill-surface-3", swatch: "bg-surface-3" },
  ];
  const max = Math.max(pg.max, 1);
  const pct = (v: number) => (Math.max(0, v) / max) * 100;
  const resW = Math.min(100, pct(reserved));
  const room = 100 - resW;
  let x = 0;
  const segs = parts.map((p) => {
    const w = Math.max(0, Math.min(room - x, pct(p.value)));
    const s = { ...p, x, w };
    x += w;
    return s;
  });
  const marginW = Math.max(0, room - x);
  return (
    <>
      <svg width="100%" height={H} aria-hidden="true" className="mt-3 block overflow-hidden rounded-sm">
        <rect width="100%" height={H} className="fill-surface-2" />
        {segs.filter((s) => s.w > 0).map((s) => (
          <svg key={s.key} x={`${s.x}%`} y={0} width={`${s.w}%`} height={H}>
            <rect width="100%" height={H} className={s.fill} />
            <line x1="100%" x2="100%" y1={0} y2={H} strokeWidth={4} className="stroke-surface" />
            <text x={8} y={17} className={cn("fill-t1 text-[11.5px] max-sm:hidden", s.mono && "font-mono text-[11px]")}>{s.text} {num(s.value)}</text>
          </svg>
        ))}
        {b.margin > 0 && marginW > 0 && (
          <svg x={`${x}%`} y={0} width={`${marginW}%`} height={H}>
            <text x={8} y={17} className="fill-t3 text-[11.5px] max-sm:hidden">{num(b.margin)} spare</text>
          </svg>
        )}
        {resW > 0 && <rect x={`${room}%`} y={0} width={`${resW}%`} height={H} className="fill-line-3" />}
      </svg>
      <ul aria-label="Budget breakdown" className="m-0 mt-2.5 flex list-none flex-wrap gap-x-3.5 gap-y-1 p-0 text-[12px] text-t2 sm:sr-only">
        {parts.map((p) => (
          <li key={p.key} className="flex items-center gap-1.5">
            <i aria-hidden="true" className={cn("block size-2 rounded-xs", p.swatch)} />
            {p.label} {num(p.value)}
          </li>
        ))}
        <li className="flex items-center gap-1.5">
          <i aria-hidden="true" className="block size-2 rounded-xs border border-line-2" />
          {b.margin >= 0 ? `${num(b.margin)} spare` : <span className="text-warn">over by {num(-b.margin)}</span>}
        </li>
        <li className="flex items-center gap-1.5">
          <i aria-hidden="true" className="block size-2 rounded-xs bg-line-3" />
          {num(reserved)} reserved
        </li>
      </ul>
    </>
  );
}
