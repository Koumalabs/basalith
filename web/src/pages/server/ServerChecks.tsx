import type { InventoryCheck } from "../../api-types";
import { formatDuration } from "../../format";
import { IconTile, Tag } from "../../ui";
import { Shield, ShieldAlert, ShieldCheck, ShieldX } from "lucide-react";
import StateFact from "../health/StateFact";
import CommandBlock from "./CommandBlock";
import { fixCommands } from "./fix";
import InventoryReading, { MISSING } from "./InventoryReading";
import { useInventory } from "./useInventory";

// Checked, alert or crossed shield depending on the verdict of the checks.
const CHECK_ICON = { ok: ShieldCheck, warning: ShieldAlert, alert: ShieldX } as const;

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? "" : "s"}`;

function verdictOf(checks: InventoryCheck[]) {
  const failed = checks.filter((c) => c.status === "failed");
  const blocking = failed.filter((c) => c.blocking).length;
  if (blocking > 0) return { level: "alert" as const, title: `${plural(blocking, "check")} to fix`, failed };
  if (failed.length > 0) return { level: "warning" as const, title: `${plural(failed.length, "check")} to look at`, failed };
  return { level: "ok" as const, title: "Everything is in order", failed };
}

// No inventory yet: the Checks box keeps its shape (neutral tile, label),
// level with the State box beside it.
function Missing() {
  return (
    <section aria-label="Server checks" className="flex min-w-0 items-start gap-3.5">
      <IconTile icon={<Shield size={18} strokeWidth={1.6} />} />
      <div className="min-w-0 flex-1">
        <div className="text-[12px] text-t2">Checks</div>
        <p className="mt-1 mb-0 text-[13px] text-t2">{MISSING}</p>
      </div>
    </section>
  );
}

// Checks of the inventory (Server health page): their verdict, each
// failure with its fix and the commands to copy, the age of the inventory.
export default function ServerChecks() {
  const inv = useInventory();
  return (
    <InventoryReading inv={inv} missingView={<Missing />}>
      {(snap) => {
        const v = verdictOf(snap.checks);
        return (
          <StateFact label="Server checks" kicker="Checks" level={v.level} title={v.title} icon={CHECK_ICON[v.level]} lines={[`Inventory ${formatDuration(inv.age)} ago · Basalith ${snap.version}`]}>
            {v.failed.length > 0 && (
              <ul data-srv-fails="" className="mt-3 mb-0 grid list-none gap-3 p-0 text-[13px]">
                {v.failed.map((c) => (
                  <li key={c.id} className="min-w-0">
                    <b className="mr-2 text-[14px] font-medium">{c.title}</b>
                    {!c.blocking && <Tag>to look at</Tag>}
                    {c.detail && <span className="mt-0.5 block text-t2">{c.detail}</span>}
                    {c.fix && <span className="mt-0.5 block text-t2">{c.fix}</span>}
                    {fixCommands(c.fix).map((cmd) => <CommandBlock key={cmd} cmd={cmd} />)}
                  </li>
                ))}
              </ul>
            )}
          </StateFact>
        );
      }}
    </InventoryReading>
  );
}
