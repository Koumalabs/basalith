import { describe, expect, it } from "vitest";
import { highlight } from "./highlight";
import { ormGuide } from "../snippets";

describe("highlight", () => {
  it("gives the exact text back, line by line", () => {
    for (const g of (["prisma7", "prisma6", "drizzle"] as const).map(ormGuide))
      for (const f of g.files)
        expect(highlight(f.code, f.lang).map((l) => l.map((t) => t.text).join("")).join("\n")).toBe(f.code);
  });
  it("env: name as key, value in quotes as str", () => {
    const [line] = highlight('DATABASE_URL="postgresql://a"', "env");
    expect(line.find((t) => t.text === "DATABASE_URL")?.kind).toBe("key");
    expect(line.some((t) => t.kind === "str" && t.text.includes("postgresql://a"))).toBe(true);
  });
  it("ts: import as kw, string as str, comment as com", () => {
    const lines = highlight('// note\nimport { x } from "y"', "ts");
    expect(lines[0][0]).toEqual({ text: "// note", kind: "com" });
    expect(lines[1].find((t) => t.text === "import")?.kind).toBe("kw");
    expect(lines[1].find((t) => t.text === '"y"')?.kind).toBe("str");
  });
  it("sh: first word as kw", () => {
    expect(highlight("npm install x", "sh")[0][0]).toEqual({ text: "npm", kind: "kw" });
  });
});
