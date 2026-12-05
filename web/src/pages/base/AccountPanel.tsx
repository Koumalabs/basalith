import { useEffect, useId, useRef, useState } from "react";
import type { FormEvent, KeyboardEvent, Ref } from "react";
import { X } from "lucide-react";
import { api, ApiError } from "../../api";
import type {
  Account, AccountCredentials, AccountPreset, AccountSpecInput, AccountTableGrant, AccountTableRef, CreatedAccount, ResetAccountPassword,
} from "../../api-types";
import { Button, Callout, Checkbox, Input, PageError, cn } from "../../ui";
import CopyButton from "./CopyButton";

export const ACCOUNT_NAME_RE = /^[a-z][a-z0-9_]{0,20}$/;

export const PRESET_LABEL: Record<AccountPreset, string> = {
  read: "Read-only",
  write: "Read and write data",
  custom: "Custom",
};

// Short label of the segments; the full label is the accessible name of the radio.
const PRESET_SHORT: Record<AccountPreset, string> = {
  read: "Read-only",
  write: "Read and write",
  custom: "Custom",
};

const PRESETS: { id: AccountPreset; hint: string }[] = [
  { id: "read", hint: "Read all tables and views, including ones created later." },
  { id: "write", hint: "Read, add, edit and delete rows in all tables, never the structure." },
  { id: "custom", hint: "Table by table, four privileges to choose from. A table created later is not included." },
];

type Right = "select" | "insert" | "update" | "delete";
const RIGHTS: { id: Right; label: string }[] = [
  { id: "select", label: "Read" },
  { id: "insert", label: "Add" },
  { id: "update", label: "Edit" },
  { id: "delete", label: "Delete" },
];

export const BUSY_TEXT = "The database is busy: try again in a moment.";

// Error of a request of the Accounts page: the API message (the deletion one
// says the account can no longer connect); database busy: a "Retry" button
// beside it, and a fallback text if the message is empty.
export type ShownError = { text: string; busy: boolean };
export function shownError(e: unknown): ShownError {
  if (e instanceof ApiError && e.code === "account_busy") return { text: e.message || BUSY_TEXT, busy: true };
  return { text: e instanceof ApiError ? e.message : "Unexpected error.", busy: false };
}

export function ErrorLine({ error, onRetry, className }: { error: ShownError; onRetry: () => void; className?: string }) {
  return (
    <PageError className={cn("mb-3.5", className)}>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <span>{error.text}</span>
        {error.busy && <Button size="sm" onClick={onRetry}>Retry</Button>}
      </div>
    </PageError>
  );
}

export const accountsPath = (base: string) => `/api/v1/projects/${encodeURIComponent(base)}/accounts`;

type Rights = Record<Right, boolean>;
const NONE: Rights = { select: false, insert: false, update: false, delete: false };
const key = (t: AccountTableRef) => JSON.stringify([t.schema, t.table]);
const any = (r: Rights | undefined) => !!r && RIGHTS.some(({ id }) => r[id]);

// Tables of the database, plus those of the real privileges that are no longer
// in it, grouped by schema in list order.
function bySchema(tables: AccountTableRef[], extra: AccountTableRef[]): [string, AccountTableRef[]][] {
  const seen = new Set<string>();
  const groups = new Map<string, AccountTableRef[]>();
  for (const t of [...tables, ...extra]) {
    if (seen.has(key(t))) continue;
    seen.add(key(t));
    const g = groups.get(t.schema) ?? [];
    g.push({ schema: t.schema, table: t.table });
    groups.set(t.schema, g);
  }
  return [...groups];
}

const MASK = "••••••••";

// Non-modal side panel, same layout as ui/Sheet (overlay surface, dlg shadow, inset footer).
const PANEL =
  "fixed top-0 right-0 bottom-0 z-40 flex w-[480px] animate-[panel-in_140ms_ease-out] motion-reduce:animate-none max-w-full flex-col border-l border-line-2 bg-overlay text-t1 shadow-dlg outline-none";
const FORM = "flex min-h-0 flex-1 flex-col";
const BODY = "min-h-0 flex-1 overflow-auto";
const ROW = "border-b border-line px-5 py-3.5";
const HELP = "mt-1.5 mb-0 text-[12px] text-t2";
const FIELD = "grid grid-cols-[120px_minmax(0,1fr)] items-center gap-x-3 gap-y-1 max-[520px]:grid-cols-1";
const FLABEL = "text-[12.5px] text-t2";
const FHELP = "col-start-2 m-0 text-[12px] text-t3 max-[520px]:col-start-1";
const ERR = "mx-5 mt-3 mb-0";
const FOOT = "flex flex-none items-center gap-2 border-t border-line bg-bg-alt px-5 py-3";
const CELL = "border-b border-line px-1.5 py-[5px] text-center";

function Secret({ label, value, password, shown, copy }: { label: string; value: string; password: string; shown: boolean; copy: string }) {
  const id = useId();
  const text = shown || !password ? value : value.split(password).join(MASK);
  return (
    <div role="group" aria-labelledby={id} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-2 gap-y-1 border-b border-line px-5 py-3">
      <span id={id} className="col-span-full text-[12px] font-medium text-t2">{label}</span>
      <code className="min-w-0 rounded-sm border border-line-2 bg-bg-alt px-2 py-1.5 font-mono text-[12px] text-t1 [overflow-wrap:anywhere]">{text}</code>
      <CopyButton text={value} label={copy} />
    </div>
  );
}

type Props = {
  base: string;
  tables: AccountTableRef[];
  // create: new account; edit: privileges of `account`; reset: regenerate its password.
  mode: "create" | "edit" | "reset";
  account?: Account;
  // After each request, successful or not: the page reads the list again.
  onChanged: () => void;
  onClose: () => void;
  // True while the panel shows credentials.
  onSecret?: (shown: boolean) => void;
};

// Side panel (same layout as the explorer row panel). The password received
// lives only in this panel's state: no URL, no router state, no storage;
// closing the panel loses it.
export default function AccountPanel({ base, tables, mode, account, onChanged, onClose, onSecret }: Props) {
  const uid = useId();
  const [name, setName] = useState("");
  const [preset, setPreset] = useState<AccountPreset>(() => {
    if (!account) return "read";
    return account.modified || !account.preset ? "custom" : account.preset;
  });
  const [limit, setLimit] = useState(() => String(account?.connLimit ?? 2));
  const [grants, setGrants] = useState<Map<string, Rights>>(() => {
    const m = new Map<string, Rights>();
    for (const g of account?.tables ?? []) m.set(key(g), { select: g.select, insert: g.insert, update: g.update, delete: g.delete });
    return m;
  });
  const [error, setError] = useState<ShownError | null>(null);
  const [busy, setBusy] = useState(false);
  const sending = useRef(false);
  const [creds, setCreds] = useState<{ credentials: AccountCredentials; warning?: string } | null>(null);
  const [shown, setShown] = useState(false);
  const [asking, setAsking] = useState(false);
  const panel = useRef<HTMLElement>(null);
  const closeBtn = useRef<HTMLButtonElement>(null);

  const role = account?.role ?? `${base}.${name || "name"}`;
  const groups = bySchema(tables, account?.tables ?? []);
  const nameOk = mode !== "create" || ACCOUNT_NAME_RE.test(name);
  const limitN = Number(limit);
  const limitOk = /^\d+$/.test(limit) && limitN >= 1 && limitN <= 20;
  const someRight = groups.some(([, ts]) => ts.some((t) => any(grants.get(key(t)))));
  const customOk = preset !== "custom" || someRight;
  const valid = nameOk && limitOk && customOk;

  // Focus on open: the first field, or the action button.
  useEffect(() => {
    panel.current?.querySelector<HTMLElement>("[data-first]")?.focus();
  }, []);
  // Credentials received: the title takes focus. End of the question: the
  // "Close" button takes it back.
  const wasAsking = useRef(false);
  useEffect(() => {
    if (creds && asking) panel.current?.querySelector<HTMLElement>("[data-ask-first]")?.focus();
    else if (creds && wasAsking.current) closeBtn.current?.focus();
    wasAsking.current = asking;
  }, [creds, asking]);
  const credsTitle = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    if (creds) credsTitle.current?.focus();
    onSecret?.(!!creds);
  }, [creds, onSecret]);
  useEffect(() => () => onSecret?.(false), [onSecret]);

  function spec(): AccountSpecInput {
    const out: AccountSpecInput = { preset, connLimit: limitN };
    if (preset === "custom") {
      const list: AccountTableGrant[] = [];
      for (const [, ts] of groups) for (const t of ts) {
        const r = grants.get(key(t));
        if (any(r)) list.push({ ...t, ...r! });
      }
      out.tables = list;
    }
    return out;
  }

  async function run(send: () => Promise<void>) {
    if (sending.current) return;
    sending.current = true;
    setBusy(true);
    setError(null);
    try {
      await send();
    } catch (e) {
      setError(shownError(e));
    } finally {
      sending.current = false;
      setBusy(false);
      onChanged();
    }
  }

  const accountPath = () => `${accountsPath(base)}/${encodeURIComponent(account!.name)}`;

  function submit(e?: FormEvent) {
    e?.preventDefault();
    if (mode === "reset") {
      void run(async () => {
        const r = await api.post<ResetAccountPassword>(`${accountPath()}/reset-password`);
        setCreds({ credentials: r.credentials, warning: r.warning });
      });
      return;
    }
    if (!valid) return;
    if (mode === "create") {
      void run(async () => {
        const r = await api.post<CreatedAccount>(accountsPath(base), { name, ...spec() });
        setCreds({ credentials: r.credentials, warning: r.warning });
      });
    } else {
      void run(async () => {
        await api.put(accountPath(), spec());
        onClose();
      });
    }
  }

  function setRight(t: AccountTableRef, r: Right, on: boolean) {
    setGrants((m) => new Map(m).set(key(t), { ...(m.get(key(t)) ?? NONE), [r]: on }));
  }
  function setColumn(ts: AccountTableRef[], r: Right, on: boolean) {
    setGrants((m) => {
      const n = new Map(m);
      for (const t of ts) n.set(key(t), { ...(m.get(key(t)) ?? NONE), [r]: on });
      return n;
    });
  }

  const tryClose = () => {
    if (busy) return;
    if (creds) setAsking(true);
    else onClose();
  };
  const keys = (e: KeyboardEvent) => {
    if (e.key !== "Escape") return;
    e.preventDefault();
    e.stopPropagation();
    if (asking) setAsking(false);
    else tryClose();
  };

  const head = (title: string, sub: string, ref?: Ref<HTMLHeadingElement>) => (
    <header className="flex flex-none items-start gap-3 border-b border-line px-5 pt-[18px] pb-3.5">
      <div className="min-w-0 flex-1">
        <h2 id={`${uid}-t`} ref={ref} tabIndex={ref ? -1 : undefined} className="m-0 mb-1 text-[15px] font-medium [overflow-wrap:anywhere]">{title}</h2>
        <p className="m-0 text-[12px] text-t2">{sub}</p>
      </div>
      <Button variant="ghost" size="sm" icon aria-label="Close panel" title="Close" onClick={tryClose} disabled={busy}>
        <X size={14} aria-hidden="true" />
      </Button>
    </header>
  );

  if (creds) {
    const c = creds.credentials;
    return (
      <aside ref={panel} className={PANEL} role="dialog" aria-modal="false" aria-labelledby={`${uid}-t`} onKeyDown={keys}>
        <div className={FORM}>
          {head(`Credentials for ${c.role}`, "Shown once only, copy them now.", credsTitle)}
          <div className={BODY}>
            <Callout tone="ok" className="mx-5 mt-3.5">
              {mode !== "reset"
                ? "Account created. The password is shown only here."
                : creds.warning
                  // Cutting the connections failed: do not say it was done.
                  ? "Password regenerated. It is shown only here."
                  : "Password regenerated; the open connections of this account are cut. It is shown only here."}
            </Callout>
            {creds.warning && <Callout tone="warn" role="alert" className="mx-5 mt-3.5">{creds.warning}</Callout>}
            <div className="px-5 pt-3">
              <Button size="sm" onClick={() => setShown((s) => !s)}>
                {shown ? "Hide password" : "Show password"}
              </Button>
            </div>
            <Secret label="Password" value={c.password} password={c.password} shown={shown} copy="Copy password" />
            <Secret label="Application URL" value={c.appUrl} password={c.password} shown={shown} copy="Copy Application URL" />
            <Secret label="pg_dump URL (session)" value={c.sessionUrl} password={c.password} shown={shown} copy="Copy pg_dump URL" />
            <Secret label="pg_dump command" value={c.pgDump} password={c.password} shown={shown} copy="Copy pg_dump command" />
            <p className={cn(HELP, "mt-3 px-5 pb-3.5")}>The Application URL goes through the pooler in transaction mode; pg_dump needs session mode.</p>
          </div>
          <footer className={FOOT}>
            {asking ? (
              <div role="alertdialog" aria-labelledby={`${uid}-ask`} className="flex-1 rounded-md bg-warn-soft p-3">
                <p id={`${uid}-ask`} className="m-0 text-t1">The password will not be shown again. Did you copy it?</p>
                <div className="mt-3 flex items-center gap-2">
                  <Button data-ask-first onClick={() => setAsking(false)}>Go back</Button>
                  <Button variant="primary" onClick={onClose}>Close</Button>
                </div>
              </div>
            ) : (
              <Button ref={closeBtn} className="ml-auto" onClick={() => setAsking(true)}>Close</Button>
            )}
          </footer>
        </div>
      </aside>
    );
  }

  if (mode === "reset") {
    return (
      <aside ref={panel} className={PANEL} role="dialog" aria-modal="false" aria-labelledby={`${uid}-t`} onKeyDown={keys}>
        <form className={FORM} aria-busy={busy || undefined} onSubmit={submit}>
          {head(`Regenerate the password of ${role}`, "A new password replaces the old one.")}
          <div className={BODY}>
            <p className={cn(ROW, "m-0")}>
              The open connections of this account will be cut; the application and the other accounts stay connected.
              The new password is shown only once.
            </p>
          </div>
          {error && <ErrorLine error={error} onRetry={() => submit()} className={ERR} />}
          <footer className={FOOT}>
            <Button onClick={onClose} disabled={busy}>Cancel</Button>
            <Button type="submit" variant="primary" className="ml-auto" data-first disabled={busy}>Regenerate</Button>
          </footer>
        </form>
      </aside>
    );
  }

  const nameInvalid = mode === "create" && name !== "" && !nameOk;
  const chosen = PRESETS.find((p) => p.id === preset)!;
  const tableCount = groups.reduce((n, [, ts]) => n + ts.length, 0);
  const granted = groups.flatMap(([, ts]) => ts.map((t) => grants.get(key(t)))).filter(any);
  const rightCount = granted.reduce((n, r) => n + RIGHTS.filter(({ id }) => r![id]).length, 0);
  return (
    <aside ref={panel} className={PANEL} role="dialog" aria-modal="false" aria-labelledby={`${uid}-t`} onKeyDown={keys}>
      <form className={FORM} aria-busy={busy || undefined} onSubmit={submit}>
        {mode === "create"
          ? head("New account", "A restricted Postgres role that connects through the pooler.")
          : head(`Edit ${role}`, "The privileges are removed then granted again, in a single transaction.")}
        {account?.modified && (
          <Callout tone="info" className="mx-5 mt-3 flex-none">Changed outside the console: the panel starts from the real privileges, as Custom. Saving replaces them.</Callout>
        )}
        {/* Label on the left, field on the right, help under the field. */}
        <div className={cn(BODY, "flex flex-col gap-4 px-5 py-4")}>
          {mode === "create" && (
            <div className={FIELD}>
              <label className={FLABEL} htmlFor={`${uid}-n`}>Account name</label>
              <Input
                id={`${uid}-n`}
                value={name}
                placeholder="backup"
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
                data-first
                // The Postgres role prefix, before the typed name.
                prefix={<span data-testid="role-prefix" className="max-w-40 truncate font-mono text-[12px]">{`${base}.`}</span>}
                aria-invalid={nameInvalid || undefined}
                aria-describedby={`${uid}-nh`}
                onChange={(e) => setName(e.target.value)}
              />
              <p id={`${uid}-nh`} className={FHELP}>Lowercase letters, digits and _, starting with a letter, 21 characters at most.</p>
              {nameInvalid && <p className={cn(FHELP, "text-err-text")}>Invalid name: lowercase letters, digits and _, starting with a letter, 21 characters at most.</p>}
            </div>
          )}
          <div className={FIELD}>
            <p id={`${uid}-r`} className={cn(FLABEL, "m-0")}>Role</p>
            {/* Three segments: the chosen role reads from its background, never a colored stroke. */}
            <div className="flex rounded-sm border border-line-2 bg-bg-alt p-0.5" role="radiogroup" aria-labelledby={`${uid}-r`} aria-describedby={`${uid}-rh`}>
              {PRESETS.map((p) => (
                <label
                  key={p.id}
                  className={cn(
                    "flex h-7 min-w-0 flex-auto cursor-pointer items-center justify-center rounded-xs px-2 text-[12px] whitespace-nowrap text-t2 hover:text-t1",
                    "has-checked:bg-surface-3 has-checked:text-t1",
                    "has-focus-visible:outline-2 has-focus-visible:outline-offset-2 has-focus-visible:outline-brand",
                  )}
                >
                  <input
                    type="radio"
                    className="sr-only"
                    name={`${uid}-preset`}
                    value={p.id}
                    aria-label={PRESET_LABEL[p.id]}
                    checked={preset === p.id}
                    data-first={mode === "edit" && preset === p.id ? true : undefined}
                    onChange={() => setPreset(p.id)}
                  />
                  <span className="truncate" aria-hidden="true">{PRESET_SHORT[p.id]}</span>
                </label>
              ))}
            </div>
            <p id={`${uid}-rh`} className={FHELP}>{chosen.hint}</p>
          </div>
          {preset === "custom" && (
            groups.length === 0 ? (
              <p className={cn(HELP, "mt-0")}>No tables in this database yet.</p>
            ) : (
              <div className="flex flex-col gap-1.5">
                {/* A single table: each schema is a group of rows, its head row ticks the whole column. */}
                <div className="overflow-hidden rounded-sm border border-line">
                  <table className="w-full border-collapse">
                    <thead>
                      <tr className="bg-surface">
                        <th scope="col" className={cn(CELL, "text-left text-[12px] font-normal text-t3")}>Table</th>
                        {RIGHTS.map((r) => <th key={r.id} scope="col" className={cn(CELL, "text-[12px] font-normal text-t3")}>{r.label}</th>)}
                      </tr>
                    </thead>
                    {groups.map(([schema, ts], gi) => (
                      <tbody key={schema} role="group" aria-label={`Schema ${schema}`} className="[&_tr:hover>*]:bg-surface-2">
                        <tr className="bg-surface">
                          <th scope="row" className={cn(CELL, "text-left font-mono text-[12px] font-normal text-t2")}>
                            {schema}<span className="sr-only">: all</span>
                          </th>
                          {RIGHTS.map((r) => {
                            const n = ts.filter((t) => grants.get(key(t))?.[r.id]).length;
                            const all = n === ts.length;
                            const id = `${uid}-g${gi}-${r.id}`;
                            return (
                              <td key={r.id} className={CELL}>
                                <Checkbox
                                  aria-label={`${r.label}: all tables in ${schema}`}
                                  aria-describedby={id}
                                  checked={all}
                                  indeterminate={n > 0 && !all}
                                  onChange={() => setColumn(ts, r.id, !all)}
                                />
                                <span id={id} className="sr-only">{`${n} of ${ts.length} ${ts.length === 1 ? "table" : "tables"}`}</span>
                              </td>
                            );
                          })}
                        </tr>
                        {ts.map((t) => (
                          <tr key={t.table}>
                            <th scope="row" className={cn(CELL, "pl-4 text-left font-mono text-[12px] font-normal [overflow-wrap:anywhere]")}>{t.table}</th>
                            {RIGHTS.map((r) => (
                              <td key={r.id} className={CELL}>
                                <Checkbox
                                  aria-label={`${r.label} ${t.schema}.${t.table}`}
                                  checked={!!grants.get(key(t))?.[r.id]}
                                  onChange={(e) => setRight(t, r.id, e.target.checked)}
                                />
                              </td>
                            ))}
                          </tr>
                        ))}
                      </tbody>
                    ))}
                  </table>
                </div>
                <p className="m-0 text-[12px] text-t3" aria-live="polite">
                  {someRight
                    ? `${granted.length} of ${tableCount} ${tableCount === 1 ? "table" : "tables"} · ${rightCount} ${rightCount === 1 ? "privilege" : "privileges"}`
                    : "Tick at least one privilege on a table."}
                </p>
              </div>
            )
          )}
          <div className={FIELD}>
            <label className={FLABEL} htmlFor={`${uid}-l`}>Connection limit</label>
            <div className="flex items-center gap-2">
              <Input
                id={`${uid}-l`}
                frameClassName="w-16 flex-none"
                type="number"
                min={1}
                max={20}
                step={1}
                inputMode="numeric"
                value={limit}
                aria-invalid={!limitOk || undefined}
                aria-describedby={`${uid}-lh`}
                onChange={(e) => setLimit(e.target.value)}
              />
              <span id={`${uid}-lh`} className="text-[12px] text-t3">open at the same time, from 1 to 20</span>
            </div>
            {!limitOk && <p className={cn(FHELP, "text-err-text")}>Invalid limit: a whole number from 1 to 20.</p>}
          </div>
        </div>
        {error && <ErrorLine error={error} onRetry={() => submit()} className={ERR} />}
        <footer className={FOOT}>
          <Button onClick={onClose} disabled={busy}>Cancel</Button>
          <Button type="submit" variant="primary" className="ml-auto" disabled={!valid || busy}>{mode === "create" ? "Create" : "Save"}</Button>
        </footer>
      </form>
    </aside>
  );
}
