import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen } from "@testing-library/react";
import { StrictMode } from "react";
import { useNotices } from "./useNotices";

const now = new Date();
const updates = {
  state: {
    checkedAt: now.toISOString(),
    basalith: { status: "warning", installed: "v1.4.1", latest: "v1.4.3", securitySince: "v1.4.2", postgres: "18.7", pgbouncer: "", summary: "", security: true },
    postgres: { status: "ok", embedded: "18.6", upstream: "18.6" },
    reboot: { required: false },
    ubuntu: { status: "ok", unattended: true, securityPending: 0 },
  },
  attempts: [{ at: new Date(now.getTime() - 3600_000).toISOString(), version: "v1.4.1", result: "installed", downtimeSeconds: 12 }],
  auto: false, network: true, hour: "04:00",
};
const json = (b: unknown, status = 200) => new Response(JSON.stringify(b), { status, headers: { "Content-Type": "application/json" } });

function Probe({ off = false, disk = null }: { off?: boolean; disk?: number | null }) {
  const { notices, dismissInfo } = useNotices(off, disk);
  return (
    <>
      <p data-testid="kinds">{notices.map((n) => n.kind).join(",")}</p>
      <button type="button" onClick={() => dismissInfo("v1.4.1")}>masquer</button>
    </>
  );
}
const kinds = () => screen.getByTestId("kinds").textContent;
const settle = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  localStorage.clear();
});

describe("useNotices", () => {
  it("reads the updates and adds the disabled backups", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(updates)));
    render(<Probe off />);
    await settle();
    expect(kinds()).toBe("security,backups,installed");
  });

  it("adds the disk notice, first, and none when the disk is unknown", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(updates)));
    const { unmount } = render(<Probe disk={92} />);
    await settle();
    expect(kinds()).toBe("disk,security,installed");
    unmount();
    render(<Probe disk={null} />);
    await settle();
    expect(kinds()).toBe("security,installed");
  });

  it("dismissing the installed notice removes it at once", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(updates)));
    render(<Probe />);
    await settle();
    act(() => screen.getByText("masquer").click());
    expect(kinds()).toBe("security");
  });

  it("unexpected or failed response: no update notice", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json({})));
    const { unmount } = render(<Probe off />);
    await settle();
    expect(kinds()).toBe("backups");
    unmount();
    vi.stubGlobal("fetch", vi.fn(async () => new Response("{}", { status: 500 })));
    render(<Probe />);
    await settle();
    expect(kinds()).toBe("");
  });

  // One read when the console opens, no polling.
  it("a single request in 5 min", async () => {
    vi.useFakeTimers();
    const f = vi.fn(async () => json(updates));
    vi.stubGlobal("fetch", f);
    render(<Probe />);
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    await act(async () => { await vi.advanceTimersByTimeAsync(5 * 60_000); });
    document.dispatchEvent(new Event("visibilitychange"));
    await act(async () => { await vi.advanceTimersByTimeAsync(20_000); });
    expect(f).toHaveBeenCalledTimes(1);
    expect(String((f.mock.calls[0] as unknown[])[0])).toBe("/api/v1/server/updates");
  });

  it("StrictMode: two requests at most over 20 s", async () => {
    vi.useFakeTimers();
    const f = vi.fn(async () => json(updates));
    vi.stubGlobal("fetch", f);
    render(<StrictMode><Probe /></StrictMode>);
    for (let t = 0; t < 20; t++) await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    expect(f.mock.calls.length).toBeLessThanOrEqual(2);
    expect(kinds()).toContain("security");
  });
});
