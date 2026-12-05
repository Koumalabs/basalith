import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createRef } from "react";
import { describe, expect, it, vi } from "vitest";
import { Field } from "./Field";
import { fieldFrameClass, Input, inputClass, PasswordInput, Select, Textarea } from "./Input";

describe("Input", () => {
  it("fieldFrameClass: the focus frame of fields, from a single source", () => {
    const c = fieldFrameClass("rounded-md");
    for (const k of ["border-line-2", "hover:border-line-3", "focus-within:border-brand-line", "focus-within:ring-3", "focus-within:ring-brand-soft", "rounded-md"]) expect(c.split(" "), k).toContain(k);
    render(<Input aria-label="Name" />);
    const frame = screen.getByLabelText("Name").parentElement!;
    for (const k of ["focus-within:border-brand-line", "focus-within:ring-brand-soft"]) expect(frame).toHaveClass(k);
  });

  it("passes the ref to the input", () => {
    const ref = createRef<HTMLInputElement>();
    render(<Input ref={ref} aria-label="x" />);
    expect(ref.current).toBe(screen.getByLabelText("x"));
  });

  it("sizes 26 and 32 px", () => {
    expect(inputClass({ size: "sm" })).toContain("h-[26px]");
    expect(inputClass()).toContain("h-8");
  });

  it("Select keeps the value", async () => {
    const onChange = vi.fn();
    render(
      <Select aria-label="s" defaultValue="a" onChange={onChange} prefix="schema">
        <option value="a">A</option>
        <option value="b">B</option>
      </Select>,
    );
    await userEvent.selectOptions(screen.getByLabelText("s"), "b");
    expect(screen.getByLabelText<HTMLSelectElement>("s").value).toBe("b");
    expect(onChange).toHaveBeenCalled();
  });

  it("PasswordInput toggles", async () => {
    render(<PasswordInput aria-label="mdp" />);
    expect(screen.getByLabelText("mdp")).toHaveAttribute("type", "password");
    await userEvent.click(screen.getByRole("button", { name: "Show" }));
    expect(screen.getByLabelText("mdp")).toHaveAttribute("type", "text");
    expect(screen.getByRole("button", { name: "Hide" })).toBeInTheDocument();
  });

  it("Monospace Textarea", () => {
    render(<Textarea aria-label="t" />);
    expect(screen.getByLabelText("t").className).toContain("font-mono");
  });

  it("merges aria-describedby of the caller and of the Field", () => {
    render(
      <Field label="Name" hint="Help">
        <Input aria-describedby="perso" />
      </Field>,
    );
    const ids = (screen.getByLabelText("Name").getAttribute("aria-describedby") ?? "").split(" ");
    expect(ids).toContain("perso");
    expect(ids).toContain(screen.getByText("Help").id);
  });

  it("native inputClass: focus: without focus-within", () => {
    const c = inputClass();
    expect(c).toContain("focus:ring-brand-soft");
    expect(c).not.toContain("focus-within");
  });
});
