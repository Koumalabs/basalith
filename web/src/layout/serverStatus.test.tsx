import { afterEach, describe, expect, it, vi } from "vitest";
import { act, render, screen } from "@testing-library/react";
import { useEffect } from "react";
import type { StatusResponse } from "../api-types";
import { ServerStatusProvider, usePublishServerStatus, useServerStatus } from "./serverStatus";

const status = (level: string) => ({ verdict: { level, reasons: [], sampledAt: null }, bucketSeconds: 60, series: [], logBytes: 0, ingest: { lostBytes: 0, skippedLines: 0, lagSeconds: 0, statementsEvicted: 0 }, bases: [] }) as unknown as StatusResponse;

function Show() {
  return <p data-testid="lvl">{useServerStatus()?.verdict.level ?? "inconnu"}</p>;
}
function Publish({ s }: { s: StatusResponse }) {
  const publish = usePublishServerStatus();
  useEffect(() => publish(s), [publish, s]);
  return null;
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("shared server status", () => {
  it("without a provider: nothing, and publishing does nothing", () => {
    render(<><Publish s={status("ok")} /><Show /></>);
    expect(screen.getByTestId("lvl")).toHaveTextContent("inconnu");
  });

  it("a page publishes: the shell shows it, without reading (read off)", async () => {
    const f = vi.fn();
    vi.stubGlobal("fetch", f);
    render(<ServerStatusProvider enabled={false}><Publish s={status("alert")} /><Show /></ServerStatusProvider>);
    expect(screen.getByTestId("lvl")).toHaveTextContent("alert");
    expect(f).not.toHaveBeenCalled();
  });

  it("a response published less than 60 s ago is not read again when reading resumes", async () => {
    const f = vi.fn(async () => new Response(JSON.stringify(status("ok")), { status: 200, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", f);
    const { rerender } = render(<ServerStatusProvider enabled={false}><Publish s={status("warning")} /><Show /></ServerStatusProvider>);
    rerender(<ServerStatusProvider enabled><Show /></ServerStatusProvider>);
    await act(async () => { await new Promise((r) => setTimeout(r, 10)); });
    expect(f).not.toHaveBeenCalled();
    expect(screen.getByTestId("lvl")).toHaveTextContent("warning");
  });

  it("active read without a recent response: one read", async () => {
    const f = vi.fn(async () => new Response(JSON.stringify(status("ok")), { status: 200, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", f);
    render(<ServerStatusProvider enabled><Show /></ServerStatusProvider>);
    expect(await screen.findByText("ok")).toBeInTheDocument();
    expect(f).toHaveBeenCalledTimes(1);
    expect(String((f.mock.calls[0] as unknown[])[0])).toBe("/api/v1/status?range=1h");
  });

  it("404 (no collector): no read afterwards, nothing shown", async () => {
    vi.useFakeTimers();
    const f = vi.fn(async () => new Response(JSON.stringify({ error: { code: "bad_request", message: "x" } }), { status: 404, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", f);
    render(<ServerStatusProvider enabled><Show /></ServerStatusProvider>);
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(f).toHaveBeenCalledTimes(1);
    await act(async () => { await vi.advanceTimersByTimeAsync(5 * 60_000); });
    expect(f).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId("lvl")).toHaveTextContent("inconnu");
  });

  it("other failure (500): state cleared, reading goes on every 60 s", async () => {
    vi.useFakeTimers();
    const f = vi.fn(async () => new Response("{}", { status: 500 }));
    vi.stubGlobal("fetch", f);
    render(<ServerStatusProvider enabled><Show /></ServerStatusProvider>);
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(f).toHaveBeenCalledTimes(2);
  });
});
