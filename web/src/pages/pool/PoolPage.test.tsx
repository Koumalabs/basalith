import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import type { PoolReport, PoolSettingsView } from "../../api-types";
import { json } from "../base/testkit";
import { poolReport, poolSettingsView, poolerDown } from "./fixtures";
import PoolPage from "./PoolPage";

function setVisibility(v: "visible" | "hidden") {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => v });
  document.dispatchEvent(new Event("visibilitychange"));
}

const SETTINGS = "/api/v1/pool/settings";
let settings: PoolSettingsView = poolSettingsView();
let body: PoolReport | null;
let status = 200;
let errBody: unknown = null;
function stub() {
  const f = vi.fn(async (url: string) => {
    if (url === SETTINGS) return json(200, settings);
    if (status !== 200) return json(status, errBody);
    return json(200, body);
  });
  vi.stubGlobal("fetch", f);
  return f;
}
// The pool reads only (the page also reads the settings, once).
const poolCalls = (f: ReturnType<typeof stub>) => f.mock.calls.map((c) => String(c[0])).filter((u) => u !== SETTINGS);
// Visible on every screen: neither the element nor a parent is hidden (sr-only,
// sm:sr-only, max-sm:hidden). jsdom ignores breakpoints: we read the classes.
function shownEverywhere(el: Element) {
  for (let e: Element | null = el; e; e = e.parentElement) {
    const c = e.getAttribute("class") ?? "";
    if (/(^|\s)(sm:|md:|lg:|max-sm:)?(sr-only|hidden)(\s|$)/.test(c)) return false;
  }
  return true;
}
const flush = () => act(async () => { await vi.advanceTimersByTimeAsync(0); });
const renderPage = (name = "boutique") =>
  render(
    <MemoryRouter initialEntries={[`/projects/${name}/pool`]}>
      <Routes>
        <Route path="/projects/:name/pool" element={<PoolPage />} />
      </Routes>
    </MemoryRouter>,
  );

beforeEach(() => {
  vi.useFakeTimers();
  setVisibility("visible");
  status = 200;
  errBody = null;
  body = poolReport();
  settings = poolSettingsView();
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("PoolPage: header and path", () => {
  it("title and header line", async () => {
    stub();
    renderPage();
    await flush();
    expect(screen.getByRole("heading", { level: 1, name: "Connection pool" })).toBeInTheDocument();
    expect(screen.getByText("PgBouncer in transaction mode, on port 6543, with TLS")).toBeInTheDocument();
  });

  it("without TLS, and unreadable settings: the mode is not invented", async () => {
    body = poolReport({ tls: false, config: { read: false, mode: "", poolSize: 0, reservePoolSize: 0, reserveTimeoutSeconds: 0, maxClientConn: 0, serverIdleTimeoutSeconds: 0 }, budget: null });
    stub();
    renderPage();
    await flush();
    expect(screen.getByText("PgBouncer on port 6543, without TLS")).toBeInTheDocument();
  });

  it("the path in three stages, with the numbers", async () => {
    stub();
    renderPage();
    await flush();
    const flow = screen.getByRole("list", { name: "Path of a connection" });
    const [clients, pool, pg] = within(flow).getAllByRole("listitem");
    expect(clients).toHaveTextContent("Application clients");
    expect(clients).toHaveTextContent("42connected to the pooler");
    expect(clients).toHaveTextContent("42 of 1,000 allowed");
    expect(within(clients).getByText("none waiting")).toHaveClass("text-brand");
    expect(pool).toHaveTextContent("Pool of boutique");
    expect(pool).toHaveTextContent("8of 10 in use");
    expect(pool).toHaveTextContent("7 active");
    expect(pool).toHaveTextContent("1 idle");
    expect(pool).toHaveTextContent("reserve of 5 unused");
    expect(pg).toHaveTextContent("Postgres, whole server");
    expect(pg).toHaveTextContent("23of 100");
    expect(pg).toHaveTextContent("77 free");
    expect(pg).toHaveTextContent("3 reserved for the superuser");
  });

  it("clients are waiting: in sulfur, and the reserve in use", async () => {
    body = poolReport({ pooler: { reachable: true, clients: 30, waiting: 3, active: 12, idle: 0, maxWaitSeconds: 6, clientsAll: 31 } });
    stub();
    renderPage();
    await flush();
    expect(screen.getByText("3 waiting")).toHaveClass("text-warn");
    expect(screen.getByText("reserve: 2 of 5 in use")).toBeInTheDocument();
    expect(screen.getByText("31 of 1,000 allowed, all databases")).toBeInTheDocument();
  });

  it("pooler unreachable: it says so, Postgres is still read, no page error", async () => {
    body = poolerDown();
    stub();
    renderPage();
    await flush();
    expect(screen.getByRole("status")).toHaveTextContent("The pooler is not answering");
    const flow = screen.getByRole("list", { name: "Path of a connection" });
    const [clients, pool, pg] = within(flow).getAllByRole("listitem");
    expect(clients).toHaveTextContent("unreadable");
    expect(pool).toHaveTextContent("unreadable");
    expect(pg).toHaveTextContent("23of 100");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("unknown project: it says so, and reads no more", async () => {
    status = 404;
    errBody = { error: { code: "project_not_found", message: "No project absent." } };
    const f = stub();
    renderPage("absent");
    await flush();
    expect(screen.getByText(/No project/)).toBeInTheDocument();
    await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
    expect(poolCalls(f)).toHaveLength(1);
  });

  it("failed read: the message, the previous numbers stay", async () => {
    const f = stub();
    renderPage();
    await flush();
    status = 500;
    errBody = { error: { code: "internal", message: "Internal error, see the console log." } };
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
    expect(poolCalls(f)).toHaveLength(2);
    expect(screen.getByRole("alert")).toHaveTextContent("Internal error");
    expect(screen.getByText("PgBouncer in transaction mode, on port 6543, with TLS")).toBeInTheDocument();
  });

  it("read every 10 s: three reads in 20 s, encoded address, polling", async () => {
    const f = stub();
    renderPage("a_b1");
    await flush();
    await act(async () => { await vi.advanceTimersByTimeAsync(20_000); });
    expect(poolCalls(f)).toEqual(["/api/v1/projects/a_b1/pool", "/api/v1/projects/a_b1/pool", "/api/v1/projects/a_b1/pool"]);
    expect(f.mock.calls.filter((c) => String(c[0]) === SETTINGS)).toHaveLength(1);
  });

  it("hidden tab: no read; back: one read right away", async () => {
    const f = stub();
    renderPage();
    await flush();
    setVisibility("hidden");
    f.mockClear();
    await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
    expect(f).not.toHaveBeenCalled();
    setVisibility("visible");
    await flush();
    expect(poolCalls(f)).toHaveLength(1);
    expect(f).toHaveBeenCalledTimes(1);
  });
});

describe("PoolPage: budget, settings and accounts", () => {
  it("server budget: total, named segments, margin, no style", async () => {
    stub();
    const { container } = renderPage();
    await flush();
    const card = screen.getByRole("region", { name: "Server connection budget" });
    expect(card).toHaveTextContent("73 of 97");
    const legend = within(card).getByRole("list", { name: "Budget breakdown" });
    expect(within(legend).getAllByRole("listitem").map((li) => li.textContent)).toEqual([
      "boutique 15", "blog 15", "migrations 16", "accounts 7", "explorer 20", "24 spare", "3 reserved",
    ]);
    expect(card.querySelector("svg")).not.toBeNull();
    expect(container.querySelector("[style]")).toBeNull();
    expect(card).toHaveTextContent("are not counted");
    expect(card).toHaveTextContent("console, collector, pooler authentication");
    expect(card).toHaveTextContent("at most 3 connections");
  });

  it.each([
    [1, 0, "The last Postgres slot stays reserved."],
    [1, 1, "The last 2 Postgres slots stay reserved."],
    [3, 0, "The last 3 Postgres slots stay reserved."],
  ])("budget note: English plural of the reserved slots (%i + %i)", async (su, res, text) => {
    const r = poolReport();
    body = { ...r, postgres: { ...r.postgres, superuserReserved: su, reserved: res } };
    stub();
    renderPage();
    await flush();
    expect(screen.getByRole("region", { name: "Server connection budget" })).toHaveTextContent(text);
  });

  it.each([
    [1, "against the 1 slot Postgres leaves to accounts"],
    [1234, "against the 1,234 slots Postgres leaves to accounts"],
  ])("budget: %i available slots follow the English plural and the grouping", async (available, text) => {
    const r = poolReport();
    body = { ...r, budget: { ...r.budget!, available } };
    stub();
    renderPage();
    await flush();
    expect(screen.getByRole("region", { name: "Server connection budget" })).toHaveTextContent(text);
  });

  it("migrations: the size comes from the report, not from a hard-coded 3", async () => {
    body = poolReport({ migratePoolSize: 4 });
    stub();
    renderPage();
    await flush();
    const card = screen.getByRole("region", { name: "Server connection budget" });
    expect(card).toHaveTextContent("at most 4 connections");
  });

  it.each([
    [1, "at most 1 connection in session mode"],
    [2, "at most 2 connections in session mode"],
  ])("migrations: %d in session mode follows the English plural", async (n, text) => {
    body = poolReport({ migratePoolSize: n });
    stub();
    renderPage();
    await flush();
    const card = screen.getByRole("region", { name: "Server connection budget" });
    expect(card).toHaveTextContent(text);
    expect(card).not.toHaveTextContent("1 connections");
  });

  it("budget exceeded: it says so in sulfur, the bar does not overflow", async () => {
    const r = poolReport();
    body = { ...r, budget: { ...r.budget!, total: 101, margin: -4 } };
    stub();
    renderPage();
    await flush();
    const card = screen.getByRole("region", { name: "Server connection budget" });
    const over = within(card).getAllByText("over by 4").filter(shownEverywhere);
    expect(over).toHaveLength(1);
    expect(over[0]).toHaveClass("text-warn");
    expect(over[0].parentElement).toHaveTextContent("101 of 97");
    for (const rect of card.querySelectorAll("rect")) {
      const x = parseFloat(rect.getAttribute("x") ?? "0");
      const w = parseFloat(rect.getAttribute("width") ?? "0");
      expect(x + w).toBeLessThanOrEqual(100.0001);
    }
  });

  it("settings unreadable: the budget cannot be computed, it says so", async () => {
    body = poolReport({ config: { read: false, mode: "", poolSize: 0, reservePoolSize: 0, reserveTimeoutSeconds: 0, maxClientConn: 0, serverIdleTimeoutSeconds: 0 }, budget: null });
    stub();
    renderPage();
    await flush();
    const card = screen.getByRole("region", { name: "Server connection budget" });
    expect(card).toHaveTextContent("Settings unreadable");
    expect(card.querySelector("svg")).toBeNull();
  });

  it("settings in read mode, with their scope and what changing them costs", async () => {
    stub();
    renderPage();
    await flush();
    const card = screen.getByRole("region", { name: "Pool settings" });
    const rows = within(card).getAllByRole("listitem");
    expect(rows.map((r) => r.querySelector("[data-setting-value]")?.textContent?.replace(/\s/g, " "))).toEqual(["10", "5", "transaction", "1,000", "100"]);
    expect(rows[0]).toHaveTextContent("Pool size");
    expect(rows[0]).toHaveTextContent("The most connections");
    expect(rows[0]).toHaveTextContent("idle for 60 s");
    expect(rows[0]).toHaveTextContent("per database and per account");
    expect(rows[0]).toHaveTextContent("for each database");
    expect(rows[1]).toHaveTextContent("more than 5 s");
    expect(rows[3]).toHaveTextContent("whole server");
    expect(rows[4]).toHaveTextContent("Postgres maximum");
    expect(rows[4]).toHaveTextContent("restarts Postgres");
    // Only the exception carries its cost; the reload is said once, in the note.
    expect(rows[4]).toHaveTextContent("Changing: restarts Postgres");
    rows.slice(0, 4).forEach((r) => expect(r).not.toHaveTextContent("Changing:"));
    expect(card.querySelector("input, select, textarea")).toBeNull();
    expect(card).not.toHaveTextContent("Read-only");
    expect(card).toHaveTextContent("The Postgres maximum needs a restart: requests through PgBouncer wait a few seconds, none is refused.");
  });

  it("during a \"running\" request with a restart, a failed pool read says \"Postgres is restarting\", not the error", async () => {
    settings = poolSettingsView({ pending: "r1", last: { id: "r1", source: "console", state: "running", message: "", restart: true, startedAt: "2026-11-17T10:00:00Z", at: "2026-11-17T10:00:00Z" } });
    stub();
    renderPage();
    await flush();
    status = 500;
    errBody = { error: { code: "internal", message: "Internal error, see the console log." } };
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByText(/Internal error/)).toBeNull();
    expect(screen.getAllByText("Postgres is restarting").length).toBeGreaterThan(0);
    // Once the result is in, the read error shows again.
    settings = poolSettingsView({ last: { id: "r1", source: "console", state: "applied", message: "Settings applied; Postgres cut off for 4.2 s", restart: true, startedAt: "2026-11-17T10:00:00Z", at: "2026-11-17T10:00:05Z" } });
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
    expect(screen.getByRole("alert")).toHaveTextContent("Internal error");
  });

  it("a pool read error outside a restart stays an error", async () => {
    settings = poolSettingsView({ pending: "r1", last: { id: "r1", source: "console", state: "running", message: "", restart: false, startedAt: "2026-11-17T10:00:00Z", at: "2026-11-17T10:00:00Z" } });
    stub();
    renderPage();
    await flush();
    status = 500;
    errBody = { error: { code: "internal", message: "Internal error, see the console log." } };
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
    expect(screen.getByRole("alert")).toHaveTextContent("Internal error");
  });

  it("connections per account: application, migrations, accounts, \"reached\" in sulfur", async () => {
    stub();
    renderPage();
    await flush();
    const card = screen.getByRole("region", { name: "Connections per account" });
    expect(within(card).getByRole("link", { name: /Accounts/ })).toHaveAttribute("href", "/projects/boutique/accounts");
    const rows = within(card).getAllByRole("row").slice(1);
    expect(rows.map((r) => [...r.querySelectorAll("td")].map((td) => td.textContent))).toEqual([
      ["boutique", "7", "pool 10 + 5"],
      ["boutique_migrate", "0", "3 + 5, session mode"],
      ["boutique.lecture", "1", "5"],
      ["boutique.stats", "2", "2, reached"],
    ]);
    expect(within(rows[3]).getByText("2, reached")).toHaveClass("text-warn");
    expect(rows[3].querySelector("rect.fill-warn")).not.toBeNull();
  });

  it("open connections unknown (pooler unreachable) and limit 0: no division by zero", async () => {
    const r = poolerDown();
    body = { ...r, accounts: [...r.accounts, { role: "boutique.coupe", kind: "account", open: 0, openFrom: "postgres", limit: 0, reached: true }] };
    stub();
    renderPage();
    await flush();
    const card = screen.getByRole("region", { name: "Connections per account" });
    const rows = within(card).getAllByRole("row").slice(1);
    expect(within(rows[1]).getByLabelText("unknown")).toHaveTextContent("?");
    expect(rows[0]).toHaveTextContent("database role, all connections");
    expect(rows[4]).toHaveTextContent("0, reached");
    for (const rect of card.querySelectorAll("rect")) expect(rect.getAttribute("width")).not.toMatch(/NaN|Infinity/);
  });
});
