// Each consumer of a browser key reads its English key, and ignores the old
// French one. A rename on one side only would orphan the stored data.
import { beforeEach, describe, expect, it } from "vitest";
import { day, infoDismissed, securityHiddenToday } from "./layout/notices";
import { loadSaved, loadSplit, loadTabs } from "./pages/explorer/workspace";

beforeEach(() => localStorage.clear());

describe("storage consumers read their English key", () => {
  it("notices: the dismissed info of a version", () => {
    localStorage.setItem("basalith.maj.info.1.5.0", "1");
    expect(infoDismissed("1.5.0")).toBe(false);
    localStorage.setItem("basalith.updates.info.1.5.0", "1");
    expect(infoDismissed("1.5.0")).toBe(true);
    expect(infoDismissed("1.4.0")).toBe(false);
  });

  it("notices: the security notice hidden for today", () => {
    const now = new Date(2026, 10, 18, 12, 0);
    localStorage.setItem("basalith.maj.securite.masquee", day(now));
    expect(securityHiddenToday(now)).toBe(false);
    localStorage.setItem("basalith.updates.security.hidden", day(now));
    expect(securityHiddenToday(now)).toBe(true);
  });

  it("workspace: the SQL editor split", () => {
    localStorage.setItem("basalith.sql.partage", "70");
    expect(loadSplit()).toBe(50);
    localStorage.setItem("basalith.sql.share", "70");
    expect(loadSplit()).toBe(70);
  });

  it("workspace: the SQL tabs of an owner and a project", () => {
    const value = JSON.stringify({ tabs: [{ id: "a", title: "Mine", text: "select 42", ran: "" }], active: "a" });
    localStorage.setItem("basalith.sql.onglets.o|pilote", value);
    expect(loadTabs("o", "pilote").tabs.map((x) => x.text)).not.toEqual(["select 42"]);
    localStorage.setItem("basalith.sql.tabs.o|pilote", value);
    const t = loadTabs("o", "pilote");
    expect(t.tabs.map((x) => [x.title, x.text])).toEqual([["Mine", "select 42"]]);
  });

  it("workspace: the kept queries of an owner and a project", () => {
    const value = JSON.stringify([{ id: "k", name: "Count", text: "select count(*)", at: 1 }]);
    localStorage.setItem("basalith.sql.gardees.o|pilote", value);
    expect(loadSaved("o", "pilote")).toEqual([]);
    localStorage.setItem("basalith.sql.kept.o|pilote", value);
    expect(loadSaved("o", "pilote")).toEqual([{ id: "k", name: "Count", text: "select count(*)", at: 1 }]);
  });
});
