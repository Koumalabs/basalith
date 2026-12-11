import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import PortsPage from "./PortsPage";
import { fakeServer, mockFetch, setVisibility, type FakeServer } from "./testFixture";
import { legacyClasses } from "../../testkit/legacy";

let srv: FakeServer;
beforeEach(() => {
  setVisibility("visible");
  srv = fakeServer();
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const renderPage = () => render(<MemoryRouter><PortsPage /></MemoryRouter>);
const OPEN = "Open to the outside";
const DOCKER = "Published by Docker";
const BLOCKED = "Listening, blocked by the firewall";
const rowOf = (card: HTMLElement, port: string) => within(card).getByText(port).closest("li")! as HTMLElement;
const cmds = (el: HTMLElement) => Array.from(el.querySelectorAll("[data-cmd] code")).map((c) => c.textContent);

describe("PortsPage", () => {
  it("title Ports and the three sections, in order", async () => {
    mockFetch(srv);
    renderPage();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Ports");
    await screen.findByRole("region", { name: OPEN });
    expect(screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent)).toEqual([OPEN, DOCKER, BLOCKED]);
  });

  it("rows: port/proto, program, origin; the command under the rows that have one", async () => {
    mockFetch(srv);
    renderPage();
    const open = await screen.findByRole("region", { name: OPEN });
    expect(Array.from(open.querySelectorAll("li [data-port]")).map((e) => e.textContent)).toEqual(["22/tcp", "80/tcp", "443/tcp", "6432/tcp"]);
    const ssh = rowOf(open, "22/tcp");
    expect(ssh).toHaveTextContent("sshd");
    expect(ssh).toHaveTextContent("SSH");
    expect(cmds(ssh)).toEqual([]);
    const kept = rowOf(open, "443/tcp");
    expect(kept).toHaveTextContent("nginx");
    expect(kept).toHaveTextContent("kept open");
    expect(cmds(kept)).toEqual(["sudo basalith firewall close 443/tcp"]);
    expect(cmds(open)).toEqual(["sudo basalith firewall close 443/tcp"]);

    const docker = screen.getByRole("region", { name: DOCKER });
    expect(docker).toHaveTextContent("Reachable from outside: Basalith's firewall does not filter Docker.");
    expect(rowOf(docker, "8080/tcp")).toHaveTextContent("docker-proxy");
    expect(cmds(docker)).toEqual([]);

    const blocked = screen.getByRole("region", { name: BLOCKED });
    expect(rowOf(blocked, "3000/tcp")).toHaveTextContent("node");
    expect(cmds(blocked)).toEqual(["sudo basalith firewall open 3000/tcp"]);
    // Said once, next to the blocked list: the VPN and Docker networks reach every port.
    expect(blocked).toHaveTextContent(/WireGuard, Tailscale/);
    expect(screen.getAllByText(/WireGuard, Tailscale/)).toHaveLength(1);
  });

  it("an empty list: one muted line, None.", async () => {
    srv.snap.ports!.docker = [];
    srv.snap.ports!.blocked = [];
    mockFetch(srv);
    renderPage();
    const docker = await screen.findByRole("region", { name: DOCKER });
    expect(within(docker).getByText("None.")).toHaveClass("text-t3");
    expect(within(docker).queryByRole("list")).toBeNull();
    expect(within(screen.getByRole("region", { name: BLOCKED })).getByText("None.")).toBeInTheDocument();
    expect(within(screen.getByRole("region", { name: OPEN })).queryByText("None.")).toBeNull();
  });

  it("UFW: the note under the title, the SSH command of UFW", async () => {
    srv.snap.ports = {
      mode: "ufw", note: "UFW lets every port in by default: nothing is blocked.",
      open: [{ port: 6432, proto: "tcp", program: "pgbouncer", origin: "Basalith", command: "" }, { port: 8443, proto: "tcp", program: "caddy", origin: "your UFW rule", command: "" }],
      docker: [],
      blocked: [{ port: 2222, proto: "tcp", program: "sshd", origin: "SSH", command: "sudo ufw allow 2222/tcp" }],
    };
    mockFetch(srv);
    renderPage();
    const note = await screen.findByText("UFW lets every port in by default: nothing is blocked.");
    // Before the first section.
    const open = screen.getByRole("region", { name: OPEN });
    expect(note.compareDocumentPosition(open) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(rowOf(open, "8443/tcp")).toHaveTextContent("your UFW rule");
    expect(cmds(screen.getByRole("region", { name: BLOCKED }))).toEqual(["sudo ufw allow 2222/tcp"]);
  });

  it("module off: the note says the firewall is managed outside Basalith, its command below", async () => {
    const off = "The firewall is managed outside Basalith: these ports are not filtered by Basalith. To let Basalith manage it:";
    srv.snap.ports = {
      mode: "off", note: off, noteCommand: "sudo basalith module enable firewall",
      open: [{ port: 22, proto: "tcp", program: "sshd", origin: "", command: "" }, { port: 3000, proto: "tcp", program: "node", origin: "", command: "" }],
      docker: [], blocked: [],
    };
    mockFetch(srv);
    renderPage();
    expect(await screen.findByText(off)).toBeInTheDocument();
    expect(cmds(screen.getByRole("note"))).toEqual(["sudo basalith module enable firewall"]);
    const open = screen.getByRole("region", { name: OPEN });
    expect(rowOf(open, "3000/tcp")).toHaveTextContent("node");
    expect(within(screen.getByRole("region", { name: BLOCKED })).getByText("None.")).toBeInTheDocument();
  });

  it("nftables, table not loaded: the note and the command that loads it, nothing blocked", async () => {
    const note = "Basalith's firewall table is not loaded: nothing is filtered right now. To load it:";
    srv.snap.ports = {
      mode: "nftables", note, noteCommand: "sudo systemctl restart basalith-firewall.service",
      open: [{ port: 22, proto: "tcp", program: "sshd", origin: "", command: "" }, { port: 3000, proto: "tcp", program: "node", origin: "", command: "" }],
      docker: [], blocked: [],
    };
    mockFetch(srv);
    renderPage();
    const n = await screen.findByRole("note");
    expect(n).toHaveTextContent(note);
    expect(cmds(n)).toEqual(["sudo systemctl restart basalith-firewall.service"]);
    expect(rowOf(screen.getByRole("region", { name: OPEN }), "3000/tcp")).toHaveTextContent("node");
    expect(within(screen.getByRole("region", { name: BLOCKED })).getByText("None.")).toBeInTheDocument();
  });

  it("ports unreadable: one message and the command to read them, no section", async () => {
    srv.snap.ports = null;
    mockFetch(srv);
    renderPage();
    expect(await screen.findByText(/Ports unreadable/)).toBeInTheDocument();
    expect(cmds(document.body)).toEqual(["sudo basalith firewall"]);
    expect(screen.queryByRole("region", { name: OPEN })).toBeNull();
  });

  it("an inventory without ports (older binary): same message", async () => {
    delete srv.snap.ports;
    mockFetch(srv);
    renderPage();
    expect(await screen.findByText(/Ports unreadable/)).toBeInTheDocument();
  });

  it("read only: no input, no toggle, no button but the copy of a command", async () => {
    mockFetch(srv);
    const { container } = renderPage();
    await screen.findByRole("region", { name: OPEN });
    expect(container.querySelectorAll("input, select, textarea, [role=switch], [role=checkbox]")).toHaveLength(0);
    const buttons = screen.getAllByRole("button");
    expect(buttons).toHaveLength(2);
    // Each copy button names its command: a list of "Copy" alone is ambiguous.
    expect(buttons.map((b) => b.getAttribute("aria-label"))).toEqual(["Copy sudo basalith firewall close 443/tcp", "Copy sudo basalith firewall open 3000/tcp"]);
    for (const b of buttons) expect(b.closest("[data-cmd]")).not.toBeNull();
  });

  it("rows are not clickable: no hover background", async () => {
    mockFetch(srv);
    renderPage();
    const open = await screen.findByRole("region", { name: OPEN });
    for (const li of open.querySelectorAll("li")) expect(li.className).not.toMatch(/hover:/);
  });

  it("unknown program: a dash hidden from screen readers, the words for them", async () => {
    srv.snap.ports!.blocked = [{ port: 51820, proto: "udp", program: "", origin: "", command: "sudo basalith firewall open 51820/udp" }];
    mockFetch(srv);
    renderPage();
    const row = rowOf(await screen.findByRole("region", { name: BLOCKED }), "51820/udp");
    expect(within(row).getByText("unknown program")).toHaveClass("sr-only");
    expect(within(row).getByText("–")).toHaveAttribute("aria-hidden", "true");
    expect(row.querySelector("[aria-label]:not(button)")).toBeNull();
  });

  it("the command sits in the program column of the grid, not behind a fixed indent", async () => {
    mockFetch(srv);
    renderPage();
    const row = rowOf(await screen.findByRole("region", { name: OPEN }), "443/tcp");
    const cmd = row.querySelector("[data-cmd]")!.parentElement!;
    expect(cmd.className).toMatch(/col-start-2/);
    expect(row.innerHTML).not.toMatch(/pl-\[104px\]/);
  });

  it("missing inventory: the usual line", async () => {
    srv.inventoryStatus = 404;
    mockFetch(srv);
    renderPage();
    expect(await screen.findByText(/No inventory yet/)).toBeInTheDocument();
  });

  it("no styles.css class", async () => {
    mockFetch(srv);
    const { container } = renderPage();
    await screen.findByRole("region", { name: OPEN });
    expect(await legacyClasses(container)).toEqual([]);
  });
});
