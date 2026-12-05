import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import Tables from "./Tables";
import { strokeOffenders } from "../../ui/guards";
import { legacyClasses } from "../../testkit/legacy";

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

const pub = [
  { name: "clients", kind: "table", rowsEstimate: 1200, sizeBytes: 64 * 1024 },
  { name: "Order Items", kind: "table", rowsEstimate: 5, sizeBytes: 8192 },
  { name: "vue_stats", kind: "view", rowsEstimate: -1, sizeBytes: 0 },
];

function mockFetch(tablesBySchema: Record<string, unknown[]> = { public: pub, audit: [{ name: "log", kind: "table", rowsEstimate: 3, sizeBytes: 8192 }] }) {
  const f = vi.fn(async (url: string) => {
    const u = new URL(String(url), "http://x");
    if (u.pathname.endsWith("/db/schemas")) return json({ schemas: ["audit", "public"] });
    if (u.pathname.endsWith("/db/tables")) return json({ tables: tablesBySchema[u.searchParams.get("schema") ?? ""] ?? [] });
    return json({ error: { code: "not_found", message: "?" } }, 404);
  });
  vi.stubGlobal("fetch", f);
  return f;
}
const tableCalls = (f: ReturnType<typeof vi.fn>) =>
  f.mock.calls.filter((c) => String(c[0]).includes("/db/tables?"));

function Where() {
  return <p data-testid="where">{useLocation().pathname}</p>;
}
const renderAt = (path = "/projects/pilote/tables") =>
  render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/projects/:name/tables" element={<Tables />} />
        <Route path="/projects/:name/tables/:schema/:table" element={<Tables />} />
        <Route path="/projects/:name/sql" element={<p>editor</p>} />
      </Routes>
      <Where />
    </MemoryRouter>,
  );

beforeEach(() => sessionStorage.clear());
afterEach(() => vi.unstubAllGlobals());

describe("Tables", () => {
  it("list, local search without a request", async () => {
    const f = mockFetch();
    const user = userEvent.setup();
    renderAt();
    expect(await screen.findByRole("button", { name: /^clients/ })).toBeInTheDocument();
    expect(screen.getByText(/1,200 rows/)).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Schema" })).toHaveValue("public");
    const calls = f.mock.calls.length;
    await user.type(screen.getByRole("searchbox", { name: "Filter tables" }), "order");
    expect(screen.queryByRole("button", { name: /^clients/ })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Order Items/ })).toBeInTheDocument();
    expect(f.mock.calls.length).toBe(calls);
    expect(tableCalls(f)).toHaveLength(1);
  });

  it("no New table", async () => {
    mockFetch();
    renderAt();
    await screen.findByRole("button", { name: /^clients/ });
    expect(screen.queryByRole("button", { name: /new table/i })).toBeNull();
  });

  it("secondary panel, tabs and sub-views: no class from styles.css, active one without a colored stroke", async () => {
    sessionStorage.setItem("basalith:explorer-tabs:pilote", JSON.stringify([{ schema: "public", table: "clients", pinned: true }]));
    mockFetch();
    renderAt("/projects/pilote/tables/public/clients");
    const aside = screen.getByRole("complementary", { name: "Tables" });
    const item = await within(aside).findByRole("button", { name: /^clients/ });
    expect(item).toHaveAttribute("aria-current", "true");
    expect(item).toHaveClass("bg-surface-3", "text-t1");
    // Subline of the active table: t2 (t3 on surface-3 does not reach 4.5:1).
    const subline = within(item).getByText(/ · /);
    expect(subline).toHaveClass("text-t2");
    expect(subline).not.toHaveClass("text-t3");
    expect(strokeOffenders(item.className)).toEqual([]);
    expect(within(aside).getByRole("heading", { name: "Tables" })).toBeInTheDocument();
    expect(await legacyClasses(aside)).toEqual([]);
    const bar = screen.getByRole("tablist", { name: "Open tables" });
    const tab = within(bar).getByRole("tab", { name: "clients" });
    expect(tab).toHaveAttribute("aria-selected", "true");
    for (const el of [tab, tab.parentElement!]) expect(strokeOffenders(el.className)).toEqual([]);
    expect(await legacyClasses(bar)).toEqual([]);
    const sub = screen.getByRole("tablist", { name: "Table view" });
    const on = within(sub).getByRole("tab", { name: "Data" });
    expect(on).toHaveClass("aria-selected:bg-surface-3");
    expect(strokeOffenders(on.className)).toEqual([]);
    expect(await legacyClasses(sub)).toEqual([]);
    // Switch read before its panels, drawn at the bottom left (outside the row panel, on the right).
    const firstPanel = document.getElementById(on.getAttribute("aria-controls")!)!;
    expect(sub.compareDocumentPosition(firstPanel) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(sub.parentElement).toHaveClass("order-last", "justify-start");
    // The frame (list, tabs, title, footer) no longer uses styles.css; the grid (task 10) is excluded.
    const panel = document.getElementById(tab.getAttribute("aria-controls")!)!;
    expect(await legacyClasses(panel.querySelector("h1")!)).toEqual([]);
  });

  // "Data grid" board (.gfoot): a single footer, the switch on the left (outside the
  // row panel), then the row count and the grid pagination.
  it("single footer: switch on the left, then count and pagination; pagination hides outside Data", async () => {
    sessionStorage.setItem("basalith:explorer-tabs:pilote", JSON.stringify([{ schema: "public", table: "clients", pinned: true }]));
    const f = mockFetch();
    const inner = f.getMockImplementation()!;
    f.mockImplementation(async (url: string) => {
      const u = new URL(String(url), "http://x");
      if (u.pathname.endsWith("/rows/query"))
        return json({ columns: [{ name: "id", type: "integer", editable: true }], rows: [["1"]], total: 1, totalExact: true, key: ["id"] });
      return inner(url);
    });
    const user = userEvent.setup();
    renderAt("/projects/pilote/tables/public/clients");
    const sub = await screen.findByRole("tablist", { name: "Table view" });
    const foot = sub.parentElement!;
    expect(await within(foot).findByText("Rows 1–1 of 1")).toBeInTheDocument();
    const next = within(foot).getByRole("button", { name: "Next" });
    expect(within(foot).getByRole("button", { name: "Previous" })).toBeInTheDocument();
    expect(within(foot).getByRole("combobox", { name: "Rows per page" })).toBeInTheDocument();
    // The switch comes first in the footer.
    expect(sub.compareDocumentPosition(next) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    // A single footer: the grid does not draw a second one.
    expect(screen.getAllByRole("button", { name: "Next" })).toHaveLength(1);
    expect(await legacyClasses(foot)).toEqual([]);
    await user.click(within(sub).getByRole("tab", { name: "Structure" }));
    expect(next).not.toBeVisible();
    expect(sub).toBeVisible();
  });

  it("tabs: the cross is outside the accessibility tree, Delete is announced", async () => {
    sessionStorage.setItem("basalith:explorer-tabs:pilote", JSON.stringify([{ schema: "public", table: "clients", pinned: true }]));
    mockFetch();
    const user = userEvent.setup();
    renderAt("/projects/pilote/tables/public/clients");
    const bar = await screen.findByRole("tablist", { name: "Open tables" });
    expect(within(bar).queryAllByRole("button")).toHaveLength(0);
    const tab = within(bar).getByRole("tab", { name: "clients" });
    expect(tab).toHaveAttribute("aria-keyshortcuts", "Delete");
    await user.click(bar.querySelector<HTMLElement>('[title="Close clients"]')!);
    expect(screen.queryByRole("tablist", { name: "Open tables" })).not.toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/projects\/pilote\/tables$/);
  });

  it("table ⋮ menu: Open in preview, Pin the tab", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderAt();
    const list = within(screen.getByRole("complementary", { name: "Tables" }));
    await user.click(await list.findByRole("button", { name: "Actions for clients" }));
    await user.click(screen.getByRole("menuitem", { name: "Pin the tab" }));
    expect(screen.getByTestId("where")).toHaveTextContent("/projects/pilote/tables/public/clients");
    const bar = screen.getByRole("tablist", { name: "Open tables" });
    expect(within(bar).getByRole("tab", { name: "clients" })).not.toHaveAttribute("data-preview");
    await user.click(list.getByRole("button", { name: "Actions for vue_stats" }));
    await user.click(screen.getByRole("menuitem", { name: "Open in preview" }));
    expect(within(bar).getByRole("tab", { name: "vue_stats" })).toHaveAttribute("data-preview", "true");
    expect(within(bar).getAllByRole("tab")).toHaveLength(2);
  });

  it("lists cut at 2,000: each one says so", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        const u = new URL(String(url), "http://x");
        if (u.pathname.endsWith("/db/schemas")) return json({ schemas: ["public"], truncated: true });
        return json({ tables: pub, truncated: true });
      }),
    );
    renderAt();
    expect(await screen.findByText("This schema has more than 2,000 tables. Only the first 2,000 are listed. Open the others from the SQL editor.")).toBeInTheDocument();
    expect(await screen.findByText("More than 2,000 schemas. Only the first 2,000 are offered.")).toBeInTheDocument();
  });

  it("schema changed → a single /tables request", async () => {
    const f = mockFetch();
    const user = userEvent.setup();
    renderAt();
    await screen.findByRole("button", { name: /^clients/ });
    expect(tableCalls(f)).toHaveLength(1);
    await user.selectOptions(screen.getByRole("combobox", { name: "Schema" }), "audit");
    expect(await screen.findByRole("button", { name: /^log/ })).toBeInTheDocument();
    expect(tableCalls(f)).toHaveLength(2);
    expect(String(tableCalls(f)[1][0])).toContain("schema=audit");
  });

  it("table sublines follow the English plural: 0, 1 and 2 rows, unknown shows a dash", async () => {
    mockFetch({ public: [
      { name: "t0", kind: "table", rowsEstimate: 0, sizeBytes: 0 },
      { name: "t1", kind: "table", rowsEstimate: 1, sizeBytes: 0 },
      { name: "t2", kind: "table", rowsEstimate: 2, sizeBytes: 0 },
      { name: "tu", kind: "table", rowsEstimate: -1, sizeBytes: 0 },
    ] });
    renderAt();
    const sub = async (n: string) => (await screen.findByRole("button", { name: new RegExp(`^${n}`) })).textContent;
    expect(await sub("t0")).toContain("~0 rows");
    expect(await sub("t1")).toContain("~1 row");
    expect(await sub("t1")).not.toContain("~1 rows");
    expect(await sub("t2")).toContain("~2 rows");
    expect(await sub("tu")).toContain("—");
  });

  it("no tables", async () => {
    mockFetch({ public: [] });
    renderAt();
    expect(await screen.findByText(/No tables in public\./)).toBeInTheDocument();
    // Two links: the list message and the empty state beside it.
    const links = screen.getAllByRole("link", { name: "SQL editor" });
    expect(links).toHaveLength(2);
    for (const l of links) expect(l).toHaveAttribute("href", "/projects/pilote/sql");
  });

  it("click: italic preview; double-click: pinned; three sub-tabs", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderAt();
    await user.click(await screen.findByRole("button", { name: /^clients/ }));
    expect(screen.getByTestId("where")).toHaveTextContent("/projects/pilote/tables/public/clients");
    const bar = screen.getByRole("tablist", { name: "Open tables" });
    const first = await within(bar).findByRole("tab", { name: /clients/ });
    expect(first).toHaveAttribute("data-preview", "true");
    expect(first).toHaveClass("italic");
    const list = within(screen.getByRole("complementary", { name: "Tables" }));
    await user.click(list.getByRole("button", { name: /^Order Items/ }));
    expect(within(bar).queryByRole("tab", { name: /clients/ })).not.toBeInTheDocument();
    await user.dblClick(list.getByRole("button", { name: /^Order Items/ }));
    expect(within(bar).getByRole("tab", { name: /Order Items/ })).not.toHaveAttribute("data-preview");
    expect(within(bar).getByRole("tab", { name: /Order Items/ })).not.toHaveClass("italic");
    await user.click(list.getByRole("button", { name: /^vue_stats/ }));
    expect(within(bar).getAllByRole("tab")).toHaveLength(2);
    const sub = screen.getByRole("tablist", { name: "Table view" });
    expect(within(sub).getAllByRole("tab").map((x) => x.textContent)).toEqual(["Data", "Structure", "Indexes"]);
    await waitFor(() => expect(JSON.parse(sessionStorage.getItem("basalith:explorer-tabs:pilote")!)).toHaveLength(2));
  });

  it("tabs are read back from the session", async () => {
    sessionStorage.setItem("basalith:explorer-tabs:pilote", JSON.stringify([{ schema: "public", table: "clients", pinned: true }]));
    mockFetch();
    renderAt();
    const bar = await screen.findByRole("tablist", { name: "Open tables" });
    expect(within(bar).getByRole("tab", { name: /clients/ })).toBeInTheDocument();
  });

  it("keyboard: arrows, Home/End, Delete closes, roving tabindex", async () => {
    sessionStorage.setItem("basalith:explorer-tabs:pilote", JSON.stringify([
      { schema: "public", table: "clients", pinned: true },
      { schema: "public", table: "Order Items", pinned: true },
      { schema: "public", table: "vue_stats", pinned: true },
    ]));
    mockFetch();
    const user = userEvent.setup();
    renderAt("/projects/pilote/tables/public/Order%20Items");
    const bar = await screen.findByRole("tablist", { name: "Open tables" });
    const tabs = within(bar).getAllByRole("tab");
    expect(tabs.map((t) => t.getAttribute("tabindex"))).toEqual(["-1", "0", "-1"]);
    expect(tabs[1]).toHaveAttribute("aria-controls");
    expect(document.getElementById(tabs[1].getAttribute("aria-controls")!)).toHaveAttribute("aria-labelledby", tabs[1].id);
    tabs[1].focus();
    await user.keyboard("{ArrowRight}");
    expect(tabs[2]).toHaveFocus();
    await user.keyboard("{ArrowRight}");
    expect(tabs[0]).toHaveFocus();
    await user.keyboard("{End}");
    expect(tabs[2]).toHaveFocus();
    await user.keyboard("{Home}");
    expect(tabs[0]).toHaveFocus();
    await user.keyboard("{Delete}");
    expect(within(bar).getAllByRole("tab")).toHaveLength(2);
    expect(within(bar).queryByRole("tab", { name: "clients" })).not.toBeInTheDocument();
    // sub-tabs
    const sub = screen.getByRole("tablist", { name: "Table view" });
    const subs = within(sub).getAllByRole("tab");
    subs[0].focus();
    await user.keyboard("{ArrowRight}");
    expect(subs[1]).toHaveFocus();
  });

  it("the schema selector follows the URL", async () => {
    sessionStorage.setItem("basalith:explorer-tabs:pilote", JSON.stringify([
      { schema: "public", table: "clients", pinned: true },
      { schema: "audit", table: "log", pinned: true },
    ]));
    const f = mockFetch();
    const user = userEvent.setup();
    renderAt("/projects/pilote/tables/public/clients");
    await screen.findByRole("button", { name: /^clients/ });
    expect(screen.getByRole("combobox", { name: "Schema" })).toHaveValue("public");
    await user.click(screen.getByRole("tab", { name: "audit.log" }));
    expect(screen.getByRole("combobox", { name: "Schema" })).toHaveValue("audit");
    const list = within(screen.getByRole("complementary", { name: "Tables" }));
    expect(await list.findByRole("button", { name: /^log/ })).toBeInTheDocument();
    expect(list.queryByRole("button", { name: /^clients/ })).not.toBeInTheDocument();
    expect(tableCalls(f)).toHaveLength(2);
    expect(String(tableCalls(f)[1][0])).toContain("schema=audit");
  });

  it("responses out of order: the last schema wins", async () => {
    const pending: Record<string, (r: Response) => void> = {};
    const f = vi.fn((url: string) => {
      const u = new URL(String(url), "http://x");
      if (u.pathname.endsWith("/db/schemas")) return Promise.resolve(json({ schemas: ["audit", "public"] }));
      if (!u.pathname.endsWith("/db/tables")) return Promise.resolve(json({ error: { code: "not_found", message: "?" } }, 404));
      return new Promise<Response>((res) => { pending[u.searchParams.get("schema")!] = res; });
    });
    vi.stubGlobal("fetch", f);
    const user = userEvent.setup();
    renderAt();
    await waitFor(() => expect(pending.public).toBeDefined());
    await user.selectOptions(await screen.findByRole("combobox", { name: "Schema" }), "audit");
    await waitFor(() => expect(pending.audit).toBeDefined());
    await act(async () => {
      pending.audit(json({ tables: [{ name: "log", kind: "table", rowsEstimate: 3, sizeBytes: 8192 }] }));
    });
    await act(async () => {
      pending.public(json({ tables: pub }));
    });
    expect(await screen.findByRole("button", { name: /^log/ })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^clients/ })).not.toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Schema" })).toHaveValue("audit");
  });

  it("names with / \" ': route, useParams and API call encoded", async () => {
    const schema = "s/x";
    const table = `a/b"c'd`;
    const f = vi.fn(async (url: string) => {
      const u = new URL(String(url), "http://x");
      if (u.pathname.endsWith("/db/schemas")) return json({ schemas: [schema] });
      if (!u.pathname.endsWith("/db/tables")) return json({ error: { code: "not_found", message: "?" } }, 404);
      return json({ tables: [{ name: table, kind: "table", rowsEstimate: 1, sizeBytes: 1 }] });
    });
    vi.stubGlobal("fetch", f);
    const user = userEvent.setup();
    renderAt(`/projects/pilote/tables/${encodeURIComponent(schema)}`.replace(/\/tables\/.*/, "/tables"));
    await user.selectOptions(await screen.findByRole("combobox", { name: "Schema" }), schema);
    const call = f.mock.calls.map((c) => String(c[0])).filter((u) => u.includes("/db/tables?")).at(-1)!;
    expect(call).toContain(`schema=${encodeURIComponent(schema)}`);
    await user.click(await screen.findByRole("button", { name: /^a\/b"c'd/ }));
    expect(screen.getByTestId("where")).toHaveTextContent(`/projects/pilote/tables/s%2Fx/a%2Fb%22c'd`);
    expect(await screen.findByRole("heading", { name: `${schema}.${table}` })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: `${schema}.${table}` })).toBeInTheDocument();
  });

  it("switching sub-tab: the grid keeps its state, a single rows/query and structure request", async () => {
    const f = vi.fn(async (url: string) => {
      const u = new URL(String(url), "http://x");
      if (u.pathname.endsWith("/db/schemas")) return json({ schemas: ["public"] });
      if (u.pathname.endsWith("/db/tables")) return json({ tables: pub });
      if (u.pathname.endsWith("/rows/query")) return json({ columns: [{ name: "id", type: "integer", editable: true }], rows: [["1"]], total: 1, totalExact: true, key: ["id"] });
      if (u.pathname.endsWith("/structure")) return json({ kind: "table", constraints: [], columns: [], primaryKey: ["id"], foreignKeys: [], indexes: [], checks: [] });
      return json({ error: { code: "not_found", message: "?" } }, 404);
    });
    vi.stubGlobal("fetch", f);
    const user = userEvent.setup();
    renderAt("/projects/pilote/tables/public/clients");
    await screen.findByText("Rows 1–1 of 1");
    await user.click(screen.getByRole("button", { name: "Filter" }));
    await user.click(screen.getByRole("button", { name: "+ Filter" }));
    await user.click(screen.getByRole("tab", { name: "Structure" }));
    await user.click(screen.getByRole("tab", { name: "Data" }));
    expect(screen.getByRole("form", { name: "Filters" })).toBeInTheDocument();
    const n = (end: string) => f.mock.calls.filter((c) => String(c[0]).endsWith(end)).length;
    expect(n("/rows/query")).toBe(1);
    expect(n("/structure")).toBe(1);
  });

  it("Data, Structure then Indexes: a single structure request, linked panels, FK opens the target table", async () => {
    const f = vi.fn(async (url: string, init?: RequestInit) => {
      const u = new URL(String(url), "http://x");
      if (u.pathname.endsWith("/db/schemas")) return json({ schemas: ["public"] });
      if (u.pathname.endsWith("/db/tables")) return json({ tables: pub });
      if (u.pathname.endsWith("/rows/query")) return json({ columns: [{ name: "id", type: "integer", editable: true }], rows: [["1"]], total: 1, totalExact: true, key: ["id"] });
      if (u.pathname.endsWith("/structure"))
        return json({
          columns: [{ name: "id", type: "integer", nullable: false, default: null, comment: null, identity: "", generated: "", expression: null }],
          kind: "table",
          constraints: [],
          primaryKey: ["id"],
          foreignKeys: [{ name: "fk", columns: ["id"], refSchema: "public", refTable: "clients", refColumns: ["id"] }],
          indexes: [{ name: "i_idx", definition: "CREATE INDEX i_idx ON public.o USING btree (id)", unique: false, primary: false, sizeBytes: 8192, scans: 0, backsConstraint: false }],
          checks: [],
        });
      void init;
      return json({ error: { code: "not_found", message: "?" } }, 404);
    });
    vi.stubGlobal("fetch", f);
    const user = userEvent.setup();
    renderAt("/projects/pilote/tables/public/Order%20Items");
    await screen.findByText("Rows 1–1 of 1");
    for (const name of ["Structure", "Indexes"]) {
      const tab = screen.getByRole("tab", { name });
      await user.click(tab);
      const panel = document.getElementById(tab.getAttribute("aria-controls")!);
      expect(panel).not.toBeNull();
      expect(panel).toBeVisible();
    }
    expect(screen.getByText("i_idx")).toBeInTheDocument();
    await user.click(screen.getByRole("tab", { name: "Data" }));
    for (const t of screen.getAllByRole("tab", { name: /^(Data|Structure|Indexes)$/ })) {
      expect(document.getElementById(t.getAttribute("aria-controls")!)).not.toBeNull();
    }
    const n = (end: string) => f.mock.calls.filter((c) => String(c[0]).endsWith(end)).length;
    expect(n("/structure")).toBe(1);
    await user.click(screen.getByRole("tab", { name: "Structure" }));
    await user.click(screen.getByRole("link", { name: "clients" }));
    expect(screen.getByTestId("where")).toHaveTextContent("/projects/pilote/tables/public/clients");
    expect(await screen.findByRole("tab", { name: "clients" })).toHaveAttribute("aria-selected", "true");
  });

  it("foreign key arrow button: target table opened on Data, one filtered request", async () => {
    const f = vi.fn(async (url: string, init?: RequestInit) => {
      const u = new URL(String(url), "http://x");
      if (u.pathname.endsWith("/db/schemas")) return json({ schemas: ["public"] });
      if (u.pathname.endsWith("/db/tables")) return json({ tables: pub });
      const orders = u.pathname.includes("/Order%20Items/");
      if (u.pathname.endsWith("/rows/query"))
        return json(orders
          ? { columns: [{ name: "id", type: "integer", editable: true }, { name: "client_id", type: "integer", editable: true }], rows: [["1", "7"]], total: 1, totalExact: true, key: ["id"] }
          : { columns: [{ name: "id", type: "integer", editable: true }], rows: [["7"]], total: 1, totalExact: true, key: ["id"] });
      if (u.pathname.endsWith("/structure"))
        return json({
          columns: [{ name: "id", type: "integer", nullable: false, default: null, comment: null, identity: "", generated: "", expression: null }],
          kind: "table",
          constraints: [],
          primaryKey: ["id"],
          foreignKeys: orders ? [{ name: "fk", columns: ["client_id"], refSchema: "public", refTable: "clients", refColumns: ["id"] }] : [],
          indexes: [],
          checks: [],
        });
      void init;
      return json({ error: { code: "not_found", message: "?" } }, 404);
    });
    vi.stubGlobal("fetch", f);
    // jsdom does no layout: without a height, the virtualized grid shows no row.
    Object.defineProperty(HTMLElement.prototype, "clientHeight", { configurable: true, get: () => 600 });
    vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
    onTestFinished(() => {
      delete (HTMLElement.prototype as { clientHeight?: number }).clientHeight;
    });
    const user = userEvent.setup();
    // clients was already left on "Structure": the jump goes back to "Data".
    renderAt("/projects/pilote/tables/public/clients");
    await user.click(await screen.findByRole("tab", { name: "Structure" }));
    await user.click(screen.getByRole("button", { name: /^Order Items/ }));
    await screen.findByText("Rows 1–1 of 1");
    await user.click(await screen.findByRole("button", { name: "Open the linked row in public.clients" }));
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/projects\/pilote\/tables\/public\/clients$/);
    expect(await screen.findByRole("tab", { name: "clients" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tab", { name: "Data" })).toHaveAttribute("aria-selected", "true");
    const clientQueries = () => f.mock.calls.filter((c) => String(c[0]).endsWith("/public/clients/rows/query"));
    await waitFor(() => expect(clientQueries().length).toBeGreaterThan(1));
    const last = clientQueries()[clientQueries().length - 1];
    expect(JSON.parse(String((last[1] as RequestInit).body)).filters).toEqual([{ column: "id", op: "eq", value: "7" }]);
    expect(screen.getByRole("button", { name: "Filter (1)" })).toBeInTheDocument();
  });
});
