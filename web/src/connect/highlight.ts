export type Lang = "env" | "ts" | "prisma" | "sh";
export type TokenKind = "plain" | "key" | "str" | "com" | "num" | "kw";
export type Token = { text: string; kind: TokenKind };

const KEYWORDS: Record<Lang, string[]> = {
  env: [],
  ts: ["import", "from", "export", "default", "const", "new"],
  prisma: ["generator", "datasource", "model"],
  sh: [],
};

// One token per match; what is not recognized stays "plain".
const COMMON = String.raw`(?<com>\/\/.*|#.*)|(?<str>"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|` + "`(?:[^`\\\\]|\\\\.)*`" + String.raw`)|(?<num>\b\d+\b)`;

function push(out: Token[], text: string, kind: TokenKind) {
  if (!text) return;
  const last = out[out.length - 1];
  if (last && last.kind === kind) last.text += text;
  else out.push({ text, kind });
}

function line(code: string, lang: Lang): Token[] {
  const out: Token[] = [];
  if (lang === "env") {
    const m = /^(\s*)([A-Za-z_][A-Za-z0-9_]*)(=)(.*)$/.exec(code);
    if (!m) return [{ text: code, kind: code.trimStart().startsWith("#") ? "com" : "plain" }];
    push(out, m[1], "plain");
    push(out, m[2], "key");
    push(out, m[3], "plain");
    push(out, m[4], /^["'].*["']$/.test(m[4]) ? "str" : "plain");
    return out;
  }
  let rest = code;
  if (lang === "sh") {
    const m = /^(\s*)(\S+)/.exec(code);
    if (m) {
      push(out, m[1], "plain");
      push(out, m[2], "kw");
      rest = code.slice(m[0].length);
    }
  }
  const kws = KEYWORDS[lang].join("|");
  const re = new RegExp(
    COMMON + (kws ? `|(?<kw>\\b(?:${kws})\\b)` : "") + (lang === "ts" ? String.raw`|(?<key>(?<=process\.env\.)[A-Za-z_][A-Za-z0-9_]*)` : ""),
    "g",
  );
  let pos = 0;
  for (const m of rest.matchAll(re)) {
    push(out, rest.slice(pos, m.index), "plain");
    const g = m.groups!;
    const kind = (["com", "str", "num", "kw", "key"] as const).find((k) => g[k] !== undefined)!;
    push(out, m[0], kind);
    pos = m.index + m[0].length;
  }
  push(out, rest.slice(pos), "plain");
  // Empty line: no token; joining the texts gives "" again.
  return out;
}

// One token list per line; joining the texts with "\n" gives `code` again.
export function highlight(code: string, lang: Lang): Token[][] {
  return code.split("\n").map((l) => line(l, lang));
}
