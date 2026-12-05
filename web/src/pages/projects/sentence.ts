import type { Project, ServerInfo, StatusBase, StatusLevel, StatusReason } from "../../api-types";
import { formatElapsed, formatMs, formatRatio, formatSize, formatServerClock } from "../../format";
import { causeTarget, watchList } from "./rank";

// What a struggling database is doing, from its cause.
const VERBS: Record<string, string> = {
  slow: "is slow",
  locks: "is waiting on locks",
  connections: "is running out of connections",
  errors: "is returning errors",
  server: "is affected by the server",
  backup: "has no recent backup",
};

// Start of the sentence when a database is at fault, from the server level.
const LEADS: Record<StatusLevel, string> = {
  ok: "The server is holding up, but",
  warning: "The server needs attention, and",
  alert: "The server has an alert, and",
};

// The server alone at fault.
const SERVER: Record<Exclude<StatusLevel, "ok">, string> = {
  warning: "The server needs attention",
  alert: "The server has an alert",
};

const count = (n: number) => `${n} ${n === 1 ? "database" : "databases"}`;

// Names the server writes at the start of a reason ("Postgres is not
// responding."): they keep their capital letter. `tail` also keeps a word
// whose second letter is uppercase (TLS, UFW, CPU).
const PROPER_NOUNS = ["Postgres", "PgBouncer", "TLS", "Docker", "UFW", "Basalith"];

// A reason written as a sentence ("The disk is filling up.") becomes the
// continuation of another: no initial capital, no final period. A leading
// proper noun, or a word whose second letter is uppercase (CPU, TLS), keeps
// its capital.
function tail(text: string): string {
  const t = text.trim().replace(/\.$/, "");
  const first = t.split(/[\s,:;]/, 1)[0];
  if (PROPER_NOUNS.includes(first) || /^.[A-Z]/.test(first)) return t;
  return t.charAt(0).toLowerCase() + t.slice(1);
}

// What we know about a slowdown, written by the console: the share of the
// heaviest query if known, otherwise the two times. No capital, no period.
// The server reason ("Slow for 2 h: …") already carries a duration: it is
// never glued to ours.
export function slowDetail(slow: { meanMs: number; baselineMs: number }, share?: number | null): string {
  return share != null && share > 0
    ? `a query takes ${formatRatio(share)} of the time`
    : `${formatMs(slow.meanMs)} instead of ${formatMs(slow.baselineMs)}`;
}

// Fallback without the database's own measure: the server reason without
// its dated start, cut at the first ": " ("Slow for 2 h: 310 ms instead of
// 4 ms." gives "310 ms instead of 4 ms").
export function slowReasonTail(reason: string): string {
  const i = reason.indexOf(": ");
  return i < 0 ? "" : reason.slice(i + 2).trim().replace(/\.$/, "");
}

export type HomeSentence = {
  // The text before the database name (or the whole sentence, without one).
  lead: string;
  base: Project | null;
  // What the database is doing, after its name ("has been slow for 2 h 19 min").
  rest: string;
  // Its reason, as the end of the sentence ("a query takes 82% of the time."), or empty.
  why: string;
  link: { to: string; label: string } | null;
};

// The status sentence of the home page: the server level and the worst
// database (watchList), which it names. `level` null: unknown state (no
// collector), the sentence only talks about databases.
export function homeSentence({ level, reasons, projects, bases, now }: {
  level: StatusLevel | null;
  reasons: StatusReason[];
  projects: Project[];
  bases: StatusBase[];
  now: Date;
}): HomeSentence {
  const worst = watchList(projects)[0];
  if (worst) {
    const verb = VERBS[worst.statusCause] ?? "needs attention";
    let during = "";
    let why = worst.statusReason.trim() ? `${tail(worst.statusReason)}.` : "";
    // The duration only applies to slowness, and only when it is the cause:
    // a slow database whose cause is something else (errors, backup) keeps
    // the server reason as it is.
    if (worst.statusCause === "slow") {
      const slow = bases.find((b) => b.name === worst.name)?.slow;
      if (slow) {
        during = ` for ${formatElapsed(now.getTime() - new Date(slow.since).getTime())}`;
        why = `${slowDetail(slow)}.`;
      } else {
        const rest = slowReasonTail(worst.statusReason);
        why = rest ? `${rest}.` : "";
      }
    }
    const target = causeTarget(worst.name, worst.statusCause);
    return {
      lead: level ? LEADS[level] : "",
      base: worst,
      rest: during ? `has been slow${during}` : verb,
      why,
      link: { to: target.to, label: `${target.label} for ${worst.name}` },
    };
  }
  const none = { base: null, rest: "", why: "", link: null };
  if (level === "warning" || level === "alert") {
    const why = reasons[0]?.message ? `: ${tail(reasons[0].message)}` : "";
    return { ...none, lead: `${SERVER[level]}${why}.`, link: { to: "/server", label: "See the server" } };
  }
  const n = projects.length;
  const calm = n === 0 ? "no databases yet." : `${count(n)}, none needs attention.`;
  return { ...none, lead: level === "ok" ? `All good: ${calm}` : calm.charAt(0).toUpperCase() + calm.slice(1) };
}

// Line under the home title.
export function headerLine(projects: Project[], server: ServerInfo): string {
  const n = projects.length;
  if (n === 0) return "No databases yet";
  const total = formatSize(projects.reduce((s, p) => s + p.sizeBytes, 0));
  const backups = server.backupsEnabled ? `backed up every night at ${formatServerClock(server.backupTime, server.utcOffsetMinutes)}` : "backups turned off";
  return `${count(n)}, ${total} in total, ${backups}`;
}
