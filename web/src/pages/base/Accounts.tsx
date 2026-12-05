import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import type { FormEvent, KeyboardEvent } from "react";
import { Check, Ellipsis, Plus, Trash2, TriangleAlert } from "lucide-react";
import { Link, useParams } from "react-router";
import { publishAccountCount } from "../../layout/accountCount";
import { api, ApiError } from "../../api";
import type { Account, AccountsResponse, AccountWarning } from "../../api-types";
import AccountPanel, { ErrorLine, PRESET_LABEL, accountsPath, shownError, type ShownError } from "./AccountPanel";
import { BasePage } from "./BasePage";
import { Button, Dialog, Input, Pill, Table, Td, Th, buttonClass, cn, menuItemClass, menuPanelClass } from "../../ui";

// camelCase names: prose, not class constants (the legacy-class guard reads UPPER_CASE
// constants as class lists, and words like "account" or "run" are legacy classes).
export const functionsNote =
  "When an account is created or changed, Basalith removes everyone's privilege to call these functions; an indirect call by another account (view, default value, policy) may then fail.";

const HELP = "mt-1.5 mb-0 text-[12px] text-t2";

const unsafeReason = "Changed outside the console in a way Basalith does not repair: only deletion is possible.";
const deletingReason = "Deletion interrupted: run it again with \"Delete\".";
const loginRemovedReason =
  "Login removed by hand: editing the account or regenerating its password would reopen it. Delete the account, then create it again to reopen it.";

// Reason why only "Delete" is allowed, or null.
function onlyDelete(a: Account): string | null {
  if (a.deleting) return deletingReason;
  if (a.unsafe) return unsafeReason;
  if (a.loginRemoved) return loginRemovedReason;
  return null;
}

function scope(a: Account): string {
  if (a.deleting) return "—";
  if (a.allTables) return "all tables";
  return `${a.tables.length} ${a.tables.length === 1 ? "table" : "tables"}`;
}

type Action = "edit" | "reset" | "delete";

// ⋯ menu placed in <body> (never clipped by the list scroll): fixed position,
// computed from the button (--menu-top, --menu-left, set through the CSSOM).
const MENU = cn(menuPanelClass, "fixed top-[var(--menu-top,0px)] left-[var(--menu-left,0px)] z-50 flex min-w-[220px] flex-col text-left");
// Inactive entry (aria-disabled: it stays readable by keyboard, with its reason;
// t3 and not t4, to keep a 4.5:1 contrast).
const ITEM_OFF = "aria-disabled:cursor-not-allowed aria-disabled:text-t3 aria-disabled:hover:bg-transparent aria-disabled:focus-visible:bg-transparent";

// ⋯ menu of an account: a button that opens a list of actions, by keyboard
// (Enter, Space, arrows, Home, End, Escape) as well as by mouse.
// The list is placed in <body>, fixed under the button (above it when there is
// no room): scrolling the accounts list never clips it.
// It closes if the page scrolls or resizes.
// `locked`: a panel is open (it may show a password that another action would
// make disappear); the button is disabled.
// `reasonId`: the reason written in the row, when only "Delete" is allowed.
function RowMenu({ account, onPick, locked, reasonId }: {
  account: Account;
  onPick: (a: Action, opener: HTMLElement | null) => void;
  locked: boolean;
  reasonId?: string;
}) {
  const uid = useId();
  const [open, setOpen] = useState<false | "first" | "last">(false);
  const btn = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const blocked = !!onlyDelete(account);
  const label = `Actions for account ${account.name}`;

  const items = () => [...(menu.current?.querySelectorAll<HTMLElement>("[role=menuitem]") ?? [])];

  // Position before display: under the button, right-aligned; above it
  // when there is no room below and more room above.
  useLayoutEffect(() => {
    const m = menu.current;
    const b = btn.current;
    if (!open || !m || !b) return;
    const r = b.getBoundingClientRect();
    const gap = 6;
    const h = m.offsetHeight;
    const up = r.bottom + gap + h > window.innerHeight && r.top > window.innerHeight - r.bottom;
    m.style.setProperty("--menu-top", `${Math.max(gap, up ? r.top - gap - h : r.bottom + gap)}px`);
    m.style.setProperty("--menu-left", `${Math.max(gap, r.right - m.offsetWidth)}px`);
    m.dataset.place = up ? "up" : "down";
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const list = items();
    (open === "last" ? list[list.length - 1] : list[0])?.focus({ preventScroll: true });
    const away = (e: MouseEvent) => {
      const t = e.target as Node;
      if (!btn.current?.contains(t) && !menu.current?.contains(t)) setOpen(false);
    };
    const shut = () => setOpen(false);
    document.addEventListener("mousedown", away);
    window.addEventListener("scroll", shut, true);
    window.addEventListener("resize", shut);
    return () => {
      document.removeEventListener("mousedown", away);
      window.removeEventListener("scroll", shut, true);
      window.removeEventListener("resize", shut);
    };
  }, [open]);

  const close = () => {
    setOpen(false);
    btn.current?.focus();
  };

  const onMenuKey = (e: KeyboardEvent) => {
    const list = items();
    const i = list.indexOf(document.activeElement as HTMLElement);
    const go = (n: number) => list[(n + list.length) % list.length]?.focus();
    if (e.key === "ArrowDown") go(i + 1);
    else if (e.key === "ArrowUp") go(i - 1);
    else if (e.key === "Home") go(0);
    else if (e.key === "End") go(list.length - 1);
    // Tab also gives focus back to the button: the list is at the end of <body>.
    else if (e.key === "Escape" || e.key === "Tab") close();
    else return;
    e.preventDefault();
    e.stopPropagation();
  };

  const pick = (a: Action, disabled: boolean) => {
    if (disabled) return;
    setOpen(false);
    onPick(a, btn.current);
  };

  const entries: { a: Action; text: string; disabled: boolean }[] = [
    { a: "edit", text: "Edit", disabled: blocked },
    { a: "reset", text: "Regenerate password", disabled: blocked },
    { a: "delete", text: "Delete", disabled: false },
  ];

  return (
    <>
      <Button
        ref={btn}
        variant="ghost"
        size="sm"
        icon
        aria-label={label}
        title="Actions"
        aria-haspopup="menu"
        aria-expanded={!!open}
        aria-controls={open ? `${uid}-m` : undefined}
        disabled={locked}
        onClick={() => setOpen((o) => (o ? false : "first"))}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown" || e.key === "ArrowUp") {
            e.preventDefault();
            setOpen(e.key === "ArrowDown" ? "first" : "last");
          }
        }}
      >
        <Ellipsis size={16} aria-hidden="true" />
      </Button>
      {open && createPortal(
        <div ref={menu} id={`${uid}-m`} className={MENU} role="menu" aria-label={label} onKeyDown={onMenuKey}>
          {entries.map(({ a, text, disabled }) => (
            <button
              key={a}
              type="button"
              role="menuitem"
              tabIndex={-1}
              className={cn(menuItemClass({ danger: a === "delete" }), ITEM_OFF)}
              aria-disabled={disabled || undefined}
              aria-describedby={disabled ? reasonId : undefined}
              onClick={() => pick(a, disabled)}
            >
              {text}
            </button>
          ))}
        </div>,
        document.body,
      )}
    </>
  );
}

// Deleting an account: confirmed by the full role (<database>.<name>), like
// deleting a database. The API checks the short name: the page sends it once
// the full role is retyped.
function DeleteAccountDialog({ base, account, onDeleted, onChanged, onClose }: {
  base: string;
  account: Account;
  onDeleted: () => void;
  onChanged: () => void;
  onClose: () => void;
}) {
  const uid = useId();
  const sending = useRef(false);
  const input = useRef<HTMLInputElement>(null);
  // After showModal (Dialog's effect, which runs before this one): the field
  // takes focus, like the old autoFocus that showModal respected.
  useEffect(() => {
    input.current?.focus();
  }, []);
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ShownError | null>(null);
  const exact = typed === account.role;

  async function submit(e?: FormEvent) {
    e?.preventDefault();
    if (!exact || sending.current) return;
    sending.current = true;
    setBusy(true);
    setError(null);
    try {
      await api.del(`${accountsPath(base)}/${encodeURIComponent(account.name)}`, { confirm: account.name });
      onDeleted();
    } catch (err) {
      sending.current = false;
      setBusy(false);
      setError(shownError(err));
      onChanged();
    }
  }

  const close = () => {
    if (!sending.current) onClose();
  };
  const hint = exact ? "Exact name: deletion is possible." : typed ? "That is not the exact name yet." : "The button turns on when the name is exact.";

  return (
    <Dialog
      open
      onClose={close}
      closeDisabled={busy}
      tone="danger"
      icon={<Trash2 size={18} strokeWidth={1.6} />}
      title={<>Delete the account <code className="font-mono break-all">{account.role}</code>?</>}
      description="Its open connections are cut, its privileges removed, then the role disappears. The application and the other accounts stay connected."
      footer={
        <>
          <Button onClick={close} disabled={busy}>Cancel</Button>
          <Button type="submit" form={`${uid}-f`} variant="danger-solid" disabled={!exact || busy}>Delete account</Button>
        </>
      }
    >
      <form id={`${uid}-f`} className="flex flex-col gap-4" onSubmit={(e) => void submit(e)}>
        <div>
          <label className="block leading-7 text-t2" htmlFor={`${uid}-i`}>
            To confirm, type <code className="font-mono text-t1">{account.role}</code> below
          </label>
          <Input
            ref={input}
            id={`${uid}-i`}
            size="lg"
            frameClassName="mt-1.5"
            className="font-mono placeholder:font-sans"
            aria-label={`To confirm, type ${account.role} below`}
            aria-describedby={`${uid}-h`}
            placeholder={account.role}
            autoComplete="off"
            autoCapitalize="off"
            spellCheck={false}
            value={typed}
            onChange={(e) => setTyped(e.target.value)}
          />
          <p
            id={`${uid}-h`}
            aria-live="polite"
            className={cn("mt-2 mb-0 flex min-h-[18px] items-center gap-1.5 text-[12px]", exact ? "text-err-text" : "text-t3")}
          >
            {exact && <Check size={14} strokeWidth={1.6} aria-hidden />}
            {hint}
          </p>
        </div>
        {error && <ErrorLine error={error} onRetry={() => void submit()} className="mb-0" />}
      </form>
    </Dialog>
  );
}

function Warnings({ warnings, onRestrict, busy, error, onRetry }: {
  warnings: AccountWarning[];
  onRestrict: (w: AccountWarning) => void;
  busy: boolean;
  error: ShownError | null;
  onRetry: () => void;
}) {
  return (
    // Warnings: flat tint (soft background, no border), like the warn Callout of the board.
    <section className="mb-4 rounded-md bg-warn-soft px-4 py-3.5" aria-labelledby="acc-warns-h">
      <h2 id="acc-warns-h" className="mt-0 mb-2 flex items-center gap-2 text-[14px] font-medium text-warn">
        <TriangleAlert size={16} strokeWidth={1.7} aria-hidden="true" />
        Warnings
      </h2>
      <ul className="m-0 grid list-none gap-2 p-0" aria-label="Warnings">
        {warnings.map((w) => (
          <li key={`${w.kind} ${w.object}`} className="flex items-start justify-between gap-3 border-t border-line py-2 first:border-t-0 max-[720px]:flex-col">
            <p className="m-0 text-t1 [overflow-wrap:anywhere]">{w.text}</p>
            {w.restrictable && (
              <Button size="sm" disabled={busy} onClick={() => onRestrict(w)}>Restrict</Button>
            )}
          </li>
        ))}
      </ul>
      <p className={cn(HELP, "mt-2.5")}>{functionsNote}</p>
      {error && <ErrorLine error={error} onRetry={onRetry} className="mt-3 mb-0" />}
    </section>
  );
}

type Panel = { mode: "create" } | { mode: "edit" | "reset"; account: Account };

// List cells: vertically centered; the last column tight on the right.
const MID = "align-middle";
const ACT = "w-[1%] text-right whitespace-nowrap";
const NAME = "flex flex-wrap items-baseline gap-x-2 gap-y-1";

// No useBase here: it polls every 15 s, and this page does not poll
// (one read on open, one after each action).
function AccountsView({ name }: { name: string }) {
  const [data, setData] = useState<AccountsResponse | null>(null);
  const [loadError, setLoadError] = useState<ShownError | null>(null);
  const [notFound, setNotFound] = useState(false);
  const [panel, setPanel] = useState<Panel | null>(null);
  const [secret, setSecret] = useState(false);
  const newButton = useRef<HTMLButtonElement>(null);
  const [deleting, setDeleting] = useState<Account | null>(null);
  const [restrictError, setRestrictError] = useState<ShownError | null>(null);
  const [restricting, setRestricting] = useState(false);
  const lastRestrict = useRef<AccountWarning | null>(null);
  const restrictSending = useRef(false);
  const opener = useRef<HTMLElement | null>(null);
  const seq = useRef(0);

  // Only the last read started counts.
  const read = useCallback((signal?: AbortSignal) => {
    const n = ++seq.current;
    return api.get<AccountsResponse>(accountsPath(name), { signal }).then(
      (r) => {
        if (n !== seq.current) return;
        setData(r);
        publishAccountCount(name, r.accounts.length);
        setLoadError(null);
      },
      (e: unknown) => {
        if (signal?.aborted || n !== seq.current) return;
        if (e instanceof ApiError && e.status === 404 && e.code === "project_not_found") setNotFound(true);
        else setLoadError(shownError(e));
      },
    );
  }, [name]);

  useEffect(() => {
    const ctl = new AbortController();
    void read(ctl.signal);
    return () => ctl.abort();
  }, [read]);

  const reread = useCallback(() => void read(), [read]);

  // Panel or dialog closed: focus goes back to what opened them.
  useEffect(() => {
    if (panel || deleting) return;
    if (opener.current?.isConnected) opener.current.focus();
    opener.current = null;
  }, [panel, deleting]);

  function onPick(a: Action, from: HTMLElement | null, account: Account) {
    opener.current = from;
    if (a === "delete") setDeleting(account);
    else setPanel({ mode: a, account });
  }

  async function restrict(w: AccountWarning) {
    if (restrictSending.current) return;
    restrictSending.current = true;
    lastRestrict.current = w;
    setRestricting(true);
    setRestrictError(null);
    try {
      await api.post(`${accountsPath(name)}/restrict`, { kind: w.kind, object: w.object });
    } catch (e) {
      setRestrictError(shownError(e));
    } finally {
      restrictSending.current = false;
      setRestricting(false);
      void read();
    }
  }

  const page = { project: null, server: null, notFound, error: null, pause: () => {} };
  const enc = encodeURIComponent(name);
  return (
    <BasePage
      name={name}
      title="Accounts"
      base={page}
      actions={
        <Button
          ref={newButton}
          variant="primary"
          disabled={!data || !!panel}
          onClick={(e) => {
            opener.current = e.currentTarget;
            setPanel({ mode: "create" });
          }}
        >
          <Plus size={16} aria-hidden="true" />
          New account
        </Button>
      }
    >
      <p className="-mt-3 mb-[18px] text-t2">Restricted Postgres accounts, for a tool, a backup or a person. Their privileges are read again from Postgres each time the page is shown.</p>
      {loadError && <ErrorLine error={loadError} onRetry={reread} />}
      {!data && !loadError && <p className="m-0 text-t2">Loading…</p>}
      {data && data.warnings.length > 0 && (
        <Warnings
          warnings={data.warnings}
          busy={restricting}
          error={restrictError}
          onRestrict={(w) => void restrict(w)}
          onRetry={() => lastRestrict.current && void restrict(lastRestrict.current)}
        />
      )}
      {data && (
        <div className="mt-2 overflow-x-auto rounded-md border border-line-2 bg-surface">
          <Table aria-label="Accounts" className="min-w-[640px]">
            <thead>
              <tr>
                <Th>Name</Th>
                <Th>Role</Th>
                <Th>Scope</Th>
                <Th numeric>Limit</Th>
                <Th numeric>Open connections</Th>
                <Th className={ACT}><span className="sr-only">Actions</span></Th>
              </tr>
            </thead>
            <tbody>
              <tr>
                <Td className={MID}><span className={NAME}><b className="font-medium [overflow-wrap:anywhere]">{data.owner.role}</b></span></Td>
                <Td className={MID}>owner, all privileges</Td>
                <Td className={MID}>all tables</Td>
                <Td numeric className={MID}>—</Td>
                <Td numeric className={MID}>—</Td>
                <Td className={cn(MID, ACT)}>
                  {secret ? (
                    // Leaving the page would lose the password shown in the panel.
                    <span className="inline-flex flex-col items-end gap-0.5 whitespace-normal">
                      <span className="text-t2">Password in Settings</span>
                      <span className="text-[12px] text-t2">Close the credentials panel first.</span>
                    </span>
                  ) : (
                    <Link to={`/projects/${enc}/settings`} className={buttonClass({ variant: "ghost", size: "sm" })}>Password in Settings</Link>
                  )}
                </Td>
              </tr>
              {data.accounts.map((a) => {
                const why = onlyDelete(a);
                // Unsafe comes first: its reason is the one written.
                const closed = a.loginRemoved && !a.unsafe && !a.deleting;
                return (
                  <tr key={a.name}>
                    <Td className={MID}>
                      <span className={NAME}><b className="font-medium [overflow-wrap:anywhere]">{a.name}</b><code className="font-mono text-[12px] text-t2 [overflow-wrap:anywhere]">{a.role}</code></span>
                      {(a.modified || a.deleting || closed) && (
                        <span className="mt-1.5 flex flex-wrap gap-1.5">
                          {closed && <Pill tone="warn">Login removed by hand</Pill>}
                          {a.modified && !closed && !a.deleting && <Pill tone="warn">Changed outside the console</Pill>}
                          {a.deleting && <Pill tone="err">Deletion in progress</Pill>}
                        </span>
                      )}
                      {why && <p id={`acc-why-${a.name}`} className={cn(HELP, "max-w-[46ch]")}>{why}</p>}
                    </Td>
                    <Td className={MID}>{a.preset ? PRESET_LABEL[a.preset] : "—"}</Td>
                    <Td className={MID}>{scope(a)}</Td>
                    <Td numeric className={MID}>{a.connLimit}</Td>
                    <Td numeric className={MID}>{a.openConnections}</Td>
                    <Td className={cn(MID, ACT)}><RowMenu account={a} locked={!!panel} reasonId={why ? `acc-why-${a.name}` : undefined} onPick={(act, from) => onPick(act, from, a)} /></Td>
                  </tr>
                );
              })}
            </tbody>
          </Table>
        </div>
      )}
      {data && data.accounts.length === 0 && <p className={HELP}>No other account yet.</p>}
      {data && data.warnings.length === 0 && <p className={cn(HELP, "mt-3")}>{functionsNote}</p>}
      {panel && data && (
        <AccountPanel
          key={panel.mode === "create" ? "create" : `${panel.mode} ${panel.account.name}`}
          base={name}
          tables={data.tables}
          mode={panel.mode}
          account={panel.mode === "create" ? undefined : panel.account}
          onChanged={reread}
          onSecret={setSecret}
          onClose={() => setPanel(null)}
        />
      )}
      {deleting && (
        <DeleteAccountDialog
          base={name}
          account={deleting}
          onChanged={reread}
          onDeleted={() => {
            // The account row is about to disappear: focus goes to "New account".
            opener.current = newButton.current;
            setDeleting(null);
            reread();
          }}
          onClose={() => setDeleting(null)}
        />
      )}
    </BasePage>
  );
}

// key={name}: changing database remounts the page.
export default function Accounts() {
  const { name } = useParams();
  if (!name) return null;
  return <AccountsView key={name} name={name} />;
}
