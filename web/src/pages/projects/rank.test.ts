import { describe, expect, it } from "vitest";
import type { Project } from "../../api-types";
import { causeLabel, causeTarget, causeWord, filterByName, sortByActivity, sortByConcern, watchList } from "./rank";

const p = (name: string, status: Project["status"] = "healthy"): Project =>
  ({ name, sizeBytes: 1, connections: 1, tables: 1, status, statusReason: "", statusCause: "" }) as Project;

describe("watchList", () => {
  it("alerts before warnings, by name, never the healthy ones", () => {
    const list = watchList([p("z", "alert"), p("b", "warning"), p("ok"), p("a", "warning"), p("c", "alert")]);
    expect(list.map((x) => x.name)).toEqual(["c", "z", "a", "b"]);
  });
  it("empty if everything is healthy", () => {
    expect(watchList([p("a"), p("b")])).toEqual([]);
  });
});

describe("sortByActivity", () => {
  it("descending sum, null = 0, ties by name", () => {
    const out = sortByActivity([p("a"), p("b"), p("c"), p("d")], { a: [1, null, 2], b: [5], c: [3], d: [] });
    expect(out.map((x) => x.name)).toEqual(["b", "a", "c", "d"]);
  });
  it("does not mutate the input", () => {
    const input = [p("b"), p("a")];
    sortByActivity(input, {});
    expect(input.map((x) => x.name)).toEqual(["b", "a"]);
  });
});

describe("filterByName", () => {
  it("case-insensitive, ignores surrounding spaces", () => {
    expect(filterByName([p("monapp"), p("boutique")], "  MonApp ").map((x) => x.name)).toEqual(["monapp"]);
  });
  it("empty query: everything", () => {
    expect(filterByName([p("a"), p("b")], "   ")).toHaveLength(2);
  });
});

describe("causeLabel", () => {
  it("one label per code", () => {
    expect(["slow", "locks", "connections", "errors", "server", "backup", "backup-unreadable", "x"].map(causeLabel)).toEqual([
      "Slowness", "Locks", "Connections", "Errors", "Server", "Backup", "Backup", "Warning",
    ]);
  });

  it("a code inherited from Object (constructor, toString…) gives Warning", () => {
    expect(["constructor", "toString", "__proto__", "hasOwnProperty"].map(causeLabel)).toEqual(Array(4).fill("Warning"));
  });
});

describe("causeTarget", () => {
  it("backup goes to Backups, otherwise Health", () => {
    expect(causeTarget("mon app", "backup")).toEqual({ to: "/projects/mon%20app/backups", label: "See backups" });
    expect(causeTarget("mon app", "backup-unreadable")).toEqual({ to: "/projects/mon%20app/backups", label: "See backups" });
    expect(causeTarget("monapp", "slow")).toEqual({ to: "/projects/monapp/health", label: "See health" });
  });
});

describe("causeWord", () => {
  it.each([["slow", "slow"], ["locks", "blocked"], ["connections", "full"], ["errors", "errors"], ["server", "server"], ["backup", "backup"], ["backup-unreadable", "backup"], ["", "to check"], ["other", "to check"]])(
    "%s : %s", (code, word) => expect(causeWord(code)).toBe(word),
  );
});

describe("sortByConcern", () => {
  it("alert, warning, healthy; then 24 h activity, then name", () => {
    const list = [p("a"), p("z"), p("b", "warning"), p("c", "alert"), p("d", "warning")];
    expect(sortByConcern(list, { z: [5], d: [1] }).map((x) => x.name)).toEqual(["c", "d", "b", "z", "a"]);
  });
});
