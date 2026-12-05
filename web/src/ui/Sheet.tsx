import { useEffect, useId, useRef } from "react";
import type { FormEvent, KeyboardEvent as ReactKeyboardEvent, ReactNode, Ref } from "react";
import { X } from "lucide-react";
import { Button } from "./Button";
import { cn } from "./cn";
import { trapTab } from "./focusTrap";

type Props = {
  open: boolean;
  onClose: () => void;
  title: ReactNode;
  meta?: ReactNode;
  footer?: ReactNode;
  children?: ReactNode;
  // false: panel placed next to the page, no overlay and no focus trap (the page stays usable).
  // Escape closes only from inside the panel, and the focus is left to the caller.
  modal?: boolean;
  // Close button disabled and Escape without effect (for example during a submit).
  closeDisabled?: boolean;
  // Given: header, body and footer form a single <form> (the footer button can be `type="submit"`).
  onSubmit?: (e: FormEvent<HTMLFormElement>) => void;
  formRef?: Ref<HTMLFormElement>;
  busy?: boolean;
  // Large 880 px panel (Connect); full width under 720 px.
  wide?: boolean;
  // false: a click on the overlay closes nothing (a secret on screen would be
  // lost by a stray click); the Close button and Escape still close.
  veilCloses?: boolean;
  // Given: the title takes the focus when the caller moves it there (tabIndex -1).
  titleRef?: Ref<HTMLHeadingElement>;
};

const PANEL = "flex max-w-full flex-col border-l border-line-2 bg-overlay text-t1 shadow-dlg outline-none";

// Side panel of 440 px (880 px in `wide`). Modal (default): on an overlay (a click on it closes), Escape closes,
// Tab stays inside the panel, ⌘K and Ctrl K do not open the palette underneath.
export function Sheet({ open, onClose, title, meta, footer, children, modal = true, closeDisabled, onSubmit, formRef, busy, wide, veilCloses = true, titleRef }: Props) {
  const panel = useRef<HTMLDivElement>(null);
  const width = wide ? "w-[880px] max-[720px]:w-full max-[720px]:border-l-0" : "w-[440px]";
  const titleId = useId();
  // onClose can change on every render: the focus depends only on `open`.
  const onCloseRef = useRef(onClose);
  const disabledRef = useRef(closeDisabled);
  useEffect(() => {
    onCloseRef.current = onClose;
    disabledRef.current = closeDisabled;
  });
  useEffect(() => {
    if (!open || !modal) return;
    const opener = document.activeElement;
    const p = panel.current;
    if (p && !p.contains(document.activeElement)) p.focus();
    // At the document level: the focus can be on <body>.
    const onKey = (e: KeyboardEvent) => {
      if (!panel.current) return;
      // A <dialog> opened on top (or another handler) has already taken
      // this Escape or Tab: the panel does not take it again.
      if (e.defaultPrevented || (e.target instanceof Element && e.target.closest("dialog[open]"))) return;
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopImmediatePropagation();
        if (!disabledRef.current) onCloseRef.current();
      } else trapTab(e, panel.current);
    };
    // Panel open, ⌘K and Ctrl K (palette) open nothing underneath: stopped at
    // capture, before the document listeners. The other gestures (copy,
    // paste, select all) go through.
    const swallow = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") e.stopPropagation();
    };
    document.addEventListener("keydown", onKey);
    window.addEventListener("keydown", swallow, true);
    return () => {
      document.removeEventListener("keydown", onKey);
      window.removeEventListener("keydown", swallow, true);
      if (opener instanceof HTMLElement && opener.isConnected) opener.focus();
    };
  }, [open, modal]);
  if (!open) return null;

  const content = (
    <>
      <div className="flex min-h-[52px] flex-none items-center gap-2.5 border-b border-line px-4 py-2">
        <h2 id={titleId} ref={titleRef} tabIndex={titleRef ? -1 : undefined} className="m-0 min-w-0 truncate text-[14px] font-medium focus:outline-none">
          {title}
        </h2>
        {meta && <span className="min-w-0 text-[12px] text-t3">{meta}</span>}
        <Button
          variant="ghost"
          size="sm"
          icon
          className="ml-auto shrink-0"
          aria-label="Close"
          title="Close"
          data-close=""
          onClick={onClose}
          disabled={closeDisabled}
        >
          <X size={14} aria-hidden="true" />
        </Button>
      </div>
      <div className="flex min-h-0 flex-1 flex-col gap-3.5 overflow-auto p-4">{children}</div>
      {footer && (
        <div data-sheet-foot="" className="flex flex-none items-center justify-end gap-2 border-t border-line bg-bg-alt px-4 py-3">
          {footer}
        </div>
      )}
    </>
  );
  const body = onSubmit ? (
    <form ref={formRef} className="flex min-h-0 flex-1 flex-col" aria-busy={busy || undefined} onSubmit={onSubmit}>
      {content}
    </form>
  ) : (
    content
  );

  if (!modal) {
    // Escape from inside the panel only: the page next to it keeps its own shortcuts.
    const keys = (e: ReactKeyboardEvent) => {
      if (e.key !== "Escape") return;
      e.preventDefault();
      e.stopPropagation();
      if (!closeDisabled) onClose();
    };
    return (
      <aside
        role="dialog"
        aria-modal="false"
        aria-labelledby={titleId}
        onKeyDown={keys}
        className={cn(PANEL, width, "fixed top-0 right-0 bottom-0 z-40")}
      >
        {body}
      </aside>
    );
  }
  // The overlay is next to the panel, not around it: a drag started in the panel and
  // released on the overlay does not close it (the click goes to their common parent).
  return (
    <div className="fixed inset-0 z-50">
      <div data-veil="" aria-hidden="true" className="absolute inset-0 bg-veil" onClick={closeDisabled || !veilCloses ? undefined : onClose} />
      <div
        ref={panel}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1}
        className={cn(PANEL, width, "absolute top-0 right-0 bottom-0")}
      >
        {body}
      </div>
    </div>
  );
}
