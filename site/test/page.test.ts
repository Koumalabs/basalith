import { execSync } from "node:child_process";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { beforeAll, expect, test } from "vitest";
import { CHECKED_ON } from "../src/compare/data";
import { LAUNCHED } from "../src/config";

const dist = join(import.meta.dirname, "..", "dist");

export function builtHtml(path = "index.html"): string {
  return readFileSync(join(dist, path), "utf8");
}
export function builtCss(): string {
  const dir = join(dist, "_astro");
  return readdirSync(dir)
    .filter(f => f.endsWith(".css"))
    .map(f => readFileSync(join(dir, f), "utf8"))
    .join("\n");
}

beforeAll(() => {
  execSync("npx astro build", { cwd: join(import.meta.dirname, ".."), stdio: "pipe" });
}, 120_000);

test("the page shows the install command twice and the hero title", () => {
  const html = builtHtml();
  expect(html.match(/curl -fsSL https:\/\/basalith\.dev\/install\.sh \| sh/g)?.length).toBe(2);
  expect(html).toContain("Postgres for your serverless apps, on a server you own.");
});
test("the nav and the hero link to the demo", () => {
  const html = builtHtml();
  const nav = html.slice(html.indexOf('aria-label="Main"'), html.indexOf("</nav>"));
  expect(nav).toMatch(/<a[^>]*href="\/demo\/"[^>]*>Demo<\/a>/);
  expect(nav.indexOf(">Demo<")).toBeLessThan(nav.indexOf(">Docs<"));
  expect(html).toMatch(/<a[^>]*href="\/demo\/"[^>]*>\s*Try the demo/);
});
test("terminal lines are visible without animation", () => {
  const css = builtCss();
  expect(css).toMatch(/prefers-reduced-motion:\s*reduce\)[^}]*\.term-line[^}]*opacity:\s*1/);
});
test("long lines scroll inside their box", () => {
  expect(builtCss()).toMatch(/\.cmd[^}]*overflow-x:\s*auto/);
});
test("on narrow screens the install command wraps and Copy is not sticky", () => {
  const css = builtCss();
  expect(css).toMatch(/@media\s*\((?:max-width:\s*640px|width<=640px)\)\{[^@]*\.line[^}]*white-space:\s*pre-wrap[^}]*overflow-wrap:\s*anywhere/);
  expect(css).toMatch(/@media\s*\((?:max-width:\s*640px|width<=640px)\)\{[^@]*button[^}]*position:\s*static/);
});
test("no Unicode pictograms in the page", () => {
  expect(builtHtml()).not.toMatch(/[✓✗○●→✕]/u);
});
test("without JavaScript, the comparison shows the default state", () => {
  const html = builtHtml();
  const order = ["Basalith", "Supabase", "Neon"].map(n => html.indexOf(`data-product-name="${n}"`));
  expect(order).toEqual([...order].sort((a, b) => a - b));
  expect(html).toContain("3 of 3");
  expect(html.match(/Best match/g)?.length).toBe(1);
  expect(html).toContain('aria-live="polite"');
  expect(html).toContain(`Based on the public pages of Neon and Supabase in ${CHECKED_ON}.`);
});
test("the three defaults are ticked, the five others are not", () => {
  const html = builtHtml();
  expect(html.match(/type="checkbox"[^>]*checked/g)?.length).toBe(3);
  expect(html.match(/type="checkbox"/g)?.length).toBe(8);
});
test("sections are in the order of the design", () => {
  const html = builtHtml();
  const heads = ["Why not Neon or Supabase?", "Open source, all of it.",
    "Everything a serverless app needs from Postgres", "From a blank VPS to a DATABASE_URL", "Questions"];
  const at = heads.map(h => html.indexOf(h));
  expect(at.every(i => i > 0)).toBe(true);
  expect(at).toEqual([...at].sort((a, b) => a - b));
});
test("the FAQ has its six questions, as details", () => {
  expect(builtHtml().match(/<details/g)?.length).toBe(6);
});
test("the legal notice page lists the host and uses example values locally", () => {
  const html = builtHtml("legal/index.html");
  expect(html).toContain("Legal notice");
  expect(html).toContain("Vercel Inc.");
  expect(html).toContain("Example");
});

test("the canonical link is rendered only once the site has launched", () => {
  const html = builtHtml();
  if (LAUNCHED) expect(html).toContain('<link rel="canonical" href="https://basalith.dev/"');
  else expect(html).not.toContain('rel="canonical"');
});
