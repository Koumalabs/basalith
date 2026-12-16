import { describe, expect, it } from "vitest";
import type { InventoryModule, InventoryService } from "../../api-types";
import { moduleLine, stateText, tone, toneLabel } from "./services";

const AT = Date.parse("2026-11-14T10:00:00Z");
const ago = (s: number) => new Date(AT - s * 1000).toISOString();
const svc = (over: Partial<InventoryService>): InventoryService => ({
  id: "x.service", label: "X", kind: "service", module: "", present: true, active: "inactive", sub: "dead",
  since: null, restarts: 0, lastRun: null, lastResult: "", nextRun: null, ...over,
});
const timer = (id: string) => svc({ id, kind: "timer", active: "active", sub: "waiting" });

// The inventory is always running while it is written: its own row shows
// the previous run.
describe("inventory service, running during the inventory", () => {
  const all = (s: InventoryService) => [s, timer("basalith-inventory.timer")];

  it("previous run succeeded: Succeeded, and its time", () => {
    const s = svc({ id: "basalith-inventory.service", active: "activating", sub: "start", lastRun: ago(60), lastResult: "success" });
    expect(tone(s, all(s))).toBe("ok");
    expect(toneLabel(s, all(s))).toBe("Succeeded");
    expect(stateText(s, all(s), AT)).toBe("last run 1 min ago, succeeded");
  });

  it("previous run failed: Failed", () => {
    const s = svc({ id: "basalith-inventory.service", active: "activating", sub: "start", lastRun: ago(60), lastResult: "exit-code" });
    expect(tone(s, all(s))).toBe("err");
    expect(toneLabel(s, all(s))).toBe("Failed");
    expect(stateText(s, all(s), AT)).toBe("last run 1 min ago, failed (exit-code)");
  });

  it("first inventory: Running", () => {
    const s = svc({ id: "basalith-inventory.service", active: "activating", sub: "start" });
    expect(toneLabel(s, all(s))).toBe("Running");
    expect(stateText(s, all(s), AT)).toBe("running");
  });

  it("another running service stays Running", () => {
    const s = svc({ id: "basalith-backup.service", active: "activating", sub: "start", lastRun: ago(60), lastResult: "success" });
    const list = [s, timer("basalith-backup.timer")];
    expect(toneLabel(s, list)).toBe("Running");
    expect(stateText(s, list, AT)).toBe("running");
  });
});

// With UFW, the firewall unit does not exist, by design: no error, no "missing".
describe("firewall unit with UFW", () => {
  const s = svc({ id: "basalith-firewall.service", module: "firewall", present: false, active: "", sub: "", note: "ufw" });

  it("neutral badge and plain text", () => {
    expect(tone(s, [s])).toBe("mute");
    expect(toneLabel(s, [s])).toBe("Not needed");
    expect(stateText(s, [s], AT)).toBe("not needed: the firewall goes through UFW");
  });
});

// nftables.service is inactive by default on Ubuntu and Debian: the unit that
// reloads Basalith's table after it waits, it is not stopped.
describe("firewall reload unit while nftables is inactive", () => {
  const s = svc({ id: "basalith-firewall-nftables.service", module: "firewall", note: "nftables" });

  it("neutral badge, never Stopped", () => {
    expect(tone(s, [s])).toBe("mute");
    expect(toneLabel(s, [s])).toBe("Waiting for nftables");
    expect(stateText(s, [s], AT)).toBe("waiting for nftables.service, which is not running");
  });

  it("without the note, an inactive unit is Stopped", () => {
    const stopped = svc({ id: "basalith-firewall-nftables.service", module: "firewall" });
    expect(toneLabel(stopped, [stopped])).toBe("Stopped");
  });
});

// The module card names the .path unit, not the service it starts.
describe("firewall module card", () => {
  const mod: InventoryModule = {
    name: "firewall", on: true, title: "Firewall", whenOn: "", whenOff: "", userMustDo: "",
    units: ["basalith-firewall.service", "basalith-firewall-nftables.service", "basalith-firewall-ssh.path", "basalith-firewall-ssh.service"],
    channels: [],
  };
  const list = [
    svc({ id: "basalith-firewall.service", module: "firewall", active: "active", sub: "exited" }),
    svc({ id: "basalith-firewall-nftables.service", module: "firewall", note: "nftables" }),
    svc({ id: "basalith-firewall-ssh.path", module: "firewall", active: "active", sub: "waiting" }),
    svc({ id: "basalith-firewall-ssh.service", module: "firewall" }),
  ];

  it("hides the SSH service behind its path unit", () => {
    expect(moduleLine(mod, list, AT)).toBe(
      "basalith-firewall.service · active; basalith-firewall-nftables.service · waiting for nftables.service, which is not running; basalith-firewall-ssh.path · active",
    );
  });
});

// English plural rule: 1 takes the singular, 0 never shows, 2 the plural.
describe("restart count", () => {
  const running = (restarts: number) => svc({ id: "basalith-postgres", kind: "container", active: "running", sub: "", since: ago(3 * 86400), restarts });

  it.each([[0, "active for 3 d"], [1, "active for 3 d · restarted 1 time"], [2, "active for 3 d · restarted 2 times"]])("%d", (n, text) => {
    expect(stateText(running(n), [running(n)], AT)).toBe(text);
  });
});

// The console requests run a oneshot service started by a .path unit:
// stopped between two requests is their normal state.
describe("service started by a path unit", () => {
  const path = svc({ id: "basalith-pool-request.path", active: "active", sub: "waiting" });

  it("waiting for a request: ok, not Stopped", () => {
    const s = svc({ id: "basalith-pool-request.service" });
    expect(tone(s, [s, path])).toBe("ok");
    expect(toneLabel(s, [s, path])).toBe("Waiting");
  });

  it("last request failed: Failed", () => {
    const s = svc({ id: "basalith-pool-request.service", lastRun: ago(60), lastResult: "exit-code" });
    expect(toneLabel(s, [s, path])).toBe("Failed");
  });

  it("without its path unit, a stopped service is still an error", () => {
    const s = svc({ id: "basalith-pool-request.service" });
    expect(toneLabel(s, [s])).toBe("Stopped");
  });
});
