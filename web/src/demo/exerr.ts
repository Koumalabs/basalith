// Errors of the demo explorer, already translated into the HTTP answer of
// internal/api/explorer.go (explorerError): status, code and message.

export class ExplorerError extends Error {
  readonly status: number;
  readonly code: string;
  // SQLSTATE of the Postgres error behind it, "" otherwise.
  readonly sqlstate: string;
  constructor(status: number, code: string, message: string, sqlstate = "") {
    super(message);
    this.status = status;
    this.code = code;
    this.sqlstate = sqlstate;
  }
}

// SQLSTATE of a PGlite error (DatabaseError), "" for anything else.
export function sqlState(err: unknown): string {
  if (typeof err === "object" && err !== null && "severity" in err && "code" in err) {
    const code = (err as { code: unknown }).code;
    return typeof code === "string" ? code : "";
  }
  return "";
}

// explorer.ErrNotFound with its detail: 404 not_found.
export function notFound(detail: string): ExplorerError {
  return new ExplorerError(404, "not_found", `schema or table not found: ${detail}`);
}

// explorer.ErrBadQuery: 400 bad_request, the message without "invalid
// query: " (a violated constraint, SQLSTATE 23..., is a 409 instead).
export function badQuery(message: string, sqlstate = ""): ExplorerError {
  if (sqlstate.startsWith("23")) return new ExplorerError(409, "constraint_violation", message, sqlstate);
  return new ExplorerError(400, "bad_request", message, sqlstate);
}

// A Postgres failure (explorer.Failure) whose message holds no Postgres text:
// 23... conflict, 57014 timeout, 42501 forbidden, otherwise database_error.
export function failure(sqlstate: string, message: string): ExplorerError {
  if (sqlstate.startsWith("23")) return new ExplorerError(409, "constraint_violation", message, sqlstate);
  if (sqlstate === "57014") return new ExplorerError(504, "timeout", message, sqlstate);
  if (sqlstate === "42501") return new ExplorerError(403, "forbidden", message, sqlstate);
  return new ExplorerError(500, "database_error", message, sqlstate);
}

// catalogFailure: a Postgres error of a catalog read, without its text.
export function catalogFailure(err: unknown): unknown {
  const code = sqlState(err);
  if (!code) return err;
  switch (code) {
    case "57014":
      return failure(code, "reading the catalog: the read timed out, try again");
    case "42501":
      return failure(code, "reading the catalog: insufficient rights, check the rights of the project's role");
    default:
      return failure(code, `reading the catalog: SQL error ${code}, try again; if it persists, check the server logs`);
  }
}

// readFailure: a Postgres error of a rows read, without its text (it may
// quote a cell or a filter value). Anything else stays as it is: the router
// answers 500 internal, as the Go does for an error without SQLSTATE.
export function readFailure(err: unknown): unknown {
  const code = sqlState(err);
  switch (code) {
    case "":
      return err;
    case "57014":
      return failure(code, "reading rows: the read timed out, add a filter or reduce the page");
    case "42501":
      return failure(code, "reading rows: insufficient rights on this table, check the rights of the project's role");
    default:
      return failure(code, `reading rows: SQL error ${code}, try again; if it persists, check the server logs`);
  }
}

// Go's %q for a name: double quotes, escapes as JSON writes them.
export const q = (s: string) => JSON.stringify(s);
