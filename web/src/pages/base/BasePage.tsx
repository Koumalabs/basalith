import type { ReactNode } from "react";
import { Link } from "react-router";
import type { ServerInfo } from "../../api-types";
import { PageError, buttonClass, cn } from "../../ui";
import type { Base } from "./useBase";

// Public address of the database (no credentials): host:port/name.
export function baseAddress(server: ServerInfo, name: string): string {
  return `${server.publicHost}:${server.poolerPort}/${name}`;
}

// Common layout of the database pages: 404 and error handled here, title and
// connection address at the top (followed by `addressActions`), `actions` on the right.
// Header of the "Assembled screen" board:
// 26 px title, mono address, 28 px before the content.
// `mono`: the title is the database name, in fixed width (its overview).
export function BasePage({ name, title, mono, base, actions, addressActions, children }: {
  name: string;
  title: string;
  mono?: boolean;
  base: Base;
  actions?: ReactNode;
  addressActions?: ReactNode;
  children: ReactNode;
}) {
  const { server, error, notFound } = base;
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
      {error && <PageError className="mb-4">{error}</PageError>}
      <div data-page-head="" className="mb-7 flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <h1 className={cn("m-0 text-[26px] font-medium [overflow-wrap:anywhere]", mono ? "font-mono tracking-[-.01em]" : "tracking-[-.015em]")}>{title}</h1>
          {server && (
            <div className="mt-1.5 flex flex-wrap items-center gap-2">
              <span className="font-mono text-[13px] text-t2 [overflow-wrap:anywhere]">{baseAddress(server, name)}</span>
              {addressActions}
            </div>
          )}
        </div>
        {actions}
      </div>
      {children}
    </div>
  );
}

export function Unavailable() {
  return <p className="mt-1.5 mb-0 text-[12px] text-t2">Readings unavailable: the collector is not running or the console started without it.</p>;
}
