export class ApiError extends Error {
  status: number;
  code: string;
  retryAfter: number | null;

  constructor(status: number, code: string, message: string, retryAfter: number | null = null) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.retryAfter = retryAfter;
  }
}

// The CSRF token lives in memory only: never in localStorage/sessionStorage.
let csrf: string | null = null;
let unauthorizedCb: (() => void) | null = null;

const SESSION_PATH = "/api/v1/session";

// poll: request of the periodic poll, which does not extend the session.
type GetOptions = { skipUnauthorized?: boolean; signal?: AbortSignal; poll?: boolean };

async function request<T>(
  method: string,
  path: string,
  body?: unknown,
  opts: GetOptions = {},
  retried = false,
): Promise<T> {
  // The CSRF token must never go anywhere but to the console API.
  if (!path.startsWith("/api/") || path.startsWith("//")) {
    throw new Error(`API path refused: ${path}`);
  }
  const headers: Record<string, string> = { Accept: "application/json" };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (opts.poll) headers["X-Basalith-Poll"] = "1";
  const unsafe = method !== "GET" && method !== "HEAD" && method !== "OPTIONS";
  if (unsafe && csrf) {
    headers["X-CSRF-Token"] = csrf;
  }

  let res: Response;
  try {
    res = await fetch(path, {
      method,
      headers,
      credentials: "same-origin",
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: opts.signal,
    });
  } catch (e) {
    if ((e as Error)?.name === "AbortError") throw e;
    throw new ApiError(0, "network", "Console unreachable. Check that `basalith console` is running.");
  }

  if (res.ok) {
    if (res.status === 204) return undefined as T;
    try {
      return (await res.json()) as T;
    } catch {
      throw new ApiError(res.status, "bad_response", "Unexpected response from the console.");
    }
  }

  let code = "internal";
  let message = "Unexpected error.";
  try {
    const data = await res.json();
    if (data?.error) {
      code = String(data.error.code ?? code);
      message = String(data.error.message ?? message);
    }
  } catch {
    /* non-JSON body: we keep the default message */
  }
  const ra = Number.parseInt(res.headers.get("Retry-After") ?? "", 10);
  const err = new ApiError(res.status, code, message, Number.isFinite(ra) ? ra : null);

  // Stale CSRF token (session reopened in another tab): we fetch
  // the current token once, then replay the request. Not for the
  // login itself, which has no session yet.
  const isLogin = method === "POST" && path === SESSION_PATH;
  if (res.status === 403 && code === "csrf" && unsafe && !retried && !isLogin) {
    const s = await request<{ csrfToken: string }>("GET", SESSION_PATH, undefined, { signal: opts.signal });
    csrf = s.csrfToken;
    return request<T>(method, path, body, opts, true);
  }

  if (res.status === 401 && !opts.skipUnauthorized && !isLogin) {
    csrf = null;
    unauthorizedCb?.();
  }
  throw err;
}

export const api = {
  get: <T>(path: string, opts?: GetOptions) =>
    request<T>("GET", path, undefined, opts),
  post: <T>(path: string, body?: unknown, opts?: GetOptions) => request<T>("POST", path, body, opts),
  patch: <T>(path: string, body?: unknown, opts?: GetOptions) => request<T>("PATCH", path, body, opts),
  put: <T>(path: string, body?: unknown, opts?: GetOptions) => request<T>("PUT", path, body, opts),
  del: <T = void>(path: string, body?: unknown, opts?: GetOptions) => request<T>("DELETE", path, body, opts),
  setCsrf(token: string | null) {
    csrf = token;
  },
  onUnauthorized(cb: (() => void) | null) {
    unauthorizedCb = cb;
  },
};
