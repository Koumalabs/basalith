import { useEffect, useRef } from "react";
import type { KeyboardEvent } from "react";
import { ArrowRight } from "lucide-react";
import { Checkbox, cn } from "../../ui";
import { truncatedHint, wantsTextarea } from "./cells";
import type { FkTarget } from "./cells";
import { isNumericType } from "./widths";

export type Editing = { r: number; c: number; value: string | null };

// Cell of the board ("Data grid", .gt td): 32 px, `line` separators.
// Keyboard focus is the green ring, drawn inside (the cell touches its neighbors).
export const CELL =
  "flex min-w-0 items-center border-r border-line px-2.5 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand";

type CellProps = {
  value: string | null;
  type: string;
  name: string;
  fk: FkTarget | null;
  onFollow: (fk: FkTarget, value: string) => void;
  truncated: boolean;
  editable: boolean;
  pending: boolean;
  pos: string;
  tabbable: boolean;
  onFocusCell: () => void;
  onNav: (key: string) => boolean;
  editor: Editing | null;
  onEdit: () => void;
  onDraft: (v: string | null) => void;
  onCommit: (v: string | null) => void;
  onCancel: () => void;
  // Space: opens the row in the panel.
  onOpen: () => void;
};

// Grid cell: value, in-place editing, arrow button of a foreign key.
export default function Cell({ value, type, name, fk, onFollow, truncated, editable, pending, pos, tabbable, onFocusCell, onNav, editor, onEdit, onDraft, onCommit, onCancel, onOpen }: CellProps) {
  const field = useRef<HTMLInputElement & HTMLTextAreaElement>(null);
  const nullBox = useRef<HTMLInputElement>(null);
  useEffect(() => {
    // A NULL value has no active field: focus goes to the NULL checkbox.
    if (editor) (editor.value === null ? nullBox : field).current?.focus();
    // Only when the editor opens.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [editor === null]);

  if (editor) {
    const isNull = editor.value === null;
    const big = wantsTextarea(type, value);
    const keys = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        onCancel();
      } else if (e.key === "Enter" && !(big && e.shiftKey)) {
        e.preventDefault();
        onCommit(editor.value);
      }
    };
    const common = {
      ref: field,
      // Board (.gt td.edit): the value is typed in the cell, with no frame or halo; the cell's
      // neutral rule is enough. For multiline, the overflowing area gets a line-3 border.
      className: cn(
        "min-w-0 flex-1 bg-transparent px-1.5 font-mono text-[12px] text-t1 outline-none disabled:cursor-not-allowed disabled:text-t3",
        big ? "absolute inset-x-0 top-0 z-3 h-[84px] resize-none border border-line-3 bg-surface-2 py-1" : "h-6 border-0 py-0",
      ),
      value: editor.value ?? "",
      disabled: isNull,
      "aria-label": `Value of ${name}`,
      spellCheck: false,
      onKeyDown: keys,
      onChange: (e: { target: { value: string } }) => onDraft(e.target.value),
    };
    return (
      // While editing: above the row, framed by a neutral rule (never a colored stroke).
      <div
        className={cn(CELL, "relative z-1 gap-1.5 overflow-visible bg-surface-2 px-1 ring-1 ring-line-3 ring-inset")}
        role="gridcell"
        data-state="editing"
      >
        {big ? <textarea rows={3} {...common} /> : <input {...common} />}
        <label
          className={cn(
            "flex cursor-pointer items-center gap-1 text-[12px] whitespace-nowrap text-t2",
            // Under the input area (which overflows the cell), to stay clickable.
            big && "absolute inset-x-0 top-[84px] z-3 border border-t-0 border-line-3 bg-surface-2 px-1.5 py-1",
          )}
        >
          <Checkbox
            ref={nullBox}
            checked={isNull}
            onChange={(e) => {
              onDraft(e.target.checked ? null : "");
              if (!e.target.checked) setTimeout(() => field.current?.focus(), 0);
            }}
            onKeyDown={keys}
          />
          NULL
        </label>
      </div>
    );
  }

  // Arrow button: single-column foreign key, full value (a truncated value would find nothing).
  const link = fk?.single && value !== null && !truncated ? fk : null;
  // Value in 12 px mono (board); NULL in t3 italic (t4 does not reach
  // 4.5:1 on the surface); numbers on the right;
  // sent and not yet saved: soft orange background.
  const cls = cn(
    CELL,
    "font-mono text-[12px]",
    link ? "justify-between gap-2" : "block truncate leading-8",
    value === null && "text-t3 italic",
    isNumericType(type) && "text-right tabular-nums",
    pending && "bg-warn-soft",
  );
  const text = value === null ? "NULL" : truncated ? `${value}…` : value;
  return (
    <div
      className={cls}
      role="gridcell"
      aria-busy={pending || undefined}
      data-state={pending ? "dirty" : undefined}
      data-null={value === null ? "true" : undefined}
      data-cell={pos}
      tabIndex={tabbable ? 0 : -1}
      onFocus={onFocusCell}
      onKeyDown={(e) => {
        // Keys of the arrow button: no movement or editing.
        if (e.target !== e.currentTarget) return;
        if (onNav(e.key)) e.preventDefault();
        else if (e.key === " ") {
          e.preventDefault();
          onOpen();
        } else if ((e.key === "Enter" || e.key === "F2") && editable && !truncated) {
          e.preventDefault();
          onEdit();
        }
      }}
      title={truncated ? truncatedHint : pending ? "In progress…" : undefined}
      onDoubleClick={editable && !truncated ? onEdit : undefined}
    >
      {link && value !== null ? (
        <>
          <span className="min-w-0 truncate">{text}</span>
          <button
            type="button"
            className="inline-flex flex-none cursor-pointer rounded-xs border border-line-2 bg-transparent p-[3px] leading-none text-t2 transition-colors hover:bg-surface-3 hover:text-t1"
            tabIndex={tabbable ? 0 : -1}
            aria-label={`Open the linked row in ${link.schema}.${link.table}`}
            title={`Open the linked row in ${link.schema}.${link.table}`}
            onClick={() => onFollow(link, value)}
            onDoubleClick={(e) => e.stopPropagation()}
          >
            <ArrowRight size={13} />
          </button>
        </>
      ) : (
        text
      )}
    </div>
  );
}
