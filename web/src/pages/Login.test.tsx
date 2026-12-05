import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { SessionProvider } from "../session";
import { api } from "../api";
import Login, { safeNext } from "./Login";

function json(status: number, body: unknown, headers: Record<string, string> = {}) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json", ...headers },
  });
}

function Where() {
  const l = useLocation();
  return <div data-testid="where">{l.pathname + l.search}</div>;
}

function setup(url: string) {
  return render(
    <MemoryRouter initialEntries={[url]}>
      <SessionProvider>
        <Where />
        <Routes>
          <Route path="/login" element={<Login />} />
          <Route path="*" element={<div>page</div>} />
        </Routes>
      </SessionProvider>
    </MemoryRouter>,
  );
}

async function fill() {
  const user = userEvent.setup();
  await user.type(await screen.findByLabelText("Email"), "a@b.fr");
  await user.type(screen.getByLabelText("Password"), "password12");
  await user.click(screen.getByRole("button", { name: "Sign in" }));
}

describe("Login", () => {
  const fetchMock = vi.fn();
  beforeEach(() => {
    fetchMock.mockReset();
    vi.stubGlobal("fetch", fetchMock);
    api.setCsrf(null);
  });
  afterEach(() => vi.unstubAllGlobals());

  it("429: shows the server message, without recomputing the duration", async () => {
    fetchMock.mockImplementation(async (_url: string, init?: RequestInit) =>
      init?.method === "POST"
        ? json(429, { error: { code: "rate_limited", message: "Too many sign-ins in progress, try again in a few seconds." } }, { "Retry-After": "5" })
        : json(401, { error: { code: "unauthorized", message: "Sign-in required." } }),
    );
    setup("/login");
    await fill();
    expect(await screen.findByRole("alert")).toHaveTextContent("Too many sign-ins in progress, try again in a few seconds.");
    expect(screen.getByRole("alert")).not.toHaveTextContent("min");
  });

  it("shows the server message if Retry-After is missing", async () => {
    fetchMock.mockImplementation(async (_url: string, init?: RequestInit) =>
      init?.method === "POST"
        ? json(429, { error: { code: "rate_limited", message: "Too many attempts. Try again in 3 min." } })
        : json(401, { error: { code: "unauthorized", message: "Sign-in required." } }),
    );
    setup("/login");
    await fill();
    expect(await screen.findByRole("alert")).toHaveTextContent("Too many attempts. Try again in 3 min.");
  });

  it("next=//evil.example is ignored", async () => {
    fetchMock.mockImplementation(async (_url: string, init?: RequestInit) =>
      init?.method === "POST"
        ? json(200, { email: "a@b.fr", csrfToken: "t" })
        : json(401, { error: { code: "unauthorized", message: "Sign-in required." } }),
    );
    setup("/login?next=//evil.example");
    await fill();
    expect(await screen.findByText("page")).toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/$/);
  });

  it("next=/projects/x is followed", async () => {
    fetchMock.mockImplementation(async (_url: string, init?: RequestInit) =>
      init?.method === "POST"
        ? json(200, { email: "a@b.fr", csrfToken: "t" })
        : json(401, { error: { code: "unauthorized", message: "Sign-in required." } }),
    );
    setup("/login?next=/projects/x");
    await fill();
    expect(await screen.findByText("page")).toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent("/projects/x");
  });
});

describe("Login, session already open", () => {
  afterEach(() => vi.unstubAllGlobals());

  it.each([
    ["/login?next=/projects/x", "/projects/x"],
    ["/login", "/"],
    ["/login?next=//evil.example", "/"],
  ])("%s redirige vers %s", async (url, want) => {
    vi.stubGlobal("fetch", vi.fn(async () => json(200, { email: "a@b.fr", csrfToken: "t" })));
    setup(url);
    expect(await screen.findByText("page")).toBeInTheDocument();
    expect(screen.getByTestId("where").textContent).toBe(want);
    expect(screen.queryByLabelText("Email")).not.toBeInTheDocument();
  });
});

describe("safeNext", () => {
  it("keeps an internal path, with query", () => {
    expect(safeNext("/projects/x?a=1#h")).toBe("/projects/x?a=1#h");
  });
  it.each(["/\t/evil", "/\\evil", "//evil.example", "https://evil.example", "", null, "/\n/evil"])(
    "rejette %j",
    (s) => expect(safeNext(s)).toBe("/"),
  );
  it.each(["/%2F%2Fevil", "/%5Cevil"])("%s stays on the same origin", (s) => {
    const r = safeNext(s);
    expect(r.startsWith("/") && !r.startsWith("//")).toBe(true);
    expect(new URL(r, window.location.origin).origin).toBe(window.location.origin);
  });
});
