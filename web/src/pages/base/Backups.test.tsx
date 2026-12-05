import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import Backups from "./Backups";
import { legacyClasses } from "../../testkit/legacy";
import { json, renderRoute, UNKNOWN_BASE } from "./testkit";

let server: Record<string, unknown> = { publicHost: "db.exemple.fr", poolerPort: 6543, backupTime: "02:30", backupsEnabled: true };
const two = {
  backups: [
    { file: "monapp-20261114T023000Z.dump", at: "2026-11-14T02:30:00Z", sizeBytes: 3 * 1024 * 1024 },
    { file: "monapp-20261113T023000Z.dump", at: "2026-11-13T02:30:00Z", sizeBytes: 2048 },
  ],
  retentionDays: 7,
  enabled: true,
};

let backups: unknown;
let backupsStatus: number;

function mockFetch() {
  const f = vi.fn<(url: string, init?: RequestInit) => Promise<Response>>(async (url) => {
    const u = String(url);
    if (u.endsWith("/server")) return json(200, server);
    if (backupsStatus === 404) return json(404, UNKNOWN_BASE);
    if (u.endsWith("/backups")) return json(200, backups);
    return json(200, { project: { name: "monapp", status: "healthy", statusReason: "" } });
  });
  vi.stubGlobal("fetch", f);
  return f;
}

const backupCalls = (f: ReturnType<typeof mockFetch>) =>
  f.mock.calls.map((c) => String(c[0])).filter((u) => u.endsWith("/backups"));

const page = () => renderRoute("/projects/monapp/backups", "/projects/:name/backups", <Backups />);

// user-event installs its own clipboard: we replace it after setup().
function setClipboard(value: unknown) {
  Object.defineProperty(navigator, "clipboard", { configurable: true, value });
}

beforeEach(() => {
  backups = two;
  backupsStatus = 200;
});
afterEach(() => vi.unstubAllGlobals());

describe("Backups", () => {
  it("two rows, the most recent first, with the command and the file name", async () => {
    const f = mockFetch();
    page();
    const rows = (await screen.findAllByRole("row")).slice(1);
    expect(rows).toHaveLength(2);
    expect(rows[0]).toHaveTextContent("3.0 MB");
    expect(rows[0]).toHaveTextContent("sudo basalith restore monapp monapp-20261114T023000Z.dump");
    expect(rows[1]).toHaveTextContent("sudo basalith restore monapp monapp-20261113T023000Z.dump");
    expect(document.body.textContent).not.toContain("--replace");
    expect(backupCalls(f)).toEqual(["/api/v1/projects/monapp/backups"]);
  });

  // The restored database name carries the date of the restore day
  // (backup.RestoreNames), not the one of the chosen backup.
  it("help: the new database is dated with the restore day", async () => {
    mockFetch();
    page();
    await screen.findAllByRole("row");
    expect(document.body.textContent).toContain("monapp_restore_<today's date>");
  });

  it("policy: server time and retention duration", async () => {
    mockFetch();
    page();
    expect(await screen.findByText("Every night at 02:30 · kept 7 days")).toBeInTheDocument();
  });

  it("policy: a server on another clock shows the browser's time first", async () => {
    const browser = -new Date().getTimezoneOffset();
    const before = server;
    server = { ...server, utcOffsetMinutes: browser + 60 };
    try {
      mockFetch();
      page();
      expect(await screen.findByText("Every night at 01:30 your time (02:30 server time) · kept 7 days")).toBeInTheDocument();
    } finally {
      server = before;
    }
  });

  it.each([
    [0, "0 days"],
    [1, "1 day"],
    [2, "2 days"],
  ])("policy: English plural of the retention days (%i)", async (days, text) => {
    backups = { ...two, retentionDays: days };
    mockFetch();
    page();
    expect(await screen.findByText(`Every night at 02:30 · kept ${text}`)).toBeInTheDocument();
  });

  it("copies the restore command", async () => {
    mockFetch();
    const user = userEvent.setup();
    const writeText = vi.fn(async () => {});
    setClipboard({ writeText });
    page();
    const rows = (await screen.findAllByRole("row")).slice(1);
    await user.click(within(rows[1]).getByRole("button", { name: "Copy" }));
    expect(writeText).toHaveBeenCalledWith("sudo basalith restore monapp monapp-20261113T023000Z.dump");
    expect(within(rows[1]).getByRole("button", { name: "Copied" })).toBeInTheDocument();
  });

  it("empty list: the first one runs tonight at the server time", async () => {
    backups = { backups: [], retentionDays: 7, enabled: true };
    mockFetch();
    page();
    expect(await screen.findByText("No backups yet. The first one runs tonight at 02:30.")).toBeInTheDocument();
    expect(screen.queryByRole("table")).toBeNull();
  });

  it("backups off: the command to turn them on", async () => {
    backups = { backups: [], retentionDays: 7, enabled: false };
    mockFetch();
    page();
    expect(await screen.findByText("Backups are off")).toBeInTheDocument();
    expect(screen.getByText("sudo basalith module enable backups")).toBeInTheDocument();
    // Warning banner: a "warn" Callout (note), command and copy inside.
    const note = screen.getByRole("note");
    expect(note).toHaveClass("bg-warn-soft");
    expect(note).toContainElement(screen.getByText("sudo basalith module enable backups"));
    expect(within(note).getByRole("button", { name: "Copy" })).toBeInTheDocument();
    expect(screen.queryByText(/The first one runs tonight/)).toBeNull();
  });

  it("Refresh reads the list again", async () => {
    const f = mockFetch();
    const user = userEvent.setup();
    page();
    await screen.findAllByRole("row");
    await user.click(screen.getByRole("button", { name: "Refresh" }));
    await vi.waitFor(() => expect(backupCalls(f)).toHaveLength(2));
  });

  it("unknown database: \"No project\"", async () => {
    backupsStatus = 404;
    mockFetch();
    page();
    expect(await screen.findByText(/No project/)).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("design system: board table, no styles.css class", async () => {
    mockFetch();
    const { container } = page();
    const rows = await screen.findAllByRole("row");
    const head = within(rows[0]).getAllByRole("columnheader");
    expect(head.map((h) => h.textContent)).toEqual(["Date", "Size", "Restore"]);
    // Headers: board labels (mono capitals, t3).
    for (const h of head) {
      expect(h).toHaveClass("text-[12px]", "text-t3");
      expect(h).not.toHaveClass("font-mono", "uppercase");
    }
    expect(screen.getByRole("button", { name: "Refresh" })).toHaveClass("bg-surface");
    expect(await legacyClasses(container)).toEqual([]);
  });

  it("off: no styles.css class", async () => {
    backups = { backups: [], retentionDays: 7, enabled: false };
    mockFetch();
    const { container } = page();
    await screen.findByText("Backups are off");
    expect(await legacyClasses(container)).toEqual([]);
  });
});
