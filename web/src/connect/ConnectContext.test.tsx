import { useEffect } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from "react-router";
import type { NavigateFunction } from "react-router";
import { ConnectProvider, ConnectRedirect, useConnect } from "./ConnectContext";
import { NewDatabaseProvider } from "../pages/NewDatabaseContext";
import CommandPalette from "../layout/CommandPalette";
import type { Connection } from "../api-types";

const PW = "k7QzS3cret9xLw";
const PW2 = "n3wPassw0rdZ";
const HOST = "db.example.com";
const conn = (pw: string): Connection => ({
  databaseUrl: `postgresql://monapp:${pw}@${HOST}:6432/monapp?sslmode=verify-full`,
  directUrl: `postgresql://monapp:${pw}@${HOST}:6432/monapp_migrate?sslmode=verify-full`,
  passwordShown: true,
});
const noPw: Connection = { ...conn("PASSWORD"), passwordShown: false };

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function mockFetch() {
  const f = vi.fn(async (url: string, init?: RequestInit) => {
    const u = String(url);
    if (u.endsWith("/server")) return json({});
    if (u.endsWith("/connection")) return json(noPw);
    if (u === "/api/v1/projects" && init?.method === "POST") return json({ project: { name: "monapp" }, connection: conn(PW) }, 201);
    if (u === "/api/v1/projects") return json({ projects: [] });
    throw new Error(`unexpected ${u}`);
  });
  vi.stubGlobal("fetch", f);
  return f;
}

const seen: { state: unknown; navigate: NavigateFunction | null } = { state: "init", navigate: null };
function Where() {
  const l = useLocation();
  const navigate = useNavigate();
  useEffect(() => { seen.state = l.state; seen.navigate = navigate; });
  return <p data-testid="where">{l.pathname}</p>;
}

// A page that opens the panel: database of the address (with or without a
// supplied connection) or a named database, as from the project list.
function Opener() {
  const { openConnect } = useConnect();
  return (
    <>
      <button type="button" onClick={() => openConnect()}>open</button>
      <button type="button" onClick={() => openConnect(conn(PW))}>regenerated 1</button>
      <button type="button" onClick={() => openConnect(conn(PW2))}>regenerated 2</button>
      <button type="button" onClick={() => openConnect(undefined, "monapp")}>open monapp</button>
    </>
  );
}

function routes() {
  return (
    <ConnectProvider><NewDatabaseProvider>
      <Where />
      <Routes>
        <Route path="/projects/:name" element={<Opener />} />
        <Route path="/projects/:name/connect" element={<ConnectRedirect />} />
        <Route path="*" element={<Opener />} />
      </Routes>
      <CommandPalette />
    </NewDatabaseProvider></ConnectProvider>
  );
}

function renderAt(entry: string | { pathname: string; state: unknown }) {
  return render(<MemoryRouter initialEntries={[entry]}>{routes()}</MemoryRouter>);
}

const panel = () => screen.queryByRole("dialog", { name: "Connect monapp to your project" });

afterEach(() => {
  vi.unstubAllGlobals();
  seen.state = "init";
  seen.navigate = null;
  window.history.replaceState(null, "", "/");
});

describe("ConnectProvider", () => {
  it("/projects/monapp/connect → /projects/monapp, panel open, state cleared", async () => {
    const f = mockFetch();
    renderAt("/projects/monapp/connect");
    expect(await screen.findByRole("dialog", { name: "Connect monapp to your project" })).toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/projects\/monapp$/);
    await waitFor(() => expect(seen.state).toBeNull());
    expect(await screen.findByRole("group", { name: "DATABASE_URL" })).toBeInTheDocument();
    expect(f.mock.calls.filter((c) => String(c[0]).endsWith("/connection"))).toHaveLength(1);
  });

  it("arrival with state.connection: path removed, panel closed, state cleared", async () => {
    const f = mockFetch();
    renderAt({ pathname: "/projects/monapp", state: { connection: conn(PW) } });
    await waitFor(() => expect(seen.state).toBeNull());
    await act(async () => { await new Promise((r) => setTimeout(r, 20)); });
    expect(panel()).not.toBeInTheDocument();
    expect(document.body.textContent).not.toContain(PW);
    expect(f.mock.calls.some((c) => String(c[0]).endsWith("/connection"))).toBe(false);
  });

  it("arrival with state.connect === true: panel open", async () => {
    mockFetch();
    renderAt({ pathname: "/projects/monapp", state: { connect: true } });
    expect(await screen.findByRole("dialog", { name: "Connect monapp to your project" })).toBeInTheDocument();
    await waitFor(() => expect(seen.state).toBeNull());
    // Clearing the state (same address) does not close the panel.
    await act(async () => { await new Promise((r) => setTimeout(r, 20)); });
    expect(panel()).toBeInTheDocument();
  });

  it("openConnect(undefined, \"monapp\") from /: panel of monapp, read from /connection", async () => {
    const f = mockFetch();
    const user = userEvent.setup();
    renderAt("/");
    await user.click(screen.getByRole("button", { name: "open monapp" }));
    expect(panel()).toBeInTheDocument();
    expect(await screen.findByRole("group", { name: "DATABASE_URL" })).toBeInTheDocument();
    expect(f.mock.calls.filter((c) => String(c[0]).endsWith("/projects/monapp/connection"))).toHaveLength(1);
  });

  it("opened from / for monapp, navigation to /server: closed", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderAt("/");
    await user.click(screen.getByRole("button", { name: "open monapp" }));
    expect(panel()).toBeInTheDocument();
    act(() => { void seen.navigate!("/server"); });
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/server$/);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("named openConnect on the page of another database: nothing shown", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderAt("/projects/other");
    await user.click(screen.getByRole("button", { name: "open monapp" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("opened on /projects/a, move to /projects/b: closed, back on a: still closed", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderAt("/projects/a");
    await user.click(screen.getByRole("button", { name: "open" }));
    expect(screen.getByRole("dialog", { name: "Connect a to your project" })).toBeInTheDocument();
    act(() => { void seen.navigate!("/projects/b"); });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    act(() => { void seen.navigate!("/projects/a"); });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("opened from /: 'Regenerate it in Settings' leads to the Settings of monapp", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderAt("/");
    await user.click(screen.getByRole("button", { name: "open monapp" }));
    await screen.findByRole("group", { name: "DATABASE_URL" });
    await user.click(screen.getAllByRole("button", { name: "Regenerate it in Settings" })[0]);
    expect(panel()).not.toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/projects\/monapp\/settings$/);
  });

  it("another state on a database page (Tables filter) is not cleared", async () => {
    mockFetch();
    const filter = { filter: { column: "id", op: "eq", value: "1" } };
    renderAt({ pathname: "/projects/monapp", state: filter });
    await act(async () => { await new Promise((r) => setTimeout(r, 20)); });
    expect(seen.state).toEqual(filter);
    expect(panel()).not.toBeInTheDocument();
  });

  it("opened on a database, another page of the same database: closed", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderAt("/projects/monapp");
    await user.click(screen.getByRole("button", { name: "open" }));
    expect(panel()).toBeInTheDocument();
    act(() => { void seen.navigate!("/projects/monapp/tables"); });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("reload after creation (same address, no state): panel closed", async () => {
    mockFetch();
    renderAt("/projects/monapp");
    await act(async () => { await new Promise((r) => setTimeout(r, 20)); });
    expect(panel()).not.toBeInTheDocument();
  });

  it("panel open on monapp, navigation to /projects/other: closed", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderAt("/projects/monapp");
    await user.click(screen.getByRole("button", { name: "open" }));
    expect(panel()).toBeInTheDocument();
    act(() => { void seen.navigate!("/projects/other"); });
    expect(screen.getByTestId("where")).toHaveTextContent("/projects/other");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    // Going back to monapp does not reopen it.
    act(() => { void seen.navigate!("/projects/monapp"); });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("a new connection replaces the previous one (regenerate twice)", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderAt("/projects/monapp");
    await user.click(screen.getByRole("button", { name: "regenerated 1" }));
    await user.click(screen.getByRole("button", { name: "Show the password" }));
    expect(document.body.textContent).toContain(PW);
    // Close after confirmation, then reopen with the second connection.
    await user.click(screen.getByRole("button", { name: "Close" }));
    await user.click(screen.getByRole("button", { name: "Yes, close" }));
    expect(panel()).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "regenerated 2" }));
    await user.click(screen.getByRole("button", { name: "Show the password" }));
    expect(document.body.textContent).toContain(PW2);
    expect(document.body.textContent).not.toContain(PW);
  });

  it("'Regenerate it in Settings' closes the panel and leads to the Settings", async () => {
    const f = mockFetch();
    const user = userEvent.setup();
    renderAt("/projects/monapp");
    await user.click(screen.getByRole("button", { name: "open" }));
    await screen.findByRole("group", { name: "DATABASE_URL" });
    await user.click(screen.getAllByRole("button", { name: "Regenerate it in Settings" })[0]);
    expect(panel()).not.toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent(/^\/projects\/monapp\/settings$/);
    expect(f.mock.calls.some((c) => String(c[0]).includes("reset-password"))).toBe(false);
  });

  it("outside a database: openConnect opens nothing", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderAt("/etat");
    await user.click(screen.getByRole("button", { name: "open" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("panel open: ⌘K and Ctrl K do not open the palette underneath", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderAt("/projects/monapp");
    await user.click(screen.getByRole("button", { name: "open" }));
    await screen.findByRole("group", { name: "DATABASE_URL" });
    await user.keyboard("{Meta>}k{/Meta}");
    await user.keyboard("{Control>}k{/Control}");
    expect(screen.queryByRole("combobox")).not.toBeInTheDocument();
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    // With the panel closed, the shortcut works again.
    await user.keyboard("{Escape}");
    expect(panel()).not.toBeInTheDocument();
    await user.keyboard("{Meta>}k{/Meta}");
    expect(await screen.findByRole("combobox")).toBeInTheDocument();
  });
});
