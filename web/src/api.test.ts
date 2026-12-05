import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, ApiError } from "./api";

function json(status: number, body: unknown, headers: Record<string, string> = {}) {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json", ...headers },
  });
}

describe("api", () => {
  const fetchMock = vi.fn();
  beforeEach(() => {
    fetchMock.mockReset();
    vi.stubGlobal("fetch", fetchMock);
    api.setCsrf(null);
    api.onUnauthorized(null);
  });
  afterEach(() => vi.unstubAllGlobals());

  const headersOf = (call: number) =>
    new Headers((fetchMock.mock.calls[call][1] as RequestInit).headers);

  it("sends the CSRF token on POST and DELETE, not on GET", async () => {
    api.setCsrf("tok123");
    fetchMock.mockImplementation(async () => json(200, {}));
    await api.get("/api/v1/projects");
    await api.post("/api/v1/projects", { name: "x" });
    await api.del("/api/v1/session");
    expect(headersOf(0).get("X-CSRF-Token")).toBeNull();
    expect(headersOf(1).get("X-CSRF-Token")).toBe("tok123");
    expect(headersOf(2).get("X-CSRF-Token")).toBe("tok123");
    expect((fetchMock.mock.calls[0][1] as RequestInit).credentials).toBe("same-origin");
  });

  it("marks poll requests with X-Basalith-Poll", async () => {
    fetchMock.mockImplementation(async () => json(200, {}));
    await api.get("/api/v1/projects");
    await api.get("/api/v1/projects", { poll: true });
    expect(headersOf(0).get("X-Basalith-Poll")).toBeNull();
    expect(headersOf(1).get("X-Basalith-Poll")).toBe("1");
  });

  it("403 csrf: fetches the new token once and replays", async () => {
    api.setCsrf("expired");
    fetchMock
      .mockResolvedValueOnce(json(403, { error: { code: "csrf", message: "Missing or invalid CSRF token." } }))
      .mockResolvedValueOnce(json(200, { email: "a@b.fr", csrfToken: "fresh" }))
      .mockResolvedValueOnce(json(201, { ok: true }));
    await expect(api.post("/api/v1/projects", { name: "x" })).resolves.toEqual({ ok: true });
    expect(fetchMock).toHaveBeenCalledTimes(3);
    expect(fetchMock.mock.calls[1][0]).toBe("/api/v1/session");
    expect((fetchMock.mock.calls[1][1] as RequestInit).method).toBe("GET");
    expect(headersOf(0).get("X-CSRF-Token")).toBe("expired");
    expect(headersOf(2).get("X-CSRF-Token")).toBe("fresh");
    expect((fetchMock.mock.calls[2][1] as RequestInit).body).toBe(JSON.stringify({ name: "x" }));
    // The new token also serves the following requests.
    fetchMock.mockResolvedValueOnce(json(204, undefined));
    await api.del("/api/v1/projects/x");
    expect(headersOf(3).get("X-CSRF-Token")).toBe("fresh");
  });

  it("403 csrf twice: a single retry, then the error", async () => {
    api.setCsrf("expired");
    const csrf403 = () => json(403, { error: { code: "csrf", message: "Missing or invalid CSRF token." } });
    fetchMock
      .mockResolvedValueOnce(csrf403())
      .mockResolvedValueOnce(json(200, { email: "a@b.fr", csrfToken: "fresh" }))
      .mockResolvedValueOnce(csrf403());
    const err = await api.del("/api/v1/projects/x").catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.code).toBe("csrf");
    expect(fetchMock).toHaveBeenCalledTimes(3);
  });

  it("403 csrf: no retry for the login nor for another 403", async () => {
    fetchMock.mockResolvedValue(json(403, { error: { code: "csrf", message: "Request from another origin refused." } }));
    await expect(api.post("/api/v1/session", {})).rejects.toBeInstanceOf(ApiError);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    fetchMock.mockReset();
    fetchMock.mockResolvedValue(json(403, { error: { code: "not_a_project", message: "boutique is not a Basalith project." } }));
    await expect(api.post("/api/v1/projects", {})).rejects.toBeInstanceOf(ApiError);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("403 csrf: if the session is lost, throws the error", async () => {
    api.setCsrf("expired");
    fetchMock
      .mockResolvedValueOnce(json(403, { error: { code: "csrf", message: "Missing or invalid CSRF token." } }))
      .mockResolvedValueOnce(json(401, { error: { code: "unauthorized", message: "Sign-in required." } }));
    await expect(api.post("/api/v1/projects", {})).rejects.toBeInstanceOf(ApiError);
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("redirects to /login on 401", async () => {
    const cb = vi.fn();
    api.onUnauthorized(cb);
    api.setCsrf("tok123");
    fetchMock.mockResolvedValue(
      json(401, { error: { code: "unauthorized", message: "Sign-in required." } }),
    );
    await expect(api.get("/api/v1/projects")).rejects.toBeInstanceOf(ApiError);
    expect(cb).toHaveBeenCalledTimes(1);
    await api.post("/api/v1/x").catch(() => {});
    expect(headersOf(1).get("X-CSRF-Token")).toBeNull();
  });

  it("does not call the callback on the 401 of POST /api/v1/session", async () => {
    const cb = vi.fn();
    api.onUnauthorized(cb);
    api.setCsrf("tok123");
    fetchMock.mockResolvedValue(
      json(401, { error: { code: "unauthorized", message: "Wrong email or password." } }),
    );
    await expect(api.post("/api/v1/session", {})).rejects.toBeInstanceOf(ApiError);
    expect(cb).not.toHaveBeenCalled();
  });

  it("turns {error:{code,message}} into an ApiError", async () => {
    fetchMock.mockResolvedValue(
      json(409, { error: { code: "project_exists", message: "Project monapp already exists." } }, { "Retry-After": "30" }),
    );
    const err = await api.post("/api/v1/projects", {}).catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 409, code: "project_exists", message: "Project monapp already exists.", retryAfter: 30 });
  });

  it("returns undefined on 204", async () => {
    fetchMock.mockResolvedValue(new Response(null, { status: 204 }));
    await expect(api.del("/api/v1/session")).resolves.toBeUndefined();
  });
});

describe("api guards", () => {
  const fetchMock = vi.fn();
  beforeEach(() => {
    fetchMock.mockReset();
    vi.stubGlobal("fetch", fetchMock);
  });
  afterEach(() => vi.unstubAllGlobals());

  it("non-JSON 2xx -> ApiError", async () => {
    fetchMock.mockResolvedValue(new Response("<html>", { status: 200 }));
    await expect(api.get("/api/v1/x")).rejects.toBeInstanceOf(ApiError);
  });

  it("refuses a path outside /api/", async () => {
    api.setCsrf("t");
    await expect(api.post("https://evil.example/api/x")).rejects.toThrow();
    await expect(api.post("//evil.example/api/")).rejects.toThrow();
    await expect(api.get("/other")).rejects.toThrow();
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
