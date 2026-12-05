// The SQL editor of the demo (POST .../db/query), ported from
// internal/explorer/sql.go: the text runs with the simple protocol, as one
// message (several statements, one implicit transaction unless the text opens
// its own), one result per statement, the same caps (1,000 rows or 5 MB per
// result, 100 results and 10 MB in all, 16 bytes counted per cell), the
// command without its counters, the column types named by format_type, and a
// Postgres error returned in the result with its SQLSTATE, detail, hint and
// position (line and column), never as an HTTP error. The protocol part runs
// next to the database (batch.ts); the 30 s timeout of the editor and its
// Stop button end the database's worker (pg.ts).
import type { DbRunResult, DbSqlError } from "../api-types";
import type { Batch, PgError } from "./batch";
import { DbStopped } from "./db";
import { badQuery } from "./exerr";
import type { Db } from "./pg";

export { commandName } from "./batch";
export const MAX_SQL_BYTES = 200 * 1024;
// defaultEditorTimeout of sql.go, and the texts of stopError.
export const EDITOR_TIMEOUT_MS = 30_000;
const msgTimeout = `The query ran over ${EDITOR_TIMEOUT_MS / 1000} s and was stopped. Add a LIMIT or an index.`;
const msgCancelled = "Query stopped.";

type Result = DbRunResult["results"][number];

const enc = new TextEncoder();

// checkText: the refusals of Run before any connection.
export function checkText(sql: string): void {
  if (enc.encode(sql).length > MAX_SQL_BYTES) throw badQuery(`the text is over ${MAX_SQL_BYTES / 1024} KB, split it into several runs`);
  if (sql.trim() === "") throw badQuery("write a query before running");
  if (sql.includes("\0")) throw badQuery("the text contains a null character, remove it");
}

// lineColumn converts a 1-based position in characters into line and column.
export function lineColumn(sql: string, pos: number): { line: number; column: number } {
  let line = 1;
  let column = 1;
  let n = 1;
  for (const ch of sql) {
    if (n >= pos) break;
    if (ch === "\n") {
      line++;
      column = 1;
    } else column++;
    n++;
  }
  return { line, column };
}

// --- COPY FROM STDIN ------------------------------------------------------------
//
// On a real server, COPY ... FROM STDIN waits for data the editor never sends,
// until the editor's timeout stops it. PGlite has no client to wait for: it
// stops the whole database. The text is looked at before running (strings,
// quoted names and comments put aside) and answered as the real editor
// would end, without running anything.
function withoutLiterals(sql: string): string {
  return sql.replace(/'(?:[^']|'')*'|"(?:[^"]|"")*"|--[^\n]*|\/\*[\s\S]*?\*\/|(\$[A-Za-z_0-9]*\$)[\s\S]*?\1/g, " ");
}
export function copiesFromStdin(sql: string): boolean {
  return /\bcopy\b[^;]*\bfrom\s+stdin\b/i.test(withoutLiterals(sql));
}

// --- SET SESSION AUTHORIZATION --------------------------------------------------
//
// On a real server the editor's session belongs to a role without
// superuser rights: SET SESSION AUTHORIZATION to any other role is refused.
// PGlite's session is always authenticated as its superuser, which may: the
// text is looked at before running (comments put aside, strings kept, since
// set_config and EXECUTE take them) and answered with Postgres' refusal. A
// statement built at run time still gets through; it lasts until the end of
// the request (pg.ts withDatabase puts the session back).
function withoutComments(sql: string): string {
  return sql.replace(/('(?:[^']|'')*'|"(?:[^"]|"")*"|(\$[A-Za-z_0-9]*\$)[\s\S]*?\2)|--[^\n]*|\/\*[\s\S]*?\*\//g, (_m, kept: string | undefined) => kept ?? " ");
}
const roleName = (raw: string) =>
  raw.startsWith('"') ? raw.slice(1, -1).replaceAll('""', '"') : raw.startsWith("'") ? raw.slice(1, -1).replaceAll("''", "'") : raw.toLowerCase();

// The role a text asks SET SESSION AUTHORIZATION for (DEFAULT and RESET,
// which stay on the session's role, excepted), or null.
export function sessionAuthorizationTarget(sql: string): string | null {
  const text = withoutComments(sql);
  const set = /\bset\s+(?:session\s+|local\s+)?session(?:\s+|_)authorization\s*(?:=|\bto\b)?\s*("(?:[^"]|"")*"|'(?:[^']|'')*'|[^\s;'"]+)/i.exec(text);
  if (set && roleName(set[1]).toLowerCase() !== "default") return roleName(set[1]);
  const conf = /\bset_config\s*\(\s*'session_authorization'\s*,\s*'((?:[^']|'')*)'/i.exec(text);
  if (conf) return conf[1].replaceAll("''", "'");
  return null;
}

// resolveTypes names each column's type with format_type; if the query fails
// (the text left its transaction in error), the types stay "oid N".
async function resolveTypes(db: Db, results: Result[], oids: number[][]): Promise<void> {
  const want = [...new Set(oids.flat())];
  const names = new Map<number, string>();
  if (want.length > 0) {
    try {
      const r = await db.query<[number, string]>(
        `SELECT t::pg_catalog.oid::pg_catalog.int8, pg_catalog.format_type(t, NULL)
FROM pg_catalog.unnest($1::pg_catalog.oid[]) AS t`, [want], { rowMode: "array" });
      for (const [id, name] of r.rows) names.set(Number(id), name);
    } catch {
      // types left as "oid N"
    }
  }
  oids.forEach((ids, i) => ids.forEach((id, j) => {
    results[i].columns![j].type = names.get(id) || `oid ${id}`;
  }));
}

function sqlError(e: PgError, sql: string): DbSqlError {
  const se: DbSqlError = { message: e.message, code: e.code };
  if (e.detail) se.detail = e.detail;
  if (e.hint) se.hint = e.hint;
  if (e.code === "57014") {
    // Not the editor's deadline (that one ends the worker): a statement_timeout set
    // in the text, or a cancellation from elsewhere.
    se.message = "Postgres stopped the query (statement_timeout set in the text, or external cancellation).";
    delete se.detail;
    delete se.hint;
  }
  if (e.position > 0) {
    se.position = e.position;
    const { line, column } = lineColumn(sql, e.position);
    se.line = line;
    se.column = column;
  }
  return se;
}

// The database crashed under the text (PGlite stopped): the Go "connection
// lost", a 500 for the client; the caller forgets the database.
export class LostDatabase extends Error {}

// runSQL: Explorer.Run once the text is checked (checkText), on the database
// given to the request. The session is put back by withDatabase afterwards
// (the editor's connection is disposable in the Go).
//
// signal: the client's request (the editor's Stop aborts it). PGlite cannot
// cancel a statement: on Stop or after the editor's timeout, the database's
// worker is ended (db.ts) and pg.ts opens it again from its seed on the next
// request. The answer is the Go's stopError, without the results before the
// stop (they were in the ended worker).
export async function runSQL(db: Db, sql: string, signal?: AbortSignal): Promise<DbRunResult> {
  const start = performance.now();
  const stopped = (message: string): DbRunResult => ({
    results: [], truncated: false, elapsedMs: Math.floor(performance.now() - start), error: { message, code: "57014" },
  });
  if (copiesFromStdin(sql)) return stopped(msgTimeout);
  const role = sessionAuthorizationTarget(sql);
  if (role !== null) {
    return {
      results: [], truncated: false, elapsedMs: Math.floor(performance.now() - start),
      error: { message: `permission denied to set session authorization "${role}"`, code: "42501" },
    };
  }
  let batch: Batch;
  try {
    batch = await db.batch(sql, { signal, timeoutMs: EDITOR_TIMEOUT_MS });
  } catch (err) {
    if (err instanceof DbStopped) return stopped(err.reason === "timeout" ? msgTimeout : msgCancelled);
    throw new LostDatabase(`running the text: connection lost, try again: ${String(err)}`);
  }
  const { out, oids, error } = batch;
  await resolveTypes(db, out.results, oids);
  if (error) out.error = sqlError(error, sql);
  out.elapsedMs = Math.floor(performance.now() - start);
  return out;
}
