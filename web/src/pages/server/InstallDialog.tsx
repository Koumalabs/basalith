import { Check } from "lucide-react";
import type { UpdateComponent } from "../../api-types";
import { Button, Callout, Dialog } from "../../ui";
import { effects } from "./effects";

// True for every update, whatever changes.
const ALWAYS = [
  "All databases are backed up first.",
  "The server is not restarted.",
  "If the new version does not pass its checks, the previous one is put back.",
];

type Props = {
  version: string;
  from: string;
  components: UpdateComponent[];
  poolMode?: string;
  busy: boolean;
  error: string | null;
  onClose: () => void;
  onInstall: () => void;
};

// What the applications will see, then the install. Nothing to type: nothing is
// lost, and the way back is automatic.
export function InstallDialog({ version, from, components, poolMode, busy, error, onClose, onInstall }: Props) {
  return (
    <Dialog
      open
      onClose={onClose}
      closeDisabled={busy}
      title={`Install Basalith ${version}`}
      description={`This server runs ${from}. What your applications will see:`}
      footer={
        <div className="flex flex-wrap justify-end gap-2 max-sm:w-full max-sm:[&>*]:flex-1">
          <Button variant="ghost" onClick={onClose} disabled={busy}>Cancel</Button>
          <Button variant="primary" loading={busy} onClick={onInstall}>{`Install ${version}`}</Button>
        </div>
      }
    >
      <dl className="m-0 grid grid-cols-[84px_minmax(0,1fr)] gap-x-3 gap-y-2.5 rounded-md bg-bg-alt px-3 py-2.5 max-[480px]:grid-cols-1">
        {effects(components, poolMode).map((e) => (
          <div key={e.name} className="contents max-[480px]:block">
            <dt className="font-medium text-t1">{e.label}</dt>
            <dd className="m-0 text-t2">{e.text}</dd>
          </div>
        ))}
      </dl>
      <ul className="m-0 flex list-none flex-col gap-1.5 p-0">
        {ALWAYS.map((s) => (
          <li key={s} className="flex items-start gap-2 text-t2">
            <Check size={14} strokeWidth={2} aria-hidden="true" className="mt-[3px] shrink-0 text-brand" />
            {s}
          </li>
        ))}
      </ul>
      {error && <Callout tone="err" role="alert">{error}</Callout>}
    </Dialog>
  );
}
