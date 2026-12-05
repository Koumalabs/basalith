import { afterEach, describe, expect, it } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import CopyButton from "./CopyButton";
import { buttonClass } from "../../ui";

afterEach(() => {
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: undefined });
});

describe("CopyButton (base)", () => {
  it("takes the \"copied\" state after a successful copy", async () => {
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: async () => {} } });
    render(<CopyButton text="abc" />);
    const button = screen.getByRole("button", { name: "Copy" });
    expect(button).not.toHaveAttribute("data-state");
    expect(button.className).toBe(buttonClass());
    fireEvent.click(button);
    const done = await screen.findByRole("button", { name: "Copied" });
    expect(done).toHaveAttribute("data-state", "copied");
    expect(done.className).toBe(buttonClass({ copied: true }));
  });

  it("as an icon: quiet square button, label as name and tooltip", async () => {
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: async () => {} } });
    render(<CopyButton text="abc" icon />);
    const button = screen.getByRole("button", { name: "Copy" });
    expect(button).toHaveAttribute("title", "Copy");
    expect(button.className).toBe(buttonClass({ variant: "ghost", size: "sm", icon: true }));
    fireEvent.click(button);
    const done = await screen.findByRole("button", { name: "Copied" });
    expect(done).toHaveAttribute("data-state", "copied");
    expect(done).toHaveAttribute("title", "Copied");
  });

  it("failure: \"Copy failed\", without the copied state", async () => {
    render(<CopyButton text="abc" label="Copy log" />);
    fireEvent.click(screen.getByRole("button", { name: "Copy log" }));
    const failed = await screen.findByRole("button", { name: "Copy failed" });
    expect(failed).not.toHaveAttribute("data-state");
  });
});
