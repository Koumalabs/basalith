# What each Postgres client needs against a self-signed PgBouncer

Measured 2026-12-04 on macOS (Darwin, arm64), Node v24.14.1, psql and pg_dump 18.3
(libpq), PostgreSQL 18.7 and PgBouncer 1.24 in Docker (`stack.sh up`), PgBouncer
with `client_tls_sslmode = require` and a certificate made by
`openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -days 3650
-subj /CN=basalith -addext subjectAltName=IP:127.0.0.1`.
`DATABASE_URL` = database `app` (transaction pool); `DIRECT_URL` = alias
`app_migrate` (session pool). Both on `127.0.0.1:26432`, role `app`.

Versions (latest within the named majors, exact):

| client | version |
|---|---|
| psql, pg_dump (libpq) | 18.3 |
| pg (node-postgres) | 8.23.1 (pg-connection-string treats `require` as `verify-full`) |
| postgres (postgres.js) | 4.2.0 |
| Prisma 6 (`prisma`, `@prisma/client`) | 6.19.3 |
| Prisma 7 (`prisma`, `@prisma/client`, `@prisma/adapter-pg`) | 7.10.1 (adapter on pg 8.23.1) |
| drizzle-kit / drizzle-orm | 0.31.11 / 0.45.4 (drizzle-kit uses the `pg` driver, 8.23.1) |

What each cell does: psql `select current_database()`; pg_dump `-s`; pg and postgres.js
`select current_database()`; Prisma 7 `migrate deploy` through `prisma.config.ts`
(`DIRECT_URL`) then `create` + `$queryRaw` through `@prisma/adapter-pg`
(`DATABASE_URL`); Prisma 6 `migrate deploy` with `directUrl` then `create` +
`$queryRaw` with `url`; Drizzle `drizzle-kit migrate` (`DIRECT_URL`) then
an insert + select through drizzle-orm/node-postgres (`DATABASE_URL`).
For each cell the database is reset first. A migrate cell is a migration on
the `app_migrate` URL; a query cell is on the `app` URL.

## Recommended query string

Each value below is an OK cell in the matrix, on both URLs of the tool.

| tool | `DATABASE_URL` | `DIRECT_URL` |
|---|---|---|
| psql, pg_dump (libpq) | `sslmode=require` | `sslmode=require` |
| pg 8 | `sslmode=no-verify` | `sslmode=no-verify` |
| postgres.js | `sslmode=require` | `sslmode=require` |
| Prisma 7 (adapter-pg for the app, schema engine for migrations) | `sslmode=no-verify` | `sslmode=no-verify` |
| Prisma 6 | `sslmode=require` | `sslmode=require` |
| Drizzle (pg) / drizzle-kit | `sslmode=no-verify` | `sslmode=no-verify` |

An explicit mode is preferred over relying on the defaults: it never silently
falls back to plain text, and the server refuses plain text anyway.

Strictly shortest working string per cell, as the matrix shows it (no query
string counts as shortest where it connects):

| tool | `DATABASE_URL` | `DIRECT_URL` |
|---|---|---|
| psql, pg_dump | none | none |
| pg 8 | `sslmode=no-verify` | `sslmode=no-verify` |
| postgres.js | `sslmode=require` | `sslmode=require` |
| Prisma 7 | `sslmode=no-verify` | none |
| Prisma 6 | none | none |
| Drizzle / drizzle-kit | `sslmode=no-verify` | `sslmode=no-verify` |

`sslmode=no-verify` (17 characters) is shorter than
`sslmode=require&uselibpqcompat=true`, which also works for every
pg-family client (pg, Prisma 7 adapter, Drizzle) and for both Prisma engines.

Query strings that work for the whole set of tools: none. libpq and
postgres.js accept only `sslmode=require`, which node-postgres, Prisma 7's
adapter and Drizzle reject. A per-tool query string is needed. Safe pairing
per URL family:

- libpq tools (psql, pg_dump): `sslmode=require`
- postgres.js: `sslmode=require`
- pg-family (pg, Prisma 7 adapter, drizzle-orm, drizzle-kit):
  `sslmode=require&uselibpqcompat=true` (libpq semantics, keeps the value
  `require`) or `sslmode=no-verify`
- Rust engines only (Prisma 6 client, and the schema engine of Prisma 6 and 7):
  `sslmode=require` is enough (`sslmode=require&uselibpqcompat=true` is also
  accepted and ignored by the engine). The Prisma 7 app URL (adapter-pg) is
  not one of them: it belongs to the pg family above.

## Matrix

OK = connected and did its real work; FAIL = error. Column heads are the query
string: `require+compat` = `sslmode=require&uselibpqcompat=true`;
`require+accept` = `sslmode=require&sslaccept=accept_invalid_certs`. "(none)" is the
plain URL, with no query string (not required by the brief, measured for Prisma).
The server refuses plain text (`disable` fails everywhere with "SSL required").

| client | URL | (none) | `require` | `require+compat` | `no-verify` | `require+accept` | `verify-full` | `disable` |
|---|---|---|---|---|---|---|---|---|
| psql | database | OK | OK | FAIL | FAIL | FAIL | FAIL | FAIL |
| psql | direct | OK | OK | FAIL | FAIL | FAIL | FAIL | FAIL |
| pg_dump | database | OK | OK | FAIL | FAIL | FAIL | FAIL | FAIL |
| pg_dump | direct | OK | OK | FAIL | FAIL | FAIL | FAIL | FAIL |
| pg | database | FAIL | FAIL | OK | OK | FAIL | FAIL | FAIL |
| pg | direct | FAIL | FAIL | OK | OK | FAIL | FAIL | FAIL |
| postgresjs | database | FAIL | OK | FAIL | FAIL | FAIL | FAIL | FAIL |
| postgresjs | direct | FAIL | OK | FAIL | FAIL | FAIL | FAIL | FAIL |
| prisma7 | database | FAIL | FAIL | OK | OK | FAIL | FAIL | FAIL |
| prisma7 | direct | OK | OK | OK | OK | OK | OK | FAIL |
| prisma6 | database | OK | OK | OK | OK | OK | OK | FAIL |
| prisma6 | direct | OK | OK | OK | OK | OK | OK | FAIL |
| drizzle | database | FAIL | FAIL | OK | OK | FAIL | FAIL | FAIL |
| drizzle | direct | FAIL | FAIL | OK | OK | FAIL | FAIL | FAIL |

### Sanity check: plain `sslmode=verify-full`

No client connects on the libpq side, node side or postgres.js side: psql and
pg_dump fail on the missing root certificate file
(`root certificate file "~/.postgresql/root.crt" does not exist`),
pg, postgres.js, Prisma 7's adapter and Drizzle fail with `self-signed certificate`.
Exception, to keep in mind: **Prisma 6 (client and schema engine) and Prisma 7's
schema engine connect with `sslmode=verify-full` against this self-signed
certificate**, that is, the Rust engines do not verify the certificate whatever
`sslmode` says (they only require TLS: `sslmode=disable` fails with
`FATAL: SSL required`). Repeated on Linux (Debian 12, aarch64, in a container
sharing the pooler's network, `linux-prisma.sh`) with the same result:
Prisma 6 OK on both URLs for none / `require` / `verify-full` /
`require&sslaccept=accept_invalid_certs`; Prisma 7 migrate OK for all of them,
Prisma 7 adapter-pg query FAIL for all four (none, `require`, `verify-full`,
`require+accept`), as on macOS.

### Findings that differ from the brief's expectations

- libpq (psql, pg_dump) rejects every non-standard URI parameter and the value
  `no-verify`:
  `psql: error: invalid URI query parameter: "uselibpqcompat"`,
  `psql: error: invalid URI query parameter: "sslaccept"`,
  `psql: error: invalid sslmode value: "no-verify"`.
- postgres.js with `uselibpqcompat` or `sslaccept` sends them as startup
  parameters and PgBouncer refuses: `PostgresError: unsupported startup parameter:
  uselibpqcompat` (same text with `sslaccept`). postgres.js with `no-verify`
  fails with `self-signed certificate`; with no query string it fails with
  `PostgresError: SSL required` (postgres.js does not use TLS by default).
- `sslaccept=accept_invalid_certs` is ignored by pg / Prisma 7's adapter /
  Drizzle (self-signed error); it only matters to the Prisma Rust engines, which
  already accept the certificate without it.
- Prisma 7 migrations (`DIRECT_URL`) connect without any query string; the
  Prisma 7 app through `@prisma/adapter-pg` (`DATABASE_URL`) does not.
- Prisma 6 and Prisma 7 queries through the transaction pool worked without
  `pgbouncer=true` (PgBouncer 1.24 with `max_prepared_statements = 200`).
  `pgbouncer=true` was not measured.
- drizzle-kit prints no error text when migrate fails (spinner only); the exit
  code is non-zero.

## Exact error of node-postgres with plain `sslmode=require` (Task 10 quotes it)

Node v24.14.1, pg 8.23.1. First, a warning on stderr:

```
(node:97009) Warning: SECURITY WARNING: The SSL modes 'prefer', 'require', and 'verify-ca' are treated as aliases for 'verify-full'.
In the next major version (pg-connection-string v3.0.0 and pg v9.0.0), these modes will adopt standard libpq semantics, which have weaker security guarantees.

To prepare for this change:
- If you want the current behavior, explicitly use 'sslmode=verify-full'
- If you want libpq compatibility now, use 'uselibpqcompat=true&sslmode=require'

See https://www.postgresql.org/docs/current/libpq-ssl.html for libpq SSL mode definitions.
```

then the error:

```
Error: self-signed certificate; if the root CA is installed locally, try running Node.js with --use-system-ca
    at TLSSocket.onConnectSecure (node:internal/tls/wrap:1653:34)
    ...
  code: 'DEPTH_ZERO_SELF_SIGNED_CERT'
```

The part after the semicolon comes from Node 24; older Node prints
`Error: self-signed certificate`. The stable part is `self-signed certificate` and
`code: 'DEPTH_ZERO_SELF_SIGNED_CERT'`. Prisma 7's adapter shows the same text wrapped:
`PrismaClientKnownRequestError: Error opening a TLS connection: self-signed certificate; if the root CA is installed locally, try running Node.js with --use-system-ca`.

## Not measured

- `pgbouncer=true` for Prisma (not asked, queries worked without it).
- Other Node versions (the error suffix above is Node 24's).
- A real CA-signed certificate (this file only covers the self-signed case).
- Other operating systems for the pg-family (pure JavaScript, no OS dependence);
  Prisma's Rust engines were repeated on Linux (see above).

## Reproduce

```
./stack.sh up              # self-signed pooler on 127.0.0.1:26432, creates tls/ (ignored by git)
npm install && (cd prisma6 && npm install) && (cd prisma7 && npm install)
npm rebuild --ignore-scripts=false   # in each of the three directories (Prisma engines, esbuild)
(cd prisma6 && DATABASE_URL=x DIRECT_URL=x npx prisma generate); (cd prisma7 && DIRECT_URL=x npx prisma generate)
./run.sh                   # whole matrix; or ./run.sh pg prisma7
./linux-prisma.sh          # Prisma on Linux
./stack.sh down
```

## Valkey cache over the self-signed certificate (`valkey/run.sh`)

Measured 2026-12-06 on macOS (Darwin, arm64), Node v24.14.1, Valkey 9.2.1 (pinned
image) configured like production, certificate from `certself.Generate` for
`127.0.0.1` (not a CA: `IsCA: false`), project user `myapp` from
`cache.ProjectRule`. ioredis 6.1.1, redis (node-redis) 6.4.0,
rate-limiter-flexible 11.7.1. Outcome: all OK, `certself` unchanged. Passing
the served certificate as `ca` is enough for Node to trust it; without it, or
with another certificate, both clients fail with `self-signed certificate`
(`DEPTH_ZERO_SELF_SIGNED_CERT`). ioredis works with its ready check on, but
prints `Skipping the ready check because INFO command fails: "NOPERM User myapp
has no permissions to run the 'info' command"` on each connection;
`enableReadyCheck: false` removes it and is part of the pinned options (top of
`valkey/check.mjs`). Reproduce: `valkey/run.sh` (Docker, Go, npm).
