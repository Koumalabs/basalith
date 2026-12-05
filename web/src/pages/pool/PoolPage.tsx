import { Link, useParams } from "react-router";
import type { PoolReport } from "../../api-types";
import { Callout, PageError, buttonClass } from "../../ui";
import { AccountsTable } from "./AccountsTable";
import { Budget } from "./Budget";
import { Flow } from "./Flow";
import { PoolSettings } from "./PoolSettings";
import { usePoolRead } from "./usePoolRead";
import { usePoolSettings } from "./usePoolSettings";

function headLine(r: PoolReport): string {
  const tls = r.tls ? "with TLS" : "without TLS";
  return r.config.read
    ? `PgBouncer in ${r.config.mode} mode, on port ${r.port}, ${tls}`
    : `PgBouncer on port ${r.port}, ${tls}`;
}

// The connection pool of a database: the path of a connection, the server
// budget, the (editable) settings and the connections per account. Read again
// every 10 s while the tab is visible; the settings once, then every 2 s only
// during a request. While Postgres restarts, a failed pool read is expected:
// the page says "Postgres is restarting" instead of the error.
export default function PoolPage() {
  const name = useParams().name ?? "";
  const { data, error, notFound } = usePoolRead(name);
  const settings = usePoolSettings();

  if (notFound) {
    return (
      <div>
        <p className="mt-0 mb-3">No project <code className="font-mono">{name}</code>.</p>
        <Link to="/" className={buttonClass()}>All projects</Link>
      </div>
    );
  }
  return (
    <div>
      <div data-page-head="" className="mb-6">
        <h1 className="m-0 text-[26px] font-medium tracking-[-.015em]">Connection pool</h1>
        {data && <p className="mt-1.5 mb-0 text-t2">{headLine(data)}</p>}
      </div>
      {error && settings.restarting && (
        <Callout tone="info" role="status" title="Postgres is restarting" className="mb-4">
          The pool numbers come back as soon as Postgres answers again.
        </Callout>
      )}
      {error && !settings.restarting && (
        <PageError className="mb-4">{data ? `Reading not refreshed: ${error}` : `Reading failed: ${error}`}</PageError>
      )}
      {!data && !error && <p className="m-0 text-t2">Loading…</p>}
      {data && (
        <>
          {!data.pooler.reachable && (
            <Callout tone="warn" role="status" title="The pooler is not answering" className="mb-4">
              The live PgBouncer numbers are missing; Postgres, the budget and the settings are still read. If it lasts, run "sudo basalith doctor".
            </Callout>
          )}
          <Flow name={name} report={data} />
          <Budget name={name} report={data} />
          <div className="mt-3.5 grid grid-cols-1 gap-3.5 lg:grid-cols-[minmax(0,1.25fr)_minmax(0,1fr)]">
            <PoolSettings report={data} settings={settings} />
            <AccountsTable name={name} report={data} />
          </div>
        </>
      )}
    </div>
  );
}
