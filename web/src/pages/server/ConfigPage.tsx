import type { InventoryGroup } from "../../api-types";
import { Card as Surface, CardHeader, cn } from "../../ui";
import CopyButton from "../base/CopyButton";
import { formatCalendarDate } from "../../format";
import InventoryReading from "./InventoryReading";
import ServerFrame from "./ServerFrame";
import { useInventory } from "./useInventory";

const GROUP_ERRORS: Record<string, string> = {
  postgres_unreachable: "Postgres is not responding; settings unreadable",
  certificate_unreadable: "Certificate unreadable; mode and end date unknown",
};

// 26 px rows; the copy button only shows on hover or focus, on monospace
// values (addresses, ports, paths).
function ConfigGroup({ g }: { g: InventoryGroup }) {
  const titleId = `srv-cfg-${g.id}`;
  return (
    <section aria-labelledby={titleId} className="mb-3 break-inside-avoid">
      <Surface>
        <CardHeader
          titleAs="h3"
          id={titleId}
          title={g.title}
          className="px-3 py-2"
          actions={g.error ? <span className="text-err-text">{GROUP_ERRORS[g.error] ?? `Could not read (${g.error})`}</span> : undefined}
        />
        <dl className="m-0">
          {g.rows.map((r) => (
            <div
              key={r.label}
              className="group grid grid-cols-[124px_minmax(0,1fr)_24px] items-center gap-2 border-b border-line px-3 py-[3px] last:border-b-0 hover:bg-surface-2"
            >
              <dt className="text-[12px] text-t2">{r.label}</dt>
              <dd className={cn("m-0 text-[12.5px] text-t1 [overflow-wrap:anywhere]", r.mono && "font-mono text-[12px]")}>{r.value}</dd>
              {r.mono && !r.secret ? (
                // Zero height: the button overflows without making the row taller.
                <span className="flex h-0 items-center justify-end opacity-0 group-hover:opacity-100 focus-within:opacity-100">
                  <CopyButton icon text={r.value} label={`Copy ${r.label}`} />
                </span>
              ) : <span />}
            </div>
          ))}
        </dl>
      </Surface>
    </section>
  );
}

const rowOf = (snap: InventoryGroup[], group: string, label: string) =>
  snap.find((g) => g.id === group)?.rows.find((r) => r.label === label)?.value ?? "";

const DAY = 86_400_000;

// End date YYYY-MM-DD: "Feb 12, 2099" and the level (red when past, amber
// under 30 days); otherwise the text as it is, without a period.
function certEnd(value: string, now: number): { text: string; tone?: "ok" | "warn" | "err" } {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value);
  if (!m) return { text: value || "–" };
  const left = Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3])) - now;
  return { text: `until ${formatCalendarDate(Number(m[1]), Number(m[2]), Number(m[3]))}`, tone: left < 0 ? "err" : left < 30 * DAY ? "warn" : "ok" };
}

const DOT: Record<"ok" | "warn" | "err", string> = { ok: "bg-brand", warn: "bg-warn", err: "bg-err" };

function Fact({ label, value, detail, mono, tone }: { label: string; value: string; detail?: string; mono?: boolean; tone?: "ok" | "warn" | "err" }) {
  return (
    <div className="min-w-0 rounded-md border border-line-2 bg-surface px-3 py-2">
      <dt className="text-[12px] text-t3">{label}</dt>
      <dd className="m-0 mt-0.5 flex min-w-0 items-center gap-1.5 text-[14px]">
        {tone && <span aria-hidden="true" className={cn("size-[7px] flex-none rounded-full", DOT[tone])} />}
        <span className={cn("truncate", mono && "font-mono text-[13px]")}>{value || "–"}</span>
        {detail && <span className="truncate text-t3">{`· ${detail}`}</span>}
      </dd>
    </div>
  );
}

// The four facts you come looking for, taken from the inventory groups.
function Facts({ groups, now }: { groups: InventoryGroup[]; now: number }) {
  const tls = rowOf(groups, "pooler", "TLS");
  const max = rowOf(groups, "postgres", "max_connections");
  const end = certEnd(rowOf(groups, "certificate", "End date"), now);
  return (
    <dl className="m-0 grid grid-cols-4 gap-2.5 max-[1100px]:grid-cols-2 max-[520px]:grid-cols-1" aria-label="At a glance">
      <Fact label="Public address" value={rowOf(groups, "server", "Public address")} mono />
      <Fact label="Pooler" value={rowOf(groups, "pooler", "Port")} mono detail={tls ? `TLS ${tls}` : undefined} />
      <Fact label="Certificate" value={end.text} tone={end.tone} />
      <Fact label="Postgres" value={rowOf(groups, "postgres", "Version")} mono detail={max ? `${max} max connections` : undefined} />
    </dl>
  );
}

// Server Configuration page: four facts, then the inventory groups as small
// cards in three columns, read only. The checks are on Health.
function Config() {
  const inv = useInventory();
  return (
    <ServerFrame title="Configuration">
      <InventoryReading inv={inv}>
        {(snap, now) => (
          <section aria-labelledby="srv-cfg" className="flex flex-col gap-3.5">
            <h2 id="srv-cfg" className="sr-only">Configuration</h2>
            <Facts groups={snap.config} now={now} />
            <div className="columns-3 gap-3 max-[1100px]:columns-2 max-[720px]:columns-1">
              {snap.config.map((g) => <ConfigGroup key={g.id} g={g} />)}
            </div>
          </section>
        )}
      </InventoryReading>
    </ServerFrame>
  );
}

export default function ConfigPage() {
  return <Config />;
}
