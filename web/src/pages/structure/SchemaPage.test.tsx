import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import SchemaPage from "./SchemaPage";
import { relations } from "./fixtures";
import { mockDb, renderPage } from "./testkit";
import { tableSql } from "./ddl";
import { legacyClasses } from "../../testkit/legacy";
import type { DbRelations } from "../../api-types";

const open = () => renderPage("/projects/boutique/structure/schema", "/projects/:name/structure/schema", <SchemaPage />);
const card = (name: string) => screen.getByRole("button", { name: new RegExp(`^Table ${name},`) });
const plan = () => screen.getByRole("group", { name: /^Schema plan/ });
const STORE = "basalith.schema.boutique.public";

beforeEach(() => localStorage.clear());
afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("SchemaPage", () => {
  it("one card per table of the schema, its columns, pk, enum type, one line per key; a single read", async () => {
    const f = mockDb({ relations });
    const { container } = open();
    await screen.findByRole("group", { name: /^Schema plan/ });
    expect(screen.getByText("8 tables, 9 relations")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: /^Table / })).toHaveLength(8);
    const cmd = card("commandes");
    expect(cmd).toHaveAccessibleName("Table commandes, 342 rows");
    expect(within(cmd).getByText("statut_commande")).toHaveClass("fill-(--syn-sql-type)");
    expect(within(cmd).getByText("timestamptz")).toBeInTheDocument();
    expect(cmd.querySelectorAll("[data-pk]")).toHaveLength(1);
    expect(container.querySelectorAll("path[data-edge]")).toHaveLength(9);
    expect(f).toHaveBeenCalledTimes(1);
    expect(String(f.mock.calls[0][0])).toBe("/api/v1/projects/boutique/db/relations");
    expect(container.querySelector("[style]")).toBeNull();
    expect(await legacyClasses(container)).toEqual([]);
  });

  it("a click on a card: its relations stand out, the rest fades, the summary opens", async () => {
    mockDb({ relations });
    const writeText = vi.fn().mockResolvedValue(undefined);
    const user = userEvent.setup();
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
    open();
    await screen.findByRole("group", { name: /^Schema plan/ });
    await user.click(card("commandes"));
    const sum = screen.getByRole("region", { name: "Summary of commandes" });
    expect(sum).toHaveTextContent("342 rows, 96 KB");
    expect(within(sum).getByRole("list", { name: "It references" })).toHaveTextContent("clients.id");
    expect(within(sum).getByRole("list", { name: "It references" })).toHaveTextContent("adresses.id");
    const by = within(sum).getByRole("list", { name: "It is referenced by" });
    expect(by).toHaveTextContent("lignes_commande");
    expect(by).toHaveTextContent("ventes.factures");
    expect(within(by).getByText("paiements, no index")).toHaveClass("text-warn");
    expect(within(sum).getByRole("link", { name: "Data" })).toHaveAttribute("href", "/projects/boutique/tables/public/commandes");
    expect(card("stocks")).toHaveClass("opacity-30");
    expect(card("clients")).not.toHaveClass("opacity-30");
    expect(card("commandes")).toHaveAttribute("aria-pressed", "true");
    await user.click(within(sum).getByRole("button", { name: "Copy as SQL" }));
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining('CREATE TABLE "public"."commandes" ('));
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining("-- Rebuilt from the catalog: columns, primary and foreign keys. Not included: defaults, indexes, CHECK and UNIQUE constraints, privileges. Review before use.\n"));
    await user.click(within(sum).getByRole("button", { name: "Definition" }));
    expect(screen.getByRole("complementary", { name: "Definition of commandes" })).toBeInTheDocument();
    await user.click(within(sum).getByRole("button", { name: "Close summary" }));
    expect(screen.queryByRole("region", { name: "Summary of commandes" })).toBeNull();
    expect(card("stocks")).not.toHaveClass("opacity-30");
  });

  it("a moved card keeps its place; Arrange puts everything in order", async () => {
    mockDb({ relations });
    const r = open();
    await screen.findByRole("group", { name: /^Schema plan/ });
    const before = card("clients").getAttribute("transform")!;
    const [, x0, y0] = /translate\(([-\d.]+) ([-\d.]+)\)/.exec(before)!.map(Number);
    fireEvent.pointerDown(card("clients"), { clientX: 100, clientY: 100, pointerId: 1, button: 0 });
    fireEvent.pointerMove(card("clients"), { clientX: 150, clientY: 130, pointerId: 1 });
    fireEvent.pointerUp(card("clients"), { clientX: 150, clientY: 130, pointerId: 1 });
    expect(card("clients")).toHaveAttribute("transform", `translate(${x0 + 50} ${y0 + 30})`);
    expect(JSON.parse(localStorage.getItem(STORE)!)["public.clients"]).toEqual({ x: x0 + 50, y: y0 + 30 });
    // A move is not a click: nothing is chosen.
    expect(screen.queryByRole("region", { name: /^Summary/ })).toBeNull();
    r.unmount();
    open();
    await screen.findByRole("group", { name: /^Schema plan/ });
    expect(card("clients")).toHaveAttribute("transform", `translate(${x0 + 50} ${y0 + 30})`);
    await userEvent.setup().click(screen.getByRole("button", { name: "Arrange" }));
    expect(card("clients")).toHaveAttribute("transform", before);
    expect(localStorage.getItem(STORE)).toBeNull();
  });

  it("storage unavailable: the plan arranges itself, without error", async () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("blocked"); });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("blocked"); });
    mockDb({ relations });
    open();
    await screen.findByRole("group", { name: /^Schema plan/ });
    fireEvent.pointerDown(card("clients"), { clientX: 0, clientY: 0, pointerId: 1, button: 0 });
    fireEvent.pointerMove(card("clients"), { clientX: 20, clientY: 0, pointerId: 1 });
    fireEvent.pointerUp(card("clients"), { clientX: 20, clientY: 0, pointerId: 1 });
    expect(screen.getAllByRole("button", { name: /^Table / })).toHaveLength(8);
  });

  it("keyboard: arrows move the plan, + zooms, 0 fits", async () => {
    mockDb({ relations });
    const user = userEvent.setup();
    open();
    await screen.findByRole("group", { name: /^Schema plan/ });
    const vp = () => document.querySelector("[data-viewport]")!.getAttribute("transform");
    const start = vp();
    act(() => plan().focus());
    await user.keyboard("{ArrowRight}");
    expect(vp()).not.toBe(start);
    await user.keyboard("+");
    expect(vp()).toMatch(/scale\(1\.2\)/);
    await user.click(screen.getByRole("button", { name: "Zoom out" }));
    expect(vp()).toMatch(/scale\(1\)/);
  });

  it("trackpad: two fingers move the plan without zooming", async () => {
    mockDb({ relations });
    open();
    await screen.findByRole("group", { name: /^Schema plan/ });
    const vp = () => document.querySelector("[data-viewport]")!.getAttribute("transform")!;
    for (let i = 0; i < 20; i++) fireEvent.wheel(plan(), { deltaX: 3, deltaY: 5 });
    expect(vp()).toBe("translate(-60 -100) scale(1)");
  });

  it("pinching zooms in small steps, proportional to the gesture", async () => {
    mockDb({ relations });
    open();
    await screen.findByRole("group", { name: /^Schema plan/ });
    const k = () => Number(/scale\(([\d.]+)\)/.exec(document.querySelector("[data-viewport]")!.getAttribute("transform")!)![1]);
    fireEvent.wheel(plan(), { deltaY: -2, ctrlKey: true });
    expect(k()).toBeGreaterThan(1);
    expect(k()).toBeLessThan(1.05);
    // Each hit multiplies by e^0.1 ≈ 1.105: 20 hits go well past the ceiling.
    for (let i = 0; i < 20; i++) fireEvent.wheel(plan(), { deltaY: -10, ctrlKey: true });
    expect(k()).toBe(2);
  });

  it("Safari: the pinch goes through gesture events", async () => {
    mockDb({ relations });
    open();
    await screen.findByRole("group", { name: /^Schema plan/ });
    const gesture = (type: string, scale: number) =>
      fireEvent(plan(), Object.assign(new Event(type, { cancelable: true }), { scale, clientX: 0, clientY: 0 }));
    gesture("gesturestart", 1);
    gesture("gesturechange", 1.5);
    expect(document.querySelector("[data-viewport]")!.getAttribute("transform")).toMatch(/scale\(1\.5\)/);
    gesture("gesturechange", 1.3);
    expect(document.querySelector("[data-viewport]")!.getAttribute("transform")).toMatch(/scale\(1\.3\)/);
  });

  it("mouse wheel in lines: the plan scrolls by as many lines", async () => {
    mockDb({ relations });
    open();
    await screen.findByRole("group", { name: /^Schema plan/ });
    fireEvent.wheel(plan(), { deltaY: 3, deltaMode: 1 });
    expect(document.querySelector("[data-viewport]")!.getAttribute("transform")).toBe("translate(0 -48) scale(1)");
  });

  it("schema choice and table search", async () => {
    mockDb({ relations });
    const user = userEvent.setup();
    open();
    await screen.findByRole("group", { name: /^Schema plan/ });
    await user.type(screen.getByRole("searchbox", { name: "Search for a table" }), "paie{Enter}");
    expect(screen.getByRole("region", { name: "Summary of paiements" })).toBeInTheDocument();
    await user.selectOptions(screen.getByRole("combobox", { name: "Schema" }), "ventes");
    expect(screen.getAllByRole("button", { name: /^Table / })).toHaveLength(1);
    expect(screen.getByText("1 table, 1 relation")).toBeInTheDocument();
  });

  it("a list readable by the screen reader doubles the plan", async () => {
    mockDb({ relations });
    open();
    const list = await screen.findByRole("list", { name: "Tables and relations" });
    const items = within(list).getAllByRole("listitem");
    expect(items).toHaveLength(8);
    expect(items.find((i) => i.textContent!.startsWith("commandes"))).toHaveTextContent(
      "commandes: 6 columns; references clients (client_id), adresses (adresse_id); referenced by lignes_commande (commande_id), paiements (commande_id, no index), ventes.factures (commande_id).",
    );
  });

  it("beyond 60 tables: the list alone, with a sentence", async () => {
    const many: DbRelations = { truncated: false, foreignKeys: [], tables: Array.from({ length: 61 }, (_, i) => ({ schema: "public", name: `t${i}`, rowsEstimate: 0, sizeBytes: 0, columns: [] })) };
    mockDb({ relations: many });
    open();
    expect(await screen.findByText("More than 60 tables in this schema: the plan gives way to the list.")).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: /^Schema plan/ })).toBeNull();
    expect(within(screen.getByRole("list", { name: "Tables and relations" })).getAllByRole("listitem")).toHaveLength(61);
  });

  it("schema without a table, and read failing", async () => {
    mockDb({ relations: { tables: [], foreignKeys: [], truncated: false } });
    const r = open();
    expect(await screen.findByText("No table in this schema.")).toBeInTheDocument();
    r.unmount();
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ error: { code: "forbidden", message: "insufficient privileges" } }), { status: 403 })));
    open();
    expect(await screen.findByRole("alert")).toHaveTextContent("insufficient privileges");
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });

  it("\"Refresh\" reads the schema again, once per click", async () => {
    const f = mockDb({ relations });
    const user = userEvent.setup();
    open();
    await screen.findByText("8 tables, 9 relations");
    expect(f).toHaveBeenCalledTimes(1);
    await user.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(f).toHaveBeenCalledTimes(2));
  });

  it.each([
    [1, "1 row, 96 KB"],
    [1234567, "1,234,567 rows, 96 KB"],
  ])("summary: %i rows follow the English plural and the grouping", async (n, text) => {
    mockDb({ relations: { ...relations, tables: relations.tables.map((t) => (t.name === "commandes" ? { ...t, rowsEstimate: n } : t)) } });
    const user = userEvent.setup();
    open();
    await user.click(await screen.findByRole("button", { name: /^Table commandes,/ }));
    expect(screen.getByRole("region", { name: "Summary of commandes" })).toHaveTextContent(text);
  });

  it("locked table: size unknown in the summary", async () => {
    mockDb({ relations: { ...relations, tables: relations.tables.map((t) => (t.name === "commandes" ? { ...t, sizeBytes: null } : t)) } });
    const user = userEvent.setup();
    open();
    await user.click(await screen.findByRole("button", { name: /^Table commandes,/ }));
    expect(screen.getByRole("region", { name: "Summary of commandes" })).toHaveTextContent("342 rows, size unknown");
  });

  it("SQL of a table: columns, primary key and keys, identifiers quoted", () => {
    const t = relations.tables.find((x) => x.name === "commandes")!;
    expect(tableSql(t, relations.foreignKeys)).toBe([
      'CREATE TABLE "public"."commandes" (',
      '  "id" bigint NOT NULL,',
      '  "client_id" bigint NOT NULL,',
      '  "adresse_id" bigint NOT NULL,',
      '  "total" numeric NOT NULL,',
      '  "statut" public.statut_commande NOT NULL,',
      '  "cree_le" timestamp with time zone NOT NULL,',
      '  PRIMARY KEY ("id")',
      ");",
      'ALTER TABLE "public"."commandes" ADD CONSTRAINT "commandes_client_id_fkey" FOREIGN KEY ("client_id") REFERENCES "public"."clients" ("id");',
      'ALTER TABLE "public"."commandes" ADD CONSTRAINT "commandes_adresse_id_fkey" FOREIGN KEY ("adresse_id") REFERENCES "public"."adresses" ("id");',
    ].join("\n"));
  });
});
