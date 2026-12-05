import { memo, useState } from "react";
import { FileCode2, Pencil, Trash2 } from "lucide-react";
import { Button, Dialog, Input } from "../../ui";
import type { Saved } from "./workspace";
import { NAME_MAX } from "./workspace";

const oneLine = (s: string) => s.replace(/\s+/g, " ").trim().slice(0, 80);

type Props = {
  saved: Saved[];
  onOpen: (s: Saved) => void;
  onRename: (id: string, name: string) => void;
  onRemove: (id: string) => void;
};

const ICON_BTN =
  "grid size-6 shrink-0 cursor-pointer place-items-center rounded-xs border-0 bg-transparent text-t3 hover:bg-surface-3 hover:text-t1 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-brand";

// Saved queries of the database: open in a new tab, rename, delete.
function SavedList({ saved, onOpen, onRename, onRemove }: Props) {
  const [editing, setEditing] = useState<string | null>(null);
  const [draft, setDraft] = useState("");
  const [removing, setRemoving] = useState<Saved | null>(null);

  if (saved.length === 0) {
    return <p className="m-0 p-3.5 text-[12.5px] text-t3">No saved queries. "Save", in the editor bar, saves the current tab under a name.</p>;
  }
  return (
    <>
      <ul className="m-0 min-h-0 flex-1 list-none overflow-auto p-0 py-1.5">
        {saved.map((s) => (
          <li key={s.id} className="group flex items-center gap-1 pr-2 hover:bg-surface-2">
            {editing === s.id ? (
              <form
                className="flex-1 py-1 pl-2.5"
                onSubmit={(e) => {
                  e.preventDefault();
                  onRename(s.id, draft);
                  setEditing(null);
                }}
              >
                <Input
                  size="sm"
                  autoFocus
                  maxLength={NAME_MAX}
                  aria-label={`New name for ${s.name}`}
                  value={draft}
                  onChange={(e) => setDraft(e.target.value)}
                  onKeyDown={(e) => { if (e.key === "Escape") { e.preventDefault(); setEditing(null); } }}
                  onBlur={() => setEditing(null)}
                />
              </form>
            ) : (
              <>
                <button
                  type="button"
                  title="Open in a new tab"
                  aria-label={`Open ${s.name}, ${oneLine(s.text)}`}
                  onClick={() => onOpen(s)}
                  className="flex min-w-0 flex-1 cursor-pointer items-start gap-[7px] border-0 bg-transparent py-1.5 pl-3.5 text-left text-t2 hover:text-t1 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand"
                >
                  <FileCode2 size={14} aria-hidden="true" className="mt-0.5 shrink-0 text-t3" />
                  <span className="flex min-w-0 flex-col">
                    <span className="truncate text-[12.5px]">{s.name}</span>
                    <span className="truncate font-mono text-[11px] text-t3">{oneLine(s.text)}</span>
                  </span>
                </button>
                <button type="button" aria-label={`Rename ${s.name}`} title="Rename" className={ICON_BTN} onClick={() => { setDraft(s.name); setEditing(s.id); }}>
                  <Pencil size={12} aria-hidden="true" />
                </button>
                <button type="button" aria-label={`Delete ${s.name}`} title="Delete" className={ICON_BTN} onClick={() => setRemoving(s)}>
                  <Trash2 size={12} aria-hidden="true" />
                </button>
              </>
            )}
          </li>
        ))}
      </ul>
      <Dialog
        open={removing !== null}
        onClose={() => setRemoving(null)}
        tone="danger"
        title={removing ? `Delete "${removing.name}"?` : ""}
        description="The query leaves your saved queries. Open tabs keep their text."
        footer={
          <>
            <Button onClick={() => setRemoving(null)}>Cancel</Button>
            <Button
              variant="danger-solid"
              onClick={() => {
                if (removing) onRemove(removing.id);
                setRemoving(null);
              }}
            >
              Delete
            </Button>
          </>
        }
      />
    </>
  );
}

export default memo(SavedList);
