import { describe, expect, it } from "vitest";
import type { Project, ServerInfo, StatusBase } from "../../api-types";
import { headerLine, homeSentence } from "./sentence";

const now = new Date("2026-11-17T12:00:00Z");
const p = (name: string, extra: Partial<Project> = {}): Project => ({
  name, sizeBytes: 1024, connections: 2, tables: 3, status: "healthy", statusReason: "", statusCause: "", lastBackupAt: null, ...extra,
});
// Real server texts (internal/status/basejudge.go, verdict.Reason).
const SLOW = "Slow for 2 h: 310 ms instead of 4 ms.";
const ERRORS = "3 Postgres errors in the past hour.";
const BACKUP = "No backup for more than 26 h.";
const CONNS = "94 connections out of 100: the database is close to the limit.";
const slowBoutique = p("boutique", { status: "warning", statusCause: "slow", statusReason: SLOW });
const sb = (name: string, since: string | null): StatusBase => ({
  name, level: "warning", slow: since ? { since, meanMs: 310, baselineMs: 4 } : null, reason: "", meanMs: 3, connections: 1, maxConnections: 100,
});
const base = { reasons: [], bases: [] as StatusBase[], now };

describe("homeSentence", () => {
  it("all good: the number of databases, no link", () => {
    const s = homeSentence({ ...base, level: "ok", projects: [p("a"), p("b")] });
    expect(s).toEqual({ lead: "All good: 2 databases, none needs attention.", base: null, rest: "", why: "", link: null });
  });

  it("all good with a single database", () => {
    expect(homeSentence({ ...base, level: "ok", projects: [p("a")] }).lead).toBe("All good: 1 database, none needs attention.");
  });

  it("server ok, one slow database: named, its duration once, its times written by the console", () => {
    const s = homeSentence({ ...base, level: "ok", projects: [p("blog"), slowBoutique], bases: [sb("boutique", "2026-11-17T09:41:00Z")] });
    expect(s.lead).toBe("The server is holding up, but");
    expect(s.base?.name).toBe("boutique");
    expect(s.rest).toBe("has been slow for 2 h 19 min");
    expect(s.why).toBe("310 ms instead of 4 ms.");
    expect(`${s.rest} ${s.why}`).not.toMatch(/Slow for|for 2 h:/);
    expect(s.link).toEqual({ to: "/projects/boutique/health", label: "See health for boutique" });
  });

  it("slow without the database's own measure (server state not read): the reason's tail, without its duration", () => {
    const s = homeSentence({ ...base, level: "ok", projects: [slowBoutique] });
    expect([s.rest, s.why]).toEqual(["is slow", "310 ms instead of 4 ms."]);
  });

  it("errors cause, the database is also slow: no slow duration stuck to the errors", () => {
    const s = homeSentence({ ...base, level: "ok", projects: [p("boutique", { status: "warning", statusCause: "errors", statusReason: ERRORS })], bases: [sb("boutique", "2026-11-17T09:41:00Z")] });
    expect([s.rest, s.why]).toEqual(["is returning errors", "3 Postgres errors in the past hour."]);
  });

  it("backup cause, the database is also slow: no slow duration", () => {
    const s = homeSentence({ ...base, level: "ok", projects: [p("boutique", { status: "warning", statusCause: "backup", statusReason: BACKUP })], bases: [sb("boutique", "2026-11-17T09:41:00Z")] });
    expect([s.rest, s.why]).toEqual(["has no recent backup", "no backup for more than 26 h."]);
  });

  it("the worst database first (alert before warning)", () => {
    const s = homeSentence({ ...base, level: "warning", projects: [slowBoutique, p("zeta", { status: "alert", statusCause: "connections", statusReason: CONNS })] });
    expect(s.lead).toBe("The server needs attention, and");
    expect(s.base?.name).toBe("zeta");
    expect([s.rest, s.why]).toEqual(["is running out of connections", "94 connections out of 100: the database is close to the limit."]);
  });

  it("alert with a database: has an alert, and", () => {
    expect(homeSentence({ ...base, level: "alert", projects: [slowBoutique] }).lead).toBe("The server has an alert, and");
  });

  it("backup cause: link to the database's backups", () => {
    const s = homeSentence({ ...base, level: "ok", projects: [p("blog", { status: "warning", statusCause: "backup", statusReason: BACKUP })] });
    expect([s.rest, s.why]).toEqual(["has no recent backup", "no backup for more than 26 h."]);
    expect(s.link).toEqual({ to: "/projects/blog/backups", label: "See backups for blog" });
  });

  it("empty reason: the verb alone, no tail", () => {
    const s = homeSentence({ ...base, level: "ok", projects: [p("x", { status: "warning", statusCause: "errors" })] });
    expect([s.rest, s.why]).toEqual(["is returning errors", ""]);
  });

  it.each([["warning", "The server needs attention: disk 85% full. Delete old backups or grow the disk before it fills up."], ["alert", "The server has an alert: disk 85% full. Delete old backups or grow the disk before it fills up."]] as const)(
    "server alone at fault (%s): its reason, link to the server", (level, text) => {
      const s = homeSentence({ ...base, level, reasons: [{ code: "disk", level, message: "Disk 85% full. Delete old backups or grow the disk before it fills up." }], projects: [p("a")] });
      expect(s).toEqual({ lead: text, base: null, rest: "", why: "", link: { to: "/server", label: "See the server" } });
    },
  );

  it("server at fault without a written reason", () => {
    expect(homeSentence({ ...base, level: "warning", projects: [p("a")] }).lead).toBe("The server needs attention.");
  });

  it("unknown level (no collector): from the databases alone", () => {
    expect(homeSentence({ ...base, level: null, projects: [p("a"), p("b")] })).toEqual({ lead: "2 databases, none needs attention.", base: null, rest: "", why: "", link: null });
    const s = homeSentence({ ...base, level: null, projects: [slowBoutique] });
    expect(s.lead).toBe("");
    expect(s.base?.name).toBe("boutique");
  });

  it("no database", () => {
    expect(homeSentence({ ...base, level: "ok", projects: [] }).lead).toBe("All good: no databases yet.");
    expect(homeSentence({ ...base, level: null, projects: [] }).lead).toBe("No databases yet.");
  });
});

describe("homeSentence: tail of a server reason", () => {
  const reason = (statusReason: string) =>
    homeSentence({ ...base, level: "ok", projects: [p("x", { status: "warning", statusCause: "errors", statusReason })] }).why;

  it("tail keeps a leading proper noun", () => {
    expect(reason("PgBouncer is not responding")).toContain("PgBouncer is not responding.");
    expect(reason("Postgres restarted twice.")).toBe("Postgres restarted twice.");
    expect(reason("TLS certificate expires soon.")).toBe("TLS certificate expires soon.");
    expect(reason("Docker is not running.")).toBe("Docker is not running.");
    expect(reason("UFW is inactive.")).toBe("UFW is inactive.");
    expect(reason("Basalith cannot read the inventory.")).toBe("Basalith cannot read the inventory.");
  });

  it("tail lowercases an ordinary first word", () => {
    expect(reason("Disk 85% full. Delete old backups or grow the disk before it fills up.")).toBe("disk 85% full. Delete old backups or grow the disk before it fills up.");
    expect(reason("No backup for more than 26 h.")).toBe("no backup for more than 26 h.");
  });

  it("the slow reason is still cut at its first colon", () => {
    const slow = homeSentence({ ...base, level: "ok", projects: [p("x", { status: "warning", statusCause: "slow", statusReason: "Slow for 2 h: 310 ms instead of 4 ms." })] });
    expect(slow.why).toBe("310 ms instead of 4 ms.");
    expect(slow.why).not.toMatch(/^Slow/);
  });

  it("backup-unreadable: the generic verb and the server reason", () => {
    const s = homeSentence({ ...base, level: "ok", projects: [p("blog", { status: "warning", statusCause: "backup-unreadable", statusReason: "Backups unreadable." })] });
    expect(s).toEqual({ lead: "The server is holding up, but", base: expect.objectContaining({ name: "blog" }), rest: "needs attention", why: "backups unreadable.", link: { to: "/projects/blog/backups", label: "See backups for blog" } });
  });
});

describe("headerLine", () => {
  const server = { backupsEnabled: true, backupTime: "03:00" } as ServerInfo;
  it("count, total size, backup time", () => {
    expect(headerLine([p("a", { sizeBytes: 237 * 1024 * 1024 }), p("b", { sizeBytes: 11 * 1024 * 1024 })], server)).toBe("2 databases, 248 MB in total, backed up every night at 03:00");
    expect(headerLine([p("a")], server)).toBe("1 database, 1.0 KB in total, backed up every night at 03:00");
  });
  it("backups turned off", () => {
    expect(headerLine([p("a")], { ...server, backupsEnabled: false })).toBe("1 database, 1.0 KB in total, backups turned off");
  });
  it("no database", () => {
    expect(headerLine([], server)).toBe("No databases yet");
  });
});
