import { describe, expect, it } from "vitest";
import { formatAgo, formatBackupDate, formatCalendarDate, formatDateTime, formatDay, formatInt, formatNumber, LOCALE, formatClock, formatDuration, formatElapsed, formatMs, formatPercent, formatRatio, formatServerClock, formatSince, formatSize, isBackupStale } from "./format";

describe("formatSize", () => {
  const table: [number, string][] = [
    [0, "0 B"], [512, "512 B"], [1023, "1023 B"], [1024, "1.0 KB"], [1536, "1.5 KB"],
    [10 * 1024, "10 KB"], [8600000, "8.2 MB"], [128 * 2 ** 20, "128 MB"],
    [1023 * 1024 + 900, "1.0 MB"], [5 * 2 ** 30, "5.0 GB"], [3 * 2 ** 40, "3.0 TB"],
    [2048 * 2 ** 40, "2048 TB"], [1048525, "1.0 MB"], [10444000, "10 MB"],
  ];
  it.each(table)("%d -> %s", (n, want) => {
    expect(formatSize(n)).toBe(want);
  });
});

describe("formatPercent", () => {
  it("rounds and handles null", () => {
    expect(formatPercent(3.2)).toBe("3%");
    expect(formatPercent(null)).toBe("—");
  });
});

describe("formatAgo", () => {
  const now = new Date("2026-11-11T12:00:00Z");
  const ago = (ms: number) => new Date(now.getTime() - ms).toISOString();
  const MIN = 60_000;
  const H = 60 * MIN;
  it.each([
    [0, "just now"], [59_000, "just now"], [-5000, "just now"],
    [MIN, "1 min ago"], [5 * MIN, "5 min ago"], [59 * MIN, "59 min ago"],
    [H, "1 h ago"], [3 * H, "3 h ago"], [23 * H + 59 * MIN, "23 h ago"],
    [24 * H, "1 d ago"], [48 * H, "2 d ago"],
  ])("%d ms -> %s", (ms, want) => {
    expect(formatAgo(ago(ms), now)).toBe(want);
  });
});

describe("isBackupStale", () => {
  const now = new Date("2026-11-11T12:00:00Z");
  const ago = (h: number) => new Date(now.getTime() - h * 3_600_000).toISOString();
  it("none, or over 36 h: stale", () => {
    expect(isBackupStale(null, now)).toBe(true);
    expect(isBackupStale(ago(36), now)).toBe(false);
    expect(isBackupStale(ago(36.01), now)).toBe(true);
    expect(isBackupStale(ago(9), now)).toBe(false);
  });
});

describe("formatBackupDate", () => {
  it("day, short month and time", () => {
    expect(formatBackupDate("2026-11-11T03:12:00Z")).toMatch(/^Nov 11, \d{2}:\d{2}$/);
  });
});

describe("en-US helpers", () => {
  it("LOCALE", () => expect(LOCALE).toBe("en-US"));
  it("formatInt", () => {
    expect(formatInt(1234567)).toBe("1,234,567");
    expect(formatInt(0)).toBe("0");
  });
  it("formatNumber", () => {
    expect(formatNumber(1.54)).toBe("1.5");
    expect(formatNumber(5)).toBe("5");
    expect(formatNumber(1234.5)).toBe("1,234.5");
  });
  it("formatPercent keeps no space", () => expect(formatPercent(5)).toBe("5%"));
  it("formatRatio", () => expect(formatRatio(0.05)).toBe("5%"));
  it("formatBackupDate at 00:30 is 24 h", () => {
    expect(formatBackupDate(new Date(2026, 10, 11, 0, 30).toISOString())).toBe("Nov 11, 00:30");
    expect(formatBackupDate(new Date(2026, 10, 11, 15, 5).toISOString())).toBe("Nov 11, 15:05");
  });
  it("formatDay", () => expect(formatDay(new Date(2026, 10, 11, 12).toISOString())).toBe("Nov 11"));
  it("formatDateTime has seconds, 24 h", () => {
    expect(formatDateTime(new Date(2026, 10, 11, 0, 30, 7).getTime())).toBe("Nov 11, 00:30:07");
  });
});

describe("formatRatio", () => {
  // Reading from the VM: 20 errors for 11 successful calls, rate = 20 / 31.
  it("20 errors for 11 calls: 64.5%", () => {
    expect(formatRatio(20 / 31)).toBe("64.5%");
  });
  it("no rate: dash", () => {
    expect(formatRatio(null)).toBe("—");
  });
});

describe("formatMs", () => {
  it.each([[4, "4 ms"], [310, "310 ms"], [1200, "1.2 s"], [102000, "1.7 min"], [4080000, "68 min"], [0.42, "0.4 ms"], [15000, "15 s"], [999.6, "1 s"], [59990, "1 min"], [9.96, "10 ms"], [0.03, "0.03 ms"], [0.08, "0.08 ms"], [0.004, "< 0.01 ms"], [0, "0 ms"]] as const)(
    "%d -> %s", (ms, want) => expect(formatMs(ms)).toBe(want),
  );
});

describe("formatSince", () => {
  const now = new Date(2026, 10, 14, 15, 0);
  it("same day: the time only", () => {
    expect(formatSince(new Date(2026, 10, 14, 14, 20).toISOString(), now)).toBe("14:20");
    expect(formatSince(new Date(2026, 10, 14, 9, 5).toISOString(), now)).toBe("09:05");
  });
  it("day before: 'yesterday'", () => {
    expect(formatSince(new Date(2026, 10, 13, 23, 10).toISOString(), now)).toBe("yesterday 23:10");
  });
  it("before that: the month and day", () => {
    expect(formatSince(new Date(2026, 10, 12, 14, 20).toISOString(), now)).toBe("Nov 12, 14:20");
  });
});

describe("formatDuration", () => {
  const table: [number, string][] = [
    [0, "0 s"], [40, "40 s"], [59.9, "59 s"], [60, "1 min"], [200, "3 min"], [3599, "59 min"],
    [3600, "1 h"], [7200, "2 h"], [86399, "23 h"], [86400, "1 d"], [3 * 86400 + 5, "3 d"], [-5, "0 s"],
  ];
  it.each(table)("%d -> %s", (n, want) => {
    expect(formatDuration(n)).toBe(want);
  });
});

describe("formatClock", () => {
  it("hours and minutes on two digits", () => {
    expect(formatClock(new Date(2026, 10, 14, 3, 0).toISOString())).toBe("03:00");
    expect(formatClock(new Date(2026, 10, 14, 14, 5).toISOString())).toBe("14:05");
  });
});

describe("formatElapsed", () => {
  it.each([[40e3, "less than a minute"], [18 * 60e3, "18 min"], [(2 * 60 + 19) * 60e3, "2 h 19 min"], [(3 * 60 + 5) * 60e3, "3 h 5 min"], [2 * 3600e3, "2 h"], [3 * 86400e3 + 5e6, "3 d"]])(
    "%d ms: %s", (ms, text) => expect(formatElapsed(ms)).toBe(text),
  );
});

describe("formatCalendarDate", () => {
  it("month, day and year, no time zone shift", () => {
    expect(formatCalendarDate(2099, 2, 12)).toBe("Feb 12, 2099");
    expect(formatCalendarDate(2026, 12, 31)).toBe("Dec 31, 2026");
    expect(formatCalendarDate(2027, 1, 1)).toBe("Jan 1, 2027");
  });
});

describe("formatServerClock", () => {
  it("same clock as the browser, or offset unknown: the time alone", () => {
    expect(formatServerClock("03:00", 60, 60)).toBe("03:00");
    expect(formatServerClock("03:00", undefined, 60)).toBe("03:00");
  });
  it("another clock: browser time first, server time in brackets", () => {
    expect(formatServerClock("03:00", 0, 60)).toBe("04:00 your time (03:00 server time)");
    expect(formatServerClock("03:00", 0, -300)).toBe("22:00 your time (03:00 server time)");
    expect(formatServerClock("23:30", -240, 330)).toBe("09:00 your time (23:30 server time)");
  });
  it("a value that is not HH:MM is shown as it is", () => {
    expect(formatServerClock("", 0, 60)).toBe("");
    expect(formatServerClock("3h", 0, 60)).toBe("3h");
  });
});
