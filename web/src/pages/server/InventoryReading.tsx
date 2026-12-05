import type { ReactNode } from "react";
import type { InventoryResponse } from "../../api-types";
import { formatDuration } from "../../format";
import { PageError, cn } from "../../ui";
import CommandBlock from "./CommandBlock";
import type { Inventory } from "./useInventory";

export const MISSING = "No inventory yet. It arrives within a minute of the install or update.";

// What every inventory page (Health, Modules, Services, Configuration)
// shows: the read error, the missing inventory, the "Inventory stopped"
// banner and the grayed content when the inventory is too old. `children`
// receives the inventory and the time used for durations.
// `missingView` replaces the "No inventory yet" line where the page has its
// own shape for it (the Checks box of Server health).
export default function InventoryReading({ inv, children, missingView }: {
  inv: Inventory;
  children: (snap: InventoryResponse, now: number) => ReactNode;
  missingView?: ReactNode;
}) {
  const { snap, err, missing, stale, age, now } = inv;
  return (
    <>
      {err && <PageError className="mb-4">{err}</PageError>}
      {/* Separate announcement area, there before the banner: its appearance is announced. */}
      <p className="sr-only" role="status" data-testid="stale-live">{stale ? "Inventory stopped." : ""}</p>
      {missing && (missingView ?? <p className="m-0 py-3 text-t2">{MISSING}</p>)}
      {snap && (
        <>
          {stale && (
            // Flat tinted banner, like a warn Callout (no border).
            <div role="note" className="mb-4 rounded-md bg-warn-soft px-3 py-2.5 text-warn">
              <p className="m-0">{`Inventory stopped for ${formatDuration(age)}`}</p>
              <CommandBlock cmd="sudo systemctl status basalith-inventory.timer" />
            </div>
          )}
          <div data-stale={stale ? "" : undefined} className={cn("flex flex-col gap-5", stale && "opacity-60 grayscale")}>
            {children(snap, now)}
          </div>
        </>
      )}
    </>
  );
}
