import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { BrowserRouter, MemoryRouter, Route, Routes } from "react-router";
import CachePage from "./CachePage";
import { resetCacheCount, useCacheCount } from "../../layout/cacheCount";
import { strokeOffenders } from "../../ui/guards";

const MB = 1024 * 1024;
const PW = "Vk9cachePw31xQaBcDeFgHiJkLmNoPq2";
const PEM = "-----BEGIN CERTIFICATE-----\nMIIBcache\n-----END CERTIFICATE-----\n";

type Access = { name: string; clients: number; createdAt: string | null; state: "ok" | "deleting" | "custom" };

// The Go side lists by name; the page sorts anyway (given unsorted here).
const ACCESSES: Access[] = [
  { name: "shop-production", clients: 2, createdAt: "2026-12-02T10:00:00Z", state: "ok" },
  { name: "blog-production", clients: 1, createdAt: "2026-11-28T10:00:00Z", state: "ok" },
  { name: "shop-preview", clients: 1, createdAt: "2026-12-02T11:00:00Z", state: "ok" },
  { name: "shop-dev", clients: 0, createdAt: null, state: "ok" },
];

const view = (over: object = {}) => ({
  enabled: true,
  host: "db.example.com",
  port: 6380,
  tls: "domain",
  valkey: { usedBytes: 142 * MB, maxBytes: 785 * MB, evictedKeys: 0, clients: 4, authFailures10m: 3, startedAt: null },
  accesses: ACCESSES,
  ...over,
});

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
const err = (status: number, code: string, message: string) => json(status, { error: { code, message } });

type Answer = (url: string, init?: RequestInit) => Response | undefined;

// GET /api/v1/cache answers `get()` (re-evaluated on each read); `answer` takes the writes.
function serve(get: () => Response = () => json(200, view()), answer: Answer = () => undefined) {
  const f = vi.fn<(url: string, init?: RequestInit) => Promise<Response>>(async (url, init) => {
    const u = String(url);
    const hit = answer(u, init);
    if (hit) return hit;
    if (u === "/api/v1/cache" && (!init?.method || init.method === "GET")) return get();
    return json(404, { error: { code: "not_found", message: "Not found." } });
  });
  vi.stubGlobal("fetch", f);
  return f;
}
const reads = (f: ReturnType<typeof serve>) => f.mock.calls.filter(([u, i]) => String(u) === "/api/v1/cache" && (!i?.method || i.method === "GET")).length;
const writes = (f: ReturnType<typeof serve>) => f.mock.calls.filter(([, i]) => i?.method && i.method !== "GET");

function Count() {
  return <p data-testid="count">{String(useCacheCount())}</p>;
}

function renderPage() {
  return render(
    <MemoryRouter initialEntries={["/cache"]}>
      <Routes>
        <Route path="/cache" element={<><CachePage /><Count /></>} />
      </Routes>
    </MemoryRouter>,
  );
}

const table = () => screen.findByRole("table", { name: "Accesses" });
function row(name: string): HTMLElement {
  const hit = screen.getAllByRole("row").find((r) => r.querySelector("td b")?.textContent === name);
  if (!hit) throw new Error(`no row ${name}`);
  return hit;
}
async function menuOf(user: ReturnType<typeof userEvent.setup>, name: string) {
  await user.click(screen.getByRole("button", { name: `Actions for ${name}` }));
  return screen.getByRole("menu", { name: `Actions for ${name}` });
}
const sheet = () => screen.queryByRole("dialog");

beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
  resetCacheCount();
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("Cache page, list", () => {
  it("the four accesses sorted by name, their keys, client dots, dates and — when unknown", async () => {
    serve();
    renderPage();
    await table();
    expect(screen.getByRole("heading", { level: 1, name: "Cache" })).toBeInTheDocument();
    expect(screen.getByText("db.example.com:6380")).toBeInTheDocument();
    const names = screen.getAllByRole("row").slice(1).map((r) => r.querySelector("td b")?.textContent);
    expect(names).toEqual(["blog-production", "shop-dev", "shop-preview", "shop-production"]);
    expect(within(row("shop-dev")).getByText("keys shop-dev:*")).toBeInTheDocument();
    const cells = (n: string) => within(row(n)).getAllByRole("cell").map((c) => c.textContent);
    expect(cells("shop-production").slice(1, 3)).toEqual(["2 clients", "Dec 2"]);
    expect(cells("blog-production").slice(1, 3)).toEqual(["1 client", "Nov 28"]);
    expect(cells("shop-dev").slice(1, 3)).toEqual(["none", "—"]);
    expect(row("shop-production").querySelector(".bg-brand")).not.toBeNull();
    expect(row("shop-dev").querySelector(".bg-t4")).not.toBeNull();
    expect(screen.getByText("4 · sorted by name")).toBeInTheDocument();
    // Every row: Connect and its menu.
    for (const n of names) expect(within(row(n!)).getByRole("button", { name: "Connect" })).toBeInTheDocument();
  });

  it("the Valkey card: memory of its limit, clients, evicted keys, failed logins; — for unknown numbers", async () => {
    serve(() => json(200, view({ valkey: { usedBytes: null, maxBytes: null, evictedKeys: null, clients: null, authFailures10m: null, startedAt: null } })));
    renderPage();
    await table();
    expect(screen.getByRole("heading", { level: 2, name: "Valkey" })).toBeInTheDocument();
    expect(document.body.textContent).not.toContain("NaN");
    expect(screen.getAllByText("—").length).toBeGreaterThanOrEqual(4);
    expect(screen.queryByRole("progressbar")).toBeNull();
  });

  it("the Valkey card with numbers", async () => {
    serve();
    renderPage();
    await table();
    expect(screen.getByText("142 MB")).toBeInTheDocument();
    expect(screen.getByText(/785 MB/)).toBeInTheDocument();
    expect(screen.getByRole("progressbar", { name: "Memory used" })).toBeInTheDocument();
    expect(screen.getByText("since Valkey last started")).toBeInTheDocument();
    expect(screen.getByText("last 10 minutes")).toBeInTheDocument();
  });

  it("publishes the number of accesses for the sidebar", async () => {
    serve();
    renderPage();
    await table();
    expect(screen.getByTestId("count")).toHaveTextContent("4");
  });

  it("deletion not finished and custom rules: their pill, Delete only, no keys line for custom", async () => {
    serve(() => json(200, view({ accesses: [
      { name: "old", clients: 0, createdAt: null, state: "deleting" },
      { name: "Hand_Made", clients: 1, createdAt: null, state: "custom" },
      { name: "shop", clients: 0, createdAt: null, state: "ok" },
    ] })));
    const user = userEvent.setup();
    renderPage();
    await table();
    expect(within(row("old")).getByText("Deletion not finished")).toHaveAttribute("data-tone", "warn");
    expect(within(row("Hand_Made")).getByText("Custom rules")).toHaveAttribute("data-tone", "mute");
    expect(within(row("Hand_Made")).queryByText(/^keys /)).toBeNull();
    expect(within(row("old")).getByText("keys old:*")).toBeInTheDocument();
    for (const n of ["old", "Hand_Made"]) {
      expect(within(row(n)).queryByRole("button", { name: "Connect" })).toBeNull();
      const menu = await menuOf(user, n);
      expect(within(menu).getAllByRole("menuitem").map((m) => m.textContent)).toEqual(["Delete"]);
      await user.keyboard("{Escape}");
    }
    const menu = await menuOf(user, "shop");
    expect(within(menu).getAllByRole("menuitem").map((m) => m.textContent)).toEqual(["Connect", "New password", "Delete"]);
  });

  it("accesses unreadable: the message and Retry above the table, the card stays; Retry reads again", async () => {
    let body: object = view({ accesses: [], accessesError: "The cache did not answer, or another cache change is under way: try again in a few seconds." });
    const f = serve(() => json(200, body));
    const user = userEvent.setup();
    renderPage();
    expect(await screen.findByText(/The cache did not answer/)).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 2, name: "Valkey" })).toBeInTheDocument();
    expect(screen.queryByText("No access yet")).toBeNull();
    expect(screen.getByTestId("count")).toHaveTextContent("null");
    body = view();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    await table();
    expect(reads(f)).toBe(2);
    expect(screen.queryByText(/The cache did not answer/)).toBeNull();
  });

  it("page read fails: the message and Retry", async () => {
    let fail = true;
    serve(() => (fail ? err(500, "internal", "Internal error, see the console log.") : json(200, view())));
    const user = userEvent.setup();
    renderPage();
    expect(await screen.findByText("Internal error, see the console log.")).toBeInTheDocument();
    fail = false;
    await user.click(screen.getByRole("button", { name: "Retry" }));
    await table();
  });

  it("no access yet: the empty state with New access", async () => {
    serve(() => json(200, view({ accesses: [] })));
    renderPage();
    expect(await screen.findByText("No access yet")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "New access" })).toHaveLength(2);
    expect(screen.queryByRole("table")).toBeNull();
    expect(screen.getByTestId("count")).toHaveTextContent("0");
  });

  it("module off: the command that turns it on, no New access, no count", async () => {
    serve(() => json(200, { enabled: false }));
    renderPage();
    expect(await screen.findByText("The cache module is off")).toBeInTheDocument();
    expect(screen.getByText("sudo basalith module enable cache")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "New access" })).toBeNull();
    expect(screen.queryByRole("table")).toBeNull();
    expect(screen.getByTestId("count")).toHaveTextContent("null");
  });

  it("no colored stroke in the card, the table and its pills", async () => {
    serve(() => json(200, view({ accesses: [...ACCESSES, { name: "old", clients: 0, createdAt: null, state: "deleting" }] })));
    renderPage();
    const t = await table();
    const card = screen.getByRole("heading", { level: 2, name: "Valkey" }).parentElement!.parentElement!;
    for (const root of [t, card])
      for (const el of [root, ...root.querySelectorAll("[class]")]) expect(strokeOffenders(el.getAttribute("class") ?? "")).toEqual([]);
  });
});

describe("Cache page, new access", () => {
  const created = { name: "billing", url: `rediss://billing:${PW}@db.example.com:6380`, keyPrefix: "billing:" };

  it("errors while typing: format, reserved, already taken; nothing sent", async () => {
    const f = serve();
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(screen.getByRole("button", { name: "New access" }));
    const field = screen.getByLabelText("Name");
    await user.type(field, "Shop");
    expect(screen.getByText("Lowercase letters, digits, - and _, starting with a letter.")).toBeInTheDocument();
    await user.clear(field);
    await user.type(field, "basalith-x");
    expect(screen.getByText("default and the names starting with basalith are kept by Valkey.")).toBeInTheDocument();
    await user.clear(field);
    await user.type(field, "shop-dev");
    expect(screen.getByText("shop-dev already exists. To change its password, use New password in its menu.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Create access" }));
    expect(writes(f)).toHaveLength(0);
    await user.clear(field);
    await user.type(field, "x_1");
    expect(screen.queryByText(/Lowercase letters, digits, - and _, starting/)).toBeNull();
    expect(screen.getByText("x_1:")).toBeInTheDocument();
  });

  it("submit: one POST with the name, then the credentials sheet; the veil does not close it; I've copied it closes and reads again", async () => {
    const f = serve(undefined, (u, init) => (u === "/api/v1/cache/accesses" && init?.method === "POST" ? json(201, created) : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(screen.getByRole("button", { name: "New access" }));
    await user.type(screen.getByLabelText("Name"), "billing");
    await user.click(screen.getByRole("button", { name: "Create access" }));
    const s = await screen.findByRole("dialog", { name: "Access billing created" });
    expect(writes(f)).toHaveLength(1);
    expect(JSON.parse(String(writes(f)[0][1]?.body))).toEqual({ name: "billing" });
    expect(within(s).getByRole("group", { name: "REDIS_URL" }).textContent).toContain(PW);
    expect(s.textContent).toContain("billing:");
    expect(s.textContent).toContain("Shown only once");
    fireEvent.click(document.querySelector("[data-veil]")!);
    expect(sheet()).toBeInTheDocument();
    await user.click(within(s).getByRole("button", { name: "I've copied it" }));
    expect(sheet()).toBeNull();
    await waitFor(() => expect(reads(f)).toBe(2));
    expect(document.body.textContent).not.toContain(PW);
  });

  it("the password stays out of the address, the history and storage", async () => {
    window.history.replaceState(null, "", "/cache");
    serve(undefined, (u, init) => (u === "/api/v1/cache/accesses" && init?.method === "POST" ? json(201, created) : undefined));
    const user = userEvent.setup();
    render(<BrowserRouter><Routes><Route path="/cache" element={<CachePage />} /></Routes></BrowserRouter>);
    await table();
    await user.click(screen.getByRole("button", { name: "New access" }));
    await user.type(screen.getByLabelText("Name"), "billing");
    await user.click(screen.getByRole("button", { name: "Create access" }));
    await screen.findByRole("dialog", { name: "Access billing created" });
    expect(document.body.textContent).toContain(PW);
    const stored = (s: Storage) => Array.from({ length: s.length }, (_, i) => `${s.key(i)}=${s.getItem(s.key(i)!)}`).join("\n");
    for (const where of [window.location.href, JSON.stringify(window.history.state), stored(localStorage), stored(sessionStorage)])
      expect(where).not.toContain(PW);
    window.history.replaceState(null, "", "/");
  });

  it("self-signed server: REDIS_CA from the answer, and a warning shown", async () => {
    serve(() => json(200, view({ tls: "selfsigned", ca: PEM })), (u, init) => (u === "/api/v1/cache/accesses" && init?.method === "POST"
      ? json(201, { ...created, ca: PEM, warning: "The access works, but its creation date could not be saved." })
      : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(screen.getByRole("button", { name: "New access" }));
    await user.type(screen.getByLabelText("Name"), "billing");
    await user.click(screen.getByRole("button", { name: "Create access" }));
    const s = await screen.findByRole("dialog", { name: "Access billing created" });
    expect(within(s).getByRole("group", { name: "REDIS_CA" }).textContent).toContain("-----BEGIN CERTIFICATE-----");
    expect(s.textContent).toContain("tls: { ca: process.env.REDIS_CA }");
    expect(within(s).getByText("The access works, but its creation date could not be saved.")).toBeInTheDocument();
  });

  it("an error of the server shows in the panel, which stays open with the name", async () => {
    serve(undefined, (u, init) => (u === "/api/v1/cache/accesses" && init?.method === "POST"
      ? err(409, "cache_access_exists", "An access named billing already exists.")
      : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(screen.getByRole("button", { name: "New access" }));
    await user.type(screen.getByLabelText("Name"), "billing");
    await user.click(screen.getByRole("button", { name: "Create access" }));
    const s = await screen.findByRole("dialog", { name: "New cache access" });
    expect(await within(s).findByText("An access named billing already exists.")).toBeInTheDocument();
    expect(screen.getByLabelText("Name")).toHaveValue("billing");
  });
});

describe("Cache page, connect, new password, delete", () => {
  it("Connect: the URL with PASSWORD, the prefix, and a way to a new password", async () => {
    serve();
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(row("shop-dev")).getByRole("button", { name: "Connect" }));
    const s = screen.getByRole("dialog", { name: "Connect shop-dev" });
    expect(within(s).getByRole("group", { name: "REDIS_URL" }).textContent).toContain("rediss://shop-dev:PASSWORD@db.example.com:6380");
    await user.click(within(s).getByRole("button", { name: "Make a new one" }));
    expect(screen.getByRole("dialog", { name: "New password for shop-dev?" })).toBeInTheDocument();
  });

  it("Connect with a domain: the prefix line, ioredis and the rate limiter, the Edge note; no REDIS_CA", async () => {
    serve();
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(row("shop-dev")).getByRole("button", { name: "Connect" }));
    const section = within(screen.getByRole("dialog", { name: "Connect shop-dev" })).getByRole("region", { name: /^Cache/ });
    expect(section.textContent).toContain("Your keys start with shop-dev:; without the prefix, Valkey refuses the write.");
    expect(section.textContent).toContain("PASSWORD: the one shown when the access was created.");
    expect(section.textContent).toContain("Not from the Edge runtime");
    expect(section.textContent).toContain('keyPrefix: "shop-dev:rl"');
    expect(within(section).queryByRole("group", { name: "REDIS_CA" })).toBeNull();
    const files = within(section).getByRole("tablist", { name: "Cache files" });
    expect(within(files).getAllByRole("tab").map((t) => t.textContent)).toEqual(["lib/redis.ts", "lib/rate-limit.ts"]);
    expect(within(section).getByRole("tabpanel").textContent).not.toContain("REDIS_CA");
  });

  it("Connect on a self-signed server: REDIS_CA from the page read, and the ioredis tls option", async () => {
    serve(() => json(200, view({ tls: "selfsigned", ca: PEM })));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(row("shop-dev")).getByRole("button", { name: "Connect" }));
    const s = screen.getByRole("dialog", { name: "Connect shop-dev" });
    expect(within(s).getByRole("group", { name: "REDIS_CA" }).textContent).toContain("-----BEGIN CERTIFICATE-----");
    expect(within(s).getByRole("tabpanel").textContent).toContain("tls: { ca: process.env.REDIS_CA },");
    expect(s.textContent).not.toContain("rejectUnauthorized");
  });

  it("New password: confirmation, one POST, then the credentials sheet saying the old apps were disconnected", async () => {
    const f = serve(undefined, (u, init) => (u === "/api/v1/cache/accesses/shop-dev/password" && init?.method === "POST"
      ? json(200, { name: "shop-dev", url: `rediss://shop-dev:${PW}@db.example.com:6380`, keyPrefix: "shop-dev:" })
      : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(await menuOf(user, "shop-dev")).getByRole("menuitem", { name: "New password" }));
    const ask = screen.getByRole("dialog", { name: "New password for shop-dev?" });
    expect(writes(f)).toHaveLength(0);
    await user.click(within(ask).getByRole("button", { name: "Make a new password" }));
    const s = await screen.findByRole("dialog", { name: "New password for shop-dev" });
    expect(writes(f)).toHaveLength(1);
    expect(s.textContent).toContain("disconnected");
    expect(within(s).getByRole("group", { name: "REDIS_URL" }).textContent).toContain(PW);
    await user.click(within(s).getByRole("button", { name: "I've copied it" }));
    await waitFor(() => expect(reads(f)).toBe(2));
  });

  it("New password refused: the message in the confirmation", async () => {
    serve(undefined, (u, init) => (u.endsWith("/password") && init?.method === "POST"
      ? err(503, "cache_unavailable", "The cache did not answer, or another cache change is under way: try again in a few seconds.")
      : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(await menuOf(user, "shop-dev")).getByRole("menuitem", { name: "New password" }));
    const ask = screen.getByRole("dialog", { name: "New password for shop-dev?" });
    await user.click(within(ask).getByRole("button", { name: "Make a new password" }));
    expect(await within(ask).findByText(/The cache did not answer/)).toBeInTheDocument();
  });

  it("Delete: enabled on the exact name only, sends {confirm}; a 504 keeps the dialog with its message", async () => {
    const f = serve(undefined, (u, init) => (u === "/api/v1/cache/accesses/shop-dev" && init?.method === "DELETE"
      ? err(504, "cache_timeout", "Valkey took too long to delete the keys of shop-dev: the access is disabled; delete it again to finish.")
      : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(await menuOf(user, "shop-dev")).getByRole("menuitem", { name: "Delete" }));
    const d = screen.getByRole("dialog", { name: "Delete the access shop-dev?" });
    expect(d).toHaveAccessibleDescription("Its connections are cut, its login removed and all its keys deleted. The other accesses are not touched.");
    const go = within(d).getByRole("button", { name: "Delete access" });
    expect(go).toBeDisabled();
    await user.type(within(d).getByRole("textbox"), "shop-de");
    expect(go).toBeDisabled();
    await user.type(within(d).getByRole("textbox"), "v");
    expect(go).toBeEnabled();
    await user.click(go);
    expect(await within(d).findByText(/Valkey took too long to delete the keys of shop-dev/)).toBeInTheDocument();
    expect(writes(f)).toHaveLength(1);
    expect(JSON.parse(String(writes(f)[0][1]?.body))).toEqual({ confirm: "shop-dev" });
    expect(screen.getByRole("dialog", { name: "Delete the access shop-dev?" })).toBeInTheDocument();
    // The list is read again: the access now shows as not finished.
    await waitFor(() => expect(reads(f)).toBe(2));
  });

  it("Delete done: the dialog closes, the list and the count are read again", async () => {
    let list = ACCESSES;
    const f = serve(() => json(200, view({ accesses: list })), (u, init) => {
      if (u === "/api/v1/cache/accesses/shop-dev" && init?.method === "DELETE") {
        list = ACCESSES.filter((a) => a.name !== "shop-dev");
        return new Response(null, { status: 204 });
      }
      return undefined;
    });
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(await menuOf(user, "shop-dev")).getByRole("menuitem", { name: "Delete" }));
    const d = screen.getByRole("dialog", { name: "Delete the access shop-dev?" });
    await user.type(within(d).getByRole("textbox"), "shop-dev");
    await user.click(within(d).getByRole("button", { name: "Delete access" }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Delete the access shop-dev?" })).toBeNull());
    await waitFor(() => expect(screen.getByTestId("count")).toHaveTextContent("3"));
    expect(reads(f)).toBe(2);
  });

  it("a custom access deletes with its name in the path, encoded", async () => {
    const f = serve(() => json(200, view({ accesses: [{ name: "Hand Made", clients: 0, createdAt: null, state: "custom" }] })), (_u, init) => (init?.method === "DELETE" ? new Response(null, { status: 204 }) : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(await menuOf(user, "Hand Made")).getByRole("menuitem", { name: "Delete" }));
    const d = screen.getByRole("dialog", { name: "Delete the access Hand Made?" });
    // Custom rules: only the keys under its name go, not every key it reaches.
    expect(d).toHaveAccessibleDescription("Its connections are cut, its login removed and its keys starting with Hand Made: deleted. The other accesses are not touched.");
    await user.type(within(d).getByRole("textbox"), "Hand Made");
    await user.click(within(d).getByRole("button", { name: "Delete access" }));
    await waitFor(() => expect(writes(f)).toHaveLength(1));
    expect(String(writes(f)[0][0])).toBe("/api/v1/cache/accesses/Hand%20Made");
  });
});

describe("Cache page, count and focus", () => {
  it("a failed re-read keeps the number already published", async () => {
    let fail = false;
    const f = serve(() => (fail ? err(503, "cache_unavailable", "The cache did not answer.") : json(200, view())), (u, init) => (u.endsWith("/password") && init?.method === "POST"
      ? json(200, { name: "shop-dev", url: `rediss://shop-dev:${PW}@db.example.com:6380`, keyPrefix: "shop-dev:" })
      : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    expect(screen.getByTestId("count")).toHaveTextContent("4");
    await user.click(within(await menuOf(user, "shop-dev")).getByRole("menuitem", { name: "New password" }));
    await user.click(screen.getByRole("button", { name: "Make a new password" }));
    await screen.findByRole("dialog", { name: "New password for shop-dev" });
    fail = true;
    await user.click(screen.getByRole("button", { name: "I've copied it" }));
    expect(await screen.findByText(/Reading not refreshed: The cache did not answer/)).toBeInTheDocument();
    expect(reads(f)).toBe(2);
    expect(screen.getByTestId("count")).toHaveTextContent("4");
  });

  it("focus: back on New access after the credentials of a creation", async () => {
    serve(undefined, (u, init) => (u === "/api/v1/cache/accesses" && init?.method === "POST"
      ? json(201, { name: "billing", url: `rediss://billing:${PW}@db.example.com:6380`, keyPrefix: "billing:" })
      : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(screen.getByRole("button", { name: "New access" }));
    await user.type(screen.getByLabelText("Name"), "billing");
    await user.click(screen.getByRole("button", { name: "Create access" }));
    await user.click(await screen.findByRole("button", { name: "I've copied it" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "New access" })).toHaveFocus());
  });

  it("focus: back on the row's menu button after a new password", async () => {
    serve(undefined, (u, init) => (u.endsWith("/password") && init?.method === "POST"
      ? json(200, { name: "shop-dev", url: `rediss://shop-dev:${PW}@db.example.com:6380`, keyPrefix: "shop-dev:" })
      : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(await menuOf(user, "shop-dev")).getByRole("menuitem", { name: "New password" }));
    await user.click(screen.getByRole("button", { name: "Make a new password" }));
    await user.click(await screen.findByRole("button", { name: "I've copied it" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Actions for shop-dev" })).toHaveFocus());
  });

  it("focus: on New access once the deleted row is gone", async () => {
    let list = ACCESSES;
    serve(() => json(200, view({ accesses: list })), (_u, init) => {
      if (init?.method !== "DELETE") return undefined;
      list = ACCESSES.filter((a) => a.name !== "shop-dev");
      return new Response(null, { status: 204 });
    });
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(await menuOf(user, "shop-dev")).getByRole("menuitem", { name: "Delete" }));
    const d = screen.getByRole("dialog", { name: "Delete the access shop-dev?" });
    await user.type(within(d).getByRole("textbox"), "shop-dev");
    await user.click(within(d).getByRole("button", { name: "Delete access" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Actions for shop-dev" })).toBeNull());
    await waitFor(() => expect(screen.getByRole("button", { name: "New access" })).toHaveFocus());
  });

  it("Make a new one: a visible hover", async () => {
    serve();
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(row("shop-dev")).getByRole("button", { name: "Connect" }));
    const link = screen.getByRole("button", { name: "Make a new one" });
    expect(link.className).toMatch(/(^|\s)text-t2(\s|$)/);
    expect(link.className).toMatch(/hover:text-t1/);
  });
});
