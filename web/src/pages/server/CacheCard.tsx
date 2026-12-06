import type { ReactNode } from "react";
import type { ServerCache } from "../../api-types";
import { formatInt, formatSize } from "../../format";
import { Label, ProgressBar } from "../../ui";
import Card from "./Card";
import CommandBlock from "./CommandBlock";

// Above this share of its limit, Valkey evicts keys for good (the cache-full
// alert uses the same threshold).
const FULL = 0.95;

function Metric({ label, children, sub }: { label: string; children: ReactNode; sub?: ReactNode }) {
  return (
    <div className="min-w-0">
      <Label>{label}</Label>
      <p className="mt-1 mb-0 text-[18px] font-semibold tracking-[-.01em] tabular-nums [overflow-wrap:anywhere]">{children}</p>
      {sub}
    </div>
  );
}

// The shared Valkey cache on the Services page: memory used of its limit,
// clients, keys evicted since its last start. Read with the page (GET
// /api/v1/server), never polled. A reading taken as Valkey restarted can be
// all zeros: no limit then, so no bar.
export default function CacheCard({ cache }: { cache: ServerCache }) {
  const { usedBytes: used, maxBytes: max, evictedKeys: evicted, clients } = cache;
  const read = used !== null && max !== null && evicted !== null && clients !== null;
  const full = read && max > 0 && used / max >= FULL;
  return (
    <Card id="srv-cache" title="Cache (Valkey)" aside={`port ${cache.port}`}>
      {read ? (
        <div className="grid grid-cols-3 gap-5 p-4 max-[720px]:grid-cols-1 max-[720px]:gap-4">
          <Metric
            label="Memory"
            sub={max > 0 && (
              <ProgressBar value={used} max={max} tone={full ? "warn" : "neutral"} label="Memory used" className="mt-2" />
            )}
          >
            {formatSize(used)}
            {max > 0 && <small className="text-[13px] font-normal tracking-normal text-t3">{` / ${formatSize(max)}`}</small>}
          </Metric>
          <Metric label="Clients">{formatInt(clients)}</Metric>
          <Metric label="Evicted keys" sub={<p className="mt-0.5 mb-0 text-[12px] text-t3">since Valkey last started</p>}>
            {formatInt(evicted)}
          </Metric>
        </div>
      ) : (
        <div className="p-4">
          <p className="m-0 text-t2">No recent reading of Valkey: the collector could not read it in the last 3 minutes.</p>
          <CommandBlock cmd="sudo basalith doctor" />
        </div>
      )}
      {full && (
        <p className="m-0 border-t border-line px-4 py-2.5 text-[13px] text-warn">
          The cache is full: Valkey evicts the least recently used keys. An evicted rate limiting counter starts again from zero.
        </p>
      )}
    </Card>
  );
}
