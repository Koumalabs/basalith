// Every number and date shown in the console goes through this module.
export const LOCALE = "en-US";

const UNITS = ["B", "KB", "MB", "GB", "TB"];

// Integer with thousands separators: "1,234".
export function formatInt(n: number): string {
  return n.toLocaleString(LOCALE, { maximumFractionDigits: 0 });
}

// Same rule as formatSize in the CLI (internal/cli/project.go).
export function formatSize(bytes: number): string {
  let v = bytes;
  let k = 0;
  while (k < UNITS.length - 1 && v >= 1023.5) {
    v /= 1024;
    k++;
  }
  if (k === 0) return `${bytes} ${UNITS[0]}`;
  const r = Math.round(v * 10) / 10;
  if (r < 10) return `${r.toFixed(1)} ${UNITS[k]}`;
  return `${Math.round(v)} ${UNITS[k]}`;
}

export function formatPercent(n: number | null | undefined): string {
  if (n === null || n === undefined) return "—";
  return `${Math.round(n)}%`;
}

const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

// Past 36 h without a backup, the console flags it (the backup is daily).
const STALE_BACKUP_MS = 36 * HOUR;

// Time elapsed since iso, relative to now (the same for the whole screen).
export function formatAgo(iso: string, now: Date): string {
  const ms = now.getTime() - new Date(iso).getTime();
  if (ms < MIN) return "just now";
  if (ms < HOUR) return `${Math.floor(ms / MIN)} min ago`;
  if (ms < DAY) return `${Math.floor(ms / HOUR)} h ago`;
  return `${Math.floor(ms / DAY)} d ago`;
}

// True if there is no backup or if the last one is over 36 h old.
export function isBackupStale(iso: string | null | undefined, now: Date): boolean {
  if (!iso) return true;
  return now.getTime() - new Date(iso).getTime() > STALE_BACKUP_MS;
}

// "Nov 11, 03:12", in browser time, 24 h.
export function formatBackupDate(iso: string): string {
  return new Date(iso).toLocaleString(LOCALE, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
}

// "Nov 11".
export function formatDay(iso: string): string {
  return new Date(iso).toLocaleDateString(LOCALE, { month: "short", day: "numeric" });
}

// "Nov 11, 03:12:45", in browser time, 24 h.
export function formatDateTime(at: number): string {
  return new Date(at).toLocaleString(LOCALE, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" });
}

// One decimal at most, decimal point: "1.5".
export function formatNumber(n: number): string {
  return n.toLocaleString(LOCALE, { maximumFractionDigits: 1 });
}

// Ratio (0.05) shown as a percentage: "5%".
export function formatRatio(ratio: number | null | undefined): string {
  if (ratio === null || ratio === undefined) return "—";
  return `${formatNumber(ratio * 100)}%`;
}

// Duration in milliseconds: "0.03 ms", "4 ms", "1.2 s", "1.7 min", "68 min".
// One decimal under 10 of the unit, none beyond. The unit is chosen after
// rounding: 999.6 ms gives "1 s", not "1000 ms".
export function formatMs(ms: number): string {
  // Under 0.1 ms (fast databases): two decimals, so it does not read "0 ms".
  if (ms > 0 && ms < 0.095) {
    const c = Math.round(ms * 100);
    return c === 0 ? "< 0.01 ms" : `0.${String(c).padStart(2, "0")} ms`;
  }
  const round = (v: number) => (v < 10 ? Math.round(v * 10) / 10 : Math.round(v));
  const inMs = round(ms);
  if (inMs < 1000) return `${formatNumber(inMs)} ms`;
  const inS = round(ms / 1000);
  if (inS < 60) return `${formatNumber(inS)} s`;
  return `${formatNumber(round(ms / MIN))} min`;
}

// Moment in browser time: "14:20" the same day, "yesterday 23:10"
// the day before, "Nov 12, 14:20" before that.
export function formatSince(iso: string, now: Date): string {
  const d = new Date(iso);
  const pad = (n: number) => String(n).padStart(2, "0");
  const hour = `${pad(d.getHours())}:${pad(d.getMinutes())}`;
  const day = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
  const days = Math.round((day(now) - day(d)) / DAY);
  if (days === 0) return hour;
  if (days === 1) return `yesterday ${hour}`;
  return `${d.toLocaleDateString(LOCALE, { month: "short", day: "numeric" })}, ${hour}`;
}

// Duration in seconds, in one unit: "40 s", "3 min", "2 h", "3 d".
// Rounded down: "for 3 min" never says more than the truth.
export function formatDuration(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} min`;
  if (s < 86400) return `${Math.floor(s / 3600)} h`;
  return `${Math.floor(s / 86400)} d`;
}

// Time in browser time, two digits: "03:00".
export function formatClock(iso: string): string {
  const d = new Date(iso);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// A schedule the server keeps in its own time (HH:MM, e.g. the nightly backup),
// shown next to dates in browser time: browser time first, server time in
// brackets when the two clocks differ. Offsets in minutes east of UTC;
// serverOffset undefined (older server): the time alone.
export function formatServerClock(hhmm: string, serverOffset: number | undefined,
  browserOffset: number = -new Date().getTimezoneOffset()): string {
  const m = /^(\d{2}):(\d{2})$/.exec(hhmm);
  if (!m || serverOffset === undefined || serverOffset === browserOffset) return hhmm;
  const day = 24 * 60;
  const t = (((Number(m[1]) * 60 + Number(m[2]) - serverOffset + browserOffset) % day) + day) % day;
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(Math.floor(t / 60))}:${pad(t % 60)} your time (${hhmm} server time)`;
}

// Elapsed time, for "for …": "18 min", "2 h 19 min", "2 h", "3 d".
// Rounded down.
export function formatElapsed(ms: number): string {
  const min = Math.floor(Math.max(0, ms) / MIN);
  if (min < 1) return "less than a minute";
  if (min < 60) return `${min} min`;
  if (ms < DAY) {
    const h = Math.floor(min / 60);
    const m = min % 60;
    return m === 0 ? `${h} h` : `${h} h ${m} min`;
  }
  return `${Math.floor(ms / DAY)} d`;
}

// A calendar date given as year, month (1-12) and day, with the year:
// "Feb 12, 2099". No time zone shift (the date is not an instant).
export function formatCalendarDate(year: number, month: number, day: number): string {
  return new Date(Date.UTC(year, month - 1, day)).toLocaleDateString(LOCALE, { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" });
}
