import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { editorState } from "../structure/openInEditor";
import { EditorView } from "@codemirror/view";
import SqlEditor from "./SqlEditor";
import { legacyClasses } from "../../testkit/legacy";
import { strokeOffenders } from "../../ui/guards";
import { ServerInfoContext } from "../../layout/serverInfo";
import type { ServerInfo } from "../../api-types";
import { EDITOR_FOCUS_CLASS } from "./SqlEditor";

vi.mock("../../session", () => ({ useSession: () => ({ email: "admin@x.fr", ready: true }) }));
const K = (kind: string) => `basalith.sql.${kind}.${encodeURIComponent("admin@x.fr")}|pilote`;
import { api } from "../../api";
import { clearSqlStorage } from "./history";
import type { DbCatalog, DbRunResult } from "../../api-types";

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

// jsdom does no layout: CodeMirror needs empty rectangles.
beforeAll(() => {
  const rect = { x: 0, y: 0, top: 0, left: 0, bottom: 0, right: 0, width: 0, height: 0, toJSON() {} };
  Range.prototype.getClientRects = () => ({ length: 0, item: () => null, [Symbol.iterator]: function* () {} }) as unknown as DOMRectList;
  Range.prototype.getBoundingClientRect = () => rect as DOMRect;
  Element.prototype.scrollIntoView = () => {};
});

const catalog: DbCatalog = {
  schemas: [{ name: "public", tables: [{ name: "clients", kind: "table", rowsEstimate: 5, columns: [
    { name: "id", type: "integer", nullable: false, default: null, primaryKey: true },
    { name: "prénom", type: "text", nullable: true, default: null, primaryKey: false },
  ] }] }],
  truncated: false,
};
const ok = (over: Partial<DbRunResult> = {}): DbRunResult => ({
  results: [{ command: "SELECT", rowsAffected: 1, columns: [{ name: "x", type: "int4" }], rows: [["1"]], truncated: false }],
  error: null,
  elapsedMs: 3,
  truncated: false,
  ...over,
});

type Query = (body: { sql: string }, init: RequestInit) => Response | Promise<Response>;
function mockApi(query: Query = () => json(ok())) {
  const f = vi.fn(async (url: string, init: RequestInit = {}) => {
    const u = new URL(String(url), "http://x");
    if (u.pathname.endsWith("/db/catalog")) return json(catalog);
    if (u.pathname.endsWith("/db/query")) return query(JSON.parse(String(init.body)), init);
    return json({ error: { code: "not_found", message: "?" } }, 404);
  });
  vi.stubGlobal("fetch", f);
  return f;
}
const queries = (f: ReturnType<typeof vi.fn>) => f.mock.calls.filter((c) => String(c[0]).endsWith("/db/query"));
const catalogs = (f: ReturnType<typeof vi.fn>) => f.mock.calls.filter((c) => String(c[0]).endsWith("/db/catalog"));

function mount(server: Partial<ServerInfo> | null = null) {
  const r = render(
    <ServerInfoContext.Provider value={server as ServerInfo | null}>
      <MemoryRouter initialEntries={["/projects/pilote/sql"]}>
        <Routes><Route path="/projects/:name/sql" element={<SqlEditor />} /></Routes>
      </MemoryRouter>
    </ServerInfoContext.Provider>,
  );
  const dom = r.container.querySelector(".cm-editor") as HTMLElement;
  const view = EditorView.findFromDOM(dom)!;
  return { ...r, view, content: dom.querySelector(".cm-content") as HTMLElement };
}
const saved = () => JSON.parse(localStorage.getItem(K("tabs")) ?? "null");
const status = () => screen.getByRole("contentinfo", { name: "Status bar" });
const editorTabs = () => within(screen.getByRole("tablist", { name: "Queries" })).getAllByRole("tab");
const setDoc = (view: EditorView, text: string, sel?: [number, number]) =>
  act(() => view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: text }, selection: sel ? { anchor: sel[0], head: sel[1] } : undefined }));

beforeEach(() => localStorage.clear());
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("SqlEditor", () => {
  it("⌘Enter sends the text", async () => {
    const f = mockApi();
    const user = userEvent.setup();
    const { view, content } = mount();
    await waitFor(() => expect(catalogs(f)).toHaveLength(1));
    setDoc(view, "select 1");
    act(() => content.focus());
    await user.keyboard("{Control>}{Enter}{/Control}");
    await waitFor(() => expect(queries(f)).toHaveLength(1));
    expect(JSON.parse(String(queries(f)[0][1].body))).toEqual({ sql: "select 1" });
    expect(queries(f)[0][1].method).toBe("POST");
    expect(await within(status()).findByText("Executed")).toBeInTheDocument();
    // The executed text goes into the history, and the tab is kept.
    expect(JSON.parse(localStorage.getItem(K("history"))!)[0]).toMatchObject({ sql: "select 1", ok: true });
    // Tabs are written after a short delay, not on every keystroke.
    await waitFor(() => expect(saved().tabs[0].text).toBe("select 1"), { timeout: 2000 });
  });

  it("tab writing is deferred by 500 ms", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      mockApi();
      const { view } = mount();
      setDoc(view, "select 7");
      expect(saved().tabs[0].text).toBe("");
      act(() => { vi.advanceTimersByTime(499); });
      expect(saved().tabs[0].text).toBe("");
      act(() => { vi.advanceTimersByTime(2); });
      expect(saved().tabs[0].text).toBe("select 7");
    } finally {
      vi.useRealTimers();
    }
  });

  it("CodeMirror receives the CSP nonce from the page meta", () => {
    const meta = document.createElement("meta");
    meta.name = "csp-nonce";
    meta.content = "abc123nonce";
    document.head.appendChild(meta);
    try {
      mockApi();
      const { view } = mount();
      expect(view.state.facet(EditorView.cspNonce)).toBe("abc123nonce");
      expect(document.head.querySelector("style[nonce='abc123nonce']")).not.toBeNull();
    } finally {
      meta.remove();
    }
  });

  it("selection only", async () => {
    const f = mockApi();
    const user = userEvent.setup();
    const { view } = mount();
    expect(screen.getByRole("button", { name: "Run" })).toBeInTheDocument();
    setDoc(view, "select 1;\nselect 2;", [10, 18]);
    const btn = await screen.findByRole("button", { name: "Run selection" });
    await user.click(btn);
    await waitFor(() => expect(queries(f)).toHaveLength(1));
    expect(JSON.parse(String(queries(f)[0][1].body))).toEqual({ sql: "select 2" });
  });

  it("Stop abandons the query", async () => {
    let signal: AbortSignal | undefined;
    const f = mockApi((_b, init) => {
      signal = init.signal as AbortSignal;
      return new Promise<Response>((_res, rej) => {
        signal!.addEventListener("abort", () => rej(new DOMException("aborted", "AbortError")));
      });
    });
    const user = userEvent.setup();
    const { view } = mount();
    setDoc(view, "select pg_sleep(600)");
    await user.click(screen.getByRole("button", { name: "Run" }));
    const stop = await screen.findByRole("button", { name: "Stop" });
    expect(signal?.aborted).toBe(false);
    await user.click(stop);
    expect(signal?.aborted).toBe(true);
    expect(await screen.findByText("Query stopped.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Run" })).toBeEnabled();
    expect(screen.getByText(/Nothing was committed/)).toBeInTheDocument();
    expect(queries(f)).toHaveLength(1);
  });

  it("error: line underlined and cursor placed", async () => {
    // Line 2: an emoji (1 code point, 2 UTF-16 units) precedes "foo".
    const text = "select 1;\nselect '😀', foo from t";
    const col = Array.from("select '😀', ").length + 1;
    mockApi(() => json(ok({
      results: [],
      error: { code: "42703", message: "column \"foo\" does not exist", hint: "Check the name.", detail: "detail", line: 2, column: col },
    })));
    const user = userEvent.setup();
    const { view, container } = mount();
    setDoc(view, text);
    await user.click(screen.getByRole("button", { name: "Run" }));
    expect(await screen.findByText("column \"foo\" does not exist")).toBeInTheDocument();
    expect(screen.getByText(/Check the name/)).toBeInTheDocument();
    expect(screen.getByText(/detail/)).toBeInTheDocument();
    expect(screen.getByText(/Nothing was committed/)).toBeInTheDocument();

    const marked = container.querySelectorAll(".sql-errline");
    expect(marked).toHaveLength(1);
    expect(marked[0].textContent).toBe("select '😀', foo from t");
    const head = view.state.selection.main.head;
    expect(text.slice(head, head + 3)).toBe("foo");
    expect(JSON.parse(localStorage.getItem(K("history"))!)[0].ok).toBe(false);

    // Changing the text clears the underline.
    setDoc(view, "select 1");
    expect(container.querySelectorAll(".sql-errline")).toHaveLength(0);
  });

  it("board: error in a red box, run as primary, no class from styles.css", async () => {
    localStorage.setItem(K("history"), JSON.stringify([{ sql: "select 42", at: 1, ok: true }]));
    mockApi(() => json(ok({ results: [], error: { code: "42P01", message: "relation \"order\" does not exist", line: 1, column: 15 } })));
    const user = userEvent.setup();
    const { view, container } = mount();
    setDoc(view, "select * from order");
    const run = screen.getByRole("button", { name: "Run" });
    expect(run).toHaveClass("bg-brand-solid");
    expect(run).toHaveAttribute("aria-keyshortcuts", "Control+Enter Meta+Enter");
    await user.click(run);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveClass("bg-err-soft");
    expect(alert).toHaveTextContent("relation \"order\" does not exist");
    expect(alert).toHaveTextContent("SQLSTATE 42P01");
    expect(await legacyClasses(container)).toEqual([]);
    // The editor fills its area with no frame; focus reads as the focus ring, from a single source.
    const frame = container.querySelector(".cm-editor")!.parentElement!;
    expect(frame).toHaveClass(...EDITOR_FOCUS_CLASS.split(" "));
    // The message is in the bottom pane, the status bar says "Error".
    expect(within(status()).getByText("Error")).toBeInTheDocument();
  });

  it("error in a selection: the position counts from the selection", async () => {
    const text = "select 1;\nselect 😀, foo";
    const from = text.indexOf("select 😀");
    mockApi(() => json(ok({ results: [], error: { code: "42703", message: "boom", line: 1, column: Array.from("select 😀, ").length + 1 } })));
    const user = userEvent.setup();
    const { view, container } = mount();
    setDoc(view, text, [from, text.length]);
    await user.click(await screen.findByRole("button", { name: "Run selection" }));
    await screen.findByText("boom");
    const head = view.state.selection.main.head;
    expect(text.slice(head)).toBe("foo");
    expect(container.querySelector(".sql-errline")?.textContent).toBe("select 😀, foo");
  });

  it("explicit COMMIT: does not promise that nothing is saved", async () => {
    mockApi(() => json(ok({ results: [], error: { code: "23505", message: "doublon" } })));
    const user = userEvent.setup();
    const { view } = mount();
    setDoc(view, "begin; insert into t values (1); commit; insert into t values (1);");
    await user.click(screen.getByRole("button", { name: "Run" }));
    await screen.findByText("doublon");
    expect(screen.queryByText(/Nothing was committed/)).toBeNull();
    expect(screen.getByText(/COMMIT/)).toBeInTheDocument();
  });

  it("a 401 on the run leaves no basalith.sql.* key", async () => {
    mockApi(() => json({ error: { code: "unauthorized", message: "Sign-in required." } }, 401));
    // Like the real session: a 401 wipes the SQL storage.
    api.onUnauthorized(() => clearSqlStorage());
    try {
      const user = userEvent.setup();
      const { view } = mount();
      setDoc(view, "select 1"); // draft pending (500 ms)
      await user.click(screen.getByRole("button", { name: "Run" }));
      await waitFor(() => expect(screen.getByRole("button", { name: "Run" })).toBeEnabled());
      await new Promise((r) => setTimeout(r, 700)); // the draft delay passes
      const keys = Object.keys(localStorage).filter((k) => k.startsWith("basalith.sql."));
      expect(keys).toEqual([]);
    } finally {
      api.onUnauthorized(null);
    }
  });

  it("pending tabs are written when the page closes, except after a wipe", () => {
    mockApi();
    const { view } = mount();
    setDoc(view, "select 5");
    expect(saved().tabs[0].text).toBe("");
    act(() => { window.dispatchEvent(new Event("pagehide")); });
    expect(saved().tabs[0].text).toBe("select 5");

    clearSqlStorage();
    setDoc(view, "select 6");
    act(() => { window.dispatchEvent(new Event("pagehide")); });
    expect(localStorage.getItem(K("tabs"))).toBeNull();
  });

  it("sign-out in another window: neither the deferred write nor the close puts the SQL back", async () => {
    mockApi();
    const { view } = mount();
    setDoc(view, "select secret");
    // The other window wipes everything then sets its sign-out key.
    localStorage.clear();
    act(() => { window.dispatchEvent(new StorageEvent("storage", { key: "basalith.logout", newValue: "1", storageArea: localStorage })); });
    await act(() => new Promise((r) => setTimeout(r, 700)));
    act(() => { window.dispatchEvent(new Event("pagehide")); });
    expect(Object.keys(localStorage).filter((k) => k.startsWith("basalith.sql."))).toEqual([]);
  });

  it("two windows: tabs are merged by id, not overwritten", async () => {
    localStorage.setItem(K("tabs"), JSON.stringify({ tabs: [{ id: "a", title: "A", text: "select 'a'", ran: "" }, { id: "b", title: "B", text: "select 'b'", ran: "" }], active: "a" }));
    mockApi();
    const user = userEvent.setup();
    const { view } = mount();
    // The other window changes B and opens C; this page receives the storage event.
    const other = JSON.stringify({ tabs: [{ id: "a", title: "A", text: "select 'a'", ran: "" }, { id: "b", title: "B", text: "select 'b2'", ran: "" }, { id: "c", title: "C", text: "select 'c'", ran: "" }], active: "c" });
    localStorage.setItem(K("tabs"), other);
    act(() => { window.dispatchEvent(new StorageEvent("storage", { key: K("tabs"), newValue: other, storageArea: localStorage })); });
    expect(editorTabs().map((t) => t.textContent?.split(",")[0].trim())).toEqual(["A", "B", "C"]);
    expect(view.state.doc.toString()).toBe("select 'a'");

    // Then it changes A without warning (no event): this page types in A and writes.
    localStorage.setItem(K("tabs"), JSON.stringify({ tabs: [...JSON.parse(other).tabs, { id: "d", title: "D", text: "select 'd'", ran: "" }], active: "d" }));
    setDoc(view, "select 'a ici'");
    await user.click(screen.getByRole("button", { name: "New tab" }));
    const back = saved();
    // A keeps the text from here, B the one from elsewhere, D (opened elsewhere) is not lost.
    // Those from here first (the new tab included), then those opened elsewhere.
    expect(back.tabs.map((t: { id: string }) => t.id)).toEqual(["a", "b", "c", back.active, "d"]);
    expect(back.tabs[0].text).toBe("select 'a ici'");
    expect(back.tabs[1].text).toBe("select 'b2'");
    expect(back.tabs).toHaveLength(5);

    // A tab not touched here takes the text that came from elsewhere, editor included.
    await user.click(editorTabs()[1]);
    expect(view.state.doc.toString()).toBe("select 'b2'");
  });

  it("the faulty line keeps its background when the cursor is on it", async () => {
    mockApi(() => json(ok({ results: [], error: { code: "42601", message: "syntax error", line: 1, column: 2 } })));
    const user = userEvent.setup();
    const { view } = mount();
    setDoc(view, "selec t");
    await user.click(screen.getByRole("button", { name: "Run" }));
    await screen.findByText("syntax error");
    const css = [...document.querySelectorAll("style")].map((s) => s.textContent).join("\n");
    expect(css).toMatch(/\.cm-activeLine\.sql-errline\s*\{[^}]*var\(--color-err-soft\)/);
  });

  it("autocomplete help line: under the list, not beside it", () => {
    mockApi();
    mount();
    const css = [...document.querySelectorAll("style")].map((s) => s.textContent).join("\n");
    expect(css).toMatch(/\.cm-tooltip\.cm-completionInfo\.sql-ac-doc\s*\{[^}]*top:\s*100%/);
  });

  it("a stopped query is classed as Stopped in the history", async () => {
    mockApi((_b, init) => new Promise<Response>((_res, rej) => {
      (init.signal as AbortSignal).addEventListener("abort", () => rej(new DOMException("aborted", "AbortError")));
    }));
    const user = userEvent.setup();
    const { view } = mount();
    setDoc(view, "select pg_sleep(600)");
    await user.click(screen.getByRole("button", { name: "Run" }));
    await user.click(await screen.findByRole("button", { name: "Stop" }));
    expect(await screen.findByText("Stopped")).toBeInTheDocument();
    expect(screen.queryByText("Error")).toBeNull();
  });

  it("catalog read only once", async () => {
    const f = mockApi();
    const user = userEvent.setup();
    const { view } = mount();
    await waitFor(() => expect(catalogs(f)).toHaveLength(1));
    // Typing, running: no extra read.
    await user.click(view.contentDOM);
    await user.keyboard("select");
    await user.click(screen.getByRole("button", { name: "Run" }));
    await within(status()).findByText("Executed");
    expect(catalogs(f)).toHaveLength(1);
    await user.click(screen.getByRole("button", { name: "Refresh schema" }));
    await waitFor(() => expect(catalogs(f)).toHaveLength(2));
  });

  it("history: a click reloads the query, clearing empties it", async () => {
    localStorage.setItem(K("history"), JSON.stringify([{ sql: "select 42", at: 1, ok: true }, { sql: "selec", at: 0, ok: false }]));
    mockApi();
    const user = userEvent.setup();
    const { view } = mount();
    await user.click(screen.getByRole("tab", { name: "History" }));
    await user.click(screen.getByRole("button", { name: /select 42/ }));
    expect(view.state.doc.toString()).toBe("select 42");
    // Put back in the current tab: no extra tab.
    expect(editorTabs()).toHaveLength(1);
    await user.click(screen.getByRole("button", { name: "Clear history" }));
    expect(screen.queryByRole("button", { name: /select 42/ })).toBeNull();
    expect(localStorage.getItem(K("history"))).toBeNull();
  });

  it("picks up the old draft in the first tab and flags a destructive action", async () => {
    localStorage.setItem(K("draft"), "select 1");
    mockApi();
    const { view } = mount();
    expect(view.state.doc.toString()).toBe("select 1");
    expect(editorTabs()).toHaveLength(1);
    expect(editorTabs()[0]).toHaveAccessibleName("Untitled 1, modified");
    expect(localStorage.getItem(K("draft"))).toBeNull();
    const role = screen.getByText("pilote").closest("[title]")!;
    expect(role).toHaveTextContent("as pilote");
    expect(role.getAttribute("title")).toMatch(/SET ROLE/);
    expect(screen.queryByText("Destructive action")).toBeNull();
    setDoc(view, "DROP TABLE clients");
    expect(await screen.findByText("Destructive action")).toBeInTheDocument();
  });

  it("opened with a text (View query): a new tab with that text, never run, state cleared", async () => {
    const f = mockApi();
    localStorage.setItem(K("tabs"), JSON.stringify({ tabs: [{ id: "a", title: "Untitled 1", text: "SELECT 1;", ran: "" }], active: "a" }));
    function Where() {
      const l = useLocation();
      return <p data-testid="where">{JSON.stringify(l.state)}</p>;
    }
    const text = 'DROP INDEX CONCURRENTLY "public"."x";';
    const r = render(
      <MemoryRouter initialEntries={[{ pathname: "/projects/pilote/sql", state: editorState(text) }]}>
        <Routes><Route path="/projects/:name/sql" element={<><SqlEditor /><Where /></>} /></Routes>
      </MemoryRouter>,
    );
    const view = EditorView.findFromDOM(r.container.querySelector(".cm-editor") as HTMLElement)!;
    expect(view.state.doc.toString()).toBe(text);
    const tabs = editorTabs();
    expect(tabs).toHaveLength(2);
    expect(tabs[1]).toHaveAttribute("aria-selected", "true");
    expect(tabs[1]).toHaveAccessibleName("Untitled 2, modified");
    expect(screen.getByText("Destructive action")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent("null"));
    // Kept right away, even without a keystroke.
    expect(saved().tabs.map((t: { text: string }) => t.text)).toEqual(["SELECT 1;", text]);
    await waitFor(() => expect(catalogs(f)).toHaveLength(1));
    expect(queries(f)).toHaveLength(0);
    expect(view.state.doc.toString()).toBe(text);
  });

  it("opened with a text when 20 tabs are open: added under the active tab, selected, and said", () => {
    mockApi();
    const tabs = Array.from({ length: 20 }, (_, i) => ({ id: `t${i}`, title: `Untitled ${i + 1}`, text: i === 3 ? "SELECT 1;" : "", ran: "" }));
    localStorage.setItem(K("tabs"), JSON.stringify({ tabs, active: "t3" }));
    const r = render(
      <MemoryRouter initialEntries={[{ pathname: "/projects/pilote/sql", state: editorState("SELECT 2;") }]}>
        <Routes><Route path="/projects/:name/sql" element={<SqlEditor />} /></Routes>
      </MemoryRouter>,
    );
    const view = EditorView.findFromDOM(r.container.querySelector(".cm-editor") as HTMLElement)!;
    expect(view.state.doc.toString()).toBe("SELECT 1;\n\nSELECT 2;");
    expect(view.state.selection.main.from).toBe(11);
    expect(view.state.selection.main.to).toBe(20);
    expect(editorTabs()).toHaveLength(20);
    expect(screen.getByText(/20 tabs open/)).toBeInTheDocument();
  });

  it("tabs: the plus button opens one, each keeps its text, modification dot until the run", async () => {
    const f = mockApi();
    const user = userEvent.setup();
    const { view } = mount();
    setDoc(view, "select 1");
    expect(editorTabs()[0]).toHaveAccessibleName("Untitled 1, modified");
    await user.click(screen.getByRole("button", { name: "New tab" }));
    expect(editorTabs()).toHaveLength(2);
    expect(editorTabs()[1]).toHaveAttribute("aria-selected", "true");
    expect(editorTabs()[1]).toHaveAccessibleName("Untitled 2");
    expect(view.state.doc.toString()).toBe("");
    setDoc(view, "select 2");
    await user.click(screen.getByRole("button", { name: "Run" }));
    await waitFor(() => expect(queries(f)).toHaveLength(1));
    await within(status()).findByText("Executed");
    expect(editorTabs()[1]).toHaveAccessibleName("Untitled 2");
    // Back to the first: its text, its state (not run yet).
    await user.click(editorTabs()[0]);
    expect(view.state.doc.toString()).toBe("select 1");
    expect(within(status()).queryByText("Executed")).toBeNull();
    await user.click(editorTabs()[1]);
    expect(view.state.doc.toString()).toBe("select 2");
    expect(within(status()).getByText("Executed")).toBeInTheDocument();
  });

  it("tabs: at most 20", async () => {
    mockApi();
    const tabs = Array.from({ length: 20 }, (_, i) => ({ id: `t${i}`, title: `Untitled ${i + 1}`, text: "", ran: "" }));
    localStorage.setItem(K("tabs"), JSON.stringify({ tabs, active: "t0" }));
    mount();
    expect(screen.getByRole("button", { name: "New tab" })).toBeDisabled();
  });

  it("tabs: closing without unsaved text closes right away, otherwise asks for confirmation", async () => {
    mockApi();
    const user = userEvent.setup();
    localStorage.setItem(K("tabs"), JSON.stringify({ tabs: [
      { id: "a", title: "Empty", text: "", ran: "" },
      { id: "b", title: "Sales", text: "select 2", ran: "select 2" },
      { id: "c", title: "Saved", text: "select 3", ran: "" },
    ], active: "a" }));
    localStorage.setItem(K("kept"), JSON.stringify([{ id: "s", name: "Saved", text: "select 3", at: 1 }]));
    const { view } = mount();
    await user.click(screen.getByTitle("Close Empty"));
    expect(editorTabs()).toHaveLength(2);
    await user.click(screen.getByTitle("Close Saved"));
    expect(editorTabs()).toHaveLength(1);

    await user.click(screen.getByTitle("Close Sales"));
    const dlg = screen.getByRole("dialog", { name: "Close \"Sales\"?" });
    await user.click(within(dlg).getByRole("button", { name: "Cancel" }));
    expect(editorTabs()).toHaveLength(1);
    await user.click(screen.getByTitle("Close Sales"));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Close tab" }));
    // The last one closed: a new tab replaces it.
    expect(editorTabs()).toHaveLength(1);
    expect(editorTabs()[0]).toHaveAccessibleName("Untitled 1");
    expect(view.state.doc.toString()).toBe("");
  });

  it("tabs: restored after a reload, with the active tab", () => {
    mockApi();
    localStorage.setItem(K("tabs"), JSON.stringify({ tabs: [
      { id: "a", title: "One", text: "select 1", ran: "select 1" },
      { id: "b", title: "Two", text: "select 2", ran: "" },
    ], active: "b" }));
    const { view, unmount } = mount();
    expect(view.state.doc.toString()).toBe("select 2");
    expect(editorTabs()[1]).toHaveAttribute("aria-selected", "true");
    expect(editorTabs()[0]).toHaveAccessibleName("One");
    expect(editorTabs()[1]).toHaveAccessibleName("Two, modified");
    setDoc(view, "select 22");
    unmount();
    // Unmounting writes what was waiting.
    expect(saved().tabs[1].text).toBe("select 22");
    const again = mount();
    expect(again.view.state.doc.toString()).toBe("select 22");
  });

  it("storage unavailable: the editor works in memory", async () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("blocked"); });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("blocked"); });
    vi.spyOn(Storage.prototype, "removeItem").mockImplementation(() => { throw new Error("blocked"); });
    try {
      const f = mockApi();
      const user = userEvent.setup();
      const { view } = mount();
      setDoc(view, "select 1");
      await user.click(screen.getByRole("button", { name: "New tab" }));
      expect(editorTabs()).toHaveLength(2);
      await user.click(editorTabs()[0]);
      expect(view.state.doc.toString()).toBe("select 1");
      await user.click(screen.getByRole("button", { name: "Run" }));
      await waitFor(() => expect(queries(f)).toHaveLength(1));
      expect(screen.getByRole("separator")).toHaveAttribute("aria-valuenow", "50");
    } finally {
      vi.restoreAllMocks();
    }
  });

  it("a text too long to keep: the editor bar says so", () => {
    mockApi();
    const { view } = mount();
    setDoc(view, "x".repeat(50_001));
    expect(screen.getByText(/only the first 50,000 characters/)).toBeInTheDocument();
  });

  it("switching tab during a run: the result goes back to the tab that started it", async () => {
    let answer: (r: Response) => void = () => {};
    mockApi(() => new Promise<Response>((res) => { answer = res; }));
    const user = userEvent.setup();
    const { view, container } = mount();
    setDoc(view, "select 1;\nselec 2");
    await user.click(screen.getByRole("button", { name: "Run" }));
    expect(within(status()).getByText("In progress…")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "New tab" }));
    setDoc(view, "select 9");
    await act(async () => answer(json(ok({ results: [], error: { code: "42601", message: "syntax error", line: 2, column: 1 } }))));
    // The displayed tab receives neither the error nor the underline, and its text stays.
    expect(screen.queryByText("syntax error")).toBeNull();
    expect(container.querySelectorAll(".sql-errline")).toHaveLength(0);
    expect(view.state.doc.toString()).toBe("select 9");
    await user.click(editorTabs()[0]);
    expect(await screen.findByText("syntax error")).toBeInTheDocument();
    expect(container.querySelector(".sql-errline")?.textContent).toBe("selec 2");
  });

  it("handle: keyboard, bounds, double-click, height kept", async () => {
    mockApi();
    localStorage.setItem("basalith.sql.share", "70");
    const user = userEvent.setup();
    mount();
    const sep = screen.getByRole("separator", { name: "Split between the editor and the results" });
    expect(sep).toHaveAttribute("aria-orientation", "horizontal");
    expect(sep).toHaveAttribute("aria-valuenow", "70");
    expect(sep).toHaveAttribute("aria-valuemin", "20");
    expect(sep).toHaveAttribute("aria-valuemax", "80");
    const grid = sep.parentElement!;
    expect(grid.className).toContain("min-[721px]:grid-rows-[minmax(0,70fr)_6px_minmax(0,30fr)]");
    act(() => sep.focus());
    await user.keyboard("{ArrowDown}{ArrowDown}{ArrowDown}");
    expect(sep).toHaveAttribute("aria-valuenow", "80");
    expect(localStorage.getItem("basalith.sql.share")).toBe("80");
    await user.keyboard("{ArrowUp}");
    expect(sep).toHaveAttribute("aria-valuenow", "75");
    expect(grid.className).toContain("min-[721px]:grid-rows-[minmax(0,75fr)_6px_minmax(0,25fr)]");
    await user.dblClick(sep);
    expect(sep).toHaveAttribute("aria-valuenow", "50");
    expect(localStorage.getItem("basalith.sql.share")).toBe("50");
    for (let i = 0; i < 10; i++) await user.keyboard("{ArrowUp}");
    expect(sep).toHaveAttribute("aria-valuenow", "20");
  });

  it("handle: mouse drag, in 5% steps, bounded", () => {
    mockApi();
    mount();
    const sep = screen.getByRole("separator");
    const grid = sep.parentElement!;
    vi.spyOn(grid, "getBoundingClientRect").mockReturnValue({ top: 100, height: 400, bottom: 500, left: 0, right: 0, width: 0, x: 0, y: 100, toJSON() {} } as DOMRect);
    fireEvent.pointerDown(sep, { clientY: 300, pointerId: 1, button: 0 });
    fireEvent.pointerMove(sep, { clientY: 231, pointerId: 1 }); // 32,75 % → 35
    expect(sep).toHaveAttribute("aria-valuenow", "35");
    fireEvent.pointerMove(sep, { clientY: 480, pointerId: 1 }); // 95 % → 80
    expect(sep).toHaveAttribute("aria-valuenow", "80");
    fireEvent.pointerUp(sep, { clientY: 480, pointerId: 1 });
    expect(localStorage.getItem("basalith.sql.share")).toBe("80");
    fireEvent.pointerMove(sep, { clientY: 200, pointerId: 1 });
    expect(sep).toHaveAttribute("aria-valuenow", "80");
  });

  it("status bar: rows, duration, change, cursor position, Postgres version", async () => {
    mockApi(() => json(ok({ results: [
      { command: "BEGIN", rowsAffected: 0, columns: null, rows: null, truncated: false },
      { command: "INSERT", rowsAffected: 3, columns: null, rows: null, truncated: false },
      { command: "SELECT", rowsAffected: 2, columns: [{ name: "x", type: "int4" }], rows: [["1"], ["2"]], truncated: false },
      { command: "COMMIT", rowsAffected: 0, columns: null, rows: null, truncated: false },
    ], elapsedMs: 1234 })));
    const user = userEvent.setup();
    const { view } = mount({ postgresVersion: "18.1" });
    expect(within(status()).getByText("PostgreSQL 18.1")).toBeInTheDocument();
    setDoc(view, "begin;\ninsert into t values (1);\nselect x from t;\ncommit;", [13, 13]);
    expect(within(status()).getByText("line 2, column 7")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Run" }));
    await within(status()).findByText("Executed");
    expect(within(status()).getByText("2 rows")).toBeInTheDocument();
    expect(within(status()).getByText("1,234 ms")).toBeInTheDocument();
    expect(within(status()).getByText("3 rows inserted")).toBeInTheDocument();
    // The pane shows the last statement that returns rows.
    expect(screen.getAllByRole("tab", { name: /SELECT/ })[0]).toHaveAttribute("aria-selected", "true");
  });

  it("tabs not written (full storage): a notice says so, and goes away when writing works again", async () => {
    mockApi();
    const real = Storage.prototype.setItem;
    let full = true;
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(function (this: Storage, k: string, v: string) {
      if (full && k === K("tabs")) throw new DOMException("plein", "QuotaExceededError");
      return real.call(this, k, v);
    });
    const user = userEvent.setup();
    mount();
    await user.click(screen.getByRole("button", { name: "New tab" }));
    expect(screen.getByText("Browser storage is full: these tabs will not be found again after a reload.")).toBeInTheDocument();
    full = false;
    await user.click(screen.getByRole("button", { name: "New tab" }));
    expect(screen.queryByText(/Browser storage is full/)).toBeNull();
  });

  it("status bar: truncated result, and the statement chosen in the selector", async () => {
    const thousand = Array.from({ length: 1000 }, (_, i) => [String(i)]);
    mockApi(() => json(ok({ results: [
      { command: "SELECT", rowsAffected: 1000, columns: [{ name: "x", type: "int4" }], rows: thousand, truncated: true },
      { command: "SELECT", rowsAffected: 2, columns: [{ name: "x", type: "int4" }], rows: [["1"], ["2"]], truncated: false },
    ] })));
    const user = userEvent.setup();
    const { view } = mount();
    setDoc(view, "select x from big; select x from small;");
    await user.click(screen.getByRole("button", { name: "Run" }));
    await within(status()).findByText("Executed");
    expect(within(status()).getByText("2 rows")).toBeInTheDocument();
    await user.click(screen.getAllByRole("tab", { name: /^1\. SELECT/ })[0]);
    expect(within(status()).getByText("First 1,000 rows")).toBeInTheDocument();
    expect(within(status()).queryByText("2 rows")).toBeNull();
  });

  it("status bar: row count follows the English plural for 0, 1 and 2", async () => {
    const rows = (n: number) => json(ok({ results: [{ command: "SELECT", rowsAffected: n, columns: [{ name: "x", type: "int4" }], rows: Array.from({ length: n }, () => ["1"]), truncated: false }] }));
    let n = 0;
    mockApi(() => rows(n));
    const user = userEvent.setup();
    const { view } = mount();
    setDoc(view, "select x from t");
    for (const [count, text] of [[0, "0 rows"], [1, "1 row"], [2, "2 rows"]] as const) {
      n = count;
      await user.click(screen.getByRole("button", { name: "Run" }));
      await waitFor(() => expect(within(status()).getByText(text)).toBeInTheDocument());
    }
  });

  it("status bar: a SELECT does not claim that nothing changed", async () => {
    mockApi();
    const user = userEvent.setup();
    const { view } = mount();
    setDoc(view, "select 1");
    await user.click(screen.getByRole("button", { name: "Run" }));
    expect(await within(status()).findByText("no writes declared")).toBeInTheDocument();
    expect(within(status()).getByText("1 row")).toBeInTheDocument();
  });

  it("bottom pane: Results and History, the chosen tab by its background, no stroke", async () => {
    mockApi();
    const user = userEvent.setup();
    mount();
    const pane = screen.getByRole("tablist", { name: "Bottom pane" });
    const [res, hist] = within(pane).getAllByRole("tab");
    expect(res).toHaveTextContent("Results");
    expect(res).toHaveAttribute("aria-selected", "true");
    expect(strokeOffenders(res.className)).toEqual([]);
    await user.click(hist);
    expect(hist).toHaveAttribute("aria-selected", "true");
    expect(screen.getByText(/The last 50 queries/)).toBeInTheDocument();
    expect(within(pane).queryByRole("tab", { name: "Plan" })).toBeNull();
  });

  it("running from History brings the pane back to Results", async () => {
    mockApi(() => json(ok({ error: { code: "42P01", message: "table does not exist" } })));
    const user = userEvent.setup();
    const { view } = mount();
    const pane = screen.getByRole("tablist", { name: "Bottom pane" });
    const [res, hist] = within(pane).getAllByRole("tab");
    await user.click(hist);
    setDoc(view, "select * from nowhere");
    await user.click(screen.getByRole("button", { name: "Run" }));
    expect(res).toHaveAttribute("aria-selected", "true");
    expect(await screen.findByText(/table does not exist/)).toBeInTheDocument();
  });
});
