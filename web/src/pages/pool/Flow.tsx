import type { ReactNode } from "react";
import type { LucideIcon } from "lucide-react";
import { ArrowDown, ArrowRight, Cable, Database, Plug } from "lucide-react";
import type { PoolReport } from "../../api-types";
import { num } from "./num";
import { Card, cn } from "../../ui";
import { Bar } from "./Bar";

function Stage({ icon: Icon, label, big, small, bar, children }: {
  icon: LucideIcon; label: ReactNode; big: ReactNode; small?: ReactNode; bar?: ReactNode; children: ReactNode;
}) {
  return (
    <li className="list-none">
      <Card className="h-full px-[18px] py-4">
        <span className="flex items-center gap-[7px] text-[12px] text-t3">
          <Icon size={14} strokeWidth={1.7} aria-hidden="true" />
          {label}
        </span>
        <div className="mt-1.5 text-[26px] font-medium tracking-[-.02em] tabular-nums">
          {big}
          {small && <small className="ml-[5px] text-[13px] font-normal tracking-normal text-t3">{small}</small>}
        </div>
        <div className="mt-3">{bar ?? <Bar segments={[]} max={1} />}</div>
        <div className="mt-[9px] flex flex-wrap gap-x-3.5 gap-y-1 text-[12px] text-t3">{children}</div>
      </Card>
    </li>
  );
}

// Arrow between two stages: to the right when wide, down when narrow.
function Arrow({ word }: { word: string }) {
  return (
    <li aria-hidden="true" className="grid list-none place-items-center py-1.5 text-t4 lg:py-0">
      <span className="flex items-center gap-1 text-[11px] text-t3 lg:flex-col">
        <ArrowRight size={16} strokeWidth={1.7} className="hidden lg:block" />
        <ArrowDown size={16} strokeWidth={1.7} className="lg:hidden" />
        {word}
      </span>
    </li>
  );
}

function Key({ swatch, children, className }: { swatch?: string; children: ReactNode; className?: string }) {
  return (
    <span className={cn("flex items-center gap-1.5", className)}>
      {swatch && <i aria-hidden="true" className={cn("block size-2 rounded-xs", swatch)} />}
      {children}
    </span>
  );
}

const Unreadable = () => <span className="text-[17px] text-t3">unreadable</span>;

// The path in three stages (mockup "The connection pool"): application
// clients, the database's pool toward Postgres, Postgres for the whole server.
export function Flow({ name, report }: { name: string; report: PoolReport }) {
  const { pooler: p, config: c, postgres: pg } = report;
  const opened = p.active + p.idle;
  const reserveUsed = c.read ? Math.max(0, opened - c.poolSize) : 0;
  return (
    <ul aria-label="Path of a connection" className="m-0 grid grid-cols-1 p-0 lg:grid-cols-[minmax(0,1fr)_56px_minmax(0,1fr)_56px_minmax(0,1fr)]">
      {p.reachable ? (
        <Stage icon={Plug} label="Application clients" big={num(p.clients)} small="connected to the pooler"
          bar={c.read ? <Bar max={c.maxClientConn} segments={[{ value: p.clientsAll, className: "fill-t2" }]} /> : undefined}>
          <span className="tabular-nums">
            {c.read
              ? `${num(p.clientsAll)} of ${num(c.maxClientConn)} allowed${p.clientsAll !== p.clients ? ", all databases" : ""}`
              : `${num(p.clientsAll)} in all`}
          </span>
          {p.waiting > 0 ? (
            <>
              <span className="text-warn">{num(p.waiting)} waiting</span>
              {p.maxWaitSeconds > 0 && <span>longest wait: {num(p.maxWaitSeconds)} s</span>}
            </>
          ) : (
            <span className="text-brand">none waiting</span>
          )}
        </Stage>
      ) : (
        <Stage icon={Plug} label="Application clients" big={<Unreadable />}>
          <span>the PgBouncer console did not answer</span>
        </Stage>
      )}
      <Arrow word="share" />
      {p.reachable ? (
        <Stage icon={Cable} label={<>Pool of <span className="font-mono">{name}</span></>} big={num(opened)}
          small={c.read ? `of ${num(c.poolSize)} in use` : "open"}
          bar={<Bar max={c.read ? c.poolSize + c.reservePoolSize : Math.max(opened, 1)} segments={[
            { value: p.active, className: "fill-brand" }, { value: p.idle, className: "fill-t3" },
          ]} />}>
          <Key swatch="bg-brand">{num(p.active)} active</Key>
          <Key swatch="bg-t3">{num(p.idle)} idle</Key>
          {c.read && c.reservePoolSize > 0 && (
            <span>{reserveUsed > 0 ? `reserve: ${reserveUsed} of ${c.reservePoolSize} in use` : `reserve of ${c.reservePoolSize} unused`}</span>
          )}
        </Stage>
      ) : (
        <Stage icon={Cable} label={<>Pool of <span className="font-mono">{name}</span></>} big={<Unreadable />}>
          <span>pool connections unknown</span>
        </Stage>
      )}
      <Arrow word="open" />
      <Stage icon={Database} label="Postgres, whole server" big={num(pg.open)} small={`of ${num(pg.max)}`}
        bar={<Bar max={pg.max} segments={[{ value: pg.open, className: "fill-t2" }]} />}>
        <span>{num(Math.max(0, pg.max - pg.open))} free</span>
        <span>{num(pg.superuserReserved)} reserved for the superuser</span>
        {pg.reserved > 0 && <span>{num(pg.reserved)} reserved for pg_use_reserved_connections</span>}
      </Stage>
    </ul>
  );
}
