import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import ConfigPage from "./ConfigPage";
import { fakeServer, mockFetch, setVisibility, urls, type FakeServer } from "./testFixture";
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

const renderPage = () => render(<MemoryRouter initialEntries={["/server/configuration"]}><ConfigPage /></MemoryRouter>);

describe("ConfigPage: old anchors", () => {
  it("an old anchor opens the page without redirecting or scrolling", async () => {
    mockFetch(srv);
    render(
      <MemoryRouter initialEntries={["/server/configuration#srv-mods"]}>
        <Routes>
          <Route path="/server/configuration" element={<ConfigPage />} />
          <Route path="*" element={<p>redirected</p>} />
        </Routes>
      </MemoryRouter>,
    );
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Configuration");
    expect(await screen.findByRole("region", { name: "Configuration" })).toBeInTheDocument();
    expect(screen.queryByText("redirected")).toBeNull();
  });
});

describe("ConfigPage: content", () => {
  it("title Configuration, the configuration card; no more Modules, Services or Updates", async () => {
    const f = mockFetch(srv);
    renderPage();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Configuration");
    const card = await screen.findByRole("region", { name: "Configuration" });
    expect(within(card).getByRole("heading", { level: 2 })).toHaveAttribute("id", "srv-cfg");
    // Each group is a small card: CardHeader and its h3 title.
    expect(within(card).getByRole("heading", { name: "Server", level: 3 }).parentElement).toHaveAttribute("data-card-header");
    for (const id of ["srv-mods", "srv-svcs", "srv-updates"]) expect(document.getElementById(id)).toBeNull();
    for (const name of ["Modules", "Services", "Updates"]) expect(screen.queryByRole("heading", { name, level: 2 })).toBeNull();
    expect(urls(f)).not.toContain("/api/v1/server/updates");
  });

  it("no checks: no verdict, no failure, no fix (they are on Health)", async () => {
    srv.snap.checks = [
      { id: "cert", title: "Certificate", status: "failed", detail: "expired since Nov 10, 2026", fix: "Run sudo basalith cert renew --force.", blocking: true },
    ];
    mockFetch(srv);
    const { container } = renderPage();
    await screen.findByRole("region", { name: "Configuration" });
    expect(screen.queryByRole("region", { name: "Verdict" })).toBeNull();
    expect(screen.queryByRole("region", { name: "Server checks" })).toBeNull();
    expect(screen.queryByText("expired since Nov 10, 2026")).toBeNull();
    expect(container.querySelector("[data-srv-fails]")).toBeNull();
  });

  it("inventory 200 s old: banner, command, configuration grayed", async () => {
    srv.snap.ageSeconds = 200;
    mockFetch(srv);
    const { container } = renderPage();
    const note = await screen.findByText("Inventory stopped for 3 min");
    expect(note.closest('[role="note"]')).toHaveTextContent("sudo systemctl status basalith-inventory.timer");
    expect(container.querySelector("[data-stale]")).toContainElement(screen.getByRole("region", { name: "Configuration" }));
  });

  it("groups, monospace values, Postgres error in the group header", async () => {
    mockFetch(srv);
    renderPage();
    const pg = await screen.findByRole("region", { name: "Postgres" });
    expect(pg.querySelector("[data-card-header]")).toHaveTextContent("Postgres is not responding; settings unreadable");
    expect(within(pg).getByText("5432")).toHaveClass("font-mono");
    expect(within(screen.getByRole("region", { name: "Server" })).getByText("db.exemple.fr")).toHaveClass("font-mono");
  });

  it("copy button on monospace values only, never on a secret", async () => {
    srv.snap.config = [{ id: "pooler", title: "Pooler", rows: [
      { label: "Port", value: "6432", mono: true, secret: false },
      { label: "TLS", value: "Let's Encrypt", mono: false, secret: false },
      { label: "Authentication password", value: "set", mono: true, secret: true },
    ] }];
    mockFetch(srv);
    renderPage();
    const pooler = await screen.findByRole("region", { name: "Pooler" });
    expect(within(pooler).getAllByRole("button").map((b) => b.getAttribute("aria-label"))).toEqual(["Copy Port"]);
  });

  it("at a glance: address, pooler and TLS, certificate, Postgres and its cap; missing = \"–\"", async () => {
    const row = (label: string, value: string) => ({ label, value, mono: true, secret: false });
    srv.snap.config = [
      { id: "server", title: "Server", rows: [row("Public address", "db.exemple.fr")] },
      { id: "postgres", title: "Postgres", rows: [row("Version", "18.6"), row("max_connections", "100")] },
      { id: "pooler", title: "Pooler", rows: [row("Port", "6432"), row("TLS", "Let's Encrypt")] },
      { id: "certificate", title: "Certificate", rows: [row("End date", "2099-02-12")] },
    ];
    mockFetch(srv);
    renderPage();
    const facts = await screen.findByLabelText("At a glance");
    const text = (dt: string) => within(facts).getByText(dt).nextElementSibling?.textContent;
    expect(text("Public address")).toBe("db.exemple.fr");
    expect(text("Pooler")).toBe("6432· TLS Let's Encrypt");
    expect(text("Certificate")).toBe("until Feb 12, 2099");
    expect(within(facts).getByText("Certificate").nextElementSibling?.querySelector(".bg-brand")).not.toBeNull();
    expect(text("Postgres")).toBe("18.6· 100 max connections");

    srv.snap.config = [{ id: "certificate", title: "Certificate", rows: [row("End date", "2000-01-01")] }];
    cleanup();
    mockFetch(srv);
    renderPage();
    const facts2 = await screen.findByLabelText("At a glance");
    const t2 = (dt: string) => within(facts2).getByText(dt).nextElementSibling;
    expect(t2("Certificate")?.querySelector(".bg-err")).not.toBeNull();
    expect(t2("Public address")?.textContent).toBe("–");
    expect(t2("Pooler")?.textContent).toBe("–");
  });

  it("no primary button", async () => {
    mockFetch(srv);
    const { container } = renderPage();
    await screen.findByRole("region", { name: "Configuration" });
    // Primary button: solid green background (buttonClass primary).
    expect(container.querySelector(".bg-brand-solid")).toBeNull();
  });

  it("404: no inventory yet", async () => {
    srv.inventoryStatus = 404;
    mockFetch(srv);
    renderPage();
    expect(await screen.findByText("No inventory yet. It arrives within a minute of the install or update.")).toBeInTheDocument();
  });

  it("no styles.css class, stopped inventory banner included", async () => {
    srv.snap.ageSeconds = 200;
    mockFetch(srv);
    const { container } = renderPage();
    await screen.findByText("Inventory stopped for 3 min");
    await screen.findByRole("region", { name: "Configuration" });
    expect(await legacyClasses(container)).toEqual([]);
  });
});
