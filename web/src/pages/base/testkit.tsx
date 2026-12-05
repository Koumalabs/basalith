import { vi } from "vitest";
import { render } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import type { ReactElement } from "react";

export function json(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

// Without a collector, /status/* falls on the fallback route: 404 `bad_request`.
export const NO_COLLECTOR = { error: { code: "bad_request", message: "Unknown route." } };
export const NOT_FOUND = { error: { code: "not_found", message: "Not found." } };
export const UNKNOWN_BASE = { error: { code: "project_not_found", message: "No project ghost." } };

const server = { publicHost: "db.exemple.fr", poolerPort: 6543 };

// Fake server: `status` answers the /status/* routes, the rest is the project.
export function mockApi(status: (url: string) => Response) {
  const f = vi.fn<(url: string, init?: RequestInit) => Promise<Response>>(async (url) => {
    const u = String(url);
    if (u.includes("/status/")) return status(u);
    if (u.endsWith("/server")) return json(200, server);
    return json(200, { project: { name: "x", status: "healthy", statusReason: "" } });
  });
  vi.stubGlobal("fetch", f);
  return f;
}

export const statusCalls = (f: ReturnType<typeof mockApi>) =>
  f.mock.calls.map((c) => String(c[0])).filter((u) => u.includes("/status/"));

export function renderRoute(path: string, route: string, page: ReactElement) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path={route} element={page} />
      </Routes>
    </MemoryRouter>,
  );
}
