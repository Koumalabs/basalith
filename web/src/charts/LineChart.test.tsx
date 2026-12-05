import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import LineChart from "./LineChart";
import { clockLabel, niceTop, tick } from "./Axes";
import { legacyClasses } from "../testkit/legacy";

const starts = ["2026-11-12T10:00:00Z", "2026-11-12T10:01:00Z", "2026-11-12T10:02:00Z"];

describe("LineChart", () => {
  it("a null value cuts the line into two segments", () => {
    const { container } = render(
      <LineChart series={[{ label: "CPU", values: [10, null, 30], unit: "%" }]} starts={starts} ariaLabel="CPU" />,
    );
    expect(container.querySelectorAll("path")).toHaveLength(2);
  });

  it("the aria-label gives the average and the maximum", () => {
    render(<LineChart series={[{ label: "CPU", values: [10, 26, 90, null], unit: "%" }]} starts={[...starts, "x"]} ariaLabel="CPU" />);
    expect(screen.getByRole("img", { name: "CPU: average 42%, maximum 90%" })).toBeInTheDocument();
  });

  it("empty series", () => {
    render(<LineChart series={[{ label: "CPU", values: [null, null], unit: "%" }]} starts={starts} ariaLabel="CPU" />);
    expect(screen.getByText("No readings yet.")).toBeInTheDocument();
  });

  it("the set maximum is drawn dashed, outside the segments", () => {
    const { container } = render(
      <LineChart series={[{ label: "Connections", values: [1, 2, 3], unit: "" }]} starts={starts} max={40} ariaLabel="Connections" />,
    );
    expect(container.querySelectorAll("path")).toHaveLength(1);
    expect(container.querySelector("line[stroke-dasharray]")).not.toBeNull();
  });

  it("two series, one without readings", () => {
    render(
      <LineChart
        series={[{ label: "Postgres", values: [1, 3, 2], unit: "" }, { label: "Pooler", values: [null, null, null], unit: "" }]}
        starts={starts}
        ariaLabel="Errors"
      />,
    );
    expect(screen.getByRole("img", { name: "Errors: Postgres average 2, maximum 3; Pooler no readings" })).toBeInTheDocument();
  });

  it("a single value: a point, no phantom average", () => {
    const { container } = render(<LineChart series={[{ label: "CPU", values: [null, 7, null], unit: "%" }]} starts={starts} ariaLabel="CPU" />);
    expect(container.querySelectorAll("path")).toHaveLength(1);
    expect(screen.getByRole("img", { name: "CPU: average 7%, maximum 7%" })).toBeInTheDocument();
  });

  it("all values at 0: plotted, not 'no readings'", () => {
    const { container } = render(<LineChart series={[{ label: "CPU", values: [0, 0, 0], unit: "%" }]} starts={starts} ariaLabel="CPU" />);
    expect(container.querySelectorAll("path")).toHaveLength(1);
    expect(screen.getByRole("img", { name: "CPU: average 0%, maximum 0%" })).toBeInTheDocument();
  });

  it("strokes on tokens: curve in t2, axis in t3, no style attribute and no styles.css class", async () => {
    const { container } = render(
      <LineChart series={[{ label: "Time", values: [1, 2, 3], unit: "ms" }]} starts={starts} markAt={1} markLabel="mark" ariaLabel="Time" />,
    );
    for (const p of container.querySelectorAll("path")) expect(p).toHaveAttribute("stroke", "var(--color-t2)");
    expect(container.querySelector("[data-axis]")).toHaveAttribute("stroke", "var(--color-t3)");
    expect(container.querySelector("[style]")).toBeNull();
    expect(await legacyClasses(container)).toEqual([]);
  });

  it("className is added to the plot (height chosen by the page)", () => {
    render(<LineChart series={[{ label: "CPU", values: [1, 2], unit: "%" }]} starts={starts} ariaLabel="CPU" className="h-14" />);
    expect(screen.getByRole("img").getAttribute("class")).toContain("h-14");
  });

  it("mark: a .mk line at the given slice, and its label", () => {
    const { container } = render(
      <LineChart series={[{ label: "Time", values: [1, 2, 3], unit: "ms" }]} starts={starts} markAt={2} markLabel="14:20 · slowdown started" ariaLabel="Time" />,
    );
    expect(container.querySelectorAll("[data-mark]")).toHaveLength(1);
    expect(screen.getByText("14:20 · slowdown started")).toBeInTheDocument();
  });

  it("without a mark: no .mk line", () => {
    const { container } = render(<LineChart series={[{ label: "Time", values: [1, 2, 3], unit: "ms" }]} starts={starts} ariaLabel="Time" />);
    expect(container.querySelectorAll("[data-mark]")).toHaveLength(0);
  });

  it("axes: 3 value ticks with unit, 4 time marks HH:MM", () => {
    const t0 = new Date(2026, 10, 12, 23, 5).getTime();
    const ts = Array.from({ length: 10 }, (_, i) => new Date(t0 + i * 60_000).toISOString());
    const { container } = render(
      <LineChart series={[{ label: "Time", values: [0.2, 2.6, 1, 1, 1, 1, 1, 1, 1, 1], unit: "ms" }]} starts={ts} ariaLabel="Time" axes />,
    );
    const values = [...container.querySelectorAll("[data-value-tick]")].map((e) => e.textContent);
    expect(values).toEqual(["4 ms", "2 ms", "0"]);
    const times = [...container.querySelectorAll("[data-time-tick]")].map((e) => e.textContent);
    expect(times).toEqual([0, 3, 6, 9].map((i) => clockLabel(ts[i])));
    expect(times[0]).toBe("23:05");
    for (const t of times) expect(t).toMatch(/^\d{2}:\d{2}$/);
    // Positions through the DOM (CSP): the first on the left, the last on the right.
    const ticks = container.querySelectorAll<HTMLElement>("[data-time-tick]");
    expect(ticks[0].style.left).toBe("0%");
    expect(ticks[3].style.left).toBe("100%");
    // Grid: top and middle, plus the bottom axis.
    expect(container.querySelectorAll("[data-grid]")).toHaveLength(2);
  });

  it("axes: the labels stay outside the SVG (no stretched text)", () => {
    const { container } = render(<LineChart series={[{ label: "CPU", values: [1, 2, 3], unit: "%" }]} starts={starts} ariaLabel="CPU" axes />);
    expect(container.querySelector("svg text")).toBeNull();
    expect(container.querySelectorAll("[data-value-tick]")).toHaveLength(3);
    // Three slices: three time marks, no duplicate.
    expect(container.querySelectorAll("[data-time-tick]")).toHaveLength(3);
  });

  it("without axes: no ticks and no grid, render unchanged", () => {
    const { container } = render(<LineChart series={[{ label: "CPU", values: [1, 2, 3], unit: "%" }]} starts={starts} ariaLabel="CPU" />);
    expect(container.querySelectorAll("[data-value-tick], [data-time-tick], [data-grid], [data-axes]")).toHaveLength(0);
    expect(container.firstElementChild?.tagName.toLowerCase()).toBe("svg");
    expect(container.querySelector("[data-axis]")).toHaveAttribute("x1", "4");
  });

  it("rounded top: round middle", () => {
    expect([0, 0.4, 1, 2.6, 3, 9.6, 12, 94, 0.05].map(niceTop)).toEqual([2, 0.4, 2, 4, 4, 10, 20, 100, 0.06]);
  });

  const ticksOf = (values: number[], unit: string) => {
    const { container, unmount } = render(<LineChart series={[{ label: "T", values, unit }]} starts={starts.slice(0, values.length)} ariaLabel="T" axes />);
    const out = [...container.querySelectorAll("[data-value-tick]")].map((e) => (e.textContent ?? "").replace(/\s/g, " "));
    unmount();
    return out;
  };

  it("ticks under a millisecond: decimals taken from the step, distinct and exact", () => {
    expect(ticksOf([0.01, 0.03], "ms")).toEqual(["0.04 ms", "0.02 ms", "0"]);
    expect(ticksOf([0.02, 0.08], "ms")).toEqual(["0.08 ms", "0.04 ms", "0"]);
    expect(ticksOf([0.2, 0.4], "ms")).toEqual(["0.4 ms", "0.2 ms", "0"]);
    expect(ticksOf([0.5, 0.9], "ms")).toEqual(["1 ms", "0.5 ms", "0"]);
  });

  it("ticks beyond a second: in seconds; thousands separated", () => {
    expect(ticksOf([3000, 12000], "ms")).toEqual(["20 s", "10 s", "0"]);
    expect(ticksOf([100, 900], "ms")).toEqual(["1,000 ms", "500 ms", "0"]);
    expect(ticksOf([10, 1500], "")).toEqual(["2,000", "1,000", "0"]);
    expect(tick(3, 3, "")).toBe("3");
  });

  it("ticks: fixed-width column (plots aligned from one card to the next)", () => {
    const { container } = render(<LineChart series={[{ label: "T", values: [1, 2], unit: "ms" }]} starts={starts} ariaLabel="T" axes />);
    expect(container.querySelector("[data-axes]")).toHaveClass("grid-cols-[3.25rem_minmax(0,1fr)]");
  });
});
