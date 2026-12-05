import { afterEach, describe, expect, it } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { legacyClasses } from "../testkit/legacy";
import { Code, CopyButton } from "./Code";

afterEach(() => {
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: undefined });
});

describe("CopyButton (Connect)", () => {
  it("takes the 'copied' class after a successful copy", async () => {
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: async () => {} } });
    render(<CopyButton text="abc" size="md" />);
    const button = screen.getByRole("button", { name: "Copy" });
    expect(button).not.toHaveAttribute("data-state");
    fireEvent.click(button);
    await waitFor(() => expect(button).toHaveAttribute("data-state", "copied"));
    const done = button;
    expect(done).toHaveTextContent(/^Copied$/);
    expect(done.querySelector("svg.lucide-check")).not.toBeNull();
    // "Copied": the only state that carries green.
    expect(done).toHaveClass("border-brand-line", "text-brand");
  });

  it("failure: no 'copied' class", async () => {
    render(<CopyButton text="abc" />);
    fireEvent.click(screen.getByRole("button", { name: "Copy" }));
    expect(await screen.findByText("Copy failed")).not.toHaveAttribute("data-state");
  });

  it("size sm by default, md on request", () => {
    render(<><CopyButton text="a" label="Small" /><CopyButton text="b" label="Medium" size="md" /></>);
    expect(screen.getByRole("button", { name: "Small" })).toHaveClass("h-[26px]");
    expect(screen.getByRole("button", { name: "Medium" })).toHaveClass("h-[30px]");
  });
});

describe("Code (Connect)", () => {
  it("lines numbered in CSS, highlighting kept, copy of the given text, named region", async () => {
    const writeText = async () => {};
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
    const { container } = render(<Code code={'A="1"\nB=2'} copyText="real" lang="env" label="env" />);
    const region = screen.getByRole("region", { name: "env" });
    const lines = region.querySelectorAll("pre [data-line]");
    expect(lines).toHaveLength(2);
    // The number is CSS content: neither copied nor read.
    expect(lines[0].textContent).toBe('A="1"');
    expect(lines[0].className).toContain("before:content-[counter(ln)]");
    expect(region.querySelector(".syn-key")).toHaveTextContent("A");
    expect(region.querySelector(".syn-str")).toHaveTextContent('"1"');
    // The button is to the right of the code, on the same row (owner feedback, 2026-11-16).
    const button = screen.getByRole("button", { name: "Copy" });
    expect(region.querySelector("pre")!.compareDocumentPosition(button) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(await legacyClasses(container)).toEqual([]);
  });
});
