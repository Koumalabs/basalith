import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { StructurePage } from "./StructurePage";
import { useDbRead } from "./useDbRead";
import { DefinitionPane } from "./DefinitionPane";
import { legacyClasses } from "../../testkit/legacy";

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function Page() {
  const read = useDbRead<{ n: number }>("my db", "functions");
  return (
    <StructurePage title="Functions" line={read.data ? `${read.data.n} functions` : null} read={read}>
      {read.data && <p>content</p>}
    </StructurePage>
  );
}

afterEach(() => vi.unstubAllGlobals());

describe("StructurePage and useDbRead", () => {
  it("one read on opening, another on \"Refresh\", none on its own", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const f = vi.fn<(url: string) => Promise<Response>>(async () => json({ n: 4 }));
    vi.stubGlobal("fetch", f);
    const user = userEvent.setup();
    render(<Page />);
    expect(await screen.findByText("4 functions")).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 1, name: "Functions" })).toBeInTheDocument();
    expect(f).toHaveBeenCalledTimes(1);
    expect(String(f.mock.calls[0][0])).toBe("/api/v1/projects/my%20db/db/functions");
    await vi.advanceTimersByTimeAsync(120_000);
    expect(f).toHaveBeenCalledTimes(1);
    await user.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(f).toHaveBeenCalledTimes(2));
    vi.useRealTimers();
  });

  it("read failing: the message and \"Retry\", which reads again", async () => {
    const f = vi.fn()
      .mockResolvedValueOnce(json({ error: { code: "forbidden", message: "read the catalog: insufficient privileges" } }, 403))
      .mockResolvedValueOnce(json({ n: 2 }));
    vi.stubGlobal("fetch", f);
    const user = userEvent.setup();
    const { container } = render(<Page />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not read: read the catalog: insufficient privileges");
    expect(await legacyClasses(container)).toEqual([]);
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("2 functions")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("definition pane: title, SQL, Copy, close", async () => {
    const onClose = vi.fn();
    const writeText = vi.fn().mockResolvedValue(undefined);
    const user = userEvent.setup();
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
    render(<DefinitionPane title="payer" meta="plpgsql" sql="CREATE FUNCTION payer() …" onClose={onClose} />);
    const pane = screen.getByRole("complementary", { name: "Definition of payer" });
    expect(pane).toHaveTextContent("CREATE FUNCTION payer() …");
    await user.click(screen.getByRole("button", { name: "Copy" }));
    expect(writeText).toHaveBeenCalledWith("CREATE FUNCTION payer() …");
    await user.click(screen.getByRole("button", { name: "Close definition" }));
    expect(onClose).toHaveBeenCalled();
  });
});
