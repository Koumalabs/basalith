import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import Results from "./Results";
import * as csv from "./csv";
import type { DbRunResult } from "../../api-types";
import { strokeOffenders } from "../../ui/guards";
import { legacyClasses } from "../../testkit/legacy";

afterEach(() => vi.restoreAllMocks());

const run = (over: Partial<DbRunResult> = {}): DbRunResult => ({
  results: [
    {
      command: "SELECT",
      rowsAffected: 2,
      columns: [{ name: "id", type: "int4" }, { name: "name", type: "text" }],
      rows: [["1", null], ["2", ""]],
      truncated: false,
    },
    { command: "UPDATE", rowsAffected: 3, columns: null, rows: null, truncated: false },
  ],
  error: null,
  elapsedMs: 12,
  truncated: false,
  ...over,
});

describe("Results", () => {
  it("one tab per statement, Copy as TSV, CSV downloaded, truncated", async () => {
    const user = userEvent.setup();
    const write = vi.spyOn(navigator.clipboard, "writeText");
    const dl = vi.spyOn(csv, "download").mockImplementation(() => {});
    const { rerender } = render(<Results run={run()} />);

    const tabs = screen.getAllByRole("tab");
    expect(tabs).toHaveLength(2);
    expect(tabs[0]).toHaveTextContent("SELECT");
    expect(tabs[0]).toHaveTextContent("2 rows");
    expect(tabs[1]).toHaveTextContent("UPDATE");

    // NULL and empty string are not confused.
    const cells = within(screen.getByRole("table")).getAllByRole("cell");
    // Row number, then id, then name.
    expect(cells[0]).toHaveTextContent("1");
    expect(cells[2]).toHaveTextContent("NULL");
    const nul = cells[2].querySelector('[data-null="true"]');
    expect(nul).not.toBeNull();
    expect(nul).toHaveClass("text-t3", "italic");
    expect(nul).not.toHaveClass("text-t4");
    expect(cells[5]).not.toHaveTextContent("NULL");
    expect(cells[5].querySelector('[data-null="true"]')).toBeNull();
    expect(screen.queryByText(/Result truncated/)).toBeNull();

    await user.click(screen.getByRole("button", { name: "Copy" }));
    expect(write).toHaveBeenCalledWith('id\tname\n1\t\n2\t""');
    await user.click(screen.getByRole("button", { name: "CSV" }));
    expect(dl).toHaveBeenCalledWith("result.csv", "\uFEFFid,name\r\n1,\r\n2,\"\"");

    await user.click(tabs[1]);
    expect(screen.queryByRole("table")).toBeNull();
    expect(screen.getByText(/3 rows affected/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Copy" })).toBeNull();

    await user.click(tabs[0]);
    const t = run();
    t.results[0].truncated = true;
    t.truncated = true;
    rerender(<Results run={t} />);
    expect(screen.getByText("Result truncated to 1,000 rows")).toBeInTheDocument();
  });

  it("row counts follow the English plural: 0, 1 and 2 rows, and rows affected", () => {
    const sel = (n: number) => ({ command: "SELECT", rowsAffected: n, columns: [{ name: "x", type: "int4" }], rows: Array.from({ length: n }, () => ["1"]), truncated: false });
    const upd = (n: number) => ({ command: "UPDATE", rowsAffected: n, columns: null, rows: null, truncated: false });
    render(<Results run={run({ results: [sel(0), sel(1), sel(2), upd(0), upd(1), upd(2)] })} />);
    const tabs = screen.getAllByRole("tab");
    expect(tabs.map((t) => t.textContent)).toEqual([
      "1. SELECT0 rows", "2. SELECT1 row", "3. SELECT2 rows", "4. UPDATE0 rows", "5. UPDATE1 row", "6. UPDATE2 rows",
    ]);
  });

  it("rows affected sentence: 0, 1 and 2", async () => {
    const user = userEvent.setup();
    const upd = (n: number) => ({ command: "UPDATE", rowsAffected: n, columns: null, rows: null, truncated: false });
    render(<Results run={run({ results: [upd(0), upd(1), upd(2)] })} />);
    const tabs = screen.getAllByRole("tab");
    await user.click(tabs[0]);
    expect(screen.getByText("UPDATE: 0 rows affected.")).toBeInTheDocument();
    await user.click(tabs[1]);
    expect(screen.getByText("UPDATE: 1 row affected.")).toBeInTheDocument();
    await user.click(tabs[2]);
    expect(screen.getByText("UPDATE: 2 rows affected.")).toBeInTheDocument();
  });

  it("headers: name and type; row numbers; numbers aligned right", () => {
    render(<Results run={run()} />);
    const heads = screen.getAllByRole("columnheader");
    expect(heads[1]).toHaveTextContent("id");
    expect(heads[1]).toHaveTextContent("int4");
    expect(heads[2]).toHaveTextContent("nametext");
    const rows = within(screen.getByRole("table")).getAllByRole("row");
    const second = within(rows[2]).getAllByRole("cell");
    expect(second[0]).toHaveTextContent("2");
    expect(second[1]).toHaveClass("text-right");
    expect(second[2]).not.toHaveClass("text-right");
  });

  it("one statement: no selector; several: the last one that returns rows first", () => {
    const one = run();
    one.results = [one.results[0]];
    const { unmount } = render(<Results run={one} />);
    expect(screen.queryByRole("tablist")).toBeNull();
    unmount();
    const many = run();
    many.results = [many.results[0], many.results[1], { command: "SELECT", rowsAffected: 1, columns: [{ name: "z", type: "text" }], rows: [["last"]], truncated: false }, { command: "COMMIT", rowsAffected: 0, columns: null, rows: null, truncated: false }];
    render(<Results run={many} />);
    expect(screen.getAllByRole("tab")[2]).toHaveAttribute("aria-selected", "true");
    expect(screen.getByText("last")).toBeInTheDocument();
  });

  it("board tabs: the chosen one reads by its background, no stroke; no class from styles.css", async () => {
    const user = userEvent.setup();
    const { container } = render(<Results run={run()} />);
    const list = screen.getByRole("tablist", { name: "Results by statement" });
    const tabs = within(list).getAllByRole("tab");
    expect(tabs[0]).toHaveAttribute("aria-selected", "true");
    expect(tabs[0]).toHaveClass("aria-selected:bg-surface-3", "aria-selected:text-t1");
    expect(strokeOffenders(tabs[0].className)).toEqual([]);
    // Panel tied to the chosen tab.
    const panel = screen.getByRole("tabpanel");
    expect(tabs[0]).toHaveAttribute("aria-controls", panel.id);
    expect(panel).toHaveAttribute("aria-labelledby", tabs[0].id);
    // Arrows: the next tab is chosen.
    tabs[0].focus();
    await user.keyboard("{ArrowRight}");
    expect(tabs[1]).toHaveAttribute("aria-selected", "true");
    expect(tabs[1]).toHaveFocus();
    expect(await legacyClasses(container)).toEqual([]);
  });

  it("says when results were dropped", () => {
    render(<Results run={run({ truncated: true })} />);
    expect(screen.getByText(/results were dropped/i)).toBeInTheDocument();
  });

  it("shows nothing without a result", () => {
    const { container } = render(<Results run={run({ results: [] })} />);
    expect(container).toBeEmptyDOMElement();
  });
});
