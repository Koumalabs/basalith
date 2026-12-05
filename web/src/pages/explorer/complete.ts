// Autocomplete of the SQL editor from the database catalog, without a parser:
// reading the words of the statement around the cursor is enough to know
// whether to offer tables (after FROM, JOIN...), the columns of a table
// (after "alias." or "table.") or, elsewhere, the columns of the FROM tables
// before the keywords.
import type { Completion, CompletionContext, CompletionResult, CompletionSource } from "@codemirror/autocomplete";
import { keywordCompletionSource, PostgreSQL } from "@codemirror/lang-sql";
import type { DbCatalog, DbCatalogColumn, DbCatalogTable } from "../../api-types";
import { compactType, quoteIdent } from "./sqlText";
import { formatInt } from "../../format";

export type TableRef = { schema: string; table: DbCatalogTable };
export type SqlContext = { kind: "tables"; schema?: string } | { kind: "columns"; of: TableRef[] } | { kind: "any"; from: TableRef[] };

type Tok = { t: "id"; v: string; quoted: boolean } | { t: "p"; v: string } | { t: "kw"; v: string };

const WORD = /[\p{L}\p{N}_$]/u;
// Words that are never a table alias.
const NOT_ALIAS = new Set(
  "where join on left right inner outer full cross natural group order limit offset set values using lateral union except intersect returning having window fetch for select from and or when then".split(" "),
);
const TABLE_AFTER = new Set(["from", "join", "update", "into", "table"]);

// Words of the statement, strings and comments dropped.
function tokens(s: string): Tok[] {
  const out: Tok[] = [];
  let i = 0;
  while (i < s.length) {
    const c = s[i];
    if (c === "-" && s[i + 1] === "-") {
      while (i < s.length && s[i] !== "\n") i++;
    } else if (c === "/" && s[i + 1] === "*") {
      const e = s.indexOf("*/", i + 2);
      i = e < 0 ? s.length : e + 2;
    } else if (c === "'") {
      let j = i + 1;
      while (j < s.length && !(s[j] === "'" && s[j + 1] !== "'")) j += s[j] === "'" ? 2 : 1;
      i = j + 1;
      out.push({ t: "kw", v: "''" });
    } else if (c === '"') {
      let j = i + 1;
      let v = "";
      while (j < s.length) {
        if (s[j] === '"' && s[j + 1] === '"') { v += '"'; j += 2; }
        else if (s[j] === '"') break;
        else v += s[j++];
      }
      out.push({ t: "id", v, quoted: true });
      i = j + 1;
    } else if (WORD.test(c)) {
      let j = i;
      while (j < s.length && WORD.test(s[j])) j++;
      out.push({ t: "id", v: s.slice(i, j), quoted: false });
      i = j;
    } else if (/\s/.test(c)) {
      i++;
    } else {
      out.push({ t: "p", v: c });
      i++;
    }
  }
  return out;
}

const word = (k: Tok | undefined) => (k?.t === "id" && !k.quoted ? k.v.toLowerCase() : null);
// Name as Postgres reads it: unquoted, folded to lowercase (ASCII letters
// only, as in UTF-8), then compared as is with the catalog.
const fold = (v: string) => v.replace(/[A-Z]+/g, (m) => m.toLowerCase());
const nameOf = (k: Tok & { t: "id" }) => (k.quoted ? k.v : fold(k.v));

function findTable(cat: DbCatalog, schema: string | null, name: string): TableRef | null {
  const schemas = schema === null ? cat.schemas : cat.schemas.filter((s) => s.name === schema);
  // Without a schema: public first (the catalog puts it first).
  for (const s of schemas) {
    const t = s.tables.find((x) => x.name === name);
    if (t) return { schema: s.name, table: t };
  }
  return null;
}

// Tables of the statement (FROM, JOIN, UPDATE, INTO), with their alias.
function sources(toks: Tok[], cat: DbCatalog): { ref: TableRef; alias: string | null }[] {
  const out: { ref: TableRef; alias: string | null }[] = [];
  for (let i = 0; i < toks.length; i++) {
    const w = word(toks[i]);
    if (w === null || !["from", "join", "update", "into"].includes(w)) continue;
    let j = i + 1;
    for (;;) {
      const a = toks[j];
      if (a?.t !== "id" || (!a.quoted && NOT_ALIAS.has(a.v.toLowerCase()))) break;
      let schema: string | null = null;
      let name = a;
      j++;
      if (toks[j]?.t === "p" && toks[j].v === "." && toks[j + 1]?.t === "id") {
        schema = nameOf(a);
        name = toks[j + 1] as Tok & { t: "id" };
        j += 2;
      }
      let alias: string | null = null;
      if (word(toks[j]) === "as") j++;
      const al = toks[j];
      if (al?.t === "id" && (al.quoted || !NOT_ALIAS.has(al.v.toLowerCase()))) {
        alias = nameOf(al);
        j++;
      }
      const ref = findTable(cat, schema, nameOf(name));
      if (ref) out.push({ ref, alias });
      // A "FROM a, b" list continues after the comma.
      if (w === "from" && toks[j]?.t === "p" && toks[j].v === ",") { j++; continue; }
      break;
    }
  }
  return out;
}

// The statement that contains pos: between the ";" before and the one after.
function statementAt(doc: string, pos: number): { text: string; start: number } {
  const start = doc.lastIndexOf(";", pos - 1) + 1;
  const end = doc.indexOf(";", pos);
  return { text: doc.slice(start, end < 0 ? doc.length : end), start };
}

export function contextAt(doc: string, pos: number, cat: DbCatalog): SqlContext {
  const st = statementAt(doc, pos);
  const before = doc.slice(st.start, pos).replace(/[\p{L}\p{N}_$]*$/u, "").replace(/"[^"]*$/, "");
  const toks = tokens(st.text);
  const head = tokens(before);
  const last = head[head.length - 1];
  const prev = head[head.length - 2];
  // "qualifier."
  if (last?.t === "p" && last.v === "." && prev?.t === "id") {
    const q = nameOf(prev);
    const src = sources(toks, cat);
    const byAlias = src.filter((s) => s.alias !== null && s.alias === q);
    if (byAlias.length) return { kind: "columns", of: [byAlias[0].ref] };
    const t = src.find((s) => s.ref.table.name === q) ?? null;
    if (t) return { kind: "columns", of: [t.ref] };
    const schema = cat.schemas.find((s) => s.name === q);
    if (schema) return { kind: "tables", schema: schema.name };
    const any = findTable(cat, null, q);
    return { kind: "columns", of: any ? [any] : [] };
  }
  const w = word(last);
  if (w !== null && TABLE_AFTER.has(w)) return { kind: "tables" };
  // "FROM a, |": one more table.
  if (last?.t === "p" && last.v === ",") {
    for (let i = head.length - 2; i >= 0; i--) {
      const k = word(head[i]);
      if (k === "from") return { kind: "tables" };
      if (k !== null && (NOT_ALIAS.has(k) || k === "select")) break;
      if (head[i].t === "p" && head[i].v === "(") break;
    }
  }
  const seen = new Set<DbCatalogTable>();
  const from: TableRef[] = [];
  for (const s of sources(toks, cat)) if (!seen.has(s.ref.table)) { seen.add(s.ref.table); from.push(s.ref); }
  return { kind: "any", from };
}

// Help line of a column: "table.column", and what the catalog says about it.
export function helpLine(table: string, col: DbCatalogColumn): string {
  const parts = [`${table}.${col.name}`];
  if (col.primaryKey) parts.push("primary key");
  if (!col.nullable) parts.push("not null");
  if (col.default !== null) parts.push(`default ${col.default}`);
  return parts.join(", ");
}

const KIND: Record<string, string> = { table: "table", view: "view", materialized_view: "materialized view", foreign_table: "foreign table", partitioned_table: "partitioned table" };

const tableLabel = (r: TableRef, qualified: boolean) => (qualified ? `${quoteIdent(r.schema)}.${quoteIdent(r.table.name)}` : quoteIdent(r.table.name));

function tableOptions(cat: DbCatalog, schema?: string): Completion[] {
  const out: Completion[] = [];
  for (const s of cat.schemas) {
    if (schema !== undefined && s.name !== schema) continue;
    for (const t of s.tables) {
      const qualified = schema === undefined && s.name !== "public";
      out.push({
        label: tableLabel({ schema: s.name, table: t }, qualified),
        type: "class",
        detail: KIND[t.kind] ?? t.kind,
        info: t.rowsEstimate >= 0 ? `${s.name}.${t.name}, ~${formatInt(t.rowsEstimate)} ${t.rowsEstimate === 1 ? "row" : "rows"} estimated` : `${s.name}.${t.name}`,
      });
    }
  }
  return out;
}

function columnOptions(refs: TableRef[], boost: number): Completion[] {
  const out: Completion[] = [];
  const seen = new Set<string>();
  for (const r of refs) {
    for (const c of r.table.columns) {
      const label = quoteIdent(c.name);
      if (seen.has(label)) continue;
      seen.add(label);
      out.push({ label, type: "property", detail: compactType(c.type), info: helpLine(r.table.name, c), boost });
    }
  }
  return out;
}

const keywords = keywordCompletionSource(PostgreSQL, true);

export function sqlCompletion(getCat: () => DbCatalog | null): CompletionSource {
  return (ctx: CompletionContext) => {
    const m = ctx.matchBefore(/"?[\p{L}\p{N}_$]*/u);
    const from = m ? m.from : ctx.pos;
    const doc = ctx.state.doc.toString();
    const afterDot = doc[from - 1] === ".";
    if (from === ctx.pos && !ctx.explicit && !afterDot) return null;
    const kw = () => {
      const r = keywords(ctx) as CompletionResult | null;
      return r ? r.options.map((o) => ({ ...o, boost: -10 })) : [];
    };
    const cat = getCat();
    if (!cat) return afterDot ? null : { from, options: kw(), validFor: /^"?[\p{L}\p{N}_$]*$/u };
    const c = contextAt(doc, ctx.pos, cat);
    let options: Completion[];
    if (c.kind === "tables") options = tableOptions(cat, c.schema);
    else if (c.kind === "columns") options = columnOptions(c.of, 0);
    else options = [...columnOptions(c.from, 50), ...kw()];
    if (options.length === 0) return null;
    return { from, options, validFor: /^"?[\p{L}\p{N}_$]*$/u };
  };
}
