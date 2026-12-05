import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import Project from "./Project";
import { ConnectProvider } from "../connect/ConnectContext";
import { buttonClass } from "../ui";
import { strokeOffenders } from "../ui/guards";
import { legacyClasses } from "../testkit/legacy";

function json(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

const MB = 1024 * 1024;
const NOT_FOUND = { error: { code: "not_found", message: "x" } };

type Server = Record<string, unknown>;
type Proj = Record<string, unknown>;

const baseServer: Server = {
  publicHost: "db.exemple.fr", poolerPort: 6543, poolerTLS: true, postgresVersion: "18.6", connections: 12, maxConnections: 100,
  cpuPercent: 3, memPercent: null, diskPercent: 4, backupDir: "/data/b", backupRetentionDays: 7, backupsEnabled: true,
  backupTime: "03:00", certificate: { mode: "letsencrypt", notAfter: "2027-01-21T13:00:00Z" },
};
const baseProj: Proj = { name: "pilote", sizeBytes: 128 * MB, connections: 8, tables: 23, status: "healthy", statusReason: "", lastBackupAt: null };

const hourly = Array.from({ length: 24 }, () => 0);
const groups = [
  { source: "postgres", sqlState: "28P01", message: 'password authentication failed for user "pilote"', count: 3, first: "2026-11-10T20:00:00Z", last: "2026-11-10T22:14:00Z", hourly },
  { source: "postgres", sqlState: "23505", message: 'duplicate key value violates unique constraint "User_email_key"', count: 41, first: "2026-11-11T08:00:00Z", last: "2026-11-11T10:30:00Z", hourly },
];
const query = (q: string, meanMs: number, calls: number, share: number | null) => ({ queryId: q, query: q, calls, meanMs, totalMs: meanMs * calls, rows: 1, share, cacheHit: null, maxMs: null, minMs: null });
const queries = [
  query("SELECT 1", 2, 50, 0.01),
  query('SELECT id FROM "Transaction" WHERE "userId" = $1 ORDER BY at DESC', 210, 48210, 0.82),
];
const point = (i: number, qps: number | null, ms: number | null, conn: number | null) => ({ start: `2026-11-11T12:${String(i * 5).padStart(2, "0")}:00Z`, queriesPerSec: qps, meanMs: ms, connections: conn, partial: false });

// Health of the database (/status/bases/pilote): a single read for the overview.
type Health = { verdict: Record<string, unknown>; series: unknown[]; queries: Record<string, unknown>; errors: unknown[]; [k: string]: unknown };
const makeHealth = (): Health => ({
  verdict: { level: "ok", slow: null, historyShort: false, likely: "", meanMs: 4, errors: 0, sampledAt: "2026-11-11T12:15:00Z", lastSampleAt: null },
  causes: [], connections: 6, maxConnections: 100, bucketSeconds: 60,
  series: [point(0, 1, 3, 5), point(1, 3.4, 5, 6), point(2, 2, 4, 6), point(3, 3, 4, 7)],
  queries: { items: queries, others: null, partial: false, statsSince: null },
  errors: groups, errorsHourly: null, recent: [],
});

// State of the fake server; health null = /status/* route in 404.
let srv: Server;
let proj: Proj;
let projStatus: number;
let health: Health | null;

function mockFetch() {
  // init: read by the tests (signal, headers), not by the fake API.
  const f = vi.fn<(url: string, init?: RequestInit) => Promise<Response>>(async (url) => {
    const u = String(url);
    if (u.endsWith("/server")) return json(200, srv);
    if (u.endsWith("/connection")) return json(500, { error: { code: "internal", message: "x" } });
    if (u.includes("/status/")) return health === null || !u.startsWith("/api/v1/status/bases/") ? json(404, NOT_FOUND) : json(200, health);
    if (projStatus === 404) return json(404, { error: { code: "project_not_found", message: "No project pilote." } });
    return json(200, { project: proj });
  });
  vi.stubGlobal("fetch", f);
  return f;
}

function setVisibility(v: "visible" | "hidden") {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => v });
  document.dispatchEvent(new Event("visibilitychange"));
}

const renderPage = (name = "pilote") =>
  render(
    <MemoryRouter initialEntries={[`/projects/${name}`]}>
      <ConnectProvider>
        <Routes>
          <Route path="/projects/:name" element={<Project />} />
        </Routes>
      </ConnectProvider>
    </MemoryRouter>,
  );

// Box of the grid of four (Fact), found by its label.
const tile = (label: string) => {
  const found = screen.getAllByText(label).map((el) => el.closest("[data-tile]")).filter(Boolean);
  expect(found).toHaveLength(1);
  return found[0] as HTMLElement;
};
// Status pill, next to the title.
const pill = (text: string) => screen.getByText(text).closest("[data-tone]") as HTMLElement;
const svc = (label: string) => document.querySelector(`[data-svc="${label}"]`) as HTMLElement;
const head = () => document.querySelector("[data-page-head]") as HTMLElement;

beforeEach(() => {
  srv = { ...baseServer };
  proj = { ...baseProj };
  projStatus = 200;
  health = makeHealth();
  setVisibility("visible");
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("Project (overview of a database)", () => {
  it("status as a pill and boxes", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-11T12:30:00Z"));
    proj = { ...baseProj, lastBackupAt: "2026-11-11T03:12:00Z" };
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    expect(pill("Healthy")).toHaveAttribute("data-tone", "ok");
    // "Assembled screen" board: the state is the first of the four boxes.
    expect(pill("Healthy").closest("[data-tile]")).toBe(tile("State"));
    expect(within(tile("State")).getByText("no errors in the past hour")).toBeInTheDocument();
    expect(within(tile("Size")).getByText("23 tables")).toBeInTheDocument();
    expect(within(tile("Connections")).getByText("8 / 100")).toBeInTheDocument();
    expect(within(tile("Last backup")).getByText(/^Nov 11, \d{2}:\d{2}$/)).toBeInTheDocument();
    expect(within(tile("Last backup")).getByText("9 h ago")).toBeInTheDocument();
    expect(screen.queryByText("No backup")).not.toBeInTheDocument();
    expect(tile("Last backup")).not.toHaveAttribute("data-state", "alert");
  });

  it("late backup: tile in alert", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-11T12:30:00Z"));
    proj = { ...baseProj, lastBackupAt: "2026-11-09T03:12:00Z" };
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    expect(tile("Last backup")).toHaveAttribute("data-state", "alert");
    expect(tile("Size")).not.toHaveAttribute("data-state", "alert");
  });

  // The State box already says it: the Last backup box keeps its data, neutral.
  it("never backed up, judged late by the server: said once, on the State box", async () => {
    proj = { ...baseProj, status: "warning", statusCause: "backup", statusReason: "No backup for more than 26 h.", lastBackupAt: null };
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    expect(tile("Last backup")).not.toHaveAttribute("data-state", "alert");
    expect(within(tile("Last backup")).getByText("No backup")).not.toHaveClass("text-warn");
    expect(tile("State")).toHaveTextContent("No backup for more than 26 h.");
  });

  it("late backup the server already reports: said once, on the State box", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-11T12:30:00Z"));
    proj = { ...baseProj, status: "warning", statusCause: "backup", statusReason: "No backup for more than 26 h.", lastBackupAt: "2026-11-09T03:12:00Z" };
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    expect(tile("Last backup")).not.toHaveAttribute("data-state", "alert");
  });

  // The tile follows the cause code, never the wording of the reason.
  it("never backed up, backups unreadable: the tile stays neutral", async () => {
    proj = { ...baseProj, status: "warning", statusCause: "backup-unreadable", statusReason: "Backups unreadable.", lastBackupAt: null };
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    expect(tile("Last backup")).not.toHaveAttribute("data-state", "alert");
  });

  it("never backed up, healthy database: no alert", async () => {
    proj = { ...baseProj, status: "healthy", lastBackupAt: null };
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    expect(tile("Last backup")).not.toHaveAttribute("data-state", "alert");
  });

  it("board layout: 26 px title, four boxes in order, no class from styles.css", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-11T12:30:00Z"));
    proj = { ...baseProj, lastBackupAt: "2026-11-11T03:12:00Z" };
    mockFetch();
    const { container } = renderPage();
    await screen.findByText("128 MB");
    await screen.findByText(/duplicate key value/);
    expect(screen.getByRole("heading", { level: 1, name: "pilote" })).toHaveClass("text-[26px]", "font-mono");
    const labels = [...document.querySelectorAll("[data-tile]")].map((t) => t.querySelector("[data-tile] > div > div")?.textContent);
    expect(labels).toEqual(["State", "Size", "Last backup", "Connections"]);
    expect(within(tile("Size")).getByText("23 tables")).toBeInTheDocument();
    expect(await legacyClasses(container)).toEqual([]);
    expect(container.querySelector("[style]")).toBeNull();
  });

  it("period: segmented control, the active option without a colored stroke", async () => {
    mockFetch();
    renderPage();
    const active = await screen.findByRole("button", { name: "1 h" });
    expect(active.closest("[role='group']")).toHaveAccessibleName("Period");
    expect(active).toHaveAttribute("aria-pressed", "true");
    expect(strokeOffenders(active.className)).toEqual([]);
  });

  it("a single main action at the top: Connect", async () => {
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    // Main button: solid green background of the design system.
    const primary = head().querySelectorAll(".bg-brand-solid");
    expect(primary).toHaveLength(1);
    expect(primary[0]).toHaveAccessibleName("Connect");
    // Copy of the address: discreet icon button.
    expect(within(head()).getByRole("button", { name: "Copy" }).className).toBe(buttonClass({ variant: "ghost", size: "sm", icon: true }));
  });

  it("address, Copy and Connect", async () => {
    vi.useFakeTimers();
    const writeText = vi.fn(async () => {});
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
    mockFetch();
    renderPage();
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    const addr = screen.getByText("db.exemple.fr:6543/pilote");
    expect(addr).toHaveClass("font-mono");
    const connect = screen.getByRole("button", { name: "Connect" });
    expect(connect).not.toHaveAttribute("href");
    fireEvent.click(screen.getByRole("button", { name: "Copy" }));
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(writeText).toHaveBeenCalledWith("db.exemple.fr:6543/pilote");
    expect(screen.getByRole("button", { name: "Copied" })).toHaveAttribute("data-state", "copied");
    await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
    expect(screen.getByRole("button", { name: "Copy" })).toBeInTheDocument();
  });

  it("Connect opens the panel of the database", async () => {
    mockFetch();
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Connect" }));
    const panel = screen.getByRole("dialog", { name: "Connect pilote to your project" });
    expect(await within(panel).findByRole("alert")).toBeInTheDocument();
  });

  it("\"warning\" state: amber pill and reason", async () => {
    proj = { ...baseProj, status: "warning", statusCause: "errors", statusReason: "12 Postgres errors in the past hour." };
    mockFetch();
    renderPage();
    expect(await screen.findByText("12 Postgres errors in the past hour.")).toBeInTheDocument();
    expect(pill("Errors")).toHaveAttribute("data-tone", "warn");
    expect(screen.queryByText("no errors in the past hour")).not.toBeInTheDocument();
  });

  it("\"alert\" state: red pill", async () => {
    proj = { ...baseProj, status: "alert", statusReason: "database unreachable" };
    mockFetch();
    renderPage();
    await screen.findByText("database unreachable");
    expect(pill("Alert")).toHaveAttribute("data-tone", "err");
  });

  it("services line", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-11T12:30:00Z"));
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    const line = screen.getByRole("list", { name: "Services" });
    expect(within(line).getAllByRole("listitem").map((i) => i.textContent)).toEqual([
      "Postgres 18.6", "Pooler with TLS", "Let's Encrypt certificate, valid for 71 days", "Backups every night at 03:00",
    ]);
    // At the bottom of the page, after the lists.
    const lists = screen.getByText("Slowest queries");
    expect(lists.compareDocumentPosition(line) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(svc("Postgres").querySelector("[data-tone=ok]")).not.toBeNull();
  });

  it("services: certificate provided, pooler without TLS", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-11T12:30:00Z"));
    srv = { ...baseServer, poolerTLS: false, certificate: { mode: "provided", notAfter: "2026-11-21T13:00:00Z" } };
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    expect(svc("Pooler")).toHaveTextContent("Pooler without TLS");
    expect(svc("Certificate")).toHaveTextContent("Provided certificate, valid for 10 days");
    expect(svc("Certificate").querySelector("[data-tone=warn]")).not.toBeNull();
  });

  it.each([
    ["2026-11-11T13:00:00Z", "Let's Encrypt certificate, valid for 0 days"],
    ["2026-11-12T13:00:00Z", "Let's Encrypt certificate, valid for 1 day"],
    ["2026-11-13T13:00:00Z", "Let's Encrypt certificate, valid for 2 days"],
  ])("services: English plural of the certificate days (expires %s)", async (notAfter, text) => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-11T12:30:00Z"));
    srv = { ...baseServer, certificate: { mode: "letsencrypt", notAfter } };
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    expect(svc("Certificate")).toHaveTextContent(text);
  });

  it("certificate.mode = none: \"TLS off\"", async () => {
    srv = { ...baseServer, poolerTLS: false, certificate: { mode: "none", notAfter: null } };
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    expect(svc("Certificate")).toHaveTextContent("TLS off");
  });

  it("certificate without a readable date: \"Certificate unreadable\"", async () => {
    srv = { ...baseServer, certificate: { mode: "letsencrypt", notAfter: null } };
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    expect(svc("Certificate")).toHaveTextContent("Certificate unreadable");
  });

  it("database without reading or backup: a single line in place of the three frames", async () => {
    health = { ...makeHealth(), series: [] };
    mockFetch();
    renderPage();
    expect(await screen.findByText("No readings yet: the charts appear after a few minutes of activity.")).toBeInTheDocument();
    expect(screen.queryByText("Queries per second")).not.toBeInTheDocument();
    expect(screen.queryByRole("img")).not.toBeInTheDocument();
    expect(within(tile("Last backup")).getByText("No backup")).toBeInTheDocument();
    expect(screen.getByText("The first one runs tonight at 03:00.")).toBeInTheDocument();
  });

  it("backups turned off", async () => {
    srv = { ...baseServer, backupsEnabled: false };
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    expect(within(tile("Last backup")).getByText("Backups turned off")).toBeInTheDocument();
    expect(screen.queryByText("No backup")).not.toBeInTheDocument();
    expect(svc("Backups")).toHaveTextContent("Backups are off");
  });

  // Curve card, found by its title.
  const chart = (title: string) => screen.getByRole("heading", { name: title }).closest("[data-chart]") as HTMLElement;

  it("activity: three curves, large value, marker and hours below", async () => {
    mockFetch();
    renderPage();
    expect(await screen.findByRole("heading", { name: "Activity" })).toBeInTheDocument();
    await screen.findByRole("img", { name: /^Queries per second/ });
    const qps = chart("Queries per second");
    expect(qps).toHaveTextContent("max 3.4");
    expect(qps).toHaveTextContent("2.4average");
    expect(within(qps).getAllByTestId("hour").map((h) => h.textContent)).toHaveLength(4);
    const ms = chart("Response time");
    expect(ms).toHaveTextContent("max 5 ms");
    expect(ms).toHaveTextContent("4 msaverage");
    expect(within(ms).getByRole("img")).toBeInTheDocument();
    const conn = chart("Connections");
    expect(conn).toHaveTextContent("limit 100");
    expect(conn).toHaveTextContent("7open");
    expect(screen.queryByRole("heading", { name: "Size" })).toBeNull();
    expect(screen.getByRole("button", { name: "1 h" })).toHaveAttribute("aria-pressed", "true");
  });

  it("slowness: response time in sulfur, \"usual\" marker, duration and snail in the State box", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-11T12:30:00Z"));
    proj = { ...baseProj, status: "warning", statusCause: "slow", statusReason: "Slow for 2 h: 310 ms instead of 4 ms." };
    health = {
      ...makeHealth(),
      verdict: { ...makeHealth().verdict, level: "warning", slow: { since: "2026-11-11T10:11:00Z", meanMs: 310, baselineMs: 4 } },
      causes: [{ code: "slow", level: "warning", title: "Slowness", evidence: "Mean time 310 ms instead of 4 ms. A single query takes 82% of the time.", main: true, share: 0.82 }],
    };
    mockFetch();
    renderPage();
    expect(await within(await screen.findByText("Response time").then((h) => h.closest("[data-chart]") as HTMLElement)).findByText("usual 4 ms")).toBeInTheDocument();
    expect(within(chart("Response time")).getByText("4 ms")).toHaveClass("text-warn");
    // The duration once, the share of the heaviest query; never the server reason glued back.
    expect(within(tile("State")).getByText("Slow for 2 h 19 min: a query takes 82% of the time.")).toBeInTheDocument();
    expect(tile("State").querySelector("svg.lucide-snail")).not.toBeNull();
    // The pill says the cause, as on the home page cards.
    expect(pill("Slowness")).toHaveAttribute("data-tone", "warn");
  });

  it("slowness without a known share: both times, the duration once", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-11T12:30:00Z"));
    proj = { ...baseProj, status: "warning", statusCause: "slow", statusReason: "Slow for 2 h: 310 ms instead of 4 ms." };
    health = { ...makeHealth(), verdict: { ...makeHealth().verdict, level: "warning", slow: { since: "2026-11-11T10:11:00Z", meanMs: 310, baselineMs: 4 } } };
    mockFetch();
    renderPage();
    expect(await within(await screen.findByText("Last backup").then(() => tile("State"))).findByText("Slow for 2 h 19 min: 310 ms instead of 4 ms.")).toBeInTheDocument();
  });

  it.each([
    ["errors", "3 Postgres errors in the past hour."],
    ["backup", "No backup for more than 26 h."],
  ])("cause %s, the database is also slow: the server reason as it is, without duration", async (cause, reason) => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-11T12:30:00Z"));
    proj = { ...baseProj, status: "warning", statusCause: cause, statusReason: reason };
    health = { ...makeHealth(), verdict: { ...makeHealth().verdict, level: "warning", slow: { since: "2026-11-11T10:11:00Z", meanMs: 310, baselineMs: 4 } } };
    mockFetch();
    renderPage();
    await screen.findByText(/duplicate key value/);
    expect(within(tile("State")).getByText(reason)).toBeInTheDocument();
    expect(tile("State")).not.toHaveTextContent("for 2 h 19");
  });

  it("a curve is drawn from two measures; a single measure: the value without a curve", async () => {
    health = { ...makeHealth(), series: [point(0, null, null, 5), point(1, 2, null, null), point(2, 4, 3, null)] };
    mockFetch();
    renderPage();
    await screen.findByRole("img", { name: /^Queries per second/ });
    expect(within(chart("Response time")).queryByRole("img")).toBeNull();
    expect(chart("Response time")).toHaveTextContent("3 ms");
    expect(within(chart("Connections")).queryByRole("img")).toBeNull();
    expect(chart("Connections")).toHaveTextContent("5open");
  });

  it("shortcuts under the address: tables, SQL editor, backups", async () => {
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    const quick = screen.getByRole("navigation", { name: "Shortcuts" });
    expect(within(quick).getAllByRole("link").map((l) => [l.textContent, l.getAttribute("href")])).toEqual([
      ["Open the tables", "/projects/pilote/tables"],
      ["SQL editor", "/projects/pilote/sql"],
      ["Backups", "/projects/pilote/backups"],
    ]);
  });

  it("latest errors and slowest queries", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-11T12:30:00Z"));
    mockFetch();
    renderPage();
    const errList = (await screen.findByText(/duplicate key value/)).closest("ul") as HTMLElement;
    const errRows = within(errList).getAllByRole("listitem");
    // The most recent first; count and age on the right.
    expect(errRows[0]).toHaveTextContent(/duplicate key value/);
    expect(errRows[0]).toHaveTextContent("Postgres 23505");
    expect(within(errRows[0]).getByTestId("n")).toHaveTextContent("412 h ago");
    expect(within(errRows[0]).getByTestId("n")).toHaveClass("text-right");
    expect(within(errRows[1]).getByTestId("n")).toHaveTextContent("314 h ago");
    expect(screen.getByRole("link", { name: "All errors" })).toHaveAttribute("href", "/projects/pilote/health#errors");

    const q = screen.getByText(/FROM "Transaction"/);
    expect(q).toHaveClass("font-mono");
    expect(q).toHaveAttribute("title", queries[1].query);
    const qRows = within(q.closest("ul") as HTMLElement).getAllByRole("listitem");
    // The slowest first.
    expect(qRows[0]).toContainElement(q);
    expect(qRows[0]).toHaveTextContent("48,210 calls");
    expect(within(qRows[0]).getByTestId("n")).toHaveTextContent("210 ms82% of the time");
    expect(screen.getByRole("link", { name: "All slow queries" })).toHaveAttribute("href", "/projects/pilote/health#queries");
  });

  it.each([[0, "0 tables"], [1, "1 table"], [2, "2 tables"]])("table count %i: %s", async (tables, text) => {
    proj = { ...baseProj, tables };
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    expect(within(tile("Size")).getByText(text)).toBeInTheDocument();
  });

  it.each([[1, "1 call"], [2, "2 calls"]])("slowest queries with %i call(s): %s", async (calls, text) => {
    health = { ...makeHealth(), queries: { items: [query("SELECT 7", 3, calls, 0.5)], others: null, partial: false, statsSince: null } };
    mockFetch();
    renderPage();
    const q = await screen.findByText("SELECT 7");
    expect(within(q.closest("li") as HTMLElement).getByText(text, { exact: false })).toHaveTextContent(new RegExp(`^${text}$`));
  });

  it("a single read of the measures: the health of this database", async () => {
    const f = mockFetch();
    renderPage();
    await screen.findByText(/duplicate key value/);
    const urls = f.mock.calls.map(([u]) => String(u)).filter((u) => u.includes("/status"));
    expect(urls).toEqual(["/api/v1/status/bases/pilote?range=1h"]);
  });

  it("no errors, no queries", async () => {
    health = { ...makeHealth(), errors: [], queries: { items: [], others: null, partial: false, statsSince: null } };
    mockFetch();
    renderPage();
    expect(await screen.findByText("No errors in this period.")).toBeInTheDocument();
    expect(screen.getByText("No queries in this period.")).toBeInTheDocument();
  });

  it("no collector (/status/* in 404): Unavailable in place of the charts and the cards", async () => {
    health = null;
    mockFetch();
    renderPage();
    expect(await screen.findByText(/Readings unavailable/)).toBeInTheDocument();
    expect(screen.queryByRole("img")).not.toBeInTheDocument();
    expect(screen.queryByText("Latest errors")).not.toBeInTheDocument();
    expect(screen.queryByText("Slowest queries")).not.toBeInTheDocument();
    expect(screen.queryByText(/No readings yet/)).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    // The rest of the page is there.
    expect(screen.getByText("128 MB")).toBeInTheDocument();
    expect(svc("Postgres")).toHaveTextContent("Postgres 18.6");
  });

  it("changing the period restarts the read with range=7d, and cancels the previous one", async () => {
    vi.useFakeTimers();
    const f = mockFetch();
    renderPage();
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    const firstSeries = f.mock.calls.find(([u]) => String(u).includes("range=1h"));
    f.mockClear();
    fireEvent.click(screen.getByRole("button", { name: "7 d" }));
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    const urls = f.mock.calls.map(([u]) => String(u));
    expect(urls.filter((u) => u.includes("/status"))).toEqual(["/api/v1/status/bases/pilote?range=7d"]);
    expect(screen.getByRole("button", { name: "7 d" })).toHaveAttribute("aria-pressed", "true");
    expect(firstSeries?.[1]?.signal?.aborted).toBe(true);
  });

  it("no more deletion or regeneration on the overview", async () => {
    mockFetch();
    renderPage();
    await screen.findByText("128 MB");
    expect(screen.queryByRole("button", { name: "Delete database" })).not.toBeInTheDocument();
    expect(screen.queryByText("Regenerate password")).not.toBeInTheDocument();
    expect(screen.queryByText("Main database")).not.toBeInTheDocument();
    expect(screen.queryByText(/version 3/)).not.toBeInTheDocument();
  });

  it("two polled calls at most (over two rounds)", async () => {
    vi.useFakeTimers();
    const times = new Map<string, number[]>();
    const f = mockFetch();
    const inner = f.getMockImplementation()!;
    f.mockImplementation(async (url: string, init?: RequestInit) => {
      const u = String(url);
      times.set(u, [...(times.get(u) ?? []), Date.now()]);
      return inner(url, init);
    });
    renderPage();
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect([...times.keys()].sort()).toEqual([
      "/api/v1/projects/pilote",
      "/api/v1/server",
      "/api/v1/status/bases/pilote?range=1h",
    ]);
    // A polled call = URLs read at the same instants.
    const pollers = new Set([...times.values()].map((t) => t.join(",")));
    expect(pollers.size).toBeLessThanOrEqual(2);
    expect(times.get("/api/v1/status/bases/pilote?range=1h")).toHaveLength(2);
  });

  it("404", async () => {
    projStatus = 404;
    mockFetch();
    renderPage("fantome");
    const msg = await screen.findByText((_, el) => el?.tagName === "P" && el.textContent === "No project fantome.");
    expect(msg.querySelector("code")).toHaveTextContent("fantome");
    expect(screen.getByRole("link", { name: "All projects" })).toHaveAttribute("href", "/");
  });

  it("no call when the tab is hidden", async () => {
    vi.useFakeTimers();
    const f = mockFetch();
    renderPage();
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(f).toHaveBeenCalledTimes(3);
    setVisibility("hidden");
    f.mockClear();
    await act(async () => { await vi.advanceTimersByTimeAsync(90_000); });
    expect(f).toHaveBeenCalledTimes(0);
    setVisibility("visible");
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(f).toHaveBeenCalledTimes(3);
  });

  it("polling: the ticks carry X-Basalith-Poll, not the first load", async () => {
    vi.useFakeTimers();
    const f = mockFetch();
    renderPage();
    const pollOf = (i: number) => new Headers(f.mock.calls[i][1]?.headers).get("X-Basalith-Poll");
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(f).toHaveBeenCalledTimes(3);
    expect([0, 1, 2].map(pollOf)).toEqual([null, null, null]);
    await act(async () => { await vi.advanceTimersByTimeAsync(15_000); });
    expect(f).toHaveBeenCalledTimes(5);
    expect([pollOf(3), pollOf(4)]).toEqual(["1", "1"]);
  });

  it("activity reread at 60 s, not 15 s", async () => {
    vi.useFakeTimers();
    const f = mockFetch();
    renderPage();
    const count = () => f.mock.calls.filter(([u]) => String(u).includes("/status/bases/pilote?range=1h")).length;
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(count()).toBe(1);
    await act(async () => { await vi.advanceTimersByTimeAsync(45_000); });
    expect(count()).toBe(1);
    await act(async () => { await vi.advanceTimersByTimeAsync(15_000); });
    expect(count()).toBe(2);
  });

  it("after a 404, no more polling", async () => {
    vi.useFakeTimers();
    projStatus = 404;
    const f = mockFetch();
    renderPage("fantome");
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(screen.getByText("No project", { exact: false })).toBeInTheDocument();
    f.mockClear();
    await act(async () => { await vi.advanceTimersByTimeAsync(120_000); });
    setVisibility("hidden");
    setVisibility("visible");
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(f).toHaveBeenCalledTimes(0);
  });

  it("mounted with the tab hidden: no call", async () => {
    vi.useFakeTimers();
    setVisibility("hidden");
    const f = mockFetch();
    renderPage();
    await act(async () => { await vi.advanceTimersByTimeAsync(90_000); });
    expect(f).toHaveBeenCalledTimes(0);
  });
});
