import { useEffect, useId, useRef } from "react";
import type { ReactNode } from "react";
import { X } from "lucide-react";
import { Button } from "./Button";
import { CardFooter, IconTile } from "./Surface";
import { cn } from "./cn";

type Props = {
  open: boolean;
  onClose: () => void;
  title: ReactNode;
  description?: ReactNode;
  icon?: ReactNode;
  tone?: "default" | "danger";
  footer?: ReactNode;
  children?: ReactNode;
  // Id of an outside title, in place of the window's own.
  labelledBy?: string;
  // Close button disabled and Escape without effect (for example during a submit), like Sheet.
  closeDisabled?: boolean;
};

/** Window footer: a `CardFooter` rounded to the `lg` radius. */
export function DialogFooter({ className, ...rest }: React.ComponentProps<typeof CardFooter>) {
  return <CardFooter className={cn("rounded-b-lg px-[18px] py-3", className)} {...rest} />;
}

// Modal window on a native <dialog>; the overlay is its ::backdrop.
export function Dialog({ open, onClose, title, description, icon, tone = "default", footer, children, labelledBy, closeDisabled }: Props) {
  const ref = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const descId = useId();
  const opener = useRef<Element | null>(null);
  const onCloseRef = useRef(onClose);
  const disabledRef = useRef(closeDisabled);
  useEffect(() => {
    onCloseRef.current = onClose;
    disabledRef.current = closeDisabled;
  });
  useEffect(() => {
    const d = ref.current;
    if (!d) return;
    if (open) {
      opener.current = document.activeElement;
      if (typeof d.showModal === "function" && !d.open) d.showModal();
      return () => {
        if (typeof d.close === "function" && d.open) d.close();
        const o = opener.current;
        opener.current = null;
        if (o instanceof HTMLElement && o.isConnected) o.focus();
      };
    }
  }, [open]);
  useEffect(() => {
    const d = ref.current;
    if (!d) return;
    const cancel = (e: Event) => {
      // Always prevented: the native <dialog> does not close by itself.
      e.preventDefault();
      if (!disabledRef.current) onCloseRef.current();
    };
    d.addEventListener("cancel", cancel);
    return () => d.removeEventListener("cancel", cancel);
  }, []);
  return (
    <dialog
      ref={ref}
      // jsdom has no showModal: the open attribute keeps the content visible.
      open={!open ? undefined : typeof HTMLDialogElement !== "undefined" && typeof HTMLDialogElement.prototype.showModal === "function" ? undefined : true}
      aria-labelledby={labelledBy ?? titleId}
      aria-describedby={open && description ? descId : undefined}
      className="m-auto w-[460px] max-w-[calc(100%-32px)] rounded-lg border border-line-2 bg-overlay p-0 text-t1 shadow-dlg backdrop:bg-veil"
    >
      {open && (
        <>
          <div className="flex items-start gap-3 px-[18px] pt-4">
            {icon && <IconTile icon={icon} tone={tone === "danger" ? "err" : "neutral"} />}
            <div className="min-w-0">
              <h2 id={titleId} className="m-0 text-[15px] font-medium">
                {title}
              </h2>
              {description && (
                <p id={descId} className="mt-0.5 mb-0 text-t2">
                  {description}
                </p>
              )}
            </div>
            <Button variant="ghost" size="sm" icon className="ml-auto" aria-label="Close" onClick={onClose} disabled={closeDisabled}>
              <X size={14} aria-hidden="true" />
            </Button>
          </div>
          <div className="flex flex-col gap-3 px-[18px] pt-3.5 pb-[18px]">{children}</div>
          {footer && <DialogFooter>{footer}</DialogFooter>}
        </>
      )}
    </dialog>
  );
}
