// The editor's run of a text (POST .../db/query), at the protocol level: the
// text is sent as one simple-protocol Query message and PGlite's output is
// read as a stream of protocol messages, parsed here, so that rows beyond the
// caps of sql.go are dropped as they come (as the Go does with pgx) instead
// of being kept in memory first. Runs where the database runs: in the
// database's worker in the browser (pg.worker.ts), in process in the tests.
// Imports nothing but types, so that the worker bundle stays PGlite and this.
import type { PGlite } from "@electric-sql/pglite";
import type { DbRunResult } from "../api-types";

// sql.go: each result of the editor (and a grid page) stops at 5 MB.
export const MAX_RESULT_BYTES = 5 << 20;
// sql.go: fixed cost of a cell, NULL included.
export const CELL_OVERHEAD = 16;
export const MAX_RESULT_ROWS = 1000;
export const MAX_RESULTS = 100;
export const MAX_TOTAL_BYTES = 10 << 20;

type Result = DbRunResult["results"][number];

const enc = new TextEncoder();
const dec = new TextDecoder();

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

export type PgError = { code: string; message: string; detail: string; hint: string; position: number };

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
export type Batch = { out: DbRunResult; oids: number[][]; error: PgError | null };

export async function execBatch(db: PGlite, sql: string): Promise<Batch> {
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
