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
  expect(html.match(/<code[^>]*>curl -fsSL https:\/\/basalith\.dev\/install\.sh \| sh<\/code>/g)?.length).toBe(2);
  expect(html).toContain("Postgres for your serverless apps, on a server you own.");
});
test("the nav and the hero link to the demo", () => {
  const html = builtHtml();
  const nav = html.slice(html.indexOf('aria-label="Main"'), html.indexOf("</nav>"));
  expect(nav).toMatch(/<a[^>]*href="\/demo\/"[^>]*>Demo<\/a>/);
  expect(nav.indexOf(">Demo<")).toBeLessThan(nav.indexOf(">Docs<"));
  expect(html).toMatch(/<a[^>]*href="\/demo\/"[^>]*>\s*Try the demo/);
});
test("the hero offers the command for you and the one for your agent", () => {
  const html = builtHtml();
  const hero = html.slice(0, html.indexOf("</h1>") + 2000);
  expect(hero).toMatch(/role="tablist"/);
  expect(hero).toMatch(/role="tab"[^>]*aria-selected="true"[^>]*>For you</);
  expect(hero).toMatch(/role="tab"[^>]*aria-selected="false"[^>]*>For your agent</);
  expect(html).toMatch(/<code[^>]*class="off[^"]*"[^>]*>npx skills add Koumalabs\/basalith<\/code>/);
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

// Agent skills (../skills) and llms.txt.
const skillsDir = join(import.meta.dirname, "..", "..", "skills");
const skills = readdirSync(skillsDir).filter(d => !d.startsWith(".")).sort();
const docsDir = join(import.meta.dirname, "..", "src", "content", "docs", "docs");
function docPages(dir = docsDir, base = "/docs/"): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap(e => {
    if (e.isDirectory()) return docPages(join(dir, e.name), `${base}${e.name}/`);
    if (!e.name.endsWith(".md")) return [];
    return [e.name === "index.md" ? base : `${base}${e.name.slice(0, -3)}/`];
  });
}

test("the repository has the four skills", () => {
  expect(skills).toEqual(["basalith-connect", "basalith-install", "basalith-migrate", "basalith-operate"]);
});
test("each skill's frontmatter names its folder and says when to use it", () => {
  for (const s of skills) {
    const md = readFileSync(join(skillsDir, s, "SKILL.md"), "utf8");
    expect(md.startsWith(`---\nname: ${s}\ndescription: Use when `), s).toBe(true);
    const desc = md.split("\n")[2];
    expect(desc.length, s).toBeLessThan(1024);
  }
});
test("every basalith.dev link in the skills exists on the site", () => {
  for (const s of skills) {
    const md = readFileSync(join(skillsDir, s, "SKILL.md"), "utf8");
    for (const [, path] of md.matchAll(/https:\/\/basalith\.dev(\/[^\s)`"]*)/g)) {
      if (path === "/install.sh") continue; // a redirect of vercel.json, see deploy.test.ts
      const file = path.endsWith("/") ? `${path}index.html` : path;
      expect(() => readFileSync(join(dist, file)), `${s}: ${path}`).not.toThrow();
    }
  }
});
test("the AI agents page gives the npx skills commands and lists every skill", () => {
  const html = builtHtml("docs/guides/ai-agents/index.html");
  expect(html).toContain("npx skills add Koumalabs/basalith");
  expect(html).toContain("npx skills add Koumalabs/basalith --skill basalith-migrate");
  for (const s of skills) expect(html, s).toContain(s);
  expect(html).toContain('href="/llms.txt"');
  expect(html).toContain('href="/llms-full.txt"');
});
test("llms.txt follows the format and links every docs page", () => {
  const txt = builtHtml("llms.txt");
  expect(txt.startsWith("# Basalith\n\n> ")).toBe(true);
  for (const p of docPages()) expect(txt, p).toContain(`(https://basalith.dev${p})`);
  expect(txt).toContain("(https://basalith.dev/llms-full.txt)");
  expect(txt).toContain("npx skills add Koumalabs/basalith");
  for (const s of skills) expect(txt, s).toContain(s);
});
test("llms-full.txt holds the text of every docs page, without frontmatter", () => {
  const txt = builtHtml("llms-full.txt");
  expect(txt.startsWith("# Basalith\n")).toBe(true);
  expect(txt).not.toMatch(/^title: /m);
  expect(txt).toContain("## What transaction mode does not keep");
  expect(txt).toContain("Source: https://basalith.dev/docs/guides/connect-an-app/");
  expect(txt.match(/^Source: /gm)?.length).toBe(docPages().length);
  expect(txt).not.toContain("](/");
  expect(txt).toContain("[Connect an app](https://basalith.dev/docs/guides/connect-an-app/)");
});
test("the footer links to llms.txt", () => {
  expect(builtHtml()).toMatch(/<footer[\s\S]*href="\/llms\.txt"[\s\S]*<\/footer>/);
});
