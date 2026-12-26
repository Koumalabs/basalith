import type {
  UpdateAttempt, UpdateCache, UpdateComponent, UpdateOffer, UpdateRun, UpdatesResponse, UpdatesState, UpdateStatus, UpdateStep, UpdateWhy,
} from "./api-types";
import { LOCALE } from "./format";

// Rules shared by the banner (Shell) and the server "Updates" page.
// The texts come from the server already cleaned; they are always
// rendered as text (React escapes), never as HTML.

export const UPDATES_PATH = "/api/v1/server/updates";
export const UPDATES_ANCHOR = "srv-updates";
// The card has its own page, Server → Updates.
export const UPDATES_DETAILS = "/server/updates";
export const UPGRADE_CMD = "sudo basalith upgrade";
export const REBOOT_CMD = "sudo reboot";
export const UBUNTU_ON_CMD = "sudo systemctl enable --now unattended-upgrades apt-daily-upgrade.timer";
export const UBUNTU_LOG_CMD = "sudo tail -n 50 /var/log/unattended-upgrades/unattended-upgrades.log";

const HOUR = 3600_000;
const DAY = 24 * HOUR;
// Pending reboot: reported after 24 h, like the alert
// (internal/alerts, updatesRebootAfter).
export const REBOOT_WARN_MS = 24 * HOUR;
// An installed update is announced for 7 days.
export const INSTALLED_INFO_MS = 7 * DAY;

const obj = (x: unknown): x is Record<string, unknown> => typeof x === "object" && x !== null && !Array.isArray(x);
const str = (x: unknown) => (typeof x === "string" ? x : "");
const optStr = (x: unknown) => (typeof x === "string" && x !== "" ? x : undefined);
const STATUSES: UpdateStatus[] = ["ok", "warning", "error", "not-configured", "disabled"];
const status = (x: unknown): UpdateStatus => (STATUSES.includes(x as UpdateStatus) ? (x as UpdateStatus) : "");
const strs = (x: unknown) => (Array.isArray(x) ? x.filter((v): v is string => typeof v === "string") : undefined);
const RESULTS = ["installed", "failed", "blocked", "restarted", "announced"];
// oneOf keeps a value of the list, and nothing else.
const oneOf = <T extends string>(list: readonly T[], x: unknown): T | undefined => (list.includes(x as T) ? (x as T) : undefined);
const num = (x: unknown) => (typeof x === "number" && Number.isFinite(x) ? x : undefined);
const CACHE: UpdateCache[] = ["kept", "emptied"];
const SERVICES: UpdateComponent["name"][] = ["postgres", "pgbouncer", "valkey"];
const KINDS: UpdateComponent["kind"][] = ["new", "rebuilt", "none", "unknown"];
const RUNS: UpdateRun["state"][] = ["running", "installed", "refused", "failed", "interrupted"];
const STEPS: UpdateStep[] = ["prepare", "backup", "install", "verify", "rollback"];
const WHYS: UpdateWhy[] = ["none", "unpublished", "settings", "network", "running", "interrupted"];

function parseComponents(x: unknown): UpdateComponent[] {
  if (!Array.isArray(x)) return [];
  return x.flatMap((c): UpdateComponent[] => {
    const name = obj(c) ? oneOf(SERVICES, c.name) : undefined;
    const kind = obj(c) ? oneOf(KINDS, c.kind) : undefined;
    return obj(c) && name && kind ? [{ name, kind, installed: str(c.installed), latest: optStr(c.latest) }] : [];
  });
}

function parseOffer(x: unknown): UpdateOffer {
  if (!obj(x)) return { ready: false };
  const why = oneOf(WHYS, x.why);
  return why ? { ready: false, why } : { ready: x.ready === true };
}

function parseRun(x: unknown): UpdateRun | null {
  const state = obj(x) ? oneOf(RUNS, x.state) : undefined;
  if (!obj(x) || !state || typeof x.id !== "string" || x.id === "") return null;
  return {
    id: x.id, from: str(x.from), version: str(x.version), state, step: oneOf(STEPS, x.step), message: optStr(x.message),
    inconsistent: x.inconsistent === true, downtimeSeconds: num(x.downtimeSeconds), held: x.held === true,
    cache: oneOf(CACHE, x.cache), cacheWhy: optStr(x.cacheWhy),
    startedAt: str(x.startedAt), at: str(x.at), elapsedSeconds: num(x.elapsedSeconds) ?? 0,
  };
}

// parseUpdates rereads the response without trusting it: an unexpected
// shape returns null (nothing is shown), a missing field takes its
// empty value.
export function parseUpdates(x: unknown): UpdatesResponse | null {
  if (!obj(x) || !Array.isArray(x.attempts) || typeof x.auto !== "boolean" || typeof x.hour !== "string") return null;
  let state: UpdatesState | null = null;
  if (x.state !== null) {
    const s = x.state;
    if (!obj(s) || !obj(s.basalith) || !obj(s.postgres) || !obj(s.reboot) || !obj(s.ubuntu)) return null;
    const b = s.basalith, p = s.postgres, r = s.reboot, u = s.ubuntu;
    state = {
      checkedAt: str(s.checkedAt),
      basalith: {
        status: status(b.status), installed: str(b.installed), latest: str(b.latest), securitySince: str(b.securitySince),
        postgres: str(b.postgres), pgbouncer: str(b.pgbouncer), summary: str(b.summary), security: b.security === true,
        lastSuccess: optStr(b.lastSuccess), failingSince: optStr(b.failingSince), error: optStr(b.error),
      },
      postgres: {
        status: status(p.status), embedded: str(p.embedded), upstream: str(p.upstream),
        eol: optStr(p.eol), behindSince: optStr(p.behindSince), detail: optStr(p.detail),
      },
      reboot: { required: r.required === true, since: optStr(r.since), packages: strs(r.packages) },
      ubuntu: {
        status: status(u.status), unattended: u.unattended === true,
        securityPending: typeof u.securityPending === "number" ? u.securityPending : 0, pendingSince: optStr(u.pendingSince),
      },
    };
  }
  const attempts: UpdateAttempt[] = [];
  for (const a of x.attempts) {
    if (!obj(a) || typeof a.at !== "string" || !RESULTS.includes(a.result as string)) continue;
    attempts.push({
      at: a.at, version: optStr(a.version), result: a.result as UpdateAttempt["result"], reason: optStr(a.reason),
      downtimeSeconds: typeof a.downtimeSeconds === "number" ? a.downtimeSeconds : undefined,
      held: a.held === true, packages: strs(a.packages), rebootRefused: a.rebootRefused === true,
      source: a.source === "console" ? "console" : undefined, cache: oneOf(CACHE, a.cache),
    });
  }
  return {
    state, attempts, attemptsUnreadable: x.attemptsUnreadable === true,
    auto: x.auto, network: x.network === true, autoReboot: x.autoReboot === true, hour: x.hour, settingsUnreadable: x.settingsUnreadable === true,
    ...(typeof x.build === "string" && DEV_BUILD.test(x.build) ? { build: x.build } : {}),
    components: parseComponents(x.components), poolMode: optStr(x.poolMode), install: parseOffer(x.install),
    run: parseRun(x.run), pending: optStr(x.pending) ?? null,
  };
}

// Same shape as the server's devBuildRe (internal/api/updates.go).
const DEV_BUILD = /^[0-9a-f]{7,40}(-dirty)?$/;

const valid = (iso: string | undefined): iso is string => !!iso && !Number.isNaN(Date.parse(iso));
const pad = (n: number) => String(n).padStart(2, "0");

// "Nov 16", with the year if it is not the year of now; browser time.
export function dayLabel(iso: string, now: Date): string {
  const d = new Date(iso);
  const opts: Intl.DateTimeFormatOptions = { day: "numeric", month: "short" };
  if (d.getFullYear() !== now.getFullYear()) opts.year = "numeric";
  return d.toLocaleDateString(LOCALE, opts);
}
// "04:02", browser time.
export function timeLabel(iso: string): string {
  const d = new Date(iso);
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}
// "Nov 16 at 04:02".
export const whenLabel = (iso: string, now: Date) => `${dayLabel(iso, now)} at ${timeLabel(iso)}`;

// Downtime: "12 s", "1 min 15 s", "2 min".
export function formatDowntime(seconds: number): string {
  const s = Math.max(0, Math.round(seconds));
  if (s < 60) return `${s} s`;
  const m = Math.floor(s / 60), r = s % 60;
  return r === 0 ? `${m} min` : `${m} min ${r} s`;
}

// The last attempt for a version (attempts go from the most
// recent to the oldest).
export const lastAttemptFor = (attempts: UpdateAttempt[], version: string) =>
  attempts.find((a) => a.version === version);

export type Warning = { key: string; title: string; text: string; cmd?: string };

// Security update due (not installed): where it stands (lead, empty when
// there is nothing to say), and whether nothing more happens on its own.
function securityStand(r: UpdatesResponse, now: Date): { version: string; postgres: string; lead: string; byHand: boolean } | null {
  const b = r.state?.basalith;
  if (!b || b.status === "not-configured" || !b.security || !b.latest) return null;
  const base = { version: b.latest, postgres: b.postgres };
  const nightly = r.auto && r.network && b.status !== "disabled";
  const next = `Next try tonight at ${r.hour} (server time).`;
  const last = lastAttemptFor(r.attempts, b.latest);
  const why = last?.reason ? `: ${last.reason}` : "";
  // The night never retries after its own failure; one from the console does not count.
  const night = r.attempts.find((a) => a.version === b.latest && a.source !== "console")?.result;
  const again = nightly && night !== "failed" && night !== "announced";
  if (last?.source === "console" && (last.result === "failed" || last.result === "blocked")) {
    const lead = `The install started from the console ${last.result === "failed" ? "failed" : "was refused"}${why}.`;
    return again ? { ...base, lead: `${lead} ${next}`, byHand: false } : { ...base, lead, byHand: true };
  }
  if (night === "failed") return { ...base, lead: `The automatic install failed${why}.`, byHand: true };
  if (night === "announced") return { ...base, lead: "It does not install on its own: it needs your confirmation.", byHand: true };
  if (!nightly) return { ...base, lead: "", byHand: true };
  if (last?.result === "blocked") return { ...base, lead: `Blocked on ${dayLabel(last.at, now)}${why}. ${next}`, byHand: false };
  return { ...base, lead: `Will install tonight at ${r.hour} (server time).`, byHand: false };
}

// Security update due (not installed): what the console says about it. null: nothing.
export function securityLine(r: UpdatesResponse, now: Date): Warning | null {
  const s = securityStand(r, now);
  if (!s) return null;
  const title = `Security update: Basalith ${s.version}${s.postgres ? ` (Postgres ${s.postgres})` : ""}`;
  if (!s.byHand) return { key: "security", title, text: s.lead };
  return { key: "security", title, text: [s.lead, "Install it:"].filter(Boolean).join(" "), cmd: UPGRADE_CMD };
}

// The same on the Updates page, which has a button to install it.
export const securityLead = (r: UpdatesResponse, now: Date): string => securityStand(r, now)?.lead ?? "";

// The result of the last update started from the console, as long as it says
// something about the server as it is: an install for a day, a refusal or a
// failure while this version is still the one to install, and an update that
// left the server in between until it is back in order.
export function runOutcome(r: UpdatesResponse, now: Date): UpdateRun | null {
  const run = r.run;
  if (!run || run.state === "running") return null;
  const between = run.state === "interrupted" || run.inconsistent;
  const interrupted = r.install?.why === "interrupted";
  if (interrupted && !between) return null; // a later update, started elsewhere
  if (run.state === "installed") return valid(run.at) && now.getTime() - Date.parse(run.at) < DAY ? run : null;
  const b = r.state?.basalith;
  if (b && b.latest === run.version && newer(b.latest, b.installed)) return run;
  return between && interrupted ? run : null;
}

// The banner warnings. Untracked versions (not-configured,
// spec § 5.2): nothing about Basalith (securityLine), like the alerts; the
// reboot and Ubuntu keep their rules. A normal version is not there
// (it is in the section of the Server page).
export function bannerWarnings(r: UpdatesResponse, now: Date): Warning[] {
  const s = r.state;
  if (!s) return [];
  const out: Warning[] = [];
  const sec = securityLine(r, now);
  if (sec) out.push(sec);

  const rb = s.reboot;
  if (rb.required && valid(rb.since) && now.getTime() - Date.parse(rb.since) > REBOOT_WARN_MS) {
    const refused = r.attempts.find((a) => a.rebootRefused && Date.parse(a.at) >= Date.parse(rb.since!));
    if (!r.auto || !r.autoReboot || refused) {
      out.push({
        key: "restart",
        title: `Server restart pending since ${dayLabel(rb.since, now)}`,
        text: refused
          ? `The automatic restart did not happen${refused.reason ? `: ${refused.reason}` : ""}. Restart the server yourself:`
          : r.auto
            ? "Automatic restart is turned off. Restart the server yourself:"
            : "Automatic updates are turned off. Restart the server yourself:",
        cmd: REBOOT_CMD,
      });
    }
  }

  const ub = ubuntuLine(s, now);
  if (ub) out.push(ub);
  return out;
}

// Blocked Ubuntu fixes (warning status), as doctor says it.
export function ubuntuLine(s: UpdatesState, now: Date): Warning | null {
  const u = s.ubuntu;
  if (u.status !== "warning") return null;
  const title = "Ubuntu security fixes blocked";
  if (!u.unattended) return { key: "ubuntu", title, text: "Ubuntu automatic updates are turned off. Turn them back on:", cmd: UBUNTU_ON_CMD };
  const n = u.securityPending;
  const since = valid(u.pendingSince) ? ` since ${dayLabel(u.pendingSince, now)}` : "";
  return {
    key: "ubuntu", title,
    text: `${n} Ubuntu security fix${n === 1 ? "" : "es"} pending${since}: unattended-upgrades does not install them. Check its log:`,
    cmd: UBUNTU_LOG_CMD,
  };
}

export type Info = { version: string; text: string };

// The last update installed, if it is under 7 days old.
export function bannerInfo(r: UpdatesResponse, now: Date): Info | null {
  if (!r.state || r.state.basalith.status === "not-configured") return null;
  const a = r.attempts.find((x) => x.result === "installed" && x.version && valid(x.at));
  if (!a || !a.version) return null;
  const age = now.getTime() - Date.parse(a.at);
  if (age < 0 || age > INSTALLED_INFO_MS) return null;
  const cut = a.downtimeSeconds ? ` (${a.held ? "requests waited" : "downtime:"} ${formatDowntime(a.downtimeSeconds)})` : "";
  return { version: a.version, text: `${a.source === "console" ? "Installed from the console" : "Security update installed"} on ${whenLabel(a.at, now)}${cut}.` };
}

// "v1.4.3" newer than "v1.4.1" (false if either is not a
// vX.Y.Z version).
export function newer(a: string, b: string): boolean {
  const parse = (v: string) => /^v(\d+)\.(\d+)\.(\d+)$/.exec(v)?.slice(1).map(Number);
  const x = parse(a), y = parse(b);
  if (!x || !y) return false;
  for (let i = 0; i < 3; i++) if (x[i] !== y[i]) return x[i] > y[i];
  return false;
}
