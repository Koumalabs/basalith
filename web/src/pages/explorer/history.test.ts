import { afterEach, describe, expect, it, vi } from "vitest";
import { capEntry, clearHistory, clearSqlStorage, ENTRY_MAX_BYTES, loadDraft, loadHistory, pushHistory, saveDraft, TRUNCATION_MARK, WIPE_KEY, wipeCount } from "./history";

const A = "admin@x.fr";

afterEach(() => {
  vi.restoreAllMocks();
  localStorage.clear();
});

describe("history", () => {
  it("50 entries, most recent first, unavailable storage without error", () => {
    for (let i = 0; i < 60; i++) pushHistory(A, "pilote", { sql: `select ${i}`, at: i, ok: i % 2 === 0 }, wipeCount());
    const h = loadHistory(A, "pilote");
    expect(h).toHaveLength(50);
    expect(h[0].sql).toBe("select 59");
    expect(h[49].sql).toBe("select 10");
    expect(h[0].ok).toBe(false);
    expect(loadHistory(A, "autre")).toEqual([]);

    clearHistory(A, "pilote");
    expect(loadHistory(A, "pilote")).toEqual([]);

    // Storage unavailable (private browsing, blocked access): no exception.
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("denied"); });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("denied"); });
    vi.spyOn(Storage.prototype, "removeItem").mockImplementation(() => { throw new Error("denied"); });
    expect(loadHistory(A, "pilote")).toEqual([]);
    expect(pushHistory(A, "pilote", { sql: "select 1", at: 1, ok: true }, wipeCount())).toHaveLength(1);
    expect(() => clearHistory(A, "pilote")).not.toThrow();
    expect(loadDraft(A, "pilote")).toBe("");
    expect(() => saveDraft(A, "pilote", "x", wipeCount())).not.toThrow();
  });

  it("ignores corrupted stored content", () => {
    localStorage.setItem(`basalith.sql.history.${encodeURIComponent(A)}|pilote`, "{not json");
    expect(loadHistory(A, "pilote")).toEqual([]);
    localStorage.setItem(`basalith.sql.history.${encodeURIComponent(A)}|pilote`, JSON.stringify([{ sql: 1 }, { sql: "ok", at: 3, ok: true }]));
    expect(loadHistory(A, "pilote")).toEqual([{ sql: "ok", at: 3, ok: true }]);
  });

  it("the draft is kept per project", () => {
    saveDraft(A, "a", "select 1", wipeCount());
    saveDraft(A, "b", "select 2", wipeCount());
    expect(loadDraft(A, "a")).toBe("select 1");
    expect(loadDraft(A, "b")).toBe("select 2");
  });

  it("keys tell administrators apart", () => {
    saveDraft("a@x", "p", "un", wipeCount());
    saveDraft("b@x", "p", "deux", wipeCount());
    expect(loadDraft("a@x", "p")).toBe("un");
    expect(loadDraft("b@x", "p")).toBe("deux");
  });

  it("an entry is capped at 8 KB with a visible marker", () => {
    const big = "é".repeat(20000);
    const capped = capEntry(big);
    expect(new TextEncoder().encode(capped).length).toBeLessThanOrEqual(ENTRY_MAX_BYTES);
    expect(capped.endsWith(TRUNCATION_MARK)).toBe(true);
    expect(capped.endsWith("\n-- […] truncated to 8 KB in the history")).toBe(true);
    expect(capEntry("select 1")).toBe("select 1");
    const h = pushHistory(A, "pilote", { sql: big, at: 1, ok: true }, wipeCount());
    expect(h[0].sql.endsWith(TRUNCATION_MARK)).toBe(true);
  });

  it("full quota: drops the oldest and retries once", () => {
    for (let i = 0; i < 10; i++) pushHistory(A, "pilote", { sql: `select ${i}`, at: i, ok: true }, wipeCount());
    const real = Storage.prototype.setItem;
    let calls = 0;
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(function (this: Storage, k: string, v: string) {
      calls++;
      if (calls === 1) throw new DOMException("full", "QuotaExceededError");
      real.call(this, k, v);
    });
    const h = pushHistory(A, "pilote", { sql: "select 99", at: 99, ok: true }, wipeCount());
    expect(calls).toBe(2);
    expect(h[0].sql).toBe("select 99");
    expect(h.length).toBeLessThan(11);
    expect(loadHistory(A, "pilote")).toEqual(h);
  });

  it("a write started before a wipe is ignored", () => {
    const gen = wipeCount();
    clearSqlStorage();
    expect(pushHistory(A, "p", { sql: "x", at: 1, ok: true }, gen)).toEqual([]);
    saveDraft(A, "p", "x", gen);
    expect(Object.keys(localStorage)).toEqual([WIPE_KEY]);
    saveDraft(A, "p", "y", wipeCount());
    expect(loadDraft(A, "p")).toBe("y");
  });

  it("a wipe done in another window counts here too", () => {
    const n = wipeCount();
    // Another window signs out: only the storage event arrives here.
    window.dispatchEvent(new StorageEvent("storage", { key: WIPE_KEY, newValue: "123", storageArea: localStorage }));
    expect(wipeCount()).toBe(n + 1);
    // localStorage.clear() elsewhere (null key): wipe too.
    window.dispatchEvent(new StorageEvent("storage", { key: null, storageArea: localStorage }));
    expect(wipeCount()).toBe(n + 2);
    // Another key, or another storage: nothing.
    window.dispatchEvent(new StorageEvent("storage", { key: "basalith.sql.history.x|p", newValue: "[]", storageArea: localStorage }));
    window.dispatchEvent(new StorageEvent("storage", { key: null, storageArea: sessionStorage }));
    expect(wipeCount()).toBe(n + 2);
  });

  it("clearSqlStorage warns the other windows through a key without SQL", () => {
    clearSqlStorage();
    expect(localStorage.getItem(WIPE_KEY)).toMatch(/^\d+$/);
  });

  it("clearSqlStorage wipes all basalith.sql.* keys and nothing else", () => {
    saveDraft(A, "p", "x", wipeCount());
    pushHistory(A, "p", { sql: "x", at: 1, ok: true }, wipeCount());
    localStorage.setItem("autre", "garde");
    const n = wipeCount();
    clearSqlStorage();
    expect(wipeCount()).toBe(n + 1);
    expect(loadDraft(A, "p")).toBe("");
    expect(loadHistory(A, "p")).toEqual([]);
    expect(localStorage.getItem("autre")).toBe("garde");
  });
});
