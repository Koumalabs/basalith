import { beforeEach, describe, expect, it } from "vitest";
import { closeTab, loadTabs, openPreview, pinTab, saveTabs } from "./tabs";
import type { ExplorerTab } from "./tabs";

const t = (table: string, pinned = false): ExplorerTab => ({ schema: "public", table, pinned });

beforeEach(() => sessionStorage.clear());

describe("tabs", () => {
  it("preview replaced, pinned kept", () => {
    let tabs = openPreview([], t("a"));
    tabs = openPreview(tabs, t("b"));
    expect(tabs).toEqual([t("b")]);
    tabs = pinTab(tabs, t("b"));
    tabs = openPreview(tabs, t("c"));
    expect(tabs).toEqual([t("b", true), t("c")]);
    tabs = openPreview(tabs, t("d"));
    expect(tabs).toEqual([t("b", true), t("d")]);
    expect(openPreview(tabs, t("b"))).toBe(tabs);
    expect(closeTab(tabs, t("d"))).toEqual([t("b", true)]);
  });

  it("pinning a table that is not open opens it pinned", () => {
    expect(pinTab([t("a")], t("z"))).toEqual([t("z", true)]);
  });

  it("persistence per project, tolerant to errors", () => {
    saveTabs("p1", [t("a", true), t("b")]);
    expect(loadTabs("p1")).toEqual([t("a", true), t("b")]);
    expect(loadTabs("p2")).toEqual([]);
    sessionStorage.setItem("basalith:explorer-tabs:p3", "{not json");
    expect(loadTabs("p3")).toEqual([]);
    sessionStorage.setItem("basalith:explorer-tabs:p4", JSON.stringify([{ schema: 1 }, null]));
    expect(loadTabs("p4")).toEqual([]);
  });
});
