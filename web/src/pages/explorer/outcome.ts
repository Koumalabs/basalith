// What a run changed, read from the commands Postgres returns
// ("INSERT", "CREATE TABLE"...), for the editor status bar.
import type { DbRunResult } from "../../api-types";
import { formatCount } from "./cells";

// Commands that do not write data: session settings, transaction, cursors.
// SELECT, EXPLAIN (ANALYZE executes), FETCH are not in it: a SELECT can write
// (nextval, function, WITH ... DELETE), so we do not claim "no write" for it.
const QUIET = new Set([
  "SHOW", "BEGIN", "START TRANSACTION", "COMMIT", "SET", "RESET", "SAVEPOINT", "RELEASE",
  "MOVE", "DECLARE CURSOR", "CLOSE CURSOR", "CLOSE CURSOR ALL", "PREPARE", "DEALLOCATE", "DEALLOCATE ALL",
  "DISCARD ALL", "DISCARD PLANS", "DISCARD SEQUENCES", "DISCARD TEMP", "LISTEN", "UNLISTEN", "SET CONSTRAINTS", "ROLLBACK",
]);
// Possible reads: no declared write, but nothing guarantees they do not write.
const READS = new Set(["SELECT", "EXPLAIN", "FETCH", "TABLE", "VALUES"]);
// Prepared transactions: committed or not elsewhere, the outcome cannot be read here.
const UNSURE = new Set(["PREPARE TRANSACTION", "COMMIT PREPARED", "ROLLBACK PREPARED"]);
export const uncertain = "possible changes, see the statements";

type Noun = { one: string; many: string };
const n = (one: string, many = `${one}s`): Noun => ({ one, many });
const NOUNS: Record<string, Noun> = {
  TABLE: n("table"),
  VIEW: n("view"),
  "MATERIALIZED VIEW": n("materialized view"),
  "FOREIGN TABLE": n("foreign table"),
  INDEX: n("index", "indexes"),
  SCHEMA: n("schema"),
  TYPE: n("type"),
  DOMAIN: n("domain"),
  FUNCTION: n("function"),
  PROCEDURE: n("procedure"),
  ROUTINE: n("routine"),
  TRIGGER: n("trigger"),
  "EVENT TRIGGER": n("event trigger"),
  EXTENSION: n("extension"),
  SEQUENCE: n("sequence"),
  ROLE: n("role"),
  USER: n("role"),
  GROUP: n("role"),
  RULE: n("rewrite rule"),
  POLICY: n("access policy", "access policies"),
  AGGREGATE: n("aggregate"),
  OPERATOR: n("operator"),
  "OPERATOR CLASS": n("operator class", "operator classes"),
  "OPERATOR FAMILY": n("operator family", "operator families"),
  CAST: n("cast"),
  CONVERSION: n("encoding conversion"),
  COLLATION: n("collation"),
  STATISTICS: n("extended statistics", "extended statistics"),
  PUBLICATION: n("publication"),
  SUBSCRIPTION: n("subscription"),
  SERVER: n("foreign server"),
  "FOREIGN DATA WRAPPER": n("foreign data wrapper"),
  "USER MAPPING": n("user mapping"),
  LANGUAGE: n("language"),
  TABLESPACE: n("tablespace"),
  DATABASE: n("database"),
  "ACCESS METHOD": n("access method"),
  "TEXT SEARCH CONFIGURATION": n("text search configuration"),
  "TEXT SEARCH DICTIONARY": n("text search dictionary", "text search dictionaries"),
  "DEFAULT PRIVILEGES": n("default privileges", "default privileges"),
};
// An object with no known name: "object created".
const OBJECT = n("object");
const ROWS: Record<string, string> = {
  INSERT: "inserted",
  UPDATE: "updated",
  DELETE: "deleted",
  MERGE: "merged",
  COPY: "copied",
};
const VERB: Record<string, string> = { CREATE: "created", DROP: "dropped", ALTER: "altered" };

// What Postgres records (simple protocol, connection closed at the end):
// a COMMIT commits the current transaction, implicit or not, a ROLLBACK
// cancels it; a BEGIN pulls into the transaction what precedes it since
// the last COMMIT or ROLLBACK; a transaction still open at the end is rolled back
// on close. The tag of ROLLBACK TO SAVEPOINT is "ROLLBACK": after a
// SAVEPOINT, a ROLLBACK makes the outcome uncertain.
export function changeOf(run: DbRunResult): string | null {
  if (run.error || run.results.length === 0) return null;
  type Item = { key: string; count: number; say: (k: number) => string };
  const done: Item[] = [];
  let cur: Item[] = [];
  let open = false;
  let savepoint = false;
  let cancelled = false;
  let quiet = true;
  const add = (key: string, count: number, say: (k: number) => string) => cur.push({ key, count, say });
  for (const r of run.results) {
    const c = r.command.toUpperCase();
    if (UNSURE.has(c)) return uncertain;
    if (c === "BEGIN" || c === "START TRANSACTION") { open = true; continue; }
    if (c === "SAVEPOINT") { savepoint = true; continue; }
    if (c === "COMMIT") { done.push(...cur); cur = []; open = false; savepoint = false; continue; }
    if (c === "ROLLBACK") {
      if (savepoint) return uncertain;
      if (cur.length > 0) cancelled = true;
      cur = [];
      open = false;
      continue;
    }
    if (QUIET.has(c)) continue;
    if (READS.has(c) && (r.columns || c !== "SELECT")) { quiet = false; continue; }
    if (c === "SELECT") {
      // SELECT without columns: CREATE TABLE AS or SELECT INTO.
      add("CREATE TABLE", 1, (k) => `${k} ${k === 1 ? "table" : "tables"} created`);
      continue;
    }
    if (ROWS[c]) {
      const verb = ROWS[c];
      add(c, r.rowsAffected, (k) => `${formatCount(k)} ${k === 1 ? "row" : "rows"} ${verb}`);
      continue;
    }
    if (c === "TRUNCATE TABLE") { add(c, 1, (k) => `${k} ${k === 1 ? "table" : "tables"} truncated`); continue; }
    const m = /^(CREATE|DROP|ALTER) (.+)$/.exec(c);
    if (m) {
      const noun = NOUNS[m[2]] ?? OBJECT;
      const v = VERB[m[1]];
      add(noun === OBJECT ? `${m[1]} ?` : c, 1, (k) => (noun.one === noun.many ? `${noun.one} ${v}` : `${k} ${k === 1 ? noun.one : noun.many} ${v}`));
      continue;
    }
    add(c, 1, () => `${r.command} executed`);
  }
  if (!open) { done.push(...cur); cur = []; }
  const merged = new Map<string, Item>();
  for (const it of done) {
    const prev = merged.get(it.key);
    merged.set(it.key, prev ? { ...prev, count: prev.count + it.count } : { ...it });
  }
  const parts = [...merged.values()].map((it) => it.say(it.count));
  if (cancelled) parts.push(parts.length > 0 ? "other writes rolled back by ROLLBACK" : "writes rolled back by ROLLBACK");
  if (open) parts.push("transaction not committed: rolled back at the end");
  if (parts.length > 0) return parts.join(", ");
  return quiet ? "read-only, nothing changed" : "no writes declared";
}

// The statement shown first: the last one that returns rows, otherwise the
// last one that is not a transaction or session command, otherwise the last one.
export function shownIndex(run: DbRunResult): number {
  for (let i = run.results.length - 1; i >= 0; i--) if (run.results[i].columns) return i;
  for (let i = run.results.length - 1; i >= 0; i--) {
    const c = run.results[i].command.toUpperCase();
    if (!QUIET.has(c)) return i;
  }
  return run.results.length - 1;
}

const NUMERIC = /^(int2|int4|int8|smallint|integer|bigint|numeric|decimal|real|double precision|float4|float8|money|oid)(\(.*\))?$/;
export const isNumericType = (t: string) => NUMERIC.test(t);
