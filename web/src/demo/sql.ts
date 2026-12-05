// The SQL editor of the demo (POST .../db/query), ported from
// internal/explorer/sql.go: the text runs with the simple protocol, as one
// message (several statements, one implicit transaction unless the text opens
// its own), one result per statement, the same caps (1,000 rows or 5 MB per
// result, 100 results and 10 MB in all, 16 bytes counted per cell), the
// command without its counters, the column types named by format_type, and a
// Postgres error returned in the result with its SQLSTATE, detail, hint and
// position (line and column), never as an HTTP error.
//
// PGlite's output is read as a stream of protocol messages and parsed here,
// so that rows beyond the caps are dropped as they come, as the Go does with
// pgx, instead of being kept in memory first.
import type { DbRunResult, DbSqlError } from "../api-types";
import { badQuery } from "./exerr";
import type { Db } from "./pg";
import { CELL_OVERHEAD, MAX_RESULT_BYTES } from "./rows";

export const MAX_SQL_BYTES = 200 * 1024;
export const MAX_RESULT_ROWS = 1000;
export const MAX_RESULTS = 100;
export const MAX_TOTAL_BYTES = 10 << 20;
// defaultEditorTimeout of sql.go, for the message of a stopped COPY FROM STDIN.
const EDITOR_TIMEOUT_S = 30;

type Result = DbRunResult["results"][number];

const enc = new TextEncoder();
const dec = new TextDecoder();

// checkText: the refusals of Run before any connection.
export function checkText(sql: string): void {
  if (enc.encode(sql).length > MAX_SQL_BYTES) throw badQuery(`the text is over ${MAX_SQL_BYTES / 1024} KB, split it into several runs`);
  if (sql.trim() === "") throw badQuery("write a query before running");
  if (sql.includes("\0")) throw badQuery("the text contains a null character, remove it");
}

// The Query message of the simple protocol.
function queryMessage(sql: string): Uint8Array {
  const body = enc.encode(sql);
  const m = new Uint8Array(body.length + 6);
  m[0] = 0x51; // 'Q'
  new DataView(m.buffer).setInt32(1, body.length + 5);
  m.set(body, 5);
  return m;
}

// commandName removes the counters from the tag: "INSERT 0 3" gives "INSERT".
export function commandName(tag: string): string {
  const words = tag.trim().split(/\s+/).filter((w) => w !== "");
  while (words.length > 1 && /^[0-9]+$/.test(words[words.length - 1])) words.pop();
  return words.join(" ");
}

// rowsAffected: pgconn.CommandTag.RowsAffected, the number at the end of the tag.
function rowsAffected(tag: string): number {
  const m = /(?:^|\s)([0-9]+)$/.exec(tag.trim());
  return m ? Number(m[1]) : 0;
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

// --- Protocol reading -------------------------------------------------------------

class Reader {
  private buf = new Uint8Array(0);
  constructor(private readonly onMessage: (type: number, body: Uint8Array) => void) {}
  push(chunk: Uint8Array): void {
    let data = chunk;
    if (this.buf.length > 0) {
      data = new Uint8Array(this.buf.length + chunk.length);
      data.set(this.buf);
      data.set(chunk, this.buf.length);
    }
    let i = 0;
    while (data.length - i >= 5) {
      const len = new DataView(data.buffer, data.byteOffset + i + 1, 4).getInt32(0);
      if (data.length - i < 1 + len) break;
      this.onMessage(data[i], data.subarray(i + 5, i + 1 + len));
      i += 1 + len;
    }
    this.buf = data.slice(i);
  }
}

function cstring(b: Uint8Array, at: number): [string, number] {
  let end = at;
  while (end < b.length && b[end] !== 0) end++;
  return [dec.decode(b.subarray(at, end)), end + 1];
}

type Fields = { names: string[]; oids: number[] };

function rowDescription(b: Uint8Array): Fields {
  const v = new DataView(b.buffer, b.byteOffset, b.length);
  const n = v.getInt16(0);
  let at = 2;
  const out: Fields = { names: [], oids: [] };
  for (let i = 0; i < n; i++) {
    const [name, next] = cstring(b, at);
    out.names.push(name);
    out.oids.push(v.getUint32(next + 6));
    at = next + 18;
  }
  return out;
}

// dataRow: the raw cells (null for NULL), without decoding them.
function dataRow(b: Uint8Array): (Uint8Array | null)[] {
  const v = new DataView(b.buffer, b.byteOffset, b.length);
  const n = v.getInt16(0);
  let at = 2;
  const cells: (Uint8Array | null)[] = [];
  for (let i = 0; i < n; i++) {
    const len = v.getInt32(at);
    at += 4;
    if (len < 0) cells.push(null);
    else {
      cells.push(b.subarray(at, at + len));
      at += len;
    }
  }
  return cells;
}

type PgError = { code: string; message: string; detail: string; hint: string; position: number };

function errorResponse(b: Uint8Array): PgError {
  const e: PgError = { code: "", message: "", detail: "", hint: "", position: 0 };
  let at = 0;
  while (at < b.length && b[at] !== 0) {
    const field = String.fromCharCode(b[at]);
    const [value, next] = cstring(b, at + 1);
    at = next;
    if (field === "C") e.code = value;
    else if (field === "M") e.message = value;
    else if (field === "D") e.detail = value;
    else if (field === "H") e.hint = value;
    else if (field === "P") e.position = Number(value) || 0;
  }
  return e;
}

// --- Run ----------------------------------------------------------------------------

// The batch of execBatch: results, their column types (OIDs) and the error.
type Batch = { out: DbRunResult; oids: number[][]; error: PgError | null };

async function execBatch(db: Db, sql: string): Promise<Batch> {
  const out: DbRunResult = { results: [], error: null, elapsedMs: 0, truncated: false };
  const oids: number[][] = [];
  let error: PgError | null = null;
  let totalBytes = 0;
  // The result being read: null between two statements.
  let cur: { res: Result; ids: number[]; size: number; dropped: boolean } | null = null;

  const reader = new Reader((type, body) => {
    if (error) return; // after an error, only ReadyForQuery is left
    switch (type) {
      case 0x54: { // 'T' RowDescription
        const f = rowDescription(body);
        cur = {
          res: { command: "", rowsAffected: 0, columns: f.names.map((name) => ({ name, type: "" })), rows: [], truncated: false },
          ids: f.oids, size: 0, dropped: out.results.length >= MAX_RESULTS,
        };
        break;
      }
      case 0x44: { // 'D' DataRow
        if (!cur || cur.dropped || cur.res.truncated) return; // drained: the following statements must run
        const cells = dataRow(body);
        let rowSize = 0;
        for (const c of cells) rowSize += (c?.length ?? 0) + CELL_OVERHEAD;
        if (cur.res.rows!.length >= MAX_RESULT_ROWS || cur.size + rowSize > MAX_RESULT_BYTES || totalBytes + rowSize > MAX_TOTAL_BYTES) {
          cur.res.truncated = true;
          out.truncated = true;
          return;
        }
        cur.size += rowSize;
        totalBytes += rowSize;
        cur.res.rows!.push(cells.map((c) => (c === null ? null : dec.decode(c))));
        break;
      }
      case 0x43: { // 'C' CommandComplete
        const [tag] = cstring(body, 0);
        const c = cur ?? { res: { command: "", rowsAffected: 0, columns: [], rows: [], truncated: false }, ids: [], size: 0, dropped: out.results.length >= MAX_RESULTS };
        cur = null;
        if (c.dropped) {
          out.truncated = true;
          return;
        }
        c.res.command = commandName(tag);
        c.res.rowsAffected = rowsAffected(tag);
        out.results.push(c.res);
        oids.push(c.ids);
        break;
      }
      case 0x45: // 'E' ErrorResponse: the result being read is not kept
        error = errorResponse(body);
        cur = null;
        break;
      // EmptyQueryResponse, notices, parameter status, notifications, COPY TO
      // STDOUT data and ReadyForQuery add no result, as with pgx.
    }
  });
  await db.execProtocolRawStream(queryMessage(sql), { onRawData: (d) => reader.push(d) });
  return { out, oids, error };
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
    // Not the editor's deadline (the demo has none): a statement_timeout set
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
export async function runSQL(db: Db, sql: string): Promise<DbRunResult> {
  const start = performance.now();
  if (copiesFromStdin(sql)) {
    return {
      results: [], truncated: false, elapsedMs: Math.floor(performance.now() - start),
      error: { message: `The query ran over ${EDITOR_TIMEOUT_S} s and was stopped. Add a LIMIT or an index.`, code: "57014" },
    };
  }
  let batch: Batch;
  try {
    batch = await execBatch(db, sql);
  } catch (err) {
    throw new LostDatabase(`running the text: connection lost, try again: ${String(err)}`);
  }
  const { out, oids, error } = batch;
  await resolveTypes(db, out.results, oids);
  if (error) out.error = sqlError(error, sql);
  out.elapsedMs = Math.floor(performance.now() - start);
  return out;
}
