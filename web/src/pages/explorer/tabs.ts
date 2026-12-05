// Explorer tabs: at most one preview tab (italic), replaced
// by the next click; a double-click or an edit pins it.

export type ExplorerTab = { schema: string; table: string; pinned: boolean };

export const sameTab = (a: { schema: string; table: string }, b: { schema: string; table: string }) =>
  a.schema === b.schema && a.table === b.table;

export function tabKey(t: { schema: string; table: string }): string {
  return JSON.stringify([t.schema, t.table]);
}

// Opens the table: no effect if it is already open, otherwise it takes the
// place of the preview tab, or is added at the end.
export function openPreview(tabs: ExplorerTab[], t: { schema: string; table: string }): ExplorerTab[] {
  if (tabs.some((x) => sameTab(x, t))) return tabs;
  const fresh: ExplorerTab = { schema: t.schema, table: t.table, pinned: false };
  const at = tabs.findIndex((x) => !x.pinned);
  if (at < 0) return [...tabs, fresh];
  return tabs.map((x, i) => (i === at ? fresh : x));
}

// Pins the table, opening it first if needed.
export function pinTab(tabs: ExplorerTab[], t: { schema: string; table: string }): ExplorerTab[] {
  const open = openPreview(tabs, t);
  return open.map((x) => (sameTab(x, t) && !x.pinned ? { ...x, pinned: true } : x));
}

export function closeTab(tabs: ExplorerTab[], t: { schema: string; table: string }): ExplorerTab[] {
  return tabs.filter((x) => !sameTab(x, t));
}

const storageKey = (project: string) => `basalith:explorer-tabs:${project}`;

export function loadTabs(project: string): ExplorerTab[] {
  try {
    const raw = sessionStorage.getItem(storageKey(project));
    if (!raw) return [];
    const v: unknown = JSON.parse(raw);
    if (!Array.isArray(v)) return [];
    const out: ExplorerTab[] = [];
    for (const x of v) {
      if (x && typeof x.schema === "string" && typeof x.table === "string" && !out.some((o) => sameTab(o, x))) {
        out.push({ schema: x.schema, table: x.table, pinned: x.pinned === true });
      }
    }
    // Only one preview: we keep the last one.
    const lastPreview = out.map((t) => t.pinned).lastIndexOf(false);
    return out.filter((t, i) => t.pinned || i === lastPreview);
  } catch {
    return [];
  }
}

export function saveTabs(project: string, tabs: ExplorerTab[]): void {
  try {
    sessionStorage.setItem(storageKey(project), JSON.stringify(tabs));
  } catch {
    // storage unavailable: the tabs will not survive a reload.
  }
}
