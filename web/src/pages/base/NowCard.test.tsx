import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen } from "@testing-library/react";
import type { BaseNow, NowSession } from "../../api-types";
import NowCard from "./NowCard";
import { json } from "./testkit";
import { legacyClasses } from "../../testkit/legacy";

function setVisibility(v: "visible" | "hidden") {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => v });
  document.dispatchEvent(new Event("visibilitychange"));
}

const sess = (o: Partial<NowSession>): NowSession => ({
  pid: 1, user: "app", application: "api", state: "active", seconds: 0, stateSeconds: 0, query: "", ...o,
});

let body: BaseNow;
let status = 200;
function stub() {
  const f = vi.fn(async (url: string) => {
    void url;
    return json(status, status === 200 ? body : { error: { code: "internal", message: "Internal error, see the console log." } });
  });
  vi.stubGlobal("fetch", f);
  return f;
}
const flush = () => act(async () => { await vi.advanceTimersByTimeAsync(0); });

beforeEach(() => {
  vi.useFakeTimers();
  setVisibility("visible");
  status = 200;
  body = { running: [], blocked: [], readAt: "2026-11-14T14:00:00Z" };
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("NowCard", () => {
  it("one read on mount, one more at 5 s", async () => {
    const f = stub();
    render(<NowCard name="a&b" />);
    await flush();
    expect(f.mock.calls.map((c) => String(c[0]))).toEqual(["/api/v1/status/bases/a%26b/now"]);
    await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
    expect(f).toHaveBeenCalledTimes(2);
  });

  it("hidden tab: no read over 20 s", async () => {
    const f = stub();
    render(<NowCard name="a&b" />);
    await flush();
    setVisibility("hidden");
    f.mockClear();
    await act(async () => { await vi.advanceTimersByTimeAsync(20_000); });
    expect(f).not.toHaveBeenCalled();
  });

  it("calm: nothing running", async () => {
    stub();
    render(<NowCard name="a&b" />);
    await flush();
    expect(screen.getByText("Nothing running for more than a second, no lock waiting.")).toBeInTheDocument();
    expect(screen.getByText("live, every 5 s")).toBeInTheDocument();
    // A single line: the title, the finding and the frequency, no card or list.
    const line = screen.getByRole("region", { name: "Right now" });
    expect(line).toHaveTextContent(/^Right nowNothing running for more than a second, no lock waiting\.live, every 5 s$/);
    expect(line.querySelector("ul")).toBeNull();
    expect(line.querySelector(".bg-surface")).toBeNull();
  });

  it("calm: valid HTML (no <div> inside a <p>), no React warning", async () => {
    const err = vi.spyOn(console, "error").mockImplementation(() => {});
    stub();
    render(<NowCard name="a&b" />);
    await flush();
    const line = screen.getByText("Nothing running for more than a second, no lock waiting.");
    expect(line.closest("p")).toBeNull();
    expect(err.mock.calls.flat().join(" ")).not.toMatch(/descendant of <p>|<p> cannot contain/);
    err.mockRestore();
  });

  it("running query: duration, SQL, session", async () => {
    body.running = [sess({ pid: 4182, seconds: 14.2, query: "SELECT * FROM orders" })];
    stub();
    render(<NowCard name="a&b" />);
    await flush();
    expect(screen.getByText("Queries running for over 1 s")).toBeInTheDocument();
    expect(screen.getByText("14.2 s")).toBeInTheDocument();
    expect(screen.getByText("SELECT * FROM orders")).toBeInTheDocument();
    expect(screen.getByText("session 4182 · app · api")).toBeInTheDocument();
    // A long query: the detailed card, not the single line.
    expect(screen.queryByText(/Nothing running/)).toBeNull();
    expect(screen.getByRole("region", { name: "Right now" }).querySelector(".bg-surface")).not.toBeNull();
  });

  it("blocked pair: who blocks, who waits", async () => {
    body.blocked = [{
      blocker: sess({ pid: 4169, user: "worker", state: "idle in transaction", stateSeconds: 130, query: "UPDATE stock SET q = 1" }),
      waiting: sess({ pid: 4190, query: "UPDATE stock SET quantity = quantity - 1 WHERE product_id = 77", seconds: 38 }),
      waitSeconds: 38.2,
    }];
    stub();
    render(<NowCard name="a&b" />);
    await flush();
    expect(screen.getByText("Queries blocked by a lock")).toBeInTheDocument();
    expect(screen.getByText("Blocking")).toBeInTheDocument();
    expect(screen.getByText("Waiting for 38 s")).toBeInTheDocument();
    expect(screen.getByText("transaction open, idle for 2 min 10 s")).toBeInTheDocument();
    expect(screen.getByText("UPDATE stock SET quantity = quantity - 1 WHERE product_id = 77")).toBeInTheDocument();
    expect(screen.queryByText("UPDATE stock SET q = 1")).toBeNull();
    expect(screen.queryByText("Nothing running for more than a second, no lock waiting.")).toBeNull();
  });

  it("blocker outside the databases read: its pid alone, no SQL", async () => {
    body.blocked = [{
      blocker: sess({ pid: 777, user: "", application: "", state: "", query: "" }),
      waiting: sess({ pid: 4190, query: "UPDATE stock SET q = 2" }),
      waitSeconds: 12,
    }];
    stub();
    const { container } = render(<NowCard name="a&b" />);
    await flush();
    const blocker = screen.getByText("Blocking").closest("[data-session]") as HTMLElement;
    expect(blocker).toHaveTextContent(/^Blockingsession 777$/);
    expect(blocker.querySelector("code")).toBeNull();
    expect(container.querySelectorAll("code")).toHaveLength(1);
  });

  it("no styles.css class (running query and blocked pair)", async () => {
    body.running = [sess({ pid: 4182, seconds: 14.2, query: "SELECT 1" })];
    body.blocked = [{ blocker: sess({ pid: 4169, query: "UPDATE a" }), waiting: sess({ pid: 4190, query: "UPDATE b" }), waitSeconds: 3 }];
    stub();
    const { container } = render(<NowCard name="a&b" />);
    await flush();
    expect(await legacyClasses(container)).toEqual([]);
  });

  it("500: reading failed", async () => {
    status = 500;
    stub();
    render(<NowCard name="a&b" />);
    await flush();
    // Help text: 12 px, secondary gray.
    expect(screen.getByText("Reading failed")).toHaveClass("text-[12px]", "text-t2");
  });
});
