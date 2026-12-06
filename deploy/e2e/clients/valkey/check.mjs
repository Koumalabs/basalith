// Checks ioredis, node-redis and rate-limiter-flexible against Valkey over the
// self-signed certificate of certself, as the project user myapp. Started by
// run.sh, which sets REDIS_URL, REDIS_CA (the served certificate) and WRONG_CA
// (another certificate for the same IP). Prints one line per check; exits 1
// when a check does not give the expected result.
//
// The client options below are the ones the console and the docs show.
//
//   ioredis:
//     new Redis(process.env.REDIS_URL, {
//       keyPrefix: "myapp:",
//       tls: { ca: process.env.REDIS_CA },
//       enableReadyCheck: false,
//     })
//
//   node-redis (no key prefix option: write "myapp:" in each key):
//     createClient({ url: process.env.REDIS_URL, socket: { tls: true, ca: process.env.REDIS_CA } })
//
//   rate-limiter-flexible, on the ioredis client above (the prefix comes from ioredis):
//     new RateLimiterRedis({ storeClient: redis, keyPrefix: "rl", points: 5, duration: 10 })
//   on a node-redis client (the prefix is written in keyPrefix):
//     new RateLimiterRedis({ storeClient: client, useRedisPackage: true, keyPrefix: "myapp:rl", points: 5, duration: 10 })

import { Redis } from "ioredis"
import { createClient } from "redis"
import { RateLimiterRedis } from "rate-limiter-flexible"

const url = process.env.REDIS_URL
const ca = process.env.REDIS_CA
const wrongCa = process.env.WRONG_CA
if (!url || !ca || !wrongCa) {
  console.error("REDIS_URL, REDIS_CA and WRONG_CA are required (run run.sh)")
  process.exit(2)
}

let failed = 0
function report(name, ok, detail = "") {
  if (!ok) failed++
  console.log(`${ok ? "OK  " : "FAIL"} | ${name}${detail ? " | " + detail : ""}`)
}

// Records console.warn calls made by a client while fn runs.
async function withWarnings(fn) {
  const warnings = []
  const orig = console.warn
  console.warn = (...a) => warnings.push(a.join(" "))
  try {
    return { result: await fn(), warnings }
  } finally {
    console.warn = orig
  }
}

// No retry, so a refused handshake ends the attempt instead of looping.
const once = { retryStrategy: () => null, maxRetriesPerRequest: 0, lazyConnect: true }

async function ioredisWorks(name, opts) {
  const { result, warnings } = await withWarnings(async () => {
    const redis = new Redis(url, { ...opts, ...once })
    redis.on("error", () => {})
    try {
      await redis.connect()
      const ready = redis.status
      await redis.set("greeting", "hello", "EX", 60)
      const got = await redis.get("greeting")
      // The limiter keys must land under the prefix: the user may touch nothing else.
      const limiter = new RateLimiterRedis({ storeClient: redis, keyPrefix: "rl", points: 5, duration: 10 })
      const key = `user-${name.length}-${Date.now()}`
      let rejected = 0
      for (let i = 0; i < 6; i++) {
        try {
          await limiter.consume(key)
        } catch (e) {
          if (e instanceof Error) throw e
          rejected = i + 1
        }
      }
      const prefixed = await redis.exists(`rl:${key}`)
      return { ready, got, rejected, prefixed }
    } finally {
      redis.disconnect()
    }
  }).catch((e) => ({ result: { error: e }, warnings: [] }))
  if (result.error) return report(name, false, String(result.error.message ?? result.error))
  const ok = result.ready === "ready" && result.got === "hello" && result.rejected === 6 && result.prefixed === 1
  report(
    name,
    ok,
    `status ${result.ready}, GET ${result.got}, 6th consume rejected: ${result.rejected === 6}, key under myapp:: ${result.prefixed === 1}` +
      (warnings.length ? ` | warning: ${warnings.join(" / ")}` : " | no warning"),
  )
  return warnings
}

async function ioredisRefused(name, opts) {
  const redis = new Redis(url, { ...opts, ...once })
  // connect() rejects with "Connection is closed."; the TLS error comes as an event.
  let tlsError
  redis.on("error", (e) => { tlsError ??= e })
  try {
    await redis.connect()
    await redis.ping()
    report(name, false, "connected, expected a certificate error")
  } catch (e) {
    const err = tlsError ?? e
    report(name, /certificate/i.test(err.message), `${err.message} (${err.code ?? "no code"}); connect() rejects with: ${e.message}`)
  } finally {
    redis.disconnect()
  }
}

async function nodeRedisWorks(name, socket) {
  const client = createClient({ url, socket: { ...socket, reconnectStrategy: false } })
  client.on("error", () => {})
  try {
    await client.connect()
    await client.set("myapp:greeting2", "hello", { EX: 60 })
    const got = await client.get("myapp:greeting2")
    const limiter = new RateLimiterRedis({
      storeClient: client, useRedisPackage: true, keyPrefix: "myapp:rl", points: 5, duration: 10,
    })
    const key = `nr-${Date.now()}`
    let rejected = 0
    for (let i = 0; i < 6; i++) {
      try {
        await limiter.consume(key)
      } catch (e) {
        if (e instanceof Error) throw e
        rejected = i + 1
      }
    }
    const prefixed = await client.exists(`myapp:rl:${key}`)
    let outside
    try {
      await client.get("other:key")
      outside = "allowed"
    } catch (e) {
      outside = e.message.split("\n")[0]
    }
    report(
      name,
      got === "hello" && rejected === 6 && prefixed === 1 && outside.startsWith("NOPERM"),
      `GET ${got}, 6th consume rejected: ${rejected === 6}, key under myapp:: ${prefixed === 1}, other:key -> ${outside}`,
    )
  } catch (e) {
    report(name, false, e.message)
  } finally {
    if (client.isOpen) client.destroy()
  }
}

async function nodeRedisRefused(name, socket) {
  const client = createClient({ url, socket: { ...socket, reconnectStrategy: false } })
  client.on("error", () => {})
  try {
    await client.connect()
    report(name, false, "connected, expected a certificate error")
  } catch (e) {
    report(name, /certificate/i.test(e.message), `${e.message} (${e.code ?? "no code"})`)
  } finally {
    if (client.isOpen) client.destroy()
  }
}

// ioredis: the brief's snippet as is (ready check on), then the pinned one.
await ioredisWorks("ioredis, ready check on (brief's options)", { keyPrefix: "myapp:", tls: { ca } })
const pinned = await ioredisWorks("ioredis, enableReadyCheck: false (pinned)", {
  keyPrefix: "myapp:", tls: { ca }, enableReadyCheck: false,
})
if (pinned?.length) report("ioredis pinned options print no warning", false, pinned.join(" / "))
await ioredisRefused("ioredis, wrong CA, rejectUnauthorized omitted", { keyPrefix: "myapp:", tls: { ca: wrongCa }, enableReadyCheck: false })
await ioredisRefused("ioredis, no CA", { keyPrefix: "myapp:", enableReadyCheck: false })

// node-redis
await nodeRedisWorks("node-redis, tls + ca (pinned)", { tls: true, ca })
await nodeRedisRefused("node-redis, wrong CA, rejectUnauthorized omitted", { tls: true, ca: wrongCa })
await nodeRedisRefused("node-redis, no CA", { tls: true })

process.exit(failed ? 1 : 0)
