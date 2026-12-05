import { useEffect, useRef, useState } from "react";

export type CopyState = "idle" | "ok" | "fail";

type Options = {
  // Back to "idle" after resetMs (2 s by default).
  resetMs?: number;
  // False: the failure stays shown until the next successful copy.
  resetFailure?: boolean;
  // Called after a failure, only if the component is still mounted.
  onFail?: () => void;
};

// Fallback without a clipboard API (page served over plain HTTP, where
// navigator.clipboard is undefined): off-screen textarea + execCommand.
function copyFallback(text: string): boolean {
  if (typeof document === "undefined" || typeof document.execCommand !== "function") return false;
  const area = document.createElement("textarea");
  area.value = text;
  area.readOnly = true;
  area.setAttribute("aria-hidden", "true");
  area.style.cssText = "position:fixed;top:0;left:-9999px;opacity:0";
  // The textarea takes the focus for the time of the copy; it then goes back to
  // the original element (the "Copy" button, for a keyboard copy).
  const before = document.activeElement;
  // A window opened by showModal() makes the rest of the page inert: a
  // textarea placed in body would get neither focus nor selection. We place it
  // inside the open modal window, if there is one.
  const host = before?.closest("dialog[open]") ?? document.querySelector("dialog[open]") ?? document.body;
  host.appendChild(area);
  try {
    area.focus();
    area.select();
    area.setSelectionRange(0, text.length);
    return document.execCommand("copy");
  } catch {
    return false;
  } finally {
    area.remove();
    if (before instanceof HTMLElement && before !== document.body) before.focus({ preventScroll: true });
  }
}

// Copies a text to the clipboard and says whether it worked. Nothing changes
// after unmount (timer cancelled, state not modified).
export function useCopy({ resetMs = 2000, resetFailure = true, onFail }: Options = {}) {
  const [state, setState] = useState<CopyState>("idle");
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      if (timer.current) clearTimeout(timer.current);
    };
  }, []);

  async function copy(text: string) {
    if (timer.current) clearTimeout(timer.current);
    timer.current = null;
    let ok = true;
    try {
      if (!navigator.clipboard?.writeText) throw new Error("no clipboard");
      await navigator.clipboard.writeText(text);
    } catch {
      ok = copyFallback(text);
    }
    if (!mounted.current) return;
    setState(ok ? "ok" : "fail");
    if (!ok) onFail?.();
    if (ok || resetFailure) timer.current = setTimeout(() => setState("idle"), resetMs);
  }

  return { state, copy };
}
