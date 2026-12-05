import { useId, useState } from "react";
import type { PoolSettingsView, PoolUsage, PoolValues } from "../../api-types";
import { Button, Callout, Dialog, Input, cn } from "../../ui";
import { connections, num } from "./num";
import { budgetWith, isBudgetRefusal, refusalOf } from "./settingsBudget";
import { sentence } from "./SettingsOutcome";

// A typed integer, NaN otherwise (empty field, letters, comma).
export function parseCount(s: string): number {
  const t = s.trim();
  return /^\d{1,6}$/.test(t) ? Number(t) : Number.NaN;
}

type Props = {
  view: PoolSettingsView;
  cur: PoolValues;
  usage: PoolUsage;
  busy: boolean;
  onClose: () => void;
  onSubmit: (want: PoolValues) => Promise<void>;
};

// "Change the maximum": a separate dialog (the maximum is never changed with
// the PgBouncer settings). It names the databases that get cut off and asks for
// the public host name, typed exactly, before turning on "Restart Postgres".
export function RestartPanel({ view, cur, usage, busy, onClose, onSubmit }: Props) {
  const maxId = useId();
  const confirmId = useId();
  const [text, setText] = useState(String(cur.maxConnections));
  const [confirm, setConfirm] = useState("");
  const want: PoolValues = { ...cur, maxConnections: parseCount(text) };
  const refusal = refusalOf(cur, want, usage, view);
  const now = budgetWith(cur, usage);
  const next = Number.isInteger(want.maxConnections) ? budgetWith(want, usage) : null;
  const over = next !== null && next.total > next.available;
  const b = view.bounds.maxConnections;
  // Without a host name, there is nothing to type: the dialog points to the
  // command, with no button that would never turn on.
  const noHost = view.host === "";
  const ok = refusal === null && !noHost && confirm === view.host && !busy;
  const bases = usage.bases ?? [];
  // In transaction mode, PgBouncer pauses: the requests wait. In session mode
  // it cannot, and the databases are cut off.
  const held = cur.mode === "transaction";
  const listName = held ? "Databases that wait" : "Databases cut off";

  return (
    <Dialog
      open
      onClose={onClose}
      closeDisabled={busy}
      title="Change the Postgres maximum"
      description={`Today ${connections(cur.maxConnections)}, ${num(now.available)} of them left to accounts.`}
      footer={
        <div className="flex flex-wrap justify-end gap-2 max-sm:w-full max-sm:[&>*]:flex-1">
          <Button variant="ghost" onClick={onClose} disabled={busy}>Cancel</Button>
          {!noHost && <Button variant="danger-solid" disabled={!ok} loading={busy} onClick={() => void onSubmit(want)}>Restart Postgres</Button>}
        </div>
      }
    >
      <div>
        <label htmlFor={maxId} className="mb-1.5 block font-medium">New maximum</label>
        <div className="flex items-center gap-2.5">
          <Input
            id={maxId}
            inputMode="numeric"
            autoComplete="off"
            value={text}
            onChange={(e) => setText(e.target.value)}
            frameClassName="w-[92px]"
            className="text-right tabular-nums"
          />
          <small className="text-[12px] text-t3">before: {num(cur.maxConnections)}, from {num(b.min)} to {num(b.max)}</small>
        </div>
        {next && (
          <p className={cn("mt-1.5 mb-0 text-[12px] tabular-nums", over ? "text-warn" : "text-t3")}>
            {over
              ? `The pools could open ${connections(next.total)}, Postgres would accept ${num(next.available)}.`
              : `The pools could open ${connections(next.total)} out of ${num(next.available)}.`}
          </p>
        )}
        {refusal?.kind === "nothing" && <p className="mt-1.5 mb-0 text-[12px] text-t3">Nothing to change: type a new maximum.</p>}
        {refusal && refusal.kind !== "nothing" && !isBudgetRefusal(refusal) && (
          <p className="mt-1.5 mb-0 text-[12px] text-warn">{sentence(refusal.message)}</p>
        )}
      </div>
      <Callout tone="warn" title={held ? "Postgres restarts: requests wait a few seconds" : "Postgres restarts: all databases are cut off for a few seconds"}>
        <p className="m-0">
          {held
            ? "PgBouncer holds the requests while Postgres restarts: queries in progress finish first, new ones wait, none is refused. If a transaction lasts more than 30 s, nothing is changed and this page names it. Connections made straight to Postgres are cut."
            : "Queries in progress fail and the applications reconnect."}
        </p>
        <p className="mt-1.5 mb-0">{listName}:</p>
        <ul aria-label={listName} className="m-0 mt-1.5 flex list-none flex-wrap gap-1.5 p-0">
          {bases.map((n) => (
            <li key={n} className="rounded-xs bg-surface-3 px-[7px] py-px font-mono text-[12px] text-t1">{n}</li>
          ))}
        </ul>
      </Callout>
      {noHost ? (
        <p className="m-0 text-t2">Server host name unknown: change the maximum with "sudo basalith pool set --max-connections N".</p>
      ) : (
      <div>
        <label htmlFor={confirmId} className="mb-1.5 block font-medium">
          To confirm, type the server host name: <span className="font-mono whitespace-nowrap">{view.host}</span>
        </label>
        <Input
          id={confirmId}
          autoComplete="off"
          spellCheck={false}
          autoCapitalize="off"
          placeholder={view.host}
          value={confirm}
          onChange={(e) => setConfirm(e.target.value)}
        />
      </div>
      )}
    </Dialog>
  );
}
