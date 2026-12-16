import { vi } from "vitest";
import type { InventoryLog, InventoryResponse, InventoryService } from "../../api-types";

// Test inventory and logs, shared by the tests of the inventory pages
// (Modules, Services, Configuration). Used by tests only.

export function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

export const AT = "2026-11-14T10:00:00Z";
// Next run 5 h after the inventory, on the hour: less than 24 h later in any
// time zone; shown in browser time.
const NEXT = new Date(Date.parse(AT) + 5 * 3600_000);
NEXT.setMinutes(0, 0, 0);
export const NEXT_TEXT = `next at ${String(NEXT.getHours()).padStart(2, "0")}:00`;
const ago = (s: number) => new Date(Date.parse(AT) - s * 1000).toISOString();

const svc = (over: Partial<InventoryService>): InventoryService => ({
  id: "x.service", label: "X", kind: "service", module: "", present: true, active: "active", sub: "running",
  since: ago(3 * 86400), restarts: 0, lastRun: null, lastResult: "", nextRun: null, ...over,
});

export function makeSnap(): InventoryResponse {
  return {
    at: AT, version: "1.4.0", durationMs: 6000, ageSeconds: 40,
    checks: [
      { id: "containers", title: "Containers", status: "ok", detail: "", fix: "", blocking: true },
      { id: "cert", title: "Certificate", status: "skipped", detail: "", fix: "", blocking: true },
    ],
    modules: [
      { name: "backups", on: false, title: "Backups", whenOn: "every night around 3:00", whenOff: "no automatic backup", userMustDo: "back up your databases yourself, if you want to", units: ["basalith-backup.service", "basalith-backup.timer"], channels: [] },
      { name: "alerts", on: true, title: "Alerts", whenOn: "Telegram or Discord", whenOff: "no message when there is a problem", userMustDo: "", units: ["basalith-alerts.service", "basalith-alerts.timer"], channels: ["ntfy", "email"] },
    ],
    services: [
      svc({ id: "basalith-postgres", label: "Postgres", kind: "container", active: "running", sub: "", restarts: 4 }),
      svc({ id: "basalith-collector.service", label: "Metrics collector" }),
      svc({ id: "basalith-backup.service", label: "Nightly backups", module: "backups", present: false, active: "", sub: "", since: null }),
      svc({ id: "basalith-backup.timer", label: "Nightly backups", kind: "timer", module: "backups", present: false, active: "", sub: "", since: null }),
      svc({ id: "basalith-alerts.service", label: "Alert check", module: "alerts", present: false, active: "", sub: "", since: null, error: "missing" }),
      svc({ id: "basalith-alerts.timer", label: "Alert check", kind: "timer", module: "alerts", sub: "waiting", lastRun: ago(7200), lastResult: "success", nextRun: NEXT.toISOString() }),
    ],
    config: [
      { id: "server", title: "Server", rows: [{ label: "Public address", value: "db.exemple.fr", mono: true, secret: false }] },
      { id: "postgres", title: "Postgres", error: "postgres_unreachable", rows: [{ label: "Port", value: "5432", mono: true, secret: false }] },
    ],
    ports: {
      mode: "nftables", note: "",
      open: [
        { port: 22, proto: "tcp", program: "sshd", origin: "SSH", command: "" },
        { port: 80, proto: "tcp", program: "", origin: "Basalith", command: "" },
        { port: 443, proto: "tcp", program: "nginx", origin: "kept open", command: "sudo basalith firewall close 443/tcp" },
        { port: 6432, proto: "tcp", program: "pgbouncer", origin: "Basalith", command: "" },
      ],
      docker: [{ port: 8080, proto: "tcp", program: "docker-proxy", origin: "published by Docker", command: "" }],
      blocked: [{ port: 3000, proto: "tcp", program: "node", origin: "", command: "sudo basalith firewall open 3000/tcp" }],
    },
  };
}

export function makeLogs(): Record<string, InventoryLog> {
  return {
    "basalith-postgres": {
      id: "basalith-postgres", filtered: true, at: AT,
      lines: [
        { at: "2026-11-14T09:59:00.123456Z", text: "database system is ready" },
        { at: "2026-11-14T09:59:30.000000Z", text: "FATAL:  password authentication failed for user \"***\"" },
      ],
    },
    "basalith-collector.service": { id: "basalith-collector.service", filtered: false, at: AT, lines: [{ at: "2026-11-14T09:58:00+0000", text: "inventory done" }] },
  };
}

// State of the fake server, changed by each test before the render.
export type FakeServer = {
  snap: InventoryResponse;
  logs: Record<string, InventoryLog>;
  inventoryStatus: number;
  // Status of the log reads (200: the log from `logs`).
  logStatus: number;
  // Body of GET /api/v1/server (default: the Postgres version alone).
  server?: object;
};

export function fakeServer(): FakeServer {
  return { snap: makeSnap(), logs: makeLogs(), inventoryStatus: 200, logStatus: 200 };
}

export function mockFetch(s: FakeServer) {
  const f = vi.fn(async (url: string) => {
    const u = String(url);
    if (u === "/api/v1/server") return json(s.server ?? { postgresVersion: "17.2" });
    if (u === "/api/v1/server/updates") return json({ state: null, attempts: [], auto: true, network: true, hour: "04:00" });
    if (u === "/api/v1/server/alerts") return json({ watch: false, channels: [], last: null, tests: {}, pending: null, viewUnreadable: false });
    if (s.inventoryStatus !== 200) return json({ error: { code: "not_found", message: "No inventory yet" } }, s.inventoryStatus);
    const m = u.match(/^\/api\/v1\/server\/inventory\/logs\/(.+)$/);
    if (m && s.logStatus === 404) return json({ error: { code: "not_found", message: "No log for this service." } }, 404);
    if (m && s.logStatus !== 200) return json({ error: { code: "internal", message: "Internal error, see the console log." } }, s.logStatus);
    if (m) return json(s.logs[decodeURIComponent(m[1])]);
    return json(s.snap);
  });
  vi.stubGlobal("fetch", f);
  return f;
}

export const urls = (f: ReturnType<typeof vi.fn>) => f.mock.calls.map((c) => String(c[0]));

export function setVisibility(v: "visible" | "hidden") {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => v });
  document.dispatchEvent(new Event("visibilitychange"));
}
