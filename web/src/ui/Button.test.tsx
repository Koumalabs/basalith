import { fireEvent, render, screen } from "@testing-library/react";
import { createRef } from "react";
import { describe, expect, it, vi } from "vitest";
import { ACTIVE_CLASSES, Button, ButtonGroup, buttonClass, Segmented, SEGMENTED_ACTIVE_CLASSES, type ButtonVariant } from "./Button";
import { strokeOffenders } from "./guards";

const VARIANTES: ButtonVariant[] = ["primary", "secondary", "ghost", "danger", "danger-solid", "link"];

describe("Button", () => {
  it("ref points to the <button>", () => {
    const ref = createRef<HTMLButtonElement>();
    render(<Button ref={ref}>Create</Button>);
    expect(ref.current).toBe(screen.getByRole("button", { name: "Create" }));
    expect(ref.current).toBeInstanceOf(HTMLButtonElement);
  });
  it("roles", () => {
    for (const variant of VARIANTES) {
      const c = buttonClass({ variant });
      expect(c, variant).toContain("hover:");
      expect(c, variant).toContain("active:");
      expect(c, variant).toContain("disabled:");
      expect(c, variant).toContain("focus-visible:outline-brand");
    }
  });

  // Taken from styles.test ("discreet danger"): a dangerous button stays
  // red on hover and press, its text never turns neutral.
  it("danger: stays red on hover and press", () => {
    const c = buttonClass({ variant: "danger" });
    expect(c).toContain("text-err-text");
    expect(c).not.toMatch(/(hover|active):text-(?!err)/);
  });

  it("aria-disabled cuts hover, press and click", () => {
    const fn = vi.fn();
    render(
      <Button aria-disabled="true" onClick={fn}>
        Go
      </Button>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Go" }));
    expect(fn).not.toHaveBeenCalled();
    const c = buttonClass();
    expect(c).toContain("aria-disabled:pointer-events-none");
    expect(c).toContain("aria-disabled:opacity-45");
    for (const k of c.split(/\s+/).filter((x) => /(^|:)(hover|active):/.test(x))) {
      expect(k.startsWith("enabled:"), k).toBe(true);
    }
  });

  it("disabled solid danger stays readable", () => {
    const c = buttonClass({ variant: "danger-solid" });
    expect(c).toContain("disabled:opacity-100");
    expect(c).toContain("disabled:text-err-text");
  });

  it("pressed without a colored stroke", () => {
    expect(strokeOffenders(ACTIVE_CLASSES)).toEqual([]);
    expect(strokeOffenders(buttonClass({ pressed: true, variant: "secondary" }).replace(/\S*copied\S*/g, ""))).toEqual(
      [],
    );
    render(<Button pressed>Filters</Button>);
    expect(screen.getByRole("button", { name: "Filters" })).toHaveAttribute("aria-pressed", "true");
  });

  it("copied", () => {
    render(<Button copied>Copied</Button>);
    const b = screen.getByRole("button", { name: "Copied" });
    expect(b).toHaveAttribute("data-state", "copied");
    expect(b.className).toContain("text-brand");
  });

  it("loading", () => {
    render(<Button loading>Submit</Button>);
    const b = screen.getByRole("button", { name: "Submit" });
    expect(b).toHaveAttribute("aria-busy", "true");
    expect(b).toBeDisabled();
  });

  it("type=button by default", () => {
    render(<Button>Ok</Button>);
    expect(screen.getByRole("button", { name: "Ok" })).toHaveAttribute("type", "button");
  });
});

describe("Segmented", () => {
  it("sets aria-pressed and notifies", () => {
    const fn = vi.fn();
    render(
      <Segmented
        aria-label="Vue"
        value="a"
        onChange={fn}
        options={[
          { value: "a", label: "A" },
          { value: "b", label: "B" },
        ]}
      />,
    );
    expect(screen.getByRole("button", { name: "A" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: "B" })).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(screen.getByRole("button", { name: "B" }));
    expect(fn).toHaveBeenCalledWith("b");
    expect(screen.getAllByRole("group")).toHaveLength(1);
    expect(strokeOffenders(SEGMENTED_ACTIVE_CLASSES)).toEqual([]);
  });
});

describe("ButtonGroup", () => {
  it("inner corners at 0 and overlapping borders", () => {
    render(
      <ButtonGroup>
        <Button>Copy</Button>
        <Button aria-label="More">v</Button>
      </ButtonGroup>,
    );
    const g = screen.getByRole("group");
    expect(g.className).toContain("[&>*:not(:first-child)]:-ml-px");
    expect(g.className).toContain("[&>*:not(:first-child)]:rounded-l-none");
    expect(g.className).toContain("[&>*:not(:last-child)]:rounded-r-none");
    expect(g.children).toHaveLength(2);
  });

  it("kbd, primary press, spinner", () => {
    expect(buttonClass()).toContain("[&_kbd]:font-mono");
    expect(buttonClass({ variant: "primary" })).toContain("enabled:active:bg-brand-solid-press");
    expect(buttonClass({ variant: "primary" })).toContain("[&_kbd]:text-white/70");
  });
});
