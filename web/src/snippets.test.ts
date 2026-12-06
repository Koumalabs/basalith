import { describe, expect, it } from "vitest";
import { cacheSnippet, envFile, ormGuide, rateLimitSnippet, withClientParams } from "./snippets";
import { VERCEL_REGIONS } from "./regions";

describe("regions", () => {
  it("the 20 codes of the Go list", () => {
    expect(Object.keys(VERCEL_REGIONS).sort()).toEqual(
      "arn1 bom1 cdg1 cle1 cpt1 dub1 dxb1 fra1 gru1 hkg1 hnd1 iad1 icn1 kix1 lhr1 pdx1 sfo1 sin1 syd1 yul1".split(" "),
    );
  });
});

describe("ormGuide / envFile", () => {
  it("envFile", () => expect(envFile("a", "b")).toBe('DATABASE_URL="a"\nDIRECT_URL="b"'));
  it("prisma7: three files in order", () =>
    expect(ormGuide("prisma7").files.map((f) => f.file)).toEqual(["prisma.config.ts", "prisma/schema.prisma", "lib/db.ts"]));
  // Checked on real projects on 2026-11-14: `npm install prisma` without a
  // version installs the Prisma 8 CLI (rc, latest tag), where `migrate dev`
  // no longer exists, next to a @prisma/client 7.
  it("each Prisma package is pinned to its major version", () => {
    for (const [o, major] of [["prisma7", "7"], ["prisma6", "6"]] as const) {
      const pkgs = ormGuide(o).install.flatMap((c) => c.split(" ")).filter((w) => /^(prisma|@prisma\/)/.test(w));
      expect(pkgs.length).toBeGreaterThan(0);
      for (const p of pkgs) expect(p).toMatch(new RegExp(`@${major}$`));
    }
  });
  it("prisma7: prisma.config.ts loads .env (the 7 CLI no longer reads it on its own)", () => {
    const cfg = ormGuide("prisma7").files[0];
    expect(cfg.code.split("\n")[0]).toBe('import "dotenv/config"');
    expect(ormGuide("prisma7").install.join(" ")).toMatch(/\bdotenv\b.*--save-dev/);
  });
  // `npx prisma init` (6.19) writes a prisma.config.ts whose URL is
  // DATABASE_URL: migrations then went through transaction mode.
  it("prisma6: no prisma init, full schema with url and directUrl", () => {
    const g = ormGuide("prisma6");
    expect(g.install.join(" ")).not.toContain("prisma init");
    expect(g.install).toContain("npm install @prisma/client@6");
    expect(g.files[0].code).toContain('provider = "prisma-client-js"');
    expect(g.files[0].code).toContain('directUrl = env("DIRECT_URL")');
  });
  it("no snippet contains a URL nor @vercel/functions", () => {
    for (const o of ["prisma7", "prisma6", "drizzle"] as const)
      for (const f of ormGuide(o).files) {
        expect(f.code).not.toMatch(/postgresql:\/\//);
        expect(f.code).not.toContain("@vercel/functions");
      }
  });
});

describe("withClientParams", () => {
  const base = "postgresql://app:pw@203.0.113.7:6432/app?sslmode=require";
  const direct = "postgresql://app:pw@203.0.113.7:6432/app_migrate?sslmode=require";
  const tools = ["prisma7", "prisma6", "drizzle", "other"] as const;
  // RESULTS.md, "Recommended query string": the same on both URLs.
  const want = { prisma7: "no-verify", prisma6: "require", drizzle: "no-verify", other: "require" };

  it("selfsigned: the query string of the tool, on both URLs, never two sslmode", () => {
    for (const t of tools) {
      expect(withClientParams(base, t, "database", "selfsigned")).toBe(base.replace("sslmode=require", `sslmode=${want[t]}`));
      expect(withClientParams(direct, t, "direct", "selfsigned")).toBe(direct.replace("sslmode=require", `sslmode=${want[t]}`));
      expect(withClientParams(base, t, "database", "selfsigned").match(/sslmode=/g)).toHaveLength(1);
    }
  });
  it("selfsigned: other parameters are kept", () => {
    expect(withClientParams("postgresql://a:b@h:1/d?x=1&sslmode=require&y=2", "drizzle", "database", "selfsigned"))
      .toBe("postgresql://a:b@h:1/d?x=1&sslmode=no-verify&y=2");
  });
  it("every other mode: unchanged", () => {
    const u = "postgresql://app:pw@db.exemple.fr:6432/app?sslmode=verify-full";
    for (const m of ["letsencrypt", "provided", "none", ""] as const) {
      for (const t of tools) expect(withClientParams(u, t, "database", m)).toBe(u);
    }
  });
});

describe("cache", () => {
  const url = "rediss://myapp:pw@vps-prod.exemple.fr:6380";
  const ca = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n";

  it("envFile with a cache adds REDIS_URL, quoted like the others", () => {
    const env = envFile("a", "b", { url });
    expect(env).toBe(`DATABASE_URL="a"\nDIRECT_URL="b"\nREDIS_URL="${url}"`);
    expect(env).toContain('REDIS_URL="rediss://');
    expect(env).not.toContain("REDIS_CA");
  });
  // REDIS_CA (several lines) is given on its own: a paste of it in Vercel's
  // .env import is not verified.
  it("envFile with a self-signed cache: REDIS_URL only, never REDIS_CA nor rejectUnauthorized", () => {
    const env = envFile("a", "b", { url, ca } as { url: string });
    expect(env).toBe(`DATABASE_URL="a"\nDIRECT_URL="b"\nREDIS_URL="${url}"`);
    expect(env).not.toContain("REDIS_CA");
    expect(env).not.toContain("rejectUnauthorized");
  });
  it("cacheSnippet: the ioredis options measured in Task 3", () => {
    const code = cacheSnippet("myapp:", "letsencrypt");
    expect(code).toContain('import Redis from "ioredis"');
    expect(code).toContain("new Redis(process.env.REDIS_URL!, {");
    expect(code).toContain('keyPrefix: "myapp:"');
    expect(code).toContain("enableReadyCheck: false");
    expect(code).not.toContain("REDIS_CA");
  });
  it("cacheSnippet on a self-signed server: tls.ca from REDIS_CA", () => {
    const code = cacheSnippet("myapp:", "selfsigned");
    expect(code).toContain("tls: { ca: process.env.REDIS_CA },");
    expect(code.indexOf("keyPrefix")).toBeLessThan(code.indexOf("tls:"));
    expect(code.indexOf("tls:")).toBeLessThan(code.indexOf("  enableReadyCheck: false,"));
  });
  it("rateLimitSnippet: rate-limiter-flexible on the ioredis client, prefix from ioredis", () => {
    const code = rateLimitSnippet("myapp:");
    expect(code).toContain('import { RateLimiterRedis } from "rate-limiter-flexible"');
    expect(code).toContain('new RateLimiterRedis({ storeClient: redis, keyPrefix: "rl", points: 5, duration: 10 })');
    expect(code).toContain("myapp:rl:");
  });
  it("no cache snippet holds a URL or turns off certificate checks", () => {
    for (const m of ["letsencrypt", "provided", "selfsigned", "none", ""] as const) {
      for (const code of [cacheSnippet("myapp:", m), rateLimitSnippet("myapp:")]) {
        expect(code).not.toContain("rediss://");
        expect(code).not.toContain("rejectUnauthorized");
      }
    }
  });
});
