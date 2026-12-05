import { useId } from "react";
import { Link } from "react-router";
import { ChevronRight } from "lucide-react";
import type { AccountConns, PoolReport } from "../../api-types";
import { Card, CardHeader, Table, Td, Th, cn } from "../../ui";
import { num } from "./num";

const W = 90;

function Meter({ open, limit, warn }: { open: number | null; limit: number; warn: boolean }) {
  const ratio = limit > 0 && open !== null ? Math.min(1, open / limit) : warn ? 1 : 0;
  return (
    <svg width={W} height={6} viewBox={`0 0 ${W} 6`} aria-hidden="true" className="inline-block shrink-0 align-middle max-sm:hidden">
      <rect width={W} height={6} rx={3} className="fill-surface-3" />
      {ratio > 0 && <rect width={Math.max(3, W * ratio)} height={6} rx={3} className={warn ? "fill-warn" : "fill-t2"} />}
    </svg>
  );
}

function limitText(a: AccountConns, r: PoolReport): string {
  const c = r.config;
  switch (a.kind) {
    case "application": {
      const limit = c.read ? `pool ${num(c.poolSize)} + ${num(c.reservePoolSize)}` : "unknown";
      // Without the pooler, Postgres counts the whole role, migrations included.
      return a.openFrom === "postgres" ? `${limit}, database role, all connections` : limit;
    }
    case "migrations":
      return c.read ? `${num(a.limit - c.reservePoolSize)} + ${num(c.reservePoolSize)}, session mode` : "unknown";
    default:
      return a.reached ? `${num(a.limit)}, reached` : num(a.limit);
  }
}

// Open connections per account of the database and their cap; an account at
// its cap reads "reached", in sulfur.
export function AccountsTable({ name, report }: { name: string; report: PoolReport }) {
  const id = useId();
  return (
    <Card role="region" aria-labelledby={id} className="min-w-0">
      <CardHeader id={id} titleAs="h2" title="Connections per account"
        actions={<Link to={`/projects/${encodeURIComponent(name)}/accounts`} className="inline-flex items-center gap-1 text-t2 hover:text-t1">Accounts<ChevronRight size={14} aria-hidden="true" /></Link>} />
      <div className="overflow-x-auto">
        <Table>
          <thead>
            <tr><Th>Account</Th><Th numeric>Open</Th><Th>Limit</Th></tr>
          </thead>
          <tbody>
            {report.accounts.map((a) => {
              const warn = a.kind === "account" && a.reached;
              return (
                <tr key={a.role}>
                  <Td className="font-mono text-[12px]">{a.role}</Td>
                  <Td numeric>{a.open === null ? <span aria-label="unknown" className="text-t3">?</span> : num(a.open)}</Td>
                  <Td className="sm:whitespace-nowrap">
                    <span className="inline-flex items-center gap-2">
                      <Meter open={a.open} limit={a.limit} warn={warn} />
                      <span className={cn("text-[11.5px] tabular-nums", warn ? "text-warn" : "text-t3")}>{limitText(a, report)}</span>
                    </span>
                  </Td>
                </tr>
              );
            })}
          </tbody>
        </Table>
      </div>
    </Card>
  );
}
