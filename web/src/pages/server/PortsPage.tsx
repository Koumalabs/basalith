import type { InventoryPorts, PortEntry } from "../../api-types";
import Card from "./Card";
import CommandBlock from "./CommandBlock";
import InventoryReading from "./InventoryReading";
import ServerFrame from "./ServerFrame";
import { useInventory } from "./useInventory";

const MODE: Record<InventoryPorts["mode"], string> = {
  nftables: "Basalith rules (nftables)",
  ufw: "UFW",
  off: "managed outside Basalith",
};

// Port, program, origin: the port column is as wide as "51820/udp", so the
// programs line up from one card to the next; the command takes a row of the
// grid, under the program column (the whole width on a narrow screen).
const GRID = "grid grid-cols-[88px_minmax(0,1fr)_auto] items-baseline gap-x-4";
const SUB = "m-0 border-b border-line px-4 py-2 text-[12.5px] text-t2";

function PortRow({ e, origin }: { e: PortEntry; origin: boolean }) {
  return (
    <li className="border-b border-line px-4 py-2.5 last:border-b-0">
      <div className={GRID}>
        <code data-port="" className="font-mono text-[13px] font-medium text-t1 tabular-nums">{`${e.port}/${e.proto}`}</code>
        {e.program
          ? <span className="truncate font-mono text-[12.5px] text-t2">{e.program}</span>
          : <span className="text-t3"><span aria-hidden="true">–</span><span className="sr-only">unknown program</span></span>}
        <span className="text-right text-[12.5px] text-t3">{origin ? e.origin : ""}</span>
        {e.command && (
          <div className="col-span-2 col-start-2 min-w-0 max-[520px]:col-span-3 max-[520px]:col-start-1">
            <CommandBlock cmd={e.command} />
          </div>
        )}
      </div>
    </li>
  );
}

// One section of the page: its title, an optional sub-line, the rows or
// "None.". origin false: the title already says it (Docker).
function PortList({ id, title, sub, aside, list, origin = true }: {
  id: string; title: string; sub?: string; aside?: string; list: PortEntry[]; origin?: boolean;
}) {
  return (
    <Card id={id} title={title} aside={aside}>
      {sub && <p className={SUB}>{sub}</p>}
      {list.length === 0
        ? <p className="m-0 px-4 py-3 text-t3">None.</p>
        : (
          <ul className="m-0 list-none p-0">
            {list.map((e) => <PortRow key={`${e.port}/${e.proto}`} e={e} origin={origin} />)}
          </ul>
        )}
    </Card>
  );
}

// Server Ports page: what the firewall lets in, what Docker publishes and
// what listens but is blocked, from the inventory. Read only: the console
// never opens nor closes a port, it only shows the command to run.
export default function PortsPage() {
  const inv = useInventory();
  return (
    <ServerFrame title="Ports">
      <InventoryReading inv={inv}>
        {(snap) => {
          const p = snap.ports;
          if (!p) {
            return (
              <div>
                <p className="m-0 text-t2">Ports unreadable at the time of the inventory. To list them on the server:</p>
                <CommandBlock cmd="sudo basalith firewall" />
              </div>
            );
          }
          return (
            <>
              {p.note && (
                <div role="note" className="rounded-md bg-surface-2 px-3 py-2.5 text-t2">
                  <p className="m-0">{p.note}</p>
                  {p.noteCommand && <CommandBlock cmd={p.noteCommand} />}
                </div>
              )}
              <PortList id="ports-open" title="Open to the outside" aside={`Firewall: ${MODE[p.mode]}`} list={p.open} />
              <PortList id="ports-docker" title="Published by Docker" sub="Reachable from outside: Basalith's firewall does not filter Docker." list={p.docker} origin={false} />
              <PortList
                id="ports-blocked"
                title="Listening, blocked by the firewall"
                // Only Basalith's nftables rules accept the VPN and Docker interfaces.
                sub={p.mode === "nftables" ? "Containers and VPN peers (WireGuard, Tailscale) can always reach every port; this list is about the Internet." : undefined}
                list={p.blocked}
              />
            </>
          );
        }}
      </InventoryReading>
    </ServerFrame>
  );
}
