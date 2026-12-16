---
title: Connect an app
description: Create a database, get its connection URLs and connect Vercel, Prisma, Drizzle or node-postgres to it.
sidebar:
  order: 1
---

Each database on Basalith comes with two connection URLs: one for your app, one for migrations. This page explains what they are, what transaction mode does not keep, how TLS works with and without a domain, and how to set up Prisma, Drizzle and node-postgres. You need an installed server and access to [the console](/docs/guides/console/).

## Create a database

In the console, **New database** (at the bottom of the sidebar, or from the command palette) opens a page in three steps:

1. **Name**: lowercase letters, digits and `_`, starting with a letter, 41 characters at most. The name is also the role name. It cannot start with `pg_` or end with `_migrate`.
2. **Your project**: Prisma 7, Prisma 6, Drizzle, or Other (the address only). This only picks the setup shown at the end; you can change it later in **Connect**.
3. **Connection**: Basalith creates a dedicated role, the database, and an alias for migrations (`<name>_migrate`), then shows the `.env` and the setup for your tool.

:::caution[The password is shown only on the creation page]
Copy the two variables before you close it. Afterward, the console shows `PASSWORD` in their place. To get a new password, open the database's **Settings** page and click **Regenerate password**: the connections open with the old password are cut, and your applications need the new URLs.
:::

From the command line, on the server:

```sh
sudo basalith project create myapp
sudo basalith project list
sudo basalith project reset-password myapp
sudo basalith project delete myapp
```

`project create` and `project reset-password` print `DATABASE_URL` and `DIRECT_URL`, with the password, once. `project delete` asks you to type the name to confirm (`--confirm <name>` skips the question).

## The connection URLs

The database's **Connect** panel (in the sidebar of the database, under **Access**, or the **Connect** button in the list of databases) gives two URLs:

| Variable | Where it goes | Mode |
|---|---|---|
| `DATABASE_URL` | the pooler, database `myapp`; for the application | transaction |
| `DIRECT_URL` | the pooler, alias `myapp_migrate`; for the migrations run at build time | session |

```ini title=".env"
DATABASE_URL="postgresql://myapp:<password>@db.example.com:6432/myapp?sslmode=verify-full"
DIRECT_URL="postgresql://myapp:<password>@db.example.com:6432/myapp_migrate?sslmode=verify-full"
```

Both go through the pooler (PgBouncer): same host, same port (6432 by default), same role. **The database name picks the mode.** Any Postgres driver connects to it as it would to Postgres: same protocol, TLS required from outside. You do not need `pgbouncer=true`: the pooler handles prepared statements.

Coming from another host? Hosts that give two ports or two addresses (one for the transaction pooler, one for the session pooler or a direct connection) match `DATABASE_URL` and `DIRECT_URL` here.

The Connect panel has three views:

- **Variables**: the two URLs, to paste into Vercel and into `.env` (**Copy both in .env format**).
- **ORM**: the install commands, the `.env` and the files for Prisma 7, Prisma 6 or Drizzle.
- **Direct**: the host, port, databases, user and TLS mode one by one, and a `psql` command. The password is asked for when `psql` starts, so it does not end up in your terminal history.

### Host the app close to the server

Each query pays the round trip between your app and the server. On a serverless platform, pick the region nearest to the server: the Connect panel names the recommended Vercel region when it can.

## Vercel

In your Vercel project, open **Settings > Environment Variables** and add `DATABASE_URL` and `DIRECT_URL` with the values from the Connect panel. Put the same two lines in `.env` locally: the migration tools read it too. Redeploy so the new variables apply.

The app reads `DATABASE_URL`. Migrations that run at build time read `DIRECT_URL`.

## What transaction mode does not keep

Between two transactions, an app on `DATABASE_URL` may get another Postgres connection. Queries, transactions and prepared statements work as usual; what belongs to the session does not follow:

| Does not follow | Use instead |
|---|---|
| `SET` outside a transaction | `SET LOCAL` inside one, or the option in the URL |
| `LISTEN`, to receive notifications | sending with `NOTIFY` works |
| session locks, `pg_advisory_lock` | `pg_advisory_xact_lock`, released at the end of the transaction |
| temporary tables after the transaction, `WITH HOLD` cursors, `PREPARE` written in SQL | nothing in transaction mode |

Most apps never meet these limits. Use `DIRECT_URL` for:

- **migration tools**: they often take a session lock;
- **a connection that listens** (`LISTEN`): it keeps its own Postgres connection, taken from the pool for as long as it stays open.

If you switch the pool to session mode (`sudo basalith pool set --mode session`, see [Pool settings](/docs/guides/pool-settings/)), everything works on both URLs, at the cost of one Postgres connection per connected client. The Connect panel then says "session mode" and hides this list.

## TLS and certificate verification

Connections to the pooler from outside always use TLS. What the URL asks for depends on the certificate.

### With a domain

The server has a Let's Encrypt certificate for its domain (or the certificate you provided). Both URLs use `sslmode=verify-full`: the application checks the certificate and the name, so it knows it talks to your server. node-postgres reads it from the URL.

libpq tools (`psql`, `pg_dump`, `pg_restore`) look for the certificate authorities in `~/.postgresql/root.crt` and fail when that file is missing: `root certificate file "~/.postgresql/root.crt" does not exist`. Add `&sslrootcert=system` to the URL you give them, so that they use the system's certificates (libpq 16 or later; with an older version, use `sslmode=require`). The commands the console gives for psql and pg_dump already have it. Do not add it to the URLs of your app: node-postgres would read `system` as a file name.

### Without a domain

The server uses its IP address and a certificate it made itself. The connection is encrypted, but an application cannot check that it talks to your server. Because the certificate is self-signed, each tool needs its own `sslmode`:

| Tool | `sslmode` in the URL |
|---|---|
| psql, pg_dump (libpq) | `require` |
| postgres.js | `require` |
| node-postgres (`pg`) | `no-verify` |
| Prisma 7 | `no-verify` |
| Prisma 6 | `require` |
| Drizzle, drizzle-kit | `no-verify` |

The same value applies to `DATABASE_URL` and `DIRECT_URL`. With `sslmode=require` alone, node-postgres, the Prisma 7 adapter and Drizzle fail with `self-signed certificate`.

On a server without a domain, the Connect panel warns, asks which tool you use (**Tool**: Prisma 7, Prisma 6, Drizzle or Other), and writes the matching `sslmode` in the URLs. The ORM view does the same for the ORM you pick. **Other** gives `sslmode=require`, which suits psql and postgres.js: for a plain node-postgres (`pg`) app, change it to `sslmode=no-verify` yourself, or pick **Drizzle**, which uses `pg`.

To verify the server anyway, download the server certificate (`basalith-server.pem`) from the Connect panel and use `sslmode=verify-full&sslrootcert=<path to basalith-server.pem>`; check that its fingerprint matches the one shown by `sudo basalith status`. This was not measured for every tool, and it gives nothing with Prisma: its Rust engines (Prisma 6 client, migration engine of Prisma 6 and 7) do not verify the certificate even with `verify-full`.

The details, and what this protects, are in [Install without a domain](/docs/guides/without-a-domain/). To get full verification, [add a domain](/docs/guides/add-a-domain/).

## Set up your ORM

The code below never contains a URL: it reads `DATABASE_URL` and `DIRECT_URL` from the environment. The console's **ORM** view shows the same steps.

### Prisma 7

Install:

```sh
npm install prisma@7 dotenv --save-dev
npm install @prisma/client@7 @prisma/adapter-pg@7
```

The Prisma 7 CLI no longer reads `.env` on its own: `dotenv` loads it. Migrations go through `DIRECT_URL`:

```ts title="prisma.config.ts"
import "dotenv/config"
import { defineConfig, env } from "prisma/config"

export default defineConfig({
  schema: "prisma/schema.prisma",
  datasource: { url: env("DIRECT_URL") },
})
```

```prisma title="prisma/schema.prisma"
generator client {
  provider = "prisma-client"
  output   = "../generated/prisma"
}

datasource db {
  provider = "postgresql"
}
```

The client gets `DATABASE_URL` through the `pg` adapter:

```ts title="lib/db.ts"
import { PrismaClient } from "../generated/prisma/client"
import { PrismaPg } from "@prisma/adapter-pg"

export const db = new PrismaClient({
  adapter: new PrismaPg({ connectionString: process.env.DATABASE_URL }),
})
```

### Prisma 6

Install:

```sh
npm install prisma@6 --save-dev
npm install @prisma/client@6
```

Use the full schema below, without `prisma.config.ts`: with that file (written by `prisma init` in 6.19), Prisma 6 migrates through `DATABASE_URL`.

```prisma title="prisma/schema.prisma"
generator client {
  provider = "prisma-client-js"
}

datasource db {
  provider  = "postgresql"
  url       = env("DATABASE_URL")
  directUrl = env("DIRECT_URL")
}
```

### Migrations with Prisma

Against Basalith, run `prisma migrate deploy`. `prisma migrate dev` needs to create a temporary database, which the database account cannot do: run it against a local Postgres.

### Drizzle

Install:

```sh
npm install drizzle-orm pg
npm install drizzle-kit @types/pg --save-dev
```

drizzle-kit migrates through `DIRECT_URL`:

```ts title="drizzle.config.ts"
import { defineConfig } from "drizzle-kit"

export default defineConfig({
  schema: "./db/schema.ts",
  dialect: "postgresql",
  dbCredentials: { url: process.env.DIRECT_URL! },
})
```

The app connects through `DATABASE_URL`:

```ts title="db/index.ts"
import { drizzle } from "drizzle-orm/node-postgres"

export const db = drizzle(process.env.DATABASE_URL!)
```

### node-postgres

node-postgres (`pg`) takes the URL as it is, `sslmode` included:

```ts title="db.ts"
import { Pool } from "pg"

export const pool = new Pool({ connectionString: process.env.DATABASE_URL })
```

Run your migration tool, and any connection that uses `LISTEN` or session locks, on `DIRECT_URL`.

### psql and other tools

The **Direct** view of the Connect panel gives the parameters one by one and a command without the password:

```sh
psql "postgresql://myapp@db.example.com:6432/myapp?sslmode=verify-full&sslrootcert=system"
```

## Other accounts

The application uses the database's owner role. For a dashboard, an external backup or a contractor, create a restricted account instead of sharing these URLs. See [Restricted accounts](/docs/guides/restricted-accounts/).

## If it fails

- `self-signed certificate`: the server has no domain and the URL has the wrong `sslmode` for your tool; see the table in [Without a domain](#without-a-domain).
- `root certificate file "~/.postgresql/root.crt" does not exist` with psql, pg_dump or pg_restore: add `&sslrootcert=system` to the URL; see [With a domain](#with-a-domain).
- The connection times out: check that port 6432 is open in your hosting provider's firewall ([Requirements](/docs/getting-started/requirements/)).
- Other messages: [After installation](/docs/troubleshooting/after-installation/).
