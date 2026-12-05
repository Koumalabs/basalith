import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import Sparkline, { activityLabel } from "./Sparkline";
import { legacyClasses } from "../testkit/legacy";

describe("Sparkline", () => {
  it("aria-label with the formatted maximum", () => {
    render(<Sparkline values={[1, 12.34, 3]} ariaLabel="Activity over 24 h: maximum 12.3 queries/s" />);
    expect(screen.getByRole("img", { name: "Activity over 24 h: maximum 12.3 queries/s" })).toBeInTheDocument();
  });

  it("a null value cuts the line", () => {
    const { container } = render(<Sparkline values={[1, null, 3]} ariaLabel="x" />);
    expect(container.querySelectorAll("path")).toHaveLength(2);
  });

  it("renders nothing without a known value", () => {
    expect(render(<Sparkline values={[]} ariaLabel="x" />).container).toBeEmptyDOMElement();
    expect(render(<Sparkline values={[null, null]} ariaLabel="x" />).container).toBeEmptyDOMElement();
  });

  it("single value: a point", () => {
    const { container } = render(<Sparkline values={[5]} ariaLabel="x" />);
    expect(container.querySelectorAll("path")).toHaveLength(1);
  });

  it("stroke in t2, no style attribute and no styles.css class; className is added", async () => {
    const { container } = render(<Sparkline values={[1, 2, 3]} ariaLabel="x" className="h-11" />);
    expect(container.querySelector("path")).toHaveAttribute("stroke", "var(--color-t2)");
    expect(container.querySelector("svg")?.getAttribute("class")).toContain("h-11");
    expect(container.querySelector("[style]")).toBeNull();
    expect(await legacyClasses(container)).toEqual([]);
  });

  it.each([["ok", "brand"], ["warn", "warn"], ["err", "err"]] as const)("tone %s: stroke in the color of token %s and a light area below", (tone, token) => {
    const { container } = render(<Sparkline values={[1, 2, 3]} ariaLabel="x" tone={tone} />);
    const line = container.querySelector("path[data-line]")!;
    expect(line).toHaveAttribute("stroke", `var(--color-${token})`);
    const area = container.querySelector("path[data-area]")!;
    expect(area).toHaveAttribute("fill", `var(--color-${token})`);
    expect(area.getAttribute("d")).toMatch(/Z$/);
    expect(container.querySelector("[style]")).toBeNull();
  });

  it("without a tone: no area", () => {
    const { container } = render(<Sparkline values={[1, 2, 3]} ariaLabel="x" />);
    expect(container.querySelector("path[data-area]")).toBeNull();
  });

  it("all at 0: flat plot, no NaN", () => {
    const { container } = render(<Sparkline values={[0, 0, 0]} ariaLabel="x" />);
    expect(container.querySelector("path")?.getAttribute("d")).not.toContain("NaN");
  });
});

describe("activityLabel", () => {
  const fmt = (n: number) => (Math.round(n * 10) / 10).toString();
  it("formats with the en-US decimal point", () => {
    expect(activityLabel([1, 12.34, null], fmt)).toBe("Activity over 24 h: maximum 12.3 queries/s");
  });
  it("null without a value", () => {
    expect(activityLabel(undefined, fmt)).toBeNull();
    expect(activityLabel([null], fmt)).toBeNull();
  });
});
