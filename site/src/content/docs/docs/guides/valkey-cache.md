---
title: Add a Valkey cache
description: Give a database a Valkey cache for caching and rate limiting, and connect a Vercel app to it with ioredis.
sidebar:
  order: 9.5
---

A database can have a cache next to it: a Valkey server (the open source fork of Redis) that your app reaches over TLS, from Vercel for example. It is meant for **caching and rate limiting**, nothing else: no job queues, no durable sessions, no pub/sub. You need an installed server (see the [Quickstart](/docs/getting-started/quickstart/)) and access to [the console](/docs/guides/console/).

One Valkey container serves every database on the server. Each database that asks for a cache gets a Valkey user named after it, which can only see the keys that start with `<name>:`.

## Turn the cache on

The `cache` module is **off** by default, so that an update never opens a public port you did not ask for. On the server:

```sh
sudo basalith module enable cache
```

Or at installation: `sudo basalith install --with cache`. This starts the `basalith-valkey` container on port `6380` by default. With the `firewall` module on, it also opens that port in the firewall and limits new connections per IP address; with the module off, opening the port on the server is up to you.

**Open port 6380 at your hosting provider**, as you did for port 6432: the firewall of the provider is separate from the one on the server. Then check from your computer:

```sh
nc -vz <address> 6380
```

The installer shows this command and waits for the connection. The console cannot turn the module on (it needs root and the port at your provider): while the module is off, it shows the command to run.

## Add a cache to a database

- **At creation**: on the **Name** step of **New database**, tick **Add a Valkey cache**. If the database is created but the cache fails, the page says so and offers **Retry**.
- **On an existing database**: open the database's **Settings**, and click **Add a cache**. The same card has **Remove the cache** and **Regenerate cache password**.
- **From the command line**: `sudo basalith project create myapp --cache`, or `sudo basalith project cache add myapp`.

The password is shown once, like the Postgres one. A cache password is separate from the Postgres password: regenerating one does not change the other. Regenerating cuts the connections at once; an app that kept the old password fails until you update it.

The **Connect** panel then has a **Cache** section with `REDIS_URL`:

```text
REDIS_URL="rediss://myapp:<password>@vps-prod.exemple.fr:6380"
```

The scheme is `rediss://`, with two `s`: TLS is always on, there is no plain port.

## Keys must start with the database name

The Valkey user of `myapp` can only touch keys that start with `myapp:`. A write to any other key is refused (`NOPERM`). With ioredis, the `keyPrefix` option adds the prefix for you.

## Connect with ioredis

```ts
import Redis from "ioredis"

// The cache refuses INFO: enableReadyCheck: false skips the check that reads it.
export const redis = new Redis(process.env.REDIS_URL!, {
  keyPrefix: "myapp:",
  enableReadyCheck: false,
})
```

`enableReadyCheck: false` is needed: ioredis would otherwise read `INFO`, which the cache refuses to database users, and log a warning at each connection. The **Connect** panel shows this code with your database name.

## Rate limiting with rate-limiter-flexible

```ts
import { RateLimiterRedis } from "rate-limiter-flexible"
import { redis } from "./redis"

// 5 requests per 10 seconds per key, stored under myapp:rl: (ioredis adds myapp:).
export const limiter = new RateLimiterRedis({ storeClient: redis, keyPrefix: "rl", points: 5, duration: 10 })

// In a route: await limiter.consume(ip) rejects once the limit is reached.
```

The limiter's own `keyPrefix` stays short, because ioredis already adds `myapp:` to every key.

### With node-redis

node-redis has no key prefix option: write the prefix in each key, and in the limiter's `keyPrefix`.

```ts
import { createClient } from "redis"
import { RateLimiterRedis } from "rate-limiter-flexible"

const client = createClient({ url: process.env.REDIS_URL, socket: { tls: true } })
await client.connect()

await client.set("myapp:greeting", "hello", { EX: 60 })

const limiter = new RateLimiterRedis({
  storeClient: client, useRedisPackage: true, keyPrefix: "myapp:rl", points: 5, duration: 10,
})
```

## Without a domain

On a server without a domain, the certificate is self-signed. Never turn certificate verification off: give the client the server's certificate instead, so that it still checks it talks to your server.

1. In the **Connect** panel, copy the **REDIS_CA** value (the server certificate, which is public). The command line does not print it: take it from the console.
2. In Vercel, add `REDIS_CA` as its own variable, by itself, and not inside a pasted `.env`: the certificate has several lines.
3. Add `tls: { ca: process.env.REDIS_CA }` to the client:

```ts
import Redis from "ioredis"

// The cache refuses INFO: enableReadyCheck: false skips the check that reads it.
export const redis = new Redis(process.env.REDIS_URL!, {
  keyPrefix: "myapp:",
  tls: { ca: process.env.REDIS_CA },
  enableReadyCheck: false,
})
```

With node-redis, the same option goes in the socket: `socket: { tls: true, ca: process.env.REDIS_CA }`.

If the self-signed certificate changes, update `REDIS_CA`. When you [add a domain](/docs/guides/add-a-domain/), the certificate becomes a real one: **remove `REDIS_CA`** from your app.

## Limits

- **No Edge runtime.** The Edge runtime cannot open a TCP connection. Node.js functions and Next.js `proxy.ts` (which runs on Node.js) are fine.
- **Memory is shared** between all the databases. Valkey keeps at most 10% of the server's RAM (64 MiB at least) and, when it is full, evicts the keys used least recently (`allkeys-lru`). Change the limit with `BASALITH_CACHE_MAXMEMORY` (bytes) in `/etc/basalith/basalith.conf`, then run `sudo basalith install` again. A database can push another one's keys out of the cache, but cannot read them.
- **Rate limiting is best effort when the cache is full.** A counter that was evicted starts again from zero, so a few extra requests can pass. Active counters are the last to go. The **Server** page shows the evicted keys, and an alert tells you when the memory stays full.
- **The cache is emptied** when Valkey restarts, and when Basalith updates the Valkey image: nothing is written to disk. Only the users and their passwords survive. It is not backed up.
- **No client-side caching**: `CLIENT TRACKING` is refused, because it would leak the names of other databases' keys. Leave the option off (it is off by default in ioredis and node-redis).
- **Refused commands**: `INFO`, `KEYS`, `SCAN`, `FLUSHDB`, `FLUSHALL`, `SELECT`, `DBSIZE`, pub/sub, and the other commands that list or touch the whole keyspace. There is one logical database only.
- **A Lua script that runs for more than 1 second** blocks every database, because Valkey runs one command at a time. Basalith stops it within about 2 seconds after that first second. If it had already written, it cannot be stopped without a restart: Valkey restarts, the cache starts empty, and an alert is sent.

## What protects the cache

- Valkey only answers over TLS; there is no plain port, and the `default` user is off.
- Each password is 32 random characters. Guessing one is hopeless.
- **No IP address is banned for the cache.** An IP address of Vercel is shared with other apps, and a failed login cannot be tied to the address reliably. Instead, with the nftables firewall, each IP address can open at most 30 new connections per second (a burst of 60). With UFW, this limit is not applied.
- An alert is sent when failed logins burst. See [Alerts](/docs/guides/alerts/).

## Turn the cache off

Only on the server:

```sh
sudo basalith module disable cache
```

It asks you to type `remove cache`, because it deletes the cache user of every database and the apps lose their cache. `sudo basalith install --without cache` refuses to turn it off.
