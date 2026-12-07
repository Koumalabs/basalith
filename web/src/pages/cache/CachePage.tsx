import { useCallback, useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from "react";
import { DatabaseZap, Ellipsis, KeyRound, Plug, Plus, Trash2 } from "lucide-react";
import { api, ApiError } from "../../api";
import type { CacheAccess, CacheCredentials, CacheView, CertMode } from "../../api-types";
import { CacheSection } from "../../connect/parts";
import { formatDay, formatInt, formatSize } from "../../format";
import { countOf, publishCacheCount } from "../../layout/cacheCount";
import { useServerInfoValue } from "../../layout/serverInfo";
import { TypedNameConfirm } from "../TypedNameConfirm";
import CommandBlock from "../server/CommandBlock";
import { Button, Callout, Card, CardHeader, Dialog, Dot, Empty, Field, Input, Label, Menu, PageError, Pill, ProgressBar, Sheet, Table, Td, Th, cn } from "../../ui";
import type { MenuEntry } from "../../ui";

type On = Extract<CacheView, { enabled: true }>;

// Same rules as the server (cacheaccess.ValidateName): checked while typing,
// the server checks again.
const NAME_OK = /^[a-z][a-z0-9_-]{0,47}$/;
const RESERVED = /^(default$|basalith)/;
const MODULE_CMD = "sudo basalith module enable cache";
// Above this share of its limit, Valkey evicts keys for good (same threshold as the cache-full alert).
const FULL = 0.95;

const errorText = (e: unknown) => (e instanceof ApiError ? e.message : "Unexpected error.");
const byName = (a: CacheAccess, b: CacheAccess) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0);
// host:port, with brackets around an IPv6 address.
const hostPort = (v: On) => `${v.host.includes(":") ? `[${v.host}]` : v.host}:${v.port}`;
const certMode = (v: On): CertMode => (v.tls === "selfsigned" ? "selfsigned" : "");
const shown = (n: number | null) => (n === null ? "—" : formatInt(n));

function nameError(name: string, taken: string[]): string | undefined {
  if (!name) return undefined;
  if (name.length > 48) return "48 characters at most.";
  if (!NAME_OK.test(name)) return "Lowercase letters, digits, - and _, starting with a letter.";
  if (RESERVED.test(name)) return "default and the names starting with basalith are kept by Valkey.";
  if (taken.includes(name)) return `${name} already exists. To change its password, use New password in its menu.`;
  return undefined;
}

function Metric({ label, children, sub }: { label: string; children: ReactNode; sub?: ReactNode }) {
  return (
    <div className="min-w-0">
      <Label>{label}</Label>
      <p className="mt-1 mb-0 text-[18px] font-semibold tracking-[-.01em] tabular-nums [overflow-wrap:anywhere]">{children}</p>
      {sub}
    </div>
  );
}

const SUB = "mt-0.5 mb-0 text-[12px] text-t3";

// The shared Valkey: memory of its limit, clients, evictions, refused logins.
function ValkeyCard({ v }: { v: On["valkey"] }) {
  const { usedBytes: used, maxBytes: max } = v;
  const bar = used !== null && max !== null && max > 0;
  const full = bar && used / max >= FULL;
  return (
    <Card>
      <CardHeader titleAs="h2" title="Valkey" actions={<span className="text-[12px] text-t3">memory shared by every access</span>} />
      <div className="grid grid-cols-4 gap-5 p-4 max-[900px]:grid-cols-2">
        <Metric label="Memory" sub={bar && <ProgressBar value={used} max={max} tone={full ? "warn" : "neutral"} label="Memory used" className="mt-2" />}>
          {used === null ? "—" : formatSize(used)}
          {used !== null && max !== null && max > 0 && <small className="text-[13px] font-normal tracking-normal text-t3">{` / ${formatSize(max)}`}</small>}
        </Metric>
        <Metric label="Connected clients">{shown(v.clients)}</Metric>
        <Metric label="Evicted keys" sub={<p className={SUB}>since Valkey last started</p>}>{shown(v.evictedKeys)}</Metric>
        <Metric label="Failed logins" sub={<p className={SUB}>last 10 minutes</p>}>{shown(v.authFailures10m)}</Metric>
      </div>
      {full && (
        <p className="m-0 border-t border-line px-4 py-2.5 text-[13px] text-warn">
          The cache is full: Valkey evicts the least recently used keys. An evicted rate limiting counter starts again from zero.
        </p>
      )}
    </Card>
  );
}

// Credentials shown once: after a creation or a new password. They live in
// this component's state only (never in the address, storage or router state).
function SecretSheet({ cred, renewed, mode, fingerprint, onClose }: {
  cred: CacheCredentials;
  renewed: boolean;
  mode: CertMode;
  fingerprint?: string;
  onClose: () => void;
}) {
  const access = cred.name;
  return (
    <Sheet
      open
      wide
      veilCloses={false}
      onClose={onClose}
      title={renewed ? <>New password for <span className="font-mono">{access}</span></> : <>Access <span className="font-mono">{access}</span> created</>}
      footer={
        <>
          <span className="mr-auto text-[13px] text-t2">Basalith keeps only a hash of the password: it cannot show it again.</span>
          <Button variant="primary" onClick={onClose}>I've copied it</Button>
        </>
      }
    >
      {cred.warning && <p className="m-0 rounded-md bg-warn-soft px-3 py-2.5 text-warn [overflow-wrap:anywhere]">{cred.warning}</p>}
      <Callout tone="warn" title="Shown only once">
        Copy <span className="font-mono">REDIS_URL</span> into Vercel now (Settings → Environment Variables), for the environment this access is for.
        {renewed && " Apps still using the old password were disconnected and can no longer log in."}
      </Callout>
      <CacheSection
        cache={{ url: cred.url, keyPrefix: cred.keyPrefix, passwordShown: true, ca: cred.ca }}
        shown
        certMode={mode}
        fingerprint={fingerprint}
      />
    </Sheet>
  );
}

function NewAccessSheet({ taken, onCreated, onClose }: { taken: string[]; onCreated: (c: CacheCredentials) => void; onClose: () => void }) {
  const uid = useId();
  const [name, setName] = useState("");
  const [tried, setTried] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState("");
  const sending = useRef(false);
  const error = !name ? (tried ? "Give the access a name." : undefined) : nameError(name, taken);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setTried(true);
    if (!name || error || sending.current) return;
    sending.current = true;
    setBusy(true);
    setFailed("");
    try {
      const c = await api.post<CacheCredentials>("/api/v1/cache/accesses", { name });
      onCreated(c);
    } catch (err) {
      sending.current = false;
      setBusy(false);
      setFailed(errorText(err));
    }
  }

  return (
    <Sheet
      open
      onClose={onClose}
      closeDisabled={busy}
      busy={busy}
      title="New cache access"
      onSubmit={(e) => void submit(e)}
      footer={
        <>
          <Button onClick={onClose} disabled={busy}>Cancel</Button>
          <Button type="submit" variant="primary" disabled={busy}>{busy ? "Creating…" : "Create access"}</Button>
        </>
      }
    >
      <p className="mt-0 mb-4 text-t2">
        An access is a login of its own on the shared Valkey, with its own keys. Give one to each environment of an app: production, preview, development.
      </p>
      <Field label="Name" htmlFor={`${uid}-n`} hint={!error ? "Lowercase letters, digits, - and _. For example shop-production." : undefined} error={tried || name ? error : undefined}>
        <Input
          id={`${uid}-n`}
          size="lg"
          autoFocus
          className="font-mono placeholder:font-sans"
          placeholder="shop-production"
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          value={name}
          onChange={(e) => {
            setName(e.target.value.trim());
            setFailed("");
          }}
        />
      </Field>
      <div className="mt-5 overflow-hidden rounded-md border border-line-2 text-[13px]">
        <div className="flex border-b border-line">
          <span className="w-[130px] shrink-0 bg-bg-alt px-3 py-[9px] text-t2">Key prefix</span>
          <span className={cn("min-w-0 px-3 py-[9px] font-mono text-[12px] [overflow-wrap:anywhere]", !name && "text-t3")}>{(name || "name") + ":"}</span>
        </div>
        <div className="flex">
          <span className="w-[130px] shrink-0 bg-bg-alt px-3 py-[9px] text-t2">Sees</span>
          <span className="px-3 py-[9px] text-t1">only its own keys; the other accesses never see them</span>
        </div>
      </div>
      <p className="mt-3 mb-0 text-[12px] text-t3">The password is made by Basalith and shown once, on the next screen.</p>
      {failed && <PageError>{failed}</PageError>}
    </Sheet>
  );
}

function ConnectSheet({ view, access, fingerprint, onNewPassword, onClose }: {
  view: On;
  access: string;
  fingerprint?: string;
  onNewPassword: () => void;
  onClose: () => void;
}) {
  return (
    <Sheet
      open
      wide
      onClose={onClose}
      title={<>Connect <span className="font-mono">{access}</span></>}
      footer={
        <span className="mr-auto text-[13px] text-t2">
          Lost the password? <button type="button" className="cursor-pointer rounded-xs border-0 bg-transparent p-0 text-t2 underline decoration-line-3 underline-offset-2 hover:text-t1 hover:decoration-current focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand" onClick={onNewPassword}>Make a new one</button>: apps using the old one are cut.
        </span>
      }
    >
      <p className="mt-0 mb-1 text-t2">Paste into Vercel → Settings → Environment Variables, for the environment of this access only.</p>
      <CacheSection
        cache={{ url: `rediss://${access}:PASSWORD@${hostPort(view)}`, keyPrefix: `${access}:`, passwordShown: false, ca: view.ca }}
        shown={false}
        certMode={certMode(view)}
        fingerprint={fingerprint}
        note={<>PASSWORD: the one shown when the access was created.</>}
      />
    </Sheet>
  );
}

// New password: confirmation, then the credentials. Its error stays here.
function RenewDialog({ name, onClose, onDone }: { name: string; onClose: () => void; onDone: (c: CacheCredentials) => void }) {
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState("");
  const sending = useRef(false);

  async function renew() {
    if (sending.current) return;
    sending.current = true;
    setBusy(true);
    setFailed("");
    try {
      onDone(await api.post<CacheCredentials>(`/api/v1/cache/accesses/${encodeURIComponent(name)}/password`));
    } catch (err) {
      sending.current = false;
      setBusy(false);
      setFailed(errorText(err));
    }
  }

  return (
    <Dialog
      open
      onClose={onClose}
      closeDisabled={busy}
      icon={<KeyRound size={18} strokeWidth={1.6} />}
      title={<>New password for <span className="font-mono">{name}</span>?</>}
      description="The old password stops working at once and the apps using it are disconnected. The keys stay."
      footer={
        <>
          <Button onClick={onClose} disabled={busy}>Cancel</Button>
          <Button variant="primary" disabled={busy} onClick={() => void renew()}>{busy ? "Making…" : "Make a new password"}</Button>
        </>
      }
    >
      {failed && <PageError>{failed}</PageError>}
    </Dialog>
  );
}

// Delete, confirmed by typing the name. Its error (504: keys not all deleted)
// stays in the dialog; the list is read again either way.
// custom: a user with custom rules; only its keys starting with <name>: go.
function DeleteDialog({ name, custom, onClose, onDone }: { name: string; custom: boolean; onClose: () => void; onDone: (deleted: boolean) => void }) {
  const formId = useId();
  const hintId = useId();
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState("");
  const sending = useRef(false);
  const exact = typed === name;

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!exact || sending.current) return;
    sending.current = true;
    setBusy(true);
    setFailed("");
    try {
      await api.del(`/api/v1/cache/accesses/${encodeURIComponent(name)}`, { confirm: typed });
    } catch (err) {
      sending.current = false;
      setBusy(false);
      setFailed(errorText(err));
      onDone(false);
      return;
    }
    onDone(true);
  }

  return (
    <Dialog
      open
      onClose={onClose}
      closeDisabled={busy}
      tone="danger"
      icon={<Trash2 size={18} strokeWidth={1.6} />}
      title={<>Delete the access <span className="font-mono [overflow-wrap:anywhere]">{name}</span>?</>}
      description={`Its connections are cut, its login removed and ${custom ? `its keys starting with ${name}:` : "all its keys"} deleted. The other accesses are not touched.`}
      footer={
        <>
          <Button onClick={onClose} disabled={busy}>Cancel</Button>
          <Button type="submit" form={formId} variant="danger-solid" disabled={!exact || busy}>{busy ? "Deleting…" : "Delete access"}</Button>
        </>
      }
    >
      <form id={formId} className="flex flex-col gap-4" onSubmit={(e) => void submit(e)}>
        <TypedNameConfirm name={name} typed={typed} onTyped={setTyped} action="deletion" hintId={hintId} />
        {failed && <PageError>{failed}</PageError>}
      </form>
    </Dialog>
  );
}

function RetryLine({ text, onRetry, className }: { text: string; onRetry: () => void; className?: string }) {
  return (
    <PageError className={className}>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <span className="[overflow-wrap:anywhere]">{text}</span>
        <Button size="sm" onClick={onRetry}>Retry</Button>
      </div>
    </PageError>
  );
}

function AccessRow({ a, onConnect, onRenew, onDelete }: { a: CacheAccess; onConnect: () => void; onRenew: () => void; onDelete: () => void }) {
  const ok = a.state === "ok";
  const del: MenuEntry = { label: "Delete", icon: Trash2, danger: true, onSelect: onDelete };
  const items: MenuEntry[] = ok
    ? [
        { label: "Connect", icon: Plug, onSelect: onConnect },
        { label: "New password", icon: KeyRound, onSelect: onRenew },
        { separator: true },
        del,
      ]
    : [del];
  return (
    <tr>
      <Td className="align-middle">
        <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <b className="font-mono font-medium [overflow-wrap:anywhere]">{a.name}</b>
          {a.state !== "custom" && <code className="font-mono text-[12px] text-t3">keys {a.name}:*</code>}
          {a.state === "deleting" && <Pill tone="warn">Deletion not finished</Pill>}
          {a.state === "custom" && <Pill tone="mute">Custom rules</Pill>}
        </span>
      </Td>
      <Td className="align-middle">
        <span className="inline-flex items-center gap-2 whitespace-nowrap">
          <Dot tone={a.clients > 0 ? "ok" : "off"} />
          <span className={a.clients > 0 ? "text-t1" : "text-t3"}>{a.clients > 0 ? `${formatInt(a.clients)} ${a.clients === 1 ? "client" : "clients"}` : "none"}</span>
        </span>
      </Td>
      <Td className="align-middle whitespace-nowrap text-t2">{a.createdAt ? formatDay(a.createdAt) : "—"}</Td>
      <Td className="w-[1%] align-middle whitespace-nowrap">
        <span className="flex items-center justify-end gap-1">
          {ok && (
            <Button size="sm" variant="ghost" onClick={onConnect}>
              <Plug size={14} aria-hidden="true" />
              Connect
            </Button>
          )}
          <Menu
            label={`Actions for ${a.name}`}
            align="end"
            trigger={<Ellipsis size={16} aria-hidden="true" />}
            triggerClassName="inline-flex size-7 cursor-pointer items-center justify-center rounded-sm border-0 bg-transparent text-t2 hover:bg-surface-3 hover:text-t1 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand aria-expanded:bg-surface-3 aria-expanded:text-t1"
            items={items}
          />
        </span>
      </Td>
    </tr>
  );
}

// Cache page: the shared Valkey and its accesses, one per app environment.
// Read on open and after each action, never polled.
export default function CachePage() {
  const fingerprint = useServerInfoValue()?.certificate?.fingerprint;
  const [view, setView] = useState<CacheView | null>(null);
  const [loadError, setLoadError] = useState("");
  const [creating, setCreating] = useState(false);
  const [connect, setConnect] = useState<string | null>(null);
  const [renewing, setRenewing] = useState<string | null>(null);
  const [deleting, setDeleting] = useState<string | null>(null);
  const [secret, setSecret] = useState<{ cred: CacheCredentials; renewed: boolean } | null>(null);
  const ctrl = useRef<AbortController | null>(null);
  // A view is on screen: a failed re-read then keeps the sidebar number.
  const hasView = useRef(false);
  // After a creation's credentials or a delete, the focus goes to New access
  // (the deleted row and its menu button are gone).
  const newRef = useRef<HTMLButtonElement>(null);
  const focusNew = useRef(false);
  useEffect(() => {
    if (!focusNew.current || secret || deleting) return;
    focusNew.current = false;
    newRef.current?.focus();
  }, [secret, deleting]);

  const load = useCallback(() => {
    ctrl.current?.abort();
    const c = new AbortController();
    ctrl.current = c;
    api
      .get<CacheView>("/api/v1/cache", { signal: c.signal })
      .then((v) => {
        hasView.current = true;
        setView(v);
        setLoadError("");
        publishCacheCount(countOf(v));
      })
      .catch((e) => {
        if (c.signal.aborted) return;
        setLoadError(errorText(e));
        if (!hasView.current) publishCacheCount(null);
      });
  }, []);

  useEffect(() => {
    load();
    return () => ctrl.current?.abort();
  }, [load]);

  const on = view?.enabled ? view : null;
  const list = on ? [...on.accesses].sort(byName) : [];
  const mode = on ? certMode(on) : "";

  const head = (
    <div data-page-head="" className="mb-[22px] flex flex-wrap items-start justify-between gap-4">
      <div className="min-w-0">
        <h1 className="m-0 text-[22px] font-medium tracking-[-.015em]">Cache</h1>
        <p className="mt-1 mb-0 text-t2">
          {on
            ? <>Valkey on <span className="font-mono text-[12px]">{hostPort(on)}</span>, TLS only. One access per app environment, each with its own keys.</>
            : "Valkey, shared by your apps for caching and rate limiting."}
        </p>
      </div>
      {on && (
        <Button ref={newRef} variant="primary" onClick={() => setCreating(true)}>
          <Plus size={16} aria-hidden="true" />
          New access
        </Button>
      )}
    </div>
  );

  if (!view) {
    return (
      <div>
        {head}
        {loadError ? <RetryLine text={loadError} onRetry={load} /> : <p className="m-0 text-t2">Loading…</p>}
      </div>
    );
  }

  if (!on) {
    return (
      <div>
        {head}
        <Empty
          dotted
          icon={<DatabaseZap size={22} strokeWidth={1.5} />}
          title="The cache module is off"
          description="Turning it on starts Valkey and opens port 6380, over TLS. Then open the port at your hosting provider."
          className="py-10"
        />
        <div className="mx-auto mt-4 max-w-[520px]"><CommandBlock cmd={MODULE_CMD} /></div>
      </div>
    );
  }

  const closeSecret = () => {
    // After a new password, the Sheet gives the focus back to the row's menu button.
    if (!secret?.renewed) focusNew.current = true;
    setSecret(null);
    load();
  };

  return (
    <div>
      {head}
      {loadError && <RetryLine text={`Reading not refreshed: ${loadError}`} onRetry={load} className="mb-4" />}

      <ValkeyCard v={on.valkey} />

      <div className="mt-[26px] mb-2.5 flex items-baseline gap-2.5">
        <h2 className="m-0 text-[14px] font-semibold">Accesses</h2>
        {!on.accessesError && <span className="text-[12px] text-t3">{list.length} · sorted by name</span>}
      </div>

      {on.accessesError ? (
        <RetryLine text={on.accessesError} onRetry={load} />
      ) : list.length === 0 ? (
        <Empty
          icon={<KeyRound size={22} strokeWidth={1.5} />}
          title="No access yet"
          description="Create one per app environment: it gets a REDIS_URL to paste into Vercel."
          actions={<Button variant="primary" onClick={() => setCreating(true)}><Plus size={16} aria-hidden="true" />New access</Button>}
        />
      ) : (
        <div className="overflow-x-auto rounded-md border border-line-2 bg-surface">
          <Table aria-label="Accesses" className="min-w-[640px]">
            <thead>
              <tr>
                <Th>Name</Th>
                <Th>Connected</Th>
                <Th>Created</Th>
                <Th className="w-[1%]"><span className="sr-only">Actions</span></Th>
              </tr>
            </thead>
            <tbody>
              {list.map((a) => (
                <AccessRow
                  key={a.name}
                  a={a}
                  onConnect={() => setConnect(a.name)}
                  onRenew={() => setRenewing(a.name)}
                  onDelete={() => setDeleting(a.name)}
                />
              ))}
            </tbody>
          </Table>
        </div>
      )}
      <p className="mt-3 mb-0 text-[12px] text-t2">
        Each access reads and writes only the keys that start with its name. The memory is shared: once full, Valkey evicts the least recently used keys, whatever the access.
      </p>

      {creating && (
        <NewAccessSheet
          taken={list.map((a) => a.name)}
          onClose={() => setCreating(false)}
          onCreated={(cred) => {
            setCreating(false);
            setSecret({ cred, renewed: false });
          }}
        />
      )}
      {connect && (
        <ConnectSheet
          view={on}
          access={connect}
          fingerprint={fingerprint}
          onClose={() => setConnect(null)}
          onNewPassword={() => {
            setRenewing(connect);
            setConnect(null);
          }}
        />
      )}
      {secret && <SecretSheet {...secret} mode={mode} fingerprint={fingerprint} onClose={closeSecret} />}
      {renewing && (
        <RenewDialog
          key={renewing}
          name={renewing}
          onClose={() => setRenewing(null)}
          onDone={(cred) => {
            setRenewing(null);
            setSecret({ cred, renewed: true });
          }}
        />
      )}
      {deleting && (
        <DeleteDialog
          key={deleting}
          name={deleting}
          custom={list.find((a) => a.name === deleting)?.state === "custom"}
          onClose={() => setDeleting(null)}
          onDone={(deleted) => {
            if (deleted) {
              setDeleting(null);
              focusNew.current = true;
            }
            load();
          }}
        />
      )}
    </div>
  );
}
