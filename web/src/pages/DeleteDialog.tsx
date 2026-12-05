import { useEffect, useId, useRef, useState } from "react";
import type { FormEvent } from "react";
import { Check, Copy, Trash2, X } from "lucide-react";
import { api, ApiError } from "../api";
import { formatSize } from "../format";
import { Button, Checkbox, Dialog, Input, PageError, cn } from "../ui";
import { useCopy } from "../useCopy";

type Stats = { tables: number; sizeBytes: number; tablesUnknown?: boolean };

type Props = {
  name: string;
  onClose: () => void;
  // warning: the database is deleted, but not its backups.
  onDeleted: (warning?: string) => void;
  // Present only if the project has backups; folder and duration come from the console.
  backups?: { dir: string; days: number } | null;
  // True while the DELETE is in flight, false if it fails.
  onSending?: (sending: boolean) => void;
  // What the database contains (Settings knows it); absent: generic line.
  stats?: Stats | null;
};

// First line of "what will be lost".
function baseLine(stats: Stats | null | undefined): string {
  if (!stats || stats.tablesUnknown) return "The database and all its data";
  const size = formatSize(stats.sizeBytes);
  if (stats.tables === 0) return `The database and its ${size} of data`;
  if (stats.tables === 1) return `The database, 1 table and ${size} of data`;
  return `The database, its ${stats.tables} tables and ${size} of data`;
}

export default function DeleteDialog({ name, onClose, onDeleted, onSending, backups, stats }: Props) {
  const sending = useRef(false);
  const mounted = useRef(true);
  const formId = useId();
  const [typed, setTyped] = useState("");
  const [keep, setKeep] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const { state: copied, copy } = useCopy({ resetMs: 1500 });
  const exact = typed === name;

  // The window (ui/Dialog) opens on mount and gives the focus back to the
  // opener when the parent unmounts it.
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  // Esc, the cross or Cancel: nothing closes during the DELETE.
  function close() {
    if (!sending.current) onClose();
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (typed !== name || sending.current) return;
    sending.current = true;
    onSending?.(true);
    setBusy(true);
    setError(null);
    let res: { warning?: string } | undefined;
    try {
      res = await api.del<{ warning?: string } | undefined>(
        `/api/v1/projects/${encodeURIComponent(name)}`,
        backups ? { confirm: typed, keepBackups: keep } : { confirm: typed },
      );
    } catch (err) {
      sending.current = false;
      onSending?.(false);
      if (!mounted.current) return;
      setBusy(false);
      setError(err instanceof ApiError ? err.message : "Unexpected error.");
      return;
    }
    // Even if the dialog was unmounted in the meantime: the database is
    // deleted, its page must be left.
    onDeleted(typeof res?.warning === "string" ? res.warning : undefined);
  }

  const hint = exact
    ? "Exact name: deletion is possible."
    : typed
      ? "Not the exact name yet."
      : "The button is enabled once the name matches.";

  return (
    <Dialog
      open
      onClose={close}
      closeDisabled={busy}
      tone="danger"
      icon={<Trash2 size={18} strokeWidth={1.6} />}
      title={<>Delete <code className="font-mono break-all">{name}</code>?</>}
      description="This is permanent. Nothing can be restored from the console."
      footer={
        <>
          <Button onClick={close} disabled={busy}>Cancel</Button>
          <Button type="submit" form={formId} variant="danger-solid" disabled={!exact || busy}>
            {busy ? "Deleting…" : "Delete the database"}
          </Button>
        </>
      }
    >
      <form id={formId} className="flex flex-col gap-4" onSubmit={(e) => void submit(e)}>
        <ul aria-label="What will be lost" className="m-0 flex list-none flex-col gap-1.5 p-0 text-t2">
          {[baseLine(stats), "Its role and migrations access", "Open connections, cut right away"].map((t) => (
            <li key={t} className="flex items-center gap-2">
              <X size={14} strokeWidth={1.6} aria-hidden className="shrink-0 text-err-text" />
              {t}
            </li>
          ))}
        </ul>
        {backups && (
          <Checkbox
            checked={keep}
            onChange={(e) => setKeep(e.target.checked)}
            label={
              <span>
                {`Keep the backups for ${backups.days} ${backups.days === 1 ? "day" : "days"} `}
                <span className="text-[12px] text-t3 [overflow-wrap:anywhere]">{`in ${backups.dir}/${name}`}</span>
              </span>
            }
          />
        )}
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
            id="del-confirm"
            size="lg"
            frameClassName="mt-1.5"
            className="font-mono placeholder:font-sans"
            aria-label={`To confirm, type ${name} below`}
            aria-describedby="del-hint"
            placeholder={name}
            autoComplete="off"
            autoCapitalize="off"
            spellCheck={false}
            value={typed}
            onChange={(e) => setTyped(e.target.value)}
          />
          <p
            id="del-hint"
            aria-live="polite"
            className={cn("mt-2 mb-0 flex min-h-[18px] items-center gap-1.5 text-[12px]", exact ? "text-err-text" : "text-t3")}
          >
            {exact && <Check size={14} strokeWidth={1.6} aria-hidden />}
            {hint}
          </p>
        </div>
        {error && <PageError>{error}</PageError>}
      </form>
    </Dialog>
  );
}
