import { api, ApiError } from "../../api";
import type { DbRunResult } from "../../api-types";

// Reading rows cuts each cell at 10 KB. To take a whole row back
// (duplicate, open), we re-read it by its key with the SQL editor
// (POST /db/query), which does not cut cells.
// The editor keeps the project's search_path, which its role chooses: an
// "=" operator or a text type shadowed in public would run the
// project's code. So the batch first pins search_path to the catalog, as the
// server does for its own reads (catalogSearchPath, conn.go);
// the editor's connection is disposable, the SET does not outlive the call.
const PIN = "SET search_path = pg_catalog, pg_temp";

const ident = (n: string) => `"${n.replace(/"/g, '""')}"`;
// E'...': safe whether standard_conforming_strings is on or off.
const literal = (v: string) => `E'${v.replace(/\\/g, "\\\\").replace(/'/g, "''")}'`;

export function rowSQL(schema: string, table: string, columns: string[], key: Record<string, string>): string {
  const cols = columns.map((c) => `CAST(${ident(c)} AS text)`).join(", ");
  const where = Object.entries(key).map(([k, v]) => `${ident(k)} = ${literal(v)}`).join(" AND ");
  return `${PIN}; SELECT ${cols} FROM ${ident(schema)}.${ident(table)} WHERE ${where} LIMIT 2`;
}

export async function readFullRow(project: string, schema: string, table: string, columns: string[], key: Record<string, string>): Promise<(string | null)[]> {
  const res = await api.post<DbRunResult>(`/api/v1/projects/${encodeURIComponent(project)}/db/query`, { sql: rowSQL(schema, table, columns, key) });
  if (res.error) throw new ApiError(400, "database_error", res.error.message);
  // One result per statement: [0] is the SET's, [1] the SELECT's.
  const [pin, r] = res.results;
  if (res.results.length !== 2 || pin.command !== "SET" || r.command !== "SELECT") {
    throw new ApiError(500, "internal", "Could not read the row: unexpected response from the SQL editor.");
  }
  const rows = r.rows ?? [];
  if (r.truncated || res.truncated) throw new ApiError(413, "too_large", "Row too large to read in full. Take it up in the SQL editor.");
  if (rows.length !== 1) throw new ApiError(409, "row_gone", "This row no longer exists: refresh the grid.");
  return rows[0];
}
