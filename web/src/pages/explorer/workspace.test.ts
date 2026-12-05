import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  addSaved, clampSplit, closeTab, isDirty, loadSaved, loadSplit, loadTabs, needsConfirm, newTab, removeSaved, renameSaved,
  saveSaved, saveSplit, saveTabs, TABS_MAX, TEXT_MAX, untitled, fingerprint, mergeTabs, changeSaved,
} from "./workspace";
import type { Saved, Tabs } from "./workspace";
import { clearSqlStorage, wipeCount } from "./history";

const O = "admin@x.fr";
const P = "pilote";
const key = (kind: string) => `basalith.sql.${kind}.${encodeURIComponent(O)}|${P}`;

beforeEach(() => localStorage.clear());
afterEach(() => vi.restoreAllMocks());

// ran: the text of the last run, kept by its fingerprint.
const tab = (id: string, text = "", ran = "", title = id) => ({ id, title, text, ran: fingerprint(ran) });

describe("tabs", () => {
  it("first open with nothing: one empty Untitled 1 tab", () => {
    const t = loadTabs(O, P);
    expect(t.tabs).toHaveLength(1);
    expect(t.tabs[0]).toMatchObject({ title: "Untitled 1", text: "", ran: fingerprint("") });
    expect(t.active).toBe(t.tabs[0].id);
  });

  it("picks up the old draft in the first tab, then deletes its key", () => {
    localStorage.setItem(key("draft"), "select 1");
    const t = loadTabs(O, P);
    expect(t.tabs[0]).toMatchObject({ title: "Untitled 1", text: "select 1", ran: fingerprint("") });
    expect(isDirty(t.tabs[0])).toBe(true);
    expect(localStorage.getItem(key("draft"))).toBeNull();
    // Written right away: a second read (React's double render) finds the same tab.
    expect(loadTabs(O, P)).toEqual(t);
  });

  it("round trip through storage, tabs and active tab", () => {
    const t: Tabs = { tabs: [tab("a", "select 1", "select 1", "Ventes"), tab("b", "x")], active: "b" };
    saveTabs(O, P, t, wipeCount());
    expect(loadTabs(O, P)).toEqual(t);
    // Written tabs come before an old draft.
    localStorage.setItem(key("draft"), "vieux");
    expect(loadTabs(O, P)).toEqual(t);
  });

  it("a text that is too long is kept only up to 50,000 characters; the last run, by its fingerprint", () => {
    const long = "x".repeat(TEXT_MAX + 10);
    saveTabs(O, P, { tabs: [tab("a", long, long)], active: "a" }, wipeCount());
    const back = loadTabs(O, P).tabs[0];
    expect(back.text).toHaveLength(TEXT_MAX);
    expect(TEXT_MAX).toBe(50_000);
    // The executed text is not copied: its fingerprint is enough for the "modified" dot.
    expect(localStorage.getItem(key("tabs"))!.length).toBeLessThan(TEXT_MAX + 200);
    expect(isDirty({ ...back, text: long })).toBe(false);
    expect(isDirty({ ...back, text: "y" })).toBe(true);
  });

  it("old format (ran in full): read back as a fingerprint", () => {
    localStorage.setItem(key("tabs"), JSON.stringify({ tabs: [{ id: "a", title: "A", text: "select 1", ran: "select 1" }], active: "a" }));
    expect(isDirty(loadTabs(O, P).tabs[0])).toBe(false);
  });

  it("full storage: saveTabs and saveSaved say so", () => {
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new DOMException("plein", "QuotaExceededError"); });
    expect(saveTabs(O, P, { tabs: [tab("a", "x")], active: "a" }, wipeCount())).toBe(false);
    expect(saveSaved(O, P, [], wipeCount())).toBe(false);
    vi.restoreAllMocks();
    expect(saveTabs(O, P, { tabs: [tab("a", "x")], active: "a" }, wipeCount())).toBe(true);
    expect(saveSaved(O, P, [], wipeCount())).toBe(true);
  });

  it("damaged data: invalid JSON, invalid entries, unknown active tab, more than 20 tabs", () => {
    localStorage.setItem(key("tabs"), "{not json");
    expect(loadTabs(O, P).tabs).toHaveLength(1);

    const many = Array.from({ length: 25 }, (_, i) => tab(`t${i}`, `select ${i}`));
    localStorage.setItem(key("tabs"), JSON.stringify({ tabs: [...many, { id: 3 }, null], active: "unknown" }));
    const t = loadTabs(O, P);
    expect(t.tabs).toHaveLength(TABS_MAX);
    expect(t.active).toBe("t0");

    localStorage.setItem(key("tabs"), JSON.stringify({ tabs: [], active: "x" }));
    expect(loadTabs(O, P).tabs).toHaveLength(1);
  });

  it("storage that throws: one tab in memory, no exception", () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("blocked"); });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("blocked"); });
    vi.spyOn(Storage.prototype, "removeItem").mockImplementation(() => { throw new Error("blocked"); });
    const t = loadTabs(O, P);
    expect(t.tabs).toHaveLength(1);
    expect(() => saveTabs(O, P, t, wipeCount())).not.toThrow();
    expect(loadSaved(O, P)).toEqual([]);
    expect(() => saveSaved(O, P, [], wipeCount())).not.toThrow();
    expect(loadSplit()).toBe(50);
    expect(() => saveSplit(40)).not.toThrow();
  });

  it("after a wipe (sign-out), a write started before writes nothing", () => {
    const gen = wipeCount();
    clearSqlStorage();
    saveTabs(O, P, { tabs: [tab("a", "select 1")], active: "a" }, gen);
    saveSaved(O, P, [{ id: "s", name: "n", text: "t", at: 1 }], gen);
    expect(Object.keys(localStorage).filter((k) => k.startsWith("basalith.sql."))).toEqual([]);
  });

  it("clearSqlStorage wipes tabs, saved queries and split", () => {
    saveTabs(O, P, { tabs: [tab("a", "x")], active: "a" }, wipeCount());
    saveSaved(O, P, [{ id: "s", name: "n", text: "t", at: 1 }], wipeCount());
    saveSplit(40);
    clearSqlStorage();
    expect(Object.keys(localStorage).filter((k) => k.startsWith("basalith.sql."))).toEqual([]);
  });

  it("newTab: Untitled N follows the largest N, becomes active, stops at 20", () => {
    let t: Tabs = { tabs: [tab("a", "", "", "Untitled 1"), tab("b", "", "", "Ventes"), tab("c", "", "", "Untitled 4")], active: "a" };
    expect(untitled(t)).toBe("Untitled 5");
    const n = newTab(t, "select 2")!;
    expect(n.tabs).toHaveLength(4);
    expect(n.tabs[3]).toMatchObject({ title: "Untitled 5", text: "select 2", ran: fingerprint("") });
    expect(n.active).toBe(n.tabs[3].id);
    expect(newTab(t, "", "Clients")!.tabs[3].title).toBe("Clients");
    // Opened from the saved queries: not "modified".
    expect(isDirty(newTab(t, "select 1", "Clients", true)!.tabs[3])).toBe(false);
    t = { tabs: Array.from({ length: TABS_MAX }, (_, i) => tab(`t${i}`)), active: "t0" };
    expect(newTab(t)).toBeNull();
  });

  it("closeTab: the neighbor tab becomes active; closing the last one opens a new one", () => {
    const t: Tabs = { tabs: [tab("a"), tab("b"), tab("c")], active: "b" };
    expect(closeTab(t, "b")).toMatchObject({ active: "c" });
    expect(closeTab({ ...t, active: "c" }, "c")).toMatchObject({ active: "b" });
    expect(closeTab(t, "a")).toMatchObject({ active: "b" });
    const last = closeTab({ tabs: [tab("a", "x", "", "Untitled 3")], active: "a" }, "a");
    expect(last.tabs).toHaveLength(1);
    expect(last.tabs[0]).toMatchObject({ title: "Untitled 1", text: "" });
    expect(last.active).toBe(last.tabs[0].id);
  });

  it("isDirty: text different from the last run; needsConfirm: non-empty text that no saved query contains", () => {
    expect(isDirty(tab("a", "", ""))).toBe(false);
    expect(isDirty(tab("a", "select 1", "select 1"))).toBe(false);
    expect(isDirty(tab("a", "select 2", "select 1"))).toBe(true);
    const saved: Saved[] = [{ id: "s", name: "n", text: "select 1", at: 1 }];
    expect(needsConfirm(tab("a", "  \n"), saved)).toBe(false);
    expect(needsConfirm(tab("a", "select 1"), saved)).toBe(false);
    expect(needsConfirm(tab("a", "select 3"), saved)).toBe(true);
  });
});

describe("saved queries", () => {
  it("save, rename, delete, and the round trip per database", () => {
    let list = addSaved([], "  Monthly sales  ", "select 1", 10);
    expect(Array.isArray(list)).toBe(true);
    list = list as Saved[];
    expect(list[0]).toMatchObject({ name: "Monthly sales", text: "select 1", at: 10 });
    list = renameSaved(list, list[0].id, "Ventes");
    expect(list[0].name).toBe("Ventes");
    saveSaved(O, P, list, wipeCount());
    expect(loadSaved(O, P)).toEqual(list);
    expect(loadSaved(O, "autre")).toEqual([]);
    expect(localStorage.getItem(key("kept"))).not.toBeNull();
    expect(removeSaved(list, list[0].id)).toEqual([]);
  });

  it("refusals are said: empty name, empty text, text too long, 100 saved", () => {
    expect(addSaved([], " ", "select 1", 1)).toBe("Give the query a name.");
    expect(addSaved([], "a", "  ", 1)).toBe("The query is empty: nothing to save.");
    expect(addSaved([], "a", "x".repeat(TEXT_MAX + 1), 1)).toBe("Too long to save: 50,000 characters at most.");
    const full = Array.from({ length: 100 }, (_, i) => ({ id: `s${i}`, name: `n${i}`, text: "t", at: i }));
    expect(addSaved(full, "a", "select 1", 1)).toBe("At most 100 saved queries: delete one first.");
  });

  it("a name is cut at 80 characters", () => {
    const list = addSaved([], "n".repeat(120), "select 1", 1) as Saved[];
    expect(list[0].name).toHaveLength(80);
    expect(renameSaved(list, list[0].id, "m".repeat(120))[0].name).toHaveLength(80);
  });
});

describe("split", () => {
  it("clampSplit rounds to a step of 5 and bounds between 20 and 80", () => {
    expect(clampSplit(13)).toBe(20);
    expect(clampSplit(47)).toBe(45);
    expect(clampSplit(48)).toBe(50);
    expect(clampSplit(99)).toBe(80);
    expect(clampSplit(Number.NaN)).toBe(50);
  });

  it("kept under basalith.sql.share, 50 by default, damaged value brought back within bounds", () => {
    expect(loadSplit()).toBe(50);
    saveSplit(35);
    expect(localStorage.getItem("basalith.sql.share")).toBe("35");
    expect(loadSplit()).toBe(35);
    localStorage.setItem("basalith.sql.share", "97");
    expect(loadSplit()).toBe(80);
    localStorage.setItem("basalith.sql.share", "abc");
    expect(loadSplit()).toBe(50);
  });
});

describe("two windows on the same database", () => {
  const T = (ids: string[], active = ids[0], text = (id: string) => `select '${id}'`): Tabs => ({ tabs: ids.map((id) => tab(id, text(id))), active });
  const none = new Set<string>();

  it("mergeTabs: without a readable kept list, the window keeps its tabs", () => {
    const mine = T(["a", "b"]);
    expect(mergeTabs(mine, null, none, none)).toBe(mine);
  });

  it("mergeTabs: tabs opened elsewhere are added, except those closed here", () => {
    const got = mergeTabs(T(["a"]), T(["a", "x", "y"]), none, new Set(["y"]));
    expect(got.tabs.map((t) => t.id)).toEqual(["a", "x"]);
    expect(got.active).toBe("a");
  });

  it("mergeTabs: a tab touched here keeps its text; otherwise the one from elsewhere", () => {
    const mine = T(["a", "b"], "a", (id) => `ici ${id}`);
    const theirs = T(["a", "b"], "b", (id) => `ailleurs ${id}`);
    const got = mergeTabs(mine, theirs, new Set(["a"]), none);
    expect(got.tabs.map((t) => t.text)).toEqual(["ici a", "ailleurs b"]);
    // The active tab stays this window's.
    expect(got.active).toBe("a");
  });

  it("mergeTabs: closed elsewhere and not touched here, it closes; touched here, it stays", () => {
    expect(mergeTabs(T(["a", "b"], "b"), T(["a"]), none, none)).toMatchObject({ active: "a" });
    expect(mergeTabs(T(["a", "b"], "b"), T(["a"]), none, none).tabs.map((t) => t.id)).toEqual(["a"]);
    expect(mergeTabs(T(["a", "b"]), T(["a"]), new Set(["b"]), none).tabs.map((t) => t.id)).toEqual(["a", "b"]);
  });

  it("mergeTabs: 20 tabs at most", () => {
    const ids = Array.from({ length: 15 }, (_, i) => `m${i}`);
    const other = Array.from({ length: 15 }, (_, i) => `o${i}`);
    expect(mergeTabs(T(ids), T(other), new Set(ids), none).tabs).toHaveLength(TABS_MAX);
  });

  it("changeSaved re-reads the list before writing: a query saved elsewhere is not overwritten", () => {
    const here: Saved[] = [];
    // The other window saved "Elsewhere" since this one read the list.
    saveSaved(O, P, [{ id: "o", name: "Elsewhere", text: "select 2", at: 1 }], wipeCount());
    const r = changeSaved(O, P, here, (l) => addSaved(l, "Here", "select 1", 2), wipeCount());
    expect(r).not.toBeTypeOf("string");
    const { list, ok } = r as { list: Saved[]; ok: boolean };
    expect(ok).toBe(true);
    expect(list.map((s) => s.name)).toEqual(["Here", "Elsewhere"]);
    expect(loadSaved(O, P).map((s) => s.name)).toEqual(["Here", "Elsewhere"]);
    // Renaming or deleting applies to the re-read list, by id.
    const back = changeSaved(O, P, [], (l) => removeSaved(l, "o"), wipeCount()) as { list: Saved[] };
    expect(back.list.map((s) => s.name)).toEqual(["Here"]);
    // A refusal is returned as is.
    expect(changeSaved(O, P, [], (l) => addSaved(l, "", "x", 3), wipeCount())).toBe("Give the query a name.");
  });

  it("changeSaved without readable storage: starts from the in-memory list", () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("blocked"); });
    const here: Saved[] = [{ id: "s", name: "Memory", text: "select 1", at: 1 }];
    const r = changeSaved(O, P, here, (l) => renameSaved(l, "s", "Renamed"), wipeCount()) as { list: Saved[] };
    expect(r.list.map((s) => s.name)).toEqual(["Renamed"]);
  });
});
