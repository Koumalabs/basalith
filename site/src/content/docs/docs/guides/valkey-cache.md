---
title: Add a Valkey cache
description: Create cache accesses for caching and rate limiting, one per app environment, and connect a Vercel app to them with ioredis.
sidebar:
  order: 9.5
---

Basalith can run a cache next to your databases: a Valkey server (the open source fork of Redis) that your apps reach over TLS, from Vercel for example. It is meant for **caching and rate limiting**, nothing else: no job queues, no durable sessions, no pub/sub. You need an installed server (see the [Quickstart](/docs/getting-started/quickstart/)) and access to [the console](/docs/guides/console/).

One Valkey container serves every app on the server. An app connects with an **access**: a Valkey user with its own password, which can only see the keys that start with `<name>:`. Create one access per app environment (`shop-production`, `shop-preview`…), so that a preview never reads or erases the keys of production. Accesses have no link with the Postgres databases: creating, deleting or restoring a database never touches the cache.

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

## Create an access

In the console, open **Cache**, just below **Home** in the sidebar, and click **New access**. Give it a name: 1 to 48 characters, lowercase letters, digits, `-` and `_`, starting with a letter. `default` and the names that start with `basalith` are reserved. The panel shows the key prefix the name gives (`shop-production:`).

The next screen shows the credentials **once**: `REDIS_URL`, the key prefix and, without a domain, `REDIS_CA`. Copy them into Vercel (**Settings → Environment Variables**), for the environment of this access only, then click **I've copied it**. Basalith keeps only a hash of the password: it cannot show it again.

```text
REDIS_URL="rediss://shop-production:<password>@vps-prod.exemple.fr:6380"
```

The scheme is `rediss://`, with two `s`: TLS is always on, there is no plain port.

On the server, the command line does the same:

```sh
sudo basalith cache create shop-production
```

It prints `REDIS_URL=` and `REDIS_KEY_PREFIX=` on the standard output, and the reminders on the error output. See [`basalith cache`](/docs/reference/cli/#basalith-cache).

## The Cache page

- The **Valkey** card shows the memory used out of the limit, the connected clients, the keys evicted since Valkey last started, and the failed logins of the last 10 minutes.
- The **Accesses** table lists each access with `keys <name>:*`, its connected clients and its creation date. **Connect** shows the connection block again, with `PASSWORD` in place of the password. The **⋯** menu has **Connect**, **New password** and **Delete**.

The page is read when you open it and after each action, never in a loop. With the module off, it gives the command that turns it on. `sudo basalith cache list` shows the same table on the server.

### New password

**New password** (or `sudo basalith cache password shop-production`) makes a new password and shows the credentials once. The old password stops working at once and the apps using it are disconnected; the keys stay. Update `REDIS_URL` in Vercel.

### Delete an access

**Delete** asks you to type the name of the access, like `sudo basalith cache delete shop-production` (add `--confirm shop-production` in a script). It runs in three steps: the access is turned off and its connections cut, all its keys are erased (for a user with custom rules, only the keys starting with `<name>:` are erased), then its login is removed. The other accesses are not touched.

If a step stops on the way (Valkey did not answer, or erasing the keys took too long), the access stays in the list, turned off, with **Deletion not finished**. Its only action is **Delete**, which picks up where it stopped. Until then, creating an access with this name is refused. On a very large cache, a delete may need several attempts; each one restarts the scan.

### Users made by hand

A Valkey user created by hand, with other rules than the ones Basalith gives, shows with **Custom rules**. Basalith does not change it: its only action is **Delete**. A user that already existed with the standard rules shows as a normal access, without a creation date.

## Keys must start with the access name

The access `shop-production` can only touch keys that start with `shop-production:`. A write to any other key is refused (`NOPERM`). With ioredis, the `keyPrefix` option adds the prefix for you. Two accesses never see each other's keys, even when one name starts with the other: `shop` cannot read `shop-production:a`.

## Connect with ioredis

```ts
import Redis from "ioredis"

// The cache refuses INFO: enableReadyCheck: false skips the check that reads it.
export const redis = new Redis(process.env.REDIS_URL!, {
  keyPrefix: "shop-production:",
  enableReadyCheck: false,
})
```

`enableReadyCheck: false` is needed: ioredis would otherwise read `INFO`, which the cache refuses to accesses, and log a warning at each connection. The **Connect** panel of the access shows this code with its prefix.

## Rate limiting with rate-limiter-flexible

```ts
import { RateLimiterRedis } from "rate-limiter-flexible"
import { redis } from "./redis"

// 5 requests per 10 seconds per key, stored under shop-production:rl: (ioredis adds shop-production:).
export const limiter = new RateLimiterRedis({ storeClient: redis, keyPrefix: "rl", points: 5, duration: 10 })

// In a route: await limiter.consume(ip) rejects once the limit is reached.
```

The limiter's own `keyPrefix` stays short, because ioredis already adds `shop-production:` to every key.

### With node-redis

node-redis has no key prefix option: write the prefix in each key, and in the limiter's `keyPrefix`.

```ts
import { createClient } from "redis"
import { RateLimiterRedis } from "rate-limiter-flexible"

const client = createClient({ url: process.env.REDIS_URL, socket: { tls: true } })
await client.connect()

await client.set("shop-production:greeting", "hello", { EX: 60 })

const limiter = new RateLimiterRedis({
  storeClient: client, useRedisPackage: true, keyPrefix: "shop-production:rl", points: 5, duration: 10,
})
```

## Without a domain

On a server without a domain, the certificate is self-signed. Never turn certificate verification off: give the client the server's certificate instead, so that it still checks it talks to your server.

1. In the credentials, or the **Connect** panel of the access, copy the **REDIS_CA** value (the server certificate, which is public). The command line tells you where to read it on the server (`sudo cat` of the certificate file).
2. In Vercel, add `REDIS_CA` as its own variable, by itself, and not inside a pasted `.env`: the certificate has several lines.
3. Add `tls: { ca: process.env.REDIS_CA }` to the client:

```ts
import Redis from "ioredis"

// The cache refuses INFO: enableReadyCheck: false skips the check that reads it.
export const redis = new Redis(process.env.REDIS_URL!, {
  keyPrefix: "shop-production:",
  tls: { ca: process.env.REDIS_CA },
  enableReadyCheck: false,
})
```

With node-redis, the same option goes in the socket: `socket: { tls: true, ca: process.env.REDIS_CA }`.

If the self-signed certificate changes, update `REDIS_CA`. When you [add a domain](/docs/guides/add-a-domain/), the certificate becomes a real one: **remove `REDIS_CA`** from your app.

## Limits

- **No Edge runtime.** The Edge runtime cannot open a TCP connection. Node.js functions and Next.js `proxy.ts` (which runs on Node.js) are fine.
- **Memory is shared** between all the accesses. Valkey keeps at most 10% of the server's RAM (64 MiB at least) and, when it is full, evicts the keys used least recently (`allkeys-lru`). Change the limit with `BASALITH_CACHE_MAXMEMORY` (bytes) in `/etc/basalith/basalith.conf`, then run `sudo basalith install` again. An access can push another one's keys out of the cache, but cannot read them.
- **Rate limiting is best effort when the cache is full.** A counter that was evicted starts again from zero, so a few extra requests can pass. Active counters are the last to go. The **Cache** page shows the evicted keys, and an alert tells you when the memory stays full.
- **The cache can be emptied at any time**: when the server restarts, or when Valkey stops by itself. An update keeps the keys, most of the time (see [below](#when-the-cache-keeps-its-keys)). The users and their passwords always survive. The cache is not backed up.
- **No client-side caching**: `CLIENT TRACKING` is refused, because it would leak the names of other accesses' keys. Leave the option off (it is off by default in ioredis and node-redis).
- **Refused commands**: `INFO`, `KEYS`, `SCAN`, `FLUSHDB`, `FLUSHALL`, `SELECT`, `DBSIZE`, pub/sub, `SCRIPT DEBUG`, and the other commands that list or touch the whole keyspace. There is one logical database only.
- **A Lua script that runs for more than 1 second** blocks every access, because Valkey runs one command at a time. Basalith stops it within about 2 seconds after that first second. If it had already written, it cannot be stopped without a restart: Valkey restarts, the cache starts empty, and an alert is sent.

## When the cache keeps its keys

| What happens | The keys |
|---|---|
| Basalith installs a new version of Valkey | kept |
| A setting that needs a restart of Valkey changes (its port, for example) | kept |
| `BASALITH_CACHE_MAXMEMORY` changes | kept, Valkey is not restarted |
| The server or Docker restarts, Valkey crashes, or a blocked script is stopped by a restart | lost |

To keep them, Basalith pauses the writes, copies the keys to a file, replaces Valkey, which loads that file, then erases it. Reads go on during the copy; the cache then stops answering for about a second. Keys keep their expiry.

The cache never blocks an update: Valkey starts empty, and the update says why, when

- less than 1 GiB of disk would stay free besides the copy;
- the copy takes more than 30 seconds;
- the new Valkey does not load the copy within 15 seconds, or refuses it (after a return to an older Valkey, for example).

This copy is the only time the values of the cache are on the disk: for a few seconds, in clear, in `/var/lib/basalith/valkey-acl`, a folder only `root` and the account of Valkey can read. A copy left by a power cut is erased the next time Basalith handles the cache.

## What protects the cache

- Valkey only answers over TLS; there is no plain port, and the `default` user is off.
- Each password is 32 random characters. Guessing one is hopeless.
- **An IP address that guesses is banned** (`protection` module, fail2ban): 5 failed logins in 10 minutes close the cache port to it for an hour, twice as long each time, a week at most. Its access to Postgres is left alone. See [Bans](#bans).
- With the nftables firewall, each IP address can open at most 30 new connections per second (a burst of 60). With UFW, this limit is not applied.
- An alert is sent when failed logins burst. See [Alerts](/docs/guides/alerts/).

### Bans

| Failed login | Counts towards a ban |
|---|---|
| Without a user name (Valkey reads it as `default`), or with a name that was never an access | Yes |
| Wrong password on an access that exists | No |
| On an access deleted less than 30 days ago | No |

Several failures on the same name within 2 seconds count as one, so a burst takes about ten seconds to be banned.

An app left with an old `REDIS_URL` is therefore never banned, nor are the other apps that share its address (on Vercel for example). The `Cache` alert tells you about it.

Use the `REDIS_URL` as the console gives it, **with its user name**. A client set up with the password alone logs in as `default`, fails, and gets banned. ioredis 4 drops the user name of a URL: use ioredis 5 or later, or add `?allowUsernameInURI=true`.

If your app shares its address with strangers (on Vercel for example), one of them can get that address banned by guessing. The ban ends by itself, or you can lift it.

See the banned addresses, and lift a ban, on the server:

```sh
sudo fail2ban-client status basalith-valkey
sudo fail2ban-client set basalith-valkey unbanip 203.0.113.7
```

On a server updated from a version without these bans, Basalith does not know which accesses were deleted before. For the first 30 days, a name that could be one of them is therefore not counted; `default` and the names no access can have are, from the start.

## Turn the cache off

Only on the server:

```sh
sudo basalith module disable cache
```

It asks you to type `remove cache`, because it deletes every access and the apps lose their cache. `sudo basalith install --without cache` refuses to turn it off.
