import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import Domain from "./Domain";
import { json, setVisibility } from "./testFixture";
import type { DomainCheck, DomainResult, DomainView } from "../../api-types";
import { legacyClasses } from "../../testkit/legacy";

const PATH = "/api/v1/server/domain";
const CHECK = "/api/v1/server/domain/check";
const NOW = Date.parse("2026-12-04T10:00:00Z");
const ID = "0123456789abcdef0123456789abcdef";
const IP = "203.0.113.10";
const DOMAIN = "vps-prod.exemple.fr";
const PINNED = "Applications that verify the server with basalith-server.pem will stop connecting when the certificate changes.";

type Fake = {
  body: DomainView;
  // Network failure of GET (console restarting).
  down: boolean;
  check: DomainCheck;
  post: () => Response;
  posted: unknown[];
  checked: unknown[];
};

let srv: Fake;
// Body of GET /api/v1/server.
let serverBody: object;

function ipView(over: Partial<DomainView> = {}): DomainView {
  return {
    mode: "selfsigned", host: IP, canAdd: true, records: [{ type: "A", value: IP }],
    certificate: { mode: "selfsigned", notAfter: "2036-12-01T00:00:00Z", fingerprint: "AB:CD" },
    pinnedNote: PINNED, last: null, pending: null, ...over,
  };
}
function result(over: Partial<DomainResult>): DomainResult {
  return { id: ID, state: "running", domain: DOMAIN, startedAt: new Date(NOW).toISOString(), at: new Date(NOW).toISOString(), ...over };
}

function serve() {
  const f = vi.fn(async (url: string, init?: RequestInit) => {
    const u = String(url);
    if (u === "/api/v1/server") return json(serverBody);
    if (u === PATH && (!init?.method || init.method === "GET")) {
      if (srv.down) throw new TypeError("Failed to fetch");
      return json(srv.body);
    }
    if (u === CHECK && init?.method === "POST") {
      srv.checked.push(JSON.parse(String(init.body)));
      return json(srv.check);
    }
    if (u === PATH && init?.method === "POST") {
      srv.posted.push(JSON.parse(String(init.body)));
      return srv.post();
    }
    return json({ error: { code: "not_found", message: "?" } }, 404);
  });
  vi.stubGlobal("fetch", f);
  return f;
}

function show() {
  render(<MemoryRouter><Domain /></MemoryRouter>);
}
const tick = async (ms = 0) => { await act(async () => { await vi.advanceTimersByTimeAsync(ms); }); };
const seconds = async (n: number) => { for (let i = 0; i < n; i++) await tick(1000); };
const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } });
const getButton = () => screen.getByRole("button", { name: "Get the certificate" });

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(NOW);
  setVisibility("visible");
  serverBody = { postgresVersion: "17.2" };
  srv = {
    body: ipView(), down: false, check: { ok: true, detail: `${DOMAIN} points to ${IP}`, fix: "" },
    post: () => json({ id: ID }, 202), posted: [], checked: [],
  };
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

async function typed(domain = DOMAIN) {
  serve();
  show();
  await tick();
  type(screen.getByLabelText("Domain"), domain);
  await tick();
}

describe("Domain page: server without a domain", () => {
  it("step 1: a domain field; the record appears once a valid domain is typed", async () => {
    serve();
    show();
    await tick();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Domain and certificate");
    expect(screen.getByLabelText("Domain")).toHaveValue("");
    expect(screen.queryByText(IP, { selector: "[data-record] *" })).toBeNull();
    type(screen.getByLabelText("Domain"), "203.0.113.10");
    await tick();
    expect(screen.queryByRole("list", { name: "DNS records to create" })).toBeNull();
    expect(screen.getByRole("button", { name: "Check DNS" })).toBeDisabled();
  });

  it("the current address card shows the certificate fingerprint with a copy button", async () => {
    serve();
    show();
    await tick();
    expect(screen.getByText("Fingerprint (SHA-256)")).toBeInTheDocument();
    const fp = screen.getByText("AB:CD");
    expect(fp.className).toContain("font-mono");
    expect(screen.getByRole("button", { name: "Copy fingerprint" })).toBeInTheDocument();
  });

  it.each(["db;rm.exemple.fr", "db$x.exemple.fr", "db'x.exemple.fr", "db_x.exemple.fr", "*.exemple.fr", "-db.exemple.fr", "db..exemple.fr", "1.2.3.4.5"])(
    "%s is not a domain: no record, no check",
    async (d) => {
      serve();
      show();
      await tick();
      type(screen.getByLabelText("Domain"), d);
      await tick();
      expect(screen.queryByRole("list", { name: "DNS records to create" })).toBeNull();
      expect(screen.getByRole("button", { name: "Check DNS" })).toBeDisabled();
    },
  );

  it.each(["xn--bcher-kva.exemple.fr", "db-1.exemple.fr"])("%s is a domain", async (d) => {
    serve();
    show();
    await tick();
    type(screen.getByLabelText("Domain"), d);
    await tick();
    expect(screen.getByRole("list", { name: "DNS records to create" })).toBeInTheDocument();
  });

  it("step 2: A  <domain>  ->  <ip> with copy buttons and the grey-cloud note", async () => {
    await typed("VPS-Prod.exemple.fr.");
    const list = screen.getByRole("list", { name: "DNS records to create" });
    const row = within(list).getAllByRole("listitem")[0];
    expect(row).toHaveTextContent(`A${DOMAIN}points to${IP}`);
    expect(within(row).getByRole("button", { name: "Copy A record name" })).toBeInTheDocument();
    expect(within(row).getByRole("button", { name: "Copy A record value" })).toBeInTheDocument();
    // The arrow is an SVG icon, never a Unicode pictogram.
    expect(row.textContent).not.toMatch(/[←-⇿]/);
    expect(row.querySelector("svg")).not.toBeNull();
    expect(screen.getByText(/grey cloud/)).toBeInTheDocument();
  });

  it("an AAAA record when the server has a public IPv6 address", async () => {
    srv.body = ipView({ records: [{ type: "A", value: IP }, { type: "AAAA", value: "2001:db8::10" }] });
    await typed();
    const rows = within(screen.getByRole("list", { name: "DNS records to create" })).getAllByRole("listitem");
    expect(rows).toHaveLength(2);
    expect(rows[1]).toHaveTextContent(`AAAA${DOMAIN}points to2001:db8::10`);
  });

  it("\"Check DNS\" shows the result; \"Get the certificate\" is enabled only once the check is OK", async () => {
    await typed();
    expect(getButton()).toBeDisabled();
    srv.check = { ok: false, detail: `no A record for ${DOMAIN}`, fix: `Point the A record of ${DOMAIN} to ${IP}, then check again.` };
    fireEvent.click(screen.getByRole("button", { name: "Check DNS" }));
    await tick();
    expect(srv.checked).toEqual([{ domain: DOMAIN }]);
    expect(screen.getByText(`no A record for ${DOMAIN}`)).toBeInTheDocument();
    expect(screen.getByText(`Point the A record of ${DOMAIN} to ${IP}, then check again.`)).toBeInTheDocument();
    expect(getButton()).toBeDisabled();

    srv.check = { ok: true, detail: `${DOMAIN} points to ${IP}`, fix: "" };
    fireEvent.click(screen.getByRole("button", { name: "Check DNS" }));
    await tick();
    expect(screen.getByText(`${DOMAIN} points to ${IP}`)).toBeInTheDocument();
    expect(getButton()).toBeEnabled();

    // Another domain: the check must be done again.
    type(screen.getByLabelText("Domain"), "db.exemple.fr");
    await tick();
    expect(getButton()).toBeDisabled();
    expect(screen.queryByText(`${DOMAIN} points to ${IP}`)).toBeNull();
  });

  it("the warning for pinned applications sits next to the button", async () => {
    await typed();
    const step = screen.getByRole("region", { name: "Certificate" });
    expect(within(step).getByText(PINNED)).toBeInTheDocument();
    expect(within(step).getByRole("button", { name: "Get the certificate" })).toBeInTheDocument();
  });

  it("while pending: a progress line; on failure: cause and fix", async () => {
    await typed();
    fireEvent.click(screen.getByRole("button", { name: "Check DNS" }));
    await tick();
    srv.body = ipView({ pending: ID });
    fireEvent.click(getButton());
    await tick();
    expect(srv.posted).toEqual([{ domain: DOMAIN }]);
    expect(screen.getByText(/Getting the certificate for vps-prod\.exemple\.fr/)).toBeInTheDocument();
    expect(getButton()).toBeDisabled();
    expect(screen.getByLabelText("Domain")).toBeDisabled();

    srv.body = ipView({ last: result({ state: "running" }) });
    await seconds(4);
    expect(screen.getByText(/Getting the certificate/)).toBeInTheDocument();

    srv.body = ipView({ last: result({ state: "failed", cause: "Let's Encrypt cannot reach this server on port 80: timeout. The server keeps its IP address: nothing changed.", fix: "Open 80/tcp in your hosting provider's firewall, then try again." }) });
    await seconds(3);
    expect(screen.queryByText(/Getting the certificate/)).toBeNull();
    const alert = screen.getByText(/Let's Encrypt cannot reach this server on port 80/).closest("[data-tone]");
    expect(alert).toHaveAttribute("data-tone", "err");
    expect(alert).toHaveTextContent("Open 80/tcp in your hosting provider's firewall, then try again.");
    expect(screen.getByLabelText("Domain")).toBeEnabled();
  });

  it("the console restarts at the end: network errors while waiting are not failures; then the new state and a link to connect", async () => {
    await typed();
    fireEvent.click(screen.getByRole("button", { name: "Check DNS" }));
    await tick();
    srv.body = ipView({ pending: ID });
    fireEvent.click(getButton());
    await tick();
    srv.down = true;
    await seconds(10);
    expect(screen.getByText(/Getting the certificate/)).toBeInTheDocument();
    expect(screen.queryByText(/unreachable/i)).toBeNull();
    expect(screen.queryByText(/Could not read/)).toBeNull();

    srv.down = false;
    srv.body = {
      mode: "letsencrypt", host: DOMAIN, canAdd: false, records: [],
      certificate: { mode: "letsencrypt", notAfter: "2027-03-04T00:00:00Z" },
      pinnedNote: PINNED, last: result({ state: "done" }), pending: null,
    };
    await seconds(3);
    const ok = screen.getByText(`The server now uses ${DOMAIN}.`).closest("[data-tone]");
    expect(ok).toHaveAttribute("data-tone", "ok");
    expect(ok).toHaveTextContent("Applications still using the IP address keep working (encrypted, not verified). Update their URLs to verify the server.");
    expect(within(ok as HTMLElement).getByRole("link", { name: "Get the new connection URLs" })).toHaveAttribute("href", "/");
    expect(screen.queryByLabelText("Domain")).toBeNull();
    expect(screen.getByText("Let's Encrypt")).toBeInTheDocument();
  });

  // Valkey serves the new certificate at once: a REDIS_CA kept by an
  // application no longer matches it, and REDIS_URL names the IP address.
  it("with the cache module: before and after the change, REDIS_URL and REDIS_CA must be updated", async () => {
    serverBody = { postgresVersion: "17.2", cache: { enabled: true, port: 6380, usedBytes: null, maxBytes: null, evictedKeys: null, clients: null } };
    await typed();
    const CACHE = "Applications using a cache stop reaching it until you update them: copy the new REDIS_URL from the Cache page, and remove REDIS_CA.";
    expect(screen.getByText(CACHE)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Check DNS" }));
    await tick();
    srv.body = ipView({ pending: ID });
    fireEvent.click(getButton());
    await tick();
    srv.body = {
      mode: "letsencrypt", host: DOMAIN, canAdd: false, records: [],
      certificate: { mode: "letsencrypt", notAfter: "2027-03-04T00:00:00Z" },
      pinnedNote: PINNED, last: result({ state: "done" }), pending: null,
    };
    await seconds(3);
    const ok = screen.getByText(`The server now uses ${DOMAIN}.`).closest("[data-tone]");
    expect(ok).toHaveTextContent(CACHE);
  });

  it("without the cache module: nothing about REDIS_URL", async () => {
    serverBody = { postgresVersion: "17.2", cache: null };
    await typed();
    expect(screen.queryByText(/REDIS_URL/)).toBeNull();
  });

  it("done but the console did not restart: success plus the note, the form is gone", async () => {
    await typed();
    fireEvent.click(screen.getByRole("button", { name: "Check DNS" }));
    await tick();
    srv.body = ipView({ pending: ID });
    fireEvent.click(getButton());
    await tick();
    // The console still runs with the old address.
    const NOTE = "The domain is set. Restart the console to finish: sudo systemctl restart basalith-console";
    srv.body = ipView({ last: result({ state: "done", note: NOTE }) });
    await seconds(3);
    const ok = screen.getByText(`The server now uses ${DOMAIN}.`).closest("[data-tone]");
    expect(ok).toHaveAttribute("data-tone", "ok");
    expect(ok).toHaveTextContent(NOTE);
    expect(screen.queryByRole("button", { name: "Get the certificate" })).toBeNull();
    expect(screen.queryByLabelText("Domain")).toBeNull();

    // Once the owner restarted it, the console reads the domain: the note goes.
    srv.body = {
      mode: "letsencrypt", host: DOMAIN, canAdd: false, records: [],
      certificate: { mode: "letsencrypt", notAfter: "2027-03-04T00:00:00Z" },
      pinnedNote: PINNED, last: result({ state: "done", note: NOTE }), pending: null,
    };
    await tick(60_000);
    expect(screen.getByText(`The server now uses ${DOMAIN}.`)).toBeInTheDocument();
    expect(screen.queryByText(NOTE)).toBeNull();
    expect(screen.queryByText("sudo systemctl restart basalith-console")).toBeNull();
  });

  it("a refusal is titled as one; a failure without a domain names none", async () => {
    srv.body = ipView({ last: result({ state: "refused", cause: "busy: another Basalith operation (install, update or setting) is running, try again in a few minutes" }) });
    serve();
    show();
    await tick();
    expect(screen.getByText(/^The request for vps-prod\.exemple\.fr was refused/)).toBeInTheDocument();
    expect(screen.queryByText(/failed/)).toBeNull();
    cleanup();

    srv.body = ipView({ last: result({ state: "refused", domain: "", cause: "invalid request ID" }) });
    show();
    await tick();
    expect(screen.getByText(/^The request was refused/)).toBeInTheDocument();
    cleanup();

    srv.body = ipView({ last: result({ state: "failed", domain: "", cause: "Basalith could not add the domain." }) });
    show();
    await tick();
    expect(screen.getByText(/^Adding the domain failed/)).toBeInTheDocument();
    expect(screen.queryByText(/Adding {2}failed/)).toBeNull();
  });

  it("a request already running when the page opens: the progress line", async () => {
    srv.body = ipView({ last: result({ state: "running" }) });
    serve();
    show();
    await tick();
    expect(screen.getByText(/Getting the certificate for vps-prod\.exemple\.fr/)).toBeInTheDocument();
  });

  it("interrupted: says where to look", async () => {
    srv.body = ipView({ last: result({ state: "interrupted" }) });
    serve();
    show();
    await tick();
    expect(screen.getByText("The change stopped before the end: look at \"sudo journalctl -u basalith-domain-request\"")).toBeInTheDocument();
  });

  it("a refusal of the request is shown as is", async () => {
    await typed();
    fireEvent.click(screen.getByRole("button", { name: "Check DNS" }));
    await tick();
    srv.post = () => json({ error: { code: "request_pending", message: "A request is already in progress: wait for its result." } }, 409);
    fireEvent.click(getButton());
    await tick();
    expect(screen.getByText("A request is already in progress: wait for its result.")).toBeInTheDocument();
  });

  it("no legacy class", async () => {
    await typed();
    expect(await legacyClasses(document.body)).toEqual([]);
  });
});

describe("Domain page: server with a domain", () => {
  it("read only: address, certificate issuer, valid until", async () => {
    srv.body = {
      mode: "letsencrypt", host: DOMAIN, canAdd: false, records: [],
      certificate: { mode: "letsencrypt", notAfter: "2027-03-04T00:00:00Z" },
      pinnedNote: PINNED, last: null, pending: null,
    };
    serve();
    show();
    await tick();
    expect(screen.queryByLabelText("Domain")).toBeNull();
    expect(screen.queryByRole("button", { name: "Get the certificate" })).toBeNull();
    expect(screen.getByText(DOMAIN)).toBeInTheDocument();
    expect(screen.getByText("Let's Encrypt")).toBeInTheDocument();
    expect(screen.getByText("Mar 4, 2027")).toBeInTheDocument();
    expect(screen.queryByText(/The server now uses/)).toBeNull();
    expect(screen.queryByText("Fingerprint (SHA-256)")).toBeNull();
  });

  it("provided certificate: says it is managed outside Basalith", async () => {
    srv.body = { ...ipView(), mode: "provided", canAdd: false, records: [], certificate: { mode: "provided", notAfter: null } };
    serve();
    show();
    await tick();
    expect(screen.getByText("Your own certificate")).toBeInTheDocument();
    expect(screen.queryByLabelText("Domain")).toBeNull();
  });
});
