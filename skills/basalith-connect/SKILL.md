---
name: basalith-connect
description: Use when connecting an app to a Basalith Postgres database (Vercel, Netlify, Cloudflare Workers, Lambda, a container, a local machine), setting up Prisma 6, Prisma 7, Drizzle, node-postgres, postgres.js or psql against it, or when a connection fails with "self-signed certificate", "root certificate file does not exist", a timeout on port 6432, or a feature that breaks in transaction mode.
---

# Connect an app to Basalith

Each Basalith database (a "project") has one role and two URLs, both through the pooler (PgBouncer, port 6432, TLS required). **The database name in the URL picks the mode.**

| Variable | Database in the URL | Mode | For |
|---|---|---|---|
| `DATABASE_URL` | `<name>` | transaction | the app at runtime |
| `DIRECT_URL` | `<name>_migrate` | session | migrations, `pg_dump`/`pg_restore`, `LISTEN`, session locks |

```ini
DATABASE_URL="postgresql://myapp:<password>@db.example.com:6432/myapp?sslmode=verify-full"
DIRECT_URL="postgresql://myapp:<password>@db.example.com:6432/myapp_migrate?sslmode=verify-full"
```

No `pgbouncer=true` is needed: the pooler handles prepared statements.

Docs: https://basalith.dev/docs/guides/connect-an-app/ and https://basalith.dev/llms-full.txt

## Getting the URLs

- Console: **New database**, or a database's **Connect** panel (via the SSH tunnel `ssh -L 7400:127.0.0.1:7400 <user>@<server>`, then http://localhost:7400).
- Server: `sudo basalith project create myapp` prints both URLs.

The password is shown **once**. Never invent or guess it: if it is lost, `sudo basalith project reset-password myapp` (or **Regenerate password** in the database's Settings) gives new URLs and cuts the connections that use the old one. Tell the user before doing it.

Never put the URLs in code or commit them: environment variables only (hosting platform settings, and `.env` locally, ignored by git).

## sslmode: the one thing to get right

**Server with a domain** (Let's Encrypt): keep `sslmode=verify-full`. For libpq tools only (`psql`, `pg_dump`, `pg_restore`), add `&sslrootcert=system`, or libpq fails with `root certificate file "~/.postgresql/root.crt" does not exist`.

**Server without a domain** (IP address, self-signed certificate): encrypted, not verified. The value depends on the tool, and is the same in both URLs:

| Tool | `sslmode` |
|---|---|
| psql, pg_dump, pg_restore (libpq), postgres.js, Prisma 6 | `require` |
| node-postgres (`pg`), Prisma 7 (`@prisma/adapter-pg`), Drizzle and drizzle-kit (with `pg`) | `no-verify` |

`sslmode=require` with node-postgres, Prisma 7 or Drizzle fails with `self-signed certificate`. To get real verification, the user adds a domain: `sudo basalith domain set <domain>`.

## Hosting platform

Add both variables in the platform (Vercel: **Settings > Environment Variables**), then **redeploy**: variables apply to new deployments only. Pick the region closest to the server: every query pays the round trip.

## Prisma 7

```sh
npm install prisma@7 dotenv --save-dev
npm install @prisma/client@7 @prisma/adapter-pg@7
```

```ts
// prisma.config.ts — the CLI migrates through DIRECT_URL
import "dotenv/config"
import { defineConfig, env } from "prisma/config"
export default defineConfig({ schema: "prisma/schema.prisma", datasource: { url: env("DIRECT_URL") } })
```

```prisma
generator client {
  provider = "prisma-client"
  output   = "../generated/prisma"
}
datasource db {
  provider = "postgresql"
}
```

```ts
// lib/db.ts — the app runs on DATABASE_URL
import { PrismaClient } from "../generated/prisma/client"
import { PrismaPg } from "@prisma/adapter-pg"
export const db = new PrismaClient({ adapter: new PrismaPg({ connectionString: process.env.DATABASE_URL }) })
```

## Prisma 6

`npm install prisma@6 --save-dev && npm install @prisma/client@6`. **No `prisma.config.ts`** (with it, Prisma 6 migrates through `DATABASE_URL`):

```prisma
datasource db {
  provider  = "postgresql"
  url       = env("DATABASE_URL")
  directUrl = env("DIRECT_URL")
}
```

With either Prisma: run `prisma migrate deploy` against Basalith. `prisma migrate dev` needs a shadow database the role cannot create: run it against a local Postgres.

## Drizzle

```sh
npm install drizzle-orm pg && npm install drizzle-kit @types/pg --save-dev
```

```ts
// drizzle.config.ts
import { defineConfig } from "drizzle-kit"
export default defineConfig({ schema: "./db/schema.ts", dialect: "postgresql", dbCredentials: { url: process.env.DIRECT_URL! } })
```

```ts
// db/index.ts
import { drizzle } from "drizzle-orm/node-postgres"
export const db = drizzle(process.env.DATABASE_URL!)
```

## node-postgres, postgres.js, others

Pass `DATABASE_URL` as the connection string; the driver reads `sslmode` from it. Any Postgres driver works: same protocol as Postgres.

## What transaction mode does not keep

On `DATABASE_URL`, two transactions may run on different Postgres connections.

| Breaks | Use instead |
|---|---|
| `SET` outside a transaction | `SET LOCAL` inside it, or the option in the URL |
| `LISTEN` | a dedicated connection on `DIRECT_URL` (`NOTIFY` works anywhere) |
| `pg_advisory_lock` | `pg_advisory_xact_lock` |
| temp tables across transactions, `WITH HOLD` cursors, SQL `PREPARE` | `DIRECT_URL`, or change the code |

If the app depends on these everywhere: `sudo basalith pool set --mode session` (one Postgres connection per client; the pool fills faster).

## Other accounts

For a dashboard, a BI tool, an external backup or a contractor, create a restricted account in the console (database > **Accounts** > **New account**: read-only, read-write, or per table) instead of sharing the owner URLs.

## When it fails

| Message | Fix |
|---|---|
| `self-signed certificate` | no domain: wrong `sslmode` for the tool (table above) |
| `root certificate file … does not exist` | libpq with `verify-full`: add `&sslrootcert=system` |
| timeout on port 6432 | port closed at the hosting provider's firewall; test with `nc -vz <host> 6432` |
| `password authentication failed` | old password (regenerated?), or the role name is wrong; a restricted account is `<db>.<name>`. Five failures in 10 minutes ban the IP for an hour (fail2ban) |
| cache: `WRONGPASS`, then a timeout on port 6380 | `REDIS_URL` used without its user name: the client logs in as `default`, and five failures in 10 minutes ban the IP from the cache for an hour (fail2ban). Use the URL as the console gives it; ioredis 4 drops the user name unless the URL ends with `?allowUsernameInURI=true` |
| too many connections / waits | `sudo basalith pool show`, then `pool set --size` (see the `basalith-operate` skill) |
| other messages | https://basalith.dev/docs/troubleshooting/after-installation/ |
