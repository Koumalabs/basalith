import { useEffect, useState } from "react";
import { onDatabaseReset } from "./pg";

// One line above the console: this is a demo, and where to get the real one.
// Its height is --demo-banner-h (demo.css), which the console's box subtracts.
// When a project's database had to be reloaded to stop a query, or was closed
// to free memory after the visitor wrote to it (pg.ts), the line says so until
// dismissed: the visitor's changes there are gone.
export function Banner() {
  const [reset, setReset] = useState<string | null>(null);
  useEffect(() => onDatabaseReset((name, seed, why) => {
    const back = seed ? "its starting data" : "empty";
    setReset(why === "stop"
      ? `The ${name} database went back to ${back} to stop the query: your changes to it are gone.`
      : `The demo keeps two databases open: ${name} was closed and went back to ${back}, your changes to it are gone.`);
  }), []);

  return (
    <div
      role="note"
      className="flex h-(--demo-banner-h) shrink-0 items-center justify-center gap-3 overflow-hidden border-b border-line bg-bg-alt px-4 text-[12px] text-t2"
    >
      {reset ? (
        <>
          <span role="status" className="min-w-0 truncate text-t1" title={reset}>{reset}</span>
          <button
            type="button"
            onClick={() => setReset(null)}
            className="shrink-0 rounded-xs font-medium text-brand underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand"
          >
            Dismiss
          </button>
        </>
      ) : (
        <>
          <span className="min-w-0 truncate">Demo: fictional data, reset when you reload.</span>
          <a
            href="/docs/getting-started/quickstart/"
            className="shrink-0 rounded-xs font-medium text-brand underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand"
          >
            Install Basalith
          </a>
        </>
      )}
    </div>
  );
}
