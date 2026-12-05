import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import Filters from "./Filters";
import { legacyClasses } from "../../testkit/legacy";

describe("Filters", () => {
  it("contains + empty gives the exact RowsQuery body", async () => {
    const onApply = vi.fn();
    const user = userEvent.setup();
    render(<Filters columns={["name", "email"]} applied={[]} onApply={onApply} />);
    await user.click(screen.getByRole("button", { name: "Filter" }));
    await user.click(screen.getByRole("button", { name: "+ Filter" }));
    await user.selectOptions(screen.getByRole("combobox", { name: "Operator of filter 1" }), "contains");
    await user.type(screen.getByRole("textbox", { name: "Value of filter 1" }), "ab");
    await user.click(screen.getByRole("button", { name: "+ Filter" }));
    await user.selectOptions(screen.getByRole("combobox", { name: "Column of filter 2" }), "email");
    await user.selectOptions(screen.getByRole("combobox", { name: "Operator of filter 2" }), "is empty (NULL)");
    expect(screen.queryByRole("textbox", { name: "Value of filter 2" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Apply" }));
    expect(onApply).toHaveBeenCalledWith([
      { column: "name", op: "contains", value: "ab" },
      { column: "email", op: "is_null" },
    ]);
  });

  it("offers the nine operators", async () => {
    const user = userEvent.setup();
    render(<Filters columns={["a"]} applied={[]} onApply={() => {}} />);
    await user.click(screen.getByRole("button", { name: "Filter" }));
    await user.click(screen.getByRole("button", { name: "+ Filter" }));
    const labels = [...screen.getByRole("combobox", { name: "Operator of filter 1" }).querySelectorAll("option")].map((o) => o.textContent);
    expect(labels).toEqual(["equals", "not equal", "contains", "is empty (NULL)", "is not empty", "<", "≤", ">", "≥"]);
  });

  it("button and panel: no class from styles.css", async () => {
    const user = userEvent.setup();
    const { container } = render(<Filters columns={["a"]} applied={[{ column: "a", op: "eq", value: "1" }]} onApply={() => {}} />);
    await user.click(screen.getByRole("button", { name: "Filter (1)" }));
    expect(screen.getByRole("form", { name: "Filters" })).toBeInTheDocument();
    expect(await legacyClasses(container)).toEqual([]);
  });
});
