import type { UpdatesResponse } from "../api-types";
import { bannerInfo, bannerWarnings, UPDATES_DETAILS } from "../updates";

// The bell notices: what used to be banners at the top of the page. The update
// rules stay those of updates.ts; this module only sorts them.
// Notices to act on come first and are counted; the installed update
// comes last, is not counted and can be hidden.

export type NoticeKind = "disk" | "security" | "restart" | "ubuntu" | "backups" | "installed";
export type Notice = {
  key: string;
  kind: NoticeKind;
  title: string;
  text: string;
  cmd?: string;
  to: string;
  actionable: boolean;
  version?: string;
};

export const BACKUPS_CMD = "sudo basalith module enable backups";
// Same thresholds as the Status page (internal/status/verdict.go).
const DISK_WARN = 80;
const DISK_FULL = 90;
const MODULES = "/server/modules";
const ORDER: NoticeKind[] = ["security", "restart", "ubuntu"];

// Storage can be missing (private browsing, blocked): nothing throws, and a
// dismissal then holds for the open page only (component state).
function read(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}
function write(key: string, value: string) {
  try {
    localStorage.setItem(key, value);
  } catch {
    /* hidden for the open page only */
  }
}

const INFO_KEY = "basalith.updates.info.";
export const infoDismissed = (version: string) => read(INFO_KEY + version) === "1";
export const dismissInfo = (version: string) => write(INFO_KEY + version, "1");

// Local day of the browser, "YYYY-MM-DD".
const pad = (n: number) => String(n).padStart(2, "0");
export const day = (d: Date) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
const SECURITY_KEY = "basalith.updates.security.hidden";
export const securityHiddenToday = (now: Date) => read(SECURITY_KEY) === day(now);
export const hideSecurityToday = (now: Date) => write(SECURITY_KEY, day(now));

export function buildNotices(r: UpdatesResponse | null, backupsOff: boolean, now: Date, diskPercent: number | null): Notice[] {
  const out: Notice[] = [];
  // The disk first: at 90% the backups stop, which is more serious than a pending update.
  const used = diskPercent === null ? null : Math.round(diskPercent);
  if (used !== null && used >= DISK_WARN) {
    const full = used >= DISK_FULL;
    out.push({
      key: "disk", kind: "disk", to: "/server", actionable: true,
      title: full ? "Disk almost full" : "Disk filling up",
      text: full
        ? `${used}% of the disk is used. Backups stop when less than 10% is free. Free up space or grow the disk.`
        : `${used}% of the disk is used. Free up space or grow the disk before it fills up.`,
    });
  }
  if (r) {
    for (const w of bannerWarnings(r, now)) {
      const kind = w.key as NoticeKind;
      if (!ORDER.includes(kind)) continue;
      out.push({ key: w.key, kind, title: w.title, text: w.text, cmd: w.cmd, to: UPDATES_DETAILS, actionable: true });
    }
    out.sort((a, b) => ORDER.indexOf(a.kind) - ORDER.indexOf(b.kind));
  }
  if (backupsOff) {
    out.push({
      key: "backups", kind: "backups", title: "Backups are off",
      text: "Basalith is not backing up your databases. Turn backups back on:", cmd: BACKUPS_CMD, to: MODULES, actionable: true,
    });
  }
  const info = r ? bannerInfo(r, now) : null;
  if (info && !infoDismissed(info.version)) {
    out.push({
      key: `installed-${info.version}`, kind: "installed", title: info.text, text: "",
      to: UPDATES_DETAILS, actionable: false, version: info.version,
    });
  }
  return out;
}
