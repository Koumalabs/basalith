import { useState } from "react";
import type { ServerCache } from "../../api-types";
import { Label } from "../../ui";
import CacheCard from "./CacheCard";
import Card from "./Card";
import InventoryReading from "./InventoryReading";
import ServerFrame from "./ServerFrame";
import ServiceRow from "./ServiceRow";
import { grouped } from "./services";
import { useInventory } from "./useInventory";

// Server Services page: the grouped list of services; a click on a row
// reads its log. With the cache module, the Valkey measures under the list.
export default function ServicesPage() {
  const inv = useInventory();
  const [cache, setCache] = useState<ServerCache | null>(null);
  return (
    <ServerFrame title="Services" onServer={(s) => setCache(s.cache ?? null)}>
      <InventoryReading inv={inv}>
        {(snap, now) => (
          <Card id="srv-svcs" title="Services" aside="click for the log">
            {grouped(snap.services, snap.modules).map((g) => (
              <div key={g.title}>
                <Label as="h3" dim className="m-0 px-4 pt-3.5 pb-1.5">{g.title}</Label>
                <ul className="m-0 list-none p-0">
                  {g.items.map((s) => <ServiceRow key={s.id} s={s} all={snap.services} now={now} />)}
                </ul>
              </div>
            ))}
          </Card>
        )}
      </InventoryReading>
      {cache && <div className="mt-5"><CacheCard cache={cache} /></div>}
    </ServerFrame>
  );
}
