// Links to the API (<a href="/api/v1/server/certificate.pem" download>) are
// page loads, not fetch calls: the interceptor never sees them, and the
// static site has nothing at that address. The demo catches the click
// (capture phase, before React), asks the fake API, and saves the answer as
// a file, as the browser would with the real server.

// Name of the saved file: the link's download attribute, else the one of
// Content-Disposition, else the last segment of the path.
export function fileName(a: HTMLAnchorElement, url: URL, res: Response): string {
  const attr = a.getAttribute("download");
  if (attr) return attr;
  const cd = /filename="([^"]+)"/.exec(res.headers.get("Content-Disposition") ?? "");
  if (cd) return cd[1];
  const last = url.pathname.split("/").filter(Boolean).pop() ?? "download";
  try {
    return decodeURIComponent(last);
  } catch {
    return last;
  }
}

function apiLink(e: MouseEvent): { a: HTMLAnchorElement; url: URL } | null {
  if (e.defaultPrevented || (e.button !== 0 && e.button !== 1)) return null;
  const t = e.target;
  const a = t instanceof Element ? t.closest("a[href]") : null;
  if (!(a instanceof HTMLAnchorElement)) return null;
  const url = new URL(a.href, window.location.href);
  if (url.origin !== window.location.origin || !url.pathname.startsWith("/api/")) return null;
  return { a, url };
}

// Asks the API (through the intercepted fetch) and saves the body.
export async function download(a: HTMLAnchorElement, url: URL): Promise<void> {
  const res = await window.fetch(url.pathname + url.search);
  if (!res.ok) {
    // The real server would show its JSON error in the tab: say it in the console.
    console.warn("demo: download refused", url.pathname, res.status, await res.text());
    return;
  }
  const blob = await res.blob();
  const href = URL.createObjectURL(blob);
  const tmp = document.createElement("a");
  tmp.href = href;
  tmp.download = fileName(a, url, res);
  tmp.hidden = true;
  document.body.appendChild(tmp);
  tmp.click();
  tmp.remove();
  setTimeout(() => URL.revokeObjectURL(href), 10_000);
}

function onClick(e: MouseEvent): void {
  const hit = apiLink(e);
  if (!hit) return;
  // Any click (a middle or modified click too) would leave the demo for a
  // page that does not exist.
  e.preventDefault();
  void download(hit.a, hit.url);
}

let installed = false;

export function installDownloads(): void {
  if (installed) return;
  installed = true;
  document.addEventListener("click", onClick, true);
  document.addEventListener("auxclick", onClick, true);
}

// Test helper.
export function uninstallDownloads(): void {
  if (!installed) return;
  installed = false;
  document.removeEventListener("click", onClick, true);
  document.removeEventListener("auxclick", onClick, true);
}
