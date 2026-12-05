import { useSyncExternalStore } from "react";
import type { DbTable } from "../../api-types";

// Tables already loaded by the explorer, so that ⌘K offers them without
// any extra request.
export type IndexedTable = { schema: string; table: DbTable };
type State = { project: string; bySchema: Map<string, IndexedTable[]>; items: IndexedTable[] } | null;

let state: State = null;
const listeners = new Set<() => void>();
const emit = () => listeners.forEach((l) => l());

export function setTableIndex(project: string, schema: string, tables: DbTable[]): void {
  const bySchema = new Map(state?.project === project ? state.bySchema : []);
  bySchema.set(schema, tables.map((table) => ({ schema, table })));
  state = { project, bySchema, items: [...bySchema.values()].flat() };
  emit();
}

export function clearTableIndex(project: string): void {
  if (state?.project !== project) return;
  state = null;
  emit();
}

const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => void listeners.delete(l);
};
const snapshot = () => state;

export function useTableIndex(project: string | undefined): IndexedTable[] {
  const s = useSyncExternalStore(subscribe, snapshot, snapshot);
  return project && s?.project === project ? s.items : EMPTY;
}
const EMPTY: IndexedTable[] = [];
