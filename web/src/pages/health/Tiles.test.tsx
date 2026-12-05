import { describe, expect, it, vi } from "vitest";
import { fireEvent, render as rtlRender, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { MemoryRouter } from "react-router";
import type { BaseHealth } from "../../api-types";
import { legacyClasses } from "../../testkit/legacy";
import { strokeOffenders } from "../../ui/guards";
import Tiles from "./Tiles";

function health(): BaseHealth {
  const t0 = Date.now() - 60 * 60_000;
  return {
    verdict: { level: "ok", slow: null, historyShort: false, likely: "", meanMs: 0.4, errors: 3, sampledAt: new Date().toISOString(), lastSampleAt: null },
    causes: [],
    connections: 1, maxConnections: 100, bucketSeconds: 60,
    series: [1.2, 9.6, 0.4].map((q, i) => ({ start: new Date(t0 + i * 60_000).toISOString(), meanMs: 0.4, queriesPerSec: q, connections: 1, partial: false })),
    queries: { items: [], others: null, partial: false, statsSince: null },
    errors: [{ source: "postgres", sqlState: "42601", message: "syntax error", count: 3, first: "", last: "", hourly: Array.from({ length: 24 }, (_, i) => (i === 20 ? 3 : 0)) }],
    errorsHourly: Array.from({ length: 24 }, (_, i) => (i === 20 ? 3 : 0)),
    recent: [],
  };
}

const server = { cpuPercent: 1.2, memPercent: 12, diskPercent: 3 };
const NAMES = ["Response time", "Queries / s", "Connections", "Errors", "Server"];
const tile = (name: string) => screen.getByRole(name === "Server" ? "link" : "button", { name });
const render = (ui: ReactElement) => rtlRender(<MemoryRouter>{ui}</MemoryRouter>);

describe("Tiles", () => {
  it("five tiles, named by their label: value, context, mini curve (except the server)", async () => {
    const { container } = render(<Tiles h={health()} server={server} onGo={() => {}} />);
    expect(screen.getAllByRole("button").map((b) => b.getAttribute("data-section"))).toEqual(["time", "queries-s", "connections", "errors"]);
    expect(tile("Server")).toHaveAttribute("href", "/server");
    // With two columns, the fifth tile takes the row; alone with one column.
    expect(tile("Server")).toHaveClass("max-[900px]:col-span-2", "max-[520px]:col-span-1");
    // The error bars cover 24 h, and say so.
    expect(tile("Errors")).toHaveTextContent(/24 h$/);
    for (const n of NAMES) expect(tile(n)).toBeInTheDocument();
    expect(tile("Response time")).toHaveTextContent("0.4 msmean");
    expect(tile("Queries / s")).toHaveTextContent("3.7max 9.6");
    expect(tile("Connections")).toHaveTextContent("1/ 100");
    expect(tile("Errors")).toHaveTextContent("3past hour");
    expect(tile("Errors")).toHaveTextContent("1 error type in this period");
    expect(tile("Server")).toHaveTextContent("1% CPU");
    expect(tile("Server")).toHaveTextContent("memory 12% · disk 3%");
    for (const n of NAMES.slice(0, 4)) expect(tile(n).querySelector("svg[role=img]")).not.toBeNull();
    expect(tile("Server").querySelector("svg[role=img]")).toBeNull();
    // Value and context describe the button.
    expect(tile("Connections")).toHaveAccessibleDescription(/1\/ 100/);
    expect(await legacyClasses(container)).toEqual([]);
  });

  it("errors: the curve follows errorsHourly (24 h), not the groups of the period", () => {
    const h = health();
    // One-hour period without error, an error 6 hours ago.
    h.verdict.errors = 0;
    h.errors = [];
    h.errorsHourly = Array.from({ length: 24 }, (_, i) => (i === 17 ? 5 : 0));
    render(<Tiles h={h} server={server} onGo={() => {}} />);
    expect(tile("Errors")).toHaveTextContent("0past hour");
    expect(tile("Errors")).toHaveTextContent("none in this period");
    expect(tile("Errors")).toHaveTextContent(/24 h$/);
    const curve = tile("Errors").querySelector("svg[role=img]");
    expect(curve).not.toBeNull();
    expect(curve!.getAttribute("aria-label")).toMatch(/^Errors per hour over 24 h/);
    expect(curve!.innerHTML).not.toContain("NaN");
  });

  it.each([[1, "1 error type in this period"], [2, "2 error types in this period"]])("error types %i: %s", (n, text) => {
    const h = health();
    h.errors = Array.from({ length: n }, (_, i) => ({ ...h.errors[0], sqlState: `4260${i}` }));
    render(<Tiles h={h} server={server} onGo={() => {}} />);
    expect(tile("Errors")).toHaveTextContent(text);
  });

  it("hourly errors absent or malformed: no curve, never NaN", () => {
    for (const bad of [null, undefined, [1, 2], Array(24).fill("x")]) {
      const h = health();
      (h as { errorsHourly: unknown }).errorsHourly = bad;
      const { unmount } = render(<Tiles h={h} server={server} onGo={() => {}} />);
      expect(tile("Errors").querySelector("svg[role=img]")).toBeNull();
      expect(tile("Errors")).not.toHaveTextContent(/24 h/);
      expect(document.body.textContent).not.toMatch(/NaN/);
      unmount();
    }
  });

  it("missing values: \"–\"", () => {
    const h = health();
    h.verdict.meanMs = null;
    h.series = h.series.map((p) => ({ ...p, meanMs: null, queriesPerSec: null }));
    render(<Tiles h={h} server={null} onGo={() => {}} />);
    expect(tile("Response time")).toHaveTextContent(/^Response time–/);
    expect(tile("Queries / s")).toHaveTextContent(/^Queries \/ s–/);
    expect(tile("Server")).toHaveTextContent(/^Server–memory – · disk –$/);
  });

  it("the tile of the main cause: dot of its level, data-cause=main, no colored outline", () => {
    const h = health();
    h.causes = [
      { code: "errors", level: "warning", title: "Errors", evidence: "3 errors in the past hour, mostly \"syntax error\".", main: true },
      { code: "slow", level: "ok", title: "Slow queries", evidence: "Nothing slow.", main: false },
    ];
    render(<Tiles h={h} server={server} onGo={() => {}} />);
    const main = tile("Errors");
    expect(main).toHaveAttribute("data-cause", "main");
    expect(main.querySelector("[data-tone]")).toHaveAttribute("data-tone", "warn");
    // The note says the context (error types), not the finding of the verdict.
    expect(main).toHaveTextContent("1 error type in this period");
    expect(main).not.toHaveTextContent("mostly");
    expect(strokeOffenders(main.className)).toEqual([]);
    expect(main).toHaveClass("hover:bg-surface-2");
    expect(document.querySelectorAll("[data-cause]")).toHaveLength(1);
    // Cause that is fine: neither dot nor mark.
    expect(tile("Response time").querySelector("[data-tone]")).toBeNull();
  });

  it("locks as main cause: flagged on the connections tile", () => {
    const h = health();
    h.causes = [
      { code: "locks", level: "alert", title: "Locks", evidence: "2 queries are waiting on a lock.", main: true },
      { code: "connections", level: "ok", title: "Connections", evidence: "Few connections.", main: false },
    ];
    render(<Tiles h={h} server={server} onGo={() => {}} />);
    expect(tile("Connections")).toHaveAttribute("data-cause", "main");
    expect(tile("Connections").querySelector("[data-tone]")).toHaveAttribute("data-tone", "err");
    expect(tile("Connections")).toHaveTextContent("limit 100");
  });

  it("a click asks for its section", () => {
    const onGo = vi.fn();
    render(<Tiles h={health()} server={server} onGo={onGo} />);
    for (const n of NAMES.slice(0, 4)) fireEvent.click(tile(n));
    expect(onGo.mock.calls.map((c) => c[0])).toEqual(["time", "queries-s", "connections", "errors"]);
  });
});
