import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { legacyClasses } from "../../testkit/legacy";
import Verdict, { VerdictLine } from "./Verdict";

describe("Verdict", () => {
  it("announces only the level change, not every refresh", () => {
    const { rerender } = render(<Verdict level="ok" title="All good" lines={["Mean time 4 ms"]} />);
    const live = screen.getByRole("status");
    expect(live).toBeEmptyDOMElement();
    expect(screen.getByRole("region", { name: "Verdict" })).not.toHaveAttribute("role", "status");

    rerender(<Verdict level="ok" title="All good" lines={["Mean time 5 ms"]} />);
    expect(screen.getByRole("status")).toBeEmptyDOMElement();

    rerender(<Verdict level="alert" title="In alert" lines={["Mean time 500 ms"]} />);
    expect(screen.getByRole("status")).toHaveTextContent("In alert");

    rerender(<Verdict level="alert" title="In alert" lines={["Mean time 600 ms"]} />);
    expect(screen.getByRole("status")).toHaveTextContent("In alert");
  });

  it.each([
    ["ok", "bg-brand-soft", "text-brand"],
    ["warning", "bg-warn-soft", "text-warn"],
    ["alert", "bg-err-soft", "text-err-text"],
  ] as const)("level %s: flat tint, icon in the color of the level", async (level, bg, ink) => {
    const { container } = render(<Verdict level={level} title="Title" lines={["Ligne"]} action={<button>See</button>} />);
    const v = screen.getByRole("region", { name: "Verdict" });
    expect(v).toHaveAttribute("data-level", level);
    expect(v).toHaveClass(bg);
    expect(v.querySelector("[data-verdict-icon]")).toHaveClass(ink);
    expect(screen.getByRole("heading", { level: 2, name: "Title" })).toBeInTheDocument();
    expect(await legacyClasses(container)).toEqual([]);
  });

  it("list: one bullet per line", () => {
    render(<Verdict level="warning" title="T" lines={["Un", "Deux"]} list />);
    expect(screen.getAllByRole("listitem").map((li) => li.textContent)).toEqual(["Un", "Deux"]);
  });
});

describe("VerdictLine", () => {
  it("announces only the level change, not a new finding", () => {
    const { rerender } = render(<VerdictLine level="warning" title="Slow for 12 min" text="3 errors in the past hour." />);
    expect(screen.getByRole("status")).toBeEmptyDOMElement();

    rerender(<VerdictLine level="warning" title="Slow for 13 min" text="5 errors in the past hour." />);
    expect(screen.getByRole("status")).toBeEmptyDOMElement();

    rerender(<VerdictLine level="alert" title="Alert" text="41 errors in the past hour." />);
    expect(screen.getByRole("status")).toHaveTextContent("Alert");

    rerender(<VerdictLine level="alert" title="Alert" text="60 errors in the past hour." />);
    expect(screen.getByRole("status")).toHaveTextContent(/^Alert$/);
  });

  it.each([
    ["ok", "bg-brand-soft", "text-brand", "ok"],
    ["warning", "bg-warn-soft", "text-warn", "warn"],
    ["alert", "bg-err-soft", "text-err-text", "err"],
  ] as const)("level %s: a tinted line, dot and level in its color, without a title", async (level, bg, ink, tone) => {
    const { container } = render(<VerdictLine level={level} title="Title" text="Cause" action={<button>See</button>} />);
    const v = screen.getByRole("region", { name: "Verdict" });
    expect(v).not.toHaveAttribute("role", "status");
    expect(v).toHaveAttribute("data-level", level);
    expect(v).toHaveClass(bg);
    expect(v).toHaveTextContent("TitleCauseSee");
    expect(v.querySelector("[data-tone]")).toHaveAttribute("data-tone", tone);
    expect(screen.getByText("Title")).toHaveClass(ink);
    expect(screen.queryByRole("heading")).toBeNull();
    expect(await legacyClasses(container)).toEqual([]);
  });

  it("without text or link: the level alone", () => {
    render(<VerdictLine level="ok" title="All good" />);
    expect(screen.getByRole("region", { name: "Verdict" })).toHaveTextContent(/^All good$/);
    expect(screen.queryByRole("button")).toBeNull();
  });
});
