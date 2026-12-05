import { vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import type { ReactElement } from "react";

// Test helpers for the Structure pages: a fake server that answers per route
// (`/db/<route>`), and the page mounted at its address with a witness of the
// address and of the navigation state.

export function json(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

export function mockDb(routes: Record<string, unknown>) {
  const f = vi.fn<(url: string, init?: RequestInit) => Promise<Response>>(async (url) => {
    const m = /\/db\/([a-z]+)$/.exec(String(url));
    if (m && m[1] in routes) return json(200, routes[m[1]]);
    return json(404, { error: { code: "not_found", message: "Not found." } });
  });
  vi.stubGlobal("fetch", f);
  return f;
}

function Where() {
  const l = useLocation();
  return <p data-testid="where">{`${l.pathname}${l.search}|${JSON.stringify(l.state ?? null)}`}</p>;
}

export function renderPage(path: string, route: string, page: ReactElement) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path={route} element={<>{page}<Where /></>} />
        <Route path="*" element={<Where />} />
      </Routes>
    </MemoryRouter>,
  );
}

export const where = () => screen.getByTestId("where").textContent ?? "";
