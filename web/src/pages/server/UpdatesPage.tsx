import ServerFrame from "./ServerFrame";
import UpdatesCard from "./UpdatesCard";

// Server Updates page: the updates card, full page.
// It reads /api/v1/server/updates, never the inventory.
export default function UpdatesPage() {
  return (
    <ServerFrame title="Updates">
      <div className="flex flex-col gap-5">
        <UpdatesCard />
      </div>
    </ServerFrame>
  );
}
