import { useEffect, useId, useRef, useState } from "react";
import { Braces, Database, Ellipsis, Layers, Triangle, Waypoints } from "lucide-react";
import type { LucideIcon } from "lucide-react";
import { api, ApiError } from "../api";
import type { CacheConnection, CertMode, Connection, ServerInfo } from "../api-types";
import NoDomainNotice from "../layout/NoDomainNotice";
import { VERCEL_REGIONS } from "../regions";
import type { Orm } from "../snippets";
import { Button, Callout, Label, PageError, Radio, Sheet, buttonClass, cn } from "../ui";
import { arrowNav, CacheSection, ConnVariables, DirectView, NOTE, OrmGuideView, ServerCertificate, TransactionLimits } from "./parts";
import { connParams } from "./url";

type View = "vars" | "orm" | "direct";

const VIEWS: { id: View; icon: LucideIcon; title: string; sub: string }[] = [
  { id: "vars", icon: Braces, title: "Variables", sub: "DATABASE_URL and DIRECT_URL" },
  { id: "orm", icon: Layers, title: "ORM", sub: "Prisma, Drizzle" },
  { id: "direct", icon: Database, title: "Direct", sub: "parameters and psql" },
];

const ORMS: { id: Orm; icon: LucideIcon; label: string; hint: string }[] = [
  { id: "prisma7", icon: Triangle, label: "Prisma 7", hint: "prisma.config.ts" },
  { id: "prisma6", icon: Triangle, label: "Prisma 6", hint: "schema.prisma" },
  { id: "drizzle", icon: Waypoints, label: "Drizzle", hint: "drizzle.config.ts" },
];

// Tools of the variables view on a self-signed server: each needs its own sslmode.
type Tool = Orm | "other";
const TOOLS: { id: Tool; icon: LucideIcon; label: string; hint: string }[] = [
  ...ORMS,
  { id: "other", icon: Ellipsis, label: "Other", hint: "psql, postgres.js" },
];

const CONFIRM = "The password will not be shown again. Did you copy it?";

// Ways to connect: tab cards; the chosen one reads from its fill
// (surface-3) and its text (t1), never from a stroke or a green icon.
const CARD = cn(
  "group flex min-w-0 cursor-pointer flex-col items-center justify-start rounded-md border border-line-2 bg-surface px-2.5 py-3.5 text-center text-t2 [overflow-wrap:anywhere]",
  "transition-colors duration-100 hover:border-line-3 hover:bg-surface-2 hover:text-t1",
  "aria-selected:border-line-3 aria-selected:bg-surface-3 aria-selected:text-t1 aria-selected:hover:bg-surface-3",
  "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand",
);
// ORM choice: the checked option takes the active surface, no colored stroke.
const RADIO_ROW = cn(
  "flex cursor-pointer items-center gap-2.5 border-b border-line px-3.5 py-[11px] text-t2 last:border-b-0",
  "transition-colors duration-100 hover:bg-surface-2 hover:text-t1 has-checked:bg-surface-3 has-checked:text-t1",
);

// One choice among `options`, as rows (ORM, or tool of the variables).
function ChoiceRows<T extends string>({ id, label, name, options, value, onChange }: {
  id: string;
  label: string;
  name: string;
  options: { id: T; icon: LucideIcon; label: string; hint: string }[];
  value: T;
  onChange: (v: T) => void;
}) {
  return (
    <div className="mb-[22px] grid gap-2">
      <Label id={id}>{label}</Label>
      <div className="overflow-hidden rounded-md border border-line-2" role="radiogroup" aria-labelledby={id}>
        {options.map((o) => (
          <label key={o.id} className={RADIO_ROW}>
            <Radio name={name} value={o.id} checked={value === o.id} onChange={() => onChange(o.id)} />
            <o.icon size={16} strokeWidth={1.6} aria-hidden="true" /> {o.label}
            <small className="ml-auto font-mono text-[12px] text-t3">{o.hint}</small>
          </label>
        ))}
      </div>
    </div>
  );
}

export type SettingsSection = "password" | "cache";

// "Regenerate it in Settings": a button when the panel knows how to lead there.
function SettingsLink({ onSettings, section = "password" }: { onSettings?: (section: SettingsSection) => void; section?: SettingsSection }) {
  if (!onSettings) return <b>Regenerate it in Settings</b>;
  return (
    <button type="button" className={buttonClass({ variant: "link", className: "font-medium text-t1" })} onClick={() => onSettings(section)}>
      Regenerate it in Settings
    </button>
  );
}

export default function ConnectPanel({ name, connection, cache = null, onClose, onSettings }: {
  name: string;
  connection: Connection | null;
  // Cache connection received on its add or regeneration (password in
  // clear, shown once): it replaces the one read with the Postgres URLs.
  cache?: CacheConnection | null;
  onClose: () => void;
  // Closes the panel and leads to a section of the Settings ("Password" or "Cache").
  onSettings?: (section: SettingsSection) => void;
}) {
  const uid = useId();
  // Panel content: the Sheet holds the panel, found from here.
  const bodyRef = useRef<HTMLDivElement>(null);
  const [read, setConn] = useState<Connection | null>(connection);
  const conn = read && cache ? { ...read, cache } : read;
  const [loadError, setLoadError] = useState("");
  const [region, setRegion] = useState("");
  const [certMode, setCertMode] = useState<CertMode>("");
  const [fingerprint, setFingerprint] = useState("");
  const [view, setView] = useState<View>("vars");
  const [orm, setOrm] = useState<Orm>("prisma7");
  // Variables view: "Other" or the ORM (one choice shared with the ORM view).
  const [other, setOther] = useState(false);
  const tool: Tool = other ? "other" : orm;
  function chooseTool(t: Tool) {
    if (t === "other") setOther(true);
    else {
      setOther(false);
      setOrm(t);
    }
  }
  const [shown, setShown] = useState(false);
  const [confirming, setConfirming] = useState(false);

  // Connection received on creation or regeneration: no read.
  const given = connection !== null;
  useEffect(() => {
    const ctl = new AbortController();
    if (!given) {
      api
        .get<Connection>(`/api/v1/projects/${encodeURIComponent(name)}/connection`, { signal: ctl.signal })
        .then(setConn)
        .catch((e) => {
          if ((e as Error)?.name === "AbortError") return;
          setLoadError(e instanceof ApiError ? e.message : "Unexpected error.");
        });
    }
    api
      .get<ServerInfo>("/api/v1/server", { signal: ctl.signal })
      .then((s) => {
        setRegion(s.vercelRegion ?? "");
        setCertMode(s.certificate?.mode ?? "");
        setFingerprint(s.certificate?.fingerprint ?? "");
      })
      .catch(() => { /* optional region advice */ });
    return () => ctl.abort();
  }, [name, given]);

  // The Postgres password, the cache password, or neither, is on screen.
  // A given cache counts even when the URLs could not be read: its password
  // already changed on the server and is only here.
  const pgPw = conn?.passwordShown === true;
  const cachePw = (cache ?? conn?.cache)?.passwordShown === true;
  const withPw = pgPw || cachePw;

  // Control that asked for the close: it takes the focus back if cancelled.
  const closerRef = useRef<Element | null>(null);
  const doneRef = useRef<HTMLButtonElement>(null);

  function requestClose() {
    if (withPw && !confirming) {
      closerRef.current = document.activeElement;
      setConfirming(true);
    }
    else if (!withPw) onClose();
  }

  // Focus on the panel on open, Tab kept inside and focus returned to
  // the opener on close: the Sheet (modal) takes care of it.

  // The confirmation takes the focus on "Not yet", the risk-free choice.
  const cancelRef = useRef<HTMLButtonElement>(null);
  // Cancelled, it returns the focus to the control that asked for it (if it is still
  // there), otherwise to "I've copied it": never to <body>.
  const wasConfirming = useRef(false);
  useEffect(() => {
    if (confirming) cancelRef.current?.focus();
    else if (wasConfirming.current) {
      const closer = closerRef.current;
      const panel = bodyRef.current?.closest<HTMLElement>('[role="dialog"]');
      if (closer instanceof HTMLElement && closer.isConnected && panel?.contains(closer) && closer !== panel) closer.focus();
      else (doneRef.current ?? panel)?.focus();
    }
    wasConfirming.current = confirming;
  }, [confirming]);

  // Escape goes through the Sheet (onClose = requestClose: confirmation if the
  // password is shown). During the confirmation, Escape cancels it: caught at
  // capture, before the Sheet, which sees the event already handled.
  useEffect(() => {
    if (!confirming) return;
    function onKey(e: KeyboardEvent) {
      if (e.key !== "Escape" || e.defaultPrevented) return;
      e.preventDefault();
      setConfirming(false);
    }
    document.addEventListener("keydown", onKey, true);
    return () => document.removeEventListener("keydown", onKey, true);
  }, [confirming]);

  // ⌘K and Ctrl K with the panel open: stopped by the modal Sheet.

  const city = region ? VERCEL_REGIONS[region] : undefined;
  const regionText = region
    ? `Recommended Vercel region: ${region}${city ? ` (${city})` : ""}.`
    : "Pick the Vercel region closest to your server.";

  const title = `Connect ${name} to your project`;

  // A cache just added or regenerated: its section comes into view once the
  // URLs are read (the panel keeps the focus).
  const cacheRef = useRef<HTMLDivElement>(null);
  const toCache = cache !== null && read !== null;
  useEffect(() => {
    if (toCache) cacheRef.current?.scrollIntoView?.({ block: "start" });
  }, [toCache]);

  const shownCache = cache ?? conn?.cache ?? null;

  function cacheBlock(c: CacheConnection) {
    return (
      <div ref={cacheRef}>
        <CacheSection
          cache={c}
          shown={shown}
          certMode={certMode}
          fingerprint={fingerprint}
          note={<>
            <span className="u-pw">PASSWORD</span>: the cache password you received when the cache was added.
            Lost it? <SettingsLink onSettings={onSettings} section="cache" />.
          </>}
        />
      </div>
    );
  }

  function body() {
    if (!conn) {
      return loadError
        ? <PageError>{loadError}</PageError>
        : <p className="m-0 text-t2">Loading…</p>;
    }
    const p = connParams(conn.databaseUrl, conn.directUrl);

    return (
      <>
        <div className="flex flex-wrap items-center gap-2.5 text-t2">
          Account <span className="rounded-sm border border-line-2 bg-surface px-2.5 py-[5px] font-mono text-t1 [overflow-wrap:anywhere]">{name} · owner</span>
          <span className="text-[12px] text-t3">Restricted accounts: the Accounts page of this database</span>
        </div>

        <div className="grid grid-cols-3 gap-2" role="tablist" aria-label="Way to connect">
          {VIEWS.map((v, i) => (
            <button
              key={v.id}
              type="button"
              role="tab"
              id={`${uid}-tab-${v.id}`}
              aria-selected={view === v.id}
              aria-controls={`${uid}-view`}
              tabIndex={view === v.id ? 0 : -1}
              className={CARD}
              onClick={() => setView(v.id)}
              onKeyDown={(e) => arrowNav(e, i, VIEWS.length, (n) => setView(VIEWS[n].id))}
            >
              <span data-icon="" className="flex justify-center text-t3 group-aria-selected:text-t1" aria-hidden="true"><v.icon size={16} strokeWidth={1.6} /></span>
              <b className="mt-1.5 block font-semibold text-t1">{v.title}</b>
              <span className="text-[12px]">{v.sub}</span>
            </button>
          ))}
        </div>

        <div role="tabpanel" id={`${uid}-view`} aria-labelledby={`${uid}-tab-${view}`} className="border-t border-line pt-3.5">
          {view === "vars" && (
            <>
              <Label className="mb-2">Paste into Vercel → Settings → Environment Variables, and into .env locally</Label>
              {certMode === "selfsigned" && (
                <ChoiceRows id={`${uid}-tool`} label="Tool" name={`${uid}-tool`} options={TOOLS} value={tool} onChange={chooseTool} />
              )}
              {/* The show/hide button is in the panel banner. */}
              <ConnVariables connection={conn} shown={shown} certMode={certMode} tool={tool} />
              {!pgPw && (
                <p className={NOTE}>
                  <span className="u-pw">PASSWORD</span>: replace it with the password you received on creation.
                  Lost it? <SettingsLink onSettings={onSettings} />.
                </p>
              )}
              <p className={NOTE}>
                Same server, same port: the database name picks the mode.{" "}
                <span className="font-mono">{p.db}</span> for the app, <span className="font-mono">{p.migrateDb}</span> for
                migrations. No need for <span className="font-mono">pgbouncer=true</span>: the pooler handles prepared
                statements.
              </p>
              <p className={NOTE}>
                Coming from another host? <span className="font-mono">DATABASE_URL</span> is what they call the transaction
                pooler, <span className="font-mono">DIRECT_URL</span> the session pooler or direct connection.
              </p>
              <TransactionLimits connection={conn} />
              <p className={NOTE}>{regionText}</p>
            </>
          )}

          {view === "orm" && (
            <>
              <ChoiceRows id={`${uid}-orm`} label="ORM" name={`${uid}-orm`} options={ORMS} value={orm} onChange={chooseTool} />
              <Label className="mb-2">Steps</Label>
              <OrmGuideView orm={orm} connection={conn} shown={shown} certMode={certMode} />
            </>
          )}

          {view === "direct" && <DirectView connection={conn} shown={shown} />}
          <ServerCertificate certMode={certMode} fingerprint={fingerprint} />
        </div>
      </>
    );
  }

  const footer = !conn && loadError && !withPw ? (
    // Nothing to copy: just a way to close.
    <Button variant="primary" onClick={onClose}>Close</Button>
  ) : confirming ? (
    <div className="flex w-full flex-wrap items-center gap-2" role="group" aria-labelledby={`${uid}-confirm`}>
      <span id={`${uid}-confirm`} className="min-w-[200px] flex-1">{CONFIRM}</span>
      <Button ref={cancelRef} onClick={() => setConfirming(false)}>Not yet</Button>
      <Button variant="primary" onClick={onClose}>Yes, close</Button>
    </div>
  ) : (
    <>
      <span className="mr-auto text-[12px] text-t2">
        {withPw ? "After you close, the password will not be shown again." : <>Lost the password? <SettingsLink onSettings={onSettings} />.</>}
      </span>
      <Button variant="primary" ref={doneRef} onClick={requestClose}>I've copied it</Button>
    </>
  );

  return (
    <Sheet open wide onClose={requestClose} title={title} footer={footer}>
      <div ref={bodyRef} className="contents">
        <p className="m-0 text-t2">Choose how your app connects.</p>
        {conn?.warning && <p className="m-0 rounded-md bg-warn-soft px-3 py-2.5 text-warn">{conn.warning}</p>}
        {cache?.warning && <p className="m-0 rounded-md bg-warn-soft px-3 py-2.5 text-warn">{cache.warning}</p>}
        <NoDomainNotice certMode={certMode} />
        {withPw && (
          <Callout
            tone="ok"
            role="note"
            actions={(
              <Button onClick={() => setShown((s) => !s)}>
                {shown ? "Hide the password" : "Show the password"}
              </Button>
            )}
          >
            {pgPw ? "The password is shown only once: copy both variables now." : "The cache password is shown only once: copy REDIS_URL now."}
          </Callout>
        )}
        {body()}
        {/* Out of body(): a cache received on its add or regeneration shows
            without waiting for the Postgres URLs, even if their read fails,
            and stays the same element once they arrive. */}
        {shownCache && cacheBlock(shownCache)}
      </div>
    </Sheet>
  );
}
