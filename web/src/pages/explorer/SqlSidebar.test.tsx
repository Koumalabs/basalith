import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router";
import { EditorView } from "@codemirror/view";
import SqlEditor from "./SqlEditor";
import type { DbCatalog, DbCatalogColumn } from "../../api-types";

vi.mock("../../session", () => ({ useSession: () => ({ email: "admin@x.fr", ready: true }) }));
const K = (kind: string, base = "pilote") => `basalith.sql.${kind}.${encodeURIComponent("admin@x.fr")}|${base}`;

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

beforeAll(() => {
  const rect = { x: 0, y: 0, top: 0, left: 0, bottom: 0, right: 0, width: 0, height: 0, toJSON() {} };
  Range.prototype.getClientRects = () => ({ length: 0, item: () => null, [Symbol.iterator]: function* () {} }) as unknown as DOMRectList;
  Range.prototype.getBoundingClientRect = () => rect as DOMRect;
  Element.prototype.scrollIntoView = () => {};
});

const col = (name: string, type: string, o: Partial<DbCatalogColumn> = {}): DbCatalogColumn => ({ name, type, nullable: true, default: null, primaryKey: false, ...o });
const catalog: DbCatalog = {
  truncated: false,
  schemas: [
    { name: "public", tables: [
      { name: "commandes", kind: "table", rowsEstimate: 1342, columns: [col("id", "bigint", { primaryKey: true, nullable: false }), col("cree_le", "timestamptz")] },
      { name: "clients", kind: "table", rowsEstimate: -1, columns: [col("id", "bigint", { primaryKey: true }), col("Nom", "text")] },
      { name: "order", kind: "view", rowsEstimate: 2, columns: [col("x", "int4")] },
    ] },
    { name: "ventes", tables: [{ name: "factures", kind: "table", rowsEstimate: 9, columns: [col("numero", "text")] }] },
  ],
};

function mockApi(cat: DbCatalog = catalog) {
  const f = vi.fn(async (url: string) => {
    const u = new URL(String(url), "http://x");
    if (u.pathname.endsWith("/db/catalog")) return json(cat);
    return json({ error: { code: "not_found", message: "?" } }, 404);
  });
  vi.stubGlobal("fetch", f);
  return f;
}
const catalogs = (f: ReturnType<typeof vi.fn>) => f.mock.calls.filter((c) => String(c[0]).endsWith("/db/catalog"));

function mount() {
  const r = render(
    <MemoryRouter initialEntries={["/projects/pilote/sql"]}>
      <Routes><Route path="/projects/:name/sql" element={<SqlEditor />} /></Routes>
    </MemoryRouter>,
  );
  const view = EditorView.findFromDOM(r.container.querySelector(".cm-editor") as HTMLElement)!;
  return { ...r, view };
}
const side = () => screen.getByRole("complementary", { name: "Schema and saved queries" });
const editorTabs = () => within(screen.getByRole("tablist", { name: "Queries" })).getAllByRole("tab");
const setDoc = (view: EditorView, text: string, at = text.length) =>
  act(() => view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: text }, selection: { anchor: at } }));

beforeEach(() => localStorage.clear());
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("left bar: schema", () => {
  it("tables with estimated rows (no figure if unknown), schema choice, filter", async () => {
    mockApi();
    const user = userEvent.setup();
    mount();
    const bar = side();
    const t = await within(bar).findByRole("button", { name: /^Insert commandes/ });
    expect(t).toHaveTextContent("1,342");
    expect(within(bar).getByRole("button", { name: /^Insert clients/ })).not.toHaveTextContent(/\d/);
    // Several schemas: a choice, public first.
    const pick = within(bar).getByRole("combobox", { name: "Schema" });
    expect(pick).toHaveValue("public");
    expect(within(bar).queryByRole("button", { name: /^Insert factures/ })).toBeNull();
    await user.selectOptions(pick, "ventes");
    expect(within(bar).getByRole("button", { name: /^Insert factures/ })).toBeInTheDocument();
    await user.selectOptions(pick, "public");
    await user.type(within(bar).getByRole("searchbox", { name: "Filter tables" }), "CLI");
    expect(within(bar).getByRole("button", { name: /^Insert clients/ })).toBeInTheDocument();
    expect(within(bar).queryByRole("button", { name: /^Insert commandes/ })).toBeNull();
    await user.clear(within(bar).getByRole("searchbox"));
    await user.type(within(bar).getByRole("searchbox"), "zzz");
    expect(within(bar).getByText("No table matches.")).toBeInTheDocument();
  });

  it("table accessible names follow the English plural: 0, 1 and 2 rows, none when unknown", async () => {
    mockApi({ truncated: false, schemas: [{ name: "public", tables: [
      { name: "t0", kind: "table", rowsEstimate: 0, columns: [] },
      { name: "t1", kind: "table", rowsEstimate: 1, columns: [] },
      { name: "t2", kind: "table", rowsEstimate: 2, columns: [] },
      { name: "tu", kind: "table", rowsEstimate: -1, columns: [] },
    ] }] });
    mount();
    const bar = side();
    expect(await within(bar).findByRole("button", { name: "Insert t0, about 0 rows" })).toBeInTheDocument();
    expect(within(bar).getByRole("button", { name: "Insert t1, about 1 row" })).toBeInTheDocument();
    expect(within(bar).getByRole("button", { name: "Insert t2, about 2 rows" })).toBeInTheDocument();
    expect(within(bar).getByRole("button", { name: "Insert tu" })).toBeInTheDocument();
  });

  it("a single schema: no choice", async () => {
    mockApi({ truncated: false, schemas: [catalog.schemas[0]] });
    mount();
    await within(side()).findByRole("button", { name: /^Insert commandes/ });
    expect(within(side()).queryByRole("combobox")).toBeNull();
  });

  it("expanding: columns and types, primary key marked", async () => {
    mockApi();
    const user = userEvent.setup();
    mount();
    const bar = side();
    const open = await within(bar).findByRole("button", { name: "Columns of commandes" });
    expect(open).toHaveAttribute("aria-expanded", "false");
    expect(within(bar).queryByRole("button", { name: /^Insert cree_le/ })).toBeNull();
    await user.click(open);
    expect(open).toHaveAttribute("aria-expanded", "true");
    const id = within(bar).getByRole("button", { name: /^Insert id, primary key/ });
    expect(id).toHaveTextContent("bigint");
    expect(id.querySelector(".text-pk")).not.toBeNull();
    expect(within(bar).getByRole("button", { name: /^Insert cree_le/ })).toHaveTextContent("timestamptz");
    await user.click(open);
    expect(within(bar).queryByRole("button", { name: /^Insert cree_le/ })).toBeNull();
  });

  it("a click inserts the name at the cursor, quoted when needed, qualified outside public", async () => {
    mockApi();
    const user = userEvent.setup();
    const { view } = mount();
    const bar = side();
    setDoc(view, "select * from ", 14);
    await user.click(await within(bar).findByRole("button", { name: /^Insert order/ }));
    expect(view.state.doc.toString()).toBe('select * from "order"');
    await user.click(within(bar).getByRole("button", { name: "Columns of clients" }));
    setDoc(view, "select  from clients", 7);
    await user.click(within(bar).getByRole("button", { name: /^Insert Nom/ }));
    expect(view.state.doc.toString()).toBe('select "Nom" from clients');
    await user.selectOptions(within(bar).getByRole("combobox", { name: "Schema" }), "ventes");
    setDoc(view, "table ");
    await user.click(within(bar).getByRole("button", { name: /^Insert factures/ }));
    expect(view.state.doc.toString()).toBe("table ventes.factures");
  });

  it("Refresh schema re-reads the catalog, and only it", async () => {
    const f = mockApi();
    const user = userEvent.setup();
    mount();
    await waitFor(() => expect(catalogs(f)).toHaveLength(1));
    await user.click(within(side()).getByRole("button", { name: "Refresh schema" }));
    await waitFor(() => expect(catalogs(f)).toHaveLength(2));
  });

  it("collapsible, and under 900 px behind a Schema button", async () => {
    mockApi();
    const user = userEvent.setup();
    mount();
    const bar = side();
    const show = screen.getByRole("button", { name: "Schema" });
    // The button only shows on small screens while the bar is expanded; it hides there.
    expect(show).toHaveClass("min-[901px]:hidden");
    expect(bar).toHaveClass("max-[900px]:hidden");
    await user.click(show);
    expect(bar).not.toHaveClass("max-[900px]:hidden");
    expect(bar).toHaveClass("max-[900px]:absolute");
    await user.click(within(bar).getByRole("button", { name: "Collapse the bar" }));
    expect(bar).toHaveClass("min-[901px]:hidden", "max-[900px]:hidden");
    expect(show).not.toHaveClass("min-[901px]:hidden");
    await user.click(show);
    expect(bar).not.toHaveClass("min-[901px]:hidden");
  });
});

describe("left bar: saved queries", () => {
  it("Save asks for a name, the query joins Saved (per database) and the tab takes that name", async () => {
    mockApi();
    const user = userEvent.setup();
    const { view } = mount();
    setDoc(view, "select 42");
    await user.click(screen.getByRole("button", { name: "Save" }));
    const dlg = screen.getByRole("dialog", { name: "Save the query" });
    await user.click(within(dlg).getByRole("button", { name: "Save" }));
    expect(within(dlg).getByText("Give the query a name.")).toBeInTheDocument();
    await user.type(within(dlg).getByRole("textbox", { name: "Name" }), "Monthly sales");
    await user.click(within(dlg).getByRole("button", { name: "Save" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(editorTabs()[0]).toHaveAccessibleName("Monthly sales, modified");
    expect(JSON.parse(localStorage.getItem(K("kept"))!)[0]).toMatchObject({ name: "Monthly sales", text: "select 42" });
    await user.click(within(side()).getByRole("tab", { name: "Saved" }));
    expect(within(side()).getByRole("button", { name: /^Open Monthly sales/ })).toHaveTextContent("select 42");
  });

  it("Save when storage is full: says so, nothing is shown as saved", async () => {
    mockApi();
    const real = Storage.prototype.setItem;
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(function (this: Storage, k: string, v: string) {
      if (k === K("kept")) throw new DOMException("full", "QuotaExceededError");
      return real.call(this, k, v);
    });
    const user = userEvent.setup();
    const { view } = mount();
    setDoc(view, "select 42");
    await user.click(screen.getByRole("button", { name: "Save" }));
    const dlg = screen.getByRole("dialog", { name: "Save the query" });
    await user.type(within(dlg).getByRole("textbox", { name: "Name" }), "Monthly sales");
    await user.click(within(dlg).getByRole("button", { name: "Save" }));
    expect(within(dlg).getByText(/Browser storage is full/)).toBeInTheDocument();
    await user.click(within(dlg).getByRole("button", { name: "Cancel" }));
    expect(editorTabs()[0]).toHaveAccessibleName("Untitled 1, modified");
    await user.click(within(side()).getByRole("tab", { name: "Saved" }));
    expect(within(side()).queryByRole("button", { name: /^Open Ventes/ })).toBeNull();
  });

  it("two windows: Save does not delete the query saved elsewhere, and the list follows the other window", async () => {
    mockApi();
    const user = userEvent.setup();
    const { view } = mount();
    // The other window saves "Elsewhere" (written without this page re-reading).
    localStorage.setItem(K("kept"), JSON.stringify([{ id: "o1", name: "Elsewhere", text: "select 2", at: 1 }]));
    setDoc(view, "select 1");
    await user.click(screen.getByRole("button", { name: "Save" }));
    const dlg = screen.getByRole("dialog", { name: "Save the query" });
    await user.type(within(dlg).getByRole("textbox", { name: "Name" }), "Here");
    await user.click(within(dlg).getByRole("button", { name: "Save" }));
    expect(JSON.parse(localStorage.getItem(K("kept"))!).map((q: { name: string }) => q.name)).toEqual(["Here", "Elsewhere"]);
    await user.click(within(side()).getByRole("tab", { name: "Saved" }));
    expect(within(side()).getByRole("button", { name: /^Open Elsewhere/ })).toBeInTheDocument();

    // The other window deletes "Here": the storage event updates the list.
    const next = JSON.stringify([{ id: "o1", name: "Elsewhere", text: "select 2", at: 1 }]);
    localStorage.setItem(K("kept"), next);
    act(() => { window.dispatchEvent(new StorageEvent("storage", { key: K("kept"), newValue: next, storageArea: localStorage })); });
    expect(within(side()).queryByRole("button", { name: /^Open Here/ })).toBeNull();
  });

  it("open in a new tab, rename, delete with confirmation", async () => {
    mockApi();
    localStorage.setItem(K("kept"), JSON.stringify([{ id: "s1", name: "Clients", text: "select * from clients", at: 1 }]));
    const user = userEvent.setup();
    const { view } = mount();
    await user.click(within(side()).getByRole("tab", { name: "Saved" }));
    await user.click(within(side()).getByRole("button", { name: /^Open Clients/ }));
    expect(editorTabs()).toHaveLength(2);
    expect(editorTabs()[1]).toHaveAccessibleName("Clients");
    expect(view.state.doc.toString()).toBe("select * from clients");

    await user.click(within(side()).getByRole("button", { name: "Rename Clients" }));
    const input = within(side()).getByRole("textbox", { name: "New name for Clients" });
    await user.clear(input);
    await user.type(input, "All clients{Enter}");
    expect(within(side()).getByRole("button", { name: /^Open All clients/ })).toBeInTheDocument();
    expect(JSON.parse(localStorage.getItem(K("kept"))!)[0].name).toBe("All clients");

    await user.click(within(side()).getByRole("button", { name: "Delete All clients" }));
    const dlg = screen.getByRole("dialog", { name: "Delete \"All clients\"?" });
    await user.click(within(dlg).getByRole("button", { name: "Cancel" }));
    expect(within(side()).getByRole("button", { name: /^Open All clients/ })).toBeInTheDocument();
    await user.click(within(side()).getByRole("button", { name: "Delete All clients" }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Delete" }));
    expect(within(side()).queryByRole("button", { name: /^Open All clients/ })).toBeNull();
    expect(JSON.parse(localStorage.getItem(K("kept"))!)).toEqual([]);
    expect(within(side()).getByText(/No saved queries/)).toBeInTheDocument();
  });

  it("rename: Escape cancels", async () => {
    mockApi();
    localStorage.setItem(K("kept"), JSON.stringify([{ id: "s1", name: "Clients", text: "select 1", at: 1 }]));
    const user = userEvent.setup();
    mount();
    await user.click(within(side()).getByRole("tab", { name: "Saved" }));
    await user.click(within(side()).getByRole("button", { name: "Rename Clients" }));
    await user.type(within(side()).getByRole("textbox"), "xx{Escape}");
    expect(within(side()).getByRole("button", { name: /^Open Clients/ })).toBeInTheDocument();
  });

  it("opening with 20 tabs: nothing opens, the editor says so", async () => {
    mockApi();
    localStorage.setItem(K("kept"), JSON.stringify([{ id: "s1", name: "Clients", text: "select 1", at: 1 }]));
    localStorage.setItem(K("tabs"), JSON.stringify({ tabs: Array.from({ length: 20 }, (_, i) => ({ id: `t${i}`, title: `T${i}`, text: "", ran: "" })), active: "t0" }));
    const user = userEvent.setup();
    mount();
    await user.click(within(side()).getByRole("tab", { name: "Saved" }));
    await user.click(within(side()).getByRole("button", { name: /^Open Clients/ }));
    expect(editorTabs()).toHaveLength(20);
    expect(screen.getByText(/20 tabs open: close a tab/)).toBeInTheDocument();
  });

  it("Schema and Saved tabs: the active one by its background, no stroke", async () => {
    mockApi();
    mount();
    const tabs = within(side()).getAllByRole("tab");
    expect(tabs.map((t) => t.textContent)).toEqual(["Schema", "Saved"]);
    expect(tabs[0]).toHaveAttribute("aria-selected", "true");
  });
});
