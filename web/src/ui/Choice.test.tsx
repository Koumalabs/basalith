import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createRef, useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { ACTIVE_CLASSES, Checkbox, ChoiceCard, Radio, Switch, SWITCH_ON_CLASSES } from "./Choice";
import { strokeOffenders } from "./guards";

function Sw() {
  const [on, setOn] = useState(false);
  return <Switch checked={on} onChange={setOn} label="Alerts" />;
}

describe("Choice", () => {
  it("Checkbox passes its ref (object or function) and keeps the partial state", () => {
    const obj = createRef<HTMLInputElement>();
    const seen: (HTMLInputElement | null)[] = [];
    const { rerender } = render(<Checkbox ref={obj} checked={false} indeterminate onChange={() => {}} aria-label="Object" />);
    expect(obj.current).toBe(screen.getByRole("checkbox", { name: "Object" }));
    expect(obj.current!.indeterminate).toBe(true);
    const fn = (el: HTMLInputElement | null) => { seen.push(el); };
    rerender(<Checkbox ref={fn} checked={false} onChange={() => {}} aria-label="Object" />);
    expect(seen.at(-1)).toBe(screen.getByRole("checkbox", { name: "Object" }));
    // Stable ref: a new render with the same function does not call it again.
    const n = seen.length;
    rerender(<Checkbox ref={fn} checked onChange={() => {}} aria-label="Object" />);
    expect(seen.length).toBe(n);
  });

  it("Partial Checkbox", () => {
    render(<Checkbox checked={false} indeterminate onChange={() => {}} label="All" />);
    expect((screen.getByLabelText("All") as HTMLInputElement).indeterminate).toBe(true);
  });

  it("Checkbox calls onChange", async () => {
    const fn = vi.fn();
    render(<Checkbox checked={false} onChange={fn} label="Yes" />);
    await userEvent.click(screen.getByLabelText("Yes"));
    expect(fn).toHaveBeenCalled();
  });

  it("Radio and ChoiceCard are native radios", () => {
    render(
      <>
        <Radio name="a" value="1" checked onChange={() => {}} label="One" />
        <ChoiceCard name="b" value="x" checked={false} onChange={() => {}} title="Title" description="Details" />
      </>,
    );
    expect(screen.getByRole("radio", { name: "One" })).toBeChecked();
    expect(screen.getByRole("radio", { name: /Title/ })).not.toBeChecked();
  });

  it("Switch on the keyboard", async () => {
    render(<Sw />);
    const sw = screen.getByRole("switch", { name: "Alerts" });
    expect(sw).toHaveAttribute("aria-checked", "false");
    sw.focus();
    await userEvent.keyboard(" ");
    expect(sw).toHaveAttribute("aria-checked", "true");
  });

  it("choices without a colored stroke", () => {
    expect(strokeOffenders(ACTIVE_CLASSES)).toEqual([]);
    expect(ACTIVE_CLASSES).not.toContain("bg-brand");
    expect(SWITCH_ON_CLASSES).toContain("aria-checked:bg-brand-solid");
  });

  it("classes actually rendered without a colored stroke", () => {
    const { container } = render(
      <>
        <Checkbox checked onChange={() => {}} label="A" />
        <Checkbox checked={false} indeterminate onChange={() => {}} label="B" />
        <Radio name="r" value="1" checked onChange={() => {}} label="C" />
        <ChoiceCard name="c" value="1" checked onChange={() => {}} title="D" />
      </>,
    );
    const els = Array.from(container.querySelectorAll("*"));
    expect(els.length).toBeGreaterThan(0);
    for (const el of els) {
      const cls = el.getAttribute("class") ?? "";
      expect(strokeOffenders(cls), cls).toEqual([]);
    }
  });

  it("ChoiceCard: a single focus ring, the card's", () => {
    render(
      <>
        <Radio name="a" value="1" checked onChange={() => {}} label="Alone" />
        <ChoiceCard name="b" value="x" checked={false} onChange={() => {}} title="Carte" />
      </>,
    );
    const inCard = screen.getByRole("radio", { name: /Carte/ });
    // The global ring (:focus-visible of index.css) is turned off explicitly.
    expect(inCard).toHaveClass("focus-visible:outline-none");
    expect(inCard.className).not.toMatch(/focus-visible:outline-(2|brand)/);
    expect(inCard.closest("label")).toHaveClass("has-focus-visible:outline-2", "has-focus-visible:outline-brand");
    // Outside a card, the radio keeps its own ring.
    expect(screen.getByRole("radio", { name: "Alone" })).toHaveClass("focus-visible:outline-2", "focus-visible:outline-brand");
  });

  it("chosen ChoiceCard keeps surface-3 on hover", () => {
    const { container } = render(<ChoiceCard name="c" value="1" checked onChange={() => {}} title="D" />);
    const cls = container.querySelector("label")!.className;
    expect(cls).toContain("not-has-checked:hover:bg-surface-2");
    expect(cls.split(/\s+/)).not.toContain("hover:bg-surface-2");
  });

  it("indeterminate goes back to false", () => {
    const { rerender } = render(<Checkbox checked={false} indeterminate onChange={() => {}} label="T" />);
    const el = screen.getByLabelText("T") as HTMLInputElement;
    expect(el.indeterminate).toBe(true);
    rerender(<Checkbox checked={false} indeterminate={false} onChange={() => {}} label="T" />);
    expect(el.indeterminate).toBe(false);
  });
});
