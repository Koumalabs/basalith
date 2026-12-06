import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router";
import Projects from "./Projects";
import { ServerStatusProvider, useServerStatus } from "../layout/serverStatus";

function Level() {
  return <p data-testid="lvl">{useServerStatus()?.verdict.level ?? "unknown"}</p>;
}

const openConnect = vi.fn();
vi.mock("../connect/ConnectContext", () => ({ useConnect: () => ({ openConnect }) }));
const openNewDatabase = vi.fn();
vi.mock("./NewDatabaseContext", () => ({ useNewDatabase: () => ({ openNewDatabase }) }));

function json(body: unknown) {
  return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
}

function json404() {
  return new Response(JSON.stringify({ error: { code: "not_found", message: "No inventory yet" } }), { status: 404, headers: { "Content-Type": "application/json" } });
}

const server = {
  publicHost: "h", poolerPort: 6543, postgresVersion: "18.6", connections: 40, maxConnections: 40,
  cpuPercent: 3, memPercent: 31, diskPercent: 4, vercelRegion: "cdg1", backupsEnabled: true, backupTime: "03:00",
};

const bucket = (i: number) => ({ start: `2026-11-12T10:0${i}:00Z`, cpuPercent: 3 + i, memPercent: 31, diskPercent: 4, connections: 40 - i, maxConnections: 40 });
const verdictBody = { verdict: { level: "warning", reasons: [], sampledAt: "2026-11-12T10:00:00Z" }, bucketSeconds: 60, series: [bucket(0), bucket(1)], logBytes: 0, bases: [] };

function mockFetch(projects: unknown[], activity: Record<string, (number | null)[]> = {}, opts: { statusMissing?: boolean; server?: object } = {}) {
  const f = vi.fn(async (url: string) => {
    const u = String(url);
    if (u.includes("/status/projects")) {
      return opts.statusMissing ? json404() : json({ bucketSeconds: 3600, projects: activity });
    }
    if (u.includes("/status?")) return opts.statusMissing ? json404() : json(verdictBody);
    return u.endsWith("/server") ? json(opts.server ?? server) : json({ projects });
  });
  vi.stubGlobal("fetch", f);
  return f;
}

function setVisibility(v: "visible" | "hidden") {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => v });
  document.dispatchEvent(new Event("visibilitychange"));
}

const renderPage = () => render(<MemoryRouter><Projects /></MemoryRouter>);
// List view (the table), chosen earlier.
const renderList = () => {
  localStorage.setItem("basalith.home.view", "list");
  return renderPage();
};

beforeEach(() => { setVisibility("visible"); openConnect.mockClear(); openNewDatabase.mockClear(); });
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
});

describe("Projects", () => {
  const healthy = (name: string, extra: object = {}) => ({ name, sizeBytes: 1024, connections: 2, tables: 5, status: "healthy", statusReason: "", statusCause: "", ...extra });

  it("header: count, total size, backup time; no Postgres version; New database button", async () => {
    mockFetch([healthy("monapp")]);
    renderPage();
    expect(await screen.findByText("1 database, 1.0 KB in total, backed up every night at 03:00")).toBeInTheDocument();
    expect(screen.queryByText(/Postgres/)).toBeNull();
    const buttons = screen.getAllByRole("button", { name: /New database/ });
    buttons[0].click();
    expect(openNewDatabase).toHaveBeenCalledTimes(1);
  });

  it("publishes the server status it read, for the shell dot", async () => {
    const f = mockFetch([healthy("monapp")]);
    render(<MemoryRouter><ServerStatusProvider enabled={false}><Projects /><Level /></ServerStatusProvider></MemoryRouter>);
    expect(await screen.findByText("warning")).toBeInTheDocument();
    expect(f.mock.calls.filter(([u]) => String(u).includes("/status?"))).toHaveLength(1);
  });

  const verdictBox = () => screen.findByRole("region", { name: "Server status" });

  it("status sentence: the server alone at fault, large, link to the server", async () => {
    mockFetch([healthy("monapp")]);
    renderPage();
    const box = await verdictBox();
    const say = await within(box).findByText("The server needs attention.");
    expect(say).toHaveClass("text-[20px]");
    expect(within(box).getByRole("link", { name: "See the server" })).toHaveAttribute("href", "/server");
  });

  it("status sentence: names the worst database, with a link to its health; no \"To look at\" block any more", async () => {
    mockFetch([
      healthy("boutique", { status: "warning", statusCause: "backup", statusReason: "No backup for more than 26 h." }),
      healthy("monapp", { status: "alert", statusCause: "connections", statusReason: "36 connections out of 40: the database is close to the limit." }),
    ]);
    renderPage();
    const box = await verdictBox();
    await waitFor(() => expect(box).toHaveTextContent("The server needs attention, and monapp is running out of connections: 36 connections out of 40: the database is close to the limit."));
    expect(within(box).getByText("monapp")).toHaveClass("font-mono");
    // The fact in plain text, the reason in gray (mockup).
    expect(within(box).getByText("36 connections out of 40: the database is close to the limit.")).toHaveClass("text-t2");
    expect(within(box).getByRole("link", { name: "See health for monapp" })).toHaveAttribute("href", "/projects/monapp/health");
    expect(screen.queryByRole("heading", { name: "To look at" })).not.toBeInTheDocument();
  });

  it("status sentence: all good", async () => {
    const f = vi.fn(async (url: string) => {
      const u = String(url);
      if (u.includes("/status/projects")) return json({ bucketSeconds: 3600, projects: {} });
      if (u.includes("/status?")) return json({ ...verdictBody, verdict: { level: "ok", reasons: [], sampledAt: "2026-11-12T10:00:00Z" } });
      return u.endsWith("/server") ? json(server) : json({ projects: [healthy("a"), healthy("b")] });
    });
    vi.stubGlobal("fetch", f);
    renderPage();
    const box = await verdictBox();
    expect(await within(box).findByText("All good: 2 databases, none needs attention.")).toBeInTheDocument();
    expect(within(box).queryByRole("link")).toBeNull();
  });

  it("four server measures, each with its curve, no extra read", async () => {
    const f = mockFetch([healthy("monapp")]);
    renderPage();
    const box = await verdictBox();
    const vitals = await within(box).findAllByTestId("vital");
    expect(vitals.map((v) => v.textContent)).toEqual(["CPU3%", "Memory31%", "Disk4%", "Connections40/ 40"]);
    for (const [v, name] of [[vitals[0], "CPU"], [vitals[3], "Connections"]] as const) {
      expect(await within(v).findByRole("img", { name: `${name} over the last hour` })).toBeInTheDocument();
    }
    const urls = f.mock.calls.map(([u]) => String(u).split("?")[0]);
    expect(new Set(urls)).toEqual(new Set(["/api/v1/server", "/api/v1/projects", "/api/v1/status/projects", "/api/v1/status"]));
  });

  it("no collector (404): usable list, sentence from the databases, measures without curves, no alert", async () => {
    mockFetch([healthy("monapp")], {}, { statusMissing: true });
    renderPage();
    expect(await screen.findByRole("link", { name: "monapp" })).toBeInTheDocument();
    await act(async () => { await new Promise((r) => setTimeout(r, 20)); });
    const box = await verdictBox();
    expect(within(box).getByText("1 database, none needs attention.")).toBeInTheDocument();
    expect(within(box).getAllByTestId("vital")).toHaveLength(4);
    expect(screen.queryByRole("img")).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("table: headers and one row per database, sorted by activity", async () => {
    mockFetch([healthy("a"), healthy("b"), healthy("c")], { b: [9, 9], c: [1] });
    renderList();
    const table = await screen.findByRole("table");
    expect(within(table).getAllByRole("columnheader").map((h) => h.textContent)).toEqual(
      ["Database", "Activity, 24 h", "Size", "Connections", "Tables", "Backup", "Actions"],
    );
    await waitFor(() => {
      const names = within(table).getAllByRole("row").slice(1).map((r) => within(r).getAllByRole("link")[0].textContent);
      expect(names).toEqual(["b", "c", "a"]);
    });
    expect(within(table).getByRole("link", { name: "b" })).toHaveAttribute("href", "/projects/b");
  });

  it("table: activity as a curve or \"idle\"", async () => {
    mockFetch([healthy("a"), healthy("b")], { a: [1, null, 12.34] });
    renderList();
    expect(await screen.findByRole("img", { name: "Activity over 24 h: maximum 12.3 queries/s" })).toBeInTheDocument();
    expect(within(screen.getByRole("table")).getAllByRole("img")).toHaveLength(1);
    expect(screen.getByText("idle")).toBeInTheDocument();
  });

  it("table: \"?\" for tablesUnknown, \"36 / 40\" for an alert only", async () => {
    mockFetch([healthy("a", { tablesUnknown: true }), healthy("b", { status: "alert", connections: 36, statusCause: "connections" })]);
    renderList();
    expect(await screen.findByTitle("Table count unreadable")).toHaveTextContent("?");
    expect(screen.getByText("36 / 40")).toBeInTheDocument();
  });

  it("table: the state is written, not only in color", async () => {
    mockFetch([healthy("a", { status: "warning", statusCause: "slow", statusReason: "Slow for 15 min: 310 ms instead of 40 ms." })]);
    renderList();
    const row = (await screen.findByRole("table")).querySelector("tbody tr")!;
    expect(within(row as HTMLElement).getByText("Warning")).toBeInTheDocument();
  });

  it("backup: 3 h ago normal, late or none as a warning", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-11T12:00:00Z"));
    mockFetch([
      healthy("frais", { lastBackupAt: "2026-11-11T09:00:00Z" }),
      healthy("vide", { lastBackupAt: null }),
      healthy("vieux", { lastBackupAt: "2026-11-09T12:00:00Z" }),
    ]);
    renderList();
    const fresh = await screen.findByText("3 h ago");
    expect(fresh).not.toHaveAttribute("data-tone", "warn");
    const none = screen.getAllByText("none");
    expect(none).toHaveLength(2);
    none.forEach((el) => expect(el).toHaveAttribute("data-tone", "warn"));
  });

  // Card view: the pill and the reason already say it, the Backup fact stays
  // plain. (The list shows only "Warning": its Backup column stays amber.)
  it("backup problem reported by the server: a card says it once, by the pill", async () => {
    mockFetch([healthy("vide", { status: "warning", statusCause: "backup", statusReason: "No backup for more than 26 h.", lastBackupAt: null })]);
    renderPage();
    const none = await screen.findByText("none");
    expect(none).not.toHaveAttribute("data-tone", "warn");
  });

  it("backups turned off", async () => {
    mockFetch([healthy("frais", { lastBackupAt: "2026-11-11T09:00:00Z" }), healthy("vide", { lastBackupAt: null })], {}, { server: { ...server, backupsEnabled: false } });
    renderList();
    const off = await screen.findAllByText("turned off");
    expect(off).toHaveLength(2);
    off.forEach((el) => expect(el).not.toHaveAttribute("data-tone", "warn"));
    expect(screen.queryByText("none")).not.toBeInTheDocument();
  });

  it("search: live filter, message without result", async () => {
    mockFetch([healthy("monapp"), healthy("boutique")]);
    renderPage();
    const input = await screen.findByRole("searchbox", { name: "Search databases" });
    await userEvent.type(input, "boU");
    expect(screen.getByRole("link", { name: "boutique" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "monapp" })).not.toBeInTheDocument();
    await userEvent.clear(input);
    await userEvent.type(input, "zzz");
    expect(screen.getByRole("status")).toHaveTextContent(/^No database matches "zzz"$/);
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.queryByRole("article", { name: /monapp|boutique/ })).not.toBeInTheDocument();
  });

  it("Connect button of a row: opens the panel of this database", async () => {
    mockFetch([healthy("monapp"), healthy("boutique")]);
    renderList();
    const row = (await screen.findByRole("link", { name: "boutique" })).closest("tr")!;
    const button = within(row).getByRole("button", { name: "Connect to boutique" });
    expect(button).toHaveTextContent(/^Connect$/);
    await userEvent.click(button);
    expect(openConnect).toHaveBeenCalledWith(undefined, "boutique");
  });

  const cardsOf = () => screen.getAllByRole("article").filter((a) => a.hasAttribute("data-base"));

  it("Databases section: subtitle, search field, Cards / List toggle (Cards by default)", async () => {
    mockFetch([healthy("a")]);
    renderPage();
    const h = await screen.findByRole("heading", { name: "Databases" });
    expect(h.closest("section")).toHaveTextContent("worst first");
    const view = screen.getByRole("group", { name: "View" });
    expect(within(view).getByRole("button", { name: "Cards" })).toHaveAttribute("aria-pressed", "true");
    expect(within(view).getByRole("button", { name: "List" })).toHaveAttribute("aria-pressed", "false");
    expect(screen.queryByRole("table")).toBeNull();
  });

  it("cards sorted, worst first, then by activity", async () => {
    mockFetch([healthy("a"), healthy("z"), healthy("b", { status: "warning", statusCause: "slow" }), healthy("c", { status: "alert", statusCause: "errors" })], { z: [9, 9] });
    renderPage();
    await screen.findByRole("article", { name: "a" });
    await waitFor(() => expect(cardsOf().map((c) => c.getAttribute("data-base"))).toEqual(["c", "b", "z", "a"]));
  });

  it("content of a card: name as a link, state, reason, 24 h curve, size, connections, backup", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-11T12:00:00Z"));
    mockFetch([
      healthy("boutique", { status: "warning", statusCause: "slow", statusReason: "Slow for 2 h: 310 ms instead of 4 ms.", sizeBytes: 237 * 1024 * 1024, connections: 8, lastBackupAt: "2026-11-11T03:00:00Z" }),
      healthy("blog", { lastBackupAt: "2026-11-09T03:00:00Z" }),
    ], { boutique: [1, 3, 2] });
    renderPage();
    const card = await screen.findByRole("article", { name: "boutique" });
    expect(card.tagName).toBe("ARTICLE");
    expect(within(card).getByRole("link", { name: "boutique" })).toHaveAttribute("href", "/projects/boutique");
    expect(within(card).getByRole("link", { name: "boutique" })).toHaveClass("font-mono");
    expect(within(card).getByText("Slowness")).toBeInTheDocument();
    expect(card).toHaveTextContent("Slow for 2 h: 310 ms instead of 4 ms.");
    expect(await within(card).findByRole("img", { name: "Activity over 24 h: maximum 3 queries/s" })).toBeInTheDocument();
    expect(card).toHaveTextContent("Queries per second, 24 h");
    // The caption has its own line, above the curve (not over it).
    expect(within(card).getByText("Queries per second, 24 h")).not.toHaveClass("absolute");
    const facts = within(card).getAllByTestId("fact").map((f) => f.textContent);
    expect(facts).toEqual(["Size237 MB", "Connections8 / 40", "Backup9 h ago"]);
    const blog = screen.getByRole("article", { name: "blog" });
    expect(within(blog).getByText("Nothing to report.")).toBeInTheDocument();
    expect(within(blog).getByText("Healthy")).toBeInTheDocument();
    expect(within(blog).getByText("idle")).toBeInTheDocument();
    expect(within(blog).getByText("2 d ago")).toHaveAttribute("data-tone", "warn");
  });

  it("footer of a card: Tables, SQL, Connect that opens the panel of the database", async () => {
    mockFetch([healthy("a_b1")]);
    renderPage();
    const card = await screen.findByRole("article", { name: "a_b1" });
    expect(within(card).getByRole("link", { name: "Tables of a_b1" })).toHaveAttribute("href", "/projects/a_b1/tables");
    expect(within(card).getByRole("link", { name: "SQL editor of a_b1" })).toHaveAttribute("href", "/projects/a_b1/sql");
    await userEvent.click(within(card).getByRole("button", { name: "Connect to a_b1" }));
    expect(openConnect).toHaveBeenCalledWith(undefined, "a_b1");
    expect(within(card).getAllByRole("link")).toHaveLength(4);
  });

  it("last card: New database", async () => {
    mockFetch([healthy("a")]);
    renderPage();
    await screen.findByRole("article", { name: "a" });
    const all = screen.getAllByRole("article");
    const last = all[all.length - 1];
    openNewDatabase.mockClear();
    within(last).getByRole("button", { name: /New database/ }).click();
    expect(openNewDatabase).toHaveBeenCalledTimes(1);
    expect(last).toHaveTextContent("A database, its role, migrations access and backups, in a minute.");
  });

  it("grid: one column, two above 1100 px", async () => {
    mockFetch([healthy("a")]);
    renderPage();
    const card = await screen.findByRole("article", { name: "a" });
    expect(card.parentElement).toHaveClass("grid-cols-1", "min-[1100px]:grid-cols-2");
  });

  it("List: the table, choice remembered on reload", async () => {
    mockFetch([healthy("a")]);
    const view = renderPage();
    await screen.findByRole("article", { name: "a" });
    await userEvent.click(screen.getByRole("button", { name: "List" }));
    expect(screen.getByRole("table")).toBeInTheDocument();
    expect(screen.queryByRole("article", { name: "a" })).toBeNull();
    expect(localStorage.getItem("basalith.home.view")).toBe("list");
    view.unmount();
    renderPage();
    expect(await screen.findByRole("table")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "List" })).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(screen.getByRole("button", { name: "Cards" }));
    expect(localStorage.getItem("basalith.home.view")).toBe("cards");
  });

  it("storage unavailable: Cards, and the toggle works without error", async () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("refused"); });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("refused"); });
    mockFetch([healthy("a")]);
    renderPage();
    await screen.findByRole("article", { name: "a" });
    await userEvent.click(screen.getByRole("button", { name: "List" }));
    expect(screen.getByRole("table")).toBeInTheDocument();
  });

  it("warning after deletion shown", async () => {
    mockFetch([]);
    render(
      <MemoryRouter initialEntries={[{ pathname: "/", state: { deleted: "pilote", warning: "The database is deleted, but its backups could not be erased: see the console log." } }]}>
        <Projects />
      </MemoryRouter>,
    );
    expect(await screen.findByRole("alert")).toHaveTextContent("The database is deleted, but its backups could not be erased: see the console log.");
  });

  it("no project", async () => {
    mockFetch([]);
    renderPage();
    expect(await screen.findByText("No databases yet.")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: /New database/ })).toHaveLength(2);
  });

  it("no call when the tab is hidden", async () => {
    vi.useFakeTimers();
    const f = mockFetch([]);
    renderPage();
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(f).toHaveBeenCalledTimes(4);
    setVisibility("hidden");
    f.mockClear();
    await act(async () => { await vi.advanceTimersByTimeAsync(45_000); });
    expect(f).toHaveBeenCalledTimes(0);
    setVisibility("visible");
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(f).toHaveBeenCalledTimes(4);
    await act(async () => { await vi.advanceTimersByTimeAsync(15_000); });
    expect(f).toHaveBeenCalledTimes(6);
  });

  it("message after deletion, erased from the history", async () => {
    mockFetch([]);
    function State() {
      return <p data-testid="state">{JSON.stringify(useLocation().state)}</p>;
    }
    render(
      <MemoryRouter initialEntries={[{ pathname: "/", state: { deleted: "pilote" } }]}>
        <Projects />
        <State />
      </MemoryRouter>,
    );
    expect(await screen.findByRole("status")).toHaveTextContent("pilote deleted.");
    await waitFor(() => expect(screen.getByTestId("state")).toHaveTextContent("null"));
    expect(screen.getByRole("status")).toHaveTextContent("pilote deleted.");
  });

  it("one status request of each kind per pass, shared by N cards, every 60 s", async () => {
    vi.useFakeTimers();
    const many = ["a", "b", "c"].map((name) => healthy(name));
    const f = mockFetch(many, { a: [1, 2] });
    renderPage();
    const count = (frag: string) => f.mock.calls.filter(([u]) => String(u).includes(frag)).length;
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(count("/status/projects?range=24h")).toBe(1);
    expect(count("/status?range=1h")).toBe(1);
    await act(async () => { await vi.advanceTimersByTimeAsync(45_000); });
    expect(count("/status/projects?range=24h")).toBe(1);
    expect(count("/status?range=1h")).toBe(1);
    await act(async () => { await vi.advanceTimersByTimeAsync(15_000); });
    expect(count("/status/projects?range=24h")).toBe(2);
    expect(count("/status?range=1h")).toBe(2);
  });

  it("a single call to /server and /projects per poll", async () => {
    vi.useFakeTimers();
    const f = mockFetch([healthy("a"), healthy("b")]);
    renderPage();
    const count = (re: RegExp) => f.mock.calls.filter(([u]) => re.test(String(u))).length;
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(count(/\/api\/v1\/server$/)).toBe(1);
    expect(count(/\/api\/v1\/projects$/)).toBe(1);
    await act(async () => { await vi.advanceTimersByTimeAsync(15_000); });
    expect(count(/\/api\/v1\/server$/)).toBe(2);
    expect(count(/\/api\/v1\/projects$/)).toBe(2);
  });

  it("an error after a success clears the verdict and the charts", async () => {
    vi.useFakeTimers();
    let down = false;
    const f = vi.fn(async (url: string) => {
      const u = String(url);
      if (u.includes("/status")) return down ? json404() : u.includes("/status/projects") ? json({ bucketSeconds: 3600, projects: { pilote: [1, 2] } }) : json(verdictBody);
      return u.endsWith("/server") ? json(server) : json({ projects: [{ name: "pilote", sizeBytes: 1, connections: 1, tables: 1, status: "healthy" }] });
    });
    vi.stubGlobal("fetch", f);
    renderPage();
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(screen.getAllByRole("img").length).toBeGreaterThan(1);
    expect(screen.getByText("The server needs attention.")).toBeInTheDocument();
    down = true;
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(screen.queryByRole("img")).not.toBeInTheDocument();
    expect(screen.getByText("1 database, none needs attention.")).toBeInTheDocument();
  });

  it("self-signed server: the no-domain warning with its link", async () => {
    mockFetch([healthy("monapp")], {}, { server: { ...server, certificate: { mode: "selfsigned", notAfter: null, fingerprint: "AB:CD" } } });
    renderPage();
    expect(await screen.findByText(/Connections are encrypted, but your applications cannot verify this server\./)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Add a domain" })).toHaveAttribute("href", "/server/domain");
  });

  it.each(["letsencrypt", "provided"])("%s certificate: no warning", async (mode) => {
    mockFetch([healthy("monapp")], {}, { server: { ...server, certificate: { mode, notAfter: null } } });
    renderPage();
    await screen.findByText("1 database, 1.0 KB in total, backed up every night at 03:00");
    expect(screen.queryByText(/cannot verify this server/)).toBeNull();
    expect(screen.queryByRole("link", { name: "Add a domain" })).toBeNull();
  });
  it("cache: an icon with its label in cards and list, \"unknown\" when Valkey did not answer, nothing without one", async () => {
    const projects = [healthy("withcache", { cache: true }), healthy("nocache", { cache: false }), healthy("unknown", { cache: false, cacheUnknown: true })];
    mockFetch(projects);
    const { unmount } = renderPage();
    const card = (n: string) => document.querySelector(`[data-base="${n}"]`) as HTMLElement;
    await waitFor(() => expect(card("withcache")).not.toBeNull());
    expect(within(card("withcache")).getByRole("img", { name: "Valkey cache" })).toBeInTheDocument();
    expect(within(card("nocache")).queryByRole("img", { name: /cache/i })).toBeNull();
    expect(within(card("unknown")).getByRole("img", { name: "Cache unknown: Valkey did not answer" })).toBeInTheDocument();
    unmount();

    mockFetch(projects);
    renderList();
    const row = async (n: string) => (await screen.findByRole("link", { name: n })).closest("tr") as HTMLElement;
    expect(within(await row("withcache")).getByRole("img", { name: "Valkey cache" })).toBeInTheDocument();
    expect(within(await row("nocache")).queryByRole("img", { name: /cache/i })).toBeNull();
    expect(within(await row("unknown")).getByRole("img", { name: "Cache unknown: Valkey did not answer" })).toBeInTheDocument();
  });
});
