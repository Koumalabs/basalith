// Formatting of a query to read it: one clause per line (FROM, WHERE, GROUP
// BY, ORDER BY, LIMIT, JOIN…), AND and OR indented. Strings, quoted
// identifiers, dollar strings, comments and the content of parentheses are
// never touched; other whitespace shrinks to a single space.

type Tok = { kind: "ws" | "word" | "lit" | "line" | "open" | "close" | "other"; text: string };

const PATTERNS: [Tok["kind"], RegExp][] = [
  ["ws", /\s+/y],
  ["lit", /'(?:[^']|'')*'?/y],
  ["lit", /"(?:[^"]|"")*"?/y],
  ["line", /--[^\n]*/y],
  ["lit", /\/\*[\s\S]*?(?:\*\/|$)/y],
  // Dollar string ($$…$$ or $tag$…$tag$); a $1 parameter is not one.
  ["lit", /\$([A-Za-z_][A-Za-z0-9_]*)?\$[\s\S]*?(?:\$\1\$|$)/y],
  ["word", /[A-Za-z_][A-Za-z0-9_$]*/y],
  ["open", /\(/y],
  ["close", /\)/y],
  ["other", /[^\sA-Za-z_'"()]/y],
];

function tokens(sql: string): Tok[] {
  const out: Tok[] = [];
  let at = 0;
  while (at < sql.length) {
    let hit: Tok | null = null;
    for (const [kind, re] of PATTERNS) {
      re.lastIndex = at;
      const m = re.exec(sql);
      if (m && m[0].length > 0) {
        hit = { kind, text: m[0] };
        break;
      }
    }
    // Fallback: a character as it is (should not happen).
    if (!hit) hit = { kind: "other", text: sql[at] };
    out.push(hit);
    at += hit.text.length;
  }
  return out;
}

// Clauses that open a line. The words that precede JOIN open it in its place.
const CLAUSES = new Set(["FROM", "WHERE", "HAVING", "LIMIT", "OFFSET", "RETURNING", "VALUES", "SET", "UNION", "JOIN", "WINDOW"]);
const BY = new Set(["GROUP", "ORDER"]);
const JOINERS = new Set(["LEFT", "RIGHT", "FULL", "INNER", "CROSS"]);
const INDENTED = new Set(["AND", "OR"]);

// Next word (after the whitespace), in capitals.
function nextWord(toks: Tok[], i: number): string {
  for (let j = i + 1; j < toks.length; j++) {
    if (toks[j].kind === "ws") continue;
    return toks[j].kind === "word" ? toks[j].text.toUpperCase() : "";
  }
  return "";
}

export function formatSql(sql: string): string {
  const toks = tokens(sql.trim());
  const out: string[] = [];
  let depth = 0;
  let inJoin = false;
  toks.forEach((t, i) => {
    if (t.kind === "ws") {
      // After a line comment, the line break stays.
      out.push(i > 0 && toks[i - 1].kind === "line" ? "\n" : " ");
      return;
    }
    if (t.kind === "open") depth++;
    if (t.kind === "close") depth = Math.max(0, depth - 1);
    if (t.kind === "word" && depth === 0 && out.length > 0) {
      const w = t.text.toUpperCase();
      let brk: string | null = null;
      if (INDENTED.has(w)) brk = "\n  ";
      else if (JOINERS.has(w) && /^(JOIN|OUTER)$/.test(nextWord(toks, i))) {
        brk = "\n";
        inJoin = true;
      } else if (w === "JOIN" && inJoin) inJoin = false;
      else if (CLAUSES.has(w) || (BY.has(w) && nextWord(toks, i) === "BY")) brk = "\n";
      if (brk !== null) {
        // The whitespace before becomes the line break.
        const last = out[out.length - 1];
        if (last === " " || last === "\n") out.pop();
        out.push(brk);
      }
    }
    out.push(t.text);
  });
  return out.join("");
}
