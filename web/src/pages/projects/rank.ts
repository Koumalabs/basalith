import type { Project } from "../../api-types";

const byName = (a: Project, b: Project) => a.name.localeCompare(b.name);

// Databases to watch: alerts first, then warnings, each by name.
export function watchList(projects: Project[]): Project[] {
  const of = (status: Project["status"]) => projects.filter((p) => p.status === status).sort(byName);
  return [...of("alert"), ...of("warning")];
}

const total = (v: (number | null)[] | undefined) => (v ?? []).reduce<number>((s, x) => s + (x ?? 0), 0);

// 24 h activity descending, then name.
export function sortByActivity(projects: Project[], series: Record<string, (number | null)[]>): Project[] {
  return [...projects].sort((a, b) => total(series[b.name]) - total(series[a.name]) || byName(a, b));
}

export function filterByName(projects: Project[], query: string): Project[] {
  const q = query.trim().toLowerCase();
  return q === "" ? projects : projects.filter((p) => p.name.toLowerCase().includes(q));
}

const CAUSES: Record<string, string> = {
  slow: "Slowness", locks: "Locks", connections: "Connections", errors: "Errors", server: "Server", backup: "Backup",
  "backup-unreadable": "Backup",
};

export function causeLabel(code: string): string {
  return Object.hasOwn(CAUSES, code) ? CAUSES[code] : "Warning";
}

export function causeTarget(name: string, code: string): { to: string; label: string } {
  const base = `/projects/${encodeURIComponent(name)}`;
  return code === "backup" || code === "backup-unreadable"
    ? { to: `${base}/backups`, label: "See backups" }
    : { to: `${base}/health`, label: "See health" };
}

// Short word for a database's state, from its cause: in the bar, next to Health.
const WORDS: Record<string, string> = {
  slow: "slow", locks: "blocked", connections: "full", errors: "errors", server: "server", backup: "backup",
  "backup-unreadable": "backup",
};

export function causeWord(code: string): string {
  return Object.hasOwn(WORDS, code) ? WORDS[code] : "to check";
}

const CONCERN: Record<Project["status"], number> = { alert: 0, warning: 1, healthy: 2 };

// Worst first (alert, warning, healthy), then 24 h activity, then name.
export function sortByConcern(projects: Project[], series: Record<string, (number | null)[]>): Project[] {
  return sortByActivity(projects, series).sort((a, b) => (CONCERN[a.status] ?? 3) - (CONCERN[b.status] ?? 3));
}
