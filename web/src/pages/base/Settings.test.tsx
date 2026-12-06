import { useEffect } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import Settings from "./Settings";
import { ConnectProvider } from "../../connect/ConnectContext";
import { json, UNKNOWN_BASE } from "./testkit";
import { legacyClasses } from "../../testkit/legacy";

const PW = "s3cretPW";
const withPw = {
  databaseUrl: `postgresql://monapp:${PW}@h:6543/monapp?sslmode=require`,
  directUrl: `postgresql://monapp_migrate:${PW}@h:5432/monapp?sslmode=require`,
  passwordShown: true,
};
const server = { publicHost: "db.exemple.fr", poolerPort: 6543, backupDir: "/data/b", backupRetentionDays: 7, backupTime: "03:00" };
const proj = { name: "monapp", status: "healthy", statusReason: "", lastBackupAt: null, tables: 3, sizeBytes: 27 * 1024 * 1024 };

let projStatus: number;
let reset: unknown;

function mockFetch() {
  const f = vi.fn<(url: string, init?: RequestInit) => Promise<Response>>(async (url, init) => {
    const u = String(url);
    if (u.endsWith("/server")) return json(200, server);
    if (u.endsWith("/reset-password")) return json(200, reset);
    if (init?.method === "DELETE") return json(200, {});
    if (projStatus === 404) return json(404, UNKNOWN_BASE);
    return json(200, { project: proj });
  });
  vi.stubGlobal("fetch", f);
  return f;
}

const resetCalls = (f: ReturnType<typeof mockFetch>) =>
  f.mock.calls.filter((c) => String(c[0]).endsWith("/reset-password"));

const seen: { state: unknown } = { state: "init" };
function Where() {
  const l = useLocation();
  return <p data-testid="where">{l.pathname}|{JSON.stringify(l.state)}</p>;
}
function Probe() {
  const st = useLocation().state;
  useEffect(() => { seen.state = st; });
  return null;
}

const renderPage = (entry = "/projects/monapp/settings") =>
  render(
    <MemoryRouter initialEntries={[entry]}>
      <ConnectProvider>
        <Routes>
          <Route path="/projects/:name/settings" element={<><Probe /><Settings /></>} />
          <Route path="*" element={<Where />} />
        </Routes>
      </ConnectProvider>
    </MemoryRouter>,
  );

function setVisibility(v: "visible" | "hidden") {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => v });
  document.dispatchEvent(new Event("visibilitychange"));
}

beforeEach(() => {
  projStatus = 200;
  reset = { ...withPw, warning: "Pooler to reload." };
  seen.state = "init";
  setVisibility("visible");
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("Settings", () => {
  // Moved from Connect.test.tsx ("without a password"): regeneration lives here.
  it("regenerate: confirmation, a single call, the panel opens with the new password", async () => {
    const f = mockFetch();
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: "Regenerate password" }));
    expect(screen.getByText("The connections open with the old password will be cut.")).toBeInTheDocument();
    expect(resetCalls(f)).toHaveLength(0);
    const regen = screen.getByRole("button", { name: "Regenerate" });
    // Two synchronous clicks in the same batch: only the useRef guard tells them apart.
    act(() => { fireEvent.click(regen); fireEvent.click(regen); });

    const panel = await screen.findByRole("dialog", { name: "Connect monapp to your project" });
    expect(within(panel).getByText(/shown only once/)).toBeInTheDocument();
    expect(within(panel).getByText("Pooler to reload.")).toBeInTheDocument();
    expect(resetCalls(f)).toHaveLength(1);
    expect(resetCalls(f)[0][1]?.method).toBe("POST");
    // The connection received is enough: no read of /connection.
    expect(f.mock.calls.some((c) => String(c[0]).endsWith("/connection"))).toBe(false);
    expect(document.body.textContent).not.toContain(PW);
    expect(document.body.textContent).toContain("••••••••");
    expect(screen.getByText(/Password regenerated/)).toBeInTheDocument();

    await user.click(within(panel).getByRole("button", { name: "Show the password" }));
    expect(panel.textContent).toContain(withPw.databaseUrl);
    // The URLs go through neither a request URL nor the router state.
    expect(f.mock.calls.some((c) => String(c[0]).includes(PW))).toBe(false);
    expect(JSON.stringify(seen.state ?? null)).not.toContain(PW);

    // Closed (after confirmation), the password is gone from the page.
    await user.click(within(panel).getByRole("button", { name: "I've copied it" }));
    await user.click(screen.getByRole("button", { name: "Yes, close" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(document.body.textContent).not.toContain(PW);
    expect(screen.getByText(/Password regenerated/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Regenerate password" })).toBeInTheDocument();
  });

  it("regenerate: when the panel closes, focus returns to \"Regenerate password\"", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: "Regenerate password" }));
    await user.click(screen.getByRole("button", { name: "Regenerate" }));
    const panel = await screen.findByRole("dialog", { name: "Connect monapp to your project" });
    expect(panel).toHaveFocus();
    await user.click(within(panel).getByRole("button", { name: "I've copied it" }));
    await user.click(screen.getByRole("button", { name: "Yes, close" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Regenerate password" })).toHaveFocus();
  });

  it("arrival through #password: focus is on \"Regenerate password\"", async () => {
    mockFetch();
    renderPage("/projects/monapp/settings#password");
    const btn = await screen.findByRole("button", { name: "Regenerate password" });
    await waitFor(() => expect(btn).toHaveFocus());
    expect(btn.closest("section")).toHaveAttribute("id", "password");
  });

  it("regenerate: Cancel calls nothing", async () => {
    const f = mockFetch();
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: "Regenerate password" }));
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.getByRole("button", { name: "Regenerate password" })).toBeInTheDocument();
    expect(resetCalls(f)).toHaveLength(0);
  });

  it("regenerate: the API error is shown", async () => {
    const f = vi.fn<(url: string, init?: RequestInit) => Promise<Response>>(async (url) => {
      const u = String(url);
      if (u.endsWith("/server")) return json(200, server);
      if (u.endsWith("/reset-password")) return json(500, { error: { code: "internal", message: "Regeneration failed." } });
      return json(200, { project: proj });
    });
    vi.stubGlobal("fetch", f);
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: "Regenerate password" }));
    await user.click(screen.getByRole("button", { name: "Regenerate" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Regeneration failed.");
  });

  it("danger zone: delete → back to the home page with the message", async () => {
    const f = mockFetch();
    const user = userEvent.setup();
    renderPage();
    expect(await screen.findByRole("heading", { name: "Danger zone" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Delete database" }));
    const dialog = screen.getByRole("dialog", { name: "Delete monapp?" });
    expect(within(dialog).getByText("The database, its 3 tables and 27 MB of data")).toBeInTheDocument();
    await user.type(within(dialog).getByRole("textbox"), "monapp");
    await user.click(within(dialog).getByRole("button", { name: "Delete the database" }));
    expect(await screen.findByTestId("where")).toHaveTextContent('/|{"deleted":"monapp"}');
    expect(f.mock.calls.some(([, i]) => i?.method === "DELETE")).toBe(true);
  });

  // Taken from the old Project.test.tsx (835eef7): deletion lives here.
  it("DELETE in flight: no polling request", async () => {
    vi.useFakeTimers();
    let releaseDelete: (() => void) | null = null;
    const f = vi.fn((url: string, init?: RequestInit) => {
      if (String(url).endsWith("/server")) return Promise.resolve(json(200, server));
      if (init?.method === "DELETE") {
        return new Promise<Response>((r) => { releaseDelete = () => r(json(200, { warning: "Backups not erased." })); });
      }
      return Promise.resolve(json(200, { project: proj }));
    });
    vi.stubGlobal("fetch", f);
    renderPage();
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    fireEvent.click(screen.getByRole("button", { name: "Delete database" }));
    const dialog = screen.getByRole("dialog");
    fireEvent.change(within(dialog).getByRole("textbox"), { target: { value: "monapp" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete the database" }));
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(releaseDelete).not.toBeNull();
    const before = f.mock.calls.length;
    await act(async () => { await vi.advanceTimersByTimeAsync(45_000); });
    expect(f.mock.calls.length).toBe(before);
    await act(async () => { releaseDelete!(); await vi.advanceTimersByTimeAsync(0); });
    expect(screen.getByTestId("where")).toHaveTextContent('/|{"deleted":"monapp","warning":"Backups not erased."}');
  });

  it("database deleted while displayed (404): \"No project\"", async () => {
    vi.useFakeTimers();
    mockFetch();
    renderPage();
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(screen.getByRole("button", { name: "Delete database" })).toBeInTheDocument();
    projStatus = 404;
    await act(async () => { await vi.advanceTimersByTimeAsync(15_000); });
    expect(screen.getByText(/No project/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete database" })).toBeNull();
  });
});

describe("Settings, design system", () => {
  it("password, confirmation and danger zone: no styles.css class", async () => {
    mockFetch();
    const user = userEvent.setup();
    const { container } = renderPage();
    const zone = (await screen.findByRole("heading", { name: "Danger zone" })).closest("section")!;
    // DangerZone of ui/: the card with the red border.
    expect(zone.querySelector(".border-err-line")).not.toBeNull();
    expect(within(zone).getByRole("button", { name: "Delete database" })).toBeInTheDocument();
    expect(await legacyClasses(container)).toEqual([]);
    await user.click(screen.getByRole("button", { name: "Regenerate password" }));
    expect(screen.getByRole("alertdialog")).toHaveTextContent("The connections open with the old password will be cut.");
    expect(await legacyClasses(container)).toEqual([]);
  });

  // Empty, the status region stays in the accessibility tree: its content is announced.
  it("empty status region: present, never hidden", async () => {
    mockFetch();
    renderPage();
    await screen.findByRole("heading", { name: "Danger zone" });
    const zone = screen.getByRole("status");
    expect(zone).toBeEmptyDOMElement();
    expect(zone).not.toHaveAttribute("hidden");
    expect(zone.className).not.toMatch(/(^|\s)(hidden|empty:hidden)(\s|$)/);
  });

  it("confirmation in place: t1 text on the warn-soft background, no border", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: "Regenerate password" }));
    const ask = screen.getByRole("alertdialog");
    expect(ask).toHaveClass("bg-warn-soft");
    expect(ask.className).not.toMatch(/(^|\s)border(\s|-)/);
    expect(screen.getByText("The connections open with the old password will be cut.")).toHaveClass("text-t1");
  });
});

describe("Settings, cache", () => {
  const CACHE_PW = "Vk9cachePw31xQ";
  const cacheConn = { url: `rediss://monapp:${CACHE_PW}@db.exemple.fr:6380`, keyPrefix: "monapp:", passwordShown: true };
  const cacheOn = { ...server, cache: { enabled: true, port: 6380, usedBytes: 1, maxBytes: 2, evictedKeys: 0, clients: 1 } };
  const noPwConn = {
    databaseUrl: "postgresql://monapp:PASSWORD@h:6543/monapp?sslmode=require",
    directUrl: "postgresql://monapp_migrate:PASSWORD@h:5432/monapp?sslmode=require",
    passwordShown: false,
  };

  type Answer = (u: string, init?: RequestInit) => Response | undefined;
  function serve(project: object, srv: object = cacheOn, answer: Answer = () => undefined) {
    const f = vi.fn<(url: string, init?: RequestInit) => Promise<Response>>(async (url, init) => {
      const u = String(url);
      const a = answer(u, init);
      if (a) return a;
      if (u.endsWith("/server")) return json(200, srv);
      if (u.endsWith("/connection")) return json(200, noPwConn);
      return json(200, { project: { ...proj, ...project } });
    });
    vi.stubGlobal("fetch", f);
    return f;
  }
  const cacheCard = async () => (await screen.findByRole("heading", { name: "Cache" })).closest("section")!;

  it("module off: the command, no action", async () => {
    serve({ cache: false }, { ...server, cache: null });
    renderPage();
    const card = await cacheCard();
    expect(card.textContent).toContain("The cache module is off");
    expect(within(card).getByText("sudo basalith module enable cache")).toBeInTheDocument();
    expect(within(card).queryByRole("button", { name: /cache/i })).not.toBeInTheDocument();
  });

  it("Valkey did not answer: unknown, never \"no cache\", no action", async () => {
    serve({ cache: false, cacheUnknown: true });
    renderPage();
    const card = await cacheCard();
    expect(card.textContent).toContain("unknown");
    expect(within(card).queryByRole("button", { name: "Add a cache" })).not.toBeInTheDocument();
  });

  it("add: one POST, the panel opens with the cache password, which stays out of the URL, router state and storage", async () => {
    const f = serve({ cache: false }, cacheOn, (u, init) => (u.endsWith("/monapp/cache") && init?.method === "POST" ? json(200, cacheConn) : undefined));
    const user = userEvent.setup();
    renderPage();
    const card = await cacheCard();
    await user.click(within(card).getByRole("button", { name: "Add a cache" }));
    const panel = await screen.findByRole("dialog", { name: "Connect monapp to your project" });
    expect(await within(panel).findByText("The cache password is shown only once: copy REDIS_URL now.")).toBeInTheDocument();
    const adds = f.mock.calls.filter((c) => String(c[0]).endsWith("/monapp/cache"));
    expect(adds).toHaveLength(1);
    expect(adds[0][1]?.method).toBe("POST");
    expect(document.body.textContent).not.toContain(CACHE_PW);
    await user.click(within(panel).getByRole("button", { name: "Show the password" }));
    expect(panel.textContent).toContain(CACHE_PW);
    expect(f.mock.calls.some((c) => String(c[0]).includes(CACHE_PW))).toBe(false);
    expect(JSON.stringify(seen.state ?? null)).not.toContain(CACHE_PW);
    for (const s of [localStorage, sessionStorage])
      for (let i = 0; i < s.length; i++) expect(s.getItem(s.key(i)!)).not.toContain(CACHE_PW);
    // The section says it has a cache, without waiting for the next read.
    expect(within(card).getByRole("button", { name: "Regenerate cache password" })).toBeInTheDocument();
  });

  it("add refused (reserved name): the API message", async () => {
    serve({ cache: false }, cacheOn, (u, init) => (u.endsWith("/cache") && init?.method === "POST"
      ? json(422, { error: { code: "cache_name_reserved", message: "default cannot have a cache: the name default and the names starting with basalith are reserved for Valkey." } })
      : undefined));
    const user = userEvent.setup();
    renderPage();
    const card = await cacheCard();
    await user.click(within(card).getByRole("button", { name: "Add a cache" }));
    expect(await within(card).findByRole("alert")).toHaveTextContent("reserved for Valkey");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("regenerate the cache password: confirmation, one POST, the panel", async () => {
    const f = serve({ cache: true }, cacheOn, (u) => (u.endsWith("/cache/reset-password") ? json(200, cacheConn) : undefined));
    const user = userEvent.setup();
    renderPage();
    const card = await cacheCard();
    await user.click(within(card).getByRole("button", { name: "Regenerate cache password" }));
    const ask = within(card).getByRole("alertdialog");
    expect(ask).toHaveTextContent("The cache connections open with the old password will be cut.");
    expect(f.mock.calls.filter((c) => String(c[0]).endsWith("/cache/reset-password"))).toHaveLength(0);
    await user.click(within(ask).getByRole("button", { name: "Regenerate" }));
    expect(await screen.findByText("The cache password is shown only once: copy REDIS_URL now.")).toBeInTheDocument();
    const calls = f.mock.calls.filter((c) => String(c[0]).endsWith("/cache/reset-password"));
    expect(calls).toHaveLength(1);
    expect(calls[0][1]?.method).toBe("POST");
  });

  it("regenerate the cache password: \"Regenerating…\" and disabled while the request runs", async () => {
    let answer!: (r: Response) => void;
    const base = serve({ cache: true });
    vi.stubGlobal("fetch", vi.fn((url: string, init?: RequestInit) => (String(url).endsWith("/cache/reset-password")
      ? new Promise<Response>((r) => { answer = r; })
      : base(url, init))));
    const user = userEvent.setup();
    renderPage();
    const card = await cacheCard();
    await user.click(within(card).getByRole("button", { name: "Regenerate cache password" }));
    await user.click(within(card).getByRole("button", { name: "Regenerate" }));
    expect(within(card).getByRole("button", { name: "Regenerating…" })).toBeDisabled();
    await act(async () => answer(json(200, cacheConn)));
    expect(await screen.findByText("The cache password is shown only once: copy REDIS_URL now.")).toBeInTheDocument();
  });

  it("remove: needs the typed name, then DELETE with the confirmation", async () => {
    const f = serve({ cache: true }, cacheOn, (u, init) => (u.endsWith("/monapp/cache") && init?.method === "DELETE" ? new Response(null, { status: 204 }) : undefined));
    const user = userEvent.setup();
    renderPage();
    const card = await cacheCard();
    await user.click(within(card).getByRole("button", { name: "Remove the cache" }));
    const dialog = screen.getByRole("dialog", { name: "Remove the cache of monapp?" });
    const confirm = within(dialog).getByRole("button", { name: "Remove the cache" });
    expect(confirm).toBeDisabled();
    await user.type(within(dialog).getByRole("textbox"), "monap");
    expect(confirm).toBeDisabled();
    await user.click(confirm);
    expect(f.mock.calls.some(([, i]) => i?.method === "DELETE")).toBe(false);
    await user.type(within(dialog).getByRole("textbox"), "p");
    expect(confirm).toBeEnabled();
    await user.click(confirm);
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    const dels = f.mock.calls.filter(([, i]) => i?.method === "DELETE");
    expect(dels).toHaveLength(1);
    expect(String(dels[0][0])).toBe("/api/v1/projects/monapp/cache");
    expect(JSON.parse(String(dels[0][1]?.body))).toEqual({ confirm: "monapp" });
    expect(within(card).getByRole("button", { name: "Add a cache" })).toHaveFocus();
    expect(within(card).getByRole("status")).toHaveTextContent("Cache removed.");
  });

  it("arrival through #cache: focus is on the cache action", async () => {
    serve({ cache: true });
    renderPage("/projects/monapp/settings#cache");
    const btn = await screen.findByRole("button", { name: "Regenerate cache password" });
    await waitFor(() => expect(btn).toHaveFocus());
    expect(btn.closest("section")).toHaveAttribute("id", "cache");
  });

  it("no styles.css class in the cache section and its dialog", async () => {
    serve({ cache: true });
    const user = userEvent.setup();
    renderPage();
    const card = await cacheCard();
    expect(await legacyClasses(card)).toEqual([]);
    await user.click(within(card).getByRole("button", { name: "Remove the cache" }));
    expect(await legacyClasses(screen.getByRole("dialog"))).toEqual([]);
  });
});
