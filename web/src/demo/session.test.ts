import { afterEach, expect, test, vi } from "vitest";
import { dispatch } from "./router";
import { DEMO_EMAIL, sessionHooks } from "./session";

afterEach(() => vi.useRealTimers());

test("GET session: signed in as the demo admin, with a CSRF token", async () => {
  const res = await dispatch("GET", "/api/v1/session");
  expect(res.status).toBe(200);
  const body = await res.json();
  expect(body.email).toBe(DEMO_EMAIL);
  expect(DEMO_EMAIL).toBe("admin@example.com");
  expect(typeof body.csrfToken).toBe("string");
  expect(body.csrfToken.length).toBeGreaterThan(10);
});

test("POST session: any sign-in succeeds, as the demo admin", async () => {
  const res = await dispatch("POST", "/api/v1/session", JSON.stringify({ email: "me@x.io", password: "pw" }));
  expect(res.status).toBe(200);
  expect((await res.json()).email).toBe(DEMO_EMAIL);
});

test("POST session refuses what the Go refuses before the password check", async () => {
  const bad = await dispatch("POST", "/api/v1/session", JSON.stringify({ email: "a", password: 1 }));
  expect(bad.status).toBe(400);
  expect(await bad.json()).toEqual({ error: { code: "bad_request", message: "Invalid request." } });
  const long = await dispatch("POST", "/api/v1/session", JSON.stringify({ email: "a".repeat(255), password: "" }));
  expect(long.status).toBe(400);
  expect(await long.json()).toEqual({ error: { code: "bad_request", message: "Email or password too long." } });
});

test("DELETE session: 204, then the demo reloads signed in", async () => {
  vi.useFakeTimers();
  const reload = vi.fn();
  const prev = sessionHooks.reload;
  sessionHooks.reload = reload;
  try {
    const res = await dispatch("DELETE", "/api/v1/session");
    expect(res.status).toBe(204);
    expect(reload).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1000);
    expect(reload).toHaveBeenCalledTimes(1);
  } finally {
    sessionHooks.reload = prev;
  }
});
