import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { MemoryRouter, Route, Routes } from "react-router";
import Notifications from "./Notifications";
import type { Notice } from "./notices";

const sec: Notice = { key: "security", kind: "security", title: "Security update: Basalith v1.4.3", text: "Install it:", cmd: "sudo basalith upgrade", to: "/server/updates", actionable: true };
const reboot: Notice = { key: "restart", kind: "restart", title: "Server restart pending since Nov 15", text: "Restart the server yourself:", cmd: "sudo reboot", to: "/server/updates", actionable: true };
const done: Notice = { key: "installed-v1.4.1", kind: "installed", title: "Security update installed on Nov 15 at 04:00.", text: "", to: "/server/updates", actionable: false, version: "v1.4.1" };

function renderBell(notices: Notice[], onDismissInfo = vi.fn()) {
  render(
    <MemoryRouter initialEntries={["/"]}>
      <Notifications notices={notices} onDismissInfo={onDismissInfo} />
      <Routes>
        <Route path="/" element={<p>accueil</p>} />
        <Route path="/server/updates" element={<p>updates page</p>} />
      </Routes>
    </MemoryRouter>,
  );
  return onDismissInfo;
}
const bell = () => screen.getByRole("button", { name: /^Notifications/ });

afterEach(cleanup);

describe("Notifications", () => {
  it("counts only the notices to act on", () => {
    renderBell([sec, reboot, done]);
    expect(bell()).toHaveAccessibleName("Notifications, 2 to review");
    expect(bell()).toHaveTextContent("2");
  });

  it("without notices to act on: no count and no dot", () => {
    renderBell([done]);
    expect(bell()).toHaveAccessibleName("Notifications");
    expect(bell()).toHaveTextContent("");
  });

  it("the panel shows the notices, their command and its copy", async () => {
    renderBell([sec, reboot, done]);
    await userEvent.click(bell());
    expect(bell()).toHaveAttribute("aria-expanded", "true");
    const panel = screen.getByRole("dialog", { name: "Notifications" });
    const text = panel.textContent ?? "";
    expect(text.indexOf(sec.title)).toBeLessThan(text.indexOf(reboot.title));
    expect(text.indexOf(reboot.title)).toBeLessThan(text.indexOf(done.title));
    expect(panel).toHaveTextContent("sudo reboot");
    expect(screen.getByRole("button", { name: "Copy sudo reboot" })).toBeInTheDocument();
  });

  it("no notice: Nothing to report.", async () => {
    renderBell([]);
    await userEvent.click(bell());
    expect(screen.getByRole("dialog", { name: "Notifications" })).toHaveTextContent("Nothing to report.");
  });

  it("Escape closes and returns the focus to the bell", async () => {
    renderBell([sec]);
    await userEvent.click(bell());
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(document.activeElement).toBe(bell());
  });

  it("a click outside closes", async () => {
    renderBell([sec]);
    await userEvent.click(bell());
    fireEvent.mouseDown(document.body);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("following Details closes and navigates", async () => {
    renderBell([sec]);
    await userEvent.click(bell());
    await userEvent.click(screen.getByRole("link", { name: `Details: ${sec.title}` }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByText("updates page")).toBeInTheDocument();
  });

  it("Dismiss the installed notice", async () => {
    const onDismiss = renderBell([done]);
    await userEvent.click(bell());
    await userEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(onDismiss).toHaveBeenCalledWith("v1.4.1");
  });

  it("after Dismiss, the focus stays in the panel", async () => {
    function Harness() {
      const [list, setList] = useState<Notice[]>([sec, done]);
      return (
        <MemoryRouter>
          <Notifications notices={list} onDismissInfo={() => setList([sec])} />
        </MemoryRouter>
      );
    }
    render(<Harness />);
    await userEvent.click(bell());
    await userEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    const panel = screen.getByRole("dialog", { name: "Notifications" });
    expect(panel).toContainElement(document.activeElement as HTMLElement);
  });

  it("the text from the server stays text", async () => {
    renderBell([{ ...sec, text: "The automatic install failed: <img src=x onerror=alert(1)>. Install it:" }]);
    await userEvent.click(bell());
    const panel = screen.getByRole("dialog", { name: "Notifications" });
    expect(panel.querySelector("img")).toBeNull();
    expect(panel).toHaveTextContent("<img src=x onerror=alert(1)>");
  });
});
