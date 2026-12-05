import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import IndexesPage from "./IndexesPage";
import { indexList } from "./fixtures";
import { mockDb, renderPage, where } from "./testkit";
import { legacyClasses } from "../../testkit/legacy";
import { strokeOffenders } from "../../ui/guards";

const open = () => renderPage("/projects/boutique/structure/indexes", "/projects/:name/structure/indexes", <IndexesPage />);
const rows = () => within(screen.getByRole("table", { name: "Indexes" })).getAllByRole("row").slice(1);
const names = () => rows().map((r) => r.querySelector("td")!.textContent);

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ["Date"] });
  vi.setSystemTime(new Date("2026-11-17T08:00:00Z"));
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("IndexesPage", () => {
  it("sentence, findings at the top, a single read", async () => {
    const f = mockDb({ indexes: indexList });
    const { container } = open();
    expect(await screen.findByText("12 indexes in the database, 3.4 MB in total. Reads counted since Nov 2.")).toBeInTheDocument();
    const found = screen.getByRole("list", { name: "To review" });
    const cards = within(found).getAllByRole("listitem");
    expect(cards.map((c) => c.querySelector("h3")!.textContent)).toEqual(["An index never read", "A duplicate index", "A foreign key without an index"]);
    expect(cards[0]).toHaveTextContent("produits_nom_trgm_idx: 1.9 MB, no read since Nov 2; unless it is recent, no query uses it.");
    expect(cards[2]).toHaveTextContent("paiements.commande_id: each delete in commandes scans all of paiements.");
    expect(f).toHaveBeenCalledTimes(1);
    expect(String(f.mock.calls[0][0])).toBe("/api/v1/projects/boutique/db/indexes");
    expect(await legacyClasses(container)).toEqual([]);
    // Findings and rows to review: a background, never a colored stroke.
    for (const root of [found, screen.getByRole("table", { name: "Indexes" })]) {
      for (const el of root.querySelectorAll("[class]")) expect(strokeOffenders(el.getAttribute("class")!)).toEqual([]);
    }
  });

  it("\"View query\" opens the editor with the query, without running it", async () => {
    const f = mockDb({ indexes: indexList });
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    open();
    const cards = within(await screen.findByRole("list", { name: "To review" })).getAllByRole("listitem");
    await user.click(within(cards[2]).getByRole("button", { name: "View query" }));
    expect(where()).toBe('/projects/boutique/sql|{"basalithSql":"CREATE INDEX CONCURRENTLY ON \\"public\\".\\"paiements\\" (\\"commande_id\\");"}');
    expect(f.mock.calls.every((c) => !String(c[0]).endsWith("/query"))).toBe(true);
  });

  it("statistics under 7 days old: no \"unused\" finding, and the sentence says so", async () => {
    mockDb({ indexes: { ...indexList, statsSince: "2026-11-15T08:00:00Z" } });
    open();
    expect(await screen.findByText(/Reads counted since Nov 15: too early to say that an index is unused\./)).toBeInTheDocument();
    expect(screen.queryByText("An index never read")).toBeNull();
  });

  it("filters All, To review, Unique, search and schema", async () => {
    mockDb({ indexes: indexList });
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    open();
    await screen.findByRole("table", { name: "Indexes" });
    const tabs = screen.getByRole("tablist", { name: "Filter the indexes" });
    expect(within(tabs).getAllByRole("tab").map((t) => t.textContent)).toEqual(["All11", "To review3", "Unique5"]);
    expect(rows()).toHaveLength(11);
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Index", "Table", "Columns", "Method", "Size", "Reads", "Usage"]);
    await user.click(within(tabs).getByRole("tab", { name: /To review/ }));
    expect(names()).toEqual(["stocks_produit_id_idx", "produits_nom_trgm_idx"]);
    // The key without an index counts too: it is not an index, the page says so.
    expect(screen.getByText("And 1 foreign key without an index, at the top of the page.")).toBeInTheDocument();
    await user.click(within(tabs).getByRole("tab", { name: /Unique/ }));
    expect(rows()).toHaveLength(5);
    await user.click(within(tabs).getByRole("tab", { name: /All/ }));
    await user.type(screen.getByRole("searchbox", { name: "Search for an index" }), "stocks");
    expect(names()).toEqual(["stocks_pkey", "stocks_produit_id_idx"]);
    await user.clear(screen.getByRole("searchbox", { name: "Search for an index" }));
    await user.click(screen.getByRole("button", { name: "ventes" }));
    expect(names()).toEqual(["factures_pkey"]);
  });

  it("table: reads, usage, row to review; a click opens the definition", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    mockDb({ indexes: indexList });
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
    open();
    await screen.findByRole("table", { name: "Indexes" });
    const pk = rows().find((r) => r.textContent!.startsWith("commandes_pkey"))!;
    expect(pk).toHaveTextContent("1.2 M");
    expect(pk).toHaveTextContent("primary key");
    expect(within(pk).getByText("btree, unique")).toBeInTheDocument();
    const dbl = rows().find((r) => r.textContent!.startsWith("stocks_produit_id_idx"))!;
    expect(dbl).toHaveClass("bg-warn-soft");
    expect(within(dbl).getByText("duplicate")).toHaveClass("text-warn");
    await user.click(within(dbl).getByRole("button", { name: "stocks_produit_id_idx" }));
    const pane = screen.getByRole("complementary", { name: "Definition of stocks_produit_id_idx" });
    expect(pane).toHaveTextContent("CREATE INDEX stocks_produit_id_idx ON public.stocks USING btree (produit_id)");
    await user.click(within(pane).getByRole("button", { name: "Copy" }));
    expect(writeText).toHaveBeenCalledWith("CREATE INDEX stocks_produit_id_idx ON public.stocks USING btree (produit_id);");
    await user.click(within(pane).getByRole("button", { name: "View query" }));
    expect(where()).toContain('DROP INDEX CONCURRENTLY \\"public\\".\\"stocks_produit_id_idx\\";');
  });

  it("findings of the chosen schema, qualified outside public", async () => {
    const ventes = { ...indexList.indexes[6], schema: "ventes", table: "factures", name: "factures_vieux_idx", signature: "v" };
    mockDb({ indexes: { ...indexList, indexes: [...indexList.indexes, ventes] } });
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    open();
    const cards = () => within(screen.getByRole("list", { name: "To review" })).getAllByRole("listitem");
    await screen.findByRole("table", { name: "Indexes" });
    expect(cards()).toHaveLength(3);
    await user.click(screen.getByRole("button", { name: "ventes" }));
    expect(cards()).toHaveLength(1);
    expect(cards()[0]).toHaveTextContent("ventes.factures_vieux_idx:");
    expect(within(screen.getByRole("tablist", { name: "Filter the indexes" })).getAllByRole("tab").map((t) => t.textContent)).toEqual(["All2", "To review1", "Unique1"]);
  });

  it("locked index: size unknown, definition unreadable", async () => {
    const locked = { ...indexList.indexes[1], sizeBytes: null, locked: true, definition: "" };
    mockDb({ indexes: { ...indexList, indexes: [locked], unindexedForeignKeys: [] } });
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    open();
    expect(await screen.findByText(/^1 index in the database, size unknown\./)).toBeInTheDocument();
    expect(rows()[0]).toHaveTextContent("unknown");
    await user.click(screen.getByRole("button", { name: locked.name }));
    expect(screen.getByRole("complementary", { name: `Definition of ${locked.name}` })).toHaveTextContent(
      "Definition unreadable: another connection locks the table (ALTER TABLE, VACUUM FULL). Refresh later.",
    );
  });

  it("\"Create index\" opens the editor with a template to complete", async () => {
    mockDb({ indexes: indexList });
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    open();
    await user.click(await screen.findByRole("button", { name: "Create index" }));
    expect(where()).toBe('/projects/boutique/sql|{"basalithSql":"-- New index: replace the table and the columns, then run.\\nCREATE INDEX CONCURRENTLY ON \\"public\\".\\"table\\" (\\"column\\");"}');
  });

  it("read failing: message and Retry", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ error: { code: "timeout", message: "read the catalog: the read timed out, try again" } }), { status: 504 })));
    open();
    expect(await screen.findByRole("alert")).toHaveTextContent("the read timed out");
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByRole("table")).toBeNull());
  });
});
