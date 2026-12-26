import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import type { UpdateAttempt, UpdatesResponse, UpdatesState, UpdateStatus } from "../../api-types";
import UpdatesCard from "./UpdatesCard";
import { legacyClasses } from "../../testkit/legacy";
import { traits } from "../../testkit/traits";

const NOW = new Date(2026, 10, 17, 10, 0, 0);
const local = (d: number, h: number, m = 0) => new Date(2026, 10, d, h, m, 0).toISOString();

function state(over: Partial<UpdatesState> = {}): UpdatesState {
  return {
    checkedAt: local(17, 2, 30),
    basalith: { status: "ok", installed: "v1.4.1", latest: "v1.4.1", securitySince: "", postgres: "18.6", pgbouncer: "1.24.1", summary: "", security: false },
    postgres: { status: "ok", embedded: "18.6", upstream: "18.6" },
    reboot: { required: false },
    ubuntu: { status: "ok", unattended: true, securityPending: 0 },
    ...over,
  };
}
const basalith = (over: Partial<UpdatesState["basalith"]>) => ({ basalith: { ...state().basalith, ...over } });

let body: UpdatesResponse;
function mockFetch() {
  const f = vi.fn(async (url: string) => {
    void url;
    return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
  });
  vi.stubGlobal("fetch", f);
  return f;
}
const respond = (s: UpdatesState | null, attempts: UpdateAttempt[] = [], auto = true, network = true, autoReboot = false) => {
  body = { state: s, attempts, auto, network, autoReboot, hour: "04:00" };
  mockFetch();
};
const renderCard = () => render(<MemoryRouter><UpdatesCard /></MemoryRouter>);
const card = async () => {
  const h = await screen.findByRole("heading", { name: "Updates" });
  expect(h).toHaveAttribute("id", "srv-updates");
  const sec = h.closest("section")! as HTMLElement;
  await vi.waitFor(() => expect(sec.querySelector("[data-upd-body]")).not.toBeNull());
  return sec;
};
const panel = (c: HTMLElement) => c.querySelector<HTMLElement>("[data-upd-panel]")!;
const version = (p: HTMLElement) => within(p).getByText("Basalith", { selector: "[data-upd-comp] b" }).closest("li")!;
const row = (c: HTMLElement, label: string) => within(c).getByText(label, { selector: "[data-upd-row] b" }).closest("li")! as HTMLElement;

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("UpdatesCard", () => {
  // The state of Basalith itself is the title of the panel (UpdatePanel.test.tsx).
  it.each<[UpdateStatus, Partial<UpdatesState["basalith"]>, string]>([
    ["ok", {}, "Basalith is up to date"],
    ["ok", { latest: "v1.5.0" }, "Basalith v1.5.0 is available"],
    ["warning", { latest: "v1.4.3", security: true }, "Basalith v1.4.3 is available"],
    ["warning", {}, "Basalith needs attention"],
    ["error", { latest: "", error: "unable to check: timed out" }, "The check for a new version failed"],
    ["not-configured", { latest: "" }, "No version source configured"],
    ["disabled", {}, "Network check turned off"],
    ["", {}, "Basalith: unknown state"],
  ])("Basalith %s: status as text", async (st, over, text) => {
    respond(state(basalith({ status: st, ...over })));
    renderCard();
    const p = panel(await card());
    expect(within(p).getByRole("heading", { level: 3 })).toHaveTextContent(text);
    expect(p.querySelector("svg")).not.toBeNull();
    expect(version(p)).toHaveTextContent("v1.4.1");
    if (over.error) expect(p).toHaveTextContent(over.error);
  });

  it("binary built from a commit: the commit is shown, not unknown", async () => {
    body = { state: state(basalith({ status: "not-configured", installed: "", latest: "" })), attempts: [], auto: true, network: true, hour: "04:00", build: "9d28bb9-dirty" };
    mockFetch();
    renderCard();
    const v = version(panel(await card()));
    expect(v).toHaveTextContent("9d28bb9-dirty (not a published version)");
    expect(v).not.toHaveTextContent("unknown");
  });

  it("build that is not a commit: ignored", async () => {
    body = { state: state(basalith({ status: "not-configured", installed: "", latest: "" })), attempts: [], auto: true, network: true, hour: "04:00", build: "<b>x</b>" };
    mockFetch();
    renderCard();
    expect(version(panel(await card()))).toHaveTextContent("unknown");
  });

  it("no version at all: unknown", async () => {
    respond(state(basalith({ status: "not-configured", installed: "", latest: "" })));
    renderCard();
    expect(version(panel(await card()))).toHaveTextContent("unknown");
  });

  it("Postgres, reboot and Ubuntu: status as text", async () => {
    respond(state({
      postgres: { status: "warning", embedded: "18.6", upstream: "18.7", detail: "Postgres 18.7 is out, Basalith ships 18.6: waiting for a Basalith version." },
      reboot: { required: true, since: local(14, 6), packages: ["libc6", "linux-image-6.8.0-50-generic"] },
      ubuntu: { status: "warning", unattended: true, securityPending: 3, pendingSince: local(12, 6) },
    }));
    renderCard();
    const c = await card();
    expect(row(c, "Postgres")).toHaveTextContent("needs attention");
    expect(row(c, "Postgres")).toHaveTextContent("Postgres 18.7 is out");
    expect(row(c, "Restart")).toHaveTextContent("requested since Nov 14");
    expect(row(c, "Restart")).toHaveTextContent("libc6, linux-image-6.8.0-50-generic");
    expect(row(c, "Ubuntu fixes")).toHaveTextContent("3 Ubuntu security fixes pending since Nov 12");
  });

  // Same threshold as the alert and the banner: 24 h.
  it("reboot requested 28 h ago: needs attention; 22 h ago: information", async () => {
    respond(state({ reboot: { required: true, since: local(16, 6) } }));
    const { unmount } = renderCard();
    expect(row(await card(), "Restart").querySelector("svg")).toHaveAttribute("data-tone", "warn");
    unmount();
    respond(state({ reboot: { required: true, since: local(16, 12) } }));
    renderCard();
    expect(row(await card(), "Restart").querySelector("svg")).toHaveAttribute("data-tone", "info");
  });

  it("all good: each row says so", async () => {
    respond(state());
    renderCard();
    const c = await card();
    expect(row(c, "Postgres")).toHaveTextContent("up to date");
    expect(row(c, "Restart")).toHaveTextContent("none requested");
    expect(row(c, "Ubuntu fixes")).toHaveTextContent("installed on their own");
    expect(within(c).queryByText("sudo basalith upgrade")).toBeNull();
  });

  it("Ubuntu: check failed", async () => {
    respond(state({ ubuntu: { status: "error", unattended: true, securityPending: 0 } }));
    renderCard();
    expect(row(await card(), "Ubuntu fixes")).toHaveTextContent("fix count unreadable");
  });

  it("version summary shown as text", async () => {
    respond(state(basalith({ status: "warning", latest: "v1.4.3", security: true, summary: "<b>Postgres 18.7</b>: fixes a vulnerability" })));
    renderCard();
    const c = await card();
    expect(c).toHaveTextContent("<b>Postgres 18.7</b>: fixes a vulnerability");
    expect(c.querySelector("[data-upd-sum] b")?.textContent).not.toBe("Postgres 18.7");
  });

  it("security due, by hand: the command", async () => {
    respond(state(basalith({ status: "warning", latest: "v1.4.3", security: true })), [], false);
    renderCard();
    const c = await card();
    expect(within(c).getByText("sudo basalith upgrade", { selector: "code" })).toBeInTheDocument();
    expect(within(c).getByText("sudo basalith module enable updates", { selector: "code" })).toBeInTheDocument();
  });

  it("security due, automatic: when, and how to stop it", async () => {
    respond(state(basalith({ status: "warning", latest: "v1.4.3", security: true })));
    renderCard();
    const c = await card();
    expect(c).toHaveTextContent("Will install tonight at 04:00 (server time).");
    expect(c).toHaveTextContent("Security updates install on their own every night at 04:00 (server time). To stop installing them on their own:");
    // Installed tonight, or now by hand: the button when the server offers it, the command anyway.
    expect(within(c).getByText("sudo basalith upgrade", { selector: "code" })).toBeInTheDocument();
    expect(within(c).getByText("sudo basalith module disable updates", { selector: "code" })).toBeInTheDocument();
  });

  it("network off, module enabled: says so, without offering \"module enable\"", async () => {
    respond(state(basalith({ status: "disabled" })), [], false, false);
    renderCard();
    const c = await card();
    expect(c).toHaveTextContent("Network check turned off (BASALITH_UPDATES_NETWORK=off): nothing installs on its own.");
    expect(within(c).queryByText(/module (enable|disable) updates/, { selector: "code" })).toBeNull();
  });

  it("network off while the last state is not \"disabled\": the response is authoritative", async () => {
    respond(state(), [], false, false);
    renderCard();
    expect(await card()).toHaveTextContent("BASALITH_UPDATES_NETWORK=off");
  });

  it("settings unreadable: says so, without promising an install", async () => {
    body = { state: state(basalith({ status: "warning", latest: "v1.4.3", security: true })), attempts: [], auto: false, network: false, hour: "", settingsUnreadable: true };
    mockFetch();
    renderCard();
    const c = await card();
    expect(c).toHaveTextContent("Settings unreadable");
    expect(within(c).getByRole("heading", { level: 3, name: "Schedule" })).toBeInTheDocument();
    expect(c).not.toHaveTextContent(/tonight|every night/);
    expect(within(c).getByText("sudo basalith upgrade", { selector: "code" })).toBeInTheDocument();
  });

  it.each<[boolean, string, string]>([
    [false, "Off", "sudo basalith updates auto-reboot on"],
    [true, "On", "sudo basalith updates auto-reboot off"],
  ])("automatic restart %s: shows %s and the command to copy, no control", async (on, status, cmd) => {
    respond(state(), [], true, true, on);
    renderCard();
    const c = await card();
    const r = row(c, "Automatic restart");
    expect(r).toHaveTextContent(status);
    expect(within(c).getByText(cmd, { selector: "code" })).toBeInTheDocument();
    expect(within(c).queryByRole("switch")).toBeNull();
    expect(within(c).queryByRole("checkbox")).toBeNull();
    expect(c.querySelectorAll("input, select")).toHaveLength(0);
  });

  it("automatic restart on, automatic updates on: says when it restarts", async () => {
    respond(state(), [], true, true, true);
    renderCard();
    const r = row(await card(), "Automatic restart");
    expect(r).toHaveTextContent("On");
    expect(r).toHaveTextContent("Basalith restarts the server at night when Ubuntu asks for it.");
  });

  it.each<[boolean, boolean]>([
    [false, true],
    [false, false],
  ])("automatic restart on, but automatic updates off (auto %s, network %s): nothing restarts", async (auto, network) => {
    respond(state(), [], auto, network, true);
    renderCard();
    const r = row(await card(), "Automatic restart");
    expect(r).toHaveTextContent("On");
    expect(r).toHaveTextContent("Allowed, but automatic updates are off: nothing restarts the server.");
    expect(r).not.toHaveTextContent("Basalith restarts the server");
  });

  it("automatic restart shown even before the first check", async () => {
    respond(null);
    renderCard();
    expect(row(await card(), "Automatic restart")).toHaveTextContent("Off");
  });

  it("settings unreadable: no claim about the automatic restart", async () => {
    body = { state: state(), attempts: [], auto: false, network: false, autoReboot: false, hour: "", settingsUnreadable: true };
    mockFetch();
    renderCard();
    const r = row(await card(), "Automatic restart");
    expect(r).toHaveTextContent("unknown");
    expect(within(await card()).queryByText(/auto-reboot/, { selector: "code" })).toBeNull();
  });

  it("normal version: the command to install it", async () => {
    respond(state(basalith({ latest: "v1.5.0" })));
    renderCard();
    expect(within(await card()).getByText("sudo basalith upgrade", { selector: "code" })).toBeInTheDocument();
  });

  it("latest 10 attempts, each result as text", async () => {
    const results: UpdateAttempt["result"][] = ["installed", "failed", "blocked", "restarted", "announced"];
    const attempts: UpdateAttempt[] = Array.from({ length: 12 }, (_, i) => ({
      at: local(16 - i, 4, 1), version: i === 3 ? undefined : "v1.4.3", result: results[i % 5], reason: `reason ${i}`,
      downtimeSeconds: i === 0 ? 12 : i === 5 ? 6 : undefined, held: i === 5 ? true : undefined,
    }));
    respond(state(), attempts);
    renderCard();
    const c = await card();
    const items = c.querySelectorAll("[data-upd-hist] li");
    expect(items).toHaveLength(10);
    expect(items[0]).toHaveTextContent("Nov 16 at 04:01");
    expect(items[0]).toHaveTextContent("installed");
    expect(items[0]).toHaveTextContent("downtime: 12 s");
    // PgBouncer held the requests: they waited, no downtime.
    expect(items[5]).toHaveTextContent("requests waited 6 s");
    expect(items[5]).not.toHaveTextContent("downtime");
    expect(items[1]).toHaveTextContent("failed");
    expect(items[1]).toHaveTextContent("reason 1");
    expect(items[2]).toHaveTextContent("blocked");
    expect(items[3]).toHaveTextContent("restart started");
    expect(items[4]).toHaveTextContent("install it yourself");
    expect(c).not.toHaveTextContent("reason 10");
  });

  it("history unreadable: said in text", async () => {
    body = { state: state(), attempts: [], attemptsUnreadable: true, auto: true, network: true, hour: "04:00" };
    mockFetch();
    renderCard();
    const c = await card();
    const note = within(c).getByText("attempt history unreadable", { exact: false });
    expect(note.tagName).toBe("P");
    expect(c).not.toHaveTextContent("No attempt yet.");
  });

  it("not checked yet", async () => {
    respond(null);
    renderCard();
    const c = await card();
    expect(c).toHaveTextContent("Not checked yet");
    expect(c).toHaveTextContent("No attempt yet.");
  });

  it("read failing: says so, without breaking the page", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ error: { code: "internal", message: "Internal error, see the console log." } }), { status: 500, headers: { "Content-Type": "application/json" } })));
    renderCard();
    expect(await card()).toHaveTextContent("Could not read: Internal error, see the console log.");
  });

  // The state is read from the background, the icon and the text: no stroke,
  // even neutral, on rows and sections (only the focus-visible: ring is allowed).
  it("updates without a stroke", async () => {
    respond(state({ reboot: { required: true, since: local(16, 6) } }), [{ at: local(16, 4), result: "installed" }], false);
    renderCard();
    const c = await card();
    // The rows, all their content included; the sections themselves (a command
    // to copy keeps the CodeBlock frame).
    const rows = [...c.querySelectorAll("[data-upd-row]")];
    const sects = [...c.querySelectorAll("[data-upd-sect]")];
    expect(rows).toHaveLength(4);
    expect(sects).toHaveLength(2);
    for (const el of rows) expect(traits(el, true), el.textContent ?? "").toEqual([]);
    for (const el of [c.querySelector("[data-upd-body]")!, c.querySelector("[data-upd-rows]")!, ...sects]) expect(traits(el), el.textContent ?? "").toEqual([]);
    expect(await legacyClasses(c)).toEqual([]);
  });
});
