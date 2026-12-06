import type { CertMode } from "./api-types";
import type { Lang } from "./connect/highlight";

export type Orm = "prisma7" | "prisma6" | "drizzle";

// The Prisma 7 CLI no longer reads .env on its own: dotenv loads it.
const G_PRISMA7_CONFIG = `import "dotenv/config"
import { defineConfig, env } from "prisma/config"

export default defineConfig({
  schema: "prisma/schema.prisma",
  datasource: { url: env("DIRECT_URL") },
})`;

const G_PRISMA7_SCHEMA = `generator client {
  provider = "prisma-client"
  output   = "../generated/prisma"
}

datasource db {
  provider = "postgresql"
}`;

const G_PRISMA7_DB = `// Prisma 7: the client gets DATABASE_URL through the pg adapter
import { PrismaClient } from "../generated/prisma/client"
import { PrismaPg } from "@prisma/adapter-pg"

export const db = new PrismaClient({
  adapter: new PrismaPg({ connectionString: process.env.DATABASE_URL }),
})`;

// Full schema, without prisma.config.ts: with that file (written by
// `prisma init` in 6.19), Prisma 6 migrates through its URL, DATABASE_URL.
const G_PRISMA6_SCHEMA = `generator client {
  provider = "prisma-client-js"
}

datasource db {
  provider  = "postgresql"
  url       = env("DATABASE_URL")
  directUrl = env("DIRECT_URL")
}`;

const G_DRIZZLE_CONFIG = `import { defineConfig } from "drizzle-kit"

export default defineConfig({
  schema: "./db/schema.ts",
  dialect: "postgresql",
  dbCredentials: { url: process.env.DIRECT_URL! },
})`;

const G_DRIZZLE_DB = `import { drizzle } from "drizzle-orm/node-postgres"

export const db = drizzle(process.env.DATABASE_URL!)`;

type Guide = { install: string[]; files: { file: string; lang: Lang; code: string }[] };

const GUIDES: Record<Orm, Guide> = {
  prisma7: {
    // Major versions pinned: without them, `prisma` installs 8 (rc).
    install: ["npm install prisma@7 dotenv --save-dev", "npm install @prisma/client@7 @prisma/adapter-pg@7"],
    files: [
      { file: "prisma.config.ts", lang: "ts", code: G_PRISMA7_CONFIG },
      { file: "prisma/schema.prisma", lang: "prisma", code: G_PRISMA7_SCHEMA },
      { file: "lib/db.ts", lang: "ts", code: G_PRISMA7_DB },
    ],
  },
  prisma6: {
    install: ["npm install prisma@6 --save-dev", "npm install @prisma/client@6"],
    files: [{ file: "prisma/schema.prisma", lang: "prisma", code: G_PRISMA6_SCHEMA }],
  },
  drizzle: {
    install: ["npm install drizzle-orm pg", "npm install drizzle-kit @types/pg --save-dev"],
    files: [
      { file: "drizzle.config.ts", lang: "ts", code: G_DRIZZLE_CONFIG },
      { file: "db/index.ts", lang: "ts", code: G_DRIZZLE_DB },
    ],
  },
};

// No snippet contains a URL: the code reads process.env.
export function ormGuide(orm: Orm): Guide {
  return GUIDES[orm];
}

// The cache in the .env: REDIS_URL only. REDIS_CA (IP mode) is a certificate
// on several lines: dotenv and @next/env read a double-quoted multi-line
// value in a local .env, but a paste into Vercel's .env import is not
// verified, so the panel gives REDIS_CA on its own, with its own copy.
export type CacheEnv = { url: string };

export function envFile(databaseUrl: string, directUrl: string, cache?: CacheEnv): string {
  let env = `DATABASE_URL="${databaseUrl}"\nDIRECT_URL="${directUrl}"`;
  if (cache) env += `\nREDIS_URL="${cache.url}"`;
  return env;
}

// ioredis client of the cache, with the options measured against a real
// Valkey (deploy/e2e/clients/valkey/check.mjs): the key prefix, the served
// certificate on a self-signed server (never rejectUnauthorized), and no
// ready check, since INFO is refused to database users (ioredis would log a
// NOPERM warning on each connection).
export function cacheSnippet(prefix: string, mode: CertMode): string {
  const tls = mode === "selfsigned" ? "  tls: { ca: process.env.REDIS_CA },\n" : "";
  return `import Redis from "ioredis"

// The cache refuses INFO: enableReadyCheck: false skips the check that reads it.
export const redis = new Redis(process.env.REDIS_URL!, {
  keyPrefix: ${JSON.stringify(prefix)},
${tls}  enableReadyCheck: false,
})`;
}

// rate-limiter-flexible on the client of cacheSnippet: ioredis adds the
// prefix, so the limiter's own prefix stays short.
export function rateLimitSnippet(prefix: string): string {
  return `import { RateLimiterRedis } from "rate-limiter-flexible"
import { redis } from "./redis"

// 5 requests per 10 seconds per key, stored under ${prefix}rl: (ioredis adds ${prefix}).
export const limiter = new RateLimiterRedis({ storeClient: redis, keyPrefix: "rl", points: 5, duration: 10 })

// In a route: await limiter.consume(ip) rejects once the limit is reached.`;
}

// node-redis has no key prefix option: the prefix goes in each key, and in
// the limiter's keyPrefix (measured, check.mjs).
export function nodeRedisLimiterPrefix(prefix: string): string {
  return `${prefix}rl`;
}

// sslmode value that connects, per tool, against the self-signed certificate
// (deploy/e2e/clients/RESULTS.md, "Recommended query string"; same on both URLs).
// Node clients that read `require` as `verify-full` (pg, Prisma 7's adapter,
// drizzle) need no-verify; libpq, postgres.js and the Prisma 6 engines take require.
const SELF_SIGNED_SSLMODE: Record<Orm | "other", string> = {
  prisma7: "no-verify",
  drizzle: "no-verify",
  prisma6: "require",
  other: "require",
};

// Connection URL for a tool. Only a self-signed server changes it: the base
// URL's sslmode is replaced (never a second sslmode parameter).
export function withClientParams(url: string, tool: Orm | "other", _which: "database" | "direct", mode: CertMode): string {
  if (mode !== "selfsigned") return url;
  const sslmode = SELF_SIGNED_SSLMODE[tool];
  if (/([?&])sslmode=[^&]*/.test(url)) return url.replace(/([?&])sslmode=[^&]*/, `$1sslmode=${sslmode}`);
  return `${url}${url.includes("?") ? "&" : "?"}sslmode=${sslmode}`;
}
