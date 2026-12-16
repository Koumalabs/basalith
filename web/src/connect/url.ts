const MASK = "••••••••";

export function maskUrl(url: string): string {
  let pw = "";
  try {
    pw = new URL(url).password;
  } catch {
    /* Unreadable URL: fall back to the regular expression */
  }
  if (pw && url.includes(`:${pw}@`)) return url.replace(`:${pw}@`, `:${MASK}@`);
  return url.replace(/^([a-z][a-z0-9+.-]*:\/\/[^:/@]*:)[^@]*(@)/i, `$1${MASK}$2`);
}

export type UrlPart = {
  kind: "scheme" | "user" | "pw" | "host" | "port" | "db" | "query" | "sep";
  text: string;
};

const URL_RE = /^([a-z][a-z0-9+.-]*)(:\/\/)([^:/@]*)(?:(:)([^@]*))?(@)([^:/?]*)(?:(:)(\d*))?(?:(\/)([^?]*))?(?:(\?)(.*))?$/i;

// Splits a URL into colorable pieces. Concatenation gives the URL back
// (masked if `mask`). Unreadable URL: a single "sep" piece.
export function urlParts(url: string, mask: boolean): UrlPart[] {
  const text = mask ? maskUrl(url) : url;
  const m = URL_RE.exec(text);
  if (!m) return [{ kind: "sep", text }];
  const kinds: UrlPart["kind"][] = [
    "scheme", "sep", "user", "sep", "pw", "sep", "host", "sep", "port", "sep", "db", "sep", "query",
  ];
  const parts: UrlPart[] = [];
  kinds.forEach((kind, i) => {
    const t = m[i + 1];
    if (t) parts.push({ kind, text: t });
  });
  return parts;
}

function read(url: string) {
  const m = URL_RE.exec(url);
  const query = new URLSearchParams(m?.[13] ?? "");
  return {
    user: m?.[3] ?? "",
    host: m?.[7] ?? "",
    port: m?.[9] ?? "",
    db: m?.[11] ?? "",
    sslmode: query.get("sslmode") ?? "",
  };
}

// With sslmode=verify-full, libpq (psql, pg_dump) verifies against
// ~/.postgresql/root.crt and fails when it is missing, unless
// sslrootcert=system (libpq 16 or later). For libpq commands only: node-postgres
// would read "system" as a file name. Mirror of engine.libpqURL.
export function libpqRoot(sslmode: string): string {
  return sslmode === "verify-full" ? "&sslrootcert=system" : "";
}

// Flat connection parameters, for clients that do not take a URL.
// `psql` never contains the password.
export function connParams(databaseUrl: string, directUrl: string) {
  const a = read(databaseUrl);
  const d = read(directUrl);
  return {
    host: a.host,
    port: a.port,
    db: a.db,
    migrateDb: d.db,
    user: a.user,
    sslmode: a.sslmode,
    psql: `psql "postgresql://${a.user}@${a.host}:${a.port}/${a.db}?sslmode=${a.sslmode}${libpqRoot(a.sslmode)}"`,
  };
}
