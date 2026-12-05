import { Check, Copy } from "lucide-react";
import { useCopy } from "../../useCopy";
import { Button, cn } from "../../ui";

// "Copy SQL": copies the given text, says whether it worked or why not.
type Props = { sql: string; label?: string; disabled?: boolean; disabledReason?: string; title?: string; variant?: "secondary" | "ghost" };

export default function CopySql({ sql, label = "Copy SQL", disabled, disabledReason, title, variant }: Props) {
  const { state, copy } = useCopy({ resetMs: 3000 });
  const Icon = state === "ok" ? Check : Copy;

  return (
    <span className="inline-flex items-center gap-2">
      <Button size="sm" variant={variant} disabled={disabled} title={title} copied={state === "ok"} onClick={() => void copy(sql)}>
        <Icon size={14} aria-hidden="true" />
        {label}
      </Button>
      <span role="status" className={cn("text-[12px]", state === "fail" ? "text-err-text" : "text-t2")}>
        {disabled && disabledReason ? disabledReason : state === "ok" ? "Copied." : state === "fail" ? "Copy failed. Select the text and copy it by hand." : ""}
      </span>
    </span>
  );
}
