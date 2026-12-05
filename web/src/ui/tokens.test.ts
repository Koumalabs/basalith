import { cn } from "./cn";

// Under vitest, a CSS import gives an empty string: the files are read
// from disk. No @types/node: hand-typed import.
type FS = { readFileSync(path: string, enc: "utf8"): string };
async function readFile(file: string): Promise<string> {
  const fs = (await import(/* @vite-ignore */ "node:" + "fs")) as FS;
  const cwd = (globalThis as unknown as { process: { cwd(): string } }).process.cwd();
  return fs.readFileSync(`${cwd}/src/${file}`, "utf8");
}

function hex(css: string, nameOf: string): [number, number, number] {
  const m = css.match(new RegExp(`${nameOf}:\\s*#([0-9a-f]{6})\\b`, "i"));
  if (!m) throw new Error(`token ${nameOf} missing`);
  const v = m[1];
  return [parseInt(v.slice(0, 2), 16), parseInt(v.slice(2, 4), 16), parseInt(v.slice(4, 6), 16)];
}

// WCAG relative luminance.
function luminance([r, g, b]: [number, number, number]): number {
  const c = [r, g, b].map((x) => {
    const s = x / 255;
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2];
}

describe("design system tokens", () => {
  it("ordered surfaces", async () => {
    const css = await readFile("index.css");
    const lum = (n: string) => luminance(hex(css, n));
    const surfaces = ["--color-bg-alt", "--color-bg", "--color-surface", "--color-surface-2", "--color-surface-3"].map(lum);
    for (let i = 1; i < surfaces.length; i++) expect(surfaces[i - 1]).toBeLessThan(surfaces[i]);
    const bords = ["--color-line", "--color-line-2", "--color-line-3"].map(lum);
    for (let i = 1; i < bords.length; i++) expect(bords[i - 1]).toBeLessThan(bords[i]);
  });

  it("t3 readable", async () => {
    const css = await readFile("index.css");
    const a = luminance(hex(css, "--color-t3"));
    const b = luminance(hex(css, "--color-bg-alt"));
    expect((a + 0.05) / (b + 0.05)).toBeGreaterThanOrEqual(4.5);
  });

  it("basalt and olivine identity", async () => {
    const css = await readFile("index.css");
    expect(hex(css, "--color-bg")).toEqual([0x15, 0x17, 0x1a]);
    expect(hex(css, "--color-bg-alt")).toEqual([0x11, 0x13, 0x16]);
    expect(hex(css, "--color-surface")).toEqual([0x1b, 0x1e, 0x22]);
    expect(hex(css, "--color-brand")).toEqual([0xa3, 0xc2, 0x7a]);
    expect(hex(css, "--color-brand-solid")).toEqual([0x3a, 0x54, 0x24]);
    expect(hex(css, "--color-warn")).toEqual([0xe0, 0xb6, 0x4a]);
    expect(hex(css, "--color-err")).toEqual([0xe5, 0x60, 0x4f]);
  });

  // t3 also sits on the gray pills (surface-2) and in the
  // dialogs, the palette and the toasts (overlay): readable there too.
  it("t3 readable on surface-2 and overlay", async () => {
    const css = await readFile("index.css");
    const t3 = luminance(hex(css, "--color-t3"));
    for (const n of ["--color-surface-2", "--color-overlay"]) {
      expect((t3 + 0.05) / (luminance(hex(css, n)) + 0.05), n).toBeGreaterThanOrEqual(4.5);
    }
  });

  it("white text readable on solid buttons", async () => {
    const css = await readFile("index.css");
    const blanc = luminance([255, 255, 255]);
    for (const n of ["--color-brand-solid", "--color-brand-solid-h", "--color-err-solid", "--color-err-solid-h"]) {
      expect((blanc + 0.05) / (luminance(hex(css, n)) + 0.05), n).toBeGreaterThanOrEqual(4.5);
    }
  });

  it("fonts served by the console", async () => {
    const css = await readFile("index.css");
    expect(css).toMatch(/--font-sans:\s*"Instrument Sans Variable",/);
    expect(css).toMatch(/--font-mono:\s*"JetBrains Mono Variable",/);
    const main = await readFile("main.tsx");
    expect(main).toContain('import "@fontsource-variable/instrument-sans"');
    expect(main).toContain('import "@fontsource-variable/jetbrains-mono"');
  });

  it("reduced motion", async () => {
    const css = await readFile("index.css");
    const bloc = css.match(/prefers-reduced-motion:\s*reduce\)\s*\{[\s\S]*$/)?.[0] ?? "";
    expect(bloc).toMatch(/transition:\s*none/);
    expect(bloc).toMatch(/animation:\s*none/);
  });

  // styles.css is deleted (task 13): index.css is the only sheet,
  // imported by main.tsx, with the Tailwind layer order.
  it("a single sheet", async () => {
    const css = await readFile("index.css");
    const order = css.match(/^@layer\s+([^;{]+);/m)?.[1].split(",").map((x) => x.trim());
    expect(order).toEqual(["theme", "base", "components", "utilities"]);
    expect(css.indexOf("@layer theme")).toBeLessThan(css.indexOf('@import "tailwindcss"'));
    expect(css).not.toMatch(/@import[^;]*styles\.css|layer\(legacy\)/);
    const main = await readFile("main.tsx");
    expect(main).toContain('import "./index.css"');
    expect(main).not.toMatch(/styles\.css/);
    const fs = (await import(/* @vite-ignore */ "node:" + "fs")) as { existsSync(p: string): boolean };
    const cwd = (globalThis as unknown as { process: { cwd(): string } }).process.cwd();
    expect(fs.existsSync(`${cwd}/src/styles.css`)).toBe(false);
  });

  // Base rules taken from styles.css (elements without a class).
  it("base rules", async () => {
    const css = await readFile("index.css");
    const base = css.match(/@layer base\s*\{[\s\S]*?\n\}/)?.[0] ?? "";
    expect(base).toMatch(/html,\s*body,\s*#root\s*\{\s*height:\s*100%;/);
    expect(base).toMatch(/body\s*\{[^}]*bg-bg[^}]*text-t1[^}]*text-\[13px\]\/\[1\.5\][^}]*font-sans/);
    expect(base).toMatch(/:focus-visible\s*\{[^}]*outline-2[^}]*outline-offset-2[^}]*outline-brand/);
    expect(base).toMatch(/color-scheme:\s*dark/);
  });

  it("cn merges", () => {
    expect(cn("text-t2", "text-t1")).toBe("text-t1");
    expect(cn("text-xs", "text-t2")).toBe("text-xs text-t2");
    expect(cn("shadow-pop", "shadow-dlg")).toBe("shadow-dlg");
  });
});

// SQL highlighting (board "SQL editor", .sy-k, .sy-s, .sy-n, .sy-c): the board is the reference.
describe("SQL highlighting", () => {
  const regle = (css: string, sel: string) => css.match(new RegExp(`${sel.replace(/[.]/g, "\\.")}[^{]*\\{([^}]*)\\}`))?.[1] ?? "";
  it("purple keywords, ochre strings, blue numbers, t3 comments", async () => {
    const css = await readFile("index.css");
    expect(hex(css, "--syn-sql-kw")).toEqual([0xc3, 0xa6, 0xff]);
    expect(hex(css, "--syn-sql-str")).toEqual([0xe0, 0xb9, 0x7a]);
    expect(hex(css, "--syn-sql-num")).toEqual([0x8f, 0xb8, 0xff]);
    expect(regle(css, ".tok-keyword")).toMatch(/color:\s*var\(--syn-sql-kw\)/);
    expect(regle(css, ".tok-string")).toMatch(/color:\s*var\(--syn-sql-str\)/);
    expect(regle(css, ".tok-number")).toMatch(/color:\s*var\(--syn-sql-num\)/);
    expect(regle(css, ".tok-comment")).toMatch(/color:\s*var\(--color-t3\)/);
    // Faulty line (board .editor .bad): err-soft fill, wavy underline.
    const bad = regle(css, ".sql-errline");
    expect(bad).toMatch(/background:\s*var\(--color-err-soft\)/);
    expect(bad).toMatch(/text-decoration:\s*underline wavy var\(--color-err\) 1px/);
    expect(bad).toMatch(/text-underline-offset:\s*4px/);
    expect(css).not.toMatch(/--err-mark|--err-under/);
    // One token per role: the types keep theirs.
    expect(regle(css, ".tok-typeName")).toMatch(/color:\s*var\(--syn-sql-type\)/);
  });
});

// Connect highlighting (code and URL): moved from styles.css, values kept.
describe("Connect highlighting", () => {
  const regle = (css: string, sel: string) => css.match(new RegExp(`${sel.replace(/[.]/g, "\\.")}[^{]*\\{([^}]*)\\}`))?.[1] ?? "";
  it("syn-* and u-* in index.css", async () => {
    const css = await readFile("index.css");
    expect(hex(css, "--syn-key")).toEqual([0x7c, 0xac, 0xf8]);
    expect(hex(css, "--syn-str")).toEqual([0xa3, 0xc2, 0x7a]);
    expect(hex(css, "--syn-com")).toEqual([0x6b, 0x6b, 0x6b]);
    expect(hex(css, "--syn-num")).toEqual([0xe5, 0xa2, 0x3a]);
    expect(hex(css, "--syn-kw")).toEqual([0xc7, 0x92, 0xea]);
    for (const k of ["key", "str", "com", "num", "kw"]) expect(regle(css, `.syn-${k}`)).toMatch(new RegExp(`color:\\s*var\\(--syn-${k}\\)`));
    expect(regle(css, ".u-user")).toMatch(/color:\s*var\(--syn-key\)/);
    expect(regle(css, ".u-pw")).toMatch(/color:\s*var\(--syn-num\)/);
    expect(regle(css, ".u-port")).toMatch(/color:\s*var\(--syn-num\)/);
    expect(regle(css, ".u-db")).toMatch(/color:\s*var\(--syn-str\)/);
    expect(regle(css, ".u-host")).toMatch(/color:\s*var\(--color-t1\)/);
  });
});

// Animations of index.css: panel-in (AccountPanel) and sk (Skeleton) exist,
// and the prefers-reduced-motion rule turns them all off.
function motionProblems(css: string): string[] {
  const out: string[] = [];
  for (const name of ["panel-in", "sk"]) {
    if (!new RegExp(`@keyframes\\s+${name}\\s*\\{[^}]*\\{[^}]+\\}`).test(css)) out.push(`@keyframes ${name} missing`);
  }
  const reduced = css.match(/@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{([\s\S]*?\})\s*\}/)?.[1] ?? "";
  if (!/animation:\s*none\s*!important/.test(reduced)) out.push("animations not turned off under prefers-reduced-motion");
  if (!/\*::before/.test(reduced) || !/\*::after/.test(reduced)) out.push("pseudo-elements not covered");
  return out;
}

describe("animations", () => {
  it("panel-in and sk defined, turned off under prefers-reduced-motion", async () => {
    expect(motionProblems(await readFile("index.css"))).toEqual([]);
  });
  it("the check spots a missing keyframe and a missing cut-off (crafted cases)", () => {
    expect(motionProblems("@keyframes sk { to { background-position: 0 } }")).toEqual([
      "@keyframes panel-in missing",
      "animations not turned off under prefers-reduced-motion",
      "pseudo-elements not covered",
    ]);
    expect(
      motionProblems(
        "@keyframes panel-in { from { opacity: 0; } } @keyframes sk { to { x: 0; } } @media (prefers-reduced-motion: reduce) { *, *::before, *::after { transition: none !important; } }",
      ),
    ).toEqual(["animations not turned off under prefers-reduced-motion"]);
  });
});
