import type { InventoryModule, InventoryService } from "../../api-types";
import { formatClock, formatDay, formatDuration } from "../../format";

export type Tone = "ok" | "err" | "mute";

// Log lines tinted red.
export const LOG_ERR = /error|fatal|panic|failed/i;

const secondsSince = (iso: string, now: number) => (now - Date.parse(iso)) / 1000;

// Service started by a timer or a path unit of the inventory (the console
// requests: basalith-*-request.path): stopped between two runs, which is
// normal.
function timed(s: InventoryService, all: InventoryService[]): boolean {
  if (s.kind !== "service" || !s.id.endsWith(".service")) return false;
  const base = s.id.replace(/\.service$/, "");
  return all.some((o) => o.id === `${base}.timer` || o.id === `${base}.path`);
}

const lastFailed = (s: InventoryService) => s.lastResult !== "" && s.lastResult !== "success";

// The inventory service is always "running" in the inventory it writes:
// its row shows the previous run, when there is one.
const SELF = "basalith-inventory.service";
function seen(s: InventoryService): InventoryService {
  if (s.id === SELF && s.active === "activating" && s.lastRun) return { ...s, active: "inactive" };
  return s;
}

// Badge: ok if active or if the last run succeeded, err on failure or
// stopped when it should be running, mute if disabled with its module.
export function tone(s: InventoryService, all: InventoryService[]): Tone {
  s = seen(s);
  if (!s.present) return s.error ? "err" : "mute";
  if (s.note === "nftables" && s.active === "inactive") return "mute";
  if (s.error) return "err";
  if (s.kind === "container") return s.active === "running" ? "ok" : "err";
  if (s.active === "failed") return "err";
  if (s.kind === "timer") return s.active === "active" && !lastFailed(s) ? "ok" : "err";
  if (s.active === "active" || s.active === "activating" || s.active === "reloading") return "ok";
  if (timed(s, all)) return lastFailed(s) ? "err" : "ok";
  return "err";
}

// Label of the badge: the state is not read by color alone.
export function toneLabel(s: InventoryService, all: InventoryService[]): string {
  s = seen(s);
  const t = tone(s, all);
  if (t === "mute") {
    if (s.note === "ufw") return "Not needed";
    if (s.note === "nftables") return "Waiting for nftables";
    return "Disabled";
  }
  if (!s.present) return s.error === "missing" ? "Missing" : "Unknown";
  if (t === "err") {
    if (s.active === "failed" || lastFailed(s)) return "Failed";
    return "Stopped";
  }
  if (s.kind === "timer") return "Scheduled";
  if (s.active === "inactive") return s.lastRun ? "Succeeded" : "Waiting";
  if (s.active === "activating") return "Running";
  return "Active";
}

function nextText(iso: string, now: number): string {
  const d = new Date(iso);
  if ((d.getTime() - now) / 1000 < 86400) return `next at ${formatClock(iso)}`;
  return `next on ${formatDay(iso)} at ${formatClock(iso)}`;
}

function lastText(s: InventoryService, now: number): string {
  if (!s.lastRun) return "";
  const when = `last run ${formatDuration(secondsSince(s.lastRun, now))} ago`;
  if (s.lastResult === "success") return `${when}, succeeded`;
  if (s.lastResult !== "") return `${when}, failed (${s.lastResult})`;
  return when;
}

const unitErrors: Record<string, string> = {
  missing: "missing: run sudo basalith upgrade",
  docker_unreachable: "Docker is not responding; state unknown",
  systemd_unreadable: "systemd is not responding; state unknown",
};

// State in plain words, measured at `now` (ms): "active for 3 d", "last
// run 2 h ago, succeeded · next at 03:00".
export function stateText(s: InventoryService, all: InventoryService[], now: number): string {
  s = seen(s);
  if (!s.present) {
    if (s.error) return unitErrors[s.error] ?? `state unreadable (${s.error})`;
    if (s.note === "ufw") return "not needed: the firewall goes through UFW";
    return `disabled with the ${s.module} module`;
  }
  if (s.note === "nftables" && s.active === "inactive") return "waiting for nftables.service, which is not running";
  const parts: string[] = [];
  const running = s.kind === "container" ? s.active === "running" : s.active === "active";
  if (s.kind === "timer") {
    parts.push(lastText(s, now) || "never run");
    if (s.active !== "active") parts.push("timer stopped");
    else if (s.nextRun) parts.push(nextText(s.nextRun, now));
  } else if (running) {
    parts.push(s.since ? `active for ${formatDuration(secondsSince(s.since, now))}` : "active");
  } else if (s.active === "activating") {
    parts.push("running");
  } else {
    if (s.active === "failed") parts.push("failed");
    else if (s.kind === "container") parts.push(`stopped (${s.active || "unknown state"})`);
    else if (!timed(s, all)) parts.push("stopped");
    const last = lastText(s, now);
    if (last) parts.push(last);
    else if (timed(s, all) && s.active !== "failed") parts.push("not run yet");
  }
  if (s.restarts > 0) parts.push(`restarted ${s.restarts} ${s.restarts === 1 ? "time" : "times"}`);
  return parts.join(" · ");
}

// The core first (in the served order), then the services of each module,
// in module order; a module missing from the list goes last.
export function grouped(services: InventoryService[], mods: InventoryModule[]): { title: string; items: InventoryService[] }[] {
  const out = [{ title: "Core", items: services.filter((s) => s.module === "") }];
  const seen = new Set<string>([""]);
  for (const m of mods) {
    seen.add(m.name);
    const items = services.filter((s) => s.module === m.name);
    if (items.length > 0) out.push({ title: `${m.title} module`, items });
  }
  const rest = services.filter((s) => !seen.has(s.module));
  if (rest.length > 0) out.push({ title: "Other", items: rest });
  return out.filter((g) => g.items.length > 0);
}

// One line for a module card: the timer or the path unit is enough for a
// service it starts ("basalith-backup.timer · next at 03:00").
export function moduleLine(m: InventoryModule, services: InventoryService[], now: number): string {
  const startedBy = (u: string) => [".timer", ".path"].some((ext) => m.units.includes(u.replace(/\.service$/, ext)));
  const units = m.units.filter((u) => !(u.endsWith(".service") && startedBy(u)));
  return units
    .map((u) => {
      const s = services.find((o) => o.id === u);
      if (!s) return `${u} · not in the inventory`;
      const t = tone(s, services);
      let text = stateText(s, services, now);
      if (t === "ok" && s.kind === "timer" && s.nextRun) text = nextText(s.nextRun, now);
      else if (t === "ok" && s.active === "active" && s.kind !== "timer") text = "active";
      return `${u} · ${text}`;
    })
    .join("; ");
}
