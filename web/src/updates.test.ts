import { describe, expect, it } from "vitest";
import type { UpdateAttempt, UpdatesResponse } from "./api-types";
import { bannerInfo, parseUpdates, runOutcome, securityLead, securityLine } from "./updates";

const NOW = new Date(2026, 10, 17, 10, 0, 0);
const local = (d: number, h: number, m = 0) => new Date(2026, 10, d, h, m, 0).toISOString();
const V = "v1.4.3";

const state = (over: object = {}) => ({
  checkedAt: local(17, 2, 30),
  basalith: { status: "warning", installed: "v1.4.1", latest: V, securitySince: "", postgres: "18.7", pgbouncer: "1.24.1", summary: "", security: true, ...over },
  postgres: { status: "ok", embedded: "18.6", upstream: "18.6" },
  reboot: { required: false },
  ubuntu: { status: "ok", unattended: true, securityPending: 0 },
});
const body = (over: object = {}) => ({ state: state(), attempts: [], auto: true, network: true, hour: "04:00", ...over });
const parsed = (over: object = {}): UpdatesResponse => parseUpdates(body(over))!;
const run = (over: object = {}) => ({
  id: "a1", from: "v1.4.1", version: V, state: "installed", step: "verify",
  startedAt: local(17, 9), at: local(17, 9, 2), elapsedSeconds: 120, ...over,
});
const at = (over: Partial<UpdateAttempt>): UpdateAttempt => ({ at: local(16, 4, 1), version: V, result: "failed", reason: "no answer", ...over });

describe("parseUpdates: what the console needs to install", () => {
  it("reads the services, the offer, the run and the pending request", () => {
    const r = parsed({
      components: [{ name: "postgres", installed: "18.6", latest: "18.7", kind: "new" }, { name: "valkey", installed: "9.2.1", latest: "9.2.1", kind: "none" }],
      poolMode: "session", install: { ready: false, why: "running" },
      run: run({ state: "running", step: "backup" }), pending: "a1",
      attempts: [{ at: local(16, 4), version: V, result: "installed", source: "console", cache: "emptied" }],
    });
    expect(r.components).toEqual([{ name: "postgres", installed: "18.6", latest: "18.7", kind: "new" }, { name: "valkey", installed: "9.2.1", latest: "9.2.1", kind: "none" }]);
    expect(r).toMatchObject({ poolMode: "session", install: { ready: false, why: "running" }, pending: "a1" });
    expect(r.run).toMatchObject({ id: "a1", state: "running", step: "backup", elapsedSeconds: 120 });
    expect(r.attempts[0]).toMatchObject({ source: "console", cache: "emptied" });
  });

  it("an answer without them, or of another shape, offers nothing", () => {
    for (const over of [{}, { components: "x", install: "x", run: "x", pending: 3 }, { install: { ready: "yes" }, run: { id: "a1", state: "flying" }, components: [{ name: "mysql", kind: "new" }, { name: "postgres", kind: "odd" }] }]) {
      const r = parsed(over);
      expect(r.components).toEqual([]);
      expect(r.install).toEqual({ ready: false });
      expect(r.run).toBeNull();
      expect(r.pending).toBeNull();
    }
  });
});

describe("runOutcome: which result the page still shows", () => {
  const outcome = (over: object, b: object = {}, rest: object = {}) => runOutcome(parsed({ run: run(over), state: state(b), ...rest }), NOW)?.state ?? null;

  it("installed: for a day", () => {
    expect(outcome({}, { installed: V, security: false })).toBe("installed");
    expect(outcome({ at: local(16, 9) }, { installed: V, security: false })).toBeNull();
  });
  it.each(["refused", "failed"])("%s: as long as this version is the one to install", (s) => {
    expect(outcome({ state: s, at: local(3, 9) })).toBe(s);
    expect(outcome({ state: s }, { installed: V })).toBeNull();
    expect(outcome({ state: s }, { latest: "v1.4.4" })).toBeNull();
  });
  it("failed without the previous version put back: whatever the version in place", () => {
    expect(outcome({ state: "failed", inconsistent: true }, { installed: V }, { install: { ready: false, why: "interrupted" } })).toBe("failed");
    expect(outcome({ state: "failed", inconsistent: true }, { installed: V })).toBeNull();
  });
  it("interrupted: until the server is back in order", () => {
    expect(outcome({ state: "interrupted" })).toBe("interrupted");
    expect(outcome({ state: "interrupted" }, { installed: V }, { install: { ready: false, why: "interrupted" } })).toBe("interrupted");
    expect(outcome({ state: "interrupted" }, { installed: V })).toBeNull();
  });
  it("an older result says nothing about a later update that was interrupted", () => {
    const cut = { install: { ready: false, why: "interrupted" } };
    expect(outcome({}, { installed: V, security: false }, cut)).toBeNull();
    expect(outcome({ state: "refused" }, {}, cut)).toBeNull();
    expect(outcome({ state: "failed" }, {}, cut)).toBeNull();
  });
  it("running, or no run at all: no result", () => {
    expect(outcome({ state: "running" })).toBeNull();
    expect(runOutcome(parsed(), NOW)).toBeNull();
  });
});

describe("securityLine after an attempt from the console", () => {
  const line = (attempts: UpdateAttempt[], over: object = {}) => securityLine(parsed({ attempts, ...over }), NOW);

  it("nightly failure: automatic, and it will not try again", () => {
    expect(line([at({})])).toMatchObject({ text: "The automatic install failed: no answer. Install it:", cmd: "sudo basalith upgrade" });
  });
  it("console failure: not called automatic, the night still tries", () => {
    const l = line([at({ source: "console" })]);
    expect(l?.text).toBe("The install started from the console failed: no answer. Next try tonight at 04:00 (server time).");
    expect(l?.cmd).toBeUndefined();
  });
  it("console failure, nothing installs on its own: the command", () => {
    expect(line([at({ source: "console" })], { auto: false })).toMatchObject({ text: "The install started from the console failed: no answer. Install it:", cmd: "sudo basalith upgrade" });
  });
  it("console failure after a nightly one: the night does not try again", () => {
    expect(line([at({ source: "console" }), at({ at: local(15, 4) })])).toMatchObject({ text: "The install started from the console failed: no answer. Install it:", cmd: "sudo basalith upgrade" });
  });
  it("refused from the console: the night still tries", () => {
    expect(line([at({ source: "console", result: "blocked" })])?.text).toBe("The install started from the console was refused: no answer. Next try tonight at 04:00 (server time).");
  });

  it("the page has its own button: same sentence without \"Install it:\"", () => {
    const lead = (attempts: UpdateAttempt[], over: object = {}) => securityLead(parsed({ attempts, ...over }), NOW);
    expect(lead([at({})])).toBe("The automatic install failed: no answer.");
    expect(lead([])).toBe("Will install tonight at 04:00 (server time).");
    expect(lead([], { auto: false })).toBe("");
  });
});

describe("bannerInfo", () => {
  const info = (over: Partial<UpdateAttempt>) => bannerInfo(parsed({ attempts: [at({ result: "installed", reason: undefined, at: local(16, 4, 1), downtimeSeconds: 3, held: true, ...over })] }), NOW)?.text;
  it("says who installed it", () => {
    expect(info({})).toBe("Security update installed on Nov 16 at 04:01 (requests waited 3 s).");
    expect(info({ source: "console" })).toBe("Installed from the console on Nov 16 at 04:01 (requests waited 3 s).");
  });
});
