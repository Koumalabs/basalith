import { afterEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { legacyClasses } from "../testkit/legacy";
import { strokeOffenders } from "../ui/guards";
import { MemoryRouter } from "react-router";
import ConnectPanel from "./ConnectPanel";
import type { Connection } from "../api-types";

const NO_DOMAIN = "Connections are encrypted, but your applications cannot verify this server.";
const PW = "k7QzS3cret9xLw";
const HOST = "db.example.com";
const noPw: Connection = {
  databaseUrl: `postgresql://monapp:PASSWORD@${HOST}:6432/monapp?sslmode=verify-full`,
  directUrl: `postgresql://monapp:PASSWORD@${HOST}:6432/monapp_migrate?sslmode=verify-full`,
  passwordShown: false,
};
const withPw: Connection = {
  databaseUrl: `postgresql://monapp:${PW}@${HOST}:6432/monapp?sslmode=verify-full`,
  directUrl: `postgresql://monapp:${PW}@${HOST}:6432/monapp_migrate?sslmode=verify-full`,
  passwordShown: true,
};

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status });
}

type MockOpts = { region?: string; serverFails?: boolean; connection?: () => Response };

function mockFetch(opts: MockOpts = {}) {
  const f = vi.fn(async (url: string) => {
    const u = String(url);
    if (u.endsWith("/server")) {
      if (opts.serverFails) return json({ error: { code: "internal", message: "boom" } }, 500);
      return json({ vercelRegion: opts.region ?? "" });
    }
    if (u.endsWith("/connection")) return opts.connection ? opts.connection() : json(noPw);
    throw new Error(`unexpected ${u}`);
  });
  vi.stubGlobal("fetch", f);
  return f;
}

const calls = (f: ReturnType<typeof mockFetch>, end: string) =>
  f.mock.calls.filter((c) => String(c[0]).endsWith(end)).length;

// user-event installs its own clipboard: we replace it after setup().
function setClipboard(value: unknown) {
  Object.defineProperty(navigator, "clipboard", { configurable: true, value });
}

function open(connection: Connection | null = null) {
  const onClose = vi.fn();
  const utils = render(<MemoryRouter><ConnectPanel name="monapp" connection={connection} onClose={onClose} /></MemoryRouter>);
  return { ...utils, onClose };
}

const settle = () => act(async () => { await new Promise((r) => setTimeout(r, 20)); });

afterEach(() => {
  vi.unstubAllGlobals();
  setClipboard(undefined);
});

describe("ConnectPanel", () => {
  it("opened without a connection: reads /connection once, Variables card", async () => {
    const f = mockFetch();
    open();
    const dialog = screen.getByRole("dialog", { name: "Connect monapp to your project" });
    expect(dialog).toHaveAttribute("aria-modal", "true");
    const db = await screen.findByRole("group", { name: "DATABASE_URL" });
    const direct = screen.getByRole("group", { name: "DIRECT_URL" });
    for (const g of [db, direct]) {
      expect(within(g).getByRole("button", { name: "Copy the name" })).toBeInTheDocument();
      expect(within(g).getByRole("button", { name: "Copy the value" })).toBeInTheDocument();
      expect(g.textContent).toContain("PASSWORD");
    }
    expect(db.textContent).toContain("your app · transaction mode");
    expect(direct.textContent).toContain("migrations · session mode");
    expect(dialog.textContent).toContain("Coming from another host? DATABASE_URL is what they call the transaction pooler, DIRECT_URL the session pooler or direct connection.");
    expect(screen.getByRole("group", { name: "What DATABASE_URL does not keep between transactions" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Variables/ })).toHaveAttribute("aria-selected", "true");
    expect(dialog.textContent).toContain("Regenerate it in Settings");
    // Without onSettings (isolated panel), it is text, not a button.
    expect(screen.queryByRole("button", { name: "Regenerate it in Settings" })).not.toBeInTheDocument();
    expect(screen.queryByText(/shown only once/)).not.toBeInTheDocument();
    await settle();
    expect(calls(f, "/api/v1/projects/monapp/connection")).toBe(1);
  });

  it("copy of the name and of both variables in .env format", async () => {
    mockFetch();
    const user = userEvent.setup();
    const writeText = vi.fn(async () => {});
    setClipboard({ writeText });
    open();
    const db = await screen.findByRole("group", { name: "DATABASE_URL" });
    await user.click(within(db).getByRole("button", { name: "Copy the name" }));
    expect(writeText).toHaveBeenLastCalledWith("DATABASE_URL");
    await user.click(screen.getByRole("button", { name: "Copy both in .env format" }));
    expect(writeText).toHaveBeenLastCalledWith(`DATABASE_URL="${noPw.databaseUrl}"\nDIRECT_URL="${noPw.directUrl}"`);
  });

  it("ORM card: radios, steps and file tabs", async () => {
    mockFetch();
    const user = userEvent.setup();
    open();
    await screen.findByRole("group", { name: "DATABASE_URL" });
    await user.click(screen.getByRole("tab", { name: /ORM/ }));
    const p7 = screen.getByRole("radio", { name: /Prisma 7/ });
    expect(p7).toBeChecked();
    expect(screen.getByRole("radio", { name: /Prisma 6/ })).not.toBeChecked();
    expect(screen.getByRole("radio", { name: /Drizzle/ })).not.toBeChecked();
    for (const h of ["Install", "Environment variables", "Configure"])
      expect(screen.getByRole("heading", { name: h })).toBeInTheDocument();
    const files = screen.getByRole("tablist", { name: "Files" });
    expect(within(files).getAllByRole("tab").map((t) => t.textContent)).toEqual(["prisma.config.ts", "prisma/schema.prisma", "lib/db.ts"]);
    expect(screen.getByText("npm install prisma@7 dotenv --save-dev")).toBeInTheDocument();

    // Arrow keys between the files.
    within(files).getAllByRole("tab")[0].focus();
    await user.keyboard("{ArrowRight}");
    expect(within(files).getByRole("tab", { name: "prisma/schema.prisma" })).toHaveAttribute("aria-selected", "true");
    expect(within(files).getByRole("tab", { name: "prisma/schema.prisma" })).toHaveFocus();
    expect(screen.getByRole("tabpanel", { name: "prisma/schema.prisma" }).textContent).toContain('provider = "prisma-client"');

    await user.click(screen.getByRole("radio", { name: /Drizzle/ }));
    const after = screen.getByRole("tablist", { name: "Files" });
    expect(within(after).getAllByRole("tab").map((t) => t.textContent)).toEqual(["drizzle.config.ts", "db/index.ts"]);
    expect(within(after).getByRole("tab", { name: "drizzle.config.ts" })).toHaveAttribute("aria-selected", "true");
  });

  it("Direct card: parameters, psql without PASSWORD", async () => {
    mockFetch();
    const user = userEvent.setup();
    const writeText = vi.fn(async () => {});
    setClipboard({ writeText });
    open();
    await screen.findByRole("group", { name: "DATABASE_URL" });
    await user.click(screen.getByRole("tab", { name: /Direct/ }));
    const params = screen.getByRole("table", { name: "Connection parameters" });
    const row = (label: string) => within(params).getByRole("row", { name: new RegExp(`^${label}`) });
    expect(row("Host").textContent).toContain(HOST);
    expect(row("Port").textContent).toContain("6432");
    expect(row("Database \\(app\\)").textContent).toContain("monapp");
    expect(row("Database \\(migrations\\)").textContent).toContain("monapp_migrate");
    expect(row("User").textContent).toContain("monapp");
    expect(row("TLS").textContent).toContain("sslmode=verify-full");
    expect(within(row("Password")).queryByRole("button")).toBeNull();
    await user.click(within(row("Host")).getByRole("button", { name: "Copy" }));
    expect(writeText).toHaveBeenLastCalledWith(HOST);

    const psql = screen.getByRole("region", { name: "psql" });
    expect(psql.textContent).toContain(`psql "postgresql://monapp@${HOST}:6432/monapp?sslmode=verify-full"`);
    expect(psql.textContent).not.toContain("PASSWORD");
    await user.click(within(psql).getByRole("button", { name: "Copy" }));
    expect(writeText).toHaveBeenLastCalledWith(`psql "postgresql://monapp@${HOST}:6432/monapp?sslmode=verify-full"`);
  });

  it("with a connection: no read, banner, password masked then shown, copy of the full URL", async () => {
    const f = mockFetch();
    const user = userEvent.setup();
    const writeText = vi.fn(async () => {});
    setClipboard({ writeText });
    open(withPw);
    expect(screen.getByText(/shown only once/)).toBeInTheDocument();
    expect(document.body.textContent).not.toContain(PW);
    expect(document.body.innerHTML).not.toContain(PW);
    expect(document.body.textContent).toContain("••••••••");
    expect(screen.queryByText(/Regenerate it in Settings/)).not.toBeInTheDocument();

    const db = screen.getByRole("group", { name: "DATABASE_URL" });
    await user.click(within(db).getByRole("button", { name: "Copy the value" }));
    expect(writeText).toHaveBeenLastCalledWith(withPw.databaseUrl);

    await user.click(screen.getByRole("button", { name: "Show the password" }));
    expect(db.textContent).toContain(withPw.databaseUrl);
    expect(screen.getByRole("button", { name: "Hide the password" })).toBeInTheDocument();
    await settle();
    expect(calls(f, "/connection")).toBe(0);
  });

  it.each([
    ["✕", async (user: ReturnType<typeof userEvent.setup>) => user.click(screen.getByRole("button", { name: "Close" }))],
    ["Escape", async (user: ReturnType<typeof userEvent.setup>) => user.keyboard("{Escape}")],
    ["I've copied it", async (user: ReturnType<typeof userEvent.setup>) => user.click(screen.getByRole("button", { name: "I've copied it" }))],
    ["the overlay", async (user: ReturnType<typeof userEvent.setup>) => user.click(document.querySelector<HTMLElement>("[data-veil]")!)],
  ])("with a password, %s asks for confirmation", async (_label, close) => {
    mockFetch();
    const user = userEvent.setup();
    const { onClose } = open(withPw);
    await close(user);
    expect(onClose).not.toHaveBeenCalled();
    expect(screen.getByText("The password will not be shown again. Did you copy it?")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Not yet" }));
    expect(onClose).not.toHaveBeenCalled();
    expect(screen.queryByText("The password will not be shown again. Did you copy it?")).not.toBeInTheDocument();
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    await close(user);
    await user.click(screen.getByRole("button", { name: "Yes, close" }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("click on the overlay during the confirmation: does not close", async () => {
    mockFetch();
    const user = userEvent.setup();
    const { onClose } = open(withPw);
    await user.click(document.querySelector<HTMLElement>("[data-veil]")!);
    expect(screen.getByText(/Did you copy it/)).toBeInTheDocument();
    await user.click(document.querySelector<HTMLElement>("[data-veil]")!);
    expect(onClose).not.toHaveBeenCalled();
    expect(screen.getByText(/Did you copy it/)).toBeInTheDocument();
  });

  it("Escape during the confirmation cancels it without closing", async () => {
    mockFetch();
    const user = userEvent.setup();
    const { onClose } = open(withPw);
    await user.keyboard("{Escape}");
    expect(screen.getByText(/Did you copy it/)).toBeInTheDocument();
    await user.keyboard("{Escape}");
    expect(screen.queryByText(/Did you copy it/)).not.toBeInTheDocument();
    expect(onClose).not.toHaveBeenCalled();
  });

  it("cancelling the confirmation keeps the focus in the panel (button and Escape)", async () => {
    mockFetch();
    const user = userEvent.setup();
    open(withPw);
    const dialog = screen.getByRole("dialog");
    const x = screen.getByRole("button", { name: "Close" });
    await user.click(x);
    expect(screen.getByRole("button", { name: "Not yet" })).toHaveFocus();
    await user.click(screen.getByRole("button", { name: "Not yet" }));
    expect(x).toHaveFocus();

    await user.click(screen.getByRole("button", { name: "I've copied it" }));
    await user.keyboard("{Escape}");
    expect(screen.queryByText(/Did you copy it/)).not.toBeInTheDocument();
    expect(document.activeElement).not.toBe(document.body);
    expect(dialog.contains(document.activeElement)).toBe(true);
    expect(screen.getByRole("button", { name: "I've copied it" })).toHaveFocus();
  });

  it("without a password: ✕, Escape, I've copied it and the overlay close directly", async () => {
    mockFetch();
    const user = userEvent.setup();
    const { onClose } = open();
    await screen.findByRole("group", { name: "DATABASE_URL" });
    await user.click(screen.getByRole("button", { name: "Close" }));
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "I've copied it" }));
    await user.click(document.querySelector<HTMLElement>("[data-veil]")!);
    expect(onClose).toHaveBeenCalledTimes(4);
    expect(screen.queryByText(/Did you copy it/)).not.toBeInTheDocument();
  });

  it("API warning shown at the top", () => {
    mockFetch();
    open({ ...withPw, warning: "Pooler needs a reload." });
    const warn = screen.getByText("Pooler needs a reload.");
    const banner = screen.getByText(/shown only once/);
    expect(warn.compareDocumentPosition(banner) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("/connection returning 404: error in the panel, no new request, only Close in the footer", async () => {
    const f = mockFetch({ connection: () => json({ error: { code: "project_not_found", message: "No project monapp." } }, 404) });
    const user = userEvent.setup();
    const { onClose } = open();
    expect(await screen.findByRole("alert")).toHaveTextContent("No project monapp.");
    const dialog = screen.getByRole("dialog");
    expect(dialog).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "I've copied it" })).not.toBeInTheDocument();
    expect(dialog.textContent).not.toContain("Regenerate it");
    const foot = dialog.querySelector<HTMLElement>("[data-sheet-foot]")!;
    const close = within(foot).getByRole("button", { name: "Close" });
    await user.click(close);
    expect(onClose).toHaveBeenCalledTimes(1);
    await settle();
    expect(calls(f, "/connection")).toBe(1);
  });

  it("API warning: a plain paragraph, not a status region", () => {
    mockFetch();
    open({ ...withPw, warning: "Pooler needs a reload." });
    const warn = screen.getByText("Pooler needs a reload.");
    expect(warn.tagName).toBe("P");
    expect(warn).not.toHaveAttribute("role");
  });

  it.each([["Prisma 7"], ["Prisma 6"]])("%s: note about migrate deploy / migrate dev", async (label) => {
    mockFetch();
    const user = userEvent.setup();
    open();
    await screen.findByRole("group", { name: "DATABASE_URL" });
    await user.click(screen.getByRole("tab", { name: /ORM/ }));
    await user.click(screen.getByRole("radio", { name: new RegExp(label) }));
    const note = screen.getByText((_, el) => el?.tagName === "P" && /^Against Basalith/.test(el.textContent ?? ""));
    expect(note.textContent).toBe(
      "Against Basalith, run prisma migrate deploy. prisma migrate dev needs to create a temporary database, which the database account cannot do: run it against a local Postgres.",
    );
    // In the Configure step.
    expect(note.closest("li")?.querySelector("h3")?.textContent).toBe("Configure");
  });

  it("Drizzle: no Prisma note", async () => {
    mockFetch();
    const user = userEvent.setup();
    open();
    await screen.findByRole("group", { name: "DATABASE_URL" });
    await user.click(screen.getByRole("tab", { name: /ORM/ }));
    await user.click(screen.getByRole("radio", { name: /Drizzle/ }));
    expect(screen.queryByText(/migrate deploy/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Against Basalith/)).not.toBeInTheDocument();
  });

  // Taken from pages/Connect.test.tsx: regeneration lives in Settings.
  it("without a password: no regeneration in the panel", async () => {
    const f = mockFetch();
    open();
    await screen.findByRole("group", { name: "DATABASE_URL" });
    expect(screen.queryByRole("button", { name: /Regenerate/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Show the password" })).not.toBeInTheDocument();
    await settle();
    expect(f.mock.calls.some((c) => String(c[0]).endsWith("/reset-password"))).toBe(false);
  });

  // Taken from pages/Connect.test.tsx: the .env of step 2 follows the mask.
  it("with a password: the .env of the ORM card is masked, its copy gives the real URLs", async () => {
    mockFetch();
    const user = userEvent.setup();
    const writeText = vi.fn(async () => {});
    setClipboard({ writeText });
    open(withPw);
    await user.click(screen.getByRole("tab", { name: /ORM/ }));
    const step = screen.getByRole("heading", { name: "Environment variables" }).closest("li") as HTMLElement;
    expect(step.textContent).toContain("••••••••");
    expect(step.textContent).not.toContain(PW);
    await user.click(within(step).getByRole("button", { name: "Copy" }));
    expect(writeText).toHaveBeenLastCalledWith(`DATABASE_URL="${withPw.databaseUrl}"\nDIRECT_URL="${withPw.directUrl}"`);
    await user.click(screen.getByRole("button", { name: "Show the password" }));
    expect(step.textContent).toContain(withPw.databaseUrl);
  });

  it("Vercel region read from /server", async () => {
    mockFetch({ region: "cdg1" });
    open(withPw);
    expect(await screen.findByText("Recommended Vercel region: cdg1 (Paris).")).toBeInTheDocument();
  });

  it("/server failure: generic note, no error", async () => {
    const f = mockFetch({ serverFails: true });
    open(withPw);
    await waitFor(() => expect(calls(f, "/server")).toBe(1));
    await settle();
    expect(screen.getByText("Pick the Vercel region closest to your server.")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("focus: on the panel on open, Tab stays inside, returned to the opener on close", async () => {
    mockFetch();
    const user = userEvent.setup();
    const opener = document.createElement("button");
    document.body.appendChild(opener);
    opener.focus();
    const { unmount } = open(withPw);
    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveFocus();
    for (let i = 0; i < 40; i++) {
      await user.tab();
      expect(dialog.contains(document.activeElement)).toBe(true);
    }
    for (let i = 0; i < 5; i++) {
      await user.tab({ shift: true });
      expect(dialog.contains(document.activeElement)).toBe(true);
    }
    unmount();
    expect(opener).toHaveFocus();
    opener.remove();
  });

  // Task 11: the panel is a Sheet of the design system. Owner feedback
  // (2026-11-16): it keeps its previous wide width (880 px), not 440.
  it("side panel (wide Sheet): surface, width, title and subtitle", async () => {
    mockFetch();
    open();
    const dialog = screen.getByRole("dialog", { name: "Connect monapp to your project" });
    expect(dialog).toHaveClass("bg-overlay", "w-[880px]");
    expect(dialog).not.toHaveClass("w-[440px]");
    expect(dialog).toHaveTextContent("Choose how your app connects.");
    await screen.findByRole("group", { name: "DATABASE_URL" });
  });

  it("no styles.css class, on every view, banner and confirmation included", async () => {
    mockFetch();
    const user = userEvent.setup();
    const { baseElement } = open({ ...withPw, warning: "Pooler needs a reload." });
    const dialog = screen.getByRole("dialog");
    const check = async () => {
      expect(await legacyClasses(dialog)).toEqual([]);
      expect(await legacyClasses(baseElement.querySelector("[data-veil]")!)).toEqual([]);
    };
    await check();
    await user.click(screen.getByRole("tab", { name: /ORM/ }));
    await check();
    await user.click(screen.getByRole("tab", { name: /Direct/ }));
    await check();
    await user.click(screen.getByRole("button", { name: "I've copied it" }));
    expect(screen.getByText(/Did you copy it/)).toBeInTheDocument();
    await check();
  });

  it("without a password, loading and error: no styles.css class", async () => {
    mockFetch({ connection: () => json({ error: { code: "project_not_found", message: "No project monapp." } }, 404) });
    open();
    const dialog = screen.getByRole("dialog");
    expect(await legacyClasses(dialog)).toEqual([]);
    await screen.findByRole("alert");
    expect(await legacyClasses(dialog)).toEqual([]);
  });

  // Owner rule: the choice reads from the fill and the text (t1), never from a colored stroke.
  it("chosen card, ORM and file: fill and text, no colored stroke", async () => {
    mockFetch();
    const user = userEvent.setup();
    open();
    await screen.findByRole("group", { name: "DATABASE_URL" });
    const card = screen.getByRole("tab", { name: /Variables/ });
    expect(card).toHaveClass("aria-selected:bg-surface-3", "aria-selected:text-t1");
    expect(strokeOffenders(card.className)).toEqual([]);
    for (const el of card.querySelectorAll("[class]")) expect(strokeOffenders(el.getAttribute("class")!)).toEqual([]);
    // The icon of the chosen card turns to the t1 text color, not green.
    expect(card.querySelector("[data-icon]")!.className).not.toMatch(/brand/);

    await user.click(screen.getByRole("tab", { name: /ORM/ }));
    const p7 = screen.getByRole("radio", { name: /Prisma 7/ });
    const row = p7.closest("label")!;
    expect(row).toHaveClass("has-checked:bg-surface-3", "has-checked:text-t1");
    expect(strokeOffenders(row.className)).toEqual([]);
    expect(strokeOffenders(p7.className)).toEqual([]);

    const file = within(screen.getByRole("tablist", { name: "Files" })).getByRole("tab", { name: "prisma.config.ts" });
    expect(file).toHaveAttribute("aria-selected", "true");
    expect(strokeOffenders(file.className)).toEqual([]);
  });

  it("Home and End between the cards, and between the files", async () => {
    mockFetch();
    const user = userEvent.setup();
    open();
    await screen.findByRole("group", { name: "DATABASE_URL" });
    screen.getByRole("tab", { name: /Variables/ }).focus();
    await user.keyboard("{End}");
    expect(screen.getByRole("tab", { name: /Direct/ })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tab", { name: /Direct/ })).toHaveFocus();
    await user.keyboard("{Home}");
    expect(screen.getByRole("tab", { name: /Variables/ })).toHaveFocus();
    await user.click(screen.getByRole("tab", { name: /ORM/ }));
    const files = screen.getByRole("tablist", { name: "Files" });
    within(files).getAllByRole("tab")[0].focus();
    await user.keyboard("{End}");
    expect(within(files).getByRole("tab", { name: "lib/db.ts" })).toHaveAttribute("aria-selected", "true");
    expect(within(files).getByRole("tab", { name: "lib/db.ts" })).toHaveFocus();
  });
});

describe("ConnectPanel, self-signed server", () => {
  it("offers the certificate download and the verify-full line", async () => {
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      if (String(url).endsWith("/server")) return json({ vercelRegion: "", certificate: { mode: "selfsigned", notAfter: null, fingerprint: "AB:CD" } });
      throw new Error("unexpected");
    }));
    open(withPw);
    const link = await screen.findByRole("link", { name: "Download the server certificate" });
    expect(link).toHaveAttribute("href", "/api/v1/server/certificate.pem");
    expect(screen.getByText("To verify this server without a domain: sslmode=verify-full&sslrootcert=<path to basalith-server.pem>")).toBeInTheDocument();    const fp = screen.getByText("AB:CD");
    expect(fp.className).toContain("font-mono");
    expect(screen.getByText(/Fingerprint \(SHA-256\)/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Copy the fingerprint" })).toBeInTheDocument();
  });
  it("shows the no-domain warning with a link to the domain page", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json({ vercelRegion: "", certificate: { mode: "selfsigned", notAfter: null, fingerprint: "AB:CD" } })));
    open(withPw);
    expect(await screen.findByText(NO_DOMAIN, { exact: false })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Add a domain" })).toHaveAttribute("href", "/server/domain");
  });
  it.each(["letsencrypt", "provided"])("no warning with a %s certificate", async (mode) => {
    const f = vi.fn(async () => json({ vercelRegion: "", certificate: { mode, notAfter: null } }));
    vi.stubGlobal("fetch", f);
    open(withPw);
    await waitFor(() => expect(f).toHaveBeenCalled());
    await settle();
    expect(screen.queryByText(/cannot verify this server/)).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Add a domain" })).not.toBeInTheDocument();
  });
  it("no download on a server with a domain", async () => {
    const f = mockFetch({ region: "cdg1" });
    open(withPw);
    await waitFor(() => expect(calls(f, "/server")).toBe(1));
    await settle();
    expect(screen.queryByRole("link", { name: "Download the server certificate" })).not.toBeInTheDocument();
  });
});

describe("ConnectPanel, self-signed server: variables per tool", () => {
  const selfSigned = () => vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (String(url).endsWith("/server")) return json({ vercelRegion: "", certificate: { mode: "selfsigned", notAfter: null, fingerprint: "AB:CD" } });
    throw new Error("unexpected");
  }));
  const urls = () => [screen.getByRole("group", { name: "DATABASE_URL" }), screen.getByRole("group", { name: "DIRECT_URL" })].map((g) => g.textContent ?? "");

  it("defaults to Prisma 7: no-verify on both URLs", async () => {
    selfSigned();
    open(withPw);
    const tools = await screen.findByRole("radiogroup", { name: "Tool" });
    expect(within(tools).getByRole("radio", { name: /Prisma 7/ })).toBeChecked();
    for (const u of urls()) expect(u).toContain("sslmode=no-verify");
  });
  it.each([
    ["Drizzle", "no-verify"],
    ["Prisma 6", "require"],
    ["Other", "require"],
  ])("%s: sslmode=%s on both URLs", async (label, mode) => {
    selfSigned();
    const user = userEvent.setup();
    open(withPw);
    const tools = await screen.findByRole("radiogroup", { name: "Tool" });
    await user.click(within(tools).getByRole("radio", { name: new RegExp(label) }));
    for (const u of urls()) {
      expect(u).toContain(`sslmode=${mode}`);
      expect(u).not.toContain("verify-full");
    }
    if (label === "Other") expect(screen.getByText(/use sslmode=no-verify instead of sslmode=require/)).toBeInTheDocument();
    else expect(screen.queryByText(/use sslmode=no-verify instead of sslmode=require/)).not.toBeInTheDocument();
  });
  it("the ORM chosen in the variables is the one of the ORM view", async () => {
    selfSigned();
    const user = userEvent.setup();
    open(withPw);
    const tools = await screen.findByRole("radiogroup", { name: "Tool" });
    await user.click(within(tools).getByRole("radio", { name: /Drizzle/ }));
    await user.click(screen.getByRole("tab", { name: /ORM/ }));
    expect(within(screen.getByRole("radiogroup", { name: "ORM" })).getByRole("radio", { name: /Drizzle/ })).toBeChecked();
  });
  it("server with a domain: no tool choice, URLs unchanged", async () => {
    const f = mockFetch();
    open(withPw);
    await waitFor(() => expect(calls(f, "/server")).toBe(1));
    await settle();
    expect(screen.queryByRole("radiogroup", { name: "Tool" })).not.toBeInTheDocument();
    for (const u of urls()) expect(u).toContain("sslmode=verify-full");
  });
});

describe("ConnectPanel, self-signed server without a readable certificate", () => {
  it("no fingerprint: no download link, no verify line", async () => {
    const f = vi.fn(async (url: string) => {
      if (String(url).endsWith("/server")) return json({ vercelRegion: "", certificate: { mode: "selfsigned", notAfter: null } });
      throw new Error("unexpected");
    });
    vi.stubGlobal("fetch", f);
    open(withPw);
    await waitFor(() => expect(f).toHaveBeenCalledTimes(1));
    await settle();
    expect(screen.queryByRole("link", { name: "Download the server certificate" })).not.toBeInTheDocument();
    expect(screen.queryByText(/sslrootcert/)).not.toBeInTheDocument();
  });
});

describe("ConnectPanel, cache", () => {
  const CACHE_PW = "Vk9cachePw31xQ";
  const PEM = "-----BEGIN CERTIFICATE-----\nMIIBcache\n-----END CERTIFICATE-----\n";
  const cacheNoPw = { url: `rediss://monapp:PASSWORD@${HOST}:6380`, keyPrefix: "monapp:", passwordShown: false };
  const cacheWithPw = { url: `rediss://monapp:${CACHE_PW}@${HOST}:6380`, keyPrefix: "monapp:", passwordShown: true };

  function serve(server: object, connection: Connection = { ...noPw, cache: cacheNoPw }) {
    const f = vi.fn(async (url: string) => {
      const u = String(url);
      if (u.endsWith("/server")) return json(server);
      if (u.endsWith("/connection")) return json(connection);
      throw new Error(`unexpected ${u}`);
    });
    vi.stubGlobal("fetch", f);
    return f;
  }

  it("with a domain: REDIS_URL, the prefix line, ioredis and the rate limiter, the Edge note; no REDIS_CA", async () => {
    serve({ vercelRegion: "", certificate: { mode: "letsencrypt", notAfter: null } });
    const user = userEvent.setup();
    const writeText = vi.fn(async () => {});
    setClipboard({ writeText });
    open();
    const section = await screen.findByRole("region", { name: /^Cache/ });
    const url = within(section).getByRole("group", { name: "REDIS_URL" });
    expect(url.textContent).toContain(`rediss://monapp:PASSWORD@${HOST}:6380`);
    expect(section.textContent).toContain("Your keys start with monapp:; without the prefix, Valkey refuses the write.");
    expect(section.textContent).toContain("the cache password you received when the cache was added");
    expect(section.textContent).toContain("Not from the Edge runtime");
    expect(section.textContent).toContain('keyPrefix: "monapp:rl"');
    expect(within(section).queryByRole("group", { name: "REDIS_CA" })).not.toBeInTheDocument();
    const files = within(section).getByRole("tablist", { name: "Cache files" });
    expect(within(files).getAllByRole("tab").map((t) => t.textContent)).toEqual(["lib/redis.ts", "lib/rate-limit.ts"]);
    const code = () => within(section).getByRole("tabpanel").textContent ?? "";
    expect(code()).toContain('keyPrefix: "monapp:"');
    expect(code()).toContain("enableReadyCheck: false");
    expect(code()).not.toContain("REDIS_CA");
    await user.click(within(files).getByRole("tab", { name: "lib/rate-limit.ts" }));
    expect(code()).toContain("RateLimiterRedis");
    // One .env for everything.
    await user.click(screen.getByRole("button", { name: "Copy all in .env format" }));
    expect(writeText).toHaveBeenLastCalledWith(`DATABASE_URL="${noPw.databaseUrl}"\nDIRECT_URL="${noPw.directUrl}"\nREDIS_URL="${cacheNoPw.url}"`);
  });

  it("without a cache: no Cache section", async () => {
    serve({ vercelRegion: "" }, noPw);
    open();
    await screen.findByRole("group", { name: "DATABASE_URL" });
    expect(screen.queryByRole("region", { name: /^Cache/ })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Copy both in .env format" })).toBeInTheDocument();
  });

  // The certificate changes (new self-signed certificate, or a domain): the
  // REDIS_CA kept by the applications no longer matches.
  it("self-signed: REDIS_CA, the fingerprint it belongs to, update it when the certificate changes", async () => {
    serve(
      { vercelRegion: "", certificate: { mode: "selfsigned", notAfter: null, fingerprint: "AB:CD:EF" } },
      { ...noPw, cache: { ...cacheNoPw, ca: PEM } },
    );
    const user = userEvent.setup();
    const writeText = vi.fn(async () => {});
    setClipboard({ writeText });
    open();
    const section = await screen.findByRole("region", { name: /^Cache/ });
    const ca = within(section).getByRole("group", { name: "REDIS_CA" });
    expect(ca.textContent).toContain("-----BEGIN CERTIFICATE-----");
    await user.click(within(ca).getByRole("button", { name: "Copy the value" }));
    expect(writeText).toHaveBeenLastCalledWith(PEM);
    expect(section.textContent).toContain("REDIS_CA is the certificate with fingerprint AB:CD:EF.");
    expect(section.textContent).toContain("When the server certificate changes, update REDIS_CA in your applications");
    expect(within(section).getByRole("tabpanel").textContent).toContain("tls: { ca: process.env.REDIS_CA },");
    expect(section.textContent).not.toContain("rejectUnauthorized");
    // REDIS_CA goes into Vercel on its own: never in the .env copy.
    expect(section.textContent).toContain("Add REDIS_CA on its own in Vercel: copy the value into the value field, which takes several lines.");
    await user.click(screen.getByRole("button", { name: "Copy all in .env format" }));
    const env = String((writeText.mock.calls.at(-1) as unknown[] | undefined)?.[0]);
    expect(env).toContain(`\nREDIS_URL="${cacheNoPw.url}"`);
    expect(env).not.toContain("REDIS_CA");
    expect(env).not.toContain("BEGIN CERTIFICATE");
  });

  it("cache just added: read the URLs, cache password masked then shown, confirmation on close", async () => {
    const f = serve({ vercelRegion: "" }, noPw);
    const onClose = vi.fn();
    const user = userEvent.setup();
    render(<MemoryRouter><ConnectPanel name="monapp" connection={null} cache={cacheWithPw} onClose={onClose} /></MemoryRouter>);
    const section = await screen.findByRole("region", { name: /^Cache/ });
    expect(calls(f, "/connection")).toBe(1);
    expect(screen.getByText("The cache password is shown only once: copy REDIS_URL now.")).toBeInTheDocument();
    expect(document.body.textContent).not.toContain(CACHE_PW);
    // The Postgres URLs keep PASSWORD and their note.
    expect(screen.getByRole("group", { name: "DATABASE_URL" }).textContent).toContain("PASSWORD");
    expect(section.textContent).not.toContain("the cache password you received");
    await user.click(screen.getByRole("button", { name: "Show the password" }));
    expect(within(section).getByRole("group", { name: "REDIS_URL" }).textContent).toContain(CACHE_PW);
    await user.click(screen.getByRole("button", { name: "I've copied it" }));
    expect(screen.getByText(/Did you copy it/)).toBeInTheDocument();
    expect(onClose).not.toHaveBeenCalled();
    expect(f.mock.calls.some((c) => String(c[0]).includes(CACHE_PW))).toBe(false);
  });

  // A partial add or regeneration: the password works, the warning says
  // what failed after it.
  it("cache with a warning: shown at the top, before the one-time banner", async () => {
    serve({ vercelRegion: "" }, noPw);
    const warning = "The new cache password works, but a step after the change failed.";
    render(<MemoryRouter><ConnectPanel name="monapp" connection={null} cache={{ ...cacheWithPw, warning }} onClose={vi.fn()} /></MemoryRouter>);
    await screen.findByRole("region", { name: /^Cache/ });
    const warn = screen.getByText(warning);
    const banner = screen.getByText("The cache password is shown only once: copy REDIS_URL now.");
    expect(warn.compareDocumentPosition(banner) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  // The password already changed on the server: a failed read of the
  // Postgres URLs must not hide it, nor let the panel close without asking.
  it("cache just added, /connection failing: the cache section and its password still shown, confirmation on close", async () => {
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      const u = String(url);
      if (u.endsWith("/server")) return json({ vercelRegion: "" });
      if (u.endsWith("/connection")) return json({ error: { code: "internal", message: "Internal error, see the console log." } }, 500);
      throw new Error(`unexpected ${u}`);
    }));
    const onClose = vi.fn();
    const user = userEvent.setup();
    render(<MemoryRouter><ConnectPanel name="monapp" connection={null} cache={cacheWithPw} onClose={onClose} /></MemoryRouter>);
    expect(await screen.findByRole("alert")).toHaveTextContent("Internal error, see the console log.");
    const section = screen.getByRole("region", { name: /^Cache/ });
    expect(screen.getByText("The cache password is shown only once: copy REDIS_URL now.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Show the password" }));
    expect(within(section).getByRole("group", { name: "REDIS_URL" }).textContent).toContain(CACHE_PW);
    // Not the bare Close of a failed read: the usual footer, with its confirmation.
    await user.click(screen.getByRole("button", { name: "I've copied it" }));
    expect(screen.getByText(/Did you copy it/)).toBeInTheDocument();
    expect(onClose).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Yes, close" }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("no styles.css class and no colored stroke in the Cache section", async () => {
    serve({ vercelRegion: "", certificate: { mode: "selfsigned", notAfter: null, fingerprint: "AB:CD" } }, { ...noPw, cache: { ...cacheNoPw, ca: PEM } });
    open();
    const section = await screen.findByRole("region", { name: /^Cache/ });
    expect(await legacyClasses(section)).toEqual([]);
    for (const el of section.querySelectorAll("*")) expect(strokeOffenders(el.getAttribute("class") ?? "")).toEqual([]);
  });
});
