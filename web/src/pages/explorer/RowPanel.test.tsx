import { describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import RowPanel from "./RowPanel";
import { legacyClasses } from "../../testkit/legacy";
import type { DbColumn } from "../../api-types";

const col = (name: string, over: Partial<DbColumn> = {}): DbColumn => ({
  name, type: "text", nullable: true, default: null, comment: null, identity: "", generated: "", expression: null, ...over,
});

type P = Partial<Parameters<typeof RowPanel>[0]>;
const panel = (p: P = {}) => (
  <RowPanel table="t" columns={[col("a")]} mode="insert" error={null} busy={false} onSubmit={() => {}} onClose={() => {}} {...p} />
);
const group = (n: string) => screen.getByRole("radiogroup", { name: n });

describe("RowPanel", () => {
  // Cases taken from RowDialog.test.tsx (dialog box replaced by the panel).
  it("default, NULL, value", async () => {
    const onSubmit = vi.fn();
    const user = userEvent.setup();
    render(panel({
      table: "clients",
      columns: [col("id", { type: "integer", nullable: false, default: "nextval('s')" }), col("nom"), col("email"), col("calc", { generated: "stored" })],
      onSubmit,
    }));
    expect(within(group("id")).getByRole("radio", { name: "default" })).toBeChecked();
    expect(within(group("nom")).getByRole("radio", { name: "value" })).toBeChecked();
    expect(within(group("id")).getByRole("radio", { name: "NULL" })).toBeDisabled();
    expect(screen.queryByRole("radiogroup", { name: "calc" })).not.toBeInTheDocument();
    await user.type(screen.getByRole("textbox", { name: "Value of nom" }), "Alice");
    await user.click(within(group("email")).getByRole("radio", { name: "NULL" }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(onSubmit).toHaveBeenCalledWith({ id: { default: true }, nom: "Alice", email: null }, false);
  });

  it("nullable non-text column without a default: NULL by default", () => {
    render(panel({ columns: [col("n", { type: "integer" }), col("req", { type: "integer", nullable: false })] }));
    expect(within(group("n")).getByRole("radio", { name: "NULL" })).toBeChecked();
    expect(within(group("req")).getByRole("radio", { name: "value" })).toBeChecked();
  });

  it("typing in a field selects the value mode", async () => {
    const user = userEvent.setup();
    render(panel({ columns: [col("a", { default: "'x'" })], error: "Boom" }));
    expect(screen.getByRole("alert")).toHaveTextContent("Boom");
    await user.type(screen.getByRole("textbox", { name: "Value of a" }), "z");
    expect(screen.getByRole("radio", { name: "value" })).toBeChecked();
  });

  it("non-modal titled panel; name, type, required and default per field", () => {
    render(panel({
      table: "clients",
      columns: [
        col("id", { type: "bigint", nullable: false, identity: "by_default" }),
        col("nom", { nullable: false }),
        col("cree", { type: "timestamp", nullable: false, default: "now()" }),
        col("note"),
      ],
    }));
    const dlg = screen.getByRole("dialog", { name: "New row" });
    expect(dlg.tagName).toBe("ASIDE");
    expect(dlg).toHaveAttribute("aria-modal", "false");
    const field = (n: string) => screen.getByRole("group", { name: n });
    expect(field("id")).toHaveTextContent("bigint");
    expect(field("id")).toHaveTextContent("Default: auto");
    expect(field("id")).not.toHaveTextContent("required");
    expect(field("nom")).toHaveTextContent("required");
    expect(field("cree")).toHaveTextContent("Default: now()");
    expect(field("cree")).not.toHaveTextContent("required");
    expect(field("note")).not.toHaveTextContent("required");
    expect(field("note")).not.toHaveTextContent("Default");
  });

  it("design system side panel: no class from styles.css, no veil", async () => {
    const { container } = render(panel({ columns: [col("id", { type: "integer", identity: "always", nullable: false }), col("nom", { default: "'x'" })], error: "Boom", note: "Note" }));
    const dlg = screen.getByRole("dialog", { name: "New row" });
    expect(await legacyClasses(container)).toEqual([]);
    // Non-modal: no veil covering the grid.
    expect(dlg.parentElement).toBe(container);
    render(panel({ mode: "view", initial: { a: "1" } }));
    expect(await legacyClasses(document.body)).toEqual([]);
  });

  it("Escape outside the panel does not close it (non-modal)", async () => {
    const onClose = vi.fn();
    const user = userEvent.setup();
    render(<><button>Grid</button>{panel({ onClose })}</>);
    screen.getByRole("button", { name: "Grid" }).focus();
    await user.keyboard("{Escape}");
    expect(onClose).not.toHaveBeenCalled();
  });

  it("focus on the first editable field (not one set to default)", () => {
    render(panel({ columns: [col("id", { type: "integer", nullable: false, default: "nextval('s')" }), col("nom")] }));
    expect(screen.getByRole("textbox", { name: "Value of nom" })).toHaveFocus();
  });

  it("Save and new: again = true; Cancel and Escape close", async () => {
    const onSubmit = vi.fn();
    const onClose = vi.fn();
    const user = userEvent.setup();
    render(panel({ onSubmit, onClose }));
    await user.type(screen.getByRole("textbox", { name: "Value of a" }), "x");
    await user.click(screen.getByRole("button", { name: "Save and new" }));
    expect(onSubmit).toHaveBeenCalledWith({ a: "x" }, true);
    await user.keyboard("{Escape}");
    expect(onClose).toHaveBeenCalledTimes(1);
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onClose).toHaveBeenCalledTimes(2);
  });

  it("busy: buttons disabled, no submit and no close on Escape", async () => {
    const onSubmit = vi.fn();
    const onClose = vi.fn();
    const user = userEvent.setup();
    render(panel({ busy: true, onSubmit, onClose }));
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save and new" })).toBeDisabled();
    await user.type(screen.getByRole("textbox", { name: "Value of a" }), "x{Enter}{Escape}");
    expect(onSubmit).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
  });

  it("initial (duplicate): values, NULL and default carried over", async () => {
    const onSubmit = vi.fn();
    const user = userEvent.setup();
    render(panel({
      columns: [col("id", { type: "integer", nullable: false }), col("nom"), col("note")],
      initial: { id: { default: true }, nom: "Alice", note: null },
      onSubmit,
    }));
    expect(within(group("id")).getByRole("radio", { name: "default" })).toBeChecked();
    expect(screen.getByRole("textbox", { name: "Value of nom" })).toHaveValue("Alice");
    expect(within(group("note")).getByRole("radio", { name: "NULL" })).toBeChecked();
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(onSubmit).toHaveBeenCalledWith({ id: { default: true }, nom: "Alice", note: null }, false);
  });

  it("view mode: read-only, NULL distinct, generated columns included, no save", async () => {
    const onClose = vi.fn();
    const user = userEvent.setup();
    render(panel({
      mode: "view",
      columns: [col("id", { type: "integer" }), col("nom"), col("calc", { generated: "stored" })],
      initial: { id: "1", nom: null, calc: "x" },
      onClose,
    }));
    expect(screen.getByRole("dialog", { name: "Row of t" })).toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: "Value of id" })).toHaveAttribute("readonly");
    expect(screen.getByRole("textbox", { name: "Value of id" })).toHaveValue("1");
    expect(screen.getByRole("textbox", { name: "Value of nom" })).toHaveAttribute("placeholder", "NULL");
    expect(screen.getByRole("textbox", { name: "Value of calc" })).toHaveValue("x");
    expect(screen.queryByRole("radiogroup")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Save" })).not.toBeInTheDocument();
    await user.click(screen.getAllByRole("button", { name: "Close" })[0]);
    expect(onClose).toHaveBeenCalled();
  });
});
