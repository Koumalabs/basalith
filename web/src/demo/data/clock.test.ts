import { expect, test } from "vitest";
import { DAY, HOUR, MINUTE, bucketStarts, daily, hex64, noise, seeded } from "./clock";

test("noise is deterministic, in [0, 1), and depends on key and step", () => {
  expect(noise("cpu", 42)).toBe(noise("cpu", 42));
  expect(noise("cpu", 42)).not.toBe(noise("cpu", 43));
  expect(noise("cpu", 42)).not.toBe(noise("mem", 42));
  for (let i = 0; i < 1000; i++) {
    const x = noise("k", i);
    expect(x).toBeGreaterThanOrEqual(0);
    expect(x).toBeLessThan(1);
  }
  const a = seeded("s");
  const b = seeded("s");
  expect([a(), a(), a()]).toEqual([b(), b(), b()]);
});

test("hex64: 64 hexadecimal characters, stable", () => {
  expect(hex64("x")).toMatch(/^[0-9a-f]{64}$/);
  expect(hex64("x")).toBe(hex64("x"));
  expect(hex64("x")).not.toBe(hex64("y"));
});

test("daily: quiet at night, busy in the afternoon", () => {
  const at = (h: number) => new Date(2026, 11, 5, h, 0).getTime();
  expect(daily(at(4))).toBeLessThan(0.01);
  expect(daily(at(16))).toBeGreaterThan(0.99);
});

test("bucketStarts: date_bin slices from now - span to now", () => {
  const now = Date.UTC(2026, 11, 5, 14, 37, 12);
  const h = bucketStarts(now, HOUR, MINUTE);
  expect(h).toHaveLength(61);
  expect(h[0]).toBe(Date.UTC(2026, 11, 5, 13, 37));
  expect(h[60]).toBe(Date.UTC(2026, 11, 5, 14, 37));
  expect(bucketStarts(now, DAY, 10 * MINUTE)).toHaveLength(145);
  expect(bucketStarts(now, 7 * DAY, HOUR)).toHaveLength(169);
  // On a boundary, the first slice starts exactly at now - span.
  expect(bucketStarts(Date.UTC(2026, 11, 5, 14), HOUR, MINUTE)).toHaveLength(61);
});
