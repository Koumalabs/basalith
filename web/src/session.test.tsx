import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Link, MemoryRouter, Route, Routes, useLocation } from "react-router";
import { SessionProvider, useSession } from "./session";
import { api } from "./api";

function json(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}
const unauth = () => json(401, { error: { code: "unauthorized", message: "Sign-in required." } });

function Probe() {
  const l = useLocation();
  const { email, login } = useSession();
  return (
    <div>
      <div data-testid="where">{l.pathname + l.search}</div>
      <div data-testid="email">{email ?? "-"}</div>
      <Link to="/a">a</Link>
      <Link to="/b">b</Link>
      <Link to="/c">c</Link>
      <button onClick={() => void login("a@b.fr", "x")}>login</button>
      <button onClick={() => void api.get("/api/v1/projects").catch(() => {})}>call</button>
    </div>
  );
}

function setup() {
  return render(
    <MemoryRouter initialEntries={["/"]}>
      <SessionProvider>
        <Routes>
          <Route path="*" element={<Probe />} />
        </Routes>
      </SessionProvider>
    </MemoryRouter>,
  );
}

describe("session", () => {
  const fetchMock = vi.fn();
  beforeEach(() => {
    fetchMock.mockReset();
    vi.stubGlobal("fetch", fetchMock);
    api.setCsrf(null);
  });
  afterEach(() => vi.unstubAllGlobals());

  const sessionCalls = () => fetchMock.mock.calls.filter((c) => c[0] === "/api/v1/session").length;

  it("a 401 after navigation redirects to /login?next=", async () => {
    fetchMock.mockImplementation(async (url: string) =>
      url === "/api/v1/session" ? json(200, { email: "a@b.fr", csrfToken: "t" }) : unauth(),
    );
    const user = userEvent.setup();
    setup();
    await waitFor(() => expect(screen.getByTestId("email")).toHaveTextContent("a@b.fr"));
    await user.click(screen.getByText("a"));
    await user.click(screen.getByText("call"));
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent("/login?next=%2Fa"));
  });

  it("a 401 clears the SQL kept in the browser", async () => {
    fetchMock.mockImplementation(async (url: string) =>
      url === "/api/v1/session" ? json(200, { email: "a@b.fr", csrfToken: "t" }) : unauth(),
    );
    localStorage.setItem("basalith.sql.draft.a%40b.fr|p", "select 1");
    localStorage.setItem("autre", "garde");
    const user = userEvent.setup();
    setup();
    await waitFor(() => expect(screen.getByTestId("email")).toHaveTextContent("a@b.fr"));
    await user.click(screen.getByText("call"));
    await waitFor(() => expect(localStorage.getItem("basalith.sql.draft.a%40b.fr|p")).toBeNull());
    expect(localStorage.getItem("autre")).toBe("garde");
    localStorage.clear();
  });

  it("a single GET /session over 3 navigations", async () => {
    fetchMock.mockImplementation(async () => json(200, { email: "a@b.fr", csrfToken: "t" }));
    const user = userEvent.setup();
    setup();
    await waitFor(() => expect(screen.getByTestId("email")).toHaveTextContent("a@b.fr"));
    await user.click(screen.getByText("a"));
    await user.click(screen.getByText("b"));
    await user.click(screen.getByText("c"));
    expect(screen.getByTestId("where")).toHaveTextContent("/c");
    expect(sessionCalls()).toBe(1);
  });

  it("a late 401 from the initial GET does not sign out after a login", async () => {
    let resolveInitial: (r: Response) => void = () => {};
    fetchMock.mockImplementation((url: string, init?: RequestInit) => {
      if (url === "/api/v1/session" && init?.method === "POST")
        return Promise.resolve(json(200, { email: "a@b.fr", csrfToken: "t" }));
      if (url === "/api/v1/session") return new Promise<Response>((r) => (resolveInitial = r));
      return Promise.resolve(unauth());
    });
    const user = userEvent.setup();
    setup();
    await user.click(screen.getByText("login"));
    await waitFor(() => expect(screen.getByTestId("email")).toHaveTextContent("a@b.fr"));
    await act(async () => resolveInitial(unauth()));
    expect(screen.getByTestId("email")).toHaveTextContent("a@b.fr");
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/$/);
  });
});
