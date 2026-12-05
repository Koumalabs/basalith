import { describe, expect, it } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { PeriodQuery } from "../../api-types";
import { legacyClasses } from "../../testkit/legacy";
import { strokeOffenders } from "../../ui/guards";
import QueryList from "./QueryList";

const q = (id: string, query: string, o: Partial<PeriodQuery> = {}): PeriodQuery => ({
  queryId: id, query, calls: 1, meanMs: 1, totalMs: 1, rows: 1, share: 0.1, cacheHit: null, maxMs: null, minMs: null, ...o,
});

// Most time: A; most frequent: B; slowest: C.
const ITEMS = [
  q("1", "SELECT * FROM orders WHERE id = $1", { calls: 100, meanMs: 5, totalMs: 500, share: 0.6, cacheHit: 0.994, maxMs: 40, minMs: 0.03, rows: 100 }),
  q("2", "UPDATE sessions SET seen = now()", { calls: 900, meanMs: 0.2, totalMs: 180, share: 0.2, cacheHit: null, maxMs: 2, minMs: 0.004, rows: 900 }),
  q("3", "select count(*) from Events", { calls: 2, meanMs: 60, totalMs: 120, share: 0.15, cacheHit: 0.5, maxMs: 1500, minMs: 20, rows: 2 }),
];

function show(o: { items?: PeriodQuery[]; statsSince?: string | null; others?: number | null; partial?: boolean } = {}) {
  render(
    <QueryList
      titleId="t" items={o.items ?? ITEMS} others={o.others ?? 0.05} partial={o.partial ?? false}
      statsSince={o.statsSince === undefined ? new Date(2026, 10, 3, 9, 0).toISOString() : o.statsSince}
    />,
  );
  return screen.getByRole("region", { name: "Queries" });
}

const order = () => [...document.querySelectorAll("tbody tr[data-query]")].map((r) => r.getAttribute("data-query"));
const text = (s: string | null) => (s ?? "").replace(/\s/g, " ");
const column = (label: string) => {
  const heads = [...document.querySelectorAll("th")];
  const i = heads.findIndex((th) => th.textContent === label);
  return [...document.querySelectorAll("tbody tr[data-query]")].map((r) => text(r.querySelectorAll("td")[i].textContent));
};

describe("QueryList", () => {
  it("three tabs: most time (default), most frequent, slowest", () => {
    const card = show();
    const tabs = within(card).getAllByRole("tab");
    expect(tabs.map((t) => t.textContent)).toEqual(["Most time", "Most frequent", "Slowest"]);
    expect(tabs[0]).toHaveAttribute("aria-selected", "true");
    expect(order()).toEqual(["|1", "|2", "|3"]);
    fireEvent.click(tabs[1]);
    expect(tabs[1]).toHaveAttribute("aria-selected", "true");
    expect(tabs[0]).toHaveAttribute("aria-selected", "false");
    expect(order()).toEqual(["|2", "|1", "|3"]);
    fireEvent.click(tabs[2]);
    expect(order()).toEqual(["|3", "|1", "|2"]);
    // Chosen tab: a background, never a colored stroke.
    expect(tabs[2]).toHaveClass("aria-selected:bg-surface-3", "aria-selected:text-t1");
    expect(strokeOffenders(tabs[2].className)).toEqual([]);
    // The table is the panel of the chosen tab.
    expect(screen.getByRole("tabpanel")).toHaveAttribute("aria-labelledby", tabs[2].id);
  });

  it("tab taken from the sort: Calls, Total time, Mean descending pick their tab; otherwise none", () => {
    const card = show();
    const tab = (name: string) => within(card).getByRole("tab", { name });
    const selected = () => within(card).getAllByRole("tab").filter((t) => t.getAttribute("aria-selected") === "true").map((t) => t.textContent);
    const head = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
    expect(selected()).toEqual(["Most time"]);
    head("Calls");
    expect(selected()).toEqual(["Most frequent"]);
    head("Mean");
    expect(selected()).toEqual(["Slowest"]);
    // Ascending: no tab any more.
    head("Mean");
    expect(selected()).toEqual([]);
    expect(screen.getByRole("tabpanel")).not.toHaveAttribute("aria-labelledby");
    // The first tab stays reachable by keyboard.
    expect(tab("Most time")).toHaveAttribute("tabindex", "0");
    expect(tab("Most frequent")).toHaveAttribute("tabindex", "-1");
    head("Total time");
    expect(selected()).toEqual(["Most time"]);
    expect(screen.getByRole("tabpanel")).toHaveAttribute("aria-labelledby", tab("Most time").id);
    // Another column: no tab, even descending.
    head("Rows");
    expect(selected()).toEqual([]);
    // Choisir un onglet remet son tri.
    fireEvent.click(tab("Most frequent"));
    expect(selected()).toEqual(["Most frequent"]);
    expect(screen.getByRole("button", { name: "Calls" }).closest("th")).toHaveAttribute("aria-sort", "descending");
    expect(order()).toEqual(["|2", "|1", "|3"]);
  });

  it("sortable headers: a click sorts by the column, a second reverses, aria-sort set", () => {
    show();
    const th = (name: string) => screen.getByRole("button", { name }).closest("th")!;
    expect(th("Total time")).toHaveAttribute("aria-sort", "descending");
    expect(th("Calls")).not.toHaveAttribute("aria-sort");
    fireEvent.click(screen.getByRole("button", { name: "Rows" }));
    expect(order()).toEqual(["|2", "|1", "|3"]);
    expect(th("Rows")).toHaveAttribute("aria-sort", "descending");
    expect(th("Total time")).not.toHaveAttribute("aria-sort");
    fireEvent.click(screen.getByRole("button", { name: "Rows" }));
    expect(order()).toEqual(["|3", "|1", "|2"]);
    expect(th("Rows")).toHaveAttribute("aria-sort", "ascending");
    // Text sorts from A to Z first, ignoring case.
    fireEvent.click(screen.getByRole("button", { name: "Query" }));
    expect(order()).toEqual(["|1", "|3", "|2"]);
    expect(th("Query")).toHaveAttribute("aria-sort", "ascending");
  });

  it("unknown cache: last, in either direction", () => {
    show();
    fireEvent.click(screen.getByRole("button", { name: "Cache" }));
    expect(order()).toEqual(["|1", "|3", "|2"]);
    fireEvent.click(screen.getByRole("button", { name: "Cache" }));
    expect(order()).toEqual(["|3", "|1", "|2"]);
  });

  it("SQL filter insensitive to case; no result: a message", () => {
    const card = show();
    const box = within(card).getByRole("searchbox", { name: "Filter the SQL" });
    expect(box).toHaveAttribute("placeholder", "Filter the SQL…");
    fireEvent.change(box, { target: { value: "  SELECT " } });
    expect(order()).toEqual(["|1", "|3"]);
    fireEvent.change(box, { target: { value: "events" } });
    expect(order()).toEqual(["|3"]);
    fireEvent.change(box, { target: { value: "delete" } });
    expect(within(card).getByText("No queries match.")).toBeInTheDocument();
    // No row: no click prompt.
    expect(within(card).queryByText("Click a row: the full SQL")).toBeNull();
    expect(within(card).queryByRole("table")).toBeNull();
    // The tabs and the filter stay to go back.
    expect(within(card).getAllByRole("tab")).toHaveLength(3);
    fireEvent.change(box, { target: { value: "" } });
    expect(order()).toHaveLength(3);
  });

  it("columns: readable durations under the millisecond, max and min \"since Nov 3\", cache as a whole percentage", () => {
    show();
    const heads = [...document.querySelectorAll("th")].map((th) => th.textContent);
    expect(heads).toEqual(["Query", "Calls", "Total time", "Mean", "Max since Nov 3", "Min since Nov 3", "Rows", "Cache", "Share of time"]);
    expect(column("Max since Nov 3")).toEqual(["40 ms", "2 ms", "1.5 s"]);
    expect(column("Min since Nov 3")).toEqual(["0.03 ms", "< 0.01 ms", "20 ms"]);
    expect(column("Mean")).toEqual(["5 ms", "0.2 ms", "60 ms"]);
    expect(column("Calls")).toEqual(["100", "900", "2"]);
    expect(column("Cache")).toEqual(["99%", "–", "50%"]);
    expect(column("Share of time")).toEqual(["60%", "20%", "15%"]);
  });

  it("mixed list: a query without max or min shows \"–\"", () => {
    show({ items: [ITEMS[0], { ...ITEMS[1], maxMs: null, minMs: null }, ITEMS[2]] });
    expect(column("Max since Nov 3")).toEqual(["40 ms", "–", "1.5 s"]);
    expect(column("Min since Nov 3")).toEqual(["0.03 ms", "–", "20 ms"]);
  });

  it("start of the extremes unknown: \"Max\" and \"Min\" without a date", () => {
    show({ statsSince: null });
    const heads = [...document.querySelectorAll("th")].map((th) => th.textContent);
    expect(heads).toContain("Max");
    expect(heads).toContain("Min");
  });

  it("extremes not read for all queries: neither Max nor Min", () => {
    show({ items: ITEMS.map((x) => ({ ...x, maxMs: null, minMs: null })) });
    const heads = [...document.querySelectorAll("th")].map((th) => th.textContent);
    expect(heads.some((h) => /^(Max|Min)/.test(h ?? ""))).toBe(false);
    expect(heads).toHaveLength(7);
  });

  it("click on a row: the full SQL below, on the keyboard through the query button", async () => {
    show();
    const row = document.querySelector<HTMLElement>('tbody tr[data-query="|3"]')!;
    const button = within(row).getByRole("button", { name: "select count(*) from Events" });
    expect(button).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(row.querySelectorAll("td")[2]);
    expect(button).toHaveAttribute("aria-expanded", "true");
    const sql = document.querySelector<HTMLElement>('tbody tr[data-sql="|3"]')!;
    expect(sql.id).not.toBe("");
    expect(button).toHaveAttribute("aria-controls", sql.id);
    await waitFor(() => expect(sql.querySelector("pre")).not.toBeNull());
    expect(within(sql).getByRole("button", { name: "Copy" })).toBeInTheDocument();
    // The SQL row follows the one of its query and covers all the columns.
    expect(row.nextElementSibling).toBe(sql);
    expect(sql.querySelector("td")).toHaveAttribute("colspan", "9");
    fireEvent.click(button);
    expect(button).toHaveAttribute("aria-expanded", "false");
    expect(button).not.toHaveAttribute("aria-controls");
    expect(document.querySelector('tbody tr[data-sql="|3"]')).toBeNull();
  });

  it("long SQL: cut with an ellipsis in its cell; the table scrolls inside the card", () => {
    show();
    const button = screen.getByRole("button", { name: ITEMS[0].query });
    expect(button).toHaveClass("block", "w-full", "truncate");
    expect(button.closest("td")!.className).toMatch(/max-w-\[/);
    expect(screen.getByRole("table").parentElement).toHaveClass("overflow-x-auto");
  });

  it("footer: click for the SQL, share of the other queries, partial measure", () => {
    const card = show({ others: 0.05, partial: true });
    const foot = card.querySelector("[data-foot]")!;
    expect(within(foot as HTMLElement).getByText("Click a row: the full SQL")).toBeInTheDocument();
    expect(within(foot as HTMLElement).getByText("Other queries: 5% of the time")).toBeInTheDocument();
    expect(within(foot as HTMLElement).getByText("Partial measure: queries were evicted from pg_stat_statements.")).toBeInTheDocument();
  });

  it("no query: the message, and the partial measure is still said", () => {
    const card = show({ items: [], others: null, partial: true });
    expect(within(card).getByText("No queries in this period.")).toBeInTheDocument();
    expect(within(card).queryByRole("tablist")).toBeNull();
    expect(within(card).queryByText("Click a row: the full SQL")).toBeNull();
    expect(within(card).getByText("Partial measure: queries were evicted from pg_stat_statements.")).toBeInTheDocument();
  });

  it("design system: no class from styles.css, open row included", async () => {
    const card = show();
    fireEvent.click(screen.getByRole("button", { name: ITEMS[0].query }));
    await waitFor(() => expect(card.querySelector("pre")).not.toBeNull());
    expect(await legacyClasses(card)).toEqual([]);
  });

  // Captures of 2026-11-17: a response without these fields showed "NaN min" and "NaN %".
  it("max, min and cache fields absent: never \"NaN\", Max and Min columns hidden", () => {
    const bare = ITEMS.map((q) => {
      const r: Record<string, unknown> = { ...q };
      delete r.maxMs;
      delete r.minMs;
      delete r.cacheHit;
      return r as unknown as typeof ITEMS[number];
    });
    show({ items: bare });
    expect(document.body.textContent).not.toMatch(/NaN/);
    expect(screen.queryByRole("columnheader", { name: /^Max/ })).toBeNull();
    expect(screen.queryByRole("columnheader", { name: /^Min/ })).toBeNull();
  });
});
