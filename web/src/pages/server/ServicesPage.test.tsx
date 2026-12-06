import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import ServicesPage from "./ServicesPage";
import { fakeServer, mockFetch, NEXT_TEXT, setVisibility, urls, type FakeServer } from "./testFixture";
import { legacyClasses } from "../../testkit/legacy";

let srv: FakeServer;
beforeEach(() => {
  setVisibility("visible");
  srv = fakeServer();
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const renderPage = () => render(<MemoryRouter><ServicesPage /></MemoryRouter>);

describe("ServicesPage", () => {
  it("title Services, the services card and nothing else", async () => {
    mockFetch(srv);
    renderPage();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Services");
    const card = await screen.findByRole("region", { name: "Services" });
    expect(within(card).getByRole("heading", { level: 2 })).toHaveAttribute("id", "srv-svcs");
    for (const id of ["srv-mods", "srv-cfg", "srv-updates"]) expect(document.getElementById(id)).toBeNull();
  });

  it("services: core first, states in plain words, badges", async () => {
    mockFetch(srv);
    renderPage();
    const list = await screen.findByRole("region", { name: "Services" });
    const ids = Array.from(list.querySelectorAll("[data-svc-id]")).map((e) => e.textContent);
    expect(ids).toEqual([
      "basalith-postgres", "basalith-collector.service",
      "basalith-backup.service", "basalith-backup.timer",
      "basalith-alerts.service", "basalith-alerts.timer",
    ]);
    const row = (id: string) => within(list).getByText(id).closest("li")! as HTMLElement;
    expect(row("basalith-postgres")).toHaveTextContent("active for 3 d · restarted 4 times");
    expect(within(row("basalith-postgres")).getByText("Active")).toHaveAttribute("data-tone", "ok");
    expect(row("basalith-backup.timer")).toHaveTextContent("disabled with the backups module");
    expect(row("basalith-backup.timer").querySelector("[data-tone]")).toHaveAttribute("data-tone", "mute");
    expect(within(row("basalith-backup.timer")).queryByRole("button")).toBeNull();
    expect(row("basalith-alerts.service")).toHaveTextContent("missing: run sudo basalith upgrade");
    expect(row("basalith-alerts.service").querySelector("[data-tone]")).toHaveAttribute("data-tone", "err");
    expect(row("basalith-alerts.timer")).toHaveTextContent(`last run 2 h ago, succeeded · ${NEXT_TEXT}`);
    expect(row("basalith-alerts.timer").querySelector("[data-tone]")).toHaveAttribute("data-tone", "ok");
  });

  it("log: read on expanding only, read again on \"Refresh\"", async () => {
    const f = mockFetch(srv);
    renderPage();
    const row = await screen.findByRole("button", { name: /Postgres/ });
    expect(urls(f).some((u) => u.includes("logs/"))).toBe(false);
    expect(row).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(row);
    expect(row).toHaveAttribute("aria-expanded", "true");
    await screen.findByText("database system is ready");
    expect(urls(f).filter((u) => u.includes("logs/"))).toEqual(["/api/v1/server/inventory/logs/basalith-postgres"]);
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await vi.waitFor(() => expect(urls(f).filter((u) => u.includes("logs/"))).toHaveLength(2));
    // The re-read completes before the end of the test.
    await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
  });

  it.each([[500, "Internal error, see the console log."], [404, "No log for this service."]])("log failing (%d): message in an alert", async (code, text) => {
    srv.logStatus = code;
    mockFetch(srv);
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: /Postgres/ }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(text);
  });

  it("log: error lines tinted, detail lines removed, copy", async () => {
    mockFetch(srv);
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: /Postgres/ }));
    const fatal = await screen.findByText(/FATAL:/);
    expect(fatal.closest("li")).toHaveAttribute("data-err");
    expect(fatal.closest("li")).toHaveClass("bg-err-soft", "text-err-text");
    expect(screen.getByText("database system is ready").closest("li")).not.toHaveAttribute("data-err");
    const note = screen.getByText("Detail lines removed");
    expect(note.tagName).toBe("P");
    expect(note.nextElementSibling?.tagName).toBe("OL");
    expect(screen.getByRole("button", { name: "Copy log" })).toBeInTheDocument();
  });

  it("unfiltered log: no mention of removed lines", async () => {
    mockFetch(srv);
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: /Metrics collector/ }));
    await screen.findByText("inventory done");
    expect(screen.queryByText("Detail lines removed")).toBeNull();
  });

  it("inventory 200 s old: banner on this page too", async () => {
    srv.snap.ageSeconds = 200;
    mockFetch(srv);
    const { container } = renderPage();
    expect(await screen.findByText("Inventory stopped for 3 min")).toBeInTheDocument();
    expect(container.querySelector("[data-stale]")).toContainElement(screen.getByRole("region", { name: "Services" }));
  });

  // The .svc strip of a database home (4-column grid, border, shadow) also
  // applied to the rows of the Server Services page: each row took only a
  // quarter of the card, framed (owner's screenshot, 2026-11-16).
  it("a row takes the whole card", async () => {
    mockFetch(srv);
    renderPage();
    const card = await screen.findByRole("region", { name: "Services" });
    const items = Array.from(card.querySelectorAll("ul > li"));
    expect(items.length).toBeGreaterThanOrEqual(6);
    for (const li of items) {
      const cls = (li.getAttribute("class") ?? "").split(/\s+/);
      expect(cls, li.textContent ?? "").not.toContain("grid");
      expect(cls.filter((c) => /^shadow-|^mt-/.test(c)), li.textContent ?? "").toEqual([]);
    }
  });

  it("no styles.css class, open log included", async () => {
    mockFetch(srv);
    const { container } = renderPage();
    fireEvent.click(await screen.findByRole("button", { name: /Postgres/ }));
    await screen.findByText("database system is ready");
    expect(await legacyClasses(container)).toEqual([]);
  });
  describe("cache", () => {
    const MB = 1024 * 1024;
    const withCache = (c: object | null) => ({ postgresVersion: "17.2", cache: c });

    it("module on: memory used of the limit with its bar, clients, evicted keys; one read of /server", async () => {
      srv.server = withCache({ enabled: true, port: 6380, usedBytes: 42 * MB, maxBytes: 400 * MB, evictedKeys: 1234, clients: 12 });
      const f = mockFetch(srv);
      renderPage();
      const card = await screen.findByRole("region", { name: "Cache (Valkey)" });
      expect(card.textContent).toContain("port 6380");
      expect(card.textContent).toContain("42 MB");
      expect(card.textContent).toContain("400 MB");
      const bar = within(card).getByRole("progressbar", { name: "Memory used" });
      expect(bar).toHaveAttribute("aria-valuenow", String(42 * MB));
      expect(bar).toHaveAttribute("aria-valuemax", String(400 * MB));
      expect(card.textContent).toContain("12");
      expect(card.textContent).toContain("1,234");
      expect(card.textContent).toContain("since Valkey last started");
      expect(urls(f).filter((u) => u === "/api/v1/server")).toHaveLength(1);
    });

    it("a reading taken as Valkey restarted (zeros): no bar, no NaN", async () => {
      srv.server = withCache({ enabled: true, port: 6380, usedBytes: 0, maxBytes: 0, evictedKeys: 0, clients: 0 });
      mockFetch(srv);
      renderPage();
      const card = await screen.findByRole("region", { name: "Cache (Valkey)" });
      expect(within(card).queryByRole("progressbar")).toBeNull();
      expect(card.textContent).not.toMatch(/NaN|Infinity|undefined/);
      expect(card.textContent).toContain("0 B");
    });

    it("no recent reading: says so, no numbers", async () => {
      srv.server = withCache({ enabled: true, port: 6380, usedBytes: null, maxBytes: null, evictedKeys: null, clients: null });
      mockFetch(srv);
      renderPage();
      const card = await screen.findByRole("region", { name: "Cache (Valkey)" });
      expect(card.textContent).toContain("No recent reading of Valkey");
      expect(within(card).queryByRole("progressbar")).toBeNull();
      expect(card.textContent).not.toMatch(/NaN|null/);
    });

    it("module off: no cache card", async () => {
      srv.server = withCache(null);
      mockFetch(srv);
      renderPage();
      await screen.findByRole("region", { name: "Services" });
      expect(screen.queryByRole("region", { name: "Cache (Valkey)" })).toBeNull();
    });
  });
});
