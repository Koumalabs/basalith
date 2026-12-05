import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import SecurityLine from "./SecurityLine";
import type { Notice } from "./notices";

const NOW = new Date(2026, 10, 17, 10, 0, 0);
const sec: Notice = { key: "security", kind: "security", title: "Security update: Basalith v1.4.3 (Postgres 18.7)", text: "Install it:", cmd: "sudo basalith upgrade", to: "/server/updates", actionable: true };
const renderLine = (n: Notice | undefined) => render(<MemoryRouter><SecurityLine notice={n} /></MemoryRouter>);

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  try { localStorage.clear(); } catch { /* */ }
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("SecurityLine", () => {
  it("says the update due and leads to its page", () => {
    renderLine(sec);
    expect(screen.getByRole("status")).toHaveTextContent(sec.title);
    expect(screen.getByRole("link", { name: "See how to install it" })).toHaveAttribute("href", "/server/updates");
  });

  it("without a security notice: nothing", () => {
    renderLine(undefined);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("hidden until tomorrow", async () => {
    renderLine(sec);
    await userEvent.click(screen.getByRole("button", { name: "Hide until tomorrow" }));
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    cleanup();
    renderLine(sec);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    cleanup();
    vi.setSystemTime(new Date(2026, 10, 18, 8, 0, 0));
    renderLine(sec);
    expect(screen.getByRole("status")).toHaveTextContent(sec.title);
  });

  it("hidden then page left open: comes back the next day without reloading", async () => {
    const { rerender } = renderLine(sec);
    await userEvent.click(screen.getByRole("button", { name: "Hide until tomorrow" }));
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    vi.setSystemTime(new Date(2026, 10, 18, 9, 0, 0));
    rerender(<MemoryRouter><SecurityLine notice={{ ...sec }} /></MemoryRouter>);
    expect(screen.getByRole("status")).toHaveTextContent(sec.title);
  });

  it("storage unavailable: the dismissal holds for the open page", async () => {
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("blocked"); });
    renderLine(sec);
    await userEvent.click(screen.getByRole("button", { name: "Hide until tomorrow" }));
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });
});
