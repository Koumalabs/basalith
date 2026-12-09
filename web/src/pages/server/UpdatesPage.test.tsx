import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import UpdatesPage from "./UpdatesPage";
import { json, urls } from "./testFixture";
import { legacyClasses } from "../../testkit/legacy";
import { traits } from "../../testkit/traits";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

describe("UpdatesPage", () => {
  it("title Updates, the updates card, no inventory", async () => {
    const f = vi.fn(async (url: string) => {
      if (String(url) === "/api/v1/server/updates") return json({ state: null, attempts: [], auto: true, network: true, hour: "04:00" });
      return json({ postgresVersion: "17.2" });
    });
    vi.stubGlobal("fetch", f);
    render(<MemoryRouter><UpdatesPage /></MemoryRouter>);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Updates");
    const card = screen.getByRole("region", { name: "Updates" });
    expect(within(card).getByRole("heading", { level: 2 })).toHaveAttribute("id", "srv-updates");
    await screen.findByText("Postgres 17.2");
    for (const id of ["srv-mods", "srv-svcs", "srv-cfg"]) expect(document.getElementById(id)).toBeNull();
    expect(urls(f).some((u) => u.startsWith("/api/v1/server/inventory"))).toBe(false);
  });

  it("updates without a stroke", async () => {
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      if (String(url) === "/api/v1/server/updates") return json({
        state: {
          checkedAt: "2026-11-17T02:30:00Z",
          basalith: { status: "warning", installed: "v1.4.1", latest: "v1.4.3", securitySince: "", postgres: "18.6", pgbouncer: "1.24.1", summary: "fixes a vulnerability", security: true },
          postgres: { status: "ok", embedded: "18.6", upstream: "18.6" },
          reboot: { required: true, since: "2026-11-14T06:00:00Z" },
          ubuntu: { status: "ok", unattended: true, securityPending: 0 },
        },
        attempts: [{ at: "2026-11-16T04:01:00Z", result: "installed" }], auto: false, network: true, hour: "04:00",
      });
      return json({ postgresVersion: "17.2" });
    }));
    const { container } = render(<MemoryRouter><UpdatesPage /></MemoryRouter>);
    const card = screen.getByRole("region", { name: "Updates" });
    await vi.waitFor(() => expect(card.querySelectorAll("[data-upd-row]")).toHaveLength(5));
    // The page, the card of its section: no more border or shadow than the card.
    const page = card.parentElement!;
    expect(traits(page)).toEqual([]);
    for (const el of card.querySelectorAll("[data-upd-row]")) expect(traits(el, true), el.textContent ?? "").toEqual([]);
    for (const el of card.querySelectorAll("[data-upd-sect], [data-upd-rows], [data-upd-body]")) expect(traits(el), el.textContent ?? "").toEqual([]);
    expect(await legacyClasses(container)).toEqual([]);
  });
});
