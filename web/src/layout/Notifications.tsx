import { useEffect, useRef, useState } from "react";
import { ArchiveX, Bell, CircleCheck, HardDrive, PackageX, RotateCcw, ShieldAlert, type LucideIcon } from "lucide-react";
import { Link } from "react-router";
import CopyButton from "../pages/base/CopyButton";
import { Button, buttonClass, cn, menuPanelClass } from "../ui";
import type { Notice, NoticeKind } from "./notices";

const ICON: Record<NoticeKind, LucideIcon> = {
  disk: HardDrive,
  security: ShieldAlert,
  restart: RotateCcw,
  ubuntu: PackageX,
  backups: ArchiveX,
  installed: CircleCheck,
};

// A notice: icon tile (amber if it needs action), title, explanation,
// command to copy, link to the page that says more.
function Item({ n, onLeave, onDismissInfo }: { n: Notice; onLeave: () => void; onDismissInfo: (v: string) => void }) {
  const Icon = ICON[n.kind];
  return (
    <li className="grid grid-cols-[30px_minmax(0,1fr)] gap-2.5 border-b border-line px-3.5 py-3 last:border-b-0">
      <span
        aria-hidden="true"
        className={cn(
          "grid size-[30px] place-items-center rounded-md",
          n.actionable ? "bg-warn-soft text-warn" : "bg-bg-alt text-t2",
        )}
      >
        <Icon size={16} strokeWidth={1.7} />
      </span>
      <div className="min-w-0">
        <p className={cn("m-0 text-[13px]", n.actionable ? "font-medium text-t1" : "text-t2")}>{n.title}</p>
        {n.text && <p className="mt-0.5 mb-0 text-[12.5px] text-t2">{n.text}</p>}
        {n.cmd && (
          <div className="mt-2 flex items-center gap-2 rounded-md bg-bg-alt py-1 pr-1 pl-2.5">
            <code className="min-w-0 flex-1 font-mono text-[12px] text-t1 wrap-anywhere">{n.cmd}</code>
            <CopyButton icon text={n.cmd} label={`Copy ${n.cmd}`} />
          </div>
        )}
        <div className="mt-2 flex items-center gap-1.5">
          <Link className={buttonClass({ size: "sm" })} to={n.to} aria-label={`Details: ${n.title}`} onClick={onLeave}>
            Details
          </Link>
          {n.version && (
            <Button size="sm" variant="ghost" onClick={() => onDismissInfo(n.version!)}>
              Dismiss
            </Button>
          )}
        </div>
      </div>
    </li>
  );
}

// The header bell: the dot counts the notices to act on; the panel
// shows them all. It closes with Escape (focus returned to the bell), with a
// click outside and when a link is followed.
export default function Notifications({ notices, onDismissInfo }: {
  notices: Notice[];
  onDismissInfo: (version: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  // After "Dismiss", the notice and its button disappear: the focus moves
  // to the panel title rather than falling outside the panel.
  const heading = useRef<HTMLParagraphElement>(null);
  const dismiss = (version: string) => {
    onDismissInfo(version);
    heading.current?.focus();
  };
  const count = notices.filter((n) => n.actionable).length;
  useEffect(() => {
    if (!open) return;
    const away = (e: MouseEvent) => {
      if (!box.current?.contains(e.target as Node)) setOpen(false);
    };
    const esc = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      setOpen(false);
      button.current?.focus();
    };
    document.addEventListener("mousedown", away);
    document.addEventListener("keydown", esc);
    return () => {
      document.removeEventListener("mousedown", away);
      document.removeEventListener("keydown", esc);
    };
  }, [open]);
  return (
    <div className="relative shrink-0" ref={box}>
      <Button
        ref={button}
        size="sm"
        icon
        className={cn("relative", open && "bg-surface-3 text-t1")}
        aria-label={count > 0 ? `Notifications, ${count} to review` : "Notifications"}
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
      >
        <Bell size={16} strokeWidth={1.5} aria-hidden="true" />
        {count > 0 && (
          <span
            aria-hidden="true"
            className="absolute -top-1.5 -right-1.5 grid h-4 min-w-4 place-items-center rounded-full bg-warn px-1 text-[10.5px] leading-none font-semibold text-bg"
          >
            {count}
          </span>
        )}
      </Button>
      {open && (
        <div
          role="dialog"
          aria-label="Notifications"
          className={cn(menuPanelClass, "absolute top-[calc(100%+6px)] right-0 z-50 w-[380px] p-0 text-t1",
            // Small screen: the bell is not at the edge (the Account menu follows it),
            // the panel takes the screen width, 8 px on each side.
            "max-[720px]:fixed max-[720px]:inset-x-2 max-[720px]:top-12 max-[720px]:w-auto")}
        >
          <p ref={heading} tabIndex={-1} className="m-0 border-b border-line px-3.5 py-2.5 text-[13px] font-semibold outline-none">Notifications</p>
          {notices.length === 0 ? (
            <p className="m-0 px-3.5 py-4 text-[13px] text-t2">Nothing to report.</p>
          ) : (
            <ul className="m-0 max-h-[min(560px,calc(100vh-80px))] list-none overflow-auto p-0">
              {notices.map((n) => (
                <Item key={n.key} n={n} onLeave={() => setOpen(false)} onDismissInfo={dismiss} />
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  );
}
