import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation, useMatch } from "react-router";
import { ConnectProvider } from "../connect/ConnectContext";
import { NewDatabaseProvider } from "../pages/NewDatabaseContext";
import { strokeOffenders } from "../ui/guards";
import Sidebar, { SIDEBAR_ACTIVE_CLASSES } from "./Sidebar";
import { refreshBases, useBaseList } from "./baseList";
import { publishAccountCount } from "./accountCount";
import { publishCacheCount, resetCacheCount } from "./cacheCount";

function Where() {
  return <p data-testid="where">{useLocation().pathname}</p>;
}

// The shell reads the database list and passes it to the sidebar (and to the switcher
// of the header): the sidebar is mounted here in the same way.
function Bar() {
  const name = useMatch("/projects/:name/*")?.params.name;
  const { bases } = useBaseList(name);
  return <Sidebar bases={bases} />;
}

// Each sidebar group: [accessible name, entry texts].
function groupsOf(nav: HTMLElement) {
  const name = (l: HTMLElement) => l.getAttribute("aria-label") ?? (l.getAttribute("aria-labelledby") ? document.getElementById(l.getAttribute("aria-labelledby")!)!.textContent : null);
  return within(nav).getAllByRole("list").map((l) => [name(l), within(l).getAllByRole("listitem").map((i) => i.textContent)]);
}
// Sidebar entries (links and buttons), in order.
const entriesOf = (el: Element) => Array.from(el.querySelectorAll("li > a, li > button"));

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <ConnectProvider><NewDatabaseProvider>
        <Routes>
          <Route path="*" element={<><Bar /><Where /></>} />
        </Routes>
      </NewDatabaseProvider></ConnectProvider>
    </MemoryRouter>,
  );
}

// Render, then the read of the database list (fetch, then JSON body) completes
// inside act(): its updates do not land after the assertions.
async function renderRead(path: string) {
  const view = renderAt(path);
  await act(async () => {
    await new Promise((r) => setTimeout(r, 0));
  });
  return view;
}

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  localStorage.clear();
  resetCacheCount();
});

function stubProjects(projects: { name: string; status: string; statusReason: string }[]) {
  const fetchMock = vi.fn().mockImplementation(() =>
    Promise.resolve(new Response(JSON.stringify({ projects }), { status: 200, headers: { "Content-Type": "application/json" } })),
  );
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

const projectCalls = (f: ReturnType<typeof vi.fn>) => f.mock.calls.filter(([u]) => String(u) === "/api/v1/projects").length;

const inBase: [string, string | null][] = [
  ["Overview", "/projects/monapp"],
  ["Tables", "/projects/monapp/tables"],
  ["SQL editor", "/projects/monapp/sql"],
  ["Schema", "/projects/monapp/structure/schema"],
  ["Indexes", "/projects/monapp/structure/indexes"],
  ["Functions", "/projects/monapp/structure/functions"],
  ["Triggers", "/projects/monapp/structure/triggers"],
  ["Types", "/projects/monapp/structure/types"],
  ["Extensions", "/projects/monapp/structure/extensions"],
  ["Health", "/projects/monapp/health"],
  ["Backups", "/projects/monapp/backups"],
  ["Connect", null],
  ["Connection pool", "/projects/monapp/pool"],
  ["Accounts", "/projects/monapp/accounts"],
  ["Settings", "/projects/monapp/settings"],
  ["All projects", "/"],
];

// The Server group, outside a database: [label, address].
const serverPages: [string, string][] = [
  ["Cache", "/cache"],
  ["Server health", "/server"],
  ["Modules", "/server/modules"],
  ["Services", "/server/services"],
  ["Ports", "/server/ports"],
  ["Updates", "/server/updates"],
  ["Alerts", "/server/alerts"],
  ["Configuration", "/server/configuration"],
  ["Domain", "/server/domain"],
];

describe("Sidebar", () => {
  beforeEach(() => {
    stubProjects([]);
  });

  it("in a database: entries and groups in order, Tables active", async () => {
    await renderRead("/projects/monapp/tables");
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    expect(groupsOf(nav)).toEqual([
      [null, ["Overview", "Tables", "SQL editor"]],
      ["Structure", ["Schema", "Indexes", "Functions", "Triggers", "Types", "Extensions"]],
      ["Monitor", ["Health", "Backups"]],
      ["Access", ["Connect", "Connection pool", "Accounts", "Settings"]],
      [null, ["All projects"]],
    ]);
    const entries = entriesOf(nav);
    expect(entries.map((l) => [l.textContent, l.getAttribute("href")])).toEqual(inBase);
    expect(within(nav).getAllByRole("link")).toHaveLength(15);
    expect(within(nav).getAllByRole("list")).toHaveLength(5);
    expect(within(nav).getByRole("list", { name: "Monitor" })).toBeInTheDocument();
    expect(within(nav).getByRole("list", { name: "Access" })).toBeInTheDocument();
    expect(nav.querySelector("[data-bottom]")).toHaveTextContent(/^All projects$/);
    for (const old of ["Activity", "Errors", "Slow queries", "Server status"]) expect(within(nav).queryByRole("link", { name: old })).toBeNull();
    expect(within(nav).getByRole("link", { name: "Tables" })).toHaveAttribute("aria-current", "page");
    expect(within(nav).getByRole("link", { name: "Overview" })).not.toHaveAttribute("aria-current");
    expect(within(nav).getByRole("link", { name: "SQL editor" })).not.toHaveAttribute("aria-current");
  });

  it("Settings: tooltip 'Database settings', and also its name once collapsed", async () => {
    await renderRead("/projects/monapp/settings");
    expect(screen.getByRole("link", { name: "Settings" })).toHaveAttribute("title", "Database settings");
    cleanup();
    localStorage.setItem("basalith.sidebar", "collapsed");
    await renderRead("/projects/monapp/settings");
    const link = screen.getByRole("link", { name: "Database settings" });
    expect(link).toHaveAttribute("aria-label", "Database settings");
    expect(link).toHaveAttribute("title", "Database settings");
    expect(link).toHaveAttribute("aria-current", "page");
  });

  // Mockup: the group titles are shown small (Label), "Configure" becomes "Access".
  it("titled groups: 'Monitor' and 'Access' visible, as Label, and naming their list", async () => {
    await renderRead("/projects/monapp");
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    for (const t of ["Structure", "Monitor", "Access"]) {
      const title = within(nav).getByText(t);
      expect(title).toHaveClass("text-[12px]");
      expect(title.className).not.toMatch(/uppercase|tracking|font-mono/);
      expect(within(nav).getByRole("list", { name: t })).toBeInTheDocument();
    }
    expect(within(nav).queryByText("Configure")).toBeNull();
  });

  it("in a database: at the top of the sidebar, the database name and its dot", async () => {
    stubProjects([{ name: "monapp", status: "warning", statusReason: "" }]);
    await renderRead("/projects/monapp");
    const head = screen.getByRole("navigation", { name: "Navigation" }).querySelector("[data-base-head]")!;
    expect(head).toHaveTextContent("monapp");
    expect(head.querySelector("[data-tone=warn]")).not.toBeNull();
  });

  it("Health carries the short word of the database state, in the color of its level", async () => {
    stubProjects([{ name: "monapp", status: "warning", statusReason: "Slow for 15 min: 310 ms instead of 40 ms.", statusCause: "slow" } as never]);
    await renderRead("/projects/monapp/tables");
    const link = screen.getByRole("link", { name: "Health, slow" });
    const word = within(link).getByText("slow");
    expect(word).toHaveClass("text-warn", "max-[720px]:hidden");
    cleanup();
    stubProjects([{ name: "monapp", status: "alert", statusReason: "", statusCause: "connections" } as never]);
    await renderRead("/projects/monapp/tables");
    expect(within(screen.getByRole("link", { name: "Health, full" })).getByText("full")).toHaveClass("text-err-text");
  });

  it("Health without a word when the database is healthy", async () => {
    stubProjects([{ name: "monapp", status: "healthy", statusReason: "", statusCause: "" } as never]);
    await renderRead("/projects/monapp/tables");
    expect(screen.getByRole("link", { name: "Health" })).toHaveTextContent(/^Health$/);
  });

  it("collapsed: no word, the state stays in the accessible name", async () => {
    localStorage.setItem("basalith.sidebar", "collapsed");
    stubProjects([{ name: "monapp", status: "warning", statusReason: "", statusCause: "errors" } as never]);
    await renderRead("/projects/monapp/tables");
    const link = screen.getByRole("link", { name: "Health, errors" });
    expect(link).toHaveTextContent("");
  });

  it("Accounts carries the number of accounts once known, with no extra read", async () => {
    const f = stubProjects([]);
    // Name specific to this test: the published number stays known for the session.
    await renderRead("/projects/cinqcomptes/tables");
    expect(screen.getByRole("link", { name: "Accounts" })).toHaveTextContent(/^Accounts$/);
    act(() => publishAccountCount("cinqcomptes", 5));
    const link = screen.getByRole("link", { name: "Accounts, 5" });
    expect(link).toHaveTextContent(/^Accounts5$/);
    expect(f.mock.calls.every(([u]) => !String(u).includes("/accounts"))).toBe(true);
    act(() => publishAccountCount("autre", 9));
    expect(screen.getByRole("link", { name: "Accounts, 5" })).toBeInTheDocument();
  });

  it("collapsed: separate groups, still named", async () => {
    localStorage.setItem("basalith.sidebar", "collapsed");
    await renderRead("/projects/monapp");
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    expect(screen.queryByText("Monitor")).not.toBeInTheDocument();
    expect(within(nav).getByRole("list", { name: "Monitor" })).toBeInTheDocument();
    expect(within(nav).getAllByRole("list")).toHaveLength(5);
  });

  // Owner rule: the active entry reads from its fill and its text.
  it("active without a colored stroke", async () => {
    expect(strokeOffenders(SIDEBAR_ACTIVE_CLASSES)).toEqual([]);
    for (const c of SIDEBAR_ACTIVE_CLASSES.split(/\s+/)) expect(c).not.toMatch(/border-|ring-|shadow-|before:/);
    expect(SIDEBAR_ACTIVE_CLASSES).toMatch(/bg-surface-3/);
    expect(SIDEBAR_ACTIVE_CLASSES).toMatch(/text-t1/);
    await renderRead("/projects/monapp/tables");
    const link = screen.getByRole("link", { name: "Tables", current: "page" });
    for (const c of SIDEBAR_ACTIVE_CLASSES.split(/\s+/)) expect(link).toHaveClass(c);
  });

  it("Connect is a button, never active, that opens the panel without changing the address", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response("{}", { status: 500 })));
    renderAt("/projects/monapp/tables");
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    const button = within(nav).getByRole("button", { name: "Connect" });
    // Same presentation as the other entries (none is active here).
    expect(button.className).toBe(within(nav).getByRole("link", { name: "Accounts" }).className);
    expect(button).toHaveAttribute("type", "button");
    expect(button).not.toHaveAttribute("aria-current");
    await userEvent.click(button);
    expect(screen.getByRole("dialog", { name: "Connect monapp to your project" })).toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/projects\/monapp\/tables$/);
  });

  it("collapsed: Connect keeps its name", async () => {
    localStorage.setItem("basalith.sidebar", "collapsed");
    await renderRead("/projects/monapp");
    const button = screen.getByRole("button", { name: "Connect" });
    expect(button).toHaveAttribute("title", "Connect");
  });

  it("Tables stays active on a table, even one named sql", async () => {
    await renderRead("/projects/monapp/tables/public/sql");
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    expect(within(nav).getByRole("link", { name: "Tables" })).toHaveAttribute("aria-current", "page");
    expect(within(nav).getByRole("link", { name: "SQL editor" })).not.toHaveAttribute("aria-current");
  });

  it("Accounts: between Connect and Settings, lucide icon, active on its page and only there", async () => {
    await renderRead("/projects/boutique/accounts");
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    const group = within(nav).getByRole("list", { name: "Access" });
    expect(entriesOf(group).map((l) => l.textContent)).toEqual(["Connect", "Connection pool", "Accounts", "Settings"]);
    const link = within(nav).getByRole("link", { name: "Accounts" });
    expect(link).toHaveAttribute("href", "/projects/boutique/accounts");
    expect(link).toHaveAttribute("aria-current", "page");
    expect(link.querySelector("svg.lucide-users")).not.toBeNull();
    expect(nav.querySelectorAll("[aria-current]")).toHaveLength(1);
  });

  it("Connection pool: between Connect and Accounts, Cable icon, active on its page", async () => {
    await renderRead("/projects/boutique/pool");
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    const link = within(nav).getByRole("link", { name: "Connection pool" });
    expect(link).toHaveAttribute("href", "/projects/boutique/pool");
    expect(link).toHaveAttribute("aria-current", "page");
    expect(link.querySelector("svg.lucide-cable")).not.toBeNull();
    expect(nav.querySelectorAll("[aria-current]")).toHaveLength(1);
  });

  it("the database name is encoded in the links", async () => {
    await renderRead("/projects/a_b1/health");
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    const link = within(nav).getByRole("link", { name: "Health" });
    expect(link).toHaveAttribute("href", "/projects/a_b1/health");
    expect(link).toHaveAttribute("aria-current", "page");
  });

  it("'Databases' list: the state of each database is in its accessible name, expanded or collapsed", async () => {
    stubProjects([
      { name: "monapp", status: "alert", statusReason: "" },
      { name: "a_b1", status: "warning", statusReason: "" },
    ]);
    renderAt("/");
    const list = await screen.findByRole("list", { name: "Databases" });
    expect(within(list).getByRole("link", { name: "monapp, Alert" })).toBeInTheDocument();
    expect(within(list).getByRole("link", { name: "a_b1, Warning" })).toBeInTheDocument();
    cleanup();
    localStorage.setItem("basalith.sidebar", "collapsed");
    renderAt("/");
    const folded = await screen.findByRole("list", { name: "Databases" });
    expect(within(folded).getByRole("link", { name: "monapp, Alert" })).toBeInTheDocument();
  });

  it("refreshBases() rereads the list once", async () => {
    const fetchMock = stubProjects([{ name: "monapp", status: "healthy", statusReason: "" }]);
    renderAt("/new-database");
    await screen.findByRole("list", { name: "Databases" });
    expect(projectCalls(fetchMock)).toBe(1);
    fetchMock.mockImplementation(() =>
      Promise.resolve(new Response(JSON.stringify({ projects: [
        { name: "monapp", status: "healthy", statusReason: "" },
        { name: "newdb", status: "healthy", statusReason: "" },
      ] }), { status: 200, headers: { "Content-Type": "application/json" } })),
    );
    act(() => refreshBases());
    expect(await screen.findByRole("link", { name: "newdb, Healthy" })).toHaveAttribute("href", "/projects/newdb");
    expect(projectCalls(fetchMock)).toBe(2);
  });

  it("outside a database: Home and the server pages, then Databases, New database at the bottom", async () => {
    stubProjects([{ name: "monapp", status: "healthy", statusReason: "" }]);
    renderAt("/");
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    await within(nav).findByRole("list", { name: "Databases" });
    expect(groupsOf(nav)).toEqual([
      ["Server", ["Home", ...serverPages.map(([l]) => l)]],
      ["Databases", ["monapp, Healthy"]],
      [null, ["New database"]],
    ]);
    expect(within(nav).getByText("Databases")).toHaveClass("text-[12px]");
    const links = within(nav).getAllByRole("link");
    expect(links.map((l) => [l.textContent, l.getAttribute("href")])).toEqual([
      ["Home", "/"],
      ...serverPages,
      ["monapp, Healthy", "/projects/monapp"],
    ]);
    const bottom = nav.querySelector("[data-bottom]")!;
    expect(bottom).toHaveTextContent(/^New database$/);
    // A button: it opens the panel over the current page.
    fireEvent.click(within(nav).getByRole("button", { name: "New database" }));
    expect(await screen.findByRole("dialog", { name: "New database" })).toBeInTheDocument();
    expect(within(nav).queryByRole("link", { name: "Server status" })).toBeNull();
    expect(screen.queryByRole("button", { name: "monapp" })).not.toBeInTheDocument();
  });

  // Each entry is `end`: active on its page only.
  it.each(serverPages)("%s (%s): only active entry on its page", async (label, path) => {
    await renderRead(path);
    const list = screen.getByRole("list", { name: "Server" });
    const active = within(list).getAllByRole("link").filter((l) => l.getAttribute("aria-current") === "page");
    expect(active.map((l) => l.textContent)).toEqual([label]);
    expect(active[0]).toHaveClass("active");
  });

  it("an unknown address under /server activates no entry", async () => {
    await renderRead("/server/other");
    const list = screen.getByRole("list", { name: "Server" });
    expect(within(list).getAllByRole("link").filter((l) => l.hasAttribute("aria-current"))).toEqual([]);
  });

  it("collapsed: each server page has its own distinct icon, and its name in a tooltip", async () => {
    localStorage.setItem("basalith.sidebar", "collapsed");
    await renderRead("/server/modules");
    const list = screen.getByRole("list", { name: "Server" });
    const links = within(list).getAllByRole("link");
    expect(links.map((l) => l.getAttribute("href"))).toEqual(["/", ...serverPages.map(([, to]) => to)]);
    for (const l of links) {
      expect(l.getAttribute("title")).toBeTruthy();
      expect(l.getAttribute("aria-label")).toBeTruthy();
    }
    const icons = links.map((l) => l.querySelector("svg")!.getAttribute("class"));
    expect(new Set(icons).size).toBe(serverPages.length + 1);
  });

  it("in a database: no server page, the last group keeps only All projects", async () => {
    await renderRead("/projects/monapp");
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    expect(within(nav).queryByRole("list", { name: "Server" })).toBeNull();
    for (const [label] of serverPages) expect(within(nav).queryByRole("link", { name: label })).toBeNull();
    expect(within(nav).queryByRole("link", { name: "Server" })).toBeNull();
    expect(within(nav).getByRole("link", { name: "All projects" })).toHaveAttribute("href", "/");
  });

  it("Updates carries the number of notices to act on, nothing at zero", async () => {
    const view = render(<MemoryRouter initialEntries={["/"]}><ConnectProvider><NewDatabaseProvider><Sidebar bases={[]} updates={2} /></NewDatabaseProvider></ConnectProvider></MemoryRouter>);
    const link = screen.getByRole("link", { name: "Updates, 2 to review" });
    expect(within(link).getByText("2")).toHaveClass("text-warn");
    view.unmount();
    render(<MemoryRouter initialEntries={["/"]}><ConnectProvider><NewDatabaseProvider><Sidebar bases={[]} updates={0} /></NewDatabaseProvider></ConnectProvider></MemoryRouter>);
    expect(screen.getByRole("link", { name: "Updates" })).toHaveTextContent(/^Updates$/);
  });

  it("Cache: first server page, DatabaseZap icon, the number of accesses once published, none when unknown", async () => {
    stubProjects([]);
    renderAt("/");
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    const link = within(nav).getByRole("link", { name: "Cache" });
    expect(link).toHaveAttribute("title", "Cache (Valkey)");
    expect(link.querySelector("svg")!.getAttribute("class")).toContain("lucide-database-zap");
    act(() => publishCacheCount(4));
    const counted = within(nav).getByRole("link", { name: "Cache (Valkey), 4 accesses" });
    expect(within(counted).getByText("4")).toHaveClass("text-t3");
    act(() => publishCacheCount(1));
    expect(within(nav).getByRole("link", { name: "Cache (Valkey), 1 access" })).toBeInTheDocument();
    act(() => publishCacheCount(null));
    expect(within(nav).getByRole("link", { name: "Cache" })).toHaveTextContent(/^Cache$/);
  });

  it("outside a database: the database list, with their state, read only once", async () => {
    const fetchMock = stubProjects([
      { name: "monapp", status: "healthy", statusReason: "" },
      { name: "a_b1", status: "warning", statusReason: "No backup for more than 26 h." },
    ]);
    renderAt("/");
    const list = await screen.findByRole("list", { name: "Databases" });
    const links = within(list).getAllByRole("link");
    expect(links.map((l) => [l.textContent, l.getAttribute("href")])).toEqual([
      ["monapp, Healthy", "/projects/monapp"],
      ["a_b1, Warning", "/projects/a_b1"],
    ]);
    expect(within(list).getByRole("link", { name: /a_b1/ })).toHaveAttribute("title", "a_b1: No backup for more than 26 h.");
    expect(within(list).getByText("a_b1")).toHaveClass("font-mono");
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(String(fetchMock.mock.calls[0][0])).toBe("/api/v1/projects");
  });

  it("in a database: the database list is not shown", async () => {
    const fetchMock = stubProjects([{ name: "monapp", status: "healthy", statusReason: "" }]);
    renderAt("/projects/monapp");
    await waitFor(() => expect(projectCalls(fetchMock)).toBe(1));
    expect(screen.queryByRole("list", { name: "Databases" })).not.toBeInTheDocument();
  });

  it("read failure: no list, the links stay", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("{}", { status: 500 })));
    await renderRead("/");
    expect(screen.getByRole("link", { name: "Home" })).toBeInTheDocument();
    expect(screen.queryByRole("list", { name: "Databases" })).not.toBeInTheDocument();
  });

  it("collapse: the names disappear, stay accessible, and the choice is remembered", async () => {
    renderAt("/projects/monapp/tables");
    expect(screen.getByText("Tables")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Collapse the sidebar" }));
    expect(screen.queryByText("Tables")).not.toBeInTheDocument();
    const link = screen.getByRole("link", { name: "Tables" });
    expect(link).toHaveAttribute("title", "Tables");
    expect(localStorage.getItem("basalith.sidebar")).toBe("collapsed");
    await userEvent.click(screen.getByRole("button", { name: "Expand the sidebar" }));
    expect(screen.getByText("Tables")).toBeInTheDocument();
    expect(localStorage.getItem("basalith.sidebar")).toBe("expanded");
  });

  it("collapsed on load if it was the previous choice", async () => {
    localStorage.setItem("basalith.sidebar", "collapsed");
    await renderRead("/projects/monapp");
    expect(screen.queryByText("Overview")).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Overview" })).toHaveAttribute("aria-current", "page");
    expect(screen.getByRole("button", { name: "Expand the sidebar" })).toBeInTheDocument();
  });

  it("localStorage that throws: sidebar expanded, no error", async () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("refused");
    });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("refused");
    });
    renderAt("/projects/monapp/tables");
    expect(screen.getByText("Tables")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Collapse the sidebar" }));
    expect(screen.queryByText("Tables")).not.toBeInTheDocument();
  });
});
