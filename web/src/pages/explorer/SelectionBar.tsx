import { Braces, Copy, Trash2 } from "lucide-react";
import type { CopyState } from "../../useCopy";
import { Button, Dialog } from "../../ui";

type Props = {
  count: number;
  busy: boolean;
  copied: CopyState;
  onDuplicate: () => void;
  onCopyJSON: () => void;
  onDelete: () => void;
};

// Bar of the selected rows (board: `.selbar`): duplicate (one only), copy as JSON, delete.
// A neutral tint, without a colored outline.
export default function SelectionBar({ count, busy, copied, onDuplicate, onCopyJSON, onDelete }: Props) {
  return (
    <span className="inline-flex h-7 items-center gap-1.5 rounded-sm bg-surface-2 py-0 pr-0.5 pl-2.5 text-[13px] text-t1">
      {`${count} ${count === 1 ? "row selected" : "rows selected"}`}
      {count === 1 && (
        <Button variant="ghost" size="sm" icon className="size-6" aria-label="Duplicate" title="Duplicate" disabled={busy} onClick={onDuplicate}>
          <Copy size={14} aria-hidden="true" />
        </Button>
      )}
      <Button variant="ghost" size="sm" icon className="size-6" aria-label="Copy as JSON" title="Copy as JSON" disabled={busy} onClick={onCopyJSON}>
        <Braces size={14} aria-hidden="true" />
      </Button>
      <Button
        variant="ghost"
        size="sm"
        icon
        className="size-6 text-err-text enabled:hover:bg-err-soft enabled:hover:text-err-text"
        aria-label="Delete"
        title="Delete"
        disabled={busy}
        onClick={onDelete}
      >
        <Trash2 size={14} aria-hidden="true" />
      </Button>
      {copied !== "idle" && (
        <span role="status" className={copied === "ok" ? "pr-2 text-brand" : "pr-2 text-err-text"}>
          {copied === "ok" ? "JSON copied" : "Copy failed"}
        </span>
      )}
    </span>
  );
}

export function ConfirmDelete({ table, count, busy, onConfirm, onClose }: { table: string; count: number; busy: boolean; onConfirm: () => void; onClose: () => void }) {
  return (
    <Dialog
      open
      tone="danger"
      title={`Delete ${count} ${count === 1 ? "row" : "rows"} from ${table}?`}
      closeDisabled={busy}
      onClose={() => {
        if (!busy) onClose();
      }}
      footer={
        <>
          <Button onClick={onClose} disabled={busy}>Cancel</Button>
          <Button variant="danger-solid" onClick={onConfirm} loading={busy}>{busy ? "Deleting…" : "Delete"}</Button>
        </>
      }
    >
      <p className="m-0 text-t2">This cannot be undone.</p>
    </Dialog>
  );
}
