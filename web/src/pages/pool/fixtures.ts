import type { PoolReport, PoolSettingsView } from "../../api-types";

// The pool of boutique from the mockup: 42 clients out of 1,000, pool 8 of 10
// (7 active, 1 idle), reserve of 5, Postgres 23 of 100.
export function poolReport(o: Partial<PoolReport> = {}): PoolReport {
  return {
    port: 6543,
    tls: true,
    config: { read: true, mode: "transaction", poolSize: 10, reservePoolSize: 5, reserveTimeoutSeconds: 5, maxClientConn: 1000, serverIdleTimeoutSeconds: 60 },
    pooler: { reachable: true, clients: 42, waiting: 0, active: 7, idle: 1, maxWaitSeconds: 0, clientsAll: 42 },
    postgres: { open: 23, max: 100, superuserReserved: 3, reserved: 0 },
    budget: {
      available: 97,
      bases: [{ name: "blog", size: 15 }, { name: "boutique", size: 15 }],
      migrations: 16, accounts: 7, explorer: 20, total: 73, margin: 24,
    },
    accounts: [
      { role: "boutique", kind: "application", open: 7, openFrom: "pooler", limit: 15, reached: false },
      { role: "boutique_migrate", kind: "migrations", open: 0, openFrom: "pooler", limit: 8, reached: false },
      { role: "boutique.lecture", kind: "account", open: 1, openFrom: "postgres", limit: 5, reached: false },
      { role: "boutique.stats", kind: "account", open: 2, openFrom: "postgres", limit: 2, reached: true },
    ],
    migratePoolSize: 3,
    ...o,
  };
}

// Pooler unreachable: its numbers are 0, migrations unknown.
export function poolerDown(): PoolReport {
  const r = poolReport();
  return {
    ...r,
    pooler: { reachable: false, clients: 0, waiting: 0, active: 0, idle: 0, maxWaitSeconds: 0, clientsAll: 0 },
    accounts: r.accounts.map((a) =>
      a.kind === "migrations" ? { ...a, open: null, openFrom: "" as const }
        : a.kind === "application" ? { ...a, open: 9, openFrom: "postgres" as const } : a),
  };
}

// The pool settings of the mockup (GET /api/v1/pool/settings): 10, 5,
// transaction, 1,000, 100; two databases, two accounts capped at 5 and 2,
// the explorer at 20: 73 connections out of 97, like poolReport().
export function poolSettingsView(o: Partial<PoolSettingsView> = {}): PoolSettingsView {
  return {
    values: { size: 10, reserve: 5, mode: "transaction", clients: 1000, maxConnections: 100 },
    bounds: { size: { min: 1, max: 500 }, reserve: { min: 0, max: 100 }, clients: { min: 10, max: 3000 }, maxConnections: { min: 20, max: 1000 } },
    modes: ["transaction", "session"],
    nofile: 4096,
    digests: { pgbouncer: "a".repeat(64), postgres: "b".repeat(64) },
    usage: { bases: ["blog", "boutique"], accountLimits: [5, 2], explorerLimits: [20], superuserReserved: 3, reserved: 0 },
    host: "vps-prod.exemple.fr",
    last: null,
    pending: null,
    ...o,
  };
}
