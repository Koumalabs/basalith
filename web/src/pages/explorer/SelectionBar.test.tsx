import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import SelectionBar, { ConfirmDelete } from "./SelectionBar";

const bar = (count: number) =>
  render(<SelectionBar count={count} busy={false} copied="idle" onDuplicate={() => {}} onCopyJSON={() => {}} onDelete={() => {}} />);

describe("SelectionBar", () => {
  it("count follows the English plural: 1 and 2 rows selected", () => {
    const one = bar(1);
    expect(screen.getByText("1 row selected")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Duplicate" })).toBeInTheDocument();
    one.unmount();
    bar(2);
    expect(screen.getByText("2 rows selected")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Duplicate" })).not.toBeInTheDocument();
  });

  it("copy status: copied and failed", () => {
    const { rerender } = render(<SelectionBar count={2} busy={false} copied="ok" onDuplicate={() => {}} onCopyJSON={() => {}} onDelete={() => {}} />);
    expect(screen.getByRole("status")).toHaveTextContent("JSON copied");
    rerender(<SelectionBar count={2} busy={false} copied="fail" onDuplicate={() => {}} onCopyJSON={() => {}} onDelete={() => {}} />);
    expect(screen.getByRole("status")).toHaveTextContent("Copy failed");
  });
});

describe("ConfirmDelete", () => {
  it("title follows the English plural: 1 and 2 rows, with the caution kept", () => {
    const one = render(<ConfirmDelete table="Order Items" count={1} busy={false} onConfirm={() => {}} onClose={vi.fn()} />);
    expect(screen.getByText("Delete 1 row from Order Items?")).toBeInTheDocument();
    expect(screen.getByText("This cannot be undone.")).toBeInTheDocument();
    one.unmount();
    render(<ConfirmDelete table="Order Items" count={2} busy={false} onConfirm={() => {}} onClose={vi.fn()} />);
    expect(screen.getByText("Delete 2 rows from Order Items?")).toBeInTheDocument();
  });

  it("busy: the button says Deleting…", () => {
    render(<ConfirmDelete table="t" count={2} busy onConfirm={() => {}} onClose={() => {}} />);
    expect(screen.getByRole("button", { name: /Deleting/ })).toBeInTheDocument();
  });
});
