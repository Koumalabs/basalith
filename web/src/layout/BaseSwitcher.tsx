import { useEffect, useId, useRef, useState } from "react";
import { Check, ChevronsUpDown, LayoutGrid } from "lucide-react";
import { Link } from "react-router";
import type { Project } from "../api-types";
import { cn, Dot, menuItemClass, menuPanelClass } from "../ui";

export type BaseItem = Pick<Project, "name" | "status" | "statusReason"> & { statusCause?: string };

// Tint of the dot for each state.
export const TONE: Record<BaseItem["status"], "ok" | "warn" | "err"> = { healthy: "ok", warning: "warn", alert: "err" };

// The state in words, so it is not conveyed by the color of the dot alone.
export const STATE: Record<BaseItem["status"], string> = { healthy: "Healthy", warning: "Warning", alert: "Alert" };

// Accessible name of a database: "monapp, Warning"; the name alone while
// the state is not read (or unknown).
export function baseLabel(name: string, status: BaseItem["status"] | undefined): string {
  const state = status && STATE[status];
  return state ? `${name}, ${state}` : name;
}

/** Piece of the header breadcrumb (board: `.crumb`). */
export const CRUMB =
  "inline-flex h-7 min-w-0 cursor-pointer items-center gap-1.5 rounded-sm px-1.5 text-t1 hover:bg-surface-2";

type Props = {
  name: string;
  // List read by the shell (null: not read yet, or failed).
  bases: BaseItem[] | null;
  failed: boolean;
};

// Database switcher, in the header breadcrumb: the current database
// with the dot of its state, and the menu of the other databases. It reads nothing
// itself: the shell passes it the list it has read.
export default function BaseSwitcher({ name, bases, failed }: Props) {
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const listId = useId();
  const close = () => setOpen(false);
  const current = bases?.find((b) => b.name === name);
  const state = current && STATE[current.status];
  const hint = current?.statusReason ? `${name}: ${current.statusReason}` : name;

  useEffect(() => {
    if (!open) return;
    const outside = (e: MouseEvent) => {
      if (!box.current?.contains(e.target as Node)) setOpen(false);
    };
    const esc = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      setOpen(false);
      button.current?.focus();
    };
    document.addEventListener("mousedown", outside);
    document.addEventListener("keydown", esc);
    return () => {
      document.removeEventListener("mousedown", outside);
      document.removeEventListener("keydown", esc);
    };
  }, [open]);

  return (
    <div className="relative min-w-0" ref={box}>
      <button
        ref={button}
        type="button"
        className={cn(CRUMB, "border-0 bg-transparent font-medium")}
        aria-expanded={open}
        aria-controls={open ? listId : undefined}
        title={hint}
        data-status={current?.status}
        data-crumb=""
        onClick={() => setOpen((o) => !o)}
      >
        {/* While the state is not read, a neutral dot. */}
        <Dot tone={current ? TONE[current.status] : "off"} className="mx-1" />
        {/* Narrow screen: the dot alone for the eye, the name is still read. */}
        <span className="min-w-0 truncate max-[720px]:sr-only">{name}</span>
        {state && <span className="sr-only">, {state}</span>}
        <ChevronsUpDown size={16} strokeWidth={1.5} aria-hidden="true" className="shrink-0 text-t3 max-[720px]:hidden" />
      </button>
      {open && (
        <div
          id={listId}
          className={cn(
            menuPanelClass,
            "absolute top-[calc(100%+4px)] left-0 z-50 flex max-h-[60vh] w-[250px] flex-col overflow-auto text-t1",
          )}
        >
          {failed ? (
            <p className="m-0 px-2 py-1.5 text-err-text">Database list unavailable.</p>
          ) : bases === null ? (
            <p className="m-0 px-2 py-1.5 text-t3">Loading…</p>
          ) : (
            <ul className="m-0 list-none p-0">
              {bases.map((p) => {
                const cur = p.name === name;
                return (
                  <li key={p.name}>
                    {/* The current database: fill and check, no stroke. */}
                    <Link
                      to={`/projects/${encodeURIComponent(p.name)}`}
                      className={cn(menuItemClass({ current: cur }), cur && "[&>svg:last-child]:text-t1")}
                      aria-current={cur ? "true" : undefined}
                      onClick={close}
                    >
                      <Dot tone={TONE[p.status] ?? "off"} className="mx-1" />
                      <span className="min-w-0 truncate">{p.name}</span>
                      {cur && <Check size={16} strokeWidth={1.5} aria-hidden="true" className="ml-auto" />}
                    </Link>
                  </li>
                );
              })}
            </ul>
          )}
          <div aria-hidden="true" className="-mx-1 my-1 h-px shrink-0 bg-line" />
          <Link to="/" className={menuItemClass()} onClick={close}>
            <LayoutGrid size={16} strokeWidth={1.5} aria-hidden="true" />
            All projects
          </Link>
        </div>
      )}
    </div>
  );
}
