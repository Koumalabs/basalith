import { Check, Copy } from "lucide-react";
import { Button, Input, cn } from "../ui";
import { useCopy } from "../useCopy";

// "To confirm, type <name> below" of a destructive dialog: the name as a
// copy button, the field, and a hint that follows the match. The dialog
// enables its action on `typed === name` and keeps its own request.
export function TypedNameConfirm({ name, typed, onTyped, action, inputId, hintId }: {
  name: string;
  typed: string;
  onTyped: (v: string) => void;
  // What the exact name allows: "deletion", "removal".
  action: string;
  inputId?: string;
  hintId: string;
}) {
  const { state: copied, copy } = useCopy({ resetMs: 1500 });
  const exact = typed === name;
  const hint = exact
    ? `Exact name: ${action} is possible.`
    : typed
      ? "Not the exact name yet."
      : "The button is enabled once the name matches.";
  return (
    <div>
      <div className="leading-7 text-t2">
        To confirm, type{" "}
        <Button
          size="sm"
          copied={copied === "ok"}
          className="mx-0.5 max-w-full gap-0.5 pr-1 align-middle font-mono"
          aria-label={`Copy the name ${name}`}
          onClick={() => void copy(name)}
        >
          {name}
          <Copy size={13} strokeWidth={1.6} aria-hidden className={cn("ml-1 shrink-0", copied !== "ok" && "text-t3")} />
          <span aria-hidden className={cn("ml-0.5 font-sans", copied !== "ok" && "text-t3")}>
            {copied === "ok" ? "copied" : copied === "fail" ? "failed" : "copy"}
          </span>
        </Button>{" "}
        below
      </div>
      <span className="sr-only" role="status">
        {copied === "ok" ? "Name copied" : copied === "fail" ? "Can't copy here: type the name by hand." : ""}
      </span>
      <Input
        id={inputId}
        size="lg"
        frameClassName="mt-1.5"
        className="font-mono placeholder:font-sans"
        aria-label={`To confirm, type ${name} below`}
        aria-describedby={hintId}
        placeholder={name}
        autoComplete="off"
        autoCapitalize="off"
        spellCheck={false}
        value={typed}
        onChange={(e) => onTyped(e.target.value)}
      />
      <p
        id={hintId}
        aria-live="polite"
        className={cn("mt-2 mb-0 flex min-h-[18px] items-center gap-1.5 text-[12px]", exact ? "text-err-text" : "text-t3")}
      >
        {exact && <Check size={14} strokeWidth={1.6} aria-hidden />}
        {hint}
      </p>
    </div>
  );
}
