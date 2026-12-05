// The workspace of the SQL editor: query tabs, saved queries
// and height split, kept in localStorage. Like the history
// (history.ts), every access is guarded: without storage, everything lives in memory.
import { dropDraft, loadDraft, sqlKey, wipeCount } from "./history";

// ran: the fingerprint of the text of the tab's last run ("modified" dot
// if the text's differs). Kept alone, it does not double the
// space taken in storage.
export type QueryTab = { id: string; title: string; text: string; ran: string };
export type Tabs = { tabs: QueryTab[]; active: string };
export type Saved = { id: string; name: string; text: string; at: number };

export const TABS_MAX = 20;
export const SAVED_MAX = 100;
// A kept text (tab or saved query): 50,000 characters at most.
export const TEXT_MAX = 50_000;
export const NAME_MAX = 80;
export const SPLIT_MIN = 20;
export const SPLIT_MAX = 80;
export const SPLIT_STEP = 5;
export const SPLIT_DEFAULT = 50;
const SPLIT_KEY = "basalith.sql.share";

let seq = 0;
const newId = () => `${Date.now().toString(36)}-${(seq++).toString(36)}-${Math.random().toString(36).slice(2, 8)}`;

const read = (k: string): string | null => readOr(k, null);
// undefined: unreadable storage (blocked), distinct from a missing key (null).
function readOr<T>(k: string, fail: T): string | null | T {
  try {
    return localStorage.getItem(k);
  } catch {
    return fail;
  }
}
// False when the write failed (full or blocked storage): the caller says so.
// After a wipe (sign-out), nothing is written, without it being a failure.
const write = (k: string, v: string, gen: number): boolean => {
  if (gen !== wipeCount()) return true;
  try {
    localStorage.setItem(k, v);
    return true;
  } catch {
    return false;
  }
};

// Fingerprint of a text: its length and two 32-bit FNV-1a hashes.
const FP = /^#\d+\.[0-9a-z]+\.[0-9a-z]+$/;
export function fingerprint(text: string): string {
  let a = 0x811c9dc5;
  let b = 0x01000193 ^ 0x5bd1e995;
  for (let i = 0; i < text.length; i++) {
    const c = text.charCodeAt(i);
    a = Math.imul(a ^ c, 0x01000193);
    b = Math.imul(b ^ c, 0x01000193) ^ (b >>> 15);
  }
  return `#${text.length}.${(a >>> 0).toString(36)}.${(b >>> 0).toString(36)}`;
}
const EMPTY_FP = fingerprint("");
const parse = (raw: string | null): unknown => {
  try {
    return raw ? JSON.parse(raw) : null;
  } catch {
    return null;
  }
};
const str = (v: unknown) => typeof v === "string";

const UNTITLED = /^Untitled (\d+)$/;

export function untitled(t: Tabs): string {
  let n = 0;
  for (const x of t.tabs) {
    const m = UNTITLED.exec(x.title);
    if (m) n = Math.max(n, Number(m[1]));
  }
  return `Untitled ${n + 1}`;
}

const fresh = (title: string, text = "", ran = ""): QueryTab => ({ id: newId(), title, text, ran: ran === "" ? EMPTY_FP : fingerprint(ran) });
const single = (text = ""): Tabs => {
  const t = fresh("Untitled 1", text);
  return { tabs: [t], active: t.id };
};

export function loadTabs(owner: string, project: string): Tabs {
  const raw = read(sqlKey("tabs", owner, project));
  if (raw === null) {
    // First open: the draft from before the tabs goes into the first one.
    // Written right away, before deleting the draft: a second read (React's double
    // render) finds the same tab, and without storage the draft stays.
    const t = single(loadDraft(owner, project));
    saveTabs(owner, project, t, wipeCount());
    if (read(sqlKey("tabs", owner, project)) !== null) dropDraft(owner, project);
    return t;
  }
  return parseTabs(raw) ?? single();
}

// The tabs of a kept text; null if none is valid.
export function parseTabs(raw: string | null): Tabs | null {
  const v = parse(raw) as { tabs?: unknown; active?: unknown } | null;
  const list = Array.isArray(v?.tabs) ? v.tabs : [];
  const seen = new Set<string>();
  const tabs: QueryTab[] = [];
  for (const x of list as Record<string, unknown>[]) {
    if (!x || !str(x.id) || !str(x.title) || !str(x.text) || seen.has(x.id as string)) continue;
    seen.add(x.id as string);
    // Old format: ran kept in full, read back as its fingerprint.
    const ran = str(x.ran) ? (x.ran as string) : "";
    tabs.push({ id: x.id as string, title: x.title as string, text: x.text as string, ran: FP.test(ran) ? ran : fingerprint(ran) });
    if (tabs.length === TABS_MAX) break;
  }
  if (tabs.length === 0) return null;
  const active = tabs.some((t) => t.id === v?.active) ? (v!.active as string) : tabs[0].id;
  return { tabs, active };
}

// The tabs as another window may have written them; null without a readable list.
export const readTabs = (owner: string, project: string): Tabs | null => parseTabs(readOr(sqlKey("tabs", owner, project), null));

// Two windows on the same database share their tabs, merged by
// id. touched: the tabs changed here since the last write
// (they keep their version); closed: those closed here (they do not come back).
// A tab this window has not touched takes the version from elsewhere, and
// closes if it was closed elsewhere. The active tab stays the one from here.
const same = (a: QueryTab, b: QueryTab) => a.title === b.title && a.text === b.text && a.ran === b.ran;

export function mergeTabs(mine: Tabs, theirs: Tabs | null, touched: ReadonlySet<string>, closed: ReadonlySet<string>): Tabs {
  if (theirs === null) return mine;
  const other = new Map(theirs.tabs.map((t) => [t.id, t]));
  const out: QueryTab[] = [];
  for (const t of mine.tabs) {
    const o = other.get(t.id);
    if (touched.has(t.id) || (o && same(o, t))) out.push(t);
    else if (o) out.push(o);
  }
  const have = new Set(out.map((t) => t.id));
  for (const t of theirs.tabs) if (!have.has(t.id) && !closed.has(t.id) && !mine.tabs.some((x) => x.id === t.id)) out.push(t);
  const tabs = out.slice(0, TABS_MAX);
  if (tabs.length === 0) return mine;
  // Nothing changed: the same list, so the caller has nothing to redo.
  if (tabs.length === mine.tabs.length && tabs.every((t, i) => t === mine.tabs[i])) return mine;
  if (tabs.some((t) => t.id === mine.active)) return { tabs, active: mine.active };
  const i = Math.max(0, mine.tabs.findIndex((t) => t.id === mine.active));
  return { tabs, active: tabs[Math.min(i, tabs.length - 1)].id };
}

export function saveTabs(owner: string, project: string, t: Tabs, gen: number): boolean {
  const tabs = t.tabs.slice(0, TABS_MAX).map((x) => ({ ...x, text: x.text.slice(0, TEXT_MAX) }));
  return write(sqlKey("tabs", owner, project), JSON.stringify({ tabs, active: t.active }), gen);
}

// The tab has just been run with this text.
export const ranWith = (tab: QueryTab, text: string): QueryTab => ({ ...tab, ran: fingerprint(text) });

// One more tab, active; null when there are already 20. clean: the text comes
// from a saved query, the tab is not "modified" until it is touched.
export function newTab(t: Tabs, text = "", title?: string, clean = false): Tabs | null {
  if (t.tabs.length >= TABS_MAX) return null;
  const x = fresh(title ?? untitled(t), text, clean ? text : "");
  return { tabs: [...t.tabs, x], active: x.id };
}

// Close: the right neighbor (otherwise the left one) becomes active; one tab always remains.
export function closeTab(t: Tabs, id: string): Tabs {
  const i = t.tabs.findIndex((x) => x.id === id);
  if (i < 0) return t;
  const tabs = t.tabs.filter((x) => x.id !== id);
  if (tabs.length === 0) return single();
  if (t.active !== id) return { tabs, active: t.active };
  return { tabs, active: tabs[Math.min(i, tabs.length - 1)].id };
}

// One fingerprint per text already seen: typing only recomputes for the touched tab.
const fpCache = new Map<string, string>();
const fpOf = (text: string) => {
  let f = fpCache.get(text);
  if (f === undefined) {
    f = fingerprint(text);
    if (fpCache.size >= 32) fpCache.delete(fpCache.keys().next().value!);
    fpCache.set(text, f);
  }
  return f;
};
export const isDirty = (tab: QueryTab) => fpOf(tab.text) !== tab.ran;

export const needsConfirm = (tab: QueryTab, saved: Saved[]) => tab.text.trim() !== "" && !saved.some((s) => s.text === tab.text);

// Saved queries.

export const loadSaved = (owner: string, project: string): Saved[] => parseSaved(read(sqlKey("kept", owner, project)));

export function parseSaved(raw: string | null): Saved[] {
  const v = parse(raw);
  if (!Array.isArray(v)) return [];
  return (v as Record<string, unknown>[])
    .filter((x) => x && str(x.id) && str(x.name) && str(x.text) && typeof x.at === "number")
    .slice(0, SAVED_MAX) as Saved[];
}

// Changes the saved queries starting from the re-read list (another window may
// have saved, renamed or deleted some: op acts by id), or from the one in
// memory if storage is unreadable. Returns op's refusal as is.
export function changeSaved(owner: string, project: string, memory: Saved[], op: (l: Saved[]) => Saved[] | string, gen: number): { list: Saved[]; ok: boolean } | string {
  const raw = readOr(sqlKey("kept", owner, project), undefined);
  const base = raw === undefined ? memory : parseSaved(raw);
  const list = op(base);
  if (typeof list === "string") return list;
  return { list, ok: saveSaved(owner, project, list, gen) };
}

export function saveSaved(owner: string, project: string, list: Saved[], gen: number): boolean {
  return write(sqlKey("kept", owner, project), JSON.stringify(list.slice(0, SAVED_MAX)), gen);
}

const cleanName = (name: string) => name.trim().slice(0, NAME_MAX);

// The list with the new query at the top, or the reason for the refusal.
export function addSaved(list: Saved[], name: string, text: string, now: number): Saved[] | string {
  const n = cleanName(name);
  if (n === "") return "Give the query a name.";
  if (text.trim() === "") return "The query is empty: nothing to save.";
  if (text.length > TEXT_MAX) return "Too long to save: 50,000 characters at most.";
  if (list.length >= SAVED_MAX) return "At most 100 saved queries: delete one first.";
  return [{ id: newId(), name: n, text, at: now }, ...list];
}

export function renameSaved(list: Saved[], id: string, name: string): Saved[] {
  const n = cleanName(name);
  if (n === "") return list;
  return list.map((s) => (s.id === id ? { ...s, name: n } : s));
}

export const removeSaved = (list: Saved[], id: string): Saved[] => list.filter((s) => s.id !== id);

// Height split between the editor and the bottom pane, in % for the editor.

export function clampSplit(n: number): number {
  if (!Number.isFinite(n)) return SPLIT_DEFAULT;
  const r = Math.round(n / SPLIT_STEP) * SPLIT_STEP;
  return Math.min(SPLIT_MAX, Math.max(SPLIT_MIN, r));
}

export function loadSplit(): number {
  const raw = read(SPLIT_KEY);
  return raw === null || raw.trim() === "" ? SPLIT_DEFAULT : clampSplit(Number(raw));
}

export function saveSplit(n: number): void {
  write(SPLIT_KEY, String(clampSplit(n)), wipeCount());
}
