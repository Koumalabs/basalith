import { expect, test } from "vitest";
import { PRODUCTS, CRITERIA } from "../src/compare/data";
import { rank, formatScore } from "../src/compare/rank";

test("default criteria put Basalith first, alone", () => {
  const r = rank(["price", "data", "oss"]);
  expect(r.map(x => x.id)).toEqual(["basalith", "supabase", "neon"]);
  expect(r[0]).toMatchObject({ score: 3, best: true });
});
test("branching and scale to zero put Neon first", () => {
  expect(rank(["branch", "zero"])[0]).toMatchObject({ id: "neon", best: true });
});
test("auth, storage and realtime put Supabase first", () => {
  expect(rank(["baas"])[0].id).toBe("supabase");
});
test("a shared first place gets no badge, ties keep Basalith, Neon, Supabase order", () => {
  const r = rank(["noops"]); // neon 1, supabase 1, basalith 0.5
  expect(r.map(x => x.id)).toEqual(["neon", "supabase", "basalith"]);
  expect(r.every(x => !x.best)).toBe(true);
});
test("nothing ticked: all zero, no badge, original order", () => {
  const r = rank([]);
  expect(r.map(x => [x.id, x.score, x.best])).toEqual([["basalith", 0, false], ["neon", 0, false], ["supabase", 0, false]]);
});
test("scores show a decimal only for half points", () => {
  expect(formatScore(3, 3)).toBe("3 of 3");
  expect(formatScore(1.5, 3)).toBe("1.5 of 3");
  expect(formatScore(0, 2)).toBe("0 of 2");
});
test("every product has a verdict for every criterion", () => {
  for (const p of PRODUCTS) for (const c of CRITERIA) expect(p.verdicts[c.id]).toBeDefined();
});

test("every Neon and Supabase verdict has a source and a date", () => {
  for (const p of PRODUCTS.filter((x) => x.id !== "basalith")) {
    for (const c of CRITERIA) {
      const cell = p.verdicts[c.id];
      const host = p.id === "neon" ? "neon\\.com|github\\.com\\/neondatabase" : "supabase\\.com|github\\.com\\/supabase";
      expect(cell.source, `${p.id} ${c.id} source`).toMatch(new RegExp(`^https://(${host})/`));
      expect(cell.checked, `${p.id} ${c.id} date`).toMatch(/^2026-12-\d{2}$/);
    }
  }
});
