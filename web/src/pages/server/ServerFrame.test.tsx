import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import ServerFrame from "./ServerFrame";
import { json } from "./testFixture";

let fetchMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  fetchMock = vi.fn(async (url: string) => {
    if (String(url) === "/api/v1/server") return json({ postgresVersion: "17.2" });
    return json({}, 404);
  });
  vi.stubGlobal("fetch", fetchMock);
});
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

const renderFrame = () => render(<MemoryRouter><ServerFrame title="Modules"><p>content</p></ServerFrame></MemoryRouter>);

describe("ServerFrame", () => {
  it("header: Server, the page title as the only h1, the Postgres version", async () => {
    renderFrame();
    expect(screen.getByText("content")).toBeInTheDocument();
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(/^Modules$/);
    expect(screen.getByText("Server")).toBeInTheDocument();
    expect(await screen.findByText("Postgres 17.2")).toBeInTheDocument();
  });

  it("no more tabs", async () => {
    renderFrame();
    await screen.findByText("Postgres 17.2");
    expect(screen.queryByRole("navigation")).toBeNull();
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("reads /api/v1/server only once", async () => {
    renderFrame();
    await screen.findByText("Postgres 17.2");
    expect(fetchMock.mock.calls.map((c) => String(c[0]))).toEqual(["/api/v1/server"]);
  });

  it("no response: no subline, the rest is shown", async () => {
    fetchMock.mockImplementation(async () => json({}, 500));
    renderFrame();
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.queryByText(/Postgres/)).toBeNull();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Modules");
  });
});
