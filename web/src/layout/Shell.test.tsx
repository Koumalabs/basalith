import { afterEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { SessionProvider } from "../session";
import { strokeOffenders } from "../ui/guards";
import Shell, { initials } from "./Shell";
import { useServerInfoValue } from "./serverInfo";
import { publishCacheCount, resetCacheCount } from "./cacheCount";

function json(body: unknown) {
  return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
}

// Answer of GET /api/v1/cache (the shell reads it once for the sidebar count).
let cacheBody: object = {};

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
  cacheBody = {};
  resetCacheCount();
});

function Pg() {
  return <span data-testid="pg">{useServerInfoValue()?.postgresVersion ?? ""}</span>;
}

function Where() {
  return <p data-testid="where">{useLocation().pathname}</p>;
}

const noPw = {
  databaseUrl: "postgresql://pilote:PASSWORD@h:6432/pilote?sslmode=require",
  directUrl: "postgresql://pilote:PASSWORD@h:6432/pilote_migrate?sslmode=require",
  passwordShown: false,
};

type Listed = { name: string; status?: string; statusReason?: string };
const projects: Listed[] = [{ name: "pilote" }, { name: "a_b1" }];

// `list` null: the database read fails; "waiting": it never answers.
// `status`: response of /api/v1/status (null: 404, no collector).
function renderAt(path: string, server: object = {}, updates: object = {}, list: Listed[] | null | "attente" = projects, status: object | null = null) {
  const f = vi.fn(async (url: string) => {
    const u = String(url);
    if (u.includes("/api/v1/status?")) {
      return status ? json(status) : new Response(JSON.stringify({ error: { code: "bad_request", message: "x" } }), { status: 404 });
    }
    if (u.endsWith("/server/updates")) return json(updates);
    if (u.endsWith("/session")) return json({ email: "a@b.fr", csrfToken: "t" });
    if (u.endsWith("/projects")) {
      if (list === "attente") return new Promise<Response>(() => {});
      return list ? json({ projects: list }) : new Response("{}", { status: 500 });
    }
    if (u.endsWith("/connection")) return json(noPw);
    if (u.endsWith("/api/v1/cache")) return json(cacheBody);
    return u.endsWith("/server") ? json(server) : json({});
  });
  vi.stubGlobal("fetch", f);
  const view = render(
    <MemoryRouter initialEntries={[path]}>
      <SessionProvider>
        <Routes>
          <Route element={<Shell />}>
            <Route path="/" element={<p>home</p>} />
            <Route path="/projects/:name/tables" element={<><p>liste</p><Where /></>} />
            <Route path="/projects/:name/tables/:schema/:table" element={<p>table</p>} />
            <Route path="/server" element={<p>server</p>} />
            <Route path="/cache" element={<p>cache page</p>} />
            <Route path="/server/configuration" element={<p>configuration</p>} />
            <Route path="/server/modules" element={<p>modules</p>} />
            <Route path="/server/updates" element={<p>updates</p>} />
            <Route path="/projects/:name/sql" element={<><p>sql</p><Pg /></>} />
            <Route path="/projects/:name/structure/schema" element={<p>plan</p>} />
            <Route path="/projects/:name/structure/indexes" element={<p>index</p>} />
            <Route path="/projects/:name" element={<><p>accueil</p><Where /></>} />
            <Route path="/projects/:name/health" element={<p>sante</p>} />
          </Route>
        </Routes>
      </SessionProvider>
    </MemoryRouter>,
  );
  return { ...view, fetch: f };
}

const projectCalls = (f: ReturnType<typeof vi.fn>) => f.mock.calls.filter(([u]) => String(u).endsWith("/projects")).length;

describe("Shell", () => {
  it("header of a table: logo / server / database / Tables, and the Connect button; the switcher is in the header", async () => {
    const { container } = renderAt("/projects/pilote/tables/public/Order%20Items");
    const header = await screen.findByRole("banner");
    expect(within(header).getByRole("button", { name: "pilote" })).toBeInTheDocument();
    expect(screen.getByRole("complementary")).not.toContainElement(screen.getByRole("button", { name: "pilote" }));
    expect(within(header).getByText("Tables")).toBeInTheDocument();
    expect(within(header).getByRole("button", { name: "Connect" })).not.toHaveAttribute("href");
    expect(container.querySelector("#connect-slot")).toBeNull();
    expect(screen.queryByRole("navigation", { name: /breadcrumb/i })).not.toBeInTheDocument();
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    expect(within(nav).getByRole("link", { name: "SQL editor" })).toHaveAttribute("href", "/projects/pilote/sql");
  });

  // Under 720 px, the labels of Connect and Search are hidden (icons
  // only): the accessible name comes from aria-label, not from the visible text. The
  // name of the database switcher is hidden to the eye, never to screen readers.
  it("narrow header: Connect and Search as icons, switcher name read", async () => {
    renderAt("/projects/pilote/tables");
    const header = await screen.findByRole("banner");
    const connect = within(header).getByRole("button", { name: "Connect" });
    expect(connect).toHaveAttribute("aria-label", "Connect");
    const ctext = within(connect).getByText("Connect");
    expect(ctext.tagName).toBe("SPAN");
    expect(ctext).toHaveClass("max-[720px]:sr-only");
    const search = within(header).getByRole("button", { name: "Search or act" });
    expect(search).toHaveAttribute("aria-label", "Search or act");
    const stext = within(search).getByText("Search or act");
    expect(stext.tagName).toBe("SPAN");
    expect(stext).toHaveClass("max-[720px]:sr-only");
    const base = within(within(header).getByRole("button", { name: "pilote" })).getByText("pilote");
    expect(base).toHaveClass("max-[720px]:sr-only", "truncate");
    expect(base.className).not.toMatch(/(^|\s|:)hidden(\s|$)/);
  });

  // Board "Shell": logo / server / database. The server is a link, the
  // database is the switcher.
  it("breadcrumb: a link to /server, then the database switcher", async () => {
    renderAt("/projects/boutique", {}, {}, [{ name: "boutique" }]);
    const header = await screen.findByRole("banner");
    const server = within(header).getAllByRole("link").find((l) => l.getAttribute("href") === "/server")!;
    expect(server).toBeDefined();
    const base = within(header).getByRole("button", { name: "boutique" });
    expect(server.compareDocumentPosition(base) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(base).toHaveAttribute("aria-expanded", "false");
  });

  it("breadcrumb outside a database: the server link, no switcher", async () => {
    renderAt("/");
    const header = await screen.findByRole("banner");
    // A single piece: the server link, no switcher or title after it.
    const crumbs = header.querySelectorAll("[data-crumb]");
    expect(crumbs).toHaveLength(1);
    expect(crumbs[0]).toHaveAttribute("href", "/server");
    expect(header.querySelector("[data-page-title]")).toBeNull();
  });

  it("click on Connect: the panel opens, the address does not change", async () => {
    renderAt("/projects/pilote/tables");
    const header = await screen.findByRole("banner");
    await userEvent.click(within(header).getByRole("button", { name: "Connect" }));
    expect(screen.getByRole("dialog", { name: "Connect pilote to your project" })).toBeInTheDocument();
    expect(await screen.findByRole("group", { name: "DATABASE_URL" })).toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/projects\/pilote\/tables$/);
  });

  it("home of a database: no title, the switcher in the header", async () => {
    renderAt("/projects/pilote");
    const header = await screen.findByRole("banner");
    expect(within(header).getByRole("button", { name: "pilote" })).toBeInTheDocument();
    expect(within(header).getByRole("button", { name: "Connect" })).toBeInTheDocument();
    expect(within(header).queryByText("Overview")).not.toBeInTheDocument();
  });

  it("explorer: content without margin (board 'Shell'), the other pages keep theirs", async () => {
    const { unmount } = renderAt("/projects/pilote/tables/public/clients");
    await screen.findByText("table");
    expect(screen.getByRole("main")).not.toHaveClass("px-10");
    expect(screen.getByText("table").parentElement).toHaveClass("min-h-0", "flex-1");
    unmount();
    renderAt("/projects/pilote/health");
    await screen.findByText("sante");
    expect(screen.getByRole("main")).toHaveClass("px-10", "py-7");
  });

  it("SQL editor: full surface, and the server record passed on without a second read", async () => {
    const { fetch } = renderAt("/projects/pilote/sql", { postgresVersion: "18.1" });
    await screen.findByText("sql");
    expect(screen.getByRole("main")).not.toHaveClass("px-10");
    expect(screen.getByText("sql").parentElement).toHaveClass("min-h-0", "flex-1");
    // The element exists before the server record arrives: wait for the text, not the element.
    await waitFor(() => expect(screen.getByTestId("pg")).toHaveTextContent("18.1"));
    expect(fetch.mock.calls.filter(([u]) => String(u).endsWith("/api/v1/server"))).toHaveLength(1);
  });

  it("Schema: the map fills the whole surface; Indexes keeps its margin; title at the end of the breadcrumb", async () => {
    const { unmount } = renderAt("/projects/pilote/structure/schema");
    await screen.findByText("plan");
    expect(screen.getByRole("main")).not.toHaveClass("px-10");
    expect(screen.getByText("plan").parentElement).toHaveClass("min-h-0", "flex-1");
    expect(within(screen.getByRole("banner")).getByText("Schema")).toBeInTheDocument();
    unmount();
    renderAt("/projects/pilote/structure/indexes");
    await screen.findByText("index");
    expect(screen.getByRole("main")).toHaveClass("px-10", "py-7");
  });

  it("the SQL editor title and the encoded Connect link", async () => {
    renderAt("/projects/a_b1/sql");
    const header = await screen.findByRole("banner");
    expect(within(header).getByText("SQL editor")).toBeInTheDocument();
    expect(within(header).getByRole("button", { name: "Connect" })).toBeInTheDocument();
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    expect(within(nav).getByRole("link", { name: "Health" })).toHaveAttribute("href", "/projects/a_b1/health");
    expect(within(nav).queryByRole("link", { name: "Errors" })).toBeNull();
  });

  it("the header of the Health page", async () => {
    renderAt("/projects/pilote/health");
    const header = await screen.findByRole("banner");
    expect(within(header).getByText("Health")).toBeInTheDocument();
  });

  it.each(["sql", "connect"])("a table named %s is not confused with the page", async (t) => {
    renderAt(`/projects/pilote/tables/public/${t}`);
    const header = await screen.findByRole("banner");
    expect(within(header).getByText("Tables")).toBeInTheDocument();
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    expect(within(nav).getByRole("link", { name: "SQL editor" })).not.toHaveAttribute("aria-current");
    expect(within(nav).getByRole("button", { name: "Connect" })).not.toHaveAttribute("aria-current");
    expect(within(nav).getByRole("link", { name: "Tables" })).toHaveAttribute("aria-current", "page");
  });

  it.each([
    ["/server", "Server health"],
    ["/server/modules", "Modules"],
    ["/server/configuration", "Server configuration"],
  ])("outside a database (%s): page title, no switcher or Connect", async (path, title) => {
    renderAt(path);
    const header = await screen.findByRole("banner");
    expect(header.querySelector("[data-page-title]")).toHaveTextContent(new RegExp(`^${title}$`));
    expect(within(header).queryByRole("button", { name: "Connect" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "pilote" })).not.toBeInTheDocument();
  });

  it("in a database: the database list is read once for the switcher dot", async () => {
    const { fetch } = renderAt("/projects/pilote/tables");
    await screen.findByText("liste");
    await waitFor(() => expect(projectCalls(fetch)).toBe(1));
    await userEvent.click(screen.getByRole("button", { name: "pilote" }));
    expect(await screen.findByRole("link", { name: "a_b1" })).toHaveAttribute("href", "/projects/a_b1");
    expect(projectCalls(fetch)).toBe(1);
  });

  it.each(["/", "/server"])("disabled backups: a notice in the bell, no banner (%s)", async (path) => {
    renderAt(path, { backupsEnabled: false });
    const bell = await screen.findByRole("button", { name: "Notifications, 1 to review" });
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    await userEvent.click(bell);
    const panel = screen.getByRole("dialog", { name: "Notifications" });
    expect(panel).toHaveTextContent("Backups are off");
    expect(panel).toHaveTextContent("sudo basalith module enable backups");
  });

  it("security update due: the line under the header, read once for the whole navigation", async () => {
    const updates = {
      state: {
        checkedAt: new Date().toISOString(),
        basalith: { status: "warning", installed: "v1.4.1", latest: "v1.4.3", securitySince: "v1.4.2", postgres: "18.7", pgbouncer: "", summary: "", security: true },
        postgres: { status: "ok", embedded: "18.6", upstream: "18.6" },
        reboot: { required: false },
        ubuntu: { status: "ok", unattended: true, securityPending: 0 },
      },
      attempts: [], auto: false, network: true, hour: "04:00",
    };
    const { fetch } = renderAt("/projects/pilote/tables", { backupsEnabled: true }, updates);
    const line = await screen.findByRole("status");
    expect(line).toHaveTextContent("Security update: Basalith v1.4.3 (Postgres 18.7)");
    expect(screen.getByRole("main")).not.toContainElement(line);
    expect(within(screen.getByRole("banner")).getByRole("button", { name: "Notifications, 1 to review" })).toBeInTheDocument();
    // Outside a database, "Updates" carries the same number.
    await userEvent.click(within(screen.getByRole("navigation", { name: "Navigation" })).getByRole("link", { name: "All projects" }));
    expect(await screen.findByRole("link", { name: "Updates, 1 to review" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("link", { name: "Updates, 1 to review" }));
    // The page changes, the line stays, with no new read.
    await screen.findByText("updates");
    expect(screen.getByRole("status")).toBeInTheDocument();
    expect(fetch.mock.calls.filter(([u]) => String(u).endsWith("/server/updates"))).toHaveLength(1);
  });

  it("nothing to report: bell without a count, no line", async () => {
    renderAt("/", { backupsEnabled: true });
    await screen.findByText("home");
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Notifications" })).toBeInTheDocument();
  });

  it("sidebar Cache: the number of accesses after one read by the shell, kept across pages", async () => {
    cacheBody = { enabled: true, host: "h", port: 6380, tls: "domain", valkey: {}, accesses: [{ name: "a" }, { name: "b" }, { name: "c" }, { name: "d" }] };
    const { fetch: f } = renderAt("/");
    const nav = await screen.findByRole("navigation", { name: "Navigation" });
    const link = await within(nav).findByRole("link", { name: "Cache (Valkey), 4 accesses" });
    expect(link).toHaveAttribute("href", "/cache");
    expect(link).toHaveTextContent(/^Cache4$/);
    await userEvent.setup().click(within(nav).getByRole("link", { name: "Modules" }));
    await screen.findByText("modules");
    expect(within(nav).getByRole("link", { name: "Cache (Valkey), 4 accesses" })).toBeInTheDocument();
    expect(f.mock.calls.filter(([u]) => String(u) === "/api/v1/cache")).toHaveLength(1);
  });

  it("opened on /cache: the shell does not read the cache, the page does", async () => {
    cacheBody = { enabled: true, accesses: [] };
    const { fetch: f } = renderAt("/cache");
    await screen.findByText("cache page");
    await act(async () => { await new Promise((r) => setTimeout(r, 10)); });
    expect(f.mock.calls.filter(([u]) => String(u) === "/api/v1/cache")).toHaveLength(0);
  });

  it("opened on /cache, left before the page read anything: the shell reads the count once, the badge appears", async () => {
    cacheBody = { enabled: true, accesses: [{ name: "a" }, { name: "b" }] };
    const { fetch: f } = renderAt("/cache");
    await screen.findByText("cache page");
    // The page (a stub here) published nothing: on leaving /cache, one read.
    expect(f.mock.calls.filter(([u]) => String(u) === "/api/v1/cache")).toHaveLength(0);
    const nav = await screen.findByRole("navigation", { name: "Navigation" });
    await userEvent.setup().click(within(nav).getByRole("link", { name: "Modules" }));
    await screen.findByText("modules");
    expect(await within(nav).findByRole("link", { name: "Cache (Valkey), 2 accesses" })).toBeInTheDocument();
    await userEvent.setup().click(within(nav).getByRole("link", { name: /^Cache/ }));
    await screen.findByText("cache page");
    await userEvent.setup().click(within(nav).getByRole("link", { name: "Server health" }));
    await screen.findByText("server");
    expect(f.mock.calls.filter(([u]) => String(u) === "/api/v1/cache")).toHaveLength(1);
  });

  it("opened on /cache, the page published: no read by the shell on leaving", async () => {
    cacheBody = { enabled: true, accesses: [] };
    const { fetch: f } = renderAt("/cache");
    await screen.findByText("cache page");
    act(() => publishCacheCount(3));
    const nav = await screen.findByRole("navigation", { name: "Navigation" });
    await userEvent.setup().click(within(nav).getByRole("link", { name: "Modules" }));
    await screen.findByText("modules");
    await act(async () => { await new Promise((r) => setTimeout(r, 10)); });
    expect(f.mock.calls.filter(([u]) => String(u) === "/api/v1/cache")).toHaveLength(0);
    expect(within(nav).getByRole("link", { name: "Cache (Valkey), 3 accesses" })).toBeInTheDocument();
  });

  it("sidebar Cache: no number when the module is off", async () => {
    cacheBody = { enabled: false };
    const { fetch: f } = renderAt("/");
    const nav = await screen.findByRole("navigation", { name: "Navigation" });
    await waitFor(() => expect(f.mock.calls.some(([u]) => String(u) === "/api/v1/cache")).toBe(true));
    await act(async () => {});
    expect(within(nav).getByRole("link", { name: "Cache" })).toHaveTextContent(/^Cache$/);
  });

  it("no more 'Server status' entry in the sidebar", async () => {
    renderAt("/server");
    const nav = await screen.findByRole("navigation", { name: "Navigation" });
    expect(within(nav).queryByRole("link", { name: "Server status" })).toBeNull();
    expect(within(nav).getByRole("link", { name: "Server health" })).toHaveAttribute("aria-current", "page");
  });
});

const statusOf = (level: string) => ({ verdict: { level, reasons: [], sampledAt: "2026-11-17T10:00:00Z" }, bucketSeconds: 60, series: [], logBytes: 0, ingest: { lostBytes: 0, skippedLines: 0, lagSeconds: 0, statementsEvicted: 0 }, bases: [] });
const statusCalls = (f: ReturnType<typeof vi.fn>) => f.mock.calls.filter(([u]) => String(u).includes("/api/v1/status?")).length;

describe("top bar: server status and account", () => {
  it("initials: before the @, two letters at most", () => {
    expect(initials("a.b@x.fr")).toBe("AB");
    expect(initials("jane@x.fr")).toBe("J");
    expect(initials("jean-paul.marc.x@y")).toBe("JP");
    expect(initials("")).toBe("");
  });

  it("the account button: a circle with initials, named by the address, same menu", async () => {
    renderAt("/server/modules");
    const header = await screen.findByRole("banner");
    const account = await within(header).findByRole("button", { name: "Account, a@b.fr" });
    expect(account).toHaveTextContent(/^A$/);
    expect(account).toHaveClass("rounded-full");
    await userEvent.click(account);
    expect(screen.getByRole("menuitem", { name: "Sign out" })).toBeInTheDocument();
  });

  it.each([["ok", "All good", "ok"], ["warning", "Needs attention", "warn"], ["alert", "Alert", "err"]])(
    "server dot at level %s", async (level, text, tone) => {
      renderAt("/server/modules", {}, {}, projects, statusOf(level));
      const dot = await screen.findByRole("img", { name: `Server status: ${text}` });
      expect(dot).toHaveAttribute("data-tone", tone);
      expect(dot).toHaveClass("max-[720px]:sr-only");
      const crumb = screen.getByRole("banner").querySelector("[data-crumb]")!;
      expect(crumb).toContainElement(dot);
      // The dot takes the place of the server icon (which only comes back on a narrow screen).
      expect(crumb.querySelector("svg")).toHaveClass("min-[721px]:hidden");
    },
  );

  it("no dot while the state is unknown (404, no collector)", async () => {
    const { fetch } = renderAt("/server/modules");
    await waitFor(() => expect(statusCalls(fetch)).toBe(1));
    await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
    expect(screen.queryByRole("img", { name: /Server status/ })).toBeNull();
  });

  it.each(["/", "/server"])("on %s, the page reads the status itself: the shell does not", async (path) => {
    const { fetch } = renderAt(path, {}, {}, projects, statusOf("ok"));
    await screen.findByRole("banner");
    await act(async () => { await new Promise((r) => setTimeout(r, 20)); });
    expect(statusCalls(fetch)).toBe(0);
  });

  it("elsewhere, the shell reads the status once (then every 60 s)", async () => {
    const { fetch } = renderAt("/projects/pilote/tables", {}, {}, projects, statusOf("ok"));
    await screen.findByRole("img", { name: "Server status: All good" });
    expect(statusCalls(fetch)).toBe(1);
  });
});

describe("database switcher (header)", () => {
  it("the current database, with the dot of the state read", async () => {
    renderAt("/projects/monapp/tables", {}, {}, [
      { name: "monapp", status: "warning", statusReason: "No backup for more than 26 h." },
      { name: "a_b1", status: "healthy", statusReason: "" },
    ]);
    const header = await screen.findByRole("banner");
    const button = await within(header).findByRole("button", { name: "monapp, Warning" });
    expect(button).toHaveAttribute("aria-expanded", "false");
    await waitFor(() => expect(button).toHaveAttribute("data-status", "warning"));
    // The rendered dot takes the tint of the state.
    expect(button.querySelector("[data-tone]")).toHaveAttribute("data-tone", "warn");
    expect(button).toHaveAttribute("title", "monapp: No backup for more than 26 h.");
  });

  it("same menu and same keyboard as before", async () => {
    renderAt("/projects/monapp/tables", {}, {}, [
      { name: "monapp", status: "healthy", statusReason: "" },
      { name: "a_b1", status: "healthy", statusReason: "" },
    ]);
    const button = await screen.findByRole("button", { name: "monapp, Healthy" });
    expect(button.querySelector("[data-tone]")).toHaveAttribute("data-tone", "ok");
    await userEvent.click(button);
    expect(button).toHaveAttribute("aria-expanded", "true");
    expect(await screen.findByRole("link", { name: "a_b1" })).toHaveAttribute("href", "/projects/a_b1");
    const menu = document.getElementById(button.getAttribute("aria-controls")!)!;
    expect(within(menu).getByRole("link", { name: "monapp" })).toHaveAttribute("aria-current", "true");
    expect(within(menu).getByRole("link", { name: "All projects" })).toHaveAttribute("href", "/");
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("link", { name: "a_b1" })).not.toBeInTheDocument();
    expect(button).toHaveFocus();
    await userEvent.click(button);
    await userEvent.click(await screen.findByRole("link", { name: "a_b1" }));
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/projects\/a_b1$/);
    expect(await screen.findByRole("button", { name: "a_b1, Healthy" })).toHaveAttribute("aria-expanded", "false");
  });

  // Owner rule: the current database reads from its fill, no stroke.
  it("current database: fill and text, no colored stroke", async () => {
    renderAt("/projects/monapp", {}, {}, [{ name: "monapp", status: "healthy", statusReason: "" }]);
    await userEvent.click(await screen.findByRole("button", { name: "monapp, Healthy" }));
    const cur = await screen.findByRole("link", { name: "monapp" });
    expect(cur).toHaveAttribute("aria-current", "true");
    expect(strokeOffenders(cur.className)).toEqual([]);
    expect(cur).toHaveClass("bg-surface-2");
  });

  it("list unavailable if the read fails", async () => {
    renderAt("/projects/monapp", {}, {}, null);
    await userEvent.click(await screen.findByRole("button", { name: "monapp" }));
    expect(await screen.findByText("Database list unavailable.")).toBeInTheDocument();
  });

  it("the state reads without the color: hidden text after the name", async () => {
    renderAt("/projects/monapp", {}, {}, [{ name: "monapp", status: "alert", statusReason: "" }]);
    const button = await screen.findByRole("button", { name: "monapp, Alert" });
    expect(within(button).getByText(", Alert")).toHaveClass("sr-only");
  });

  // The switcher left the sidebar: collapsing it changes neither its content nor its name.
  it("collapsed sidebar: the switcher keeps its name and its state", async () => {
    localStorage.setItem("basalith.sidebar", "collapsed");
    renderAt("/projects/monapp", {}, {}, [{ name: "monapp", status: "warning", statusReason: "" }]);
    const header = await screen.findByRole("banner");
    const button = await within(header).findByRole("button", { name: "monapp, Warning" });
    expect(button).toHaveAttribute("title", "monapp");
    expect(within(button).getByText("monapp")).toBeInTheDocument();
  });

  it("while the state is not read, no state text", async () => {
    renderAt("/projects/monapp", {}, {}, "attente");
    const button = await screen.findByRole("button", { name: "monapp" });
    expect(within(button).queryByText(/^, /)).toBeNull();
    expect(button.querySelector(".sr-only")).toBeNull();
    expect(button).not.toHaveAttribute("data-status");
    expect(button.querySelector("[data-tone]")).toHaveAttribute("data-tone", "off");
  });

  it("list read on mount and on every change of database, never polled", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const { fetch } = renderAt("/projects/monapp/tables", {}, {}, [
        { name: "monapp", status: "healthy", statusReason: "" },
        { name: "a_b1", status: "healthy", statusReason: "" },
      ]);
      await waitFor(() => expect(projectCalls(fetch)).toBe(1));
      await act(async () => {
        vi.advanceTimersByTime(5 * 60_000);
      });
      expect(projectCalls(fetch)).toBe(1);
      // Changing page within the same database does not reread.
      await userEvent.click(within(screen.getByRole("navigation", { name: "Navigation" })).getByRole("link", { name: "SQL editor" }));
      expect(projectCalls(fetch)).toBe(1);
      await userEvent.click(screen.getByRole("button", { name: "monapp, Healthy" }));
      await userEvent.click(await screen.findByRole("link", { name: "a_b1" }));
      await waitFor(() => expect(projectCalls(fetch)).toBe(2));
      await act(async () => {
        vi.advanceTimersByTime(5 * 60_000);
      });
      expect(projectCalls(fetch)).toBe(2);
    } finally {
      vi.useRealTimers();
    }
  });
});
