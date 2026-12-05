import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import type { BaseHealth } from "../../api-types";
import { formatSince } from "../../format";
import Health from "./Health";
import { legacyClasses } from "../../testkit/legacy";
import { strokeOffenders } from "../../ui/guards";
import { json, mockApi, NO_COLLECTOR, renderRoute, statusCalls, UNKNOWN_BASE } from "./testkit";

const since = new Date(Date.now() - 40 * 60_000).toISOString();
const SQL = "SELECT * FROM orders WHERE client_id = $1 AND status = $2 ORDER BY created_at DESC LIMIT $3";

function okHealth(): BaseHealth {
  const t0 = Date.now() - 60 * 60_000;
  return {
    verdict: { level: "ok", slow: null, historyShort: false, likely: "", meanMs: 4, errors: 0, sampledAt: new Date().toISOString(), lastSampleAt: null },
    causes: [{ code: "slow", level: "ok", title: "Slow queries", evidence: "Average time 4 ms over 15 min, usually 4 ms.", main: false }],
    connections: 12, maxConnections: 100, bucketSeconds: 60,
    series: [0, 1, 2, 3].map((i) => ({ start: new Date(t0 + i * 15 * 60_000).toISOString(), meanMs: 4, queriesPerSec: 40, connections: 12, partial: false })),
    queries: { items: [], others: null, partial: false, statsSince: null },
    errors: [], errorsHourly: Array(24).fill(0), recent: [],
  };
}

function slowHealth(): BaseHealth {
  const h = okHealth();
  h.verdict = { level: "alert", slow: { since, meanMs: 310, baselineMs: 4 }, historyShort: false,
    likely: "a single query takes 82% of the time.", meanMs: 310, errors: 41, sampledAt: new Date().toISOString(), lastSampleAt: null };
  h.causes = [
    { code: "slow", level: "alert", title: "Slow queries", evidence: "Average time 310 ms instead of 4 ms. A single query takes 82% of the time.", main: true, query: SQL, share: 0.82 },
    { code: "errors", level: "warning", title: "Errors", evidence: "41 in the past hour, mostly \"deadlock detected\".", main: false },
    { code: "server", level: "ok", title: "Server", evidence: "CPU 12%, memory 40%.", main: false },
  ];
  h.connections = 94;
  h.queries = {
    items: [
      { queryId: "9007199254740993", query: SQL, calls: 3400, meanMs: 1200, totalMs: 4080000, rows: 20, share: 0.82, cacheHit: null, maxMs: null, minMs: null },
      { queryId: "12", query: "UPDATE stock SET quantity = quantity - $1 WHERE product_id = $2", calls: 1100, meanMs: 410, totalMs: 450000, rows: 1, share: 0.09, cacheHit: null, maxMs: null, minMs: null },
    ],
    others: 0.09, partial: true, statsSince: null,
  };
  const hourly = Array.from({ length: 24 }, (_, i) => (i >= 22 ? 20 : 0));
  h.errors = [
    { source: "postgres", sqlState: "40P01", message: "deadlock detected", count: 41, first: since, last: new Date().toISOString(), hourly },
    { source: "postgres", sqlState: "23505", message: "duplicate key", count: 6, first: since, last: new Date().toISOString(), hourly: Array(24).fill(0) },
  ];
  h.errorsHourly = hourly.slice();
  h.recent = [
    { at: new Date().toISOString(), source: "postgres", severity: "ERROR", sqlState: "40P01", database: "a&b", user: "alice", message: "deadlock detected" },
    { at: new Date().toISOString(), source: "postgres", severity: "ERROR", sqlState: "23505", database: "a&b", user: "bruno", message: "duplicate key" },
  ];
  return h;
}

let health: BaseHealth;
const now = { running: [], blocked: [], readAt: new Date().toISOString() };
const reply = (url: string) => (url.includes("/now") ? json(200, now) : json(200, health));
const healthCalls = (f: ReturnType<typeof mockApi>) => statusCalls(f).filter((u) => !u.includes("/now"));

const realScroll = Element.prototype.scrollIntoView;
beforeEach(() => {
  health = okHealth();
});
afterEach(() => {
  Element.prototype.scrollIntoView = realScroll;
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const page = (path = "/projects/a%26b/health") => renderRoute(path, "/projects/:name/health", <Health />);
const verdict = () => screen.getByRole("region", { name: "Verdict" });
// The Server tile is a link to the Server page; the others are buttons.
const tile = (name: string) => screen.getByRole(name === "Server" ? "link" : "button", { name });
const SLOW = /^Running slow since/;
// Rows of the queries table (without the rows of the expanded SQL), and their open state.
const queryRows = (root: ParentNode = document) => [...root.querySelectorAll<HTMLElement>("#queries tbody tr[data-query]")];
// Text of a row's cells, non-breaking spaces turned into a plain space.
const cellTexts = (row: Element) => [...row.querySelectorAll("td")].map((td) => td.textContent!.replace(/\s/g, " "));
const isOpen = (row: Element) => row.querySelector("button[aria-expanded]")!.getAttribute("aria-expanded") === "true";

describe("Health", () => {
  it("reads the health of the encoded database, 1 h by default; \"24 h\" reads again", async () => {
    const f = mockApi(reply);
    page();
    await screen.findByText("All good");
    expect(healthCalls(f)).toEqual(["/api/v1/status/bases/a%26b?range=1h"]);
    fireEvent.click(screen.getByRole("button", { name: "24 h" }));
    await waitFor(() => expect(healthCalls(f).at(-1)).toBe("/api/v1/status/bases/a%26b?range=24h"));
    expect(screen.getByRole("button", { name: "24 h" })).toHaveAttribute("aria-pressed", "true");
  });

  it("?period= chooses the period, and a choice writes it in the address (period, not periode)", async () => {
    const f = mockApi(reply);
    const Where = () => <div data-testid="where">{useLocation().search}</div>;
    renderRoute("/projects/a%26b/health?period=7d", "/projects/:name/health", <><Health /><Where /></>);
    await screen.findByText("All good");
    expect(healthCalls(f)).toEqual(["/api/v1/status/bases/a%26b?range=7d"]);
    expect(screen.getByRole("button", { name: "7 d" })).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(screen.getByRole("button", { name: "24 h" }));
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent("?period=24h"));
    expect(screen.getByTestId("where")).not.toHaveTextContent("periode");
  });

  it("verdict ok: all good, mean time, errors and connections", async () => {
    mockApi(reply);
    page();
    await screen.findByText("All good");
    expect(verdict()).toHaveTextContent("All good");
    expect(verdict()).toHaveTextContent("Mean time 4 ms · 0 errors in the last hour · 12 / 100 connections");
    expect(verdict().querySelector("[data-tone]")).toHaveAttribute("data-tone", "ok");
    expect(within(verdict()).queryByRole("button")).toBeNull();
    expect(within(verdict()).queryByRole("link")).toBeNull();
    // Nothing is wrong: no tile marked.
    expect(document.querySelector("[data-cause]")).toBeNull();
    for (const t of ["Response time", "Queries / s", "Connections", "Errors", "Server"]) {
      expect(tile(t).querySelector("[data-tone]")).toBeNull();
    }
  });

  it.each([
    [1, "1 error in the last hour"],
    [2, "2 errors in the last hour"],
  ])("verdict ok: English plural of the errors of the last hour (%i)", async (errors, text) => {
    health.verdict = { ...health.verdict, errors };
    mockApi(reply);
    page();
    await screen.findByText("All good");
    expect(verdict()).toHaveTextContent(`Mean time 4 ms · ${text} · 12 / 100 connections`);
  });

  it("verdict \"slow\": one line, since when, likely cause, a single link", async () => {
    health = slowHealth();
    mockApi(reply);
    page();
    expect(await screen.findByText(`Running slow since ${formatSince(since, new Date())}`)).toBeInTheDocument();
    // One line, no big title.
    expect(within(verdict()).queryByRole("heading")).toBeNull();
    expect(verdict()).toHaveTextContent("Average time 310 ms instead of 4 ms. A single query takes 82% of the time.");
    expect(within(verdict()).getAllByRole("button")).toHaveLength(1);
    expect(within(verdict()).getByRole("button", { name: "See the query" })).toBeInTheDocument();
    expect(document.querySelectorAll(".bg-brand-solid")).toHaveLength(0);
    // The main cause tile carries a dot of its level.
    const main = document.querySelector<HTMLElement>('[data-cause="main"]')!;
    expect(main).toBe(tile("Response time"));
    expect(main.querySelector("[data-tone]")).toHaveAttribute("data-tone", "err");
    expect(main).toHaveTextContent("310 ms");
    expect(main).toHaveTextContent("4 ms usually");
    // The tile's note does not repeat the verdict's finding.
    expect(main).not.toHaveTextContent("82%");
    expect(document.querySelectorAll('[data-cause="main"]')).toHaveLength(1);
    // The errors are bad too, without being the main cause: dot, no mark.
    expect(tile("Errors").querySelector("[data-tone]")).toHaveAttribute("data-tone", "warn");
    expect(tile("Errors")).toHaveTextContent("41");
    expect(tile("Connections")).toHaveTextContent("94/ 100");
  });

  it("tiles: a click brings its section into view", async () => {
    const scroll = vi.fn();
    Element.prototype.scrollIntoView = scroll;
    mockApi(reply);
    page();
    await screen.findByText("All good");
    for (const [name, id] of [["Response time", "time"], ["Queries / s", "queries-s"], ["Connections", "connections"], ["Errors", "errors"]]) {
      fireEvent.click(tile(name));
      expect(scroll.mock.contexts.at(-1)).toBe(document.getElementById(id));
    }
    // The server gives no readings: "–".
    expect(tile("Server")).toHaveTextContent("–");
    expect(tile("Server")).toHaveTextContent("memory – · disk –");
  });

  it("\"See the query\" brings the queries into view and opens the first one", async () => {
    health = slowHealth();
    const scroll = vi.fn();
    Element.prototype.scrollIntoView = scroll;
    mockApi(reply);
    page();
    fireEvent.click(await screen.findByRole("button", { name: /See the query/ }));
    const first = queryRows()[0];
    expect(isOpen(first)).toBe(true);
    expect(scroll.mock.contexts.at(-1)).toBe(first);
  });

  it("\"See the query\" does not follow the chosen sort: the most expensive in total time", async () => {
    health = slowHealth();
    const scroll = vi.fn();
    Element.prototype.scrollIntoView = scroll;
    mockApi(reply);
    page();
    const list = await screen.findByRole("region", { name: "Queries" });
    // Ascending sort by total time: the least expensive first.
    fireEvent.click(within(list).getByRole("button", { name: "Total time" }));
    expect(queryRows(list)[0].querySelector("code")!.textContent).toMatch(/^UPDATE stock/);
    fireEvent.click(screen.getByRole("button", { name: /See the query/ }));
    const rows = queryRows(list);
    expect(rows[1].querySelector("code")!.textContent).toBe(SQL);
    expect(isOpen(rows[1])).toBe(true);
    expect(isOpen(rows[0])).toBe(false);
    expect(scroll.mock.contexts.at(-1)).toBe(rows[1]);
    // The chosen sort stays in place.
    expect(within(list).getByRole("button", { name: "Total time" }).closest("th")).toHaveAttribute("aria-sort", "ascending");
  });

  it("\"See the query\" without an ID, hidden by the filter: the filter is cleared", async () => {
    health = slowHealth();
    Element.prototype.scrollIntoView = vi.fn();
    mockApi(reply);
    page();
    const list = await screen.findByRole("region", { name: "Queries" });
    const box = within(list).getByRole("searchbox", { name: "Filter the SQL" });
    fireEvent.change(box, { target: { value: "stock" } });
    fireEvent.click(screen.getByRole("button", { name: /See the query/ }));
    expect(box).toHaveValue("");
    const row = queryRows(list).find((r) => r.querySelector("code")!.textContent === SQL)!;
    expect(isOpen(row)).toBe(true);
  });

  it("\"See the query\" visible despite the filter: the filter stays", async () => {
    health = slowHealth();
    Element.prototype.scrollIntoView = vi.fn();
    mockApi(reply);
    page();
    const list = await screen.findByRole("region", { name: "Queries" });
    const box = within(list).getByRole("searchbox", { name: "Filter the SQL" });
    fireEvent.change(box, { target: { value: "orders" } });
    fireEvent.click(screen.getByRole("button", { name: /See the query/ }));
    expect(box).toHaveValue("orders");
    expect(isOpen(queryRows(list)[0])).toBe(true);
  });

  it("\"See the query\" of a query hidden by the filter: the filter is cleared", async () => {
    health = slowHealth();
    health.causes[0].queryId = "12";
    const scroll = vi.fn();
    Element.prototype.scrollIntoView = scroll;
    mockApi(reply);
    page();
    const list = await screen.findByRole("region", { name: "Queries" });
    fireEvent.change(within(list).getByRole("searchbox", { name: "Filter the SQL" }), { target: { value: "orders" } });
    expect(queryRows(list)).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: /See the query/ }));
    expect(within(list).getByRole("searchbox", { name: "Filter the SQL" })).toHaveValue("");
    const row = queryRows(list).find((r) => r.dataset.query === "|12")!;
    expect(isOpen(row)).toBe(true);
    expect(scroll.mock.contexts.at(-1)).toBe(row);
  });

  it("\"See the query\" opens the cause's query, not the first of the period", async () => {
    health = slowHealth();
    health.causes[0].queryId = "12";
    const scroll = vi.fn();
    Element.prototype.scrollIntoView = scroll;
    mockApi(reply);
    page();
    fireEvent.click(await screen.findByRole("button", { name: /See the query/ }));
    const rows = queryRows();
    expect(isOpen(rows[0])).toBe(false);
    expect(isOpen(rows[1])).toBe(true);
    expect(rows[1].querySelector("code")!.textContent).toMatch(/^UPDATE stock/);
    expect(scroll.mock.contexts.at(-1)).toBe(rows[1]);
  });

  it("\"See the query\" of a query outside the period: its SQL under the verdict", async () => {
    health = slowHealth();
    health.causes[0].queryId = "777";
    health.causes[0].query = "DELETE FROM carts WHERE created_at < $1";
    Element.prototype.scrollIntoView = vi.fn();
    mockApi(reply);
    page();
    fireEvent.click(await screen.findByRole("button", { name: /See the query/ }));
    const head = document.getElementById("verdict")!;
    await waitFor(() => expect(head.querySelector("pre")).not.toBeNull());
    expect(head.querySelector("pre")!.textContent).toBe("DELETE\nFROM carts\nWHERE created_at < $1");
    for (const r of queryRows()) expect(isOpen(r)).toBe(false);
  });

  it("Server tile: leads to the Server page", async () => {
    mockApi(reply);
    render(
      <MemoryRouter initialEntries={["/projects/a%26b/health"]}>
        <Routes>
          <Route path="/projects/:name/health" element={<Health />} />
          <Route path="/server" element={<p>Server page</p>} />
        </Routes>
      </MemoryRouter>,
    );
    await screen.findByText("All good");
    expect(tile("Server")).toHaveAttribute("href", "/server");
    fireEvent.click(tile("Server"));
    expect(await screen.findByText("Server page")).toBeInTheDocument();
  });

  it("collector stopped: last reading rather than \"No reading yet\"", async () => {
    health.verdict = { ...health.verdict, level: "warning", sampledAt: null, lastSampleAt: new Date(Date.now() - 40 * 60_000).toISOString() };
    health.causes = [{ code: "server", level: "warning", title: "Server", evidence: "Measurement stopped.", main: true }];
    mockApi(reply);
    page();
    expect(await screen.findByText("Needs attention")).toBeInTheDocument();
    expect(verdict()).toHaveTextContent("Last reading 40 min ago.");
    expect(verdict()).not.toHaveTextContent("No reading yet.");
    expect(verdict()).toHaveTextContent("Measurement stopped.");
    expect(tile("Server")).toHaveAttribute("data-cause", "main");
    expect(tile("Server")).toHaveTextContent("memory – · disk –");
    // The "server" cause leads to the merged Server page.
    expect(within(verdict()).getByRole("link", { name: "See the server" })).toHaveAttribute("href", "/server");
  });

  it("never any reading: \"No reading yet\"", async () => {
    health.verdict = { ...health.verdict, sampledAt: null, lastSampleAt: null };
    mockApi(reply);
    page();
    await screen.findByText("All good");
    expect(verdict()).toHaveTextContent("No reading yet.");
  });

  it("no query: no tabs, no filter, no table", async () => {
    mockApi(reply);
    page();
    const list = await screen.findByRole("region", { name: "Queries" });
    expect(within(list).getByText("No queries in this period.")).toBeInTheDocument();
    expect(within(list).queryByRole("tablist")).toBeNull();
    expect(within(list).queryByRole("searchbox")).toBeNull();
    expect(within(list).queryByRole("table")).toBeNull();
  });

  it("health read failing (500): the live card stays there", async () => {
    mockApi((url) => (url.includes("/now") ? json(200, now) : json(500, { error: { code: "internal", message: "Unexpected error." } })));
    page();
    expect(await screen.findByRole("alert")).toHaveTextContent("Unexpected error.");
    expect(screen.getByRole("heading", { name: "Right now" })).toBeInTheDocument();
    expect(await screen.findByText("Nothing running for more than a second, no lock waiting.")).toBeInTheDocument();
  });

  it("titles: sections as h2, verdict without a title", async () => {
    health = slowHealth();
    mockApi(reply);
    page();
    await screen.findByText(SLOW);
    const h2 = screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent);
    expect(h2).toEqual(expect.arrayContaining(["Right now", "Response time", "Queries", "Errors"]));
    // No big verdict title nor list of causes.
    expect(h2).not.toContain("Possible causes");
    expect(screen.queryByRole("heading", { name: SLOW })).toBeNull();
    // Card headers: CardHeader, a single weight (board .card-h .t).
    for (const name of ["Right now", "Response time"]) {
      const h = screen.getByRole("heading", { level: 2, name });
      expect(h).toHaveClass("font-medium");
      expect(h).not.toHaveClass("font-semibold");
    }
  });

  it("other level without slowdown, history too short", async () => {
    health.verdict = { ...health.verdict, level: "warning", likely: "too many open connections.", historyShort: true };
    mockApi(reply);
    page();
    expect(await screen.findByText("Needs attention")).toBeInTheDocument();
    expect(verdict()).toHaveTextContent("Most likely cause: too many open connections. History too short to judge the speed.");
  });

  it("queries: share, readings, others, SQL formatted on click, partial measure", async () => {
    health = slowHealth();
    mockApi(reply);
    page();
    const list = await screen.findByRole("region", { name: "Queries" });
    expect(within(list).getAllByText("82%").length).toBeGreaterThan(0);
    const first = queryRows(list)[0];
    const cells = cellTexts(first);
    // Query, calls, total, mean, rows, cache, share (max and min unknown: no columns).
    expect(cells).toEqual([SQL, "3,400", "68 min", "1.2 s", "20", "–", "82%"]);
    expect(within(list).getByText("Other queries: 9% of the time")).toBeInTheDocument();
    expect(within(list).getByText("Partial measure: queries were evicted from pg_stat_statements.")).toBeInTheDocument();
    expect(list.querySelector("pre")).toBeNull();
    fireEvent.click(within(list).getAllByText(SQL)[0]);
    expect(isOpen(first)).toBe(true);
    await waitFor(() => expect(list.querySelector("pre")).not.toBeNull());
    expect(list.querySelector("pre")!.textContent).toBe(
      "SELECT *\nFROM orders\nWHERE client_id = $1\n  AND status = $2\nORDER BY created_at DESC\nLIMIT $3",
    );
    expect(within(list).getByRole("button", { name: "Copy" })).toBeInTheDocument();
    // Second click: the row closes.
    fireEvent.click(within(list).getAllByText(SQL)[0]);
    expect(isOpen(first)).toBe(false);
    expect(list.querySelector("pre")).toBeNull();
  });

  it("\"Slowest\" tab: sort by mean time", async () => {
    health = slowHealth();
    health.queries.items[1].meanMs = 5000;
    mockApi(reply);
    page();
    const list = await screen.findByRole("region", { name: "Queries" });
    const firstSql = () => queryRows(list)[0].querySelector("code")!.textContent;
    expect(firstSql()).toBe(SQL);
    fireEvent.click(within(list).getByRole("tab", { name: "Slowest" }));
    expect(firstSql()).toMatch(/^UPDATE stock/);
    expect(within(list).getByRole("tab", { name: "Slowest" })).toHaveAttribute("aria-selected", "true");
  });

  it("max and min titled \"since Mon DD\" when the start is known", async () => {
    health = slowHealth();
    health.queries.statsSince = new Date(2026, 10, 12, 8, 0).toISOString();
    health.queries.items[0] = { ...health.queries.items[0], maxMs: 2400, minMs: 0.03, cacheHit: 0.987 };
    mockApi(reply);
    page();
    const list = await screen.findByRole("region", { name: "Queries" });
    const heads = [...list.querySelectorAll("th")].map((th) => th.textContent);
    expect(heads).toEqual(["Query", "Calls", "Total time", "Mean", "Max since Nov 12", "Min since Nov 12", "Rows", "Cache", "Share of time"]);
    const cells = cellTexts(queryRows(list)[0]);
    expect(cells.slice(4, 8)).toEqual(["2.4 s", "0.03 ms", "20", "99%"]);
  });

  it("errors: table Message, Code, Count, Last, 24 h; opening shows its occurrences only", async () => {
    health = slowHealth();
    mockApi(reply);
    page();
    const list = await screen.findByRole("region", { name: "Errors" });
    expect([...list.querySelectorAll("th")].map((th) => th.textContent)).toEqual(["Message", "Code", "Count", "Last", "24 h"]);
    expect(list.querySelectorAll("tbody tr[data-error]")).toHaveLength(2);
    const row = within(list).getByText("deadlock detected").closest("tr") as HTMLElement;
    const cells = [...row.querySelectorAll("td")].map((c) => c.textContent ?? "");
    expect(cells[1]).toBe("Postgres 40P01");
    expect(cells[2]).toBe("41");
    expect(cells[3]).toContain("first");
    expect(row.querySelectorAll("[data-hourly] rect")).toHaveLength(24);
    expect(within(list).queryByText(/alice/)).toBeNull();
    const button = within(row).getByRole("button", { name: "deadlock detected" });
    expect(button).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(button);
    expect(button).toHaveAttribute("aria-expanded", "true");
    expect(document.getElementById(button.getAttribute("aria-controls")!)).toHaveTextContent(/alice/);
    expect(within(list).queryByText(/bruno/)).toBeNull();
  });

  it("no error over the period", async () => {
    mockApi(reply);
    page();
    expect(await screen.findByText("No errors in this period.")).toBeInTheDocument();
    expect(screen.queryByText(/No errors over 24 h/)).toBeNull();
  });

  // Final review: over 1 h, an error from 6 hours ago was missing from the
  // "over 24 h" chart (0 and empty bars) and the table said "No errors over 24 h.".
  it("1 h period, error from 6 hours ago: the chart and the tile show it, the table speaks of the period", async () => {
    health.errorsHourly = Array.from({ length: 24 }, (_, i) => (i === 17 ? 5 : 0));
    mockApi(reply);
    page();
    await screen.findByText("All good");
    const card = document.getElementById("errors-chart")!;
    expect(card).toHaveTextContent("5over 24 h");
    expect(card.querySelectorAll("[data-bar]")).toHaveLength(1);
    expect(within(card).getByRole("img", { name: "Errors per hour over 24 h: total 5, maximum 5" })).toBeInTheDocument();
    expect(tile("Errors").querySelector("svg[role=img]")).not.toBeNull();
    expect(tile("Errors")).toHaveTextContent(/24 h$/);
    expect(document.getElementById("errors")).toHaveTextContent("No errors in this period.");
    expect(document.getElementById("errors")!.querySelector("[data-card-header]")).toHaveTextContent("count over the period · bars per hour over 24 h");
  });

  it("hourly errors not read (null or absent): no chart and no zeros, never NaN", async () => {
    for (const missing of [null, undefined]) {
      health = okHealth();
      (health as { errorsHourly: unknown }).errorsHourly = missing;
      mockApi(reply);
      const { unmount } = page();
      await screen.findByText("All good");
      const card = document.getElementById("errors-chart")!;
      expect(card.querySelector("[data-axes]")).toBeNull();
      expect(card.querySelector("p")).toHaveTextContent(/^–$/);
      expect(card).not.toHaveTextContent(/\dover 24 h/);
      expect(tile("Errors").querySelector("svg[role=img]")).toBeNull();
      expect(document.body.textContent).not.toMatch(/NaN/);
      unmount();
    }
  });

  it("#queries in the address: the section is brought into view", async () => {
    const scroll = vi.fn();
    Element.prototype.scrollIntoView = scroll;
    mockApi(reply);
    page("/projects/a%26b/health#queries");
    await screen.findByText("All good");
    await waitFor(() => expect(scroll).toHaveBeenCalled());
    expect(scroll.mock.contexts[0]).toBe(document.getElementById("queries"));
  });

  it("slowdown mark on the response time chart", async () => {
    health = slowHealth();
    mockApi(reply);
    page();
    await screen.findByText(SLOW);
    expect(document.querySelectorAll("[data-mark]")).toHaveLength(1);
    expect(screen.getByText(`${formatSince(since, new Date())} · slowdown started`)).toBeInTheDocument();
  });

  it("404 bad_request (no status service): readings unavailable", async () => {
    mockApi(() => json(404, NO_COLLECTOR));
    page();
    expect(await screen.findByText(/Readings unavailable/)).toBeInTheDocument();
  });

  it("404 project_not_found: no project", async () => {
    vi.stubGlobal("fetch", vi.fn(async (url: string) => (String(url).endsWith("/server") ? json(200, { publicHost: "db.exemple.fr", poolerPort: 6543 }) : json(404, UNKNOWN_BASE))));
    render(
      <MemoryRouter initialEntries={["/projects/a%26b/health"]}>
        <Routes><Route path="/projects/:name/health" element={<Health />} /></Routes>
      </MemoryRouter>,
    );
    expect(await screen.findByText(/No project/)).toBeInTheDocument();
  });

  // Task 11: the page goes through the design system components.
  it("design system: no styles.css class, page open (query, error, cause SQL)", async () => {
    // jsdom has no scrollIntoView: "See the query" asks for it (restored by afterEach).
    Element.prototype.scrollIntoView = vi.fn();
    health = slowHealth();
    health.causes[0].queryId = "777";
    mockApi(reply);
    const { container } = page();
    await screen.findByText(SLOW);
    fireEvent.click(within(verdict()).getByRole("button", { name: "See the query" }));
    const errs = screen.getByRole("region", { name: "Errors" });
    fireEvent.click(within(errs).getByText("deadlock detected"));
    const list = screen.getByRole("region", { name: "Queries" });
    fireEvent.click(within(list).getAllByText(/^UPDATE stock/)[0]);
    await waitFor(() => expect(list.querySelector("pre")).not.toBeNull());
    await waitFor(() => expect(document.getElementById("verdict")!.querySelector("pre")).not.toBeNull());
    expect(await legacyClasses(container)).toEqual([]);
  });

  it("verdict tinted with its level, no stroke on the cause tile nor on the chosen sort", async () => {
    health = slowHealth();
    mockApi(reply);
    page();
    await screen.findByText(SLOW);
    expect(verdict()).toHaveAttribute("data-level", "alert");
    expect(verdict()).toHaveClass("bg-err-soft");
    // The cause tile: a dot, never a colored outline; hover on surface-2.
    const main = tile("Response time");
    expect(strokeOffenders(main.className)).toEqual([]);
    expect(main).toHaveClass("border-line-2", "hover:bg-surface-2");
    const list = screen.getByRole("region", { name: "Queries" });
    const tab = within(list).getByRole("tab", { name: "Most time" });
    expect(tab).toHaveAttribute("aria-selected", "true");
    expect(tab).toHaveClass("aria-selected:bg-surface-3", "aria-selected:text-t1");
    expect(strokeOffenders(tab.className)).toEqual([]);
    const sort = within(list).getByRole("button", { name: "Total time" });
    expect(sort.closest("th")).toHaveAttribute("aria-sort", "descending");
    expect(strokeOffenders(sort.className)).toEqual([]);
    // Page cards: the design system surface.
    expect(screen.getByRole("region", { name: "Queries" }).firstElementChild).toHaveClass("bg-surface", "border-line-2");
  });

  it("share of time: bar (ProgressBar), orange beyond half, readable percentage", async () => {
    health = slowHealth();
    mockApi(reply);
    page();
    const list = await screen.findByRole("region", { name: "Queries" });
    const bars = list.querySelectorAll<HTMLElement>('[role="progressbar"]');
    expect(bars.length).toBeGreaterThanOrEqual(2);
    expect(bars[0].firstElementChild).toHaveClass("bg-warn");
    expect(bars[1].firstElementChild).toHaveClass("bg-t2");
    // The bar duplicates the written percentage: out of the accessibility tree.
    expect(bars[0].closest('[aria-hidden="true"]')).not.toBeNull();
    expect(within(list).getAllByText("82%").length).toBeGreaterThan(0);
  });

  it("charts: four cards with axes, two per row, title, aside and big value", async () => {
    health = slowHealth();
    mockApi(reply);
    page();
    await screen.findByText(SLOW);
    const card = (id: string) => document.getElementById(id)!;
    const grid = card("time").parentElement!;
    expect(grid).toHaveClass("grid-cols-2", "max-[900px]:grid-cols-1");
    expect([...grid.children].map((c) => c.id)).toEqual(["time", "queries-s", "connections", "errors-chart"]);
    // The "errors" id stays on the errors list, further down.
    expect(document.querySelectorAll("#errors")).toHaveLength(1);
    expect(card("errors").querySelector("[data-axes]")).toBeNull();
    for (const c of grid.children) {
      expect(c.querySelector("[data-axes]")).not.toBeNull();
      expect(c.querySelectorAll("[data-value-tick]")).toHaveLength(3);
      expect(c.querySelector("[data-card-header]")).not.toBeNull();
    }
    const head = (id: string) => card(id).querySelector("[data-card-header]")!;
    expect(head("time")).toHaveTextContent("Response timeaverage per minute");
    expect(card("time")).toHaveTextContent("310 ms");
    expect(card("time").querySelector("[data-value-tick]")).toHaveTextContent(/ms$/);
    expect(head("queries-s")).toHaveTextContent("Queries per secondmax 40");
    expect(card("queries-s")).toHaveTextContent("40average");
    expect(head("connections")).toHaveTextContent("Connectionslimit 100");
    expect(card("connections")).toHaveTextContent("94/ 100");
    // Errors: bars per hour over 24 h, all types together (20 + 20).
    expect(head("errors-chart")).toHaveTextContent("Errors per hourover 24 h");
    // Card bottoms aligned in a row.
    for (const c of grid.children) expect(c.firstElementChild).toHaveClass("h-full");
    expect(card("errors-chart")).toHaveTextContent("40over 24 h");
    expect(card("errors-chart").querySelectorAll("[data-bar]")).toHaveLength(2);
    expect(within(card("errors-chart")).getByRole("img", { name: "Errors per hour over 24 h: total 40, maximum 20" })).toBeInTheDocument();
    expect(card("errors-chart").querySelectorAll("[data-time-tick]")).toHaveLength(4);
  });

  it("charts: without mean time or queries, \"–\"", async () => {
    health.verdict = { ...health.verdict, meanMs: null };
    health.series = health.series.map((p) => ({ ...p, queriesPerSec: null }));
    mockApi(reply);
    page();
    await screen.findByText("All good");
    expect(document.getElementById("time")!.querySelector("p")).toHaveTextContent("–");
    expect(document.getElementById("queries-s")!.querySelector("p")).toHaveTextContent(/^–$/);
    expect(document.getElementById("errors-chart")).toHaveTextContent("0over 24 h");
  });

  it("time under a millisecond: the card and the tile do not read \"0 ms\"", async () => {
    health.verdict = { ...health.verdict, meanMs: 0.03 };
    health.series = health.series.map((p, i) => ({ ...p, meanMs: [0.01, 0.03, 0.02, 0.02][i] }));
    mockApi(reply);
    page();
    await screen.findByText("All good");
    const card = document.getElementById("time")!;
    expect(card.querySelector("p")).toHaveTextContent(/^0.03 ms$/);
    expect(tile("Response time")).toHaveTextContent("0.03 ms");
    expect([...card.querySelectorAll("[data-value-tick]")].map((e) => e.textContent)).toEqual(["0.04 ms", "0.02 ms", "0"]);
  });
});
