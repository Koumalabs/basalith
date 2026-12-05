import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useEffect } from "react";
import { MemoryRouter, useLocation } from "react-router";
import type { Location } from "react-router";
import DataGrid from "./DataGrid";
import { useStructure } from "./useStructure";
import type { DbRowsResult, DbStructure } from "../../api-types";
import { strokeOffenders } from "../../ui/guards";
import { legacyClasses } from "../../testkit/legacy";

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}
const err = (status: number, code: string, message: string) => json({ error: { code, message } }, status);

// jsdom does no layout: we give the scrolling container a size.
beforeAll(() => {
  Object.defineProperty(HTMLElement.prototype, "clientHeight", { configurable: true, get: () => 600 });
  Object.defineProperty(HTMLElement.prototype, "clientWidth", { configurable: true, get: () => 1000 });
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
});

const structure: DbStructure = {
  columns: [
    { name: "id", type: "integer", nullable: false, default: "nextval('t_id_seq')", comment: null, identity: "", generated: "", expression: null },
    { name: "nom", type: "text", nullable: true, default: null, comment: null, identity: "", generated: "", expression: null },
    { name: "note", type: "text", nullable: true, default: null, comment: null, identity: "", generated: "", expression: null },
  ],
  kind: "table",
  constraints: [],
  primaryKey: ["id"],
  foreignKeys: [{ name: "fk", columns: ["note"], refSchema: "public", refTable: "notes", refColumns: ["id"] }],
  indexes: [],
  checks: [],
};

const base = (over: Partial<DbRowsResult> = {}): DbRowsResult => ({
  columns: [
    { name: "id", type: "integer", editable: true },
    { name: "nom", type: "text", editable: true },
    { name: "note", type: "text", editable: true },
  ],
  rows: [
    ["1", "Alice", null],
    ["2", "", "x"],
  ],
  total: 2,
  totalExact: true,
  key: ["id"],
  ...over,
});

type Handler = (url: URL, init: RequestInit) => Response | Promise<Response>;
function mockApi(rows: () => DbRowsResult, write?: Handler, st: DbStructure = structure) {
  const f = vi.fn(async (url: string, init: RequestInit = {}) => {
    const u = new URL(String(url), "http://x");
    if (u.pathname.endsWith("/structure")) return json(st);
    if (u.pathname.endsWith("/rows/query")) return json(rows());
    if (write) return write(u, init);
    return err(404, "not_found", "?");
  });
  vi.stubGlobal("fetch", f);
  return f;
}
const writes = (f: ReturnType<typeof vi.fn>) =>
  f.mock.calls.filter((c) => (c[1] as RequestInit | undefined)?.method && (c[1] as RequestInit).method !== "GET" && !String(c[0]).endsWith("/rows/query"));
const queries = (f: ReturnType<typeof vi.fn>) => f.mock.calls.filter((c) => String(c[0]).endsWith("/rows/query"));
const bodyOf = (c: unknown[]) => JSON.parse(String((c[1] as RequestInit).body));

function Harness(props: Partial<Parameters<typeof DataGrid>[0]>) {
  const structure = useStructure("/api/v1/projects/pilote/db/tables/public/clients");
  return <DataGrid project="pilote" schema="public" table="clients" structure={structure} {...props} />;
}
// Every location seen by the router, in order (the cleaned state included).
function Probe({ log }: { log: Location[] }) {
  const l = useLocation();
  useEffect(() => {
    log.push(l);
  }, [l, log]);
  return null;
}
type Entry = string | { pathname: string; state?: unknown };
const renderGrid = (props: Partial<Parameters<typeof DataGrid>[0]> = {}, entry: Entry = "/projects/pilote/tables/public/clients", log: Location[] = []) =>
  render(
    <MemoryRouter initialEntries={[entry]}>
      <Harness {...props} />
      <Probe log={log} />
    </MemoryRouter>,
  );

type User = ReturnType<typeof userEvent.setup>;
// Opens Insert → New row once the structure is read (button enabled).
async function openInsert(user: User) {
  await screen.findByText("Alice");
  await waitFor(() => expect(screen.getByRole("button", { name: "Insert" })).toBeEnabled());
  await user.click(screen.getByRole("button", { name: "Insert" }));
  await user.click(screen.getByRole("menuitem", { name: "New row" }));
}

beforeEach(() => sessionStorage.clear());
afterEach(() => vi.unstubAllGlobals());

describe("DataGrid", () => {
  it("NULL distinct from empty", async () => {
    mockApi(() => base());
    renderGrid();
    const nul = await screen.findByText("NULL");
    expect(nul).toHaveAttribute("data-null", "true");
    // t3 and italic: t4 on the surface does not reach 4.5:1.
    expect(nul).toHaveClass("text-t3", "italic");
    expect(nul).not.toHaveClass("text-t4");
    const row2 = screen.getAllByRole("row")[2];
    const empty = within(row2).getAllByRole("gridcell")[2]; // [0] case, [1] id, [2] nom = ""
    expect(empty).toHaveTextContent("");
    expect(empty).not.toHaveAttribute("data-null");
    expect(empty).not.toHaveClass("text-t3");
    expect(empty).not.toHaveClass("italic");
    expect(screen.getAllByText("NULL")).toHaveLength(1);
  });

  // "Data grid" board: selected row in surface-2, cell being edited
  // framed by a neutral rule, sent cell (modified, not yet saved) in
  // soft orange. No colored stroke on these states.
  it("states: selected row, cell being edited, modified cell; no class from styles.css and no colored stroke", async () => {
    let release: (r: Response) => void = () => {};
    mockApi(() => base(), () => new Promise<Response>((res) => { release = res; }));
    const user = userEvent.setup();
    const { container } = renderGrid();
    await screen.findByText("Alice");
    const row1 = screen.getAllByRole("row")[1];
    expect(row1).toHaveAttribute("aria-selected", "false");
    await user.click(screen.getByRole("checkbox", { name: "Select row 1" }));
    expect(row1).toHaveAttribute("aria-selected", "true");
    expect(row1).toHaveClass("aria-selected:bg-surface-2");
    expect(strokeOffenders(row1.className)).toEqual([]);
    expect(screen.getByRole("grid")).toHaveAttribute("aria-multiselectable", "true");

    await user.dblClick(screen.getByText("Alice"));
    const editing = screen.getByRole("textbox", { name: "Value of nom" }).closest('[role="gridcell"]')!;
    expect(editing).toHaveAttribute("data-state", "editing");
    expect(editing).toHaveClass("ring-1", "ring-inset", "ring-line-3");
    expect(strokeOffenders(editing.className)).toEqual([]);
    // The row being edited goes above the next ones (the input area overflows),
    // but under the sticky header (and its column menu).
    expect(editing.closest('[role="row"]')).toHaveClass("has-data-[state=editing]:z-3");
    expect(screen.getAllByRole("row")[0]).toHaveClass("z-4");
    // Board (.gt td.edit): the value is typed in the cell, with no frame or field halo.
    // For multiline, the input area has a neutral border.
    const area = screen.getByRole("textbox", { name: "Value of nom" });
    expect(area.tagName).toBe("TEXTAREA");
    expect(area).toHaveClass("border-line-3");
    expect(strokeOffenders(area.className)).toEqual([]);
    expect(area.className).not.toMatch(/(^|\s)(focus|focus-within):(ring|border)/);
    expect(await legacyClasses(container)).toEqual([]);

    await user.type(screen.getByRole("textbox", { name: "Value of nom" }), "x{Enter}");
    // While sending, the cell keeps the value read and flags itself.
    const dirty = await screen.findByText("Alice");
    await waitFor(() => expect(dirty).toHaveAttribute("data-state", "dirty"));
    expect(dirty).toHaveAttribute("aria-busy", "true");
    expect(dirty).toHaveClass("bg-warn-soft");
    expect(strokeOffenders(dirty.className)).toEqual([]);
    release(json({ row: ["1", "Alicex", null] }));
    expect(await screen.findByText("Alicex")).not.toHaveAttribute("data-state");
  });

  it("single-line edit: field with no frame or halo in the cell", async () => {
    mockApi(() => base());
    const user = userEvent.setup();
    renderGrid();
    await screen.findByText("Alice");
    await user.dblClick(within(screen.getAllByRole("row")[1]).getAllByRole("gridcell")[1]); // id integer
    const input = screen.getByRole("textbox", { name: "Value of id" });
    expect(input.tagName).toBe("INPUT");
    expect(input).toHaveClass("border-0", "bg-transparent");
    expect(strokeOffenders(input.className)).toEqual([]);
    expect(input.className).not.toMatch(/(^|\s)(focus|focus-within):(ring|border)/);
  });

  it("row without a key: neither selectable nor aria-selected", async () => {
    mockApi(() => base({ rows: [["1", "Alice", null], [null, "No key", "x"]] }));
    renderGrid();
    await screen.findByText("No key");
    expect(screen.getAllByRole("row")[1]).toHaveAttribute("aria-selected", "false");
    expect(screen.getAllByRole("row")[2]).not.toHaveAttribute("aria-selected");
  });

  it("double-click, Enter → PATCH with key and value, server value shown, tab pinned", async () => {
    const onChange = vi.fn();
    const f = mockApi(() => base(), () => json({ row: ["1", "Alice arrondie", null] }));
    const user = userEvent.setup();
    renderGrid({ onChange });
    await user.dblClick(await screen.findByText("Alice"));
    const input = screen.getByRole("textbox", { name: "Value of nom" });
    await user.clear(input);
    await user.type(input, "Alicia{Enter}");
    await waitFor(() => expect(writes(f)).toHaveLength(1));
    const [url, init] = writes(f)[0] as [string, RequestInit];
    expect(init.method).toBe("PATCH");
    expect(url).toContain("/db/tables/public/clients/rows");
    expect(JSON.parse(String(init.body))).toEqual({ key: { id: "1" }, set: { nom: "Alicia" } });
    expect(await screen.findByText("Alice arrondie")).toBeInTheDocument();
    expect(onChange).toHaveBeenCalledTimes(1);
  });

  it("PATCH: the returned cut matrix replaces the row's", async () => {
    // note of row 1 cut before; the server returns name cut, note whole.
    mockApi(
      () => base({ rows: [["1", "Alice", "start"], ["2", "", "x"]], truncated: [[false, false, true], [false, false, false]] }),
      () => json({ row: ["1", "Bob very long", "start and end"], truncated: [false, true, false] }),
    );
    const user = userEvent.setup();
    renderGrid();
    expect(await screen.findByText("start…")).toBeInTheDocument();
    await user.dblClick(screen.getByText("Alice"));
    const input = screen.getByRole("textbox", { name: "Value of nom" });
    await user.clear(input);
    await user.type(input, "Bob{Enter}");
    expect(await screen.findByText("Bob very long…")).toBeInTheDocument();
    expect(screen.getByText("start and end")).toBeInTheDocument();
    expect(screen.queryByText("start…")).not.toBeInTheDocument();
  });

  it("Escape cancels without a request", async () => {
    const f = mockApi(() => base());
    const user = userEvent.setup();
    renderGrid();
    await user.dblClick(await screen.findByText("Alice"));
    await user.type(screen.getByRole("textbox", { name: "Value of nom" }), "zzz{Escape}");
    expect(screen.queryByRole("textbox", { name: "Value of nom" })).not.toBeInTheDocument();
    expect(screen.getByText("Alice")).toBeInTheDocument();
    expect(writes(f)).toHaveLength(0);
  });

  it("NULL box: sends null", async () => {
    const f = mockApi(() => base(), () => json({ row: ["1", null, null] }));
    const user = userEvent.setup();
    renderGrid();
    await user.dblClick(await screen.findByText("Alice"));
    await user.click(screen.getByRole("checkbox", { name: "NULL" }));
    await user.keyboard("{Enter}");
    await waitFor(() => expect(writes(f)).toHaveLength(1));
    expect(bodyOf(writes(f)[0] as unknown[]).set).toEqual({ nom: null });
  });

  it("409: input kept in the editor, Refresh offered", async () => {
    const f = mockApi(
      () => base(),
      () => err(409, "row_gone", "This row no longer exists: refresh the grid."),
    );
    const user = userEvent.setup();
    renderGrid();
    await user.dblClick(await screen.findByText("Alice"));
    const input = screen.getByRole("textbox", { name: "Value of nom" });
    await user.clear(input);
    await user.type(input, "Zed{Enter}");
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("This row no longer exists");
    // The cell does not show the refused value; the editor reopens with the typed text.
    expect(screen.getByRole("textbox", { name: "Value of nom" })).toHaveValue("Zed");
    const before = queries(f).length;
    await user.click(within(alert).getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(queries(f).length).toBe(before + 1));
    expect(screen.getByText("Alice")).toBeInTheDocument();
  });

  it("truncated cell not editable", async () => {
    mockApi(() => base({ rows: [["1", "abcdef", null]], truncated: [[false, true, false]] }));
    const user = userEvent.setup();
    renderGrid();
    const cell = await screen.findByText("abcdef…");
    expect(cell).toHaveAttribute("title", "Value too long for the grid. Edit it in the SQL editor.");
    await user.dblClick(cell);
    expect(screen.queryByRole("textbox", { name: "Value of nom" })).not.toBeInTheDocument();
  });

  it("read-only without a key", async () => {
    mockApi(() => base({ key: [], columns: base().columns.map((c) => ({ ...c, editable: false })) }));
    const user = userEvent.setup();
    renderGrid();
    expect(await screen.findByText(/Read-only: this table has no primary key\. Edit it in the SQL editor\./)).toBeInTheDocument();
    expect(screen.getByText(/slow on a big table/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Insert" })).not.toBeInTheDocument();
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
    await user.dblClick(screen.getByText("Alice"));
    expect(screen.queryByRole("textbox", { name: "Value of nom" })).not.toBeInTheDocument();
  });

  it("view: read-only", async () => {
    mockApi(() => base({ key: [] }));
    renderGrid({ kind: "view" });
    expect(await screen.findByText("Read-only: this is a view.")).toBeInTheDocument();
  });

  it("confirmed delete → DELETE with the keys", async () => {
    const onChange = vi.fn();
    const f = mockApi(() => base(), () => json({ deleted: 2 }));
    const user = userEvent.setup();
    renderGrid({ table: "Order Items", onChange });
    await screen.findByText("Alice");
    await user.click(screen.getByRole("checkbox", { name: "Select all" }));
    expect(screen.getByText("2 rows selected")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Delete" }));
    expect(screen.getByText("Delete 2 rows from Order Items?")).toBeInTheDocument();
    expect(screen.getByText("This cannot be undone.")).toBeInTheDocument();
    expect(writes(f)).toHaveLength(0);
    const dlg = screen.getByRole("dialog");
    await user.click(within(dlg).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(writes(f)).toHaveLength(1));
    const [url, init] = writes(f)[0] as [string, RequestInit];
    expect(init.method).toBe("DELETE");
    expect(url).toContain("/Order%20Items/rows");
    expect(JSON.parse(String(init.body))).toEqual({ keys: [{ id: "1" }, { id: "2" }] });
    await waitFor(() => expect(onChange).toHaveBeenCalled());
  });

  it("approximate, unknown and exact total", async () => {
    let r = base({ total: 1_234_567, totalExact: false });
    r = { ...r, rows: Array.from({ length: 100 }, (_, i) => [String(i), "n", null]) };
    mockApi(() => r);
    const { unmount } = renderGrid();
    expect(await screen.findByText("Rows 1–100 of about 1.2 M")).toBeInTheDocument();
    unmount();
    r = { ...r, total: -1 };
    const again = renderGrid();
    expect(await screen.findByText("Rows 1–100")).toBeInTheDocument();
    again.unmount();
    r = { ...r, total: 1234, totalExact: true };
    renderGrid();
    expect(await screen.findByText("Rows 1–100 of 1,234")).toBeInTheDocument();
  });

  it("pagination and sort: one request per action, exact body", async () => {
    const full = base({ total: 300 });
    full.rows = Array.from({ length: 100 }, (_, i) => [String(i), "n", null]);
    const f = mockApi(() => full);
    const user = userEvent.setup();
    renderGrid();
    await screen.findByText("Rows 1–100 of 300");
    expect(queries(f)).toHaveLength(1);
    expect(bodyOf(queries(f)[0])).toEqual({ limit: 100, offset: 0 });
    await user.click(screen.getByRole("button", { name: "Next" }));
    await waitFor(() => expect(queries(f)).toHaveLength(2));
    expect(bodyOf(queries(f)[1])).toEqual({ limit: 100, offset: 100 });
    await user.click(screen.getByRole("button", { name: /nom.*text/ }));
    await waitFor(() => expect(queries(f)).toHaveLength(3));
    expect(bodyOf(queries(f)[2])).toEqual({ limit: 100, offset: 0, sort: [{ column: "nom", desc: false }] });
    await user.keyboard("{Shift>}");
    await user.click(screen.getByRole("button", { name: /id.*integer/ }));
    await user.keyboard("{/Shift}");
    await waitFor(() => expect(queries(f)).toHaveLength(4));
    expect(bodyOf(queries(f)[3]).sort).toEqual([{ column: "nom", desc: false }, { column: "id", desc: false }]);
  });

  it("page cut at the byte ceiling: message, Next resumes after the last row read", async () => {
    const cut = base({ total: 300, pageTruncated: true });
    cut.rows = Array.from({ length: 40 }, (_, i) => [String(i), "n", null]);
    const f = mockApi(() => cut);
    const user = userEvent.setup();
    renderGrid();
    expect(await screen.findByText("Page cut to 40 rows: it exceeds 5 MB. Reduce the number of rows per page or filter the table.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Next" }));
    await waitFor(() => expect(queries(f)).toHaveLength(2));
    expect(bodyOf(queries(f)[1])).toEqual({ limit: 100, offset: 40 });
  });

  it("page cut message follows the English plural for one row", async () => {
    const cut = base({ total: 300, pageTruncated: true });
    cut.rows = [["1", "n", null]];
    mockApi(() => cut);
    renderGrid();
    expect(await screen.findByText("Page cut to 1 row: it exceeds 5 MB. Reduce the number of rows per page or filter the table.")).toBeInTheDocument();
  });

  it("no background request", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const f = mockApi(() => base());
      renderGrid();
      await screen.findByText("Alice");
      const n = f.mock.calls.length;
      await vi.advanceTimersByTimeAsync(30_000);
      expect(f.mock.calls.length).toBe(n);
      expect(n).toBe(2); // rows/query + structure
    } finally {
      vi.useRealTimers();
    }
  });

  it("Insert → New row: POST of the values, panel closed, tab pinned", async () => {
    const onChange = vi.fn();
    const f = mockApi(() => base(), () => json({ row: ["3", "Bob", null] }));
    const user = userEvent.setup();
    renderGrid({ onChange });
    await openInsert(user);
    await user.type(await screen.findByRole("textbox", { name: "Value of nom" }), "Bob");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(writes(f)).toHaveLength(1));
    expect(bodyOf(writes(f)[0] as unknown[])).toEqual({ values: { id: { default: true }, nom: "Bob", note: "" } });
    await waitFor(() => expect(onChange).toHaveBeenCalled());
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "New row" })).not.toBeInTheDocument());
  });

  // A single primary action on screen: the row panel stays open next to
  // the toolbar, so "Insert" is secondary and only
  // "Save" is green.
  it("a single primary action: Save, Insert as secondary", async () => {
    mockApi(() => base());
    const user = userEvent.setup();
    const { container } = renderGrid();
    await openInsert(user);
    await screen.findByRole("dialog", { name: "New row" });
    const primary = container.ownerDocument.querySelectorAll(".bg-brand-solid");
    expect(primary).toHaveLength(1);
    expect(primary[0]).toHaveAccessibleName("Save");
    expect(screen.getByRole("button", { name: "Insert" })).not.toHaveClass("bg-brand-solid");
  });

  it("headers: primary key and foreign key", async () => {
    mockApi(() => base());
    renderGrid();
    expect(await screen.findByRole("img", { name: "Primary key" })).toBeInTheDocument();
    expect(await screen.findByRole("img", { name: "Foreign key to public.notes(id)" })).toBeInTheDocument();
  });

  it("server error: message shown as is", async () => {
    mockApi(() => base(), () => err(409, "constraint_violation", "duplicate key value violates unique constraint \"nom_unique\""));
    const user = userEvent.setup();
    renderGrid();
    await user.dblClick(await screen.findByText("Alice"));
    await user.type(screen.getByRole("textbox", { name: "Value of nom" }), "x{Enter}");
    expect(await screen.findByRole("alert")).toHaveTextContent("duplicate key value violates unique constraint \"nom_unique\"");
    expect(screen.getByRole("textbox", { name: "Value of nom" })).toHaveValue("Alicex");
  });

  it("late PATCH response after a page change: nothing is applied", async () => {
    const page = (o: number) => base({
      total: 300,
      rows: Array.from({ length: 100 }, (_, i) => [String(o + i), `p${o / 100}-${i}`, null]),
    });
    let release: (r: Response) => void = () => {};
    const f = vi.fn(async (url: string, init: RequestInit = {}) => {
      const u = new URL(String(url), "http://x");
      if (u.pathname.endsWith("/structure")) return json(structure);
      if (u.pathname.endsWith("/rows/query")) return json(page(JSON.parse(String(init.body)).offset));
      return new Promise<Response>((res) => { release = res; });
    });
    vi.stubGlobal("fetch", f);
    const onChange = vi.fn();
    const user = userEvent.setup();
    renderGrid({ onChange });
    await user.dblClick(await screen.findByText("p0-0"));
    await user.type(screen.getByRole("textbox", { name: "Value of nom" }), "x{Enter}");
    await waitFor(() => expect(writes(f)).toHaveLength(1));
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("p1-0")).toBeInTheDocument();
    release(json({ row: ["100", "INTRUS", null] }));
    await waitFor(() => expect(onChange).toHaveBeenCalled());
    expect(screen.queryByText("INTRUS")).not.toBeInTheDocument();
    expect(screen.getByText("p1-0")).toBeInTheDocument();
  });

  it("edit on the 2nd sorted page: key of the right row, server value", async () => {
    const f = vi.fn(async (url: string, init: RequestInit = {}) => {
      const u = new URL(String(url), "http://x");
      if (u.pathname.endsWith("/structure")) return json(structure);
      if (u.pathname.endsWith("/rows/query")) {
        const o = JSON.parse(String(init.body)).offset as number;
        return json(base({ total: 300, rows: Array.from({ length: 100 }, (_, i) => [String(o + i), `p${o / 100}-${i}`, null]) }));
      }
      return json({ row: ["100", "arrondi", null] });
    });
    vi.stubGlobal("fetch", f);
    const user = userEvent.setup();
    renderGrid();
    await screen.findByText("p0-0");
    await user.click(screen.getByRole("button", { name: /nom.*text/ }));
    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.dblClick(await screen.findByText("p1-0"));
    await user.type(screen.getByRole("textbox", { name: "Value of nom" }), "x{Enter}");
    await waitFor(() => expect(writes(f)).toHaveLength(1));
    expect(bodyOf(writes(f)[0] as unknown[])).toEqual({ key: { id: "100" }, set: { nom: "p1-0x" } });
    expect(await screen.findByText("arrondi")).toBeInTheDocument();
    expect(screen.queryByText("p1-0")).not.toBeInTheDocument();
  });

  it("keyboard: arrows, Enter, Escape gives focus back, F2, ←/→ separator", async () => {
    const f = mockApi(() => base());
    const user = userEvent.setup();
    renderGrid();
    await user.click(await screen.findByText("Alice"));
    expect(document.activeElement).toHaveAttribute("data-cell", "0:1");
    await user.keyboard("{ArrowDown}");
    expect(document.activeElement).toHaveAttribute("data-cell", "1:1");
    await user.keyboard("{ArrowUp}{Enter}");
    const input = screen.getByRole("textbox", { name: "Value of nom" });
    expect(input).toHaveFocus();
    await user.type(input, "zz{Escape}");
    expect(screen.queryByRole("textbox", { name: "Value of nom" })).not.toBeInTheDocument();
    expect(document.activeElement).toHaveAttribute("data-cell", "0:1");
    expect(document.activeElement).toHaveTextContent("Alice");
    await user.keyboard("{F2}");
    expect(screen.getByRole("textbox", { name: "Value of nom" })).toBeInTheDocument();
    await user.keyboard("{Escape}");
    expect(writes(f)).toHaveLength(0);
    const sep = screen.getByRole("separator", { name: "Width of nom" });
    sep.focus();
    // Starting width by type (text → 180), plus 160 for all.
    expect(sep).toHaveAttribute("aria-valuenow", "180");
    await user.keyboard("{ArrowRight}");
    expect(screen.getByRole("separator", { name: "Width of nom" })).toHaveAttribute("aria-valuenow", "190");
    await user.keyboard("{ArrowLeft}{ArrowLeft}");
    expect(screen.getByRole("separator", { name: "Width of nom" })).toHaveAttribute("aria-valuenow", "170");
  });

  it("editing a NULL cell: focus on the NULL box, Enter and Escape work", async () => {
    const f = mockApi(() => base(), () => json({ row: ["1", "Alice", "n"] }));
    const user = userEvent.setup();
    renderGrid();
    await user.dblClick(await screen.findByText("NULL"));
    const box = screen.getByRole("checkbox", { name: "NULL" });
    expect(box).toHaveFocus();
    await user.keyboard("{Escape}");
    expect(writes(f)).toHaveLength(0);
    expect(screen.queryByRole("checkbox", { name: "NULL" })).not.toBeInTheDocument();
    await user.dblClick(screen.getByText("NULL"));
    await user.click(screen.getByRole("checkbox", { name: "NULL" }));
    await user.type(screen.getByRole("textbox", { name: "Value of note" }), "n{Enter}");
    await waitFor(() => expect(writes(f)).toHaveLength(1));
    expect(bodyOf(writes(f)[0] as unknown[]).set).toEqual({ note: "n" });
  });

  it("Insert disabled without a structure, structure error shown", async () => {
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      if (String(url).endsWith("/structure")) return err(404, "not_found", "schema or table not found");
      return json(base());
    }));
    renderGrid();
    expect(await screen.findByText(/Could not read the structure: schema or table not found/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Insert" })).toBeDisabled();
  });

  it("structure already read then reload fails: not refreshed", async () => {
    let calls = 0;
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      if (String(url).endsWith("/structure")) return ++calls === 1 ? json(structure) : err(500, "internal", "Internal error, see the console log.");
      return json(base());
    }));
    const user = userEvent.setup();
    renderGrid();
    await screen.findByText("Alice");
    await user.click(screen.getByRole("button", { name: "Refresh" }));
    expect(await screen.findByText(/Structure not refreshed: Internal error, see the console log\./)).toBeInTheDocument();
    expect(screen.queryByText(/Could not read the structure/)).not.toBeInTheDocument();
  });

  it("deleting the whole last page: back to the previous page", async () => {
    const full = (o: number, n: number) => base({ total: 101, rows: Array.from({ length: n }, (_, i) => [String(o + i), "n", null]) });
    let deleted = false;
    const f = vi.fn(async (url: string, init: RequestInit = {}) => {
      const u = new URL(String(url), "http://x");
      if (u.pathname.endsWith("/structure")) return json(structure);
      if (u.pathname.endsWith("/rows/query")) {
        const o = JSON.parse(String(init.body)).offset as number;
        return json(o === 0 ? full(0, 100) : deleted ? full(100, 0) : full(100, 1));
      }
      deleted = true;
      return json({ deleted: 1 });
    });
    vi.stubGlobal("fetch", f);
    const user = userEvent.setup();
    renderGrid();
    await screen.findByText("Rows 1–100 of 101");
    await user.click(screen.getByRole("button", { name: "Next" }));
    await screen.findByText("Rows 101–101 of 101");
    await user.click(screen.getByRole("checkbox", { name: "Select all" }));
    await user.click(screen.getByRole("button", { name: "Delete" }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(bodyOf(queries(f)[queries(f).length - 1]).offset).toBe(0));
    expect(await screen.findByText(/^Rows 1–100/)).toBeInTheDocument();
  });

  it("numbered rows: position in the result, page 2 starts at 101", async () => {
    const page = (o: number) => base({ total: 300, rows: Array.from({ length: 100 }, (_, i) => [String(o + i), "n", null]) });
    vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit = {}) => {
      if (String(url).endsWith("/structure")) return json(structure);
      return json(page(JSON.parse(String(init.body)).offset));
    }));
    const user = userEvent.setup();
    renderGrid();
    await screen.findByText("Rows 1–100 of 300");
    expect(screen.getAllByRole("rowheader")[0]).toHaveTextContent(/^1$/);
    expect(screen.getAllByRole("rowheader")[1]).toHaveTextContent(/^2$/);
    await user.click(screen.getByRole("button", { name: "Next" }));
    await screen.findByText("Rows 101–200 of 300");
    expect(screen.getAllByRole("rowheader")[0]).toHaveTextContent(/^101$/);
    // Neither sortable nor resizable: no button or separator for this column.
    const head = screen.getAllByRole("columnheader").find((h) => h.textContent === "N°")!;
    expect(head).toBeDefined();
    expect(within(head).queryByRole("button")).not.toBeInTheDocument();
    expect(within(head).queryByRole("separator")).not.toBeInTheDocument();
  });

  it("header: name then type, even long (full type in title)", async () => {
    const long = "timestamp(3) without time zone";
    mockApi(() => base({ columns: [{ name: "id", type: "integer", editable: true }, { name: "nom", type: "text", editable: true }, { name: "createdAt", type: long, editable: true }], rows: [["1", "a", "2026-06-05 22:07:23.763"]] }));
    renderGrid();
    const head = (await screen.findAllByRole("columnheader")).find((h) => within(h).queryByText("createdAt"));
    expect(head).toBeDefined();
    const name = within(head!).getByText("createdAt");
    const type = within(head!).getByText(long);
    expect(name).toHaveClass("font-medium", "truncate");
    expect(type).toHaveAttribute("title", long);
    // The name comes before the type.
    expect(name.compareDocumentPosition(type) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("numbers aligned right, NULL greyed", async () => {
    mockApi(() => base());
    renderGrid();
    const nul = await screen.findByText("NULL");
    expect(nul).toHaveAttribute("data-null", "true");
    expect(nul).toHaveClass("text-t3", "italic");
    const row1 = screen.getAllByRole("row")[1];
    expect(within(row1).getAllByRole("gridcell")[1]).toHaveClass("text-right"); // id integer
    expect(within(row1).getAllByRole("gridcell")[2]).not.toHaveClass("text-right"); // nom text
  });

  it("column menu: Sort ↓, Sort ↑, Filter on this column", async () => {
    const f = mockApi(() => base());
    const user = userEvent.setup();
    renderGrid();
    await screen.findByText("Alice");
    await user.click(screen.getByRole("button", { name: "Options for column nom" }));
    await user.click(screen.getByRole("menuitem", { name: "Sort ↓" }));
    await waitFor(() => expect(queries(f)).toHaveLength(2));
    expect(bodyOf(queries(f)[1]).sort).toEqual([{ column: "nom", desc: true }]);
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Options for column nom" }));
    await user.click(screen.getByRole("menuitem", { name: "Sort ↑" }));
    await waitFor(() => expect(queries(f)).toHaveLength(3));
    expect(bodyOf(queries(f)[2]).sort).toEqual([{ column: "nom", desc: false }]);
    await user.click(screen.getByRole("button", { name: "Options for column nom" }));
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Options for column nom" }));
    await user.click(screen.getByRole("menuitem", { name: "Filter on this column" }));
    const form = screen.getByRole("form", { name: "Filters" });
    expect(within(form).getByRole("combobox", { name: "Column of filter 1" })).toHaveValue("nom");
    expect(within(form).getByRole("textbox", { name: "Value of filter 1" })).toHaveFocus();
    expect(queries(f)).toHaveLength(3); // nothing sent before "Apply"
  });

  describe("foreign key", () => {
    const fkStructure = (fk: DbStructure["foreignKeys"]): DbStructure => ({
      ...structure,
      columns: [structure.columns[0], { ...structure.columns[0], name: "userId", default: null, nullable: true }],
      foreignKeys: fk,
    });
    const fkRows = (rows: (string | null)[][] = [["1", "u-4242"], ["2", null]], over: Partial<DbRowsResult> = {}) =>
      base({ columns: [{ name: "id", type: "integer", editable: true }, { name: "userId", type: "text", editable: true }], rows, ...over });
    const single = fkStructure([{ name: "fk_user", columns: ["userId"], refSchema: "public", refTable: "users", refColumns: ["id"] }]);

    it("arrow button for a value, absent for NULL", async () => {
      mockApi(() => fkRows(), undefined, single);
      renderGrid();
      await screen.findByText("u-4242");
      await waitFor(() => expect(screen.getAllByRole("button", { name: "Open the linked row in public.users" })).toHaveLength(1));
      const row2 = screen.getAllByRole("row")[2];
      expect(within(row2).queryByRole("button", { name: /Open the linked row/ })).not.toBeInTheDocument();
      expect(screen.getByRole("img", { name: "Foreign key to public.users(id)" })).toBeInTheDocument();
    });

    it("click: navigation to the target table, filter in the state, never in the URL", async () => {
      mockApi(() => fkRows(), undefined, single);
      const log: Location[] = [];
      const user = userEvent.setup();
      renderGrid({}, undefined, log);
      await user.click(await screen.findByRole("button", { name: "Open the linked row in public.users" }));
      const hop = log.find((l) => l.pathname === "/projects/pilote/tables/public/users");
      expect(hop).toBeDefined();
      expect(hop!.state).toEqual({ filter: { column: "id", op: "eq", value: "u-4242" } });
      for (const l of log) expect(`${l.pathname}${l.search}${l.hash}`).not.toContain("4242");
    });

    it("foreign key to another schema: encoded path", async () => {
      mockApi(() => fkRows(), undefined, fkStructure([{ name: "fk", columns: ["userId"], refSchema: "audit", refTable: "Order Items", refColumns: ["ref"] }]));
      const log: Location[] = [];
      const user = userEvent.setup();
      renderGrid({}, undefined, log);
      await user.click(await screen.findByRole("button", { name: "Open the linked row in audit.Order Items" }));
      const hop = log.find((l) => l.pathname.startsWith("/projects/pilote/tables/audit/"));
      expect(hop?.pathname).toBe("/projects/pilote/tables/audit/Order%20Items");
      expect(hop?.state).toEqual({ filter: { column: "ref", op: "eq", value: "u-4242" } });
    });

    it("composite key or truncated value: no button", async () => {
      const composite = fkStructure([{ name: "fk", columns: ["id", "userId"], refSchema: "public", refTable: "users", refColumns: ["a", "b"] }]);
      mockApi(() => fkRows(), undefined, composite);
      const { unmount } = renderGrid();
      await screen.findByText("u-4242");
      await waitFor(() => expect(screen.getAllByRole("img", { name: /Foreign key to public\.users/ })).toHaveLength(2));
      expect(screen.queryByRole("button", { name: /Open the linked row/ })).not.toBeInTheDocument();
      unmount();
      mockApi(() => fkRows([["1", "u-42"]], { truncated: [[false, true]] }), undefined, single);
      renderGrid();
      await screen.findByText("u-42…");
      await waitFor(() => expect(screen.getByRole("img", { name: "Foreign key to public.users(id)" })).toBeInTheDocument());
      expect(screen.queryByRole("button", { name: /Open the linked row/ })).not.toBeInTheDocument();
    });

    it("opening with state.filter: one filtered request, filter visible and removable, state cleaned", async () => {
      const f = mockApi(() => base());
      const log: Location[] = [];
      const user = userEvent.setup();
      renderGrid({}, { pathname: "/projects/pilote/tables/public/clients", state: { filter: { column: "id", op: "eq", value: "2" } } }, log);
      await screen.findByText("Alice");
      expect(queries(f)).toHaveLength(1);
      expect(bodyOf(queries(f)[0])).toEqual({ limit: 100, offset: 0, filters: [{ column: "id", op: "eq", value: "2" }] });
      // A reload does not reapply an invisible filter.
      await waitFor(() => expect(log[log.length - 1].state).toBeNull());
      expect(log[log.length - 1].pathname).toBe("/projects/pilote/tables/public/clients");
      expect(queries(f)).toHaveLength(1);
      await user.click(screen.getByRole("button", { name: "Filter (1)" }));
      expect(screen.getByRole("textbox", { name: "Value of filter 1" })).toHaveValue("2");
      await user.click(screen.getByRole("button", { name: "Remove filter 1" }));
      await user.click(screen.getByRole("button", { name: "Apply" }));
      await waitFor(() => expect(queries(f)).toHaveLength(2));
      expect(bodyOf(queries(f)[1])).toEqual({ limit: 100, offset: 0 });
    });

    it("malformed state: ignored", async () => {
      const f = mockApi(() => base());
      renderGrid({}, { pathname: "/projects/pilote/tables/public/clients", state: { filter: { column: "id", op: "drop", value: 1 } } });
      await screen.findByText("Alice");
      expect(bodyOf(queries(f)[0])).toEqual({ limit: 100, offset: 0 });
    });
  });

  describe("quick actions", () => {
    it("Save and new: two inserts in a row, panel open, fields cleared, focus on the first field", async () => {
      const onChange = vi.fn();
      const f = mockApi(() => base(), () => json({ row: ["3", "x", null] }));
      const user = userEvent.setup();
      renderGrid({ onChange });
      await openInsert(user);
      await user.type(screen.getByRole("textbox", { name: "Value of nom" }), "Bob");
      await user.click(screen.getByRole("button", { name: "Save and new" }));
      await waitFor(() => expect(writes(f)).toHaveLength(1));
      await waitFor(() => expect(screen.getByRole("textbox", { name: "Value of nom" })).toHaveValue(""));
      await waitFor(() => expect(screen.getByRole("textbox", { name: "Value of nom" })).toHaveFocus());
      await user.keyboard("Carol");
      await user.click(screen.getByRole("button", { name: "Save and new" }));
      await waitFor(() => expect(writes(f)).toHaveLength(2));
      expect(bodyOf(writes(f)[0] as unknown[]).values.nom).toBe("Bob");
      expect(bodyOf(writes(f)[1] as unknown[]).values.nom).toBe("Carol");
      expect(screen.getByRole("dialog", { name: "New row" })).toBeInTheDocument();
      await waitFor(() => expect(onChange).toHaveBeenCalledTimes(2));
    });

    it("error on insert: values kept, message in the panel", async () => {
      mockApi(() => base(), () => err(409, "constraint_violation", "duplicate key value violates unique constraint \"nom_unique\""));
      const user = userEvent.setup();
      renderGrid();
      await openInsert(user);
      await user.type(screen.getByRole("textbox", { name: "Value of nom" }), "Bob");
      await user.click(screen.getByRole("button", { name: "Save and new" }));
      const dlg = screen.getByRole("dialog", { name: "New row" });
      expect(await within(dlg).findByRole("alert")).toHaveTextContent("nom_unique");
      expect(screen.getByRole("textbox", { name: "Value of nom" })).toHaveValue("Bob");
    });

    it("a single insert at a time: buttons disabled while sending", async () => {
      let release: (r: Response) => void = () => {};
      const f = mockApi(() => base(), () => new Promise<Response>((res) => { release = res; }));
      const user = userEvent.setup();
      renderGrid();
      await openInsert(user);
      await user.click(screen.getByRole("button", { name: "Save" }));
      await waitFor(() => expect(screen.getByRole("button", { name: "Save" })).toBeDisabled());
      expect(screen.getByRole("button", { name: "Insert" })).toBeDisabled();
      await user.click(screen.getByRole("button", { name: "Save and new" }));
      expect(writes(f)).toHaveLength(1);
      release(json({ row: ["3", "", ""] }));
      await waitFor(() => expect(screen.queryByRole("dialog", { name: "New row" })).not.toBeInTheDocument());
    });

    it("⌘I and Ctrl+I from the grid open the panel; not from an input field", async () => {
      mockApi(() => base());
      const user = userEvent.setup();
      renderGrid();
      await openInsert(user);
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      await user.click(screen.getByText("Alice"));
      await user.keyboard("{Meta>}i{/Meta}");
      expect(await screen.findByRole("dialog", { name: "New row" })).toBeInTheDocument();
      await user.keyboard("{Escape}");
      expect(screen.queryByRole("dialog", { name: "New row" })).not.toBeInTheDocument();
      await user.click(screen.getByText("Alice"));
      await user.keyboard("{Control>}i{/Control}");
      expect(await screen.findByRole("dialog", { name: "New row" })).toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      // In a cell editor: nothing.
      await user.dblClick(screen.getByText("Alice"));
      await user.keyboard("{Control>}i{/Control}");
      expect(screen.queryByRole("dialog", { name: "New row" })).not.toBeInTheDocument();
    });

    it("⌘I: the browser's italic is avoided (preventDefault)", async () => {
      mockApi(() => base());
      const user = userEvent.setup();
      renderGrid();
      await openInsert(user);
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      const cell = screen.getByText("Alice");
      const ev = new KeyboardEvent("keydown", { key: "i", metaKey: true, bubbles: true, cancelable: true });
      cell.dispatchEvent(ev);
      expect(ev.defaultPrevented).toBe(true);
    });

    it("Duplicate: primary key set to default, other fields carried over", async () => {
      const f = mockApi(() => base(), () => json({ row: ["3", "Alice", null] }));
      const user = userEvent.setup();
      renderGrid();
      await openInsert(user);
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      // Nothing selected: the menu entry is inactive.
      await user.click(screen.getByRole("button", { name: "Insert" }));
      expect(screen.getByRole("menuitem", { name: "Duplicate the selected row" })).toBeDisabled();
      await user.keyboard("{Escape}");
      await user.click(screen.getByRole("checkbox", { name: "Select row 1" }));
      expect(screen.getByText("1 row selected")).toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "Duplicate" }));
      const dlg = await screen.findByRole("dialog", { name: "New row" });
      expect(within(within(dlg).getByRole("radiogroup", { name: "id" })).getByRole("radio", { name: "default" })).toBeChecked();
      expect(within(dlg).getByRole("textbox", { name: "Value of nom" })).toHaveValue("Alice");
      expect(within(within(dlg).getByRole("radiogroup", { name: "note" })).getByRole("radio", { name: "NULL" })).toBeChecked();
      await user.click(within(dlg).getByRole("button", { name: "Save" }));
      await waitFor(() => expect(writes(f)).toHaveLength(1));
      expect(bodyOf(writes(f)[0] as unknown[])).toEqual({ values: { id: { default: true }, nom: "Alice", note: null } });
    });

    it("Duplicate from the Insert menu, one row selected", async () => {
      mockApi(() => base());
      const user = userEvent.setup();
      renderGrid();
      await openInsert(user);
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      await user.click(screen.getByRole("checkbox", { name: "Select row 2" }));
      await user.click(screen.getByRole("button", { name: "Insert" }));
      await user.click(screen.getByRole("menuitem", { name: "Duplicate the selected row" }));
      expect(await screen.findByRole("textbox", { name: "Value of note" })).toHaveValue("x");
      expect(screen.getByRole("textbox", { name: "Value of nom" })).toHaveValue("");
      expect(within(screen.getByRole("radiogroup", { name: "nom" })).getByRole("radio", { name: "value" })).toBeChecked();
    });

    it("Duplicate a row with a truncated value: whole row read before prefilling", async () => {
      const f = mockApi(
        () => base({ rows: [["1", "start", null]], truncated: [[false, true, false]] }),
        (u, init) => {
          if (u.pathname.endsWith("/db/query")) {
            return json({ results: [{ command: "SET", rowsAffected: 0, columns: [], rows: [], truncated: false }, { command: "SELECT", rowsAffected: 1, columns: [], rows: [["1", "start and end", null]], truncated: false }], error: null, elapsedMs: 1, truncated: false });
          }
          return json({ row: JSON.parse(String(init.body)).values });
        },
      );
      const user = userEvent.setup();
      renderGrid();
      await screen.findByText("start…");
      await waitFor(() => expect(screen.getByRole("button", { name: "Insert" })).toBeEnabled());
      await user.click(screen.getByRole("checkbox", { name: "Select row 1" }));
      await user.click(screen.getByRole("button", { name: "Duplicate" }));
      expect(await screen.findByRole("textbox", { name: "Value of nom" })).toHaveValue("start and end");
      const reads = f.mock.calls.filter((c) => String(c[0]).endsWith("/db/query"));
      expect(reads).toHaveLength(1);
      expect(bodyOf(reads[0]).sql).toBe(`SET search_path = pg_catalog, pg_temp; SELECT CAST("id" AS text), CAST("nom" AS text), CAST("note" AS text) FROM "public"."clients" WHERE "id" = E'1' LIMIT 2`);
    });

    it("Copy as JSON: array of objects, text values, NULL → null", async () => {
      const writeText = vi.fn(async () => {});
      mockApi(() => base());
      const user = userEvent.setup();
      // After setup(): user-event installs its own clipboard.
      Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
      renderGrid();
      await screen.findByText("Alice");
      await user.click(screen.getByRole("checkbox", { name: "Select all" }));
      await user.click(screen.getByRole("button", { name: "Copy as JSON" }));
      await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
      expect(writeText.mock.calls[0]).toEqual([JSON.stringify([{ id: "1", nom: "Alice", note: null }, { id: "2", nom: "", note: "x" }], null, 2)]);
      expect(await screen.findByRole("status")).toHaveTextContent("JSON copied");
    });

    it("Export this page as CSV: <table>.csv file, no network request", async () => {
      const f = mockApi(() => base());
      const blobs: Blob[] = [];
      const names: string[] = [];
      vi.stubGlobal("URL", Object.assign(URL, { createObjectURL: (b: Blob) => { blobs.push(b); return "blob:x"; }, revokeObjectURL: () => {} }));
      const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) { names.push(this.download); });
      const user = userEvent.setup();
      renderGrid({ table: "Order Items" });
      await screen.findByText("Alice");
      await waitFor(() => expect(f.mock.calls.some((c) => String(c[0]).endsWith("/structure"))).toBe(true));
      const before = f.mock.calls.length;
      await user.click(screen.getByRole("button", { name: "Export this page as CSV" }));
      expect(f.mock.calls.length).toBe(before);
      expect(names).toEqual(["Order_Items.csv"]);
      // Blob.text() strips the BOM when decoding: we read the bytes.
      expect(new TextDecoder("utf-8", { ignoreBOM: true }).decode(await blobs[0].arrayBuffer())).toBe("\uFEFFid,nom,note\r\n1,Alice,\r\n2,\"\",x");
      click.mockRestore();
    });

    describe("input in progress in the panel", () => {
      const KEEP = "Finish or cancel this row before opening another.";
      async function dirtyPanel(user: User) {
        await openInsert(user);
        await user.type(screen.getByRole("textbox", { name: "Value of nom" }), "Bob");
      }
      const kept = async () => {
        const dlg = screen.getByRole("dialog", { name: "New row" });
        expect(await within(dlg).findByText(KEEP)).toBeInTheDocument();
        expect(within(dlg).getByRole("textbox", { name: "Value of nom" })).toHaveValue("Bob");
        expect(within(dlg).getByRole("textbox", { name: "Value of nom" })).toHaveFocus();
      };

      it("Space on a cell: panel kept, input kept, message, focus", async () => {
        mockApi(() => base());
        const user = userEvent.setup();
        renderGrid();
        await dirtyPanel(user);
        await user.click(screen.getByText("Alice"));
        await user.keyboard(" ");
        expect(screen.queryByRole("dialog", { name: "Row of clients" })).not.toBeInTheDocument();
        await kept();
      });

      it("⌘I: panel kept", async () => {
        mockApi(() => base());
        const user = userEvent.setup();
        renderGrid();
        await dirtyPanel(user);
        await user.click(screen.getByText("Alice"));
        await user.keyboard("{Meta>}i{/Meta}");
        await kept();
      });

      it("Duplicate: panel kept, no read started", async () => {
        const f = mockApi(() => base());
        const user = userEvent.setup();
        renderGrid();
        await dirtyPanel(user);
        await user.click(screen.getByRole("checkbox", { name: "Select row 1" }));
        await user.click(screen.getByRole("button", { name: "Duplicate" }));
        await kept();
        expect(screen.getByRole("textbox", { name: "Value of nom" })).not.toHaveValue("Alice");
        expect(f.mock.calls.filter((c) => String(c[0]).endsWith("/db/query"))).toHaveLength(0);
      });

      it("without input: the panel is replaced; input back to the starting state too", async () => {
        mockApi(() => base());
        const user = userEvent.setup();
        renderGrid();
        await openInsert(user);
        await user.click(screen.getByRole("button", { name: "Open row 1" }));
        expect(await screen.findByRole("dialog", { name: "Row of clients" })).toBeInTheDocument();
        expect(screen.queryByRole("dialog", { name: "New row" })).not.toBeInTheDocument();
        await user.click(screen.getByRole("button", { name: "Insert" }));
        await user.click(screen.getByRole("menuitem", { name: "New row" }));
        const nom = await screen.findByRole("textbox", { name: "Value of nom" });
        await user.type(nom, "B");
        await user.clear(nom);
        await user.click(screen.getByRole("button", { name: "Open row 2" }));
        expect(await screen.findByRole("dialog", { name: "Row of clients" })).toBeInTheDocument();
        expect(screen.queryByText(KEEP)).not.toBeInTheDocument();
      });
    });

    it("open a row (hover on the number): read panel", async () => {
      mockApi(() => base());
      const user = userEvent.setup();
      renderGrid();
      await screen.findByText("Alice");
      await user.click(screen.getByRole("button", { name: "Open row 2" }));
      const dlg = await screen.findByRole("dialog", { name: "Row of clients" });
      expect(within(dlg).getByRole("textbox", { name: "Value of note" })).toHaveValue("x");
      expect(within(dlg).getByRole("textbox", { name: "Value of note" })).toHaveAttribute("readonly");
      await user.keyboard("{Escape}");
      expect(screen.queryByRole("dialog", { name: "Row of clients" })).not.toBeInTheDocument();
    });

    // A read panel shows a row of the displayed result: a new
    // result (refresh, page, edit) would make it stale.
    it("read panel closed when a new result arrives", async () => {
      const f = mockApi(() => base());
      const user = userEvent.setup();
      renderGrid();
      await screen.findByText("Alice");
      await user.click(screen.getByRole("button", { name: "Open row 2" }));
      await screen.findByRole("dialog", { name: "Row of clients" });
      await user.click(screen.getByRole("button", { name: "Refresh" }));
      await waitFor(() => expect(queries(f)).toHaveLength(2));
      await waitFor(() => expect(screen.queryByRole("dialog", { name: "Row of clients" })).not.toBeInTheDocument());
    });

    it("read panel closed after a cell edit", async () => {
      const f = mockApi(() => base(), () => json({ row: ["1", "Alicia", null] }));
      const user = userEvent.setup();
      renderGrid();
      await screen.findByText("Alice");
      await user.click(screen.getByRole("button", { name: "Open row 1" }));
      const dlg = await screen.findByRole("dialog", { name: "Row of clients" });
      await user.dblClick(screen.getAllByText("Alice").find((el) => !dlg.contains(el))!);
      const input = screen.getAllByRole("textbox", { name: "Value of nom" }).find((el) => !dlg.contains(el))!;
      await user.clear(input);
      await user.type(input, "Alicia{Enter}");
      await waitFor(() => expect(writes(f)).toHaveLength(1));
      await waitFor(() => expect(screen.queryByRole("dialog", { name: "Row of clients" })).not.toBeInTheDocument());
    });

    it("insert panel kept when a new result arrives", async () => {
      const f = mockApi(() => base());
      const user = userEvent.setup();
      renderGrid();
      await openInsert(user);
      await user.type(screen.getByRole("textbox", { name: "Value of nom" }), "Bob");
      await user.click(screen.getByRole("button", { name: "Refresh" }));
      await waitFor(() => expect(queries(f)).toHaveLength(2));
      await screen.findByText("Alice");
      expect(screen.getByRole("dialog")).toBeInTheDocument();
      expect(screen.getByRole("textbox", { name: "Value of nom" })).toHaveValue("Bob");
    });
  });
});
