// Session of the demo (internal/api/session.go): always signed in. Signing
// out reloads the demo, which signs in again.
import { fail, noContent, ok, route } from "./router";

export const DEMO_EMAIL = "admin@example.com";
const CSRF_TOKEN = "demo-csrf-0b7c1f4e9a2d4c58";

// Same limits as the Go (maxEmailLen, maxPasswordLen).
const MAX_EMAIL = 254;
const MAX_PASSWORD = 1024;

export const sessionHooks = {
  reload: () => window.location.assign(import.meta.env.BASE_URL),
};

const session = () => ({ email: DEMO_EMAIL, csrfToken: CSRF_TOKEN });

route("GET", "/api/v1/session", () => ok(session()));

route("POST", "/api/v1/session", ({ body }) => {
  const b = body as { email?: unknown; password?: unknown } | null;
  if (
    !b ||
    typeof b !== "object" ||
    Array.isArray(b) ||
    Object.keys(b).some((k) => k !== "email" && k !== "password") ||
    (b.email !== undefined && typeof b.email !== "string") ||
    (b.password !== undefined && typeof b.password !== "string")
  ) {
    return fail(400, "bad_request", "Invalid request.");
  }
  const email = (b.email as string | undefined) ?? "";
  const password = (b.password as string | undefined) ?? "";
  if (email.length > MAX_EMAIL || password.length > MAX_PASSWORD) {
    return fail(400, "bad_request", "Email or password too long.");
  }
  return ok(session());
});

route("DELETE", "/api/v1/session", () => {
  // The console goes to /login on its own; the reload brings the visitor
  // back to the home page, signed in, with fresh data.
  setTimeout(() => sessionHooks.reload(), 300);
  return noContent();
});
