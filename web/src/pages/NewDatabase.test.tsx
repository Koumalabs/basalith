import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { BrowserRouter, MemoryRouter, Route, Routes, useLocation } from "react-router";
import { ORM_KEY } from "./NewDatabase";
import { NewDatabaseProvider, NewDatabaseRedirect } from "./NewDatabaseContext";
import { BASES_CHANGED_EVENT } from "../layout/baseList";
import { buttonClass } from "../ui";
import { strokeOffenders } from "../ui/guards";

const PW = "k7QzS3cret9xLw";
const conn = {
  databaseUrl: `postgresql://monapp:${PW}@db.exemple.fr:6432/monapp?sslmode=require`,
  directUrl: `postgresql://monapp:${PW}@db.exemple.fr:6432/monapp_migrate?sslmode=require`,
  passwordShown: true,
};
const server = { backupsEnabled: true, backupTime: "03:00", publicHost: "db.exemple.fr", poolerPort: 6432 };

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

type Post = () => Promise<Response>;
// /api/v1/server answers `srv`; the creation POST goes through `post`.
function mockFetch(post: Post = async () => json({ project: { name: "monapp" }, connection: conn }, 201), srv: object = server) {
  const f = vi.fn(async (url: string, init?: RequestInit) => {
    if (init?.method === "POST") return post();
    if (String(url) === "/api/v1/server") return json(srv);
    return json({});
  });
  vi.stubGlobal("fetch", f);
  return f;
}
const posts = (f: ReturnType<typeof mockFetch>) => f.mock.calls.filter((c) => c[1]?.method === "POST");

function Probe() {
  const l = useLocation();
  return <p data-testid="loc">{l.pathname + l.search}</p>;
}

// The real way in: /new-database leads to the home page with the panel open.
const appRoutes = (
  <NewDatabaseProvider>
    <Routes>
      <Route path="/new-database" element={<NewDatabaseRedirect />} />
      <Route path="*" element={<Probe />} />
    </Routes>
  </NewDatabaseProvider>
);

function renderPage() {
  return render(<MemoryRouter initialEntries={["/new-database"]}>{appRoutes}</MemoryRouter>);
}

const panel = () => screen.queryByRole("dialog");

function stepOf(name: string) {
  return screen.getByRole("list", { name: "Steps" }).querySelector(`[aria-current="step"]`)?.textContent?.includes(name);
}

async function toStep2(user: ReturnType<typeof userEvent.setup>, name = "monapp") {
  await user.type(screen.getByLabelText("Database name"), name);
  await user.click(screen.getByRole("button", { name: "Continue" }));
}

async function toStep3(user: ReturnType<typeof userEvent.setup>) {
  await toStep2(user);
  await user.click(screen.getByRole("button", { name: "Create the database" }));
  await screen.findByRole("heading", { level: 2, name: "monapp is ready" });
}

beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("New database, step 1: the name", () => {
  it("title, steps and current step announced", async () => {
    mockFetch();
    renderPage();
    expect(screen.getByRole("heading", { level: 2, name: "New database" })).toBeInTheDocument();
    const steps = within(screen.getByRole("list", { name: "Steps" })).getAllByRole("listitem");
    expect(steps.map((s) => s.textContent)).toEqual([
      expect.stringContaining("Name"),
      expect.stringContaining("Your project"),
      expect.stringContaining("Connection"),
    ]);
    expect(steps[0]).toHaveAttribute("aria-current", "step");
    expect(steps[1]).not.toHaveAttribute("aria-current");
    expect(steps[0]).toHaveTextContent(/current/);
    expect(await screen.findByText("every night around 03:00")).toBeInTheDocument();
  });

  it("Continue follows the validity of the name; \"Will be created\" shows the names and the backup time", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderPage();
    const input = screen.getByLabelText("Database name");
    await user.type(input, "1abc");
    expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();
    await user.clear(input);
    await user.type(input, "monapp");
    expect(screen.getByRole("button", { name: "Continue" })).toBeEnabled();
    const will = screen.getByRole("list", { name: "Will be created" });
    expect(within(will).getAllByText("monapp")).toHaveLength(2);
    expect(within(will).getByText("monapp_migrate")).toBeInTheDocument();
    expect(await within(will).findByText("every night around 03:00")).toBeInTheDocument();
    expect(within(will).getByText("Backups")).toBeInTheDocument();
    expect(within(will).queryByText(/^Backed up/)).not.toBeInTheDocument();
  });

  it("Backups module turned off: the database will not be backed up", async () => {
    mockFetch(undefined, { ...server, backupsEnabled: false });
    renderPage();
    expect(await screen.findByText("not backed up: Backups module turned off")).toBeInTheDocument();
  });

  it("Enter goes to step 2", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderPage();
    await user.type(screen.getByLabelText("Database name"), "monapp{Enter}");
    expect(await screen.findByRole("radiogroup")).toBeInTheDocument();
    expect(stepOf("Your project")).toBe(true);
  });

  it("a panel over the home page: Cancel closes it, the page stays", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderPage();
    expect(screen.getByTestId("loc")).toHaveTextContent(/^\/$/);
    expect(panel()).toHaveAttribute("aria-modal", "true");
    expect(document.activeElement).toBe(screen.getByLabelText("Database name"));
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(panel()).not.toBeInTheDocument();
    expect(screen.getByTestId("loc")).toHaveTextContent(/^\/$/);
  });

  it("before creation, a click on the overlay closes the panel", async () => {
    mockFetch();
    renderPage();
    fireEvent.click(document.querySelector("[data-veil]")!);
    expect(panel()).not.toBeInTheDocument();
  });
});

describe("New database, step 2: your project", () => {
  it("four choices, Prisma 7 by default without storage; nothing is created before \"Create the database\"", async () => {
    const f = mockFetch();
    const user = userEvent.setup();
    renderPage();
    await toStep2(user);
    const radios = within(screen.getByRole("radiogroup")).getAllByRole("radio");
    expect(radios.map((r) => r.getAttribute("aria-label") ?? r.closest("label")?.querySelector("b")?.textContent)).toEqual([
      "Prisma 7", "Prisma 6", "Drizzle", "Other",
    ]);
    expect(screen.getByRole("radio", { name: /Prisma 7/ })).toBeChecked();
    await user.click(screen.getByRole("radio", { name: /Drizzle/ }));
    expect(screen.getByRole("radio", { name: /Drizzle/ })).toBeChecked();
    expect(posts(f)).toHaveLength(0);
  });

  it("the last choice is offered by default", async () => {
    localStorage.setItem(ORM_KEY, "drizzle");
    mockFetch();
    const user = userEvent.setup();
    renderPage();
    await toStep2(user);
    expect(screen.getByRole("radio", { name: /Drizzle/ })).toBeChecked();
    await user.click(screen.getByRole("radio", { name: /Other/ }));
    expect(localStorage.getItem(ORM_KEY)).toBe("other");
  });

  it("the old French value (\"autre\") is an unknown value: Prisma 7", async () => {
    localStorage.setItem(ORM_KEY, "autre");
    mockFetch();
    const user = userEvent.setup();
    renderPage();
    await toStep2(user);
    expect(screen.getByRole("radio", { name: /Prisma 7/ })).toBeChecked();
  });

  it("the choice stored under the old French key is ignored: Prisma 7", async () => {
    localStorage.setItem("basalith.nouvelle-base.orm", "drizzle");
    mockFetch();
    const user = userEvent.setup();
    renderPage();
    await toStep2(user);
    expect(screen.getByRole("radio", { name: /Prisma 7/ })).toBeChecked();
  });

  it("unknown stored value: Prisma 7", async () => {
    localStorage.setItem(ORM_KEY, "sequelize");
    mockFetch();
    const user = userEvent.setup();
    renderPage();
    await toStep2(user);
    expect(screen.getByRole("radio", { name: /Prisma 7/ })).toBeChecked();
  });

  it("storage that throws: Prisma 7, no error", async () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("blocked"); });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("blocked"); });
    mockFetch();
    const user = userEvent.setup();
    renderPage();
    await toStep2(user);
    expect(screen.getByRole("radio", { name: /Prisma 7/ })).toBeChecked();
    await user.click(screen.getByRole("radio", { name: /Prisma 6/ }));
    expect(screen.getByRole("radio", { name: /Prisma 6/ })).toBeChecked();
  });

  it("checked choice and current step: no colored stroke", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderPage();
    await toStep2(user);
    const card = screen.getByRole("radio", { name: /Prisma 7/ }).closest("label")!;
    expect(strokeOffenders(card.className)).toEqual([]);
    const current = screen.getByRole("list", { name: "Steps" }).querySelector(`[aria-current="step"]`)!;
    expect(strokeOffenders(current.className)).toEqual([]);
    expect(strokeOffenders(current.querySelector("b")!.className)).toEqual([]);
  });

  it("Back keeps the name", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderPage();
    await toStep2(user);
    await user.click(screen.getByRole("button", { name: "Back" }));
    expect(screen.getByLabelText("Database name")).toHaveValue("monapp");
    expect(stepOf("Name")).toBe(true);
  });
});

describe("New database, creation", () => {
  it("a single POST, even after two fast clicks", async () => {
    const f = mockFetch(() => new Promise<Response>(() => {}));
    const user = userEvent.setup();
    renderPage();
    await toStep2(user);
    const form = screen.getByRole("button", { name: "Create the database" }).closest("form")!;
    // Two synchronous submits in the same batch: only the useRef guard tells them apart.
    act(() => { fireEvent.submit(form); fireEvent.submit(form); });
    expect(posts(f)).toHaveLength(1);
    expect(screen.getByRole("button", { name: "Creating…" })).toBeDisabled();
    const [url, init] = posts(f)[0];
    expect(url).toBe("/api/v1/projects");
    expect(JSON.parse(String(init?.body))).toEqual({ name: "monapp" });
  });

  it("409 error: stays on step 2 with the API message, name intact", async () => {
    mockFetch(async () => json({ error: { code: "project_exists", message: "Project monapp already exists." } }, 409));
    const user = userEvent.setup();
    renderPage();
    await toStep2(user);
    await user.click(screen.getByRole("button", { name: "Create the database" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Project monapp already exists.");
    expect(stepOf("Your project")).toBe(true);
    await waitFor(() => expect(screen.getByRole("button", { name: "Create the database" })).toBeEnabled());
    await user.click(screen.getByRole("button", { name: "Back" }));
    expect(screen.getByLabelText("Database name")).toHaveValue("monapp");
  });
  it("error: the button, disabled during the call, takes the focus back (never <body>)", async () => {
    let answer!: (r: Response) => void;
    mockFetch(() => new Promise<Response>((r) => { answer = r; }));
    const user = userEvent.setup();
    renderPage();
    await toStep2(user);
    await user.click(screen.getByRole("button", { name: "Create the database" }));
    expect(screen.getByRole("button", { name: "Creating…" })).toBeDisabled();
    // A browser removes the focus from a disabled button; jsdom does not: we do it.
    act(() => (document.activeElement as HTMLElement).blur());
    expect(document.activeElement).toBe(document.body);
    await act(async () => answer(json({ error: { code: "project_exists", message: "Project monapp already exists." } }, 409)));
    await screen.findByRole("alert");
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Create the database" })));
  });
});

describe("New database, step 3: connection", () => {
  it("title, banner, hidden variables, Prisma 7 guide, reminder; Open the database; refreshBases once", async () => {
    mockFetch();
    const onBases = vi.fn();
    window.addEventListener(BASES_CHANGED_EVENT, onBases);
    const user = userEvent.setup();
    renderPage();
    await toStep3(user);
    expect(stepOf("Connection")).toBe(true);
    expect(screen.getByText(/Database, role and migrations access created\. The password is shown only here: copy the/)).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "DATABASE_URL" })).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "DIRECT_URL" })).toBeInTheDocument();
    expect(document.body.textContent).not.toContain(PW);
    await user.click(screen.getByRole("button", { name: "Show the password" }));
    expect(within(screen.getByRole("group", { name: "DATABASE_URL" })).getByText(PW)).toBeInTheDocument();
    expect(within(screen.getByRole("tablist", { name: "Files" })).getAllByRole("tab").map((t) => t.textContent)).toEqual([
      "prisma.config.ts", "prisma/schema.prisma", "lib/db.ts",
    ]);
    expect(screen.getAllByText("prisma migrate deploy").length).toBeGreaterThan(0);
    expect(screen.getByText("Once you close this panel, the password is no longer shown. You can generate a new one in Settings.")).toBeInTheDocument();
    expect(onBases).toHaveBeenCalledTimes(1);
    window.removeEventListener(BASES_CHANGED_EVENT, onBases);
    const open = screen.getByRole("link", { name: "Open the database" });
    expect(open).toHaveAttribute("href", "/projects/monapp");
    expect(open.className).toBe(buttonClass({ variant: "primary" }));
    await user.click(open);
    expect(await screen.findByTestId("loc")).toHaveTextContent(/^\/projects\/monapp$/);
    expect(panel()).not.toBeInTheDocument();
  });

  // The password is on screen: a stray click must not lose it.
  it("password on screen: the overlay closes nothing, Close does", async () => {
    mockFetch();
    const user = userEvent.setup();
    renderPage();
    await toStep3(user);
    expect(document.activeElement).toBe(screen.getByRole("heading", { level: 2, name: "monapp is ready" }));
    fireEvent.click(document.querySelector("[data-veil]")!);
    expect(panel()).toBeInTheDocument();
    const closes = within(panel()!).getAllByRole("button", { name: "Close" });
    await user.click(closes[closes.length - 1]);
    expect(panel()).not.toBeInTheDocument();
  });

  it("\"Other\": the variables then the flat parameters, without an ORM guide", async () => {
    localStorage.setItem(ORM_KEY, "other");
    mockFetch();
    const user = userEvent.setup();
    renderPage();
    await toStep3(user);
    expect(screen.getByRole("group", { name: "DATABASE_URL" })).toBeInTheDocument();
    expect(screen.getByText("Connection parameters")).toBeInTheDocument();
    expect(screen.queryByRole("tablist", { name: "Files" })).not.toBeInTheDocument();
  });
});

describe("New database, the password stays in the page", () => {
  it("not in the address, not in the history, not in storage; a reload goes back to step 1 without a POST", async () => {
    window.history.replaceState(null, "", "/new-database");
    const f = mockFetch();
    const user = userEvent.setup();
    const app = <BrowserRouter>{appRoutes}</BrowserRouter>;
    const view = render(app);
    await toStep3(user);
    await user.click(screen.getByRole("button", { name: "Show the password" }));
    expect(document.body.textContent).toContain(PW);

    const stored = (s: Storage) => Array.from({ length: s.length }, (_, i) => `${s.key(i)}=${s.getItem(s.key(i)!)}`).join("\n");
    const leaks = () => [window.location.href, JSON.stringify(window.history.state), stored(localStorage), stored(sessionStorage)];
    for (const where of leaks()) expect(where).not.toContain(PW);
    expect(window.location.pathname).toBe("/");

    // Simulated reload of /new-database: the panel starts from zero, at step 1, without creating.
    view.unmount();
    window.history.replaceState(null, "", "/new-database");
    render(app);
    expect(screen.getByLabelText("Database name")).toHaveValue("");
    expect(stepOf("Name")).toBe(true);
    expect(document.body.textContent).not.toContain(PW);
    expect(posts(f)).toHaveLength(1);

    // Not after "Open the database" either.
    await toStep3(user);
    await user.click(screen.getByRole("link", { name: "Open the database" }));
    expect(await screen.findByTestId("loc")).toHaveTextContent(/^\/projects\/monapp$/);
    for (const where of leaks()) expect(where).not.toContain(PW);
    window.history.replaceState(null, "", "/");
  });
});

describe("New database, cache", () => {
  const CACHE_PW = "Vk9cachePw31xQ";
  const cacheOn = { ...server, cache: { enabled: true, port: 6380, usedBytes: null, maxBytes: null, evictedKeys: null, clients: null } };
  const cacheConn = { url: `rediss://monapp:${CACHE_PW}@db.exemple.fr:6380`, keyPrefix: "monapp:", passwordShown: true };
  const WARNING = "The database is created, but its cache could not be added (Valkey did not answer). Add it from the console, or with sudo basalith project cache add monapp.";

  it("module on: the box is offered, unticked; ticked, the creation asks for the cache", async () => {
    const f = mockFetch(async () => json({ project: { name: "monapp" }, connection: { ...conn, cache: cacheConn } }, 201), cacheOn);
    const user = userEvent.setup();
    renderPage();
    const box = await screen.findByRole("checkbox", { name: /Add a Valkey cache/ });
    await waitFor(() => expect(box).toBeEnabled());
    expect(box).not.toBeChecked();
    await user.type(screen.getByLabelText("Database name"), "monapp");
    await user.click(box);
    await user.click(screen.getByRole("button", { name: "Continue" }));
    await user.click(screen.getByRole("button", { name: "Create the database" }));
    await screen.findByRole("heading", { level: 2, name: "monapp is ready" });
    expect(JSON.parse(String(posts(f)[0][1]?.body))).toEqual({ name: "monapp", cache: true });
    const section = screen.getByRole("region", { name: /^Cache/ });
    expect(within(section).getByRole("group", { name: "REDIS_URL" })).toBeInTheDocument();
    expect(document.body.textContent).not.toContain(CACHE_PW);
    await user.click(screen.getByRole("button", { name: "Show the password" }));
    expect(section.textContent).toContain(CACHE_PW);
  });

  it("module off: the box is disabled, with the command that turns the module on", async () => {
    mockFetch(undefined, { ...server, cache: null });
    renderPage();
    const box = await screen.findByRole("checkbox", { name: /Add a Valkey cache/ });
    await screen.findByText("sudo basalith module enable cache");
    expect(box).toBeDisabled();
    expect(screen.getByText(/The cache module is off/)).toBeInTheDocument();
  });

  it("server unreadable: the box stays disabled and says why; while reading, it says so", async () => {
    let answer!: (r: Response) => void;
    vi.stubGlobal("fetch", vi.fn((url: string) => (String(url) === "/api/v1/server" ? new Promise<Response>((r) => { answer = r; }) : Promise.resolve(json({})))));
    renderPage();
    const box = screen.getByRole("checkbox", { name: /Add a Valkey cache/ });
    expect(box).toBeDisabled();
    expect(screen.getByText("Checking the cache module…")).toBeInTheDocument();
    await act(async () => answer(json({ error: { code: "internal", message: "boom" } }, 500)));
    expect(await screen.findByText(/Could not read the server, so the cache cannot be added here/)).toBeInTheDocument();
    expect(box).toBeDisabled();
    expect(screen.queryByText(/A user on the shared Valkey/)).not.toBeInTheDocument();
  });

  it("a name Valkey keeps for itself: no Continue with the box ticked", async () => {
    mockFetch(undefined, cacheOn);
    const user = userEvent.setup();
    renderPage();
    const box = await screen.findByRole("checkbox", { name: /Add a Valkey cache/ });
    await waitFor(() => expect(box).toBeEnabled());
    await user.type(screen.getByLabelText("Database name"), "basalith_app");
    expect(screen.getByRole("button", { name: "Continue" })).toBeEnabled();
    await user.click(box);
    expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();
    expect(screen.getByText(/cannot have a cache/)).toBeInTheDocument();
  });

  it("created without its cache: the warning and Retry, which adds the cache", async () => {
    let cacheAnswer = json({ error: { code: "cache_unavailable", message: "The cache did not answer: try again in a few seconds." } }, 503);
    const f = vi.fn(async (url: string, init?: RequestInit) => {
      const u = String(url);
      if (init?.method === "POST" && u === "/api/v1/projects") return json({ project: { name: "monapp" }, connection: { ...conn, warning: WARNING } }, 201);
      if (init?.method === "POST" && u === "/api/v1/projects/monapp/cache") return cacheAnswer;
      if (u === "/api/v1/server") return json(cacheOn);
      return json({});
    });
    vi.stubGlobal("fetch", f);
    const user = userEvent.setup();
    renderPage();
    const box = await screen.findByRole("checkbox", { name: /Add a Valkey cache/ });
    await waitFor(() => expect(box).toBeEnabled());
    await user.type(screen.getByLabelText("Database name"), "monapp");
    await user.click(box);
    await user.click(screen.getByRole("button", { name: "Continue" }));
    await user.click(screen.getByRole("button", { name: "Create the database" }));
    await screen.findByRole("heading", { level: 2, name: "monapp is ready" });
    expect(screen.getByText(WARNING)).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: /^Cache/ })).not.toBeInTheDocument();

    // First retry fails: its message, Retry still there.
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText(/The cache did not answer/)).toBeInTheDocument();
    cacheAnswer = json(cacheConn);
    await user.click(screen.getByRole("button", { name: "Retry" }));
    const section = await screen.findByRole("region", { name: /^Cache/ });
    expect(within(section).getByRole("group", { name: "REDIS_URL" })).toBeInTheDocument();
    expect(screen.queryByText(WARNING)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
    const retries = f.mock.calls.filter((c) => String(c[0]) === "/api/v1/projects/monapp/cache");
    expect(retries).toHaveLength(2);
    expect(retries[0][1]?.method).toBe("POST");
    expect(document.body.textContent).not.toContain(CACHE_PW);
  });

  it("the cache password is not in the address, the history or storage", async () => {
    window.history.replaceState(null, "", "/new-database");
    mockFetch(async () => json({ project: { name: "monapp" }, connection: { ...conn, cache: cacheConn } }, 201), cacheOn);
    const user = userEvent.setup();
    render(<BrowserRouter>{appRoutes}</BrowserRouter>);
    const box = await screen.findByRole("checkbox", { name: /Add a Valkey cache/ });
    await waitFor(() => expect(box).toBeEnabled());
    await user.type(screen.getByLabelText("Database name"), "monapp");
    await user.click(box);
    await user.click(screen.getByRole("button", { name: "Continue" }));
    await user.click(screen.getByRole("button", { name: "Create the database" }));
    await screen.findByRole("region", { name: /^Cache/ });
    await user.click(screen.getByRole("button", { name: "Show the password" }));
    expect(document.body.textContent).toContain(CACHE_PW);
    const stored = (s: Storage) => Array.from({ length: s.length }, (_, i) => `${s.key(i)}=${s.getItem(s.key(i)!)}`).join("\n");
    for (const where of [window.location.href, JSON.stringify(window.history.state), stored(localStorage), stored(sessionStorage)])
      expect(where).not.toContain(CACHE_PW);
    window.history.replaceState(null, "", "/");
  });
});
