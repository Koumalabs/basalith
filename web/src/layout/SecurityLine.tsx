import { useState } from "react";
import { ChevronRight, ShieldAlert, X } from "lucide-react";
import { Link } from "react-router";
import { Button } from "../ui";
import { day, hideSecurityToday, securityHiddenToday, type Notice } from "./notices";

// The only line left under the header: a Basalith security update
// to install. Dismissed, it comes back the next day (browser
// day); the day is reread on every render, and the dismissal of the open
// page keeps its day, not a boolean: a page left open overnight
// sees the line again the next day. Storage unavailable: the dismissal
// holds for the open page, until the next day as well.
export default function SecurityLine({ notice }: { notice: Notice | undefined }) {
  const [closedOn, setClosedOn] = useState<string | null>(null);
  const now = new Date();
  if (!notice || closedOn === day(now) || securityHiddenToday(now)) return null;
  return (
    <div
      role="status"
      className="flex h-[34px] flex-none items-center gap-2.5 border-b border-line bg-warn-soft px-4 text-[12.5px] text-warn max-[720px]:px-2.5"
    >
      <ShieldAlert size={15} strokeWidth={1.7} aria-hidden="true" className="shrink-0" />
      <b className="min-w-0 truncate font-semibold">{notice.title}</b>
      <Link to={notice.to} className="ml-auto flex shrink-0 items-center gap-1 rounded-sm text-t1 hover:underline">
        See how to install it
        <ChevronRight size={14} strokeWidth={1.7} aria-hidden="true" />
      </Link>
      <Button
        size="sm"
        variant="ghost"
        icon
        aria-label="Hide until tomorrow"
        title="Hide until tomorrow"
        className="shrink-0 text-t3"
        onClick={() => {
          const d = new Date();
          hideSecurityToday(d);
          setClosedOn(day(d));
        }}
      >
        <X size={14} strokeWidth={1.7} aria-hidden="true" />
      </Button>
    </div>
  );
}
