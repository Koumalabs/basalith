import Card from "./Card";
import ModuleCard from "./ModuleCard";
import InventoryReading from "./InventoryReading";
import ServerFrame from "./ServerFrame";
import { useInventory } from "./useInventory";

// Server Modules page: one card per module, with its command to enable
// or disable it.
export default function ModulesPage() {
  const inv = useInventory();
  return (
    <ServerFrame title="Modules">
      <InventoryReading inv={inv}>
        {(snap, now) => (
          <Card id="srv-mods" title="Modules" aside="enable or disable with the command on each card">
            <div className="grid grid-cols-2 gap-3 p-4 max-[720px]:grid-cols-1">
              {snap.modules.map((m) => <ModuleCard key={m.name} m={m} services={snap.services} now={now} />)}
            </div>
          </Card>
        )}
      </InventoryReading>
    </ServerFrame>
  );
}
