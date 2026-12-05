import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { StrictMode } from "react";
import { MemoryRouter } from "react-router";
import AlertsPage from "./AlertsPage";
import { json, setVisibility } from "./testFixture";
import type { AlertsOutcome, AlertsResponse } from "../../api-types";
import { legacyClasses } from "../../testkit/legacy";
import { traits } from "../../testkit/traits";
import { strokeOffenders } from "../../ui/guards";
import { CHOICE_SWITCH_ON_CLASSES } from "../../ui";

const PATH = "/api/v1/server/alerts";
const POST = "/api/v1/server/alerts/requests";
const NOW = Date.parse("2026-11-16T10:00:00Z");
const ID = "0123456789abcdef0123456789abcdef";
// Test values: never shown, never in a URL.
const HOOK = "https://discord.com/api/webhooks/1/test-secret";
const TOKEN = "123456789:AAH-test-token";
const CHAT = "-1001234567890";

const NO_ANSWER = "No answer from the server, nothing was done: look at \"sudo journalctl -u basalith-alerts-request\"";

type Fake = {
  body: AlertsResponse;
  getStatus: number;
  // Response to the filing: 202 { id } by default.
  post: () => Response;
  posted: unknown[];
};

let srv: Fake;
function state(over: Partial<AlertsResponse> = {}): AlertsResponse {
  return { watch: false, channels: [], last: null, tests: {}, pending: null, viewUnreadable: false, ...over };
}
function outcome(over: Partial<AlertsOutcome>): AlertsOutcome {
  return { id: ID, action: "configure", channel: "discord", ok: true, message: "Discord saved", at: new Date(NOW).toISOString(), ...over };
}

function serve() {
  const f = vi.fn(async (url: string, init?: RequestInit) => {
    const u = String(url);
    if (u === "/api/v1/server") return json({ postgresVersion: "17.2" });
    if (u === PATH) {
      if (srv.getStatus !== 200) return json({ error: { code: "internal", message: "Internal error, see the console log." } }, srv.getStatus);
      return json(srv.body);
    }
    if (u === POST && init?.method === "POST") {
      srv.posted.push(JSON.parse(String(init.body)));
      return srv.post();
    }
    return json({ error: { code: "not_found", message: "?" } }, 404);
  });
  vi.stubGlobal("fetch", f);
  return f;
}
const gets = (f: ReturnType<typeof serve>) => f.mock.calls.filter((c) => String(c[0]) === PATH).length;

function show(strict = false) {
  const tree = <MemoryRouter><AlertsPage /></MemoryRouter>;
  render(strict ? <StrictMode>{tree}</StrictMode> : tree);
}
const tick = async (ms = 0) => { await act(async () => { await vi.advanceTimersByTimeAsync(ms); }); };
const seconds = async (n: number) => { for (let i = 0; i < n; i++) await tick(1000); };
const channel = (name: string) => screen.getByRole("region", { name });
const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } });

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(NOW);
  setVisibility("visible");
  srv = { body: state(), getStatus: 200, post: () => json({ id: ID }, 202), posted: [] };
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("AlertsPage: channels", () => {
  it("channel not configured: password fields without autofill, \"Save\", no test and no remove", async () => {
    serve();
    show();
    await tick();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Alerts");
    const d = channel("Discord");
    expect(within(d).getByText("not configured")).toBeInTheDocument();
    const hook = within(d).getByLabelText("Webhook URL");
    expect(hook).toHaveAttribute("type", "password");
    expect(hook).toHaveAttribute("autocomplete", "off");
    expect(within(d).getByRole("button", { name: "Save" })).toBeInTheDocument();
    expect(within(d).queryByRole("button", { name: "Send a test message" })).toBeNull();
    expect(within(d).queryByRole("button", { name: "Remove" })).toBeNull();
    const t = channel("Telegram");
    for (const label of ["Bot token", "Chat ID"]) {
      const input = within(t).getByLabelText(label);
      expect(input).toHaveAttribute("type", "password");
      expect(input).toHaveAttribute("autocomplete", "off");
    }
    // First channel: the "Turn on monitoring" box is checked.
    expect(within(d).getByRole("checkbox", { name: "Turn on monitoring" })).toBeChecked();
  });

  // Owner feedback (2026-11-16): one webhook per channel. Once configured, the
  // channel no longer offers an input: remove it to enter another.
  it("channel configured: \"configured\", \"Send a test message\", \"Remove\", no field and no \"Save\", no monitoring box", async () => {
    srv.body = state({ watch: true, channels: ["discord"] });
    serve();
    show();
    await tick();
    const d = channel("Discord");
    expect(within(d).getByText("configured")).toBeInTheDocument();
    expect(within(d).getByRole("button", { name: "Send a test message" })).toBeEnabled();
    expect(within(d).getByRole("button", { name: "Remove" })).toBeEnabled();
    expect(within(d).queryByLabelText(/Webhook URL/)).toBeNull();
    expect(within(d).queryByRole("button", { name: "Save" })).toBeNull();
    expect(within(d).queryByRole("textbox")).toBeNull();
    expect(d.querySelector("input")).toBeNull();
    expect(screen.queryByRole("checkbox", { name: "Turn on monitoring" })).toBeNull();
    expect(within(channel("Telegram")).getByText("not configured")).toBeInTheDocument();
  });

  it("\"Save\" stays disabled while a field is empty", async () => {
    serve();
    show();
    await tick();
    const t = channel("Telegram");
    const save = within(t).getByRole("button", { name: "Save" });
    expect(save).toBeDisabled();
    type(within(t).getByLabelText("Bot token"), TOKEN);
    expect(save).toBeDisabled();
    type(within(t).getByLabelText("Chat ID"), CHAT);
    expect(save).toBeEnabled();
  });

  it("first channel: sends watch: true, waits for the result with at most one read per second, then clears the fields", async () => {
    const f = serve();
    show();
    await tick();
    const d = channel("Discord");
    type(within(d).getByLabelText("Webhook URL"), HOOK);
    fireEvent.click(within(d).getByRole("button", { name: "Save" }));
    await tick();
    expect(srv.posted).toEqual([{ action: "configure", channel: "discord", values: [HOOK], watch: true }]);
    // During the request: everything is disabled, the button says "in progress…".
    expect(within(d).getByRole("button", { name: "in progress…" })).toBeDisabled();
    expect(within(channel("Telegram")).getByRole("button", { name: "Save" })).toBeDisabled();
    expect(screen.getByRole("switch", { name: "Monitoring (every 5 minutes)" })).toBeDisabled();
    const before = gets(f);
    await seconds(5);
    expect(gets(f) - before).toBeLessThanOrEqual(5);
    expect(gets(f) - before).toBeGreaterThanOrEqual(4);
    // Root answers.
    srv.body = state({ watch: true, channels: ["discord"], last: outcome({ message: "Discord saved; monitoring turned on" }) });
    await seconds(1);
    expect(screen.getByText("Discord saved; monitoring turned on")).toBeInTheDocument();
    const after = gets(f);
    await seconds(10);
    expect(gets(f)).toBe(after);
    const d2 = channel("Discord");
    expect(within(d2).getByText("configured")).toBeInTheDocument();
    expect(d2.querySelector("input")).toBeNull();
    expect(within(d2).getByRole("button", { name: "Send a test message" })).toBeEnabled();
    // The secret was never put in a URL.
    expect(f.mock.calls.some((c) => String(c[0]).includes("secret"))).toBe(false);
  });

  it("box unchecked: the request does not touch monitoring", async () => {
    serve();
    show();
    await tick();
    const t = channel("Telegram");
    type(within(t).getByLabelText("Bot token"), TOKEN);
    type(within(t).getByLabelText("Chat ID"), CHAT);
    fireEvent.click(within(t).getByRole("checkbox", { name: "Turn on monitoring" }));
    fireEvent.click(within(t).getByRole("button", { name: "Save" }));
    await tick();
    expect(srv.posted).toEqual([{ action: "configure", channel: "telegram", values: [TOKEN, CHAT] }]);
  });

  it("failure: the fields stay filled so you can correct them", async () => {
    serve();
    show();
    await tick();
    const d = channel("Discord");
    type(within(d).getByLabelText("Webhook URL"), HOOK);
    fireEvent.click(within(d).getByRole("button", { name: "Save" }));
    await tick();
    const refused = "the Discord webhook URL must start with https://discord.com/api/webhooks/ (or https://discordapp.com/api/webhooks/)";
    srv.body = state({ last: outcome({ ok: false, message: refused }) });
    await seconds(1);
    expect(screen.getByText(refused)).toBeInTheDocument();
    expect(within(channel("Discord")).getByLabelText("Webhook URL")).toHaveValue(HOOK);
  });

  it("\"Send a test message\" tries only that channel", async () => {
    srv.body = state({ watch: true, channels: ["discord", "telegram"] });
    serve();
    show();
    await tick();
    fireEvent.click(within(channel("Telegram")).getByRole("button", { name: "Send a test message" }));
    await tick();
    expect(srv.posted).toEqual([{ action: "test", channel: "telegram" }]);
  });

  it("removing one channel of two: no confirmation, monitoring untouched", async () => {
    srv.body = state({ watch: true, channels: ["discord", "telegram"] });
    serve();
    show();
    await tick();
    fireEvent.click(within(channel("Discord")).getByRole("button", { name: "Remove" }));
    await tick();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(srv.posted).toEqual([{ action: "remove", channel: "discord" }]);
  });

  it("once removed, the channel offers its input again", async () => {
    srv.body = state({ watch: true, channels: ["discord", "telegram"] });
    serve();
    show();
    await tick();
    expect(channel("Discord").querySelector("input")).toBeNull();
    fireEvent.click(within(channel("Discord")).getByRole("button", { name: "Remove" }));
    await tick();
    srv.body = state({ watch: true, channels: ["telegram"], last: outcome({ action: "remove", channel: "discord", message: "Discord removed" }) });
    await seconds(1);
    const d = channel("Discord");
    expect(within(d).getByText("not configured")).toBeInTheDocument();
    expect(within(d).getByLabelText("Webhook URL")).toHaveValue("");
    expect(within(d).getByRole("button", { name: "Save" })).toBeDisabled();
  });

  it("removing the last channel: confirmation, then watch: false", async () => {
    srv.body = state({ watch: true, channels: ["discord"] });
    serve();
    show();
    await tick();
    fireEvent.click(within(channel("Discord")).getByRole("button", { name: "Remove" }));
    const dialog = screen.getByRole("dialog", { name: "Remove Discord?" });
    // Cancel: nothing is sent.
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(srv.posted).toEqual([]);
    fireEvent.click(within(channel("Discord")).getByRole("button", { name: "Remove" }));
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Remove and turn off monitoring" }));
    await tick();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(srv.posted).toEqual([{ action: "remove", channel: "discord", watch: false }]);
  });

  it("\"Last test\" per channel: result and how long ago", async () => {
    srv.body = state({
      watch: true, channels: ["discord", "telegram"],
      tests: {
        discord: outcome({ action: "test", message: "Test message sent on Discord", at: new Date(NOW - 2 * 60_000).toISOString() }),
        telegram: outcome({ action: "test", channel: "telegram", ok: false, message: "Telegram: token or webhook refused (HTTP 401)", at: new Date(NOW - 3 * 3600_000).toISOString() }),
      },
    });
    serve();
    show();
    await tick();
    const d = within(channel("Discord")).getByText("Last test").closest("p")!;
    expect(d).toHaveTextContent("Test message sent on Discord");
    expect(d).toHaveTextContent("2 min ago");
    const t = within(channel("Telegram")).getByText("Last test").closest("p")!;
    expect(t).toHaveTextContent("Telegram: token or webhook refused (HTTP 401)");
    expect(t).toHaveTextContent("3 h ago");
  });

  it("\"Last test\" absent from a removed channel", async () => {
    srv.body = state({
      watch: true, channels: ["discord"],
      tests: {
        discord: outcome({ action: "test", message: "Test message sent on Discord", at: new Date(NOW - 2 * 60_000).toISOString() }),
        telegram: outcome({ action: "test", channel: "telegram", message: "old test", at: new Date(NOW - 3 * 3600_000).toISOString() }),
      },
    });
    serve();
    show();
    await tick();
    expect(within(channel("Discord")).getByText("Last test")).toBeInTheDocument();
    expect(within(channel("Telegram")).queryByText("Last test")).toBeNull();
  });
});

describe("AlertsPage: monitoring", () => {
  it("switch: state read, sends the new value", async () => {
    srv.body = state({ watch: true, channels: ["telegram"] });
    serve();
    show();
    await tick();
    const sw = screen.getByRole("switch", { name: "Monitoring (every 5 minutes)" });
    expect(sw).toHaveAttribute("aria-checked", "true");
    expect(screen.getByText("on")).toBeInTheDocument();
    fireEvent.click(sw);
    await tick();
    expect(srv.posted).toEqual([{ action: "watch", watch: false }]);
  });

  it("switch disabled without a channel", async () => {
    serve();
    show();
    await tick();
    const sw = screen.getByRole("switch", { name: "Monitoring (every 5 minutes)" });
    expect(sw).toHaveAttribute("aria-checked", "false");
    expect(sw).toBeDisabled();
    expect(screen.getByText("off")).toBeInTheDocument();
  });
});

describe("AlertsPage: requests", () => {
  it("no answer in 60 s: says so, stops reading every second, gives the buttons back", async () => {
    srv.body = state({ watch: true, channels: ["discord"] });
    const f = serve();
    show();
    await tick();
    fireEvent.click(within(channel("Discord")).getByRole("button", { name: "Send a test message" }));
    await tick();
    const before = gets(f);
    await seconds(59);
    expect(screen.queryByText(NO_ANSWER)).toBeNull();
    await seconds(1);
    expect(screen.getByText(NO_ANSWER)).toBeInTheDocument();
    expect(gets(f) - before).toBeLessThanOrEqual(60);
    expect(within(channel("Discord")).getByRole("button", { name: "Send a test message" })).toBeEnabled();
    const after = gets(f);
    await seconds(30);
    expect(gets(f) - after).toBeLessThanOrEqual(1);
  });

  it("409: \"A request is already in progress.\"", async () => {
    srv.body = state({ watch: true, channels: ["discord"] });
    srv.post = () => json({ error: { code: "request_pending", message: "A request is already in progress: wait for its result." } }, 409);
    serve();
    show();
    await tick();
    fireEvent.click(within(channel("Discord")).getByRole("button", { name: "Send a test message" }));
    await tick();
    expect(screen.getByText("A request is already in progress.")).toBeInTheDocument();
    expect(within(channel("Discord")).getByRole("button", { name: "Send a test message" })).toBeEnabled();
  });

  it("400: the console message", async () => {
    srv.body = state({ watch: true, channels: ["discord"] });
    srv.post = () => json({ error: { code: "invalid_request", message: "Invalid request." } }, 400);
    serve();
    show();
    await tick();
    fireEvent.click(within(channel("Discord")).getByRole("button", { name: "Send a test message" }));
    await tick();
    expect(screen.getByText("Invalid request.")).toBeInTheDocument();
  });

  it("partial result shown as it is", async () => {
    srv.body = state({ watch: true, channels: ["discord"] });
    serve();
    show();
    await tick();
    fireEvent.click(within(channel("Discord")).getByRole("button", { name: "Remove" }));
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Remove and turn off monitoring" }));
    await tick();
    const partial = "Discord removed; monitoring not turned off: install unfinished";
    srv.body = state({ watch: true, last: outcome({ action: "remove", ok: false, message: partial }) });
    await seconds(1);
    expect(screen.getByText(partial)).toBeInTheDocument();
  });

  it("a request already in progress on opening: buttons disabled until its result", async () => {
    srv.body = state({ watch: true, channels: ["discord"], pending: ID });
    serve();
    show();
    await tick();
    expect(within(channel("Discord")).getByRole("button", { name: "Send a test message" })).toBeDisabled();
    expect(screen.getByText("A request is in progress…")).toBeInTheDocument();
    srv.body = state({ watch: true, channels: ["discord"], last: outcome({ action: "test", message: "Test message sent on Discord" }) });
    await seconds(1);
    expect(within(channel("Discord")).getByRole("button", { name: "Send a test message" })).toBeEnabled();
  });
});

describe("AlertsPage: reads", () => {
  it("outside a request: one read in 20 s, then one per minute", async () => {
    const f = serve();
    show();
    await seconds(20);
    expect(gets(f)).toBe(1);
    await seconds(40);
    expect(gets(f)).toBe(2);
  });

  it("under StrictMode (development): two reads in 20 s", async () => {
    const f = serve();
    show(true);
    await seconds(20);
    expect(gets(f)).toBe(2);
  });

  it("tab hidden: no read", async () => {
    setVisibility("hidden");
    const f = serve();
    show();
    await tick(180_000);
    expect(gets(f)).toBe(0);
  });

  it("read failing (500): calm message, reading continues", async () => {
    srv.getStatus = 500;
    const f = serve();
    show();
    await tick();
    expect(screen.getByText("Could not read: Internal error, see the console log.")).toBeInTheDocument();
    srv.getStatus = 200;
    srv.body = state({ watch: true, channels: ["discord"] });
    await seconds(60);
    expect(gets(f)).toBe(2);
    expect(screen.queryByText("Could not read: Internal error, see the console log.")).toBeNull();
    expect(within(channel("Discord")).getByText("configured")).toBeInTheDocument();
  });

  it("modules view unreadable: says so, channel state unknown, switch disabled", async () => {
    srv.body = state({ viewUnreadable: true });
    serve();
    show();
    await tick();
    expect(screen.getByText("Channels unreadable: modules.json could not be read.")).toBeInTheDocument();
    expect(within(channel("Discord")).getByText("unknown state")).toBeInTheDocument();
    expect(screen.getByRole("switch", { name: "Monitoring (every 5 minutes)" })).toBeDisabled();
  });
});

describe("AlertsPage: design system", () => {
  // The switch is the ui/ Switch; the result of a test, an ok or err Callout:
  // flat tint, no border.
  it("switch and result", async () => {
    srv.body = state({ watch: true, channels: ["discord", "telegram"] });
    serve();
    show();
    await tick();
    const sw = screen.getByRole("switch", { name: "Monitoring (every 5 minutes)" });
    expect(sw.tagName).toBe("BUTTON");
    expect(sw).toHaveAttribute("aria-checked", "true");
    expect(sw).toHaveClass("aria-checked:bg-brand-solid");
    // Only allowed exception (global constraints): the switch turned on, solid
    // background and border of the same family (CHOICE_SWITCH_ON_CLASSES).
    const allowed = CHOICE_SWITCH_ON_CLASSES.split(" ");
    expect(strokeOffenders(sw.className).filter((c) => !allowed.includes(c))).toEqual([]);

    const result = async (message: string, ok: boolean, name: string) => {
      fireEvent.click(within(channel(name)).getByRole("button", { name: "Send a test message" }));
      await tick();
      srv.body = state({ watch: true, channels: ["discord", "telegram"], last: outcome({ id: ID, action: "test", ok, message }) });
      await seconds(1);
      const box = screen.getByText(message).closest("[data-tone]")!;
      expect(box).not.toBeNull();
      return box;
    };
    const ok = await result("Test message sent on Discord", true, "Discord");
    expect(ok).toHaveAttribute("data-tone", "ok");
    expect(ok).toHaveClass("bg-brand-soft");
    expect(traits(ok).filter((c) => c !== "border-transparent")).toEqual([]);
    const err = await result("Telegram: token or webhook refused (HTTP 401)", false, "Telegram");
    expect(err).toHaveAttribute("data-tone", "err");
    expect(err).toHaveClass("bg-err-soft");
    expect(traits(err).filter((c) => c !== "border-transparent")).toEqual([]);
  });

  it("no styles.css class, confirmation included", async () => {
    srv.body = state({ watch: true, channels: ["discord"], tests: { discord: outcome({ action: "test", message: "ok" }) } });
    serve();
    show();
    await tick();
    expect(await legacyClasses(document.body)).toEqual([]);
    fireEvent.click(within(channel("Discord")).getByRole("button", { name: "Remove" }));
    expect(screen.getByRole("dialog", { name: "Remove Discord?" })).toBeInTheDocument();
    expect(await legacyClasses(document.body)).toEqual([]);
  });

  // Empty, the status area stays in the accessibility tree: its content is announced.
  it("empty status area: present, never hidden", async () => {
    srv.body = state({ watch: true, channels: ["discord"] });
    serve();
    show();
    await tick();
    const zone = screen.getByRole("status");
    expect(zone).toBeEmptyDOMElement();
    expect(zone).not.toHaveAttribute("hidden");
    expect(zone.className).not.toMatch(/(^|\s)(hidden|empty:hidden)(\s|$)/);
  });
});
