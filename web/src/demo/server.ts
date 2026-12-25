// Server-level API of the demo: server info, inventory and its logs,
// updates, alerts, domain, certificate and pool settings (internal/api:
// server.go, inventory.go, updates.go, alerts.go, domain.go, certificate.go,
// poolsettings.go). Requests that root handles on a real server (alerts,
// pool settings) go through the same states here, on a short timer that is
// read lazily on each GET: nothing runs between two reads.
import type {
  AlertsOutcome,
  AlertsResponse,
  DomainView,
  InventoryCheck,
  InventoryGroup,
  InventoryPorts,
  PortEntry,
  InventoryLog,
  InventoryModule,
  InventoryResponse,
  InventoryService,
  PoolResult,
  PoolSettingsView,
  PoolValues,
  ServerCache,
  ServerInfo,
  UpdateAttempt,
  UpdateComponent,
  UpdateRun,
  UpdateStep,
  UpdatesResponse,
} from "../api-types";
import { DAY, HOUR, MINUTE, noise, round1 } from "./data/clock";
import { cpuAt, diskAt, memAt } from "./data/metrics";
import { fail, ok, route, type DemoResponse } from "./router";
import {
  MIGRATE_POOL_SIZE,
  MODULE_NAMES,
  NOFILE_MARGIN,
  POOLER_NOFILE,
  POOL_BOUNDS,
  POOL_MODES,
  SERVER,
  backupsOf,
  iso,
  loadedAt,
  poolDigests,
  poolUsage,
  projectsByName,
  requestId,
  running,
  serverConnectionsAt,
  state,
  type ModuleName,
} from "./state";

const msgInvalid = "Invalid request.";
const msgPending = "A request is already in progress: wait for its result.";

const isObj = (x: unknown): x is Record<string, unknown> => typeof x === "object" && x !== null && !Array.isArray(x);
const onlyKeys = (o: Record<string, unknown>, keys: string[]) => Object.keys(o).every((k) => keys.includes(k));
// What Go's json.Decode accepts for a string, a bool and an int field (null
// leaves the zero value).
const isStr = (x: unknown) => x === undefined || x === null || typeof x === "string";
const isBool = (x: unknown) => x === undefined || x === null || typeof x === "boolean";
const isInt = (x: unknown) => x === undefined || x === null || (typeof x === "number" && Number.isInteger(x));

// --- GET /api/v1/server ----------------------------------------------------------

function certificate() {
  return { mode: state.domain.mode, notAfter: iso(state.domain.certNotAfter) };
}

// The shared Valkey: plausible numbers that move a little by the minute
// (read by GET /api/v1/server and GET /api/v1/cache). Clients: those of the
// accesses.
export function cacheNumbers(now: number) {
  const minute = Math.floor(now / MINUTE);
  const clients = state.cacheAccesses.reduce((n, a) => n + a.clients, 0);
  const maxBytes = SERVER.cacheMaxBytes;
  const usedBytes = clients === 0 ? 1_048_576 : Math.round(maxBytes * (0.165 + 0.02 * noise("cache-used", minute)));
  return { usedBytes, maxBytes, evictedKeys: 0, clients };
}

function cacheOf(now: number): ServerCache {
  return { enabled: true, port: SERVER.cachePort, ...cacheNumbers(now) };
}

export function serverInfo(now = Date.now()): ServerInfo {
  return {
    publicHost: SERVER.host,
    poolerPort: SERVER.poolerPort,
    poolerTLS: true,
    postgresVersion: running().postgresVersion,
    connections: serverConnectionsAt(now),
    maxConnections: state.pool.values.maxConnections,
    cpuPercent: round1(cpuAt(now)),
    memPercent: round1(memAt(now)),
    diskPercent: round1(diskAt(now)),
    vercelRegion: SERVER.vercelRegion,
    backupDir: SERVER.backupDir,
    backupRetentionDays: SERVER.backupRetentionDays,
    backupsEnabled: state.modules.backups,
    backupTime: SERVER.backupTime, utcOffsetMinutes: 0,
    certificate: certificate(),
    cache: cacheOf(now),
  };
}

route("GET", "/api/v1/server", () => ok(serverInfo()));

// --- Certificate --------------------------------------------------------------

// The self-signed certificate a server without a domain serves. The demo
// server has a domain (Let's Encrypt): the route answers 404 like the Go,
// unless the mode is self-signed.
export const SELF_SIGNED_PEM = `-----BEGIN CERTIFICATE-----
MIIBszCCAVmgAwIBAgIUQm9ZHk1v7r0Yc3Jt3G1lRkR0cXcwCgYIKoZIzj0EAwIw
GDEWMBQGA1UEAwwNMjAzLjAuMTEzLjEwMB4XDTI2MTEwMTAwMDAwMFoXDTM2MTAy
OTAwMDAwMFowGDEWMBQGA1UEAwwNMjAzLjAuMTEzLjEwMFkwEwYHKoZIzj0CAQYI
KoZIzj0DAQcDQgAEq3b6v0m1x0dJ2uX8yW6Qd1r3L9f2hT0bV4cN7kS5pE2aY9oZ
8wQ1u3fR6tH0jL2nM4xB7vC9eD1fA3gH5iK6laN/MH0wHQYDVR0OBBYEFF3n8o2L
p6v1Q4wR9tY7uI0e2a5cMB8GA1UdIwQYMBaAFF3n8o2Lp6v1Q4wR9tY7uI0e2a5c
MA8GA1UdEwEB/wQFMAMBAf8wKgYDVR0RBCMwIYcEywBxCoINMjAzLjAuMTEzLjEw
MAoGCCqGSM49BAMCA0gAMEUCIQDp7Jm0x1c4X2u5n6Q3r8t1v0w9y2z5a4b3c6d8
e0f1gAIgV1x2y3z4a5b6c7d8e9f0a1b2c3d4e5f6a7b8c9d0e1f2a3b=
-----END CERTIFICATE-----
`;

route("GET", "/api/v1/server/certificate.pem", (): DemoResponse => {
  if (state.domain.mode !== "selfsigned") return fail(404, "not_found", "No self-signed certificate on this server.");
  return {
    status: 200,
    body: SELF_SIGNED_PEM,
    headers: { "Content-Type": "application/x-pem-file", "Content-Disposition": `attachment; filename="basalith-server.pem"` },
  };
});

// --- Inventory ------------------------------------------------------------------

const MODULE_TEXT: Record<ModuleName, { title: string; whenOn: string; whenOff: string; userMustDo: string; units: string[] }> = {
  certificate: {
    title: "Certificate", whenOn: "Let's Encrypt on port 80, renewed twice a day", whenOff: "Basalith uses the certificate you provide",
    userMustDo: "get and renew the domain's certificate yourself (for example with certbot), and add basalith cert reload to its renewal",
    units: ["basalith-cert-renew.service", "basalith-cert-renew.timer"],
  },
  firewall: {
    title: "Firewall", whenOn: "Basalith rules: SSH, the pooler, Tailscale, and the ports of the list", whenOff: "Basalith does not touch any firewall rule",
    userMustDo: "open the pooler port and SSH yourself in your firewall or your hosting provider's", units: ["basalith-firewall.service", "basalith-firewall-nftables.service", "basalith-firewall-ssh.path", "basalith-firewall-ssh.service"],
  },
  protection: {
    title: "Protection", whenOn: "fail2ban on the pooler and the cache", whenOff: "the pooler and the cache are not protected against repeated password attempts",
    userMustDo: "", units: [],
  },
  backups: {
    title: "Backups", whenOn: "every night around 3:00", whenOff: "no automatic backup",
    userMustDo: "back up your databases yourself, if you want to", units: ["basalith-backup.service", "basalith-backup.timer"],
  },
  console: { title: "Console", whenOn: "web interface, locally or over Tailscale", whenOff: "no web interface", userMustDo: "", units: ["basalith-console.service"] },
  alerts: {
    title: "Alerts", whenOn: "Telegram or Discord", whenOff: "no message when there is a problem", userMustDo: "",
    units: ["basalith-alerts.service", "basalith-alerts.timer"],
  },
  updates: {
    title: "Automatic security updates",
    whenOn: `installs Basalith security updates by itself every night at ${SERVER.updatesHour}; never restarts the server unless you allow it`,
    whenOff: "only notifies you", userMustDo: "run sudo basalith upgrade when Basalith reports it",
    units: ["basalith-updates-auto.service", "basalith-updates-auto.timer"],
  },
};

function modules(): InventoryModule[] {
  return MODULE_NAMES.map((n) => {
    const t = MODULE_TEXT[n];
    return {
      name: n, on: state.modules[n], title: t.title, whenOn: t.whenOn, whenOff: t.whenOff, userMustDo: t.userMustDo,
      units: t.units, channels: n === "alerts" && state.modules.alerts ? [...state.alerts.channels] : [],
    };
  });
}

// Units (units.Names) and containers, with their labels and modules.
type Unit = { id: string; label: string; module: ModuleName | "" };
const UNITS: Unit[] = [
  { id: "basalith-console.service", label: "Console", module: "console" },
  { id: "basalith-collector.service", label: "Metrics collector", module: "" },
  { id: "basalith-cert-renew.service", label: "Certificate renewal", module: "certificate" },
  { id: "basalith-cert-renew.timer", label: "Certificate renewal", module: "certificate" },
  { id: "basalith-backup.service", label: "Nightly backups", module: "backups" },
  { id: "basalith-backup.timer", label: "Nightly backups", module: "backups" },
  { id: "basalith-pooler-log.service", label: "Pooler log copy", module: "" },
  { id: "basalith-log-trim.service", label: "Log cleanup", module: "" },
  { id: "basalith-log-trim.timer", label: "Log cleanup", module: "" },
  { id: "basalith-firewall.service", label: "Firewall", module: "firewall" },
  { id: "basalith-firewall-nftables.service", label: "Firewall reload after nftables", module: "firewall" },
  { id: "basalith-firewall-ssh.path", label: "Firewall: new SSH port", module: "firewall" },
  { id: "basalith-firewall-ssh.service", label: "Firewall: new SSH port", module: "firewall" },
  { id: "basalith-alerts.service", label: "Alert check", module: "alerts" },
  { id: "basalith-alerts.timer", label: "Alert check", module: "alerts" },
  { id: "basalith-inventory.service", label: "Server inventory", module: "" },
  { id: "basalith-inventory.timer", label: "Server inventory", module: "" },
  { id: "basalith-updates-check.service", label: "Update check", module: "" },
  { id: "basalith-updates-check.timer", label: "Update check", module: "" },
  { id: "basalith-updates-auto.service", label: "Automatic security updates", module: "updates" },
  { id: "basalith-updates-auto.timer", label: "Automatic security updates", module: "updates" },
  { id: "basalith-alerts-request.path", label: "Console requests for alerts", module: "" },
  { id: "basalith-alerts-request.service", label: "Console requests for alerts", module: "" },
  { id: "basalith-pool-request.path", label: "Console requests for the pool", module: "" },
  { id: "basalith-pool-request.service", label: "Console requests for the pool", module: "" },
  { id: "basalith-domain-request.path", label: "Console requests for the domain", module: "" },
  { id: "basalith-domain-request.service", label: "Console requests for the domain", module: "" },
];

// Last and next run of a timer at time t. The schedules of internal/units.
type Schedule = (t: number) => { last: number; next: number };
const every = (period: number, offset: number): Schedule => (t) => {
  const last = Math.floor((t - offset) / period) * period + offset;
  return { last, next: last + period };
};
const dailyAt = (hourUtc: number, minute: number): Schedule => every(DAY, hourUtc * HOUR + minute * MINUTE);
const SCHEDULES: Record<string, { schedule: Schedule; runSeconds: number }> = {
  // 03,15:17 with up to 1 h of random delay.
  "basalith-cert-renew": { schedule: every(12 * HOUR, 3 * HOUR + 41 * MINUTE), runSeconds: 2 },
  "basalith-backup": { schedule: dailyAt(3, 11), runSeconds: 38 },
  "basalith-log-trim": { schedule: every(10 * MINUTE, 3 * MINUTE + 12_000), runSeconds: 1 },
  "basalith-alerts": { schedule: every(5 * MINUTE, MINUTE + 7_000), runSeconds: 1 },
  "basalith-inventory": { schedule: every(MINUTE, 6_000), runSeconds: 2 },
  "basalith-updates-check": { schedule: dailyAt(6, 24), runSeconds: 4 },
  "basalith-updates-auto": { schedule: dailyAt(4, 0), runSeconds: 3 },
};

// The units that a request starts, and the last time they ran.
function requestRun(id: string): number | null {
  if (id === "basalith-alerts-request.service") return Date.parse(state.alerts.last?.at ?? "") || null;
  if (id === "basalith-pool-request.service") {
    const last = state.pool.last;
    return last && last.source === "console" ? Date.parse(last.at) : null;
  }
  return null;
}

function services(at: number): InventoryService[] {
  const boot = SERVER.bootedAt;
  const out: InventoryService[] = [
    {
      id: "basalith-postgres", label: "Postgres", kind: "container", module: "", present: true, active: "running", sub: "",
      since: iso(Math.max(boot + 41_000, Date.parse(state.pool.last?.at ?? "") || 0)), restarts: 0,
      lastRun: null, lastResult: "", nextRun: null,
    },
    {
      id: "basalith-pgbouncer", label: "PgBouncer pooler", kind: "container", module: "", present: true, active: "running", sub: "",
      since: iso(boot + 44_000), restarts: 0, lastRun: null, lastResult: "", nextRun: null,
    },
  ];
  for (const u of UNITS) {
    const kind = u.id.endsWith(".timer") ? "timer" : "service";
    const s: InventoryService = {
      id: u.id, label: u.label, kind, module: u.module, present: false, active: "", sub: "", since: null,
      restarts: 0, lastRun: null, lastResult: "", nextRun: null,
    };
    if (u.module !== "" && !state.modules[u.module]) {
      out.push(s);
      continue;
    }
    s.present = true;
    const base = u.id.replace(/\.(service|timer|path)$/, "");
    const sched = SCHEDULES[base];
    if (kind === "timer" && sched) {
      const { last, next } = sched.schedule(at);
      Object.assign(s, { active: "active", sub: "waiting", since: iso(boot + 30_000), lastRun: iso(last + sched.runSeconds * 1000), lastResult: "success", nextRun: iso(next) });
    } else if (sched) {
      // A service started by its timer: stopped between two runs.
      const { last } = sched.schedule(at);
      const end = last + sched.runSeconds * 1000;
      if (u.id === "basalith-inventory.service") {
        // The inventory is taken by this very service: it is running.
        Object.assign(s, { active: "activating", sub: "start", lastRun: iso(end - MINUTE), lastResult: "success" });
      } else if (end <= at) {
        Object.assign(s, { active: "inactive", sub: "dead", lastRun: iso(end), lastResult: "success" });
      } else {
        Object.assign(s, { active: "inactive", sub: "dead", lastRun: iso(end - (sched.schedule(at).next - last)), lastResult: "success" });
      }
    } else if (u.id.endsWith(".path")) {
      Object.assign(s, { active: "active", sub: "waiting", since: iso(boot + 30_000) });
    } else if (u.id === "basalith-firewall.service") {
      Object.assign(s, { active: "active", sub: "exited", since: iso(boot + 9_000) });
    } else if (u.id === "basalith-firewall-nftables.service") {
      // nftables.service is inactive by default on Ubuntu: this unit waits.
      Object.assign(s, { active: "inactive", sub: "dead", note: "nftables" });
    } else if (u.id === "basalith-firewall-ssh.service") {
      // Started by its .path unit when the SSH configuration changes: never yet.
      Object.assign(s, { active: "inactive", sub: "dead" });
    } else if (u.id.endsWith("-request.service")) {
      const ran = requestRun(u.id);
      Object.assign(s, { active: "inactive", sub: "dead", lastRun: ran !== null && ran <= at ? iso(ran) : null, lastResult: ran !== null && ran <= at ? "success" : "" });
    } else {
      const since = u.id === "basalith-console.service" ? loadedAt - 9 * DAY - 2 * HOUR : boot + 35_000;
      Object.assign(s, { active: "active", sub: "running", since: iso(since) });
    }
    out.push(s);
  }
  return out;
}

// Date of an English check ("Feb 8, 2027"), UTC.
const englishDate = (t: number) => new Date(t).toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" });
const POSTGRES_BEHIND = `Postgres ${SERVER.next.postgresVersion} is out, Basalith ships ${SERVER.postgresVersion}: install ${SERVER.next.version} (sudo basalith upgrade).`;

const formatAge = (ms: number) => (ms / HOUR < 48 ? `${Math.floor(ms / HOUR)} h` : `${Math.floor(ms / DAY)} days`);

function checks(at: number): InventoryCheck[] {
  const c = (id: string, title: string, detail: string): InventoryCheck => ({ id, title, status: "ok", detail, fix: "", blocking: false });
  const m = state.modules;
  const on = MODULE_NAMES.filter((n) => m[n]);
  const off = MODULE_NAMES.filter((n) => !m[n]);
  const modParts = [on.length ? `${on.join(", ")} enabled` : "", ...off.map((n) => `${n} disabled`)].filter(Boolean);
  const chans = [["telegram", "Telegram"], ["discord", "Discord"]].map(([id, t]) => `${t} ${state.alerts.channels.includes(id) ? "configured" : "not configured"}`);
  const days = Math.floor((state.domain.certNotAfter - at) / DAY);
  const latest = projectsByName().map((p) => backupsOf(p, at)[0]).filter(Boolean);
  const oldest = latest.reduce((x, b) => Math.max(x, at - Date.parse(b.at)), 0);
  const ports = [SERVER.poolerPort, ...(m.certificate ? [80] : [])].sort((a, b) => a - b).join(", ");
  return [
    c("modules", "Modules", `${modParts.join(" · ")} · alerts: ${chans.join(", ")}`),
    c("containers", "Containers", "basalith-postgres and basalith-pgbouncer running"),
    c("pool", "Connection pool settings", "applied as basalith.conf gives them"),
    c("services", "Core services", "pooler log copy, metrics collection, log cleanup, server inventory, update check and console requests active"),
    c("console", "Console", m.console ? "basalith-console.service active" : "disabled"),
    c("cert", "Certificate", `valid until ${englishDate(state.domain.certNotAfter)} (${days} ${days === 1 ? "day" : "days"})`),
    c("tls", "TLS", `TLS 1.3 · certificate valid for ${SERVER.host}`),
    c("sockets", "Listening ports", `Postgres and console local only, pooler open on port ${SERVER.poolerPort}`),
    c("ports", "Other ports", "no other port open to everyone"),
    c("firewall", "Firewall", m.firewall ? `the inet basalith table active, SSH and ${ports} open` : "disabled: managed outside Basalith"),
    c("ssh-rules", "SSH in the firewall", m.firewall ? "the firewall lets in every port sshd listens on (22)" : "not checked: the firewall is managed outside Basalith"),
    c("fail2ban", "fail2ban", m.protection ? `the basalith-pgbouncer jail watches port ${SERVER.poolerPort}, the basalith-valkey jail port ${SERVER.cachePort}` : "disabled"),
    c("backups", "Backups", `${latest.length} database(s), the oldest backup is ${formatAge(oldest)} old`),
    c("disk", "Disk", `${Math.round(100 - diskAt(at))}% free on /var/lib`),
    // The installer writes "db.example.com -> 203.0.113.10" with an arrow;
    // the demo writes it in words, like the domain check of the API.
    c("dns", "DNS", `${SERVER.host} points to ${SERVER.ip}`),
    c("updates-auto", "Automatic updates", m.updates ? `basalith-updates-auto.timer active, every night at ${SERVER.updatesHour}` : "disabled: Basalith only warns"),
    state.updates.installed
      ? c("updates", "Updates", `up to date (checked ${formatAge(Math.max(0, at - Date.parse(state.updates.last!.at)))} ago)`)
      : { ...c("updates", "Updates", POSTGRES_BEHIND.replace(/\.$/, "")), status: "failed", fix: "Run sudo basalith upgrade." },
  ];
}

function config(): InventoryGroup[] {
  const mono = (label: string, value: string) => ({ label, value, mono: true, secret: false });
  const plain = (label: string, value: string) => ({ label, value, mono: false, secret: false });
  const secret = (label: string, value: string) => ({ label, value, mono: false, secret: true });
  const ports = [SERVER.poolerPort, ...(state.modules.certificate ? [80] : [])].sort((a, b) => a - b).join(", ");
  return [
    { id: "server", title: "Server", rows: [mono("Basalith version", running().version), mono("Public address", SERVER.host), mono("Vercel region", `${SERVER.vercelRegion} (Frankfurt)`)] },
    {
      id: "postgres", title: "Postgres", rows: [
        mono("Version", running().postgresVersion), mono("Port", String(SERVER.postgresPort)),
        mono("max_connections", String(state.pool.values.maxConnections)), mono("shared_buffers", SERVER.sharedBuffers),
        mono("effective_cache_size", SERVER.effectiveCacheSize), mono("Locale ICU", SERVER.icuLocale), plain("pg_stat_statements", "active"),
      ],
    },
    {
      id: "pooler", title: "Pooler", rows: [
        mono("Port", String(SERVER.poolerPort)), plain("TLS", "Let's Encrypt"),
        plain("Mode", "transaction; migrations in session through the <project>_migrate alias"),
        secret("Authentication password", "set"),
      ],
    },
    {
      id: "console", title: "Console", rows: [
        mono("Listening on", `127.0.0.1:${SERVER.consolePort}`), mono("Port", String(SERVER.consolePort)),
        plain("Tailscale access", "yes"), mono("Accepted hosts", "none"), mono("Administrator email", SERVER.adminEmail),
      ],
    },
    {
      id: "backups", title: "Backups", rows: [
        mono("Folder", SERVER.backupDir), plain("Retention", `${SERVER.backupRetentionDays} days`), mono("Time", SERVER.backupTime),
        mono("S3 copy", "no"), secret("S3 keys", "missing"),
      ],
    },
    {
      id: "firewall", title: "Firewall", rows: [
        mono("Open ports", state.modules.firewall ? ports : "managed outside Basalith"), mono("Extra ports", "443"),
        plain("SSH rules found", `the inet basalith table active, SSH and ${ports} open`),
      ],
    },
    {
      id: "certificate", title: "Certificate", rows: [
        plain("Mode", "Let's Encrypt"), mono("ACME email", SERVER.acmeEmail),
        mono("End date", new Date(state.domain.certNotAfter).toISOString().slice(0, 10)),
      ],
    },
  ];
}

// Ports page, as ports.Build gives it: a kept nginx on 443, a container
// published on 8080, a node app on 3000 the firewall blocks. With the
// firewall module off, everything listening on a public address is open.
const OFF_NOTE = "The firewall is managed outside Basalith: these ports are not filtered by Basalith. To let Basalith manage it:";

function portLists(): InventoryPorts {
  const e = (port: number, program: string, origin: string, command = "", proto: PortEntry["proto"] = "tcp"): PortEntry => ({ port, proto, program, origin, command });
  const docker = [e(8080, "docker-proxy", "published by Docker")];
  if (!state.modules.firewall) {
    const open = [e(22, "sshd", ""), e(443, "nginx", ""), e(3000, "node", ""), e(SERVER.poolerPort, "pgbouncer", "")];
    return { mode: "off", open, docker, blocked: [], note: OFF_NOTE, noteCommand: "sudo basalith module enable firewall" };
  }
  const open = [
    e(22, "sshd", "SSH"),
    ...(state.modules.certificate ? [e(80, "", "Basalith")] : []),
    e(443, "nginx", "kept open", "sudo basalith firewall close 443/tcp"),
    e(SERVER.poolerPort, "pgbouncer", "Basalith"),
    e(41641, "tailscaled", "Basalith", "", "udp"),
  ];
  return { mode: "nftables", open, docker, blocked: [e(3000, "node", "", "sudo basalith firewall open 3000/tcp")], note: "", noteCommand: "" };
}

// The inventory is taken every minute (at second 6, for about 2.3 s).
function inventoryAt(now: number): number {
  return Math.floor((now - 6_000) / MINUTE) * MINUTE + 6_000;
}

export function inventory(now = Date.now()): InventoryResponse {
  const at = inventoryAt(now);
  return {
    at: iso(at), version: running().version, durationMs: 2300 + Math.floor(noise("inv", at / MINUTE) * 900),
    ageSeconds: Math.max(0, Math.floor((now - at) / 1000)),
    checks: checks(at), modules: modules(), services: services(at), config: config(), ports: portLists(),
  };
}

route("GET", "/api/v1/server/inventory", () => ok(inventory()));

// --- Logs of a service (the last lines, the most recent last) ---------------------

// "2026-12-05T03:11:38+0000", the journalctl short-iso format.
const shortIso = (t: number) => iso(t).replace(/\.\d{3}Z$/, "+0000");
// Docker timestamps: RFC 3339 with nanoseconds.
const dockerTs = (t: number) => iso(t).replace(/\.(\d{3})Z$/, (_m, ms: string) => `.${ms}${String(Math.floor(noise("ns", t) * 1e6)).padStart(6, "0")}Z`);

function logLines(id: string, at: number): { at: string; text: string }[] | null {
  const lines: { at: string; text: string }[] = [];
  const add = (t: number, text: string, ts = shortIso) => lines.push({ at: ts(t), text });
  const base = id.replace(/\.(service|timer|path)$/, "");
  const sched = SCHEDULES[base];
  switch (true) {
    case id === "basalith-postgres": {
      const t0 = Math.floor(at / (5 * MINUTE)) * 5 * MINUTE;
      for (let i = 5; i >= 0; i--) {
        const t = t0 - i * 5 * MINUTE;
        const buffers = 600 + Math.floor(noise("ckpt", t / MINUTE) * 2400);
        add(t + 1_000, "LOG:  checkpoint starting: time", dockerTs);
        add(t + 31_000, `LOG:  checkpoint complete: wrote ${buffers} buffers (${(buffers / 1310.72).toFixed(1)}%); 0 WAL file(s) added, 0 removed, 1 recycled; write=29.871 s, sync=0.004 s, total=29.902 s`, dockerTs);
        if (i === 2) add(t + 2 * MINUTE + 13_000, "LOG:  automatic vacuum of table \"analytics.public.events\": index scans: 1", dockerTs);
      }
      add(at - 4 * MINUTE + 21_000, "ERROR:  canceling statement due to statement timeout", dockerTs);
      return lines.sort((a, b) => a.at.localeCompare(b.at));
    }
    case id === "basalith-pgbouncer": {
      const t0 = Math.floor(at / MINUTE) * MINUTE;
      for (let i = 9; i >= 0; i--) {
        const t = t0 - i * MINUTE;
        const qps = 14 + Math.floor(noise("pgb", t / MINUTE) * 20);
        add(t, `LOG stats: ${Math.round(qps * 0.43)} xacts/s, ${qps} queries/s, 0 client parses/s, 0 server parses/s, 0 binds/s, in ${qps * 812} B/s, out ${qps * 4120} B/s, xact 1847 us, query 702 us, wait 9 us`, dockerTs);
      }
      return lines;
    }
    case id === "basalith-console.service":
      add(loadedAt - 9 * DAY - 2 * HOUR, `basalith console: listening on 127.0.0.1:${SERVER.consolePort}`);
      add(loadedAt - 9 * DAY - 2 * HOUR + 120, "basalith console: Tailscale address added to the accepted hosts");
      return lines;
    case id === "basalith-collector.service": {
      const t0 = Math.floor(at / MINUTE) * MINUTE;
      add(SERVER.bootedAt + 35_000, "collector: started, one sample a minute");
      for (let i = 4; i >= 0; i--) add(t0 - i * MINUTE + 3_000, "collector: sample saved (3 databases, 0 errors read)");
      return lines;
    }
    case id === "basalith-pooler-log.service":
      add(SERVER.bootedAt + 36_000, "Started basalith-pooler-log.service - Copy of the PgBouncer log.");
      return lines;
    case id === "basalith-firewall.service":
      add(SERVER.bootedAt + 8_000, "Starting basalith-firewall.service - Basalith firewall rules...");
      add(SERVER.bootedAt + 9_000, "Finished basalith-firewall.service - Basalith firewall rules.");
      return lines;
    case id === "basalith-firewall-nftables.service" || id === "basalith-firewall-ssh.service":
      // Never run: nftables.service is inactive, the SSH configuration has not changed.
      return lines;
    case id.endsWith(".path"):
      add(SERVER.bootedAt + 30_000, `Started ${id} - ${UNITS.find((u) => u.id === id)?.label ?? id}.`);
      return lines;
    case id.endsWith("-request.service"): {
      const ran = requestRun(id);
      if (ran === null || ran > at) return lines;
      add(ran - 1_200, `Starting ${id}...`);
      add(ran, `Request ${(id.startsWith("basalith-pool") ? state.pool.last?.id : state.alerts.last?.id)?.slice(0, 8) ?? "?"}: done`);
      add(ran + 200, `Finished ${id}.`);
      return lines;
    }
    case !!sched && id.endsWith(".timer"):
      add(SERVER.bootedAt + 30_000, `Started ${id}.`);
      return lines;
    case !!sched: {
      const s = sched!;
      const { last } = s.schedule(at);
      for (const start of [last - (s.schedule(at).next - last), last]) {
        if (start + s.runSeconds * 1000 > at) continue;
        add(start, `Starting ${id}...`);
        if (base === "basalith-backup") {
          for (const p of projectsByName()) {
            const b = backupsOf(p, start + DAY).find((x) => Math.abs(Date.parse(x.at) - start) < 2 * HOUR);
            if (b) add(Date.parse(b.at), `backup ${p.name}: ${(b.sizeBytes / 1024 / 1024).toFixed(1)} MB written to ${SERVER.backupDir}/${b.file}`);
          }
        } else if (base === "basalith-updates-check") {
          add(start + 2_000, `Basalith ${SERVER.version} installed, ${SERVER.next.version} available; Postgres ${SERVER.postgresVersion} behind ${SERVER.next.postgresVersion}; no reboot pending`);
        } else if (base === "basalith-updates-auto") {
          add(start + 1_000, "No security update to install");
        } else if (base === "basalith-cert-renew") {
          add(start + 1_500, `Certificate for ${SERVER.host} not due for renewal`);
        }
        add(start + s.runSeconds * 1000, `${id}: Deactivated successfully.`);
        add(start + s.runSeconds * 1000 + 1, `Finished ${id}.`);
      }
      return lines.sort((a, b) => a.at.localeCompare(b.at));
    }
  }
  return null;
}

route("GET", "/api/v1/server/inventory/logs/{id}", (req) => {
  const now = Date.now();
  const at = inventoryAt(now);
  const svc = services(at).find((s) => s.id === req.params.id);
  // No log for a unit turned off with its module, nor for an unknown id.
  const lines = svc && svc.present ? logLines(svc.id, at) : null;
  if (!lines) return fail(404, "not_found", "No log for this service.");
  const body: InventoryLog = { id: req.params.id, lines, filtered: svc!.kind === "container", at: iso(at) };
  return ok(body);
});

// --- Updates ----------------------------------------------------------------

// An update started from the page, as root would play it, faster.
export const UPDATE_PICKUP_MS = 600;
const UPDATE_STEPS: { step: UpdateStep; ms: number }[] = [
  { step: "prepare", ms: 2_000 }, { step: "backup", ms: 4_000 }, { step: "install", ms: 3_000 }, { step: "verify", ms: 2_400 },
];
export const UPDATE_MS = UPDATE_PICKUP_MS + UPDATE_STEPS.reduce((n, s) => n + s.ms, 0);

function settleUpdate(now: number): void {
  const job = state.updates.job;
  if (!job || now < job.startedAt + UPDATE_PICKUP_MS) return;
  const end = job.startedAt + UPDATE_MS;
  let left = now - job.startedAt - UPDATE_PICKUP_MS;
  const step = UPDATE_STEPS.find((s) => (left -= s.ms) < 0)?.step ?? "verify";
  const run: UpdateRun = {
    id: job.id, from: SERVER.version, version: SERVER.next.version, state: "running", step,
    startedAt: iso(job.startedAt), at: iso(Math.min(now, end)), elapsedSeconds: Math.floor((Math.min(now, end) - job.startedAt) / 1000),
  };
  if (now < end) {
    state.updates.last = run;
    return;
  }
  state.updates = { installed: true, last: { ...run, state: "installed", downtimeSeconds: 3, held: true }, job: null };
}

export function updates(now = Date.now()): UpdatesResponse {
  settleUpdate(now);
  const { installed, last, job } = state.updates;
  const here = running();
  // The daily check (OnCalendar=daily, random delay): 06:24 UTC. An install is followed by one.
  const daily = Math.floor((now - 6 * HOUR - 24 * MINUTE) / DAY) * DAY + 6 * HOUR + 24 * MINUTE + 3_000;
  const checked = installed && last ? Math.max(daily, Date.parse(last.at)) : daily;
  const attempts: UpdateAttempt[] = [
    ...(installed && last ? [{ at: last.at, version: last.version, result: "installed", downtimeSeconds: 3, held: true, source: "console" } as const] : []),
    { at: iso(dayAt(loadedAt - 11 * DAY, 4, 0, 41)), version: "v0.4.2", result: "installed", downtimeSeconds: 3, held: true },
    { at: iso(dayAt(loadedAt - 23 * DAY, 4, 2, 9)), result: "restarted", downtimeSeconds: 47, packages: ["linux-image-6.8.0-88-generic", "linux-modules-6.8.0-88-generic"] },
    { at: iso(dayAt(loadedAt - 34 * DAY, 4, 0, 37)), version: "v0.4.1", result: "installed", downtimeSeconds: 2, held: true },
  ];
  const component = (name: UpdateComponent["name"], from: string, to: string): UpdateComponent =>
    ({ name, installed: from, latest: to, kind: from === to ? "none" : "new" });
  return {
    state: {
      checkedAt: iso(checked),
      basalith: {
        status: "ok", installed: here.version, latest: SERVER.next.version, securitySince: "", postgres: SERVER.next.postgresVersion,
        pgbouncer: SERVER.next.pgbouncerVersion, summary: `Postgres ${SERVER.next.postgresVersion}, faster table pages on large tables, clearer pool restart messages.`,
        security: false, lastSuccess: iso(checked),
      },
      postgres: {
        status: installed ? "ok" : "warning", embedded: here.postgresVersion, upstream: SERVER.next.postgresVersion, eol: "2030-11-14T00:00:00Z",
        ...(installed ? {} : { behindSince: iso(daily), detail: POSTGRES_BEHIND }),
      },
      reboot: { required: false },
      ubuntu: { status: "ok", unattended: true, securityPending: 0 },
    },
    attempts: attempts.filter((a) => Date.parse(a.at) <= now),
    attemptsUnreadable: false,
    auto: state.modules.updates,
    network: true,
    autoReboot: false,
    hour: SERVER.updatesHour,
    settingsUnreadable: false,
    components: [
      component("postgres", here.postgresVersion, SERVER.next.postgresVersion),
      component("pgbouncer", here.pgbouncerVersion, SERVER.next.pgbouncerVersion),
      component("valkey", here.valkeyVersion, SERVER.next.valkeyVersion),
    ],
    poolMode: state.pool.values.mode,
    install: job ? { ready: false, why: "running" } : installed ? { ready: false, why: "none" } : { ready: true },
    run: last,
    pending: job?.id ?? null,
  };
}

// Nothing is installed: the page plays the steps, and a reload starts over.
route("POST", "/api/v1/server/updates/install", ({ body }) => {
  if (!isObj(body) || !onlyKeys(body, ["version"]) || !/^v\d+\.\d+\.\d+$/.test(String(body.version))) return fail(400, "invalid_request", msgInvalid);
  const now = Date.now();
  settleUpdate(now);
  if (state.updates.job) return fail(409, "request_pending", "An update is already in progress.");
  if (state.updates.installed || body.version !== SERVER.next.version) {
    return fail(409, "update_unavailable", "This version is no longer the one to install: reload the page.");
  }
  const id = requestId();
  state.updates.job = { id, startedAt: now };
  return { status: 202, body: { id } };
});

// The UTC time h:m:s of the day of t.
function dayAt(t: number, h: number, m: number, s: number): number {
  return Math.floor(t / DAY) * DAY + h * HOUR + m * MINUTE + s * 1000;
}

route("GET", "/api/v1/server/updates", () => ok(updates()));

// --- Alerts -----------------------------------------------------------------

// Root answers a request after about 2 s.
export const ALERTS_DELAY_MS = 2_000;

// Applies the request that root has finished processing, if any.
function settleAlerts(now: number): void {
  const job = state.alerts.job;
  if (!job || now < job.doneAt) return;
  const o: AlertsOutcome = { ...job.outcome, at: iso(job.doneAt) };
  job.apply();
  state.alerts.last = o;
  if (job.test && o.channel) state.alerts.tests = { ...state.alerts.tests, [o.channel]: o };
  state.alerts.job = null;
}

export function alerts(now = Date.now()): AlertsResponse {
  settleAlerts(now);
  return {
    watch: state.modules.alerts,
    channels: [...state.alerts.channels],
    last: state.alerts.last,
    tests: { ...state.alerts.tests },
    pending: state.alerts.job?.id ?? null,
    viewUnreadable: false,
  };
}

route("GET", "/api/v1/server/alerts", () => ok(alerts()));

const TITLES: Record<string, string> = { telegram: "Telegram", discord: "Discord" };
const NO_CHANNEL_LEFT = "No channel left: disable the module (sudo basalith module disable alerts) or set up a channel.";
// The control characters Go's unicode.IsControl sees (C0, DEL, C1).
// eslint-disable-next-line no-control-regex
const CONTROL = /[\u0000-\u001f\u007f-\u009f]/;
const QUOTES = /["'«»“”‘’`]/;

// alerts.NormalizeValues: the error text, or the cleaned values.
export function normalizeValues(ch: string, vals: string[]): { error: string } | { values: string[] } {
  const out: string[] = [];
  for (const raw of vals) {
    const v = raw.trim();
    if (CONTROL.test(v)) return { error: "the value contains a control character (line break, tab…): paste it on a single line" };
    if (QUOTES.test(v)) return { error: "the value contains quotation marks: paste it without quotation marks" };
    out.push(v);
  }
  if (ch === "discord") {
    const bad = "the Discord webhook URL must start with https://discord.com/api/webhooks/ (or https://discordapp.com/api/webhooks/)";
    let u: URL;
    try {
      u = new URL(out[0]);
    } catch {
      return { error: bad };
    }
    if (u.protocol !== "https:" || u.username || u.password || (u.host !== "discord.com" && u.host !== "discordapp.com")) return { error: bad };
    if (!u.pathname.startsWith("/api/webhooks/") || u.pathname === "/api/webhooks/") return { error: bad };
    return { values: out };
  }
  if (!/^[0-9]+:[A-Za-z0-9_-]+$/.test(out[0])) return { error: "the Telegram token must look like 123456789:AAH… (the one @BotFather gives you)" };
  if (!/^(-?[0-9]+|@[A-Za-z0-9_]{5,})$/.test(out[1])) {
    return { error: "the Telegram chat ID must be a number (for example -1001234567890) or a channel name (@mychannel)" };
  }
  return { values: out };
}

// What root does with a valid request (internal/cli/alerts_request.go apply).
function planAlerts(action: string, channel: string, values: string[], watch: boolean | null): { ok: boolean; message: string; apply: () => void } {
  const title = TITLES[channel] ?? "";
  const setWatch = (on: boolean) => () => {
    state.modules.alerts = on;
  };
  switch (action) {
    case "configure": {
      const n = normalizeValues(channel, values);
      if ("error" in n) return { ok: false, message: n.error, apply: () => {} };
      const add = () => {
        if (!state.alerts.channels.includes(channel)) state.alerts.channels = [...state.alerts.channels, channel].sort((a, b) => (a === "telegram" ? -1 : b === "telegram" ? 1 : 0));
      };
      if (watch !== true || state.modules.alerts) return { ok: true, message: `${title} saved`, apply: add };
      return { ok: true, message: `${title} saved; monitoring turned on`, apply: () => (add(), setWatch(true)()) };
    }
    case "remove": {
      const left = state.alerts.channels.filter((c) => c !== channel);
      const remove = () => {
        state.alerts.channels = left;
        delete state.alerts.tests[channel];
      };
      const done = `${title} removed`;
      if (left.length > 0 || !state.modules.alerts) return { ok: true, message: done, apply: remove };
      if (watch === null || watch) return { ok: true, message: `${done}. ${NO_CHANNEL_LEFT}`, apply: remove };
      return { ok: true, message: `${done}; monitoring turned off`, apply: () => (remove(), setWatch(false)()) };
    }
    case "test":
      if (!state.alerts.channels.includes(channel)) return { ok: false, message: `${title}: ${title} is not configured: save it first`, apply: () => {} };
      // The demo sends nothing: the result is the one of a message delivered.
      return { ok: true, message: `Test message sent on ${title}`, apply: () => {} };
    case "watch": {
      const on = watch === true;
      if (on === state.modules.alerts) return { ok: true, message: on ? "Monitoring is already on" : "Monitoring is already off", apply: () => {} };
      return { ok: true, message: on ? "Monitoring turned on" : "Monitoring turned off", apply: setWatch(on) };
    }
  }
  return { ok: false, message: "unknown action", apply: () => {} };
}

route("POST", "/api/v1/server/alerts/requests", ({ body }) => {
  const invalid = () => fail(400, "invalid_request", msgInvalid);
  const b = body;
  if (!isObj(b) || !onlyKeys(b, ["action", "channel", "values", "watch"])) return invalid();
  if (!isStr(b.action) || !isStr(b.channel) || !isBool(b.watch)) return invalid();
  if (b.values !== undefined && b.values !== null && !(Array.isArray(b.values) && b.values.every((v) => typeof v === "string"))) return invalid();
  const now = Date.now();
  settleAlerts(now);
  if (state.alerts.job) return fail(409, "request_pending", msgPending);

  // alerts.ParseRequest: the shape root accepts.
  const action = (b.action as string | null) ?? "";
  const channel = (b.channel as string | null) ?? "";
  const values = (b.values as string[] | null | undefined) ?? [];
  const watch = (b.watch as boolean | null | undefined) ?? null;
  if (!["configure", "remove", "test", "watch"].includes(action)) return invalid();
  if (action === "watch") {
    if (channel !== "") return invalid();
  } else if (channel !== "telegram" && channel !== "discord") return invalid();
  if (action === "configure") {
    if (values.length !== (channel === "telegram" ? 2 : 1)) return invalid();
  } else if (values.length !== 0) return invalid();
  if ((action === "watch" && watch === null) || (action === "test" && watch !== null)) return invalid();
  if (JSON.stringify(b).length > 4096) return invalid();

  const id = requestId();
  const plan = planAlerts(action, channel, values, watch);
  state.alerts.job = {
    id, at: now, doneAt: now + ALERTS_DELAY_MS, test: action === "test",
    outcome: { id, action: action as AlertsOutcome["action"], ...(action !== "watch" ? { channel } : {}), ok: plan.ok, message: plan.message },
    apply: plan.apply,
  };
  return { status: 202, body: { id } };
});

// --- Domain ---------------------------------------------------------------------

const PINNED_NOTE = "Applications that verify the server with basalith-server.pem will stop connecting when the certificate changes.";

function isIP(h: string): boolean {
  return /^\d{1,3}(\.\d{1,3}){3}$/.test(h) || h.includes(":");
}

// install.DomainRefusal: why a domain cannot be added (null: it can).
function domainRefusal(): string | null {
  if (!state.modules.certificate) {
    return "The certificate module is off: your certificate is managed outside Basalith. Adding a domain from Basalith needs the certificate module: sudo basalith module enable certificate.";
  }
  if (!isIP(SERVER.host)) {
    return `This server already has a domain (${SERVER.host}). Changing it is not supported. Keep ${SERVER.host}, or install Basalith again on a blank server with the new domain.`;
  }
  return null;
}

export function domainView(): DomainView {
  const canAdd = domainRefusal() === null;
  return {
    mode: state.domain.mode,
    host: SERVER.host,
    canAdd,
    records: canAdd ? [{ type: "A", value: SERVER.ip }] : [],
    certificate: certificate(),
    pinnedNote: PINNED_NOTE,
    last: state.domain.last,
    pending: null,
  };
}

route("GET", "/api/v1/server/domain", () => ok(domainView()));

const LDH = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
export function validDomain(d: string): boolean {
  if (d.length > 253 || isIP(d)) return false;
  const labels = d.split(".");
  if (labels.length < 2 || !labels.every((l) => LDH.test(l))) return false;
  return !/^[0-9]+$/.test(labels[labels.length - 1]);
}

// readDomain + domainRefused of internal/api/domain.go.
function domainRequest(body: unknown): DemoResponse | null {
  const ok = isObj(body) && onlyKeys(body, ["domain"]) && isStr(body.domain);
  const d = ok ? String((body as { domain?: string | null }).domain ?? "").trim().replace(/\.$/, "").toLowerCase() : "";
  if (!ok || !validDomain(d) || JSON.stringify(body).length > 4096) {
    return fail(400, "invalid_domain", "Give the full domain name, for example db.example.com.");
  }
  const refused = domainRefusal();
  if (refused) return fail(409, "domain_refused", refused);
  return null;
}

// The demo server always has a domain: a valid request is refused (409)
// before any DNS check or request, as on a real server with a domain.
const unreachable = () => fail(500, "internal", "Internal error, see the console log.");

route("POST", "/api/v1/server/domain/check", ({ body }) => domainRequest(body) ?? unreachable());

route("POST", "/api/v1/server/domain", ({ body }) => domainRequest(body) ?? unreachable());

// --- Pool settings ------------------------------------------------------------------

// Root reads the request within a second, then applies it: a PgBouncer reload
// is quick, a Postgres restart (max_connections) takes longer.
export const POOL_PICKUP_MS = 600;
export const POOL_RELOAD_MS = 2_000;
export const POOL_RESTART_MS = 4_500;

function settlePool(now: number): void {
  const job = state.pool.job;
  if (!job || now < job.runningAt) return;
  const base: PoolResult = {
    id: job.id, source: "console", state: "running", message: job.restart ? "Postgres is restarting" : "PgBouncer is reloading its settings",
    before: job.before, restart: job.restart, startedAt: iso(job.startedAt), at: iso(job.runningAt),
  };
  if (now < job.doneAt) {
    state.pool.last = base;
    return;
  }
  state.pool.values = { ...job.after };
  state.pool.revision++;
  const secs = job.downtimeSeconds.toFixed(1);
  state.pool.last = {
    ...base, state: "applied", after: { ...job.after },
    message: job.restart ? `Settings applied; requests through PgBouncer waited ${secs} s, none refused` : "Settings applied",
    ...(job.restart ? { downtimeSeconds: job.downtimeSeconds, held: true } : {}),
    at: iso(job.doneAt),
  };
  state.pool.job = null;
}

export function poolSettings(now = Date.now()): PoolSettingsView {
  settlePool(now);
  return {
    values: { ...state.pool.values },
    bounds: POOL_BOUNDS,
    modes: POOL_MODES,
    nofile: POOLER_NOFILE,
    digests: poolDigests(),
    usage: poolUsage(),
    host: SERVER.host,
    last: state.pool.last,
    pending: state.pool.job?.id ?? null,
  };
}

route("GET", "/api/v1/pool/settings", () => ok(poolSettings()));

// poolsettings.BudgetOf: total connections the pools can open, and what
// Postgres accepts from ordinary roles.
export function budgetOf(v: PoolValues, u = poolUsage()) {
  const pool = v.size + v.reserve;
  const migr = MIGRATE_POOL_SIZE + v.reserve;
  const available = v.maxConnections - u.superuserReserved - u.reserved;
  const migrations = migr * u.bases.length;
  const accounts = u.accountLimits.reduce((n, l) => n + (l < 0 ? pool + migr : l), 0);
  const explorer = u.explorerLimits.reduce((n, l) => n + Math.max(0, l), 0);
  const total = pool * u.bases.length + migrations + accounts + explorer;
  return { perBase: pool, migrations, accounts, explorer, total, available, margin: available - total };
}

// poolsettings.Validate: null or the reason of the refusal.
export function validatePool(cur: PoolValues, want: PoolValues): string | null {
  const errs: string[] = [];
  const check = (label: string, n: number, b: { min: number; max: number }) => {
    if (n < b.min || n > b.max) errs.push(`${label} must be between ${b.min} and ${b.max}`);
  };
  check("the pool size", want.size, POOL_BOUNDS.size);
  check("the reserve", want.reserve, POOL_BOUNDS.reserve);
  check("the maximum number of clients", want.clients, POOL_BOUNDS.clients);
  check("the Postgres maximum", want.maxConnections, POOL_BOUNDS.maxConnections);
  if (!POOL_MODES.includes(want.mode)) errs.push("the mode must be transaction or session");
  if (errs.length > 0) return errs.join("; ");
  if (want.size === cur.size && want.reserve === cur.reserve && want.mode === cur.mode && want.clients === cur.clients && want.maxConnections === cur.maxConnections) {
    return "nothing to change";
  }
  const nb = budgetOf(want);
  const need = want.clients + nb.total + NOFILE_MARGIN;
  if (need > POOLER_NOFILE) {
    return `PgBouncer would need ${need} file descriptors (${want.clients} clients, ${nb.total} pool connections, ${NOFILE_MARGIN} margin), it has ${POOLER_NOFILE}: lower the maximum number of clients`;
  }
  const was = budgetOf(cur);
  const over = nb.total - nb.available;
  if (over > 0 && over >= was.total - was.available) {
    return `the pools could open ${nb.total} connections, Postgres accepts ${nb.available}: lower the size or the reserve, or raise the Postgres maximum`;
  }
  return null;
}

const HEX64 = /^[0-9a-f]{64}$/;

route("POST", "/api/v1/pool/settings", ({ body }) => {
  const invalid = () => fail(400, "invalid_request", msgInvalid);
  const refused = (reason: string) => fail(400, "settings_refused", reason);
  // Strict decoding of PoolSettingsInput.
  const b = body;
  if (!isObj(b) || !onlyKeys(b, ["values", "digests", "restart"]) || !isBool(b.restart)) return invalid();
  if (b.values !== undefined && b.values !== null && !isObj(b.values)) return invalid();
  if (b.digests !== undefined && b.digests !== null && !isObj(b.digests)) return invalid();
  const v = (b.values ?? {}) as Record<string, unknown>;
  const d = (b.digests ?? {}) as Record<string, unknown>;
  if (!onlyKeys(v, ["size", "reserve", "mode", "clients", "maxConnections"]) || !onlyKeys(d, ["pgbouncer", "postgres"])) return invalid();
  if (!isInt(v.size) || !isInt(v.reserve) || !isInt(v.clients) || !isInt(v.maxConnections) || !isStr(v.mode)) return invalid();
  if (!isStr(d.pgbouncer) || !isStr(d.postgres)) return invalid();
  if (JSON.stringify(b).length > 4096) return invalid();

  const now = Date.now();
  settlePool(now);
  if (state.pool.job) return fail(409, "request_pending", msgPending);

  const want: PoolValues = {
    size: (v.size as number | null) ?? 0, reserve: (v.reserve as number | null) ?? 0, mode: (v.mode as string | null) ?? "",
    clients: (v.clients as number | null) ?? 0, maxConnections: (v.maxConnections as number | null) ?? 0,
  };
  const digests = { pgbouncer: (d.pgbouncer as string | null) ?? "", postgres: (d.postgres as string | null) ?? "" };
  const restart = b.restart === true;
  // poolsettings.ParseRequest.
  if (!HEX64.test(digests.pgbouncer) || !HEX64.test(digests.postgres) || want.mode === "") return invalid();

  const cur = state.pool.values;
  const cd = poolDigests();
  if (digests.pgbouncer !== cd.pgbouncer || digests.postgres !== cd.postgres) {
    return refused("the settings changed since the page was opened, reload it");
  }
  const maxChanges = want.maxConnections !== cur.maxConnections;
  if (maxChanges && !restart) return refused("the Postgres maximum changes: the request must confirm the restart");
  const reason = validatePool(cur, want);
  if (reason) return refused(reason);

  const id = requestId();
  state.pool.job = {
    id, before: { ...cur }, after: want, restart: maxChanges, startedAt: now, runningAt: now + POOL_PICKUP_MS,
    doneAt: now + (maxChanges ? POOL_RESTART_MS : POOL_RELOAD_MS),
    downtimeSeconds: maxChanges ? Math.round((1.6 + noise("downtime", now) * 1.4) * 10) / 10 : 0,
  };
  return { status: 202, body: { id } };
});
