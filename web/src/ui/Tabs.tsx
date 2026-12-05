import type { KeyboardEvent, ReactNode } from "react";
import { X } from "lucide-react";
import { cn } from "./cn";
import { Count } from "./Badge";

/** Classes of the active state of the tabs: a tint, never a colored stroke. */
const TAB_ACTIVE = "aria-selected:bg-surface-3 aria-selected:text-t1 aria-selected:hover:bg-surface-3";
const FILE_ACTIVE = "has-aria-selected:bg-bg has-aria-selected:text-t1 has-aria-selected:hover:bg-bg";
export const ACTIVE_CLASSES = `${TAB_ACTIVE} ${FILE_ACTIVE}`;

type TabItem = { id: string; label: string; count?: number; detail?: string };

/**
 * Tabs of the board (`.tabs`). `idPrefix` gives each tab an id
 * (`<idPrefix>-<id>`), and `controls` links the chosen tab to its panel.
 * `detail`: secondary text (12 px, t3; t2 on the chosen tab) after the label.
 */
export function Tabs({
  items,
  value,
  onChange,
  className,
  idPrefix,
  controls,
  ...rest
}: {
  items: TabItem[];
  value: string;
  onChange: (id: string) => void;
  className?: string;
  idPrefix?: string;
  controls?: string;
  "aria-label": string;
}) {
  // No tab chosen (`value` outside the list): the first one stays
  // reachable with Tab.
  const focusable = items.some((t) => t.id === value) ? value : items[0]?.id;
  // Arrows: neighboring tab (looping); Home and End: first and last.
  const keys = (e: KeyboardEvent<HTMLDivElement>) => {
    // No tab chosen: the focus is on the first one.
    const i = Math.max(0, items.findIndex((t) => t.id === value));
    const n = items.length;
    const to =
      e.key === "ArrowRight" ? (i + 1) % n : e.key === "ArrowLeft" ? (i - 1 + n) % n : e.key === "Home" ? 0 : e.key === "End" ? n - 1 : -1;
    if (to < 0) return;
    e.preventDefault();
    const next = items[to];
    onChange(next.id);
    e.currentTarget.querySelector<HTMLElement>(`[data-tab="${CSS.escape(next.id)}"]`)?.focus();
  };
  return (
    <div role="tablist" aria-label={rest["aria-label"]} className={cn("flex items-center gap-0.5", className)} onKeyDown={keys}>
      {items.map((t) => (
        <button
          key={t.id}
          type="button"
          role="tab"
          id={idPrefix ? `${idPrefix}-${t.id}` : undefined}
          data-tab={t.id}
          aria-selected={t.id === value}
          aria-controls={t.id === value ? controls : undefined}
          tabIndex={t.id === focusable ? 0 : -1}
          onClick={() => onChange(t.id)}
          className={cn(
            "group inline-flex h-7 shrink-0 cursor-pointer items-center gap-1.5 rounded-sm border-0 bg-transparent px-2.5 whitespace-nowrap text-t2 hover:bg-surface-2 hover:text-t1",
            "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand",
            TAB_ACTIVE,
          )}
        >
          {t.label}
          {t.detail !== undefined && <span className="text-[12px] text-t3 group-aria-selected:text-t2">{t.detail}</span>}
          {t.count !== undefined && <Count>{t.count}</Count>}
        </button>
      ))}
    </div>
  );
}

// Arrows, Home and End move the focus between tabs; Enter or Space activates them.
export function moveTabFocus(e: KeyboardEvent<HTMLElement>) {
  const keys = ["ArrowLeft", "ArrowRight", "Home", "End"];
  if (!keys.includes(e.key)) return;
  const tabs = [...e.currentTarget.querySelectorAll<HTMLElement>('[role="tab"]')];
  const i = tabs.indexOf(document.activeElement as HTMLElement);
  if (tabs.length === 0 || i < 0) return;
  e.preventDefault();
  const to =
    e.key === "Home" ? 0 : e.key === "End" ? tabs.length - 1 : (i + (e.key === "ArrowRight" ? 1 : -1) + tabs.length) % tabs.length;
  tabs[to].focus();
}

/** Editor tab bar (board: `.ftabs`). Scrolls if the tabs overflow. */
export function FileTabs({ children, className, ...rest }: { children: ReactNode; className?: string; "aria-label"?: string }) {
  return (
    <div
      role="tablist"
      aria-label={rest["aria-label"]}
      onKeyDown={moveTabFocus}
      className={cn("flex h-10 flex-none overflow-x-auto border-b border-line bg-bg-alt", className)}
    >
      {children}
    </div>
  );
}

/**
 * Editor tab. The close button is a mouse shortcut: it stays out of the accessibility
 * tree (a tab list holds only tabs); on the keyboard, Delete closes the tab,
 * and `aria-keyshortcuts` announces it.
 */
export function FileTab({
  active,
  preview,
  pinned,
  icon,
  label,
  onSelect,
  onClose,
  closeLabel,
  id,
  controls,
  tabIndex,
  onDoubleClick,
  marker,
}: {
  active: boolean;
  preview?: boolean;
  pinned?: boolean;
  icon?: ReactNode;
  label: string;
  onSelect: () => void;
  onClose?: () => void;
  closeLabel: string;
  id?: string;
  controls?: string;
  // Roving tabindex: by default, only the active tab is in the tab order.
  tabIndex?: number;
  onDoubleClick?: () => void;
  // Mark after the label (the dot of a modified tab), included in the accessible name.
  marker?: ReactNode;
}) {
  return (
    <div
      className={cn(
        "group flex max-w-60 min-w-0 shrink-0 items-center border-r border-line text-t3 hover:bg-surface hover:text-t2",
        FILE_ACTIVE,
      )}
      role="presentation"
    >
      <button
        type="button"
        role="tab"
        id={id}
        aria-selected={active}
        aria-controls={controls}
        aria-keyshortcuts={onClose ? "Delete" : undefined}
        tabIndex={tabIndex ?? (active ? 0 : -1)}
        data-preview={preview ? "true" : undefined}
        onClick={onSelect}
        onDoubleClick={onDoubleClick}
        onKeyDown={(e) => {
          if (e.key === "Delete" && onClose) {
            e.preventDefault();
            onClose();
          }
        }}
        className={cn(
          "flex h-full min-w-0 cursor-pointer items-center gap-2 border-0 bg-transparent py-0 pr-1 pl-3.5 text-inherit focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-brand [&_svg]:shrink-0",
          preview && "italic",
          !onClose && "pr-3.5",
        )}
      >
        {icon}
        <span className={cn("truncate", pinned && "font-medium")}>{label}</span>
        {marker}
      </button>
      {onClose && (
        <button
          type="button"
          aria-hidden="true"
          tabIndex={-1}
          title={closeLabel}
          onClick={onClose}
          className="mr-2 inline-grid size-5 shrink-0 cursor-pointer place-items-center rounded-xs border-0 bg-transparent text-t3 opacity-0 group-hover:opacity-100 group-has-aria-selected:opacity-100 hover:bg-surface-3 hover:text-t1"
        >
          <X size={12} aria-hidden="true" />
        </button>
      )}
    </div>
  );
}
