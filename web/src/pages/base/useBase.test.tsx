import { afterEach, describe, expect, it, vi } from "vitest";
import { act, render, renderHook, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { useBase } from "./useBase";
import { BasePage, Unavailable } from "./BasePage";

function json(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

const server = { publicHost: "db.exemple.fr", poolerPort: 6543 };
const proj = { name: "monapp", status: "healthy", statusReason: "" };

function mockFetch(projStatus = 200) {
  const f = vi.fn(async (url: string) => {
    const u = String(url);
    if (u.endsWith("/server")) return json(200, server);
    if (projStatus === 404) return json(404, { error: { code: "project_not_found", message: "No project ghost." } });
    if (projStatus === 500) return json(500, { error: { code: "internal", message: "Server down." } });
    return json(200, { project: proj });
  });
  vi.stubGlobal("fetch", f);
  return f;
}

const projectCalls = (f: ReturnType<typeof mockFetch>) => f.mock.calls.filter((c) => String(c[0]).includes("/projects/")).length;

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("useBase", () => {
  it("loads the project and the server", async () => {
    mockFetch();
    const { result } = renderHook(() => useBase("monapp"));
    await waitFor(() => expect(result.current.project?.name).toBe("monapp"));
    expect(result.current.server?.publicHost).toBe("db.exemple.fr");
    expect(result.current.notFound).toBe(false);
    expect(result.current.error).toBeNull();
  });

  it("404: notFound and no more polling", async () => {
    const f = mockFetch(404);
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { result } = renderHook(() => useBase("ghost"));
    await waitFor(() => expect(result.current.notFound).toBe(true));
    const n = projectCalls(f);
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(projectCalls(f)).toBe(n);
  });

  it("a server error is exposed without notFound", async () => {
    mockFetch(500);
    const { result } = renderHook(() => useBase("monapp"));
    await waitFor(() => expect(result.current.error).toBe("Server down."));
    expect(result.current.notFound).toBe(false);
  });

  it("pause(true) stops the polling, pause(false) resumes it", async () => {
    const f = mockFetch();
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { result } = renderHook(() => useBase("monapp"));
    await waitFor(() => expect(result.current.project).not.toBeNull());
    act(() => result.current.pause(true));
    const n = projectCalls(f);
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(projectCalls(f)).toBe(n);
    act(() => result.current.pause(false));
    await waitFor(() => expect(projectCalls(f)).toBeGreaterThan(n));
  });
});

function Page({ name }: { name: string }) {
  const base = useBase(name);
  return <BasePage name={name} title="Tables" base={base}><p>content</p></BasePage>;
}

const renderPage = (name: string) => render(<MemoryRouter><Page name={name} /></MemoryRouter>);

describe("BasePage", () => {
  it("404: message with the name and an All projects link", async () => {
    mockFetch(404);
    renderPage("ghost");
    expect(await screen.findByText("ghost")).toBeInTheDocument();
    expect(screen.getByText(/No project/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "All projects" })).toHaveAttribute("href", "/");
    expect(screen.queryByText("content")).toBeNull();
  });

  it("error: role=alert, the content stays displayed", async () => {
    mockFetch(500);
    renderPage("monapp");
    expect(await screen.findByRole("alert")).toHaveTextContent("Server down.");
    expect(screen.getByText("content")).toBeInTheDocument();
  });

  it("shows the title and the connection address", async () => {
    mockFetch();
    renderPage("monapp");
    expect(screen.getByRole("heading", { level: 1, name: "Tables" })).toBeInTheDocument();
    expect(await screen.findByText("db.exemple.fr:6543/monapp")).toBeInTheDocument();
  });
});

describe("Unavailable", () => {
  it("explains that the readings are missing", () => {
    render(<Unavailable />);
    expect(screen.getByText("Readings unavailable: the collector is not running or the console started without it.")).toBeInTheDocument();
  });
});
