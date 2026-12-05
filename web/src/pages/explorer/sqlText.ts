// Small analyses of SQL text, without a parser: they only serve
// warnings, never to decide what runs.

// UTF-16 offset of a Postgres position. Line and Column are 1-based and
// count code points; CodeMirror counts UTF-16 units: an emoji
// before the column counts 1 for Postgres and 2 for it.
export function utf16Offset(text: string, line: number, column: number): number {
  let start = 0;
  for (let l = 1; l < line; l++) {
    const nl = text.indexOf("\n", start);
    if (nl < 0) return text.length;
    start = nl + 1;
  }
  const nl = text.indexOf("\n", start);
  const end = nl < 0 ? text.length : nl;
  let pos = start;
  for (let c = 1; c < column && pos < end; c++) {
    const cp = text.codePointAt(pos) ?? 0;
    pos += cp > 0xffff ? 2 : 1;
  }
  return Math.min(pos, end);
}

// Statement of the text, read by the lexer: `code` is its text where each string
// becomes '', each quoted identifier "" and each $tag$...$tag$ body
// $$, comments removed. The dropped contents are kept apart.
type Stmt = { code: string; strings: string[]; bodies: string[] };

const IDENT = /[A-Za-z0-9_$\u0080-\uffff]/;
const TAG = /^\$(?:[A-Za-z_\u0080-\uffff][A-Za-z0-9_\u0080-\uffff]*)?\$/;

// Minimal Postgres SQL lexer: strings '...' (with ''), E'...' (with \'),
// identifiers "...", $tag$...$tag$ bodies and nested -- and /* */ comments
// never contain a ";" or a keyword that counts. Splits on ";".
function lex(sql: string): Stmt[] {
  const out: Stmt[] = [];
  let cur: Stmt = { code: "", strings: [], bodies: [] };
  const end = () => {
    cur.code = cur.code.trim();
    if (cur.code !== "") out.push(cur);
    cur = { code: "", strings: [], bodies: [] };
  };
  let i = 0;
  const n = sql.length;
  while (i < n) {
    const c = sql[i];
    if (c === "-" && sql[i + 1] === "-") {
      while (i < n && sql[i] !== "\n") i++;
      cur.code += " ";
    } else if (c === "/" && sql[i + 1] === "*") {
      let depth = 1;
      i += 2;
      while (i < n && depth > 0) {
        if (sql[i] === "/" && sql[i + 1] === "*") { depth++; i += 2; }
        else if (sql[i] === "*" && sql[i + 1] === "/") { depth--; i += 2; }
        else i++;
      }
      cur.code += " ";
    } else if (c === "'") {
      const escapes = (sql[i - 1] === "E" || sql[i - 1] === "e") && !(i > 1 && IDENT.test(sql[i - 2]));
      let j = i + 1;
      let body = "";
      while (j < n) {
        if (escapes && sql[j] === "\\" && j + 1 < n) { body += sql[j] + sql[j + 1]; j += 2; }
        else if (sql[j] === "'" && sql[j + 1] === "'") { body += "'"; j += 2; }
        else if (sql[j] === "'") break;
        else body += sql[j++];
      }
      cur.strings.push(body);
      cur.code += "''";
      i = j + 1;
    } else if (c === '"') {
      let j = i + 1;
      while (j < n) {
        if (sql[j] === '"' && sql[j + 1] === '"') j += 2;
        else if (sql[j] === '"') break;
        else j++;
      }
      cur.code += '""';
      i = j + 1;
    } else if (c === "$" && !(i > 0 && IDENT.test(sql[i - 1])) && TAG.test(sql.slice(i, i + 64))) {
      const tag = TAG.exec(sql.slice(i, i + 64))![0];
      const close = sql.indexOf(tag, i + tag.length);
      const stop = close < 0 ? n : close;
      cur.bodies.push(sql.slice(i + tag.length, stop));
      cur.code += "$$";
      i = close < 0 ? n : close + tag.length;
    } else if (c === ";") {
      end();
      i++;
    } else {
      cur.code += c;
      i++;
    }
  }
  end();
  return out;
}

const DANGER_WORD = /\b(drop|truncate)\b/i;

// A DELETE FROM without a WHERE of its own. The WHERE we look for is the DELETE's: the one of
// the enclosing SELECT (WITH d AS (DELETE ...) SELECT ... WHERE ...) or of a subquery
// in parentheses does not count.
function deleteWithoutWhere(code: string): boolean {
  for (const m of code.matchAll(/\bdelete\s+from\b/gi)) {
    let depth = 0;
    let top = "";
    for (let i = m.index! + m[0].length; i < code.length; i++) {
      const c = code[i];
      if (c === "(") depth++;
      else if (c === ")") {
        if (depth === 0) break; // end of the CTE that contains the DELETE
        depth--;
      } else if (depth === 0) top += c;
    }
    if (!/\bwhere\b/i.test(top)) return true;
  }
  return false;
}

// A statement that destroys data or structure. A false negative
// costs more than a false positive: we aim wide.
function destructive(st: Stmt): boolean {
  const c = st.code;
  if (/^(drop|truncate)\b/i.test(c)) return true;
  if (/^alter\b/i.test(c) && /\bdrop\b/i.test(c)) return true;
  if (/^explain\b/i.test(c) && /\banaly[sz]e\b/i.test(c) && /\b(drop|truncate|delete)\b/i.test(c)) return true;
  if (deleteWithoutWhere(c)) return true;
  // DO and created functions: the body ($...$ or string) will run later, or right now.
  if (/^do\b/i.test(c) || /^create\b[\s\S]*\b(function|procedure)\b/i.test(c)) {
    for (const body of [...st.bodies, ...st.strings]) {
      const inner = lex(body);
      if (inner.some((s) => DANGER_WORD.test(s.code) || deleteWithoutWhere(s.code))) return true;
      if (DANGER_WORD.test(body.replace(/--[^\n]*/g, " "))) return true;
    }
  }
  return false;
}

export function isDestructive(sql: string): boolean {
  return lex(sql).some(destructive);
}

// An explicit COMMIT (or END): without it, a batch in the simple protocol that
// stops on an error is rolled back entirely. A lone "END" is a COMMIT, but
// "END $$" (end of a DO block) is not.
export function hasExplicitCommit(sql: string): boolean {
  return lex(sql).some((s) => /^(commit|end)(\s+(work|transaction))?(\s+and\s+(no\s+)?chain)?$/i.test(s.code));
}

// Postgres reserved words (reserved, or allowed only as a function or type name):
// an identifier that is one must be quoted.
const RESERVED = new Set(
  ("all analyse analyze and any array as asc asymmetric authorization binary both case cast check collate collation column " +
    "concurrently constraint create cross current_catalog current_date current_role current_schema current_time " +
    "current_timestamp current_user default deferrable desc distinct do else end except false fetch for foreign freeze from " +
    "full grant group having ilike in initially inner intersect into is isnull join lateral leading left like limit localtime " +
    "localtimestamp natural not notnull null offset on only or order outer overlaps placing primary references returning right " +
    "select session_user similar some symmetric system_user table tablesample then to trailing true union unique user using " +
    "variadic verbose when where window with").split(" "),
);

// A name as is if it reads without quotes (lowercase ASCII, digits, _ and $,
// not a reserved word), otherwise in quotes, with doubled quotes.
export function quoteIdent(name: string): string {
  if (/^[a-z_][a-z0-9_$]*$/.test(name) && !RESERVED.has(name)) return name;
  return `"${name.replace(/"/g, '""')}"`;
}

// Short name of a type, as Postgres writes it in psql (\d): "timestamptz"
// for "timestamp with time zone"... The public schema is implied.
const SHORT: [RegExp, string][] = [
  [/^timestamp(\(\d+\))? with time zone/, "timestamptz$1"],
  [/^timestamp(\(\d+\))? without time zone/, "timestamp$1"],
  [/^time(\(\d+\))? with time zone/, "timetz$1"],
  [/^time(\(\d+\))? without time zone/, "time$1"],
  [/^character varying/, "varchar"],
  [/^double precision/, "float8"],
  [/^public\./, ""],
];
export function compactType(t: string): string {
  for (const [re, by] of SHORT) if (re.test(t)) return t.replace(re, by);
  return t;
}
