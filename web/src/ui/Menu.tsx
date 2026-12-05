import { useEffect, useRef, useState } from "react";
import type { KeyboardEvent, ReactNode } from "react";
import type { LucideIcon } from "lucide-react";
import { cn } from "./cn";
import { Kbd } from "./Badge";

export type MenuAction = {
  label: string;
  onSelect: () => void;
  icon?: LucideIcon;
  disabled?: boolean;
  danger?: boolean;
  // Shortcut shown on the right (aria-keyshortcuts gives it to screen readers).
  shortcut?: { text: string; aria: string };
};
export type MenuEntry = MenuAction | { separator: true } | { heading: string };

/** Classes of the "current" state of an entry: a tint, never a colored stroke. */
export const ACTIVE_CLASSES = "bg-surface-2";

/** Menu panel (board: `.menu`). */
export const menuPanelClass = "rounded-md border border-line-2 bg-overlay p-1 shadow-pop";

/** Classes of a menu entry, also for the palette and the selectors. */
export function menuItemClass(o: { danger?: boolean; current?: boolean } = {}): string {
  return cn(
    "flex h-[30px] w-full cursor-pointer items-center gap-2 rounded-xs border-0 bg-transparent px-2 text-left text-[13px] font-normal whitespace-nowrap text-t1",
    "[&_svg]:shrink-0 [&_svg]:text-t3",
    "hover:bg-surface-3 focus-visible:bg-surface-3 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand",
    "disabled:cursor-not-allowed disabled:text-t4 disabled:hover:bg-transparent",
    o.current && ACTIVE_CLASSES,
    o.danger && "text-err-text hover:bg-err-soft focus-visible:bg-err-soft [&_svg]:text-err-text",
  );
}

type Props = {
  // Accessible name of the button, and of the menu.
  label: string;
  // Visible content of the button (icon, text); label serves as the name if it has no text.
  trigger: ReactNode;
  triggerClassName?: string;
  items: MenuEntry[];
  align?: "start" | "end";
  disabled?: boolean;
  title?: string;
  // Classes of the positioned container.
  className?: string;
};

const ITEMS = '[role="menuitem"]:not(:disabled)';

// Button that opens a list of actions: arrows to move, Escape or Tab to close.
export function Menu({ label, trigger, triggerClassName, items, align = "start", disabled, title, className }: Props) {
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  const toggle = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!open) return;
    box.current?.querySelector<HTMLElement>(ITEMS)?.focus();
    const away = (e: MouseEvent) => {
      if (!box.current?.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("mousedown", away);
    return () => document.removeEventListener("mousedown", away);
  }, [open]);
  const pick = (act: () => void) => {
    setOpen(false);
    toggle.current?.focus();
    act();
  };
  const keys = (e: KeyboardEvent<HTMLDivElement>) => {
    const list = [...e.currentTarget.querySelectorAll<HTMLElement>(ITEMS)];
    const i = list.indexOf(document.activeElement as HTMLElement);
    if (e.key === "Escape" || e.key === "Tab") {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
      }
      setOpen(false);
      toggle.current?.focus();
    } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      list[(i + (e.key === "ArrowDown" ? 1 : -1) + list.length) % list.length]?.focus();
    }
  };
  return (
    <div className={cn("relative", className)} ref={box}>
      <button
        ref={toggle}
        type="button"
        className={triggerClassName}
        aria-label={label}
        title={title}
        aria-haspopup="menu"
        aria-expanded={open}
        disabled={disabled}
        onClick={() => setOpen(!open)}
      >
        {trigger}
      </button>
      {open && (
        <div
          className={cn(
            menuPanelClass,
            "absolute top-[calc(100%+4px)] z-50 flex max-h-[60vh] min-w-[200px] flex-col overflow-auto",
            align === "end" ? "right-0" : "left-0",
          )}
          role="menu"
          aria-label={label}
          onKeyDown={keys}
        >
          {items.map((it, n) => {
            if ("separator" in it) return <div key={n} role="separator" className="-mx-1 my-1 h-px bg-line" />;
            if ("heading" in it)
              return (
                <div key={n} role="none" className="px-2 pt-1.5 pb-1 text-[12px] text-t3">
                  {it.heading}
                </div>
              );
            const Icon = it.icon;
            return (
              <button
                key={it.label}
                type="button"
                role="menuitem"
                tabIndex={-1}
                disabled={it.disabled}
                aria-keyshortcuts={it.shortcut?.aria}
                className={menuItemClass({ danger: it.danger })}
                onClick={() => pick(it.onSelect)}
              >
                {Icon && <Icon size={14} aria-hidden="true" />}
                {it.label}
                {it.shortcut && (
                  <span className="ml-auto" aria-hidden="true">
                    <Kbd>{it.shortcut.text}</Kbd>
                  </span>
                )}
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}
