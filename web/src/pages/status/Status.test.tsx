import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import type { InventoryResponse, PeriodResponse, StatusBase, StatusResponse } from "../../api-types";
import { makeSnap } from "../server/testFixture";
import { legacyClasses } from "../../testkit/legacy";
import { strokeOffenders } from "../../ui/guards";
import Status from "./Status";
import { ServerStatusProvider, useServerStatus } from "../../layout/serverStatus";

function Level() {
  return <p data-testid="lvl">{useServerStatus()?.verdict.level ?? "unknown"}</p>;
}

function json(body: unknown) {
  return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
}

const bucket = (i: number) => ({
  start: `2026-11-12T10:0${i}:00Z`, cpuPercent: 10 * (i + 1), memPercent: 30, diskPercent: 4,
  connections: 5, maxConnections: 40, queriesPerSec: 12, transactionsPerSec: 3,
  pgErrors: i, poolerErrors: 0, errorRate: 0.05, poolerWaiting: 0,
});

const base = (over: Partial<StatusBase>): StatusBase => ({
  name: "journal", level: "ok", slow: null, reason: "", meanMs: 3, connections: 9, maxConnections: 100, ...over,
});

let status: StatusResponse;
let period: PeriodResponse;
// Reading (server checks), also read by Health.
let snap: InventoryResponse;

function mockFetch() {
  const f = vi.fn(async (url: string) => {
    const u = String(url);
    if (u === "/api/v1/server") return json({ postgresVersion: "17.2" });
    if (u === "/api/v1/server/inventory") return json(snap);
    if (u.startsWith("/api/v1/status/period")) return json(period);
    return json(status);
  });
  vi.stubGlobal("fetch", f);
  return f;
}
const urls = (f: ReturnType<typeof mockFetch>) => f.mock.calls.map((c) => String(c[0]));

function setVisibility(v: "visible" | "hidden") {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => v });
  document.dispatchEvent(new Event("visibilitychange"));
}

const renderPage = () => render(<MemoryRouter><Status /></MemoryRouter>);

beforeEach(() => {
  setVisibility("visible");
  snap = makeSnap();
  status = {
    verdict: {
      level: "warning",
      reasons: [
        { code: "cpu", level: "warning", message: "CPU at 62% on average over 15 min. Check the slow queries below." },
        { code: "disk", level: "warning", message: "Disk 85% full. Delete old backups or grow the disk before it fills up." },
      ],
      sampledAt: "2026-11-12T10:02:00Z",
    },
    bucketSeconds: 60,
    series: [bucket(0), bucket(1), bucket(2)],
    logBytes: 8600000,
    ingest: { lostBytes: 0, skippedLines: 0, lagSeconds: 0, statementsEvicted: 0 },
    bases: [
      base({ name: "verif10", level: "alert", slow: { since: "2026-11-12T09:20:00Z", meanMs: 310, baselineMs: 4 }, reason: "A query takes 82% of the time.", meanMs: 310, connections: 94 }),
      base({ name: "boutique", level: "warning", reason: "No backup for more than 26 h.", meanMs: 6 }),
      base({ name: "journal", meanMs: null }),
    ],
  };
  period = {
    queries: {
      items: [
        { queryId: "9007199254740993", database: "verif10", query: "select a from orders", calls: 10, meanMs: 5, totalMs: 50, rows: 1, share: 0.5, cacheHit: null, maxMs: null, minMs: null },
      ],
      others: null, partial: false,
    },
    errors: [
      { database: "boutique", source: "postgres", sqlState: "23505", message: "duplicate key", count: 7, first: "2026-11-12T09:00:00Z", last: "2026-11-12T10:00:00Z", hourly: Array(24).fill(0) },
    ],
  };
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("Status", () => {
  it("three polled reads and the header, nothing else; the period rereads the two of Health", async () => {
    const f = mockFetch();
    renderPage();
    await screen.findByRole("heading", { name: "Needs attention" });
    await screen.findByRole("region", { name: "Server checks" });
    expect(urls(f).sort()).toEqual(["/api/v1/server", "/api/v1/server/inventory", "/api/v1/status/period?range=1h", "/api/v1/status?range=1h"]);
    f.mockClear();
    // Recognizable 24 h responses: we wait until they are shown.
    period = { ...period, queries: { ...period.queries, items: [{ ...period.queries.items[0], query: "select b from orders" }] } };
    fireEvent.click(screen.getByRole("button", { name: "24 h" }));
    await vi.waitFor(() => expect(f).toHaveBeenCalledTimes(2));
    expect(urls(f).sort()).toEqual(["/api/v1/status/period?range=24h", "/api/v1/status?range=24h"]);
    expect(await screen.findByText("select b from orders")).toBeInTheDocument();
    await vi.waitFor(() => expect(document.querySelector("[data-health]")).toHaveAttribute("aria-busy", "false"));
  });

  it("publishes the status it read for the shell dot, without an extra read", async () => {
    const f = mockFetch();
    render(<MemoryRouter><ServerStatusProvider enabled={false}><Status /><Level /></ServerStatusProvider></MemoryRouter>);
    expect(await screen.findByText("warning")).toBeInTheDocument();
    expect(urls(f).filter((u) => u.startsWith("/api/v1/status?"))).toHaveLength(1);
  });

  it("failed read: publishes null, the dot does not keep a stale level", async () => {
    vi.useFakeTimers();
    let fail = false;
    const f = mockFetch();
    const inner = f.getMockImplementation()!;
    f.mockImplementation(async (url: string) => (fail && String(url).startsWith("/api/v1/status?") ? new Response("{}", { status: 500 }) : inner(url)));
    render(<MemoryRouter><ServerStatusProvider enabled={false}><Status /><Level /></ServerStatusProvider></MemoryRouter>);
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(screen.getByTestId("lvl")).toHaveTextContent("warning");
    fail = true;
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(screen.getByTestId("lvl")).toHaveTextContent("unknown");
  });

  it("verdict: title and each reason in a list", async () => {
    mockFetch();
    renderPage();
    const v = await screen.findByRole("region", { name: "Verdict" });
    expect(v).toHaveTextContent("Needs attention");
    const items = within(v).getAllByRole("listitem").map((li) => li.textContent);
    expect(items).toEqual(["CPU at 62% on average over 15 min. Check the slow queries below.", "Disk 85% full. Delete old backups or grow the disk before it fills up."]);
    // Box in the template of the database page: label, level as a pill, alert icon.
    expect(v).toHaveTextContent(/^State/);
    expect(within(v).getByRole("heading", { name: "Needs attention" }).querySelector("[data-tone]")).toHaveAttribute("data-tone", "warn");
    expect(v.querySelector("[data-verdict-icon] svg")).toHaveClass("lucide-triangle-alert");
  });

  it("server ok and a database in warning: the server holds up, button to the worst one", async () => {
    status.verdict = { level: "ok", reasons: [], sampledAt: "2026-11-12T10:02:00Z" };
    status.bases = [base({ name: "verif10", level: "warning", reason: "A lock is blocking." }), base({})];
    mockFetch();
    renderPage();
    expect(await screen.findByRole("heading", { name: "All good" })).toBeInTheDocument();
    expect(screen.getByText("The server is holding up; 1 database to look at below.")).toBeInTheDocument();
    const go = screen.getByRole("link", { name: "See verif10" });
    expect(go).toHaveAttribute("href", "/projects/verif10/health");
  });

  it("server ok and two databases in warning: plural sentence", async () => {
    status.verdict = { level: "ok", reasons: [], sampledAt: "2026-11-12T10:02:00Z" };
    status.bases = [base({ name: "a", level: "warning", reason: "A lock is blocking." }), base({ name: "b", level: "warning", reason: "A lock is blocking." })];
    mockFetch();
    renderPage();
    expect(await screen.findByText("The server is holding up; 2 databases to look at below.")).toBeInTheDocument();
  });

  it.each([
    [1, "1 line skipped."], [2, "2 lines skipped."],
  ])("measure reliability, %i skipped line(s): %s", async (n, text) => {
    status.ingest = { lostBytes: 0, skippedLines: n, lagSeconds: 0, statementsEvicted: 0 };
    mockFetch();
    renderPage();
    expect(await screen.findByText(text)).toBeInTheDocument();
  });

  it("all good everywhere: no sentence, no button", async () => {
    status.verdict = { level: "ok", reasons: [], sampledAt: "2026-11-12T10:02:00Z" };
    status.bases = [base({})];
    mockFetch();
    renderPage();
    const v = await screen.findByRole("region", { name: "Verdict" });
    expect(within(v).getByRole("heading", { name: "All good" })).toBeInTheDocument();
    expect(v).toHaveTextContent("Nothing to report in this period.");
    // The pulse when all is well.
    expect(v.querySelector("[data-verdict-icon] svg")).toHaveClass("lucide-activity");
    expect(screen.queryByText(/The server is holding up/)).toBeNull();
    expect(screen.queryByRole("link", { name: /^See / })).toBeNull();
  });

  it("databases in the served order, links to their Health, pill and mean time", async () => {
    mockFetch();
    renderPage();
    const card = (await screen.findByRole("heading", { name: "Databases" })).closest("section")!;
    const links = within(card).getAllByRole("link");
    expect(links.map((l) => l.getAttribute("href"))).toEqual([
      "/projects/verif10/health", "/projects/boutique/health", "/projects/journal/health",
    ]);
    expect(within(links[0]).getByText("Slow")).toBeInTheDocument();
    expect(within(links[0]).getByText("310 ms")).toBeInTheDocument();
    expect(within(links[0]).getByText("94 / 100")).toBeInTheDocument();
    expect(within(links[1]).getByText("Needs attention")).toBeInTheDocument();
    expect(within(links[2]).getByText("Nothing to report.")).toBeInTheDocument();
    expect(within(links[2]).getByText("–")).toBeInTheDocument();
  });

  it("CPU, Memory, Disk, Connections tiles, each with its curve", async () => {
    mockFetch();
    const { container } = renderPage();
    await screen.findByRole("heading", { name: "Needs attention" });
    const tiles = Array.from(container.querySelectorAll("[data-tiles] [data-tile]"));
    expect(tiles.map((t) => t.querySelector("[data-tile-label]")?.textContent)).toEqual(["CPU", "Memory", "Disk", "Connections"]);
    for (const t of tiles) expect(within(t as HTMLElement).getByRole("img")).toBeInTheDocument();
    expect(tiles[0]).toHaveTextContent("30%");
    expect(tiles[3]).toHaveTextContent("5 / 40");
  });

  it("queries and errors of the whole server, with the database name", async () => {
    mockFetch();
    renderPage();
    expect(await screen.findByText("select a from orders")).toBeInTheDocument();
    const req = screen.getByRole("region", { name: "Queries" });
    const row = req.querySelector("tbody tr[data-query]")!;
    expect(row.querySelectorAll("td")[1]).toHaveTextContent(/^verif10$/);
    // Extremes not read on the whole server: neither Max nor Min.
    expect([...req.querySelectorAll("th")].map((th) => th.textContent)).toEqual(
      ["Query", "Database", "Calls", "Total time", "Mean", "Rows", "Cache", "Share of time"],
    );
    expect(within(req).getByText("From the whole server")).toBeInTheDocument();
    expect(screen.getByText("duplicate key")).toBeInTheDocument();
    expect(screen.getByText(/boutique · Postgres 23505/)).toBeInTheDocument();
  });

  it("queries and messages rendered as text, never HTML", async () => {
    period.queries.items[0].query = "<img src=x onerror=alert(1)>";
    period.errors[0].message = "<img src=x onerror=alert(2)>";
    mockFetch();
    const { container } = renderPage();
    expect(await screen.findByText("<img src=x onerror=alert(1)>")).toBeInTheDocument();
    expect(container.querySelector("img")).toBeNull();
  });

  it("measure reliability: closed when everything is 0", async () => {
    mockFetch();
    renderPage();
    await screen.findByText("Nothing lost in this period");
    expect(screen.getByText("Measure reliability").closest("details")).not.toHaveAttribute("open");
    expect(screen.getByText("Postgres log")).toBeInTheDocument();
    expect(screen.getByText("Queries evicted from pg_stat_statements")).toBeInTheDocument();
    expect(screen.getByText("Log size")).toBeInTheDocument();
    expect(screen.getByText("8.2 MB")).toBeInTheDocument();
  });

  it("measure reliability: open with lost bytes", async () => {
    status.ingest = { lostBytes: 1024, skippedLines: 0, lagSeconds: 0, statementsEvicted: 0 };
    mockFetch();
    renderPage();
    await screen.findByText("Measures are missing in this period");
    expect(screen.getByText("Measure reliability").closest("details")).toHaveAttribute("open");
    expect(screen.getByText("1.0 KB of log lost unread.")).toBeInTheDocument();
  });

  it("server errors: rows without a detail to open", async () => {
    mockFetch();
    renderPage();
    await screen.findByText("duplicate key");
    expect(screen.getByRole("region", { name: "Errors" }).querySelector("details")).toBeNull();
    fireEvent.click(screen.getByText("duplicate key"));
    expect(screen.queryByText("No recent occurrence kept.")).toBeNull();
  });

  it("database name with \"&\": encoded link and See button", async () => {
    status.bases = [base({ name: "a&b", level: "warning", reason: "A lock is blocking." })];
    mockFetch();
    renderPage();
    const go = await screen.findByRole("link", { name: "See a&b" });
    expect(go).toHaveAttribute("href", "/projects/a%26b/health");
    const card = screen.getByRole("heading", { name: "Databases" }).closest("section")!;
    expect(within(card).getByRole("link")).toHaveAttribute("href", "/projects/a%26b/health");
  });

  it("no database: says so", async () => {
    status.bases = [];
    mockFetch();
    renderPage();
    expect(await screen.findByText("No databases.")).toBeInTheDocument();
  });

  it("unknown connections: en dash like the rows", async () => {
    status.series = [{ ...bucket(0), connections: null, maxConnections: null }];
    mockFetch();
    const { container } = renderPage();
    await screen.findByText("Databases");
    const tile = container.querySelectorAll("[data-tiles] [data-tile]")[3];
    expect(tile.querySelector("[data-tile-value]")).toHaveTextContent("–");
  });

  it("at most one main button", async () => {
    mockFetch();
    const { container } = renderPage();
    await screen.findByRole("heading", { name: "Needs attention" });
    // Main button of the design system, or of the old stylesheet (server frame, task 12).
    expect(container.querySelectorAll(".bg-brand-solid, .btn.primary").length).toBeLessThanOrEqual(1);
  });

  it("a failed read does not remove the other", async () => {
    const f = mockFetch();
    const ok = f.getMockImplementation()!;
    f.mockImplementation(async (url: string) =>
      String(url).startsWith("/api/v1/status/period")
        ? new Response(JSON.stringify({ error: { code: "internal", message: "Measures unavailable." } }), { status: 500, headers: { "Content-Type": "application/json" } })
        : ok(url));
    renderPage();
    expect(await screen.findByRole("alert")).toHaveTextContent("Measures unavailable.");
    expect(screen.getByRole("heading", { name: "Needs attention" })).toBeInTheDocument();
  });

  it("aria-busy while the period changes", async () => {
    const f = mockFetch();
    renderPage();
    await screen.findByRole("heading", { name: "Needs attention" });
    expect(screen.getByRole("region", { name: "Verdict" })).toHaveAttribute("aria-busy", "false");
    f.mockImplementation(() => new Promise<Response>(() => {}));
    fireEvent.click(screen.getByRole("button", { name: "7 d" }));
    expect(screen.getByRole("region", { name: "Verdict" })).toHaveAttribute("aria-busy", "true");
  });

  it("poll header: absent on the first call of each route, present at 60 s", async () => {
    vi.useFakeTimers();
    const f = mockFetch();
    renderPage();
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    const hdr = (c: unknown[]) => (c[1] as RequestInit).headers as Record<string, string>;
    // Health (two routes), the reading, and the header (read once, never polled).
    expect(f).toHaveBeenCalledTimes(4);
    for (const c of f.mock.calls) expect(hdr(c)["X-Basalith-Poll"]).toBeUndefined();
    f.mockClear();
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(urls(f).sort()).toEqual(["/api/v1/server/inventory", "/api/v1/status/period?range=1h", "/api/v1/status?range=1h"]);
    for (const c of f.mock.calls) expect(hdr(c)["X-Basalith-Poll"]).toBe("1");
  });

  it("polling every 60 s, not 15 s", async () => {
    vi.useFakeTimers();
    const f = mockFetch();
    renderPage();
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    f.mockClear();
    await act(async () => { await vi.advanceTimersByTimeAsync(45_000); });
    expect(f).not.toHaveBeenCalled();
    await act(async () => { await vi.advanceTimersByTimeAsync(15_000); });
    expect(f).toHaveBeenCalledTimes(3);
  });

  it("nothing goes out when the tab is hidden", async () => {
    vi.useFakeTimers();
    setVisibility("hidden");
    const f = mockFetch();
    renderPage();
    await act(async () => { await vi.advanceTimersByTimeAsync(180_000); });
    // Only the header (Postgres version, read once) goes out: no polling.
    expect(urls(f)).toEqual(["/api/v1/server"]);
  });
});

describe("Status: design system", () => {
  it("verdict, databases, tiles, queries, errors and reliability: no class from styles.css", async () => {
    status.ingest = { lostBytes: 1024, skippedLines: 0, lagSeconds: 0, statementsEvicted: 0 };
    mockFetch();
    const { container } = renderPage();
    await screen.findByRole("heading", { name: "Databases" });
    await screen.findByText("select a from orders");
    fireEvent.click(screen.getByText("select a from orders"));
    const parts = [
      screen.getByRole("region", { name: "Verdict" }),
      screen.getByRole("heading", { name: "Databases" }).closest("section")!,
      container.querySelector("[data-tiles]")!,
      screen.getByRole("region", { name: "Queries" }),
      screen.getByRole("region", { name: "Errors" }),
      screen.getByText("Measure reliability").closest("details")!,
    ];
    for (const p of parts) expect(await legacyClasses(p)).toEqual([]);
  });

  it("chosen period and pills: background and text, without a colored stroke", async () => {
    mockFetch();
    renderPage();
    const card = (await screen.findByRole("heading", { name: "Databases" })).closest("section")!;
    const on = within(screen.getByRole("group", { name: "Period" })).getByRole("button", { name: "1 h" });
    expect(on).toHaveAttribute("aria-pressed", "true");
    expect(strokeOffenders(on.className)).toEqual([]);
    expect(within(card).getByText("Slow").closest("[data-tone]")).toHaveAttribute("data-tone", "err");
    for (const l of within(card).getAllByRole("link")) expect(strokeOffenders(l.className)).toEqual([]);
  });
});

describe("Status: header", () => {
  it("a single h1 (Health), a single header, the period choice on the right", async () => {
    mockFetch();
    const { container } = renderPage();
    await screen.findByText("Postgres 17.2");
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(/^Health$/);
    const heads = container.querySelectorAll("[data-page-head]");
    expect(heads).toHaveLength(1);
    expect(heads[0]).toContainElement(screen.getByRole("group", { name: "Period" }));
  });
});

describe("Status: inventory checks", () => {
  it("no failure: everything is in order, age and version", async () => {
    mockFetch();
    renderPage();
    const v = await screen.findByRole("region", { name: "Server checks" });
    expect(within(v).getByRole("heading", { name: "Everything is in order" })).toBeInTheDocument();
    expect(v.querySelector("[data-verdict-icon] svg")).toHaveClass("lucide-shield-check");
    expect(v).toHaveTextContent("Inventory 40 s ago · Basalith 1.4.0");
    expect(screen.queryByText(/Inventory stopped/)).toBeNull();
    // The Health verdict stays the only one named "Verdict".
    expect(screen.getAllByRole("region", { name: "Verdict" })).toHaveLength(1);
  });

  it("two blocking failures: to fix, fix to copy", async () => {
    snap.checks = [
      { id: "containers", title: "Containers", status: "failed", detail: "basalith-pgbouncer: stopped (exited)", fix: "Run sudo docker start basalith-pgbouncer, then look at sudo docker logs --tail 50 basalith-pgbouncer.", blocking: true },
      { id: "cert", title: "Certificate", status: "failed", detail: "expired since Nov 10, 2026", fix: "Run sudo basalith cert renew --force.", blocking: true },
      { id: "ports", title: "Other ports", status: "failed", detail: "ports open to everyone, unknown to Basalith: 8080", fix: "Find the program with sudo ss -ltnup. If you do not need it reachable from the Internet, close its port in your firewall: the Basalith firewall module is off.", blocking: false },
    ];
    mockFetch();
    renderPage();
    const v = await screen.findByRole("region", { name: "Server checks" });
    expect(within(v).getByRole("heading", { name: "2 checks to fix" })).toBeInTheDocument();
    expect(v.querySelector("[data-verdict-icon] svg")).toHaveClass("lucide-shield-x");
    expect(v).toHaveTextContent("Containers");
    expect(v).toHaveTextContent("basalith-pgbouncer: stopped (exited)");
    // The fix reads in full, and each command in it copies on its own.
    expect(v).toHaveTextContent("Run sudo docker start basalith-pgbouncer, then look at sudo docker logs --tail 50 basalith-pgbouncer.");
    const codes = [...v.querySelectorAll("[data-cmd] code")].map((c) => c.textContent);
    expect(codes).toEqual([
      "sudo docker start basalith-pgbouncer",
      "sudo docker logs --tail 50 basalith-pgbouncer",
      "sudo basalith cert renew --force",
      "sudo ss -ltnup",
    ]);
    const cmd = within(v).getByText("sudo docker start basalith-pgbouncer");
    expect(within(cmd.closest("[data-cmd]")! as HTMLElement).getByRole("button", { name: "Copy sudo docker start basalith-pgbouncer" })).toBeInTheDocument();
    // The whole sentence stays readable around the commands.
    expect(v).toHaveTextContent("Find the program with sudo ss -ltnup. If you do not need it reachable from the Internet, close its port in your firewall: the Basalith firewall module is off.");
    // A tag (Tag): lowercase, in the text font.
    expect(within(v).getByText("to look at")).not.toHaveClass("font-mono", "uppercase");
    expect(await legacyClasses(v)).toEqual([]);
  });

  it.each([
    [1, 0, "1 check to fix"],
    [0, 2, "2 checks to look at"],
    [2, 1, "2 checks to fix"],
  ])("count sentence: %d blocking, %d non-blocking", async (blocking, soft, title) => {
    const check = (i: number, b: boolean) => ({ id: `c${i}`, title: `Check ${i}`, status: "failed" as const, detail: "Failed.", fix: "", blocking: b });
    snap.checks = [
      ...Array.from({ length: blocking }, (_, i) => check(i, true)),
      ...Array.from({ length: soft }, (_, i) => check(10 + i, false)),
    ];
    mockFetch();
    renderPage();
    const v = await screen.findByRole("region", { name: "Server checks" });
    expect(within(v).getByRole("heading", { name: title })).toBeInTheDocument();
  });

  it("a non-blocking failure: to look at", async () => {
    snap.checks = [{ id: "ports", title: "Other ports", status: "failed", detail: "ports open to everyone, unknown to Basalith: 8080", fix: "", blocking: false }];
    mockFetch();
    renderPage();
    const v = await screen.findByRole("region", { name: "Server checks" });
    expect(within(v).getByRole("heading", { name: "1 check to look at" })).toBeInTheDocument();
    expect(v.querySelector("[data-verdict-icon] svg")).toHaveClass("lucide-shield-alert");
  });

  it("inventory 200 s old: banner, command, checks grayed", async () => {
    snap.ageSeconds = 200;
    mockFetch();
    const { container } = renderPage();
    const note = await screen.findByText("Inventory stopped for 3 min");
    expect(note.closest('[role="note"]')).toHaveTextContent("sudo systemctl status basalith-inventory.timer");
    expect(container.querySelector("[data-stale]")).toContainElement(screen.getByRole("region", { name: "Server checks" }));
  });

  it("age moves without an inventory response: banner at 190 s, announced, age up to date", async () => {
    vi.useFakeTimers();
    const f = mockFetch();
    renderPage();
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    const v = screen.getByRole("region", { name: "Server checks" });
    expect(v).toHaveTextContent("Inventory 40 s ago");
    const live = screen.getByTestId("stale-live");
    expect(live.textContent).toBe("");
    const ok = f.getMockImplementation()!;
    f.mockImplementation(async (url: string) =>
      String(url) === "/api/v1/server/inventory"
        ? new Response(JSON.stringify({ error: { code: "internal", message: "Internal error, see the console log." } }), { status: 500, headers: { "Content-Type": "application/json" } })
        : ok(url));
    await act(async () => { await vi.advanceTimersByTimeAsync(150_000); });
    expect(screen.getByText("Inventory stopped for 3 min")).toBeInTheDocument();
    expect(live).toHaveTextContent("Inventory stopped");
    expect(screen.getByRole("region", { name: "Server checks" })).toHaveTextContent("Inventory 3 min ago");
  });

  it("404: no inventory yet, the rest of Health is shown", async () => {
    mockFetch().mockImplementation(async (url: string) => {
      const u = String(url);
      if (u === "/api/v1/server/inventory") return new Response(JSON.stringify({ error: { code: "not_found", message: "No inventory yet" } }), { status: 404, headers: { "Content-Type": "application/json" } });
      if (u.startsWith("/api/v1/status/period")) return json(period);
      return json(u === "/api/v1/server" ? { postgresVersion: "17.2" } : status);
    });
    renderPage();
    expect(await screen.findByText("No inventory yet. It arrives within a minute of the install or update.")).toBeInTheDocument();
    expect(await screen.findByRole("region", { name: "Verdict" })).toBeInTheDocument();
  });
});
