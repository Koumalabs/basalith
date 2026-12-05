// Fails when French comes back into the console sources (web/src, outside
// tests and testkit) or web/index.html. The rest of the repository is
// checked by internal/frenchguard (go test); both read the same exception
// file and apply the same two rules (keep them equal).
import indexHtml from "../index.html?raw";
import exceptionList from "../../internal/frenchguard/exceptions.json";

type Exception = { file: string; wholeFile?: boolean; line?: string; pattern?: string; reason: string };

// A French accented letter anywhere in the line, or one of these French
// words as a whole word, in any case. A word glued to a path or a name
// ("des.go", "/var/des/", "--pas", "$est", "user@sur") is not prose.
const ACCENT = /[éèêàùçîôûëïÉÈÊÀÙÇÎÔÛËÏ]/g;
const WORD = /(?<![\w./$@-])(les|des|une|pour|avec|est|dans|sur|pas)(?![\w/@-]|\.[A-Za-z0-9])/gi;

function frenchHits(line: string): string[] {
  return [...(line.match(ACCENT) ?? []), ...(line.match(WORD) ?? [])];
}

const sources = import.meta.glob<string>(
  ["./**/*.{ts,tsx,css}", "!./**/*.test.{ts,tsx}", "!./testkit/**"],
  { query: "?raw", import: "default", eager: true },
);

const files: Record<string, string> = { "web/index.html": indexHtml };
for (const [rel, text] of Object.entries(sources)) files[`web/src/${rel.slice(2)}`] = text;

// The files read here (keep equal to webOwned in internal/frenchguard): any
// other file of web/src (.json, .svg, .md ...) is read by the Go guard.
const webOwned = (f: string) => f === "web/index.html" || (f.startsWith("web/src/") && /\.(ts|tsx|css)$/.test(f));
const exceptions = (exceptionList as Exception[]).filter((e) => webOwned(e.file));

function excused(file: string, line: string, used: Set<Exception>): boolean {
  let hit = false;
  for (const e of exceptions) {
    if (e.file !== file) continue;
    const ok = e.wholeFile || (e.line !== undefined ? line.trim() === e.line : new RegExp(e.pattern ?? "").test(line));
    if (ok) {
      used.add(e);
      hit = true;
    }
  }
  return hit;
}

describe("French guard", () => {
  it("pins the matching rule", () => {
    expect(frenchHits("// à corriger")).not.toEqual([]);
    expect(frenchHits('const m = "pour";')).toEqual(["pour"]);
    expect(frenchHits("ceci EST faux. Il ne faut pas.")).toEqual(["EST", "pas"]);
    expect(frenchHits("(pour) [dans] « avec »")).toEqual(["pour", "dans", "avec"]);
    expect(frenchHits("test rest pass unexpected surface une_x desc")).toEqual([]);
    expect(frenchHits("des.go /var/des/x --pas $est user@sur sur-x")).toEqual([]);
    expect(frenchHits("Origin ≠ Host · 5 min … ⚙")).toEqual([]);
  });

  it("reads the sources", () => {
    expect(Object.keys(files).length).toBeGreaterThan(100);
    expect(files["web/src/main.tsx"]).toBeDefined();
    expect(Object.keys(files).some((f) => f.endsWith(".test.tsx") || f.includes("/testkit/"))).toBe(false);
    expect(Object.keys(files).every(webOwned)).toBe(true);
  });

  it("finds no French outside the listed exceptions", () => {
    const used = new Set<Exception>();
    const found: string[] = [];
    for (const [file, text] of Object.entries(files)) {
      text.split("\n").forEach((line, i) => {
        const hits = frenchHits(line);
        if (hits.length > 0 && !excused(file, line, used)) {
          found.push(`${file}:${i + 1}: French "${hits.join(" ")}" in: ${line.trim()}`);
        }
      });
    }
    for (const e of exceptions) {
      if (!used.has(e)) found.push(`internal/frenchguard/exceptions.json: unused entry for ${e.file}: remove it`);
    }
    // Translate each line, or add a narrow entry with a reason to
    // internal/frenchguard/exceptions.json.
    expect(found).toEqual([]);
  });
});
