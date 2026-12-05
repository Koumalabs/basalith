import type { ReactNode } from "react";
import { RefreshCw } from "lucide-react";
import { Button, Callout, PageError } from "../../ui";
import type { DbRead } from "./useDbRead";

// Shell of the Structure pages ("Indexes" mockup): 26 px title, a line of
// figures below, the actions on the right with "Refresh", then the page.
// Read failing: the message and "Retry".
export function StructurePage({ title, line, actions, read, truncated, children }: {
  title: string;
  line: ReactNode;
  actions?: ReactNode;
  read: DbRead<unknown>;
  truncated?: boolean;
  children: ReactNode;
}) {
  const { data, error, busy, reload } = read;
  return (
    <div>
      <div data-page-head="" className="mb-6 flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <h1 className="m-0 text-[26px] font-medium tracking-[-.015em]">{title}</h1>
          {line && <p className="mt-1.5 mb-0 text-t2">{line}</p>}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {actions}
          <Button onClick={reload} disabled={busy}>
            <RefreshCw size={14} aria-hidden="true" />
            Refresh
          </Button>
        </div>
      </div>
      <ReadProblem read={read} className="mb-4" />
      {truncated && (
        <Callout tone="info" className="mb-4">The database has more than 2,000 objects of this kind: only the first 2,000 are shown.</Callout>
      )}
      {!data && !error && <p className="m-0 text-t2">Loading…</p>}
      {children}
    </div>
  );
}

// Read failing (or not refreshed): the message and "Retry".
export function ReadProblem({ read, className }: { read: DbRead<unknown>; className?: string }) {
  if (!read.error) return null;
  return (
    <PageError className={className}>
      <span className="flex flex-wrap items-center gap-2.5">
        {read.data ? `Read not refreshed: ${read.error}` : `Could not read: ${read.error}`}
        <Button size="sm" onClick={read.reload}>Retry</Button>
      </span>
    </PageError>
  );
}
