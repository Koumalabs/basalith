// What crosses the boundary of a database's worker (db.ts and pg.worker.ts):
// calls, replies, and the errors as their fields. Imports nothing, so that the
// worker bundle does not pull the main thread's modules.
export type WorkerCall = { id: number; op: "query" | "exec" | "batch" | "close"; args: unknown[] };
export type WorkerReply = { id: number; ok: true; value: unknown } | { id: number; ok: false; error: SerializedError };
// A PGlite error (DatabaseError) crosses the worker boundary as its fields.
export type SerializedError = { name: string; message: string; fields: Record<string, string | number | undefined> };

export function serializeError(e: unknown): SerializedError {
  if (!(e instanceof Error)) return { name: "Error", message: String(e), fields: {} };
  const fields: SerializedError["fields"] = {};
  for (const [k, v] of Object.entries(e)) {
    if (typeof v === "string" || typeof v === "number" || v === undefined) fields[k] = v;
  }
  return { name: e.name, message: e.message, fields };
}

export function revive(s: SerializedError): Error {
  const e = new Error(s.message);
  e.name = s.name;
  return Object.assign(e, s.fields);
}
