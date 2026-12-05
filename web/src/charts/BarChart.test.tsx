import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import BarChart from "./BarChart";
import { clockLabel } from "./Axes";
import { legacyClasses } from "../testkit/legacy";

const HOUR = 3_600_000;
const t0 = new Date(2026, 10, 12, 0, 0).getTime();
const starts = Array.from({ length: 24 }, (_, i) => new Date(t0 + i * HOUR).toISOString());

describe("BarChart", () => {
  it("one bar per non-zero slice, in the warning color, with axes", async () => {
    const values = Array.from({ length: 24 }, (_, i) => (i === 22 ? 3 : i === 23 ? 1 : 0));
    const { container } = render(<BarChart values={values} starts={starts} ariaLabel="Errors per hour over 24 h" />);
    const bars = container.querySelectorAll("[data-bar]");
    expect(bars).toHaveLength(2);
    for (const b of bars) expect(b).toHaveClass("fill-warn");
    expect(screen.getByRole("img", { name: "Errors per hour over 24 h: total 4, maximum 3" })).toBeInTheDocument();
    expect([...container.querySelectorAll("[data-value-tick]")].map((e) => e.textContent)).toEqual(["4", "2", "0"]);
    expect([...container.querySelectorAll("[data-time-tick]")].map((e) => e.textContent)).toEqual([0, 8, 15, 23].map((i) => clockLabel(starts[i])));
    expect(await legacyClasses(container)).toEqual([]);
  });

  it("no errors: no bar, axes anyway", () => {
    const { container } = render(<BarChart values={Array(24).fill(0)} starts={starts} ariaLabel="Errors" />);
    expect(container.querySelectorAll("[data-bar]")).toHaveLength(0);
    expect(container.querySelectorAll("[data-value-tick]")).toHaveLength(3);
  });
});
