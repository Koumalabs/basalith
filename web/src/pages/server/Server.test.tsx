import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen } from "@testing-library/react";
import { StrictMode } from "react";
import { MemoryRouter, Route, Routes, useLocation, useNavigate, type NavigateFunction } from "react-router";
import Status from "../status/Status";
import ModulesPage from "./ModulesPage";
import ServicesPage from "./ServicesPage";
import UpdatesPage from "./UpdatesPage";
import AlertsPage from "./AlertsPage";
import ConfigPage from "./ConfigPage";
import { fakeServer, json, mockFetch, setVisibility, urls, type FakeServer } from "./testFixture";

// The server routes, as in main.tsx.
const routes = [
  { path: "/server", element: <Status /> },
  { path: "/server/modules", element: <ModulesPage /> },
  { path: "/server/services", element: <ServicesPage /> },
  { path: "/server/updates", element: <UpdatesPage /> },
  { path: "/server/alerts", element: <AlertsPage /> },
  { path: "/server/configuration", element: <ConfigPage /> },
];

// The "data" routers (createMemoryRouter) go through Request, whose jsdom
// signal is not accepted: MemoryRouter, and a probe to navigate.
type Probe = { navigate: NavigateFunction; pathname: string };
function renderAt(path: string | string[], strict = false): Probe {
  const probe = {} as Probe;
  function ProbeNode() {
    probe.navigate = useNavigate();
    probe.pathname = useLocation().pathname;
    return null;
  }
  const entries = Array.isArray(path) ? path : [path];
  const tree = (
    <MemoryRouter initialEntries={entries} initialIndex={entries.length - 1}>
      <ProbeNode />
      <Routes>{routes.map((r) => <Route key={r.path} path={r.path} element={r.element} />)}</Routes>
    </MemoryRouter>
  );
  render(strict ? <StrictMode>{tree}</StrictMode> : tree);
  return probe;
}

const INV = "/api/v1/server/inventory";
const inventoryReads = (f: ReturnType<typeof mockFetch>) => urls(f).filter((u) => u === INV);
// Requests per address (without the query string).
function perUrl(f: ReturnType<typeof mockFetch>): Record<string, number> {
  const out: Record<string, number> = {};
  for (const u of urls(f)) {
    const k = u.split("?")[0];
    out[k] = (out[k] ?? 0) + 1;
  }
  return out;
}
const twentySeconds = async () => {
  for (let t = 0; t < 20; t++) await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
};

// The fake server, plus the Health routes (minimal responses).
function serve() {
  const f = mockFetch(srv);
  const inner = f.getMockImplementation()!;
  f.mockImplementation(async (url: string) => {
    const u = String(url);
    if (u.startsWith("/api/v1/status/period")) return json({ queries: { items: [], others: null, partial: false }, errors: [] });
    if (u.startsWith("/api/v1/status")) return json({
      verdict: { level: "ok", reasons: [], sampledAt: "2026-11-12T10:02:00Z" },
      bucketSeconds: 60, series: [], logBytes: 0,
      ingest: { lostBytes: 0, skippedLines: 0, lagSeconds: 0, statementsEvicted: 0 }, bases: [],
    });
    return inner(url);
  });
  return f;
}

let srv: FakeServer;
beforeEach(() => {
  setVisibility("visible");
  srv = fakeServer();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const INVENTORY_PAGES = ["/server/modules", "/server/services", "/server/configuration"];

describe("inventory pages: polling", () => {
  it.each(INVENTORY_PAGES)("%s: one inventory read in 20 s, then one per minute", async (path) => {
    vi.useFakeTimers();
    const f = serve();
    renderAt(path);
    await twentySeconds();
    expect(inventoryReads(f)).toHaveLength(1);
    // Neither updates nor Health are read on these pages.
    expect(urls(f).some((u) => u.startsWith("/api/v1/status") || u === "/api/v1/server/updates")).toBe(false);
    await act(async () => { await vi.advanceTimersByTimeAsync(40_000); });
    expect(inventoryReads(f)).toHaveLength(2);
  });

  it.each(INVENTORY_PAGES)("%s under StrictMode (development): two inventory reads in 20 s", async (path) => {
    vi.useFakeTimers();
    const f = serve();
    renderAt(path, true);
    await twentySeconds();
    expect(inventoryReads(f)).toHaveLength(2);
  });

  it.each(INVENTORY_PAGES)("%s: nothing is sent when the tab is hidden", async (path) => {
    vi.useFakeTimers();
    setVisibility("hidden");
    const f = serve();
    renderAt(path);
    await act(async () => { await vi.advanceTimersByTimeAsync(180_000); });
    expect(inventoryReads(f)).toHaveLength(0);
  });

  it("/server (Health) also reads the inventory: once in 20 s, twice under StrictMode", async () => {
    vi.useFakeTimers();
    const f = serve();
    renderAt("/server");
    await twentySeconds();
    expect(inventoryReads(f)).toHaveLength(1);
    cleanup();
    f.mockClear();
    renderAt("/server", true);
    await twentySeconds();
    expect(inventoryReads(f)).toHaveLength(2);
  });

  it("tab hidden then visible: immediate re-read", async () => {
    vi.useFakeTimers();
    const f = serve();
    renderAt("/server/modules");
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    f.mockClear();
    await act(async () => { setVisibility("hidden"); await vi.advanceTimersByTimeAsync(10_000); });
    expect(f).not.toHaveBeenCalled();
    await act(async () => { setVisibility("visible"); await vi.advanceTimersByTimeAsync(0); });
    expect(inventoryReads(f)).toHaveLength(1);
  });

  it("from Modules to Services: a single active poll", async () => {
    vi.useFakeTimers();
    const f = serve();
    const router = renderAt("/server/modules");
    await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
    expect(inventoryReads(f)).toHaveLength(1);
    act(() => { void router.navigate("/server/services"); });
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Services");
    // The Services page reads the inventory on opening…
    expect(inventoryReads(f)).toHaveLength(2);
    // … and the Modules timer (which would have fired at 60 s) is stopped.
    await act(async () => { await vi.advanceTimersByTimeAsync(59_000); });
    expect(inventoryReads(f)).toHaveLength(2);
    await act(async () => { await vi.advanceTimersByTimeAsync(1_000); });
    expect(inventoryReads(f)).toHaveLength(3);
  });
});

// A measurement, not a snapshot: each address read over 20 s from opening.
describe("requests per page over 20 s", () => {
  it.each([
    ["/server", { "/api/v1/server": 1, [INV]: 1, "/api/v1/status": 1, "/api/v1/status/period": 1 }],
    ["/server/modules", { "/api/v1/server": 1, [INV]: 1 }],
    ["/server/services", { "/api/v1/server": 1, [INV]: 1 }],
    ["/server/updates", { "/api/v1/server": 1, "/api/v1/server/updates": 1 }],
    ["/server/alerts", { "/api/v1/server": 1, "/api/v1/server/alerts": 1 }],
    ["/server/configuration", { "/api/v1/server": 1, [INV]: 1 }],
  ])("%s", async (path, expected) => {
    vi.useFakeTimers();
    const f = serve();
    renderAt(path);
    await twentySeconds();
    expect(perUrl(f)).toEqual(expected);
  });
});

describe("old anchors of /server/configuration", () => {
  it.each(["#srv-updates", "#srv-mods", "#srv-svcs"])("%s no longer redirects: the configuration opens", async (hash) => {
    serve();
    const router = renderAt(["/server", `/server/configuration${hash}`]);
    expect(await screen.findByRole("heading", { level: 1 })).toHaveTextContent("Configuration");
    expect(router.pathname).toBe("/server/configuration");
  });

  it("another anchor stays on the configuration", async () => {
    serve();
    const router = renderAt("/server/configuration#srv-cfg");
    expect(await screen.findByRole("heading", { level: 1 })).toHaveTextContent("Configuration");
    expect(router.pathname).toBe("/server/configuration");
  });
});
