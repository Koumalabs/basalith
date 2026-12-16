import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { UpdateAttempt, UpdatesResponse, UpdatesState } from "../api-types";
import { buildNotices, dismissInfo, hideSecurityToday, infoDismissed, securityHiddenToday } from "./notices";

// Fixed local time: Nov 17 2026 at 10:00.
const NOW = new Date(2026, 10, 17, 10, 0, 0);
const local = (d: number, h: number, m = 0) => new Date(2026, 10, d, h, m, 0).toISOString();

function state(over: Partial<UpdatesState> = {}): UpdatesState {
  return {
    checkedAt: local(17, 2),
    basalith: { status: "ok", installed: "v1.4.1", latest: "v1.4.1", securitySince: "", postgres: "18.6", pgbouncer: "1.24.1", summary: "", security: false },
    postgres: { status: "ok", embedded: "18.6", upstream: "18.6" },
    reboot: { required: false },
    ubuntu: { status: "ok", unattended: true, securityPending: 0 },
    ...over,
  };
}
const security = {
  basalith: { status: "warning" as const, installed: "v1.4.1", latest: "v1.4.3", securitySince: "v1.4.2", postgres: "18.7", pgbouncer: "1.24.1", summary: "", security: true },
};
const resp = (s: UpdatesState | null, attempts: UpdateAttempt[] = [], auto = true, autoReboot = true): UpdatesResponse => ({
  state: s, attempts, auto, network: true, autoReboot, hour: "04:00",
});
const installed: UpdateAttempt = { at: local(15, 4), version: "v1.4.1", result: "installed", downtimeSeconds: 12 };

beforeEach(() => {
  try { localStorage.clear(); } catch { /* */ }
});
afterEach(() => vi.restoreAllMocks());

describe("buildNotices", () => {
  it("disk 90% or more: a notice that backups stop, before the update notices", () => {
    const n = buildNotices(resp(state({ ...security }), [], false), true, NOW, 90.4);
    expect(n.map((x) => x.kind)).toEqual(["disk", "security", "backups"]);
    expect(n[0]).toEqual({
      key: "disk", kind: "disk", title: "Disk almost full", to: "/server", actionable: true,
      text: "90% of the disk is used. Backups stop when less than 10% is free. Free up space or grow the disk.",
    });
  });

  it("disk from 80% to 89%: a lighter notice", () => {
    const n = buildNotices(null, false, NOW, 84);
    expect(n).toEqual([{
      key: "disk", kind: "disk", title: "Disk filling up", to: "/server", actionable: true,
      text: "84% of the disk is used. Free up space or grow the disk before it fills up.",
    }]);
    expect(buildNotices(null, false, NOW, 79.6)[0].text).toContain("80%");
    expect(buildNotices(null, false, NOW, 89.4)[0].title).toBe("Disk filling up");
  });

  it("below 80% or unknown: no disk notice", () => {
    expect(buildNotices(null, false, NOW, 79.4)).toEqual([]);
    expect(buildNotices(null, false, NOW, null)).toEqual([]);
  });

  it("nothing to read, backups on: no notice", () => {
    expect(buildNotices(null, false, NOW, null)).toEqual([]);
  });

  it("the notices to act on, in the order security, restart, Ubuntu, backups", () => {
    const s = state({
      ...security,
      reboot: { required: true, since: local(15, 6) },
      ubuntu: { status: "warning", unattended: true, securityPending: 3, pendingSince: local(14, 6) },
    });
    const n = buildNotices(resp(s, [], false), true, NOW, null);
    expect(n.map((x) => x.kind)).toEqual(["security", "restart", "ubuntu", "backups"]);
    expect(n.every((x) => x.actionable)).toBe(true);
    expect(n[0].title).toBe("Security update: Basalith v1.4.3 (Postgres 18.7)");
    expect(n[1].cmd).toBe("sudo reboot");
    expect(n.slice(0, 3).every((x) => x.to === "/server/updates")).toBe(true);
  });

  it("disabled backups alone", () => {
    expect(buildNotices(null, true, NOW, null)).toEqual([
      expect.objectContaining({
        kind: "backups", actionable: true, title: "Backups are off",
        text: "Basalith is not backing up your databases. Turn backups back on:",
        cmd: "sudo basalith module enable backups", to: "/server/modules",
      }),
    ]);
  });

  it("installed update held by PgBouncer: the requests waited", () => {
    const n = buildNotices(resp(state(), [{ ...installed, held: true }]), true, NOW, null);
    expect(n[1].title).toBe("Security update installed on Nov 15 at 04:00 (requests waited 12 s).");
  });

  it("installed update: last, not to act on, dismissable", () => {
    const n = buildNotices(resp(state(), [installed]), true, NOW, null);
    expect(n.map((x) => x.kind)).toEqual(["backups", "installed"]);
    expect(n[1]).toEqual(expect.objectContaining({ actionable: false, version: "v1.4.1", to: "/server/updates" }));
    expect(n[1].title).toBe("Security update installed on Nov 15 at 04:00 (downtime: 12 s).");
    dismissInfo("v1.4.1");
    expect(infoDismissed("v1.4.1")).toBe(true);
    expect(buildNotices(resp(state(), [installed]), true, NOW, null).map((x) => x.kind)).toEqual(["backups"]);
  });
});

describe("security line hidden until the next day", () => {
  it("hidden today, back tomorrow", () => {
    expect(securityHiddenToday(NOW)).toBe(false);
    hideSecurityToday(NOW);
    expect(securityHiddenToday(NOW)).toBe(true);
    expect(securityHiddenToday(new Date(2026, 10, 17, 23, 59))).toBe(true);
    expect(securityHiddenToday(new Date(2026, 10, 18, 0, 1))).toBe(false);
  });
});

describe("storage unavailable", () => {
  it("nothing throws", () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("blocked"); });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("blocked"); });
    expect(() => hideSecurityToday(NOW)).not.toThrow();
    expect(securityHiddenToday(NOW)).toBe(false);
    expect(() => dismissInfo("v1.4.1")).not.toThrow();
    expect(infoDismissed("v1.4.1")).toBe(false);
    expect(buildNotices(resp(state(), [installed]), false, NOW, null).map((x) => x.kind)).toEqual(["installed"]);
  });
});

// The update rules, taken from the old UpdateBanner.test.tsx:
// they were only tested through the banner.
describe("update notice rules", () => {
  const kinds = (r: UpdatesResponse) => buildNotices(r, false, NOW, null).map((n) => n.kind);
  const first = (r: UpdatesResponse) => buildNotices(r, false, NOW, null)[0];
  const sec = (st: Partial<UpdatesState["basalith"]> = {}) => ({ basalith: { ...security.basalith, ...st } });
  const TITLE = "Security update: Basalith v1.4.3 (Postgres 18.7)";

  it("security update due, installed on its own: when, no command", () => {
    const n = first(resp(state(sec())));
    expect(n.title).toBe(TITLE);
    expect(n.text).toBe("Will install tonight at 04:00 (server time).");
    expect(n.cmd).toBeUndefined();
  });

  it("security update due, no automatic install: the command", () => {
    expect(first(resp(state(sec()), [], false))).toEqual(expect.objectContaining({ text: "Install it:", cmd: "sudo basalith upgrade" }));
  });

  it("network check off: the command, even with the module active", () => {
    const r = { ...resp(state(sec({ status: "disabled" })), [], false), network: false };
    expect(first(r).cmd).toBe("sudo basalith upgrade");
  });

  it("failed automatic install", () => {
    const n = first(resp(state(sec()), [{ at: local(17, 4, 1), version: "v1.4.3", result: "failed", reason: "doctor failing" }]));
    expect(n.text).toBe("The automatic install failed: doctor failing. Install it:");
    expect(n.cmd).toBe("sudo basalith upgrade");
  });

  it("blocked tonight: new try", () => {
    const n = first(resp(state(sec()), [{ at: local(17, 4, 1), version: "v1.4.3", result: "blocked", reason: "backup failing" }]));
    expect(n.text).toBe("Blocked on Nov 17: backup failing. Next try tonight at 04:00 (server time).");
  });

  it("reboot pending for over 24 h, automatic off", () => {
    const n = first(resp(state({ reboot: { required: true, since: local(14, 6), packages: ["libc6"] } }), [], false));
    expect(n.title).toBe("Server restart pending since Nov 14");
    expect(n.text).toBe("Automatic updates are turned off. Restart the server yourself:");
    expect(n.cmd).toBe("sudo reboot");
  });

  it("reboot pending, automatic on: nothing, unless refused", () => {
    expect(kinds(resp(state({ reboot: { required: true, since: local(14, 6) } })))).toEqual([]);
    const n = first(resp(state({ reboot: { required: true, since: local(14, 6) } }),
      [{ at: local(16, 4), result: "blocked", reason: "the restart did not help: libc6", rebootRefused: true }]));
    expect(n.text).toBe("The automatic restart did not happen: the restart did not help: libc6. Restart the server yourself:");
  });

  it("reboot pending, module on, automatic restart off: warns after the delay only", () => {
    const n = first(resp(state({ reboot: { required: true, since: local(14, 6) } }), [], true, false));
    expect(n.kind).toBe("restart");
    expect(n.title).toBe("Server restart pending since Nov 14");
    expect(n.text).toBe("Automatic restart is turned off. Restart the server yourself:");
    expect(n.cmd).toBe("sudo reboot");
    expect(kinds(resp(state({ reboot: { required: true, since: local(16, 12) } }), [], true, false))).toEqual([]);
  });

  it("reboot pending for 28 h reported, under 24 h nothing", () => {
    expect(kinds(resp(state({ reboot: { required: true, since: local(16, 6) } }), [], false))).toEqual(["restart"]);
    expect(kinds(resp(state({ reboot: { required: true, since: local(16, 12) } }), [], false))).toEqual([]);
  });

  it("reboot postponed by the Basalith step: reported", () => {
    const n = first(resp(state({ reboot: { required: true, since: local(16, 4) } }), [
      { at: local(17, 4, 1), result: "blocked", reason: "postponed: the Basalith update did not complete tonight (sudo basalith status); restart by hand after you have looked (sudo reboot)", rebootRefused: true },
      { at: local(17, 4), version: "v1.4.3", result: "blocked", reason: "doctor failing" },
    ]));
    expect(n.text).toBe("The automatic restart did not happen: postponed: the Basalith update did not complete tonight (sudo basalith status); restart by hand after you have looked (sudo reboot). Restart the server yourself:");
  });

  it("blocked Ubuntu fixes", () => {
    const n = first(resp(state({ ubuntu: { status: "warning", unattended: false, securityPending: 3 } })));
    expect(n.title).toBe("Ubuntu security fixes blocked");
    expect(n.cmd).toBe("sudo systemctl enable --now unattended-upgrades apt-daily-upgrade.timer");
  });

  it.each([[0, "0 Ubuntu security fixes pending"], [1, "1 Ubuntu security fix pending"], [2, "2 Ubuntu security fixes pending"]])(
    "Ubuntu fix count %d: English plural", (n, text) => {
      const w = first(resp(state({ ubuntu: { status: "warning", unattended: true, securityPending: n } })));
      expect(w.text.startsWith(text)).toBe(true);
    },
  );

  it("installed over 7 days ago: nothing", () => {
    expect(kinds(resp(state(), [{ at: local(9, 4, 2), version: "v1.4.3", result: "installed", downtimeSeconds: 12 }]))).toEqual([]);
  });

  it.each<[string, UpdatesState | null]>([
    ["all up to date", state()],
    ["not checked yet", null],
    ["normal version available", state({ basalith: { ...state().basalith, latest: "v1.5.0" } })],
    ["sources not configured", state(sec({ status: "not-configured" }))],
  ])("nothing to say (%s)", (_, s) => {
    expect(kinds(resp(s, [], false))).toEqual([]);
  });

  it("sources not configured: no security notice, but the reboot stays", () => {
    expect(kinds(resp(state({ ...sec({ status: "not-configured" }), reboot: { required: true, since: local(14, 6) } }), [], false)))
      .toEqual(["restart"]);
  });

  it("history unreadable: the security notice stays", () => {
    const r = { ...resp(state(sec())), attemptsUnreadable: true };
    expect(first(r).title).toBe(TITLE);
  });
});
