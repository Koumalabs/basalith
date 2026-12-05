import { ChevronDown } from "lucide-react";
import { Menu } from "../../ui";

// Column menu (header chevron): sort in one direction, filter on the column.
// Near the left edge of the grid (`toRight`), the panel opens to the right.
export default function ColumnMenu({ name, toRight, onSort, onFilter }: { name: string; toRight: boolean; onSort: (desc: boolean) => void; onFilter: () => void }) {
  return (
    <Menu
      label={`Options for column ${name}`}
      className="flex flex-none items-center pr-1.5"
      triggerClassName="inline-flex cursor-pointer items-center rounded-xs border-0 bg-transparent p-[3px] text-t3 hover:bg-surface-3 hover:text-t1 aria-expanded:bg-surface-3 aria-expanded:text-t1 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand"
      align={toRight ? "start" : "end"}
      trigger={<ChevronDown size={14} aria-hidden="true" />}
      items={[
        { label: "Sort ↑", onSelect: () => onSort(false) },
        { label: "Sort ↓", onSelect: () => onSort(true) },
        { label: "Filter on this column", onSelect: onFilter },
      ]}
    />
  );
}
