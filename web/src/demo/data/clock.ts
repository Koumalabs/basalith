// Deterministic time series of the demo server. A value depends only on its
// key and on the start of its slice, never on when it is read: two reads of
// the same slice give the same number, and a poll a minute later adds one
// slice at the end. Daily cycle in the visitor's local time (quiet at night,
// busy in the afternoon), plus a light noise.

export const MINUTE = 60_000;
export const HOUR = 60 * MINUTE;
export const DAY = 24 * HOUR;

// 32-bit FNV-1a of a string.
function fnv(s: string): number {
  let h = 0x811c9dc5;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 0x01000193);
  }
  return h >>> 0;
}

// Uniform number in [0, 1) for (key, n): the same inputs always give the
// same output (mulberry32 step on the mixed seed).
export function noise(key: string, n: number): number {
  let t = (fnv(key) ^ Math.imul(Math.floor(n) | 0, 0x9e3779b1)) >>> 0;
  t = (t + 0x6d2b79f5) >>> 0;
  let r = Math.imul(t ^ (t >>> 15), 1 | t);
  r = (r + Math.imul(r ^ (r >>> 7), 61 | r)) ^ r;
  return ((r ^ (r >>> 14)) >>> 0) / 4294967296;
}

// A seeded generator for one-off lists (ids, sizes).
export function seeded(seed: string): () => number {
  let i = 0;
  return () => noise(seed, i++);
}

// 64 hexadecimal characters derived from a string (stand-in for a SHA-256
// digest: same input, same digest).
export function hex64(s: string): string {
  let out = "";
  for (let i = 0; out.length < 64; i++) out += fnv(`${i}:${s}`).toString(16).padStart(8, "0");
  return out.slice(0, 64);
}

// Activity of the hour of t in the visitor's time zone, from 0 (around
// 04:00) to 1 (around 16:00), smooth.
export function daily(t: number): number {
  const d = new Date(t);
  const h = d.getHours() + d.getMinutes() / 60;
  return 0.5 - 0.5 * Math.cos((2 * Math.PI * (h - 4)) / 24);
}

// Slice starts as date_bin(bucket, at, epoch) over [now - span, now]: the
// first slice holds now - span, the last one holds now (partial).
export function bucketStarts(now: number, span: number, bucket: number): number[] {
  const first = Math.floor((now - span) / bucket) * bucket;
  const last = Math.floor(now / bucket) * bucket;
  const out: number[] = [];
  for (let t = first; t <= last; t += bucket) out.push(t);
  return out;
}

// Average of f over the minutes of a slice (at most 60 samples, so that an
// hour slice is the mean of its minutes rather than its first minute).
export function sliceMean(start: number, bucket: number, f: (minute: number) => number): number {
  const steps = Math.max(1, Math.min(60, Math.round(bucket / MINUTE)));
  const step = bucket / steps;
  let sum = 0;
  for (let i = 0; i < steps; i++) sum += f(start + i * step);
  return sum / steps;
}

export const round1 = (x: number) => Math.round(x * 10) / 10;
export const round2 = (x: number) => Math.round(x * 100) / 100;
