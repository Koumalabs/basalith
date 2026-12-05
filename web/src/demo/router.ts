// Request router of the demo: the console's fetch calls to /api/ are answered
// here, in the browser, by handlers that the domain modules register (one
// module per domain, imported for its side effect by main.tsx). Patterns use
// the syntax of the Go ServeMux in internal/api: "/a/{name}/b", "{rest...}".

export type DemoRequest = {
  method: string;
  // Raw (still escaped) path, without the query string.
  path: string;
  // Wildcard values, unescaped.
  params: Record<string, string>;
  query: URLSearchParams;
  // Parsed JSON body; undefined when there is none.
  body: unknown;
  // The client's request: aborted when the console cancels it (the editor's
  // Stop). Only the SQL editor acts on it.
  signal?: AbortSignal;
};

export type DemoResponse = { status: number; body?: unknown; headers?: Record<string, string> };

export type Handler = (req: DemoRequest) => Promise<DemoResponse> | DemoResponse;

type Segment = { literal: string } | { param: string; rest: boolean };
type Route = { method: string; segments: Segment[]; handler: Handler };

const routes: Route[] = [];

function parsePattern(pattern: string): Segment[] {
  if (!pattern.startsWith("/")) throw new Error(`demo route must start with /: ${pattern}`);
  const parts = pattern.slice(1).split("/");
  return parts.map((p, i) => {
    const m = /^\{([A-Za-z_][A-Za-z0-9_]*)(\.\.\.)?\}$/.exec(p);
    if (!m) return { literal: p };
    if (m[2] && i !== parts.length - 1) throw new Error(`{${m[1]}...} must end the pattern: ${pattern}`);
    return { param: m[1], rest: Boolean(m[2]) };
  });
}

export function route(method: string, pattern: string, h: Handler): void {
  routes.push({ method: method.toUpperCase(), segments: parsePattern(pattern), handler: h });
}

// Test helper: forget every route.
export function clearRoutes(): void {
  routes.length = 0;
}

export function ok(body: unknown, headers?: Record<string, string>): DemoResponse {
  return { status: 200, body, headers };
}

export function noContent(): DemoResponse {
  return { status: 204 };
}

// The error body of internal/api/errors.go: {"error":{"code","message"}}.
export function fail(status: number, code: string, message: string, headers?: Record<string, string>): DemoResponse {
  return { status, body: { error: { code, message } }, headers };
}

function decode(s: string): string {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
}

// Returns the params when the route matches, and a specificity key: a literal
// segment beats a wildcard at the first position where two routes differ, as
// in the Go ServeMux for the patterns the API uses.
function match(r: Route, parts: string[]): { params: Record<string, string>; key: string } | null {
  const params: Record<string, string> = {};
  let key = "";
  for (let i = 0; i < r.segments.length; i++) {
    const s = r.segments[i];
    if ("literal" in s) {
      if (parts[i] !== s.literal) return null;
      key += "2";
      continue;
    }
    if (s.rest) {
      if (i > parts.length) return null;
      params[s.param] = parts.slice(i).map(decode).join("/");
      return { params, key: key + "0" };
    }
    if (i >= parts.length || parts[i] === "") return null;
    params[s.param] = decode(parts[i]);
    key += "1";
  }
  return parts.length === r.segments.length ? { params, key } : null;
}

function find(method: string, path: string) {
  const parts = path.slice(1).split("/");
  let best: { route: Route; params: Record<string, string>; key: string } | null = null;
  for (const r of routes) {
    if (r.method !== method && !(method === "HEAD" && r.method === "GET")) continue;
    const m = match(r, parts);
    if (m && (!best || m.key > best.key)) best = { route: r, ...m };
  }
  return best;
}

function toResponse(r: DemoResponse): Response {
  const headers = new Headers(r.headers);
  if (r.status === 204 || r.body === undefined) return new Response(null, { status: r.status, headers });
  // A file (certificate.pem): a text body with its own Content-Type.
  if (typeof r.body === "string" && headers.has("Content-Type")) return new Response(r.body, { status: r.status, headers });
  headers.set("Content-Type", "application/json; charset=utf-8");
  return new Response(JSON.stringify(r.body), { status: r.status, headers });
}

// Answers one API request. url: a path ("/api/v1/...?x=1") or an absolute URL.
export async function dispatch(method: string, url: string, body?: string | null, signal?: AbortSignal): Promise<Response> {
  const u = new URL(url, "http://demo.invalid");
  const m = method.toUpperCase();
  const hit = find(m, u.pathname);
  // internal/api/api.go: the catch-all "/api/v1/" answers any unknown route
  // (a wrong method on a known path included).
  if (!hit) return toResponse(fail(404, "bad_request", "Unknown route."));

  let parsed: unknown = undefined;
  if (body !== undefined && body !== null && body !== "") {
    try {
      parsed = JSON.parse(body);
    } catch {
      return toResponse(fail(400, "bad_request", "Invalid request."));
    }
  }
  try {
    const res = await hit.route.handler({
      method: m,
      path: u.pathname,
      params: hit.params,
      query: u.searchParams,
      body: parsed,
      signal,
    });
    return toResponse(res);
  } catch (e) {
    console.error("demo API handler failed", m, u.pathname, e);
    return toResponse(fail(500, "internal", "Internal error, see the console log."));
  }
}

function abortError(): DOMException {
  return new DOMException("The operation was aborted.", "AbortError");
}

function wait(ms: number, signal?: AbortSignal | null): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) return reject(abortError());
    const t = setTimeout(() => {
      signal?.removeEventListener("abort", onAbort);
      resolve();
    }, ms);
    function onAbort() {
      clearTimeout(t);
      reject(abortError());
    }
    signal?.addEventListener("abort", onAbort, { once: true });
  });
}

function untilAborted<T>(p: Promise<T>, signal?: AbortSignal | null): Promise<T> {
  if (!signal) return p;
  return new Promise<T>((resolve, reject) => {
    if (signal.aborted) return reject(abortError());
    const onAbort = () => reject(abortError());
    signal.addEventListener("abort", onAbort, { once: true });
    p.then(resolve, reject).finally(() => signal.removeEventListener("abort", onAbort));
  });
}

// Latency of a small server, so that the loading states show.
const defaultDelay = () => 40 + Math.random() * 120;

let original: typeof fetch | null = null;

// Replaces window.fetch: same-origin /api/ requests are answered by dispatch,
// after a short delay; everything else goes to the real fetch.
export function installFetch(opts: { delay?: () => number } = {}): void {
  if (original) return;
  const real = window.fetch;
  original = real;
  const delay = opts.delay ?? defaultDelay;
  window.fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const req = input instanceof Request ? input : null;
    const href = req ? req.url : input instanceof URL ? input.href : String(input);
    const u = new URL(href, window.location.href);
    if (u.origin !== window.location.origin || !u.pathname.startsWith("/api/")) {
      return real.call(window, input, init);
    }
    const method = init?.method ?? req?.method ?? "GET";
    const signal = init?.signal ?? req?.signal;
    let body: string | null | undefined;
    if (init?.body !== undefined && init.body !== null) body = String(init.body);
    else if (req && req.body) body = await req.text();
    await wait(delay(), signal);
    // As a real fetch: an abort rejects at once, the handler goes on.
    return untilAborted(dispatch(method, u.pathname + u.search, body, signal ?? undefined), signal);
  };
}

// Test helper: puts the real fetch back.
export function uninstallFetch(): void {
  if (!original) return;
  window.fetch = original;
  original = null;
}
