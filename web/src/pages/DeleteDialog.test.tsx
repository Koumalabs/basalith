import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import DeleteDialog from "./DeleteDialog";

function json(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

afterEach(() => vi.unstubAllGlobals());

type Stats = { tables: number; sizeBytes: number; tablesUnknown?: boolean } | null;

function setup(fetchImpl: (url: string, init?: RequestInit) => Promise<Response>, hasBackups = false, stats?: Stats) {
  const f = vi.fn(fetchImpl);
  vi.stubGlobal("fetch", f);
  const onClose = vi.fn();
  const onDeleted = vi.fn();
  render(
    <DeleteDialog name="pilote" onClose={onClose} onDeleted={onDeleted}
      backups={hasBackups ? { dir: "/var/lib/basalith/backups", days: 14 } : null} stats={stats} />,
  );
  return { f, onClose, onDeleted };
}

describe("DeleteDialog", () => {
  it("header: title, subtitle and cross", () => {
    setup(async () => json(200, {}));
    expect(screen.getByRole("dialog", { name: "Delete pilote?" })).toBeInTheDocument();
    expect(screen.getByText("This is permanent. Nothing can be restored from the console.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Close" })).toBeInTheDocument();
  });

  it("what will be lost: tables and size", () => {
    setup(async () => json(200, {}), false, { tables: 3, sizeBytes: 27 * 1024 * 1024 });
    expect(screen.getByText("The database, its 3 tables and 27 MB of data")).toBeInTheDocument();
    expect(screen.getByText("Its role and migrations access")).toBeInTheDocument();
    expect(screen.getByText("Open connections, cut right away")).toBeInTheDocument();
  });

  it("a single table: singular", () => {
    setup(async () => json(200, {}), false, { tables: 1, sizeBytes: 8 * 1024 });
    expect(screen.getByText("The database, 1 table and 8.0 KB of data")).toBeInTheDocument();
  });

  it("no table: its own line", () => {
    setup(async () => json(200, {}), false, { tables: 0, sizeBytes: 8 * 1024 });
    expect(screen.getByText("The database and its 8.0 KB of data")).toBeInTheDocument();
  });

  it.each([[1, "Keep the backups for 1 day"], [2, "Keep the backups for 2 days"], [14, "Keep the backups for 14 days"]])(
    "retention of %i: %s", (days, label) => {
      render(<DeleteDialog name="pilote" onClose={() => {}} onDeleted={() => {}} backups={{ dir: "/var/lib/basalith/backups", days }} />);
      expect(screen.getByRole("checkbox", { name: new RegExp(`^${label} in /var`) })).toBeChecked();
    },
  );

  it("unknown tables or missing stats: generic line", () => {
    const { unmount } = render(<DeleteDialog name="pilote" onClose={() => {}} onDeleted={() => {}}
      stats={{ tables: 0, sizeBytes: 1024, tablesUnknown: true }} />);
    expect(screen.getByText("The database and all its data")).toBeInTheDocument();
    unmount();
    setup(async () => json(200, {}));
    expect(screen.getByText("The database and all its data")).toBeInTheDocument();
  });

  it("name chip: copies even without navigator.clipboard", async () => {
    setup(async () => json(200, {}));
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: undefined });
    const exec = vi.fn(() => true);
    Object.defineProperty(document, "execCommand", { value: exec, configurable: true });
    try {
      const chip = screen.getByRole("button", { name: "Copy the name pilote" });
      expect(chip).toHaveTextContent("pilotecopy");
      expect(chip).not.toHaveAttribute("data-state", "copied");
      await act(async () => { fireEvent.click(chip); });
      expect(exec).toHaveBeenCalledWith("copy");
      expect(chip).toHaveTextContent("pilotecopied");
      expect(chip).toHaveAttribute("data-state", "copied");
    } finally {
      Reflect.deleteProperty(document, "execCommand");
    }
  });

  it("help under the field: follows the typing", async () => {
    setup(async () => json(200, {}));
    const user = userEvent.setup();
    const box = screen.getByRole("textbox", { name: "To confirm, type pilote below" });
    expect(box).toHaveAttribute("placeholder", "pilote");
    expect(screen.getByText("The button is enabled once the name matches.")).toHaveAttribute("aria-live", "polite");
    await user.type(box, "pil");
    expect(screen.getByText("Not the exact name yet.")).toBeInTheDocument();
    await user.type(box, "ote");
    expect(screen.getByText("Exact name: deletion is possible.")).toBeInTheDocument();
  });

  it("footer: Cancel closes without a request", async () => {
    const { f, onClose } = setup(async () => json(200, {}));
    const dialog = screen.getByRole("dialog");
    await userEvent.setup().click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(f).not.toHaveBeenCalled();
  });

  it("button inactive as long as the typing differs", async () => {
    const { f, onDeleted } = setup(async () => json(200, {}));
    const user = userEvent.setup();
    const btn = screen.getByRole("button", { name: "Delete the database" });
    expect(btn).toBeDisabled();
    await user.type(screen.getByRole("textbox"), "pilot");
    expect(btn).toBeDisabled();
    await user.type(screen.getByRole("textbox"), "e");
    expect(btn).toBeEnabled();
    await user.click(btn);
    await waitFor(() => expect(onDeleted).toHaveBeenCalled());
    expect(f).toHaveBeenCalledTimes(1);
    const [url, init] = f.mock.calls[0];
    expect(url).toBe("/api/v1/projects/pilote");
    expect(init?.method).toBe("DELETE");
    expect(init?.body).toBe('{"confirm":"pilote"}');
  });

  it("unmounted during the DELETE: onDeleted is still called", async () => {
    let release: (() => void) | null = null;
    vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((r) => { release = () => r(new Response(null, { status: 204 })); })));
    const onDeleted = vi.fn();
    const onSending = vi.fn();
    const { unmount } = render(<DeleteDialog name="pilote" onClose={() => {}} onDeleted={onDeleted} onSending={onSending} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "pilote" } });
    fireEvent.click(screen.getByRole("button", { name: "Delete the database" }));
    await waitFor(() => expect(release).not.toBeNull());
    expect(onSending).toHaveBeenLastCalledWith(true);
    unmount();
    await act(async () => { release!(); });
    await waitFor(() => expect(onDeleted).toHaveBeenCalledTimes(1));
  });

  it("DELETE failure: onSending(false)", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(500, { error: { code: "internal", message: "Internal error, see the console log." } })));
    const onSending = vi.fn();
    render(<DeleteDialog name="pilote" onClose={() => {}} onDeleted={() => {}} onSending={onSending} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "pilote" } });
    fireEvent.click(screen.getByRole("button", { name: "Delete the database" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(onSending.mock.calls).toEqual([[true], [false]]);
  });

  it("Esc sends nothing", async () => {
    const { f, onClose } = setup(async () => json(200, {}));
    const dialog = document.querySelector("dialog")!;
    expect(dialog).toHaveAttribute("open");
    fireEvent(dialog, new Event("cancel", { cancelable: true }));
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(f).not.toHaveBeenCalled();
  });

  it("DELETE pending: neither Esc nor the cross close, the cross is disabled", async () => {
    const { f, onClose } = setup(() => new Promise<Response>(() => {}));
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "pilote" } });
    fireEvent.click(screen.getByRole("button", { name: "Delete the database" }));
    await waitFor(() => expect(f).toHaveBeenCalledTimes(1));
    fireEvent(document.querySelector("dialog")!, new Event("cancel", { cancelable: true }));
    const close = screen.getByRole("button", { name: "Close" });
    expect(close).toBeDisabled();
    fireEvent.click(close);
    expect(onClose).not.toHaveBeenCalled();
    expect(document.querySelector("dialog")).toHaveAttribute("open");
  });

  it("the cross closes without sending anything", async () => {
    const { f, onClose } = setup(async () => json(200, {}));
    await userEvent.setup().click(screen.getByRole("button", { name: "Close" }));
    expect(onClose).toHaveBeenCalled();
    expect(f).not.toHaveBeenCalled();
  });

  it("un seul DELETE sous double clic", async () => {
    let release: (r: Response) => void = () => {};
    const { f } = setup(() => new Promise<Response>((r) => { release = r; }));
    const user = userEvent.setup();
    await user.type(screen.getByRole("textbox"), "pilote");
    const btn = screen.getByRole("button", { name: "Delete the database" });
    act(() => {
      fireEvent.click(btn);
      fireEvent.click(btn);
    });
    expect(f).toHaveBeenCalledTimes(1);
    await act(async () => release(json(200, {})));
  });

  it("server error: message shown, dialog open", async () => {
    const { onDeleted, onClose } = setup(async () =>
      json(400, { error: { code: "confirm_mismatch", message: "The retyped name does not match: nothing was deleted." } }));
    const user = userEvent.setup();
    await user.type(screen.getByRole("textbox"), "pilote");
    await user.click(screen.getByRole("button", { name: "Delete the database" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("The retyped name does not match: nothing was deleted.");
    expect(onDeleted).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    expect(document.querySelector("dialog")).toHaveAttribute("open");
  });

  it("without backup, no checkbox", async () => {
    const { f } = setup(async () => json(200, {}));
    expect(screen.queryByRole("checkbox")).toBeNull();
    const user = userEvent.setup();
    await user.type(screen.getByRole("textbox"), "pilote");
    await user.click(screen.getByRole("button", { name: "Delete the database" }));
    await waitFor(() => expect(f).toHaveBeenCalled());
    expect(f.mock.calls[0][1]?.body).toBe('{"confirm":"pilote"}');
  });

  it("checkbox checked by default, folder taken from the config", () => {
    setup(async () => json(200, {}), true);
    expect(screen.getByRole("checkbox", { name: /Keep the backups for 14 days/ })).toBeChecked();
    expect(screen.getByText("in /var/lib/basalith/backups/pilote")).toBeInTheDocument();
  });

  it("unchecking sends keepBackups:false", async () => {
    const { f, onDeleted } = setup(async () => json(200, {}), true);
    const user = userEvent.setup();
    await user.click(screen.getByRole("checkbox", { name: /Keep the backups for 14 days/ }));
    await user.type(screen.getByRole("textbox"), "pilote");
    await user.click(screen.getByRole("button", { name: "Delete the database" }));
    await waitFor(() => expect(onDeleted).toHaveBeenCalled());
    expect(f.mock.calls[0][1]?.body).toBe('{"confirm":"pilote","keepBackups":false}');
  });

  it("left checked: keepBackups:true", async () => {
    const { f, onDeleted } = setup(async () => json(200, {}), true);
    const user = userEvent.setup();
    await user.type(screen.getByRole("textbox"), "pilote");
    await user.click(screen.getByRole("button", { name: "Delete the database" }));
    await waitFor(() => expect(onDeleted).toHaveBeenCalled());
    expect(f.mock.calls[0][1]?.body).toBe('{"confirm":"pilote","keepBackups":true}');
  });

  it("server warning passed to onDeleted", async () => {
    const { onDeleted } = setup(async () => json(200, { warning: "The database is deleted, but its backups could not be erased: see the console log." }), true);
    const user = userEvent.setup();
    await user.type(screen.getByRole("textbox"), "pilote");
    await user.click(screen.getByRole("button", { name: "Delete the database" }));
    await waitFor(() => expect(onDeleted).toHaveBeenCalledWith("The database is deleted, but its backups could not be erased: see the console log."));
  });
});
