import { Check, Copy } from "lucide-react";
import { useCopy } from "../../useCopy";
import { Button } from "../../ui";

const COPY_LABEL = { idle: "Copy", ok: "Copied", fail: "Copy failed" } as const;

// "Copy" button whose label says whether the copy worked (state
// `data-state="copied"` when it did). With `icon`, a quiet square button:
// the label becomes the accessible name and the tooltip. `label` replaces
// "Copy" when idle ("Copy log").
export default function CopyButton({ text, icon = false, label: idle }: { text: string; icon?: boolean; label?: string }) {
  const { state, copy } = useCopy();
  const label = state === "idle" && idle ? idle : COPY_LABEL[state];
  const copied = state === "ok";
  if (icon) {
    const Icon = copied ? Check : Copy;
    return (
      <Button variant="ghost" size="sm" icon copied={copied} aria-label={label} title={label} onClick={() => void copy(text)}>
        <Icon size={14} strokeWidth={1.7} aria-hidden="true" />
      </Button>
    );
  }
  return <Button copied={copied} onClick={() => void copy(text)}>{label}</Button>;
}
