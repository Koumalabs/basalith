import { describe, expect, it } from "vitest";
import type { UpdateComponent } from "../../api-types";
import { effects } from "./effects";

const c = (name: UpdateComponent["name"], kind: UpdateComponent["kind"] = "new"): UpdateComponent => ({ name, installed: "1", latest: "2", kind });
const none = [c("postgres", "none"), c("pgbouncer", "none"), c("valkey", "none")];
const of = (list: UpdateComponent[], mode?: string) => Object.fromEntries(effects(list, mode).map((e) => [e.name, e]));

describe("effects: what the applications see (spec § 6)", () => {
  it("Postgres, transaction: kept connections, requests that wait, when it is called off", () => {
    const e = of([c("postgres")], "transaction").postgres;
    expect(e.short).toBe("restarts, requests wait a few seconds");
    expect(e.text).toContain("Connections through PgBouncer are kept");
    expect(e.text).toContain("reads included");
    expect(e.text).toContain("more than 30\u00a0s");
    expect(e.text).toContain("migration connection");
    expect(e.cut).toBe(false);
  });

  it.each(["session", "statement", "", undefined])("Postgres, %s: a few seconds of downtime", (mode) => {
    const e = of([c("postgres")], mode).postgres;
    expect(e.short).toBe("restarts, a few seconds of downtime");
    expect(e.text).toContain("cut off for a few seconds");
    expect(e.text).not.toContain("kept");
    expect(e.cut).toBe(true);
  });

  it.each(["transaction", "session"])("PgBouncer, %s: refused connections", (mode) => {
    const e = of([c("pgbouncer")], mode).pgbouncer;
    expect(e.short).toBe("restarts, connections refused for a few seconds");
    expect(e.cut).toBe(true);
  });

  it("Postgres and PgBouncer together: no kept connection is promised", () => {
    const e = of([c("postgres"), c("pgbouncer")], "transaction");
    expect(e.postgres.text).not.toContain("kept");
    expect(e.pgbouncer.text).toContain("refused");
  });

  it.each(["transaction", "session"])("Valkey, %s: writes wait, then a second of downtime, keys kept", (mode) => {
    const e = of([c("valkey")], mode).valkey;
    expect(e.short).toBe("restarts, keys are kept");
    expect(e.text).toMatch(/Writes wait while the keys are copied/);
    expect(e.text).toContain("about 1\u00a0s");
    expect(e.cut).toBe(false);
  });

  it("Basalith alone: the console restarts, and what a change of the Postgres settings would do", () => {
    expect(Object.keys(of(none, "transaction"))).toEqual(["basalith"]);
    expect(of(none, "transaction").basalith).toMatchObject({ short: "the console restarts", cut: false });
    expect(of(none, "transaction").basalith.text).toContain("requests wait a few seconds");
    expect(of(none, "session").basalith.text).toContain("cut off for a few seconds");
    // Said once: Postgres already restarts.
    expect(of([c("postgres")], "transaction").basalith.text).toBe("The console restarts, this page waits for it.");
  });

  it("rebuilt restarts, unknown may restart", () => {
    expect(of([c("postgres", "rebuilt")], "transaction").postgres.short).toBe("restarts, requests wait a few seconds");
    const u = of([c("postgres", "unknown"), c("pgbouncer", "unknown"), c("valkey", "unknown")], "transaction");
    expect(u.postgres.short).toBe("may restart, requests wait a few seconds");
    expect(u.pgbouncer.short).toBe("may restart, connections refused for a few seconds");
    expect(u.valkey.short).toBe("may restart, keys are kept");
    for (const n of ["postgres", "pgbouncer", "valkey"]) expect(u[n].text).toMatch(/^May restart/);
  });

  it("order: the services, then Basalith", () => {
    expect(effects([c("postgres"), c("pgbouncer", "none"), c("valkey")], "transaction").map((e) => e.label)).toEqual(["Postgres", "Valkey", "Basalith"]);
  });
});
