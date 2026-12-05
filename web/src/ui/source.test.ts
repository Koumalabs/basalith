import ts from "typescript";
import { LEGACY_CLASSES } from "../testkit/legacy";

// Guards on the source (spec §7): they read the files of src/ from
// disk. Under vitest, a CSS import gives an empty string, and there is no
// @types/node: hand-typed import.
type FS = {
  readFileSync(path: string, enc: "utf8"): string;
  existsSync(path: string): boolean;
  readdirSync(path: string, o: { recursive: true }): string[];
};
const fs = (await import(/* @vite-ignore */ "node:" + "fs")) as FS;
// vitest runs from web/ (under jsdom, import.meta.url is not reliable).
const SRC = `${(globalThis as unknown as { process: { cwd(): string } }).process.cwd()}/src`;
const read = (f: string) => fs.readFileSync(`${SRC}/${f}`, "utf8");

// Application files: no tests, no test helpers (testkit/).
const filesOf = (re: RegExp) =>
  fs
    .readdirSync(SRC, { recursive: true })
    .map((f) => f.replaceAll("\\", "/"))
    .filter((f) => re.test(f) && !/\.test\.|(^|\/)node_modules\/|^testkit\//.test(f))
    .sort();
const SOURCES = filesOf(/\.tsx?$/);

const COMPARAISON = new Set([
  ts.SyntaxKind.EqualsEqualsEqualsToken,
  ts.SyntaxKind.ExclamationEqualsEqualsToken,
  ts.SyntaxKind.EqualsEqualsToken,
  ts.SyntaxKind.ExclamationEqualsToken,
]);
const CLASS_CALL = /^(cn|clsx|twMerge)$/;
const CLASS_CONSTANT = /^[A-Z][A-Z0-9_]*$|Class(es)?$/;
// JSX class attributes: className and any variant (inputClassName, frameClassName…).
const CLASS_ATTRIBUTE = /^className$|ClassName$/;
// Typed constant (`const TONE: Record<…, "ok" | "warn"> = …`): often
// data (tones, statuses). Its strings count only if they look like
// classes (a utility with - : or [). A `string` annotation does not count.
const LOOKS_LIKE_CLASSES = /(^|\s)[\w!/.-]*[-:[][^\s]*/;
const typedData = (d: ts.VariableDeclaration) =>
  d.type !== undefined && !/^(readonly\s+)?string(\[\])?$/.test(d.type.getText().trim());

/**
 * Class strings of a source: values of `className` and of any attribute
 * ending in `…className` (string, template, expression), arguments of `cn()`/`clsx()`,
 * and all the strings of class constants (`const BASE = "…"`, mapping
 * objects `{ primary: "…" }`), even when they do not look like classes. A
 * template gives its fixed parts. Left out: the operands of a
 * comparison (`tone === "ok"`) and, in the options of a call
 * (`buttonClass({ variant: "danger-solid" })`), the values other than `className`.
 */
function classStrings(source: string, file = "x.tsx"): string[] {
  const sf = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  const out: string[] = [];
  // True while reading a typed constant (see typedData).
  let filtering = false;
  const nameOf = (n: ts.PropertyName) => (ts.isIdentifier(n) || ts.isStringLiteral(n) ? n.text : "");
  const collect = (node: ts.Node, mode: "classes" | "options") => {
    const push = (t: string) => {
      if (!filtering || LOOKS_LIKE_CLASSES.test(t)) out.push(t);
    };
    if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) {
      if (mode === "classes") push(node.text);
      return;
    }
    if (ts.isTemplateExpression(node)) {
      if (mode === "classes") {
        push(node.head.text);
        for (const s of node.templateSpans) push(s.literal.text);
      }
      for (const s of node.templateSpans) collect(s.expression, mode);
      return;
    }
    if (ts.isBinaryExpression(node) && COMPARAISON.has(node.operatorToken.kind)) return;
    if (ts.isElementAccessExpression(node)) return collect(node.expression, mode);
    if (ts.isCallExpression(node)) {
      for (const a of node.arguments) collect(a, ts.isObjectLiteralExpression(a) ? "options" : "classes");
      return;
    }
    if (ts.isObjectLiteralExpression(node)) {
      for (const p of node.properties) {
        if (!ts.isPropertyAssignment(p)) continue;
        if (mode === "classes" || /class/i.test(nameOf(p.name))) collect(p.initializer, "classes");
      }
      return;
    }
    ts.forEachChild(node, (c) => collect(c, mode));
  };
  const visit = (node: ts.Node) => {
    if (ts.isJsxAttribute(node) && CLASS_ATTRIBUTE.test(node.name.getText(sf)) && node.initializer) {
      collect(node.initializer, "classes");
    } else if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && CLASS_CALL.test(node.expression.text)) {
      for (const a of node.arguments) collect(a, "classes");
    } else if (
      ts.isVariableDeclaration(node) &&
      ts.isIdentifier(node.name) &&
      CLASS_CONSTANT.test(node.name.text) &&
      node.initializer &&
      !ts.isArrowFunction(node.initializer) &&
      !ts.isFunctionExpression(node.initializer)
    ) {
      filtering = typedData(node);
      collect(node.initializer, "classes");
      filtering = false;
    }
    ts.forEachChild(node, visit);
  };
  visit(sf);
  return out;
}

const LEGACY = new Set(LEGACY_CLASSES);
/** Legacy classes found in the class strings of a source. */
function legacyInSource(source: string): string[] {
  const found = new Set<string>();
  for (const s of classStrings(source)) for (const c of s.split(/\s+/)) if (LEGACY.has(c)) found.add(c);
  return [...found].sort();
}

// Hard-coded color: anywhere in the file for -[#…], rgb(), hsl();
// for a #hex, only in a class string (a "#errors" link stays allowed).
const COLOR_ANYWHERE = /-\[#|rgba?\(|hsla?\(/;
const HEX = /#[0-9a-fA-F]{3,8}\b/;
// JSX color attributes (SVG, icons): #hex, rgb() or hsl() are refused there.
const COLOR_ATTRIBUTE = /^(fill|stroke|color|stopColor)$/;
const COLOR = /#[0-9a-fA-F]{3,8}\b|rgba?\(|hsla?\(/;
function hardColors(source: string): string[] {
  const out = source.split("\n").filter((l) => COLOR_ANYWHERE.test(l)).map((l) => l.trim());
  for (const s of classStrings(source)) if (HEX.test(s) && !COLOR_ANYWHERE.test(s)) out.push(s);
  const sf = ts.createSourceFile("x.tsx", source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  const strings = (n: ts.Node, acc: string[]) => {
    if (ts.isStringLiteral(n) || ts.isNoSubstitutionTemplateLiteral(n)) acc.push(n.text);
    else if (ts.isTemplateExpression(n)) acc.push(n.head.text, ...n.templateSpans.map((s) => s.literal.text));
    // Block, not expression: forEachChild stops at the first callback that returns a value.
    ts.forEachChild(n, (c) => {
      strings(c, acc);
    });
    return acc;
  };
  const visit = (node: ts.Node) => {
    if (ts.isJsxAttribute(node) && COLOR_ATTRIBUTE.test(node.name.getText(sf)) && node.initializer) {
      for (const t of strings(node.initializer, [])) if (COLOR.test(t) && !COLOR_ANYWHERE.test(t)) out.push(`${node.name.getText(sf)}=${t}`);
    }
    ts.forEachChild(node, visit);
  };
  visit(sf);
  return out;
}

// Arbitrary radius in px (rounded-[6px], rounded-t-[3px]…): use the rounded-xs…lg tokens instead.
const ARBITRARY_RADIUS = /(^|\s)((?:[\w-]+:)*rounded(?:-(?:[trblse]|tl|tr|bl|br|ss|se|es|ee))?-\[\d[^\s]*)/g;
function arbitraryRadii(source: string): string[] {
  return [...new Set(classStrings(source).flatMap((s) => [...s.matchAll(ARBITRARY_RADIUS)].map((m) => m[2])))];
}

/** `style` attributes in JSX. */
function inlineStyles(source: string): number {
  const sf = ts.createSourceFile("x.tsx", source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  let n = 0;
  const visit = (node: ts.Node) => {
    if (ts.isJsxAttribute(node) && node.name.getText(sf) === "style") n++;
    ts.forEachChild(node, visit);
  };
  visit(sf);
  // The brief's pattern (`style={`) as well, in case the analysis misses it.
  return Math.max(n, source.match(/\bstyle=\{/g)?.length ?? 0);
}

describe("source guards", () => {
  it("reads the application files", () => {
    expect(SOURCES).toContain("main.tsx");
    expect(SOURCES).toContain("ui/Button.tsx");
    expect(SOURCES.some((f) => f.includes(".test."))).toBe(false);
    expect(SOURCES.length).toBeGreaterThan(50);
    // The analysis sees the classes: string, cn(), template and constants.
    const seen = SOURCES.flatMap((f) => classStrings(read(f)));
    expect(seen.length).toBeGreaterThan(500);
    expect(classStrings(read("ui/Button.tsx")).join(" ")).toContain("focus-visible:outline-brand");
  });

  it("no hard-coded color", () => {
    for (const f of SOURCES) expect(hardColors(read(f)), f).toEqual([]);
  });

  it("no arbitrary radius (rounded-[…px]): the rounded-xs…lg tokens", () => {
    for (const f of SOURCES) expect(arbitraryRadii(read(f)), f).toEqual([]);
  });

  it("no inline style", () => {
    for (const f of SOURCES) expect(inlineStyles(read(f)), f).toBe(0);
  });

  it("no legacy classes", () => {
    // All the faulty files at once, not only the first.
    const faulty = Object.fromEntries(SOURCES.map((f) => [f, legacyInSource(read(f))]).filter(([, v]) => v.length > 0));
    expect(faulty).toEqual({});
  });

  // Identity (spec 2026-11-17, step 2): labels are written in
  // lowercase, without letter spacing, in the text font.
  it("no spaced capitals", () => {
    const re = /(?<![\w-])(uppercase|tracking-\[\.(12|08)em\])(?![\w-])/;
    const faulty = SOURCES.filter((f) => classStrings(read(f)).some((c) => re.test(c)));
    expect(faulty).toEqual([]);
  });

  it("no more styles.css", () => {
    expect(fs.existsSync(`${SRC}/styles.css`)).toBe(false);
    for (const f of [...SOURCES, ...filesOf(/\.css$/)]) expect(read(f), f).not.toMatch(/styles\.css["']/);
  });

  // Old tokens of styles.css (and the ones before): neither defined nor read anymore.
  it("no old tokens", () => {
    const oldTokens = [
      "s[0-4]", "b[1-3]", "hi", "hi-ok", "hi-err", "t[1-3]", "ok", "ok-[a-z]+", "err", "err-[a-z]+", "on-err",
      "warn", "warn-[a-z]+", "e[1-3]", "e-in", "halo", "halo-err", "veil", "well", "row-hover", "r-(sm|md|lg|pill)",
      "sans", "mono", "ease", "bg", "panel", "line", "line2", "edge", "hover", "tx", "mut", "dim", "accent",
      "accent-bg", "accent-line", "field",
    ];
    const re = new RegExp(`var\\(\\s*--(${oldTokens.join("|")})\\s*[,)]|(?<![\\w-])--(${oldTokens.join("|")})\\s*:`);
    for (const f of [...SOURCES, ...filesOf(/\.css$/)]) expect(read(f), f).not.toMatch(re);
  });
});

// Each guard is checked on a crafted faulty case.
describe("the guards spot a faulty case", () => {
  it("legacy classes: string, template, cn(), constant", () => {
    const src = [
      `const A = () => <div className="btn sm">x</div>;`,
      "const B = ({ on }: { on: boolean }) => <div className={`pill ${on ? \"tile\" : \"\"} flex`}>x</div>;",
      `const C = () => <div className={cn("p-2", open && "lab", { "side-link": true })}>x</div>;`,
      `const VARIANT = { primary: "xgrid border-line" };`,
      `const D = () => <b className={buttonClass({ variant: "danger-solid", className: "chip" })} />;`,
    ].join("\n");
    expect(legacyInSource(src)).toEqual(["btn", "chip", "lab", "pill", "sm", "tile", "xgrid"]);
  });

  it("legacy classes: identifiers, comparisons and options do not count", () => {
    const src = [
      `const A = () => <p id="del-hint" role="alert" className={tone === "ok" ? "text-brand" : "text-t2"}>x</p>;`,
      `const B = () => <b className={buttonClass({ variant: "primary", size: "sm" })} />;`,
      `const LEVELS: Level[] = ["alerte", "attention", "ok"];`,
      `const C = () => <i className={SIZE["sm"]} />;`,
    ].join("\n");
    expect(legacyInSource(src)).toEqual([]);
  });

  it("hard-coded color", () => {
    expect(hardColors(`<b className="bg-[#123456]" />`)).toHaveLength(1);
    expect(hardColors(`const C = "text-t1 shadow-[0_0_0_1px_rgba(0,0,0,.2)]";`)).toHaveLength(1);
    expect(hardColors("const X = () => <b className={`fill-[#abc] ${x}`} />;")).toHaveLength(1);
    expect(hardColors(`<Link to="/projects/x/health#errors" className="text-t2" />`)).toEqual([]);
    expect(hardColors(`<path stroke="var(--color-brand)" />`)).toEqual([]);
  });

  it("legacy classes: any string of a constant, even without a class look", () => {
    // "btn" alone, "tile" alone: no hyphenated utility, but legacy classes.
    expect(legacyInSource(`const BASE = "btn";\nconst MAP = { a: "tile", b: "text-t1" };`)).toEqual(["btn", "tile"]);
    // Without an annotation, a word list is read as classes; ": string" does not exempt it.
    expect(legacyInSource(`const LEVELS = ["alerte", "ok"];\nconst S: string = "pill";`)).toEqual(["alerte", "ok", "pill"]);
    // Typed: only the strings that look like classes count.
    expect(legacyInSource(`const T: Record<K, string> = { a: "ok", b: "card p-2" };`)).toEqual(["card"]);
  });

  it("legacy classes: any attribute ending in …className (inputClassName, frameClassName)", () => {
    const src = [
      `const A = () => <Field inputClassName="input" />;`,
      `const B = () => <Frame frameClassName={cn("p-2", "card")} />;`,
      `const C = () => <Menu triggerClassName={\`btn \${x}\`} />;`,
    ].join("\n");
    expect(legacyInSource(src)).toEqual(["btn", "card", "input"]);
  });

  it("hard-coded color in fill, stroke, color, stopColor", () => {
    expect(hardColors(`const A = () => <path fill="#3ecf8e" />;`)).toHaveLength(1);
    expect(hardColors(`const A = () => <path stroke={"#abc"} />;`)).toHaveLength(1);
    expect(hardColors(`const A = () => <Icon color="#FFF" />;`)).toHaveLength(1);
    expect(hardColors(`const A = () => <stop stopColor={on ? "#000000" : "var(--color-t1)"} />;`)).toHaveLength(1);
    expect(hardColors(`const A = () => <path fill="currentColor" stroke="var(--color-brand)" color="none" />;`)).toEqual([]);
  });

  it("arbitrary radius rounded-[<digit>…] refused", () => {
    expect(arbitraryRadii(`const A = () => <div className="rounded-[6px] p-2" />;`)).toEqual(["rounded-[6px]"]);
    expect(arbitraryRadii("const B = cn(`rounded-t-[3px]`, x);")).toEqual(["rounded-t-[3px]"]);
    expect(arbitraryRadii(`const R = "hover:rounded-[10px]";`)).toEqual(["hover:rounded-[10px]"]);
    expect(arbitraryRadii(`const A = () => <div className="rounded-md rounded-[var(--r)]" />;`)).toEqual([]);
  });

  it("inline style", () => {
    expect(inlineStyles(`const A = () => <div style={{ color: "red" }} />;`)).toBe(1);
    expect(inlineStyles(`// a comment about style="color: …"\nconst A = () => <div />;`)).toBe(0);
  });
});
