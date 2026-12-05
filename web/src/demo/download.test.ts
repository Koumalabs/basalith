import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { installDownloads, uninstallDownloads } from "./download";
import { installFetch, uninstallFetch } from "./router";
import { resetState, state } from "./state";
import "./server";

let saved: { href: string; download: string }[] = [];
let blobs: Blob[] = [];

beforeEach(() => {
  resetState();
  saved = [];
  blobs = [];
  installFetch({ delay: () => 0 });
  installDownloads();
  URL.createObjectURL = vi.fn((b: Blob) => {
    blobs.push(b);
    return `blob:demo/${blobs.length}`;
  });
  URL.revokeObjectURL = vi.fn();
  // jsdom does not navigate: record the clicks on the temporary link.
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
    saved.push({ href: this.href, download: this.download });
  });
});

afterEach(() => {
  uninstallDownloads();
  uninstallFetch();
  vi.restoreAllMocks();
  document.body.replaceChildren();
});

function link(href: string, download?: string): HTMLAnchorElement {
  const a = document.createElement("a");
  a.href = href;
  if (download !== undefined) a.setAttribute("download", download);
  a.textContent = "Download";
  document.body.appendChild(a);
  return a;
}

const flush = () => new Promise((r) => setTimeout(r, 0));

test("a click on an API link downloads the answer of the fake API as a file", async () => {
  state.domain.mode = "selfsigned";
  const a = link("/api/v1/server/certificate.pem", "basalith-server.pem");
  const ev = new MouseEvent("click", { bubbles: true, cancelable: true, button: 0 });
  a.dispatchEvent(ev);
  expect(ev.defaultPrevented).toBe(true);
  for (let i = 0; i < 5 && saved.length === 0; i++) await flush();
  expect(saved).toEqual([{ href: "blob:demo/1", download: "basalith-server.pem" }]);
  expect(await blobs[0].text()).toContain("-----BEGIN CERTIFICATE-----");
});

test("without a download attribute, the name comes from the response, then the path", async () => {
  state.domain.mode = "selfsigned";
  link("/api/v1/server/certificate.pem").dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, button: 0 }));
  for (let i = 0; i < 5 && saved.length === 0; i++) await flush();
  // Content-Disposition of the Go handler.
  expect(saved[0].download).toBe("basalith-server.pem");
});

test("an error answer saves nothing and does not leave the page", async () => {
  const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
  const a = link("/api/v1/server/certificate.pem", "basalith-server.pem");
  const ev = new MouseEvent("click", { bubbles: true, cancelable: true, button: 0 });
  a.dispatchEvent(ev);
  expect(ev.defaultPrevented).toBe(true);
  for (let i = 0; i < 5 && warn.mock.calls.length === 0; i++) await flush();
  expect(saved).toEqual([]);
  expect(warn).toHaveBeenCalled();
});

test("other links are left alone", () => {
  // Seen after the demo listener (capture), then stopped: jsdom cannot navigate.
  const seen: boolean[] = [];
  const after = (e: Event) => {
    seen.push(e.defaultPrevented);
    e.preventDefault();
  };
  document.addEventListener("click", after);
  try {
    link("/docs/getting-started/quickstart/").dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, button: 0 }));
    link("https://example.com/api/v1/x").dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, button: 0 }));
  } finally {
    document.removeEventListener("click", after);
  }
  expect(seen).toEqual([false, false]);
});
