import { ArrowUpDown, ChevronDown, Download, Plus, RefreshCw } from "lucide-react";
import { Button, buttonClass, Menu } from "../../ui";
import type { MenuEntry } from "../../ui";
import Filters from "./Filters";
import type { Filter } from "./cells";

export type Sort = { column: string; desc: boolean };

// ⌘ on Mac, Ctrl elsewhere: the shown shortcut follows the keyboard.
const MAC = typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent);
export const INSERT_SHORTCUT = { text: MAC ? "⌘I" : "Ctrl+I", aria: "Meta+I Control+I" };

type Props = {
  columns: string[];
  filters: Filter[];
  addFilter: { column: string; n: number } | null;
  onFilters: (f: Filter[]) => void;
  sort: Sort[];
  onSort: (s: Sort[]) => void;
  loading: boolean;
  onRefresh: () => void;
  canExport: boolean;
  onExport: () => void;
  // null: read-only table, no Insert menu.
  insert: { disabled: boolean; canDuplicate: boolean; onNew: () => void; onDuplicate: () => void } | null;
};

// Grid toolbar: filter, sort, export, refresh, insert.
export default function Toolbar({ columns, filters, addFilter, onFilters, sort, onSort, loading, onRefresh, canExport, onExport, insert }: Props) {
  const sortItems: MenuEntry[] = [
    ...(sort.length > 0 ? [{ label: "Remove sort", onSelect: () => onSort([]) }] : []),
    ...columns.flatMap((c) => [
      { label: `${c} ↑`, onSelect: () => onSort([{ column: c, desc: false }]) },
      { label: `${c} ↓`, onSelect: () => onSort([{ column: c, desc: true }]) },
    ]),
  ];
  const sortLabel = sort.length > 0 ? `Sort (${sort.length})` : "Sort";
  // "Data grid" board (.gbar): filter and sort on the left, then export, refresh, insert.
  return (
    <div className="flex flex-wrap items-center gap-2">
      <Filters columns={columns} applied={filters} add={addFilter} onApply={onFilters} />
      <Menu
        label={sortLabel}
        triggerClassName={buttonClass({ size: "sm", variant: "ghost" })}
        items={sortItems}
        align="start"
        disabled={columns.length === 0}
        trigger={
          <>
            <ArrowUpDown size={14} aria-hidden="true" />
            {sortLabel}
          </>
        }
      />
      <span className="flex-1" />
      <Button variant="ghost" size="sm" icon aria-label="Export this page as CSV" title="Export this page as CSV" disabled={!canExport} onClick={onExport}>
        <Download size={14} aria-hidden="true" />
      </Button>
      <Button variant="ghost" size="sm" icon aria-label="Refresh" title="Refresh" onClick={onRefresh} disabled={loading}>
        <RefreshCw size={14} aria-hidden="true" />
      </Button>
      {insert && (
        <Menu
          label="Insert"
          triggerClassName={buttonClass({ size: "sm" })}
          disabled={insert.disabled}
          align="end"
          items={[
            { label: "New row", onSelect: insert.onNew, shortcut: INSERT_SHORTCUT },
            { label: "Duplicate the selected row", onSelect: insert.onDuplicate, disabled: !insert.canDuplicate },
          ]}
          trigger={
            <>
              <Plus size={14} aria-hidden="true" />
              Insert
              <ChevronDown size={14} aria-hidden="true" />
            </>
          }
        />
      )}
    </div>
  );
}
