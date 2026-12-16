import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router";
import CommandPalette from "./CommandPalette";
import { strokeOffenders } from "../ui/guards";
import { ConnectProvider } from "../connect/ConnectContext";
import { NewDatabaseProvider } from "../pages/NewDatabaseContext";
import { clearTableIndex, setTableIndex } from "../pages/explorer/tableIndex";

function Where() {
  return <div data-testid="where">{useLocation().pathname}</div>;
}

afterEach(() => vi.unstubAllGlobals());

describe("CommandPalette", () => {
  it("⌘K opens, filters \"pil\", Enter navigates to /projects/pilote, Escape returns the focus", async () => {
    const f = vi.fn(async () =>
      new Response(JSON.stringify({ projects: [
        { name: "pilote", sizeBytes: 1, connections: 1, tables: 1, status: "healthy" },
        { name: "other", sizeBytes: 1, connections: 1, tables: 1, status: "healthy" },
      ] }), { status: 200, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", f);
    const user = userEvent.setup();
    render(
      <MemoryRouter>
        <button>origin</button>
        <Where />
        <ConnectProvider><NewDatabaseProvider><CommandPalette /></NewDatabaseProvider></ConnectProvider>
      </MemoryRouter>,
    );
    const origin = screen.getByRole("button", { name: "origin" });
    origin.focus();

    await user.keyboard("{Meta>}k{/Meta}");
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveAttribute("aria-modal", "true");
    const input = screen.getByRole("combobox");
    expect(input).toHaveFocus();
    expect(await screen.findByRole("option", { name: /other/ })).toBeInTheDocument();
    expect(f).toHaveBeenCalledTimes(1);

    await user.type(input, "pil");
    expect(screen.getAllByRole("option")).toHaveLength(1);
    await user.keyboard("{Enter}");
    expect(screen.getByTestId("where")).toHaveTextContent("/projects/pilote");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(origin).toHaveFocus();

    origin.focus();
    await user.keyboard("{Control>}k{/Control}");
    await screen.findByRole("dialog");
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(origin).toHaveFocus();
  });

  it("arrows and the New database action", async () => {
    vi.stubGlobal("fetch", vi.fn(async () =>
      new Response(JSON.stringify({ projects: [] }), { status: 200, headers: { "Content-Type": "application/json" } })));
    const user = userEvent.setup();
    render(<MemoryRouter><Where /><ConnectProvider><NewDatabaseProvider><CommandPalette /></NewDatabaseProvider></ConnectProvider></MemoryRouter>);
    await user.keyboard("{Control>}k{/Control}");
    const input = await screen.findByRole("combobox");
    expect(input).toHaveAttribute("aria-activedescendant");
    await user.keyboard("{ArrowDown}{ArrowUp}{Enter}");
    // The panel opens over the current page: the address does not change.
    expect(await screen.findByRole("dialog", { name: "New database" })).toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/$/);
  });

  it("⌘K already open: ignored, query kept, Escape returns the focus", async () => {
    vi.stubGlobal("fetch", vi.fn(async () =>
      new Response(JSON.stringify({ projects: [] }), { status: 200, headers: { "Content-Type": "application/json" } })));
    const user = userEvent.setup();
    render(<MemoryRouter><button>origin</button><ConnectProvider><NewDatabaseProvider><CommandPalette /></NewDatabaseProvider></ConnectProvider></MemoryRouter>);
    const origin = screen.getByRole("button", { name: "origin" });
    origin.focus();
    await user.keyboard("{Control>}k{/Control}");
    const input = await screen.findByRole("combobox");
    await user.type(input, "xy");
    await user.keyboard("{Meta>}k{/Meta}");
    expect(input).toHaveValue("xy");
    await user.keyboard("{Escape}");
    expect(origin).toHaveFocus();
  });

  it("Tab and Shift+Tab stay in the palette", async () => {
    vi.stubGlobal("fetch", vi.fn(async () =>
      new Response(JSON.stringify({ projects: [] }), { status: 200, headers: { "Content-Type": "application/json" } })));
    const user = userEvent.setup();
    render(<MemoryRouter><button>origin</button><ConnectProvider><NewDatabaseProvider><CommandPalette /></NewDatabaseProvider></ConnectProvider></MemoryRouter>);
    await user.keyboard("{Control>}k{/Control}");
    const input = await screen.findByRole("combobox");
    await user.tab();
    expect(input).toHaveFocus();
    await user.tab({ shift: true });
    expect(input).toHaveFocus();
  });

  it("mousedown on a non-focusable area: the focus stays in the field", async () => {
    vi.stubGlobal("fetch", vi.fn(async () =>
      new Response(JSON.stringify({ projects: [] }), { status: 200, headers: { "Content-Type": "application/json" } })));
    const user = userEvent.setup();
    render(<MemoryRouter><button>origin</button><ConnectProvider><NewDatabaseProvider><CommandPalette /></NewDatabaseProvider></ConnectProvider></MemoryRouter>);
    const origin = screen.getByRole("button", { name: "origin" });
    origin.focus();
    await user.keyboard("{Control>}k{/Control}");
    const input = await screen.findByRole("combobox");
    await user.type(input, "zzz");
    const none = await screen.findByText("No results.");
    const notPrevented = fireEvent.mouseDown(none);
    expect(notPrevented).toBe(false);
    expect(input).toHaveFocus();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(origin).toHaveFocus();
  });
});

describe("CommandPalette: tables", () => {
  it("offers the tables already loaded for the current project, with no extra request", async () => {
    const f = vi.fn(async () => new Response(JSON.stringify({ projects: [] }), { status: 200, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", f);
    setTableIndex("pilote", "public", [{ name: "clients", kind: "table", rowsEstimate: 1, sizeBytes: 1 }]);
    const user = userEvent.setup();
    render(
      <MemoryRouter initialEntries={["/projects/pilote/tables"]}>
        <Where />
        <ConnectProvider><NewDatabaseProvider><CommandPalette /></NewDatabaseProvider></ConnectProvider>
      </MemoryRouter>,
    );
    await user.keyboard("{Control>}k{/Control}");
    await screen.findByRole("dialog");
    await act(async () => {});
    await user.type(screen.getByRole("combobox"), "clie");
    await user.keyboard("{Enter}");
    expect(screen.getByTestId("where")).toHaveTextContent("/projects/pilote/tables/public/clients");
    expect(f).toHaveBeenCalledTimes(1);
    act(() => clearTableIndex("pilote"));
  });

  it("offers the tables of all the loaded schemas; cap of 50 with no input", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ projects: [] }), { status: 200, headers: { "Content-Type": "application/json" } })));
    const many = Array.from({ length: 80 }, (_, i) => ({ name: `t${i}`, kind: "table" as const, rowsEstimate: 1, sizeBytes: 1 }));
    setTableIndex("pilote", "public", many);
    setTableIndex("pilote", "audit", [{ name: "log", kind: "table", rowsEstimate: 1, sizeBytes: 1 }]);
    const user = userEvent.setup();
    render(<MemoryRouter initialEntries={["/projects/pilote/tables"]}><ConnectProvider><NewDatabaseProvider><CommandPalette /></NewDatabaseProvider></ConnectProvider></MemoryRouter>);
    await user.keyboard("{Control>}k{/Control}");
    await screen.findByRole("dialog");
    await act(async () => {});
    expect(screen.getAllByRole("option").filter((o) => o.querySelector("[data-hint]")?.textContent === "Table")).toHaveLength(50);
    await user.type(screen.getByRole("combobox"), "audit.log");
    expect(screen.getAllByRole("option")).toHaveLength(1);
    act(() => clearTableIndex("pilote"));
  });

  async function openPalette(path = "/") {
    vi.stubGlobal("fetch", vi.fn(async () =>
      new Response(JSON.stringify({ projects: [] }), { status: 200, headers: { "Content-Type": "application/json" } })));
    const user = userEvent.setup();
    render(<MemoryRouter initialEntries={[path]}><Where /><ConnectProvider><NewDatabaseProvider><CommandPalette /></NewDatabaseProvider></ConnectProvider></MemoryRouter>);
    await user.keyboard("{Meta>}k{/Meta}");
    await screen.findByRole("dialog");
    await act(async () => {});
    return user;
  }
  const optionNames = () => screen.getAllByRole("option").map((o) => o.querySelector("span")!.textContent);

  // Each server page, found by its name.
  it.each([
    ["Cache (Valkey)", "/cache"],
    ["Server health", "/server"],
    ["Modules", "/server/modules"],
    ["Services", "/server/services"],
    ["Ports", "/server/ports"],
    ["Updates", "/server/updates"],
    ["Alerts", "/server/alerts"],
    ["Server configuration", "/server/configuration"],
  ])("'%s' leads to %s", async (name, to) => {
    const user = await openPalette();
    await user.type(screen.getByRole("combobox"), name);
    expect(optionNames()).toEqual([name]);
    await user.click(screen.getByRole("option", { name: new RegExp(`^${name.replace(/[()]/g, "\\$&")}`) }));
    expect(screen.getByTestId("where")).toHaveTextContent(new RegExp(`^${to}$`));
  });

  it("'server' offers the nine server pages, in the sidebar order; no more 'Server status'", async () => {
    const user = await openPalette();
    expect(screen.queryByRole("option", { name: /Server status/ })).toBeNull();
    await user.type(screen.getByRole("combobox"), "server");
    expect(optionNames()).toEqual(["Cache (Valkey)", "Server health", "Modules", "Services", "Ports", "Updates", "Alerts", "Server configuration", "Domain and certificate"]);
  });

  // Old words: the name of the page ("Server status") and its Configuration tab.
  it.each(["status", "Status"])("'%s' offers Server health", async (typed) => {
    const user = await openPalette();
    await user.type(screen.getByRole("combobox"), typed);
    expect(optionNames()).toEqual(["Server health"]);
    await user.click(screen.getByRole("option", { name: /^Server health/ }));
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/server$/);
  });

  it.each(["configuration", "config"])("'%s' offers Server configuration", async (typed) => {
    const user = await openPalette();
    await user.type(screen.getByRole("combobox"), typed);
    expect(optionNames()).toEqual(["Server configuration"]);
    await user.click(screen.getByRole("option", { name: /^Server configuration/ }));
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/server\/configuration$/);
  });

  it("in a database, the server pages are still offered", async () => {
    const user = await openPalette("/projects/monapp");
    await user.type(screen.getByRole("combobox"), "updates");
    expect(optionNames()).toEqual(["Updates"]);
  });

  it("in a database, offers its pages ('Backups of monapp'…) and navigates there", async () => {
    vi.stubGlobal("fetch", vi.fn(async () =>
      new Response(JSON.stringify({ projects: [] }), { status: 200, headers: { "Content-Type": "application/json" } })));
    const user = userEvent.setup();
    render(<MemoryRouter initialEntries={["/projects/monapp"]}><Where /><ConnectProvider><NewDatabaseProvider><CommandPalette /></NewDatabaseProvider></ConnectProvider></MemoryRouter>);
    await user.keyboard("{Meta>}k{/Meta}");
    expect(await screen.findByRole("option", { name: /Backups of monapp/ })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: /Health of monapp/ })).toBeInTheDocument();
    for (const old of [/Activity of monapp/, /Errors of monapp/, /Slow queries of monapp/]) expect(screen.queryByRole("option", { name: old })).toBeNull();
    expect(screen.getByRole("option", { name: /Settings of monapp/ })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: /Accounts of monapp/ })).toBeInTheDocument();
    for (const page of ["Schema", "Indexes", "Functions", "Triggers", "Types", "Extensions", "Connection pool"]) {
      expect(screen.getByRole("option", { name: new RegExp(`${page} of monapp`) })).toBeInTheDocument();
    }
    expect(screen.queryByRole("option", { name: /Database settings of monapp/ })).toBeNull();
    expect(screen.queryByRole("option", { name: /Server of monapp/ })).toBeNull();
    expect(screen.queryByRole("option", { name: /All projects of monapp/ })).not.toBeInTheDocument();
    await user.type(screen.getByRole("combobox"), "health");
    await user.keyboard("{Enter}");
    expect(screen.getByTestId("where")).toHaveTextContent("/projects/monapp/health");
  });

  it("'Connect of monapp' opens the panel without changing the address", async () => {
    vi.stubGlobal("fetch", vi.fn(async (url: string) =>
      String(url).endsWith("/connection")
        ? new Response("{}", { status: 500 })
        : new Response(JSON.stringify({ projects: [] }), { status: 200, headers: { "Content-Type": "application/json" } })));
    const user = userEvent.setup();
    render(<MemoryRouter initialEntries={["/projects/monapp/sql"]}><Where /><ConnectProvider><NewDatabaseProvider><CommandPalette /></NewDatabaseProvider></ConnectProvider></MemoryRouter>);
    await user.keyboard("{Meta>}k{/Meta}");
    await user.type(await screen.findByRole("combobox"), "connect");
    await user.keyboard("{Enter}");
    expect(screen.queryByRole("combobox")).not.toBeInTheDocument();
    expect(screen.getByRole("dialog", { name: "Connect monapp to your project" })).toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/projects\/monapp\/sql$/);
  });

  // Owner rule: the chosen option reads from its fill and its text.
  it("chosen option: fill and text, no colored stroke", async () => {
    await openPalette();
    const chosen = screen.getAllByRole("option").filter((o) => o.getAttribute("aria-selected") === "true");
    expect(chosen).toHaveLength(1);
    expect(strokeOffenders(chosen[0].className)).toEqual([]);
    expect(chosen[0]).toHaveClass("aria-selected:bg-surface-3", "aria-selected:text-t1");
    // Hint of the chosen option: t2 on surface-3 (t3 does not reach 4.5:1).
    expect(chosen[0]).toHaveClass("group");
    expect(chosen[0].querySelector("[data-hint]")).toHaveClass("text-t3", "group-aria-selected:text-t2");
  });

  it("outside a database, no database page is offered", async () => {
    vi.stubGlobal("fetch", vi.fn(async () =>
      new Response(JSON.stringify({ projects: [] }), { status: 200, headers: { "Content-Type": "application/json" } })));
    const user = userEvent.setup();
    render(<MemoryRouter initialEntries={["/"]}><ConnectProvider><NewDatabaseProvider><CommandPalette /></NewDatabaseProvider></ConnectProvider></MemoryRouter>);
    await user.keyboard("{Meta>}k{/Meta}");
    await screen.findByRole("dialog");
    expect(screen.queryByRole("option", { name: /Backups of/ })).not.toBeInTheDocument();
  });
});
