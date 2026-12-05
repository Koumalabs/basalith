// History and draft of the SQL editor: per project, in localStorage.
// Storage can be missing or throw (private browsing, blocked access): every
// access is guarded, and the editor works without it.
// stopped: stopped by the user ("Stop"), neither a success nor a SQL error.
export type HistoryEntry = { sql: string; at: number; ok: boolean; stopped?: boolean };

export const HISTORY_MAX = 50;

// Keys per administrator and per project: two accounts in the same browser do not
// read each other's SQL.
const PREFIX = "basalith.sql.";
const scope = (owner: string, project: string) => `${encodeURIComponent(owner)}|${project}`;
// Key of an editor store (history, draft, tabs, kept) for an account and a database.
export const sqlKey = (kind: string, owner: string, project: string) => `${PREFIX}${kind}.${scope(owner, project)}`;
const hKey = (owner: string, project: string) => sqlKey("history", owner, project);
const dKey = (owner: string, project: string) => sqlKey("draft", owner, project);

// A history entry does not exceed 8 KB; beyond that, it is cut and
// says so in its text.
export const ENTRY_MAX_BYTES = 8 * 1024;
export const TRUNCATION_MARK = "\n-- […] truncated to 8 KB in the history";

export function capEntry(sql: string): string {
  const enc = new TextEncoder();
  if (enc.encode(sql).length <= ENTRY_MAX_BYTES) return sql;
  const budget = ENTRY_MAX_BYTES - enc.encode(TRUNCATION_MARK).length;
  let cut = Math.min(sql.length, budget);
  while (cut > 0 && enc.encode(sql.slice(0, cut)).length > budget) cut--;
  // Do not cut a surrogate pair in two.
  if (cut > 0 && /[\ud800-\udbff]/.test(sql[cut - 1])) cut--;
  return sql.slice(0, cut) + TRUNCATION_MARK;
}

// On sign-out or session expiry: the typed SQL does not stay
// in the browser.
// Wipe counter: an editor opened before the wipe no longer writes its draft after.
let wipes = 0;
export const wipeCount = () => wipes;

// Set on every wipe, outside the basalith.sql.* keys and with no SQL: the
// other console windows receive the storage event and stop
// writing (deferred write, page close).
export const WIPE_KEY = "basalith.logout";

export function clearSqlStorage(): void {
  wipes++;
  try {
    const keys: string[] = [];
    for (let i = 0; i < localStorage.length; i++) {
      const k = localStorage.key(i);
      if (k?.startsWith(PREFIX)) keys.push(k);
    }
    for (const k of keys) localStorage.removeItem(k);
    localStorage.setItem(WIPE_KEY, String(Date.now()));
  } catch {
    /* storage unavailable */
  }
}

// Wipe done in another window: the sign-out key, or a
// localStorage.clear() (null key).
if (typeof window !== "undefined") {
  window.addEventListener("storage", (e) => {
    if (e.storageArea !== null && e.storageArea !== localStorageOrNull()) return;
    if (e.key === WIPE_KEY || e.key === null) wipes++;
  });
}
function localStorageOrNull(): Storage | null {
  try {
    return localStorage;
  } catch {
    return null;
  }
}

const valid = (e: unknown): e is HistoryEntry =>
  typeof e === "object" && e !== null &&
  typeof (e as HistoryEntry).sql === "string" &&
  typeof (e as HistoryEntry).at === "number" &&
  typeof (e as HistoryEntry).ok === "boolean" &&
  ((e as HistoryEntry).stopped === undefined || typeof (e as HistoryEntry).stopped === "boolean");

export function loadHistory(owner: string, project: string): HistoryEntry[] {
  try {
    const raw = localStorage.getItem(hKey(owner, project));
    const list: unknown = raw ? JSON.parse(raw) : [];
    return Array.isArray(list) ? list.filter(valid).slice(0, HISTORY_MAX) : [];
  } catch {
    return [];
  }
}

// Adds the entry at the top, keeps the 50 most recent and returns the resulting list
// (even if the write failed: the current session keeps its history).
// gen: value of wipeCount() read before the operation. If the quota is full, the oldest entries are dropped and we retry once.
export function pushHistory(owner: string, project: string, entry: HistoryEntry, gen: number): HistoryEntry[] {
  // Wiped since the caller started (sign-out, 401): nothing is written.
  if (gen !== wipes) return [];
  let next = [{ ...entry, sql: capEntry(entry.sql) }, ...loadHistory(owner, project)].slice(0, HISTORY_MAX);
  try {
    localStorage.setItem(hKey(owner, project), JSON.stringify(next));
    return next;
  } catch {
    /* quota full or storage unavailable */
  }
  next = next.slice(0, Math.max(1, Math.floor(next.length / 2)));
  try {
    localStorage.setItem(hKey(owner, project), JSON.stringify(next));
  } catch {
    /* still impossible: we keep the list in memory */
  }
  return next;
}

export function clearHistory(owner: string, project: string): void {
  try {
    localStorage.removeItem(hKey(owner, project));
  } catch {
    /* storage unavailable */
  }
}

export function loadDraft(owner: string, project: string): string {
  try {
    return localStorage.getItem(dKey(owner, project)) ?? "";
  } catch {
    return "";
  }
}

// The single draft from before the tabs: picked up once, then deleted.
export function dropDraft(owner: string, project: string): void {
  try {
    localStorage.removeItem(dKey(owner, project));
  } catch {
    /* storage unavailable */
  }
}

export function saveDraft(owner: string, project: string, text: string, gen: number): void {
  if (gen !== wipes) return;
  try {
    localStorage.setItem(dKey(owner, project), text);
  } catch {
    /* storage unavailable or full */
  }
}
