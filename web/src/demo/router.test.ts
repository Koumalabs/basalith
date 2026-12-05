import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { clearRoutes, dispatch, fail, installFetch, noContent, ok, route, uninstallFetch } from "./router";

afterEach(() => {
  clearRoutes();
  uninstallFetch();
});

describe("dispatch", () => {
  test("pattern params are decoded, query parsed, JSON body passed", async () => {
    const seen = vi.fn();
    route("POST", "/api/v1/projects/{name}/db/tables/{schema}/{table}/rows", (req) => {
      seen(req);
      return ok({ ok: true });
    });
    const res = await dispatch(
      "POST",
      "/api/v1/projects/shop/db/tables/public/order%2Fitems/rows?limit=50&sort=id",
      JSON.stringify({ values: { id: 1 } }),
    );
    expect(res.status).toBe(200);
    expect(res.headers.get("Content-Type")).toContain("application/json");
    expect(await res.json()).toEqual({ ok: true });
    const req = seen.mock.calls[0][0];
    expect(req.method).toBe("POST");
    expect(req.path).toBe("/api/v1/projects/shop/db/tables/public/order%2Fitems/rows");
    expect(req.params).toEqual({ name: "shop", schema: "public", table: "order/items" });
    expect(req.query.get("limit")).toBe("50");
    expect(req.query.get("sort")).toBe("id");
    expect(req.body).toEqual({ values: { id: 1 } });
  });

  test("the method is part of the route", async () => {
    route("GET", "/api/v1/session", () => ok({ m: "get" }));
    route("DELETE", "/api/v1/session", () => noContent());
    expect(await (await dispatch("GET", "/api/v1/session")).json()).toEqual({ m: "get" });
    const del = await dispatch("DELETE", "/api/v1/session");
    expect(del.status).toBe(204);
    expect(await del.text()).toBe("");
  });

  test("a literal segment wins over a wildcard, whatever the order", async () => {
    route("GET", "/api/v1/projects/{name}", (r) => ok({ project: r.params.name }));
    route("GET", "/api/v1/projects/new", () => ok({ literal: true }));
    expect(await (await dispatch("GET", "/api/v1/projects/new")).json()).toEqual({ literal: true });
    expect(await (await dispatch("GET", "/api/v1/projects/shop")).json()).toEqual({ project: "shop" });
  });

  test("a {rest...} wildcard takes the end of the path", async () => {
    route("GET", "/api/v1/files/{rest...}", (r) => ok(r.params));
    expect(await (await dispatch("GET", "/api/v1/files/a/b%20c")).json()).toEqual({ rest: "a/b c" });
  });

  test("unknown route: 404 with the Go body", async () => {
    route("GET", "/api/v1/session", () => ok({}));
    for (const [m, p] of [["GET", "/api/v1/nope"], ["PUT", "/api/v1/session"]]) {
      const res = await dispatch(m, p);
      expect(res.status).toBe(404);
      expect(await res.json()).toEqual({ error: { code: "bad_request", message: "Unknown route." } });
    }
  });

  test("fail() writes the error body and its headers", async () => {
    route("POST", "/api/v1/projects", () =>
      fail(429, "rate_limited", "Too many attempts. Try again in 1 min.", { "Retry-After": "60" }),
    );
    const res = await dispatch("POST", "/api/v1/projects", "{}");
    expect(res.status).toBe(429);
    expect(res.headers.get("Retry-After")).toBe("60");
    expect(await res.json()).toEqual({
      error: { code: "rate_limited", message: "Too many attempts. Try again in 1 min." },
    });
  });

  test("a body that is not JSON: 400 bad_request", async () => {
    route("POST", "/api/v1/projects", (r) => ok(r.body));
    const res = await dispatch("POST", "/api/v1/projects", "{not json");
    expect(res.status).toBe(400);
    expect(await res.json()).toEqual({ error: { code: "bad_request", message: "Invalid request." } });
  });

  test("a handler that throws: 500 internal, like writeInternal", async () => {
    const err = vi.spyOn(console, "error").mockImplementation(() => {});
    route("GET", "/api/v1/server", () => {
      throw new Error("boom");
    });
    const res = await dispatch("GET", "/api/v1/server");
    expect(res.status).toBe(500);
    expect(await res.json()).toEqual({ error: { code: "internal", message: "Internal error, see the console log." } });
    err.mockRestore();
  });

  test("async handlers are awaited", async () => {
    route("GET", "/api/v1/server", async () => ok({ later: 1 }));
    expect(await (await dispatch("GET", "/api/v1/server")).json()).toEqual({ later: 1 });
  });
});

describe("installFetch", () => {
  let real: ReturnType<typeof vi.fn>;
  beforeEach(() => {
    real = vi.fn(async () => new Response("real"));
    window.fetch = real as unknown as typeof fetch;
  });

  test("API paths go to dispatch, other URLs to the original fetch", async () => {
    route("POST", "/api/v1/session", (r) => ok({ got: r.body }));
    installFetch({ delay: () => 0 });

    const api = await fetch("/api/v1/session", { method: "POST", body: JSON.stringify({ email: "a@b.c" }) });
    expect(await api.json()).toEqual({ got: { email: "a@b.c" } });

    const asset = await fetch("/demo/assets/app.js");
    expect(await asset.text()).toBe("real");
    await fetch("https://example.com/api/v1/session");
    expect(real).toHaveBeenCalledTimes(2);
  });

  test("a Request object and a same-origin absolute URL are dispatched", async () => {
    route("PATCH", "/api/v1/pool/settings", (r) => ok({ body: r.body, q: r.query.get("x") }));
    installFetch({ delay: () => 0 });
    const req = new Request(`${location.origin}/api/v1/pool/settings?x=1`, { method: "PATCH", body: '{"a":1}' });
    expect(await (await fetch(req)).json()).toEqual({ body: { a: 1 }, q: "1" });
    expect(real).not.toHaveBeenCalled();
  });

  test("an aborted request rejects with AbortError", async () => {
    route("GET", "/api/v1/server", () => ok({}));
    installFetch({ delay: () => 50 });
    const ctl = new AbortController();
    const p = fetch("/api/v1/server", { signal: ctl.signal });
    ctl.abort();
    await expect(p).rejects.toMatchObject({ name: "AbortError" });
  });

  test("the default delay is between 40 and 160 ms", async () => {
    vi.useFakeTimers();
    try {
      route("GET", "/api/v1/server", () => ok({}));
      installFetch();
      let done = false;
      const p = fetch("/api/v1/server").then(() => (done = true));
      await vi.advanceTimersByTimeAsync(39);
      expect(done).toBe(false);
      await vi.advanceTimersByTimeAsync(130);
      await p;
      expect(done).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });
});
