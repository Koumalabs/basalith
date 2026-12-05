import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import ModulesPage from "./ModulesPage";
import { fakeServer, json, mockFetch, NEXT_TEXT, setVisibility, type FakeServer } from "./testFixture";
import { legacyClasses } from "../../testkit/legacy";

let srv: FakeServer;
beforeEach(() => {
  setVisibility("visible");
  srv = fakeServer();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const renderPage = () => render(<MemoryRouter><ModulesPage /></MemoryRouter>);

describe("ModulesPage", () => {
  it("title Modules, the modules card and nothing else", async () => {
    mockFetch(srv);
    renderPage();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Modules");
    const card = await screen.findByRole("region", { name: "Modules" });
    expect(within(card).getByRole("heading", { level: 2 })).toHaveAttribute("id", "srv-mods");
    for (const id of ["srv-svcs", "srv-cfg", "srv-updates"]) expect(document.getElementById(id)).toBeNull();
    expect(screen.queryByRole("region", { name: "Verdict" })).toBeNull();
  });

  it("disabled module: badge, sentence, no service, command to enable it", async () => {
    mockFetch(srv);
    renderPage();
    const card = (await screen.findByRole("heading", { name: "Backups", level: 3 })).closest("article")!;
    expect(within(card).getByText("Disabled")).toHaveAttribute("data-tone", "mute");
    expect(card).toHaveTextContent("no automatic backup");
    expect(within(card).getByText("back up your databases yourself, if you want to")).toHaveClass("text-warn");
    expect(card).toHaveTextContent("No service while the module is disabled.");
    expect(within(card).getByText("sudo basalith module enable backups")).toBeInTheDocument();
  });

  it("enabled module: badge, services on one line, channels, command to disable it", async () => {
    mockFetch(srv);
    renderPage();
    const card = (await screen.findByRole("heading", { name: "Alerts", level: 3 })).closest("article")!;
    expect(within(card).getByText("Enabled")).toHaveAttribute("data-tone", "ok");
    expect(card).toHaveTextContent(`basalith-alerts.timer · ${NEXT_TEXT}`);
    expect(card).toHaveTextContent("Channels: ntfy, email");
    expect(within(card).getByText("sudo basalith module disable alerts")).toBeInTheDocument();
  });

  it("404: no inventory yet", async () => {
    srv.inventoryStatus = 404;
    mockFetch(srv);
    renderPage();
    expect(await screen.findByText("No inventory yet. It arrives within a minute of the install or update.")).toBeInTheDocument();
  });

  it("inventory 200 s old: banner, command, cards grayed", async () => {
    srv.snap.ageSeconds = 200;
    mockFetch(srv);
    const { container } = renderPage();
    const note = await screen.findByText("Inventory stopped for 3 min");
    expect(note.closest('[role="note"]')).toHaveTextContent("sudo systemctl status basalith-inventory.timer");
    expect(container.querySelector("[data-stale]")).toContainElement(screen.getByRole("region", { name: "Modules" }));
  });

  it("age moves without a response: banner at 190 s, announced", async () => {
    vi.useFakeTimers();
    const f = mockFetch(srv);
    renderPage();
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    const live = screen.getByTestId("stale-live");
    expect(live.textContent).toBe("");
    f.mockImplementation(async () => json({ error: { code: "internal", message: "Internal error, see the console log." } }, 500));
    await act(async () => { await vi.advanceTimersByTimeAsync(150_000); });
    expect(screen.getByText("Inventory stopped for 3 min")).toBeInTheDocument();
    expect(live).toHaveTextContent("Inventory stopped");
    expect(screen.getByRole("alert")).toHaveTextContent("Internal error, see the console log.");
  });

  it("no styles.css class, stopped inventory banner included", async () => {
    srv.snap.ageSeconds = 200;
    mockFetch(srv);
    const { container } = renderPage();
    await screen.findByText("Inventory stopped for 3 min");
    await screen.findByRole("region", { name: "Modules" });
    expect(await legacyClasses(container)).toEqual([]);
  });
});
