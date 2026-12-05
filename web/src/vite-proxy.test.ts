// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { ProxyOptions } from "vite";
import config from "../vite.config";

// npm run dev: the server refuses (403 csrf) an Origin different from its Host.
// The proxy rewrites Host (changeOrigin); it must rewrite Origin too.
describe("development proxy", () => {
  const proxy = (config as { server?: { proxy?: Record<string, ProxyOptions> } }).server?.proxy?.["/api"];

  function run(origin: string | undefined) {
    const handlers: Record<string, (req: unknown) => void> = {};
    const fakeProxy = { on: (ev: string, fn: (req: unknown) => void) => { handlers[ev] = fn; } };
    const headers: Record<string, string> = origin === undefined ? {} : { origin };
    const req = {
      getHeader: (k: string) => headers[k.toLowerCase()],
      setHeader: (k: string, v: string) => { headers[k.toLowerCase()] = v; },
    };
    proxy?.configure?.(fakeProxy as never, proxy);
    handlers.proxyReq?.(req);
    return headers;
  }

  it("targets the console with changeOrigin", () => {
    expect(proxy?.target).toBe("http://127.0.0.1:7400");
    expect(proxy?.changeOrigin).toBe(true);
  });

  it("rewrites Origin to the target", () => {
    expect(run("http://localhost:5173").origin).toBe("http://127.0.0.1:7400");
  });

  it("does not add a missing Origin", () => {
    expect(run(undefined).origin).toBeUndefined();
  });
});
