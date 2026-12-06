import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { Link } from "react-router";
import { api, ApiError } from "../api";
import type { CacheConnection, Connection, CreatedProject, ServerInfo } from "../api-types";
import { CacheSection, ConnVariables, DirectView, OrmGuideView, ServerCertificate } from "../connect/parts";
import { refreshBases } from "../layout/baseList";
import type { Orm } from "../snippets";
import { Button, Callout, Checkbox, ChoiceCard, Input, PageError, Sheet, Steps, buttonClass } from "../ui";
import { formatServerClock } from "../format";
import CommandBlock from "./server/CommandBlock";

export const NAME_RE = /^[a-z][a-z0-9_]{0,40}$/;

// Names Valkey keeps for itself (engine.ValidateCacheName).
const CACHE_RESERVED = /^(default$|basalith)/;
const CACHE_ON_CMD = "sudo basalith module enable cache";

// Last ORM choice, remembered for the next database: a convenience, not
// data (storage missing or blocked: Prisma 7).
export const ORM_KEY = "basalith.new-database.orm";

type Choice = Orm | "other";

const CHOICES: { id: Choice; label: string; hint: string }[] = [
  { id: "prisma7", label: "Prisma 7", hint: "prisma.config.ts" },
  { id: "prisma6", label: "Prisma 6", hint: "schema.prisma" },
  { id: "drizzle", label: "Drizzle", hint: "drizzle.config.ts" },
  { id: "other", label: "Other", hint: "the address only" },
];

const STEPS = ["Name", "Your project", "Connection"];

function readChoice(): Choice {
  try {
    const hit = CHOICES.find((c) => c.id === localStorage.getItem(ORM_KEY));
    if (hit) return hit.id;
  } catch {
    /* storage blocked */
  }
  return "prisma7";
}

function saveChoice(c: Choice) {
  try {
    localStorage.setItem(ORM_KEY, c);
  } catch {
    /* storage blocked: the choice only lasts for this page */
  }
}

// New database, in three steps, in a side panel over the current page (no
// history entry or address of their own). The password received at creation
// only lives in this state: no URL, no router state, no storage. Closing the
// panel, leaving the page or reloading loses it, without recreating the
// database. Once the password is on screen, a click on the overlay closes
// nothing: only Close, Escape or "Open the database".
export default function NewDatabase({ onClose }: { onClose: () => void }) {
  const [step, setStep] = useState(0);
  const [name, setName] = useState("");
  const [choice, setChoice] = useState<Choice>(readChoice);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [connection, setConnection] = useState<Connection | null>(null);
  const [shown, setShown] = useState(false);
  const [server, setServer] = useState<ServerInfo | null>(null);
  const [serverFailed, setServerFailed] = useState(false);
  const [cache, setCache] = useState(false);
  // Created without its cache (warning): Retry adds it.
  const [retrying, setRetrying] = useState(false);
  const [retryError, setRetryError] = useState("");
  const sending = useRef(false);
  const retryingRef = useRef(false);
  // Known once the server is read; off when it says null (or nothing: older server).
  const cacheOn = server?.cache != null;
  const cacheOff = server !== null && !cacheOn;
  const cacheReserved = cache && CACHE_RESERVED.test(name);
  const valid = NAME_RE.test(name) && !cacheReserved;
  const shownName = name || "name";

  const inputRef = useRef<HTMLInputElement>(null);
  const radiosRef = useRef<HTMLDivElement>(null);
  const titleRef = useRef<HTMLHeadingElement>(null);
  const submitRef = useRef<HTMLButtonElement>(null);

  // One read, for the backup time; never polled.
  useEffect(() => {
    const ctrl = new AbortController();
    api
      .get<ServerInfo>("/api/v1/server", { signal: ctrl.signal })
      .then(setServer)
      .catch((e) => {
        // The "Backups" line is optional; the cache box says it could not tell.
        if ((e as Error)?.name !== "AbortError") setServerFailed(true);
      });
    return () => ctrl.abort();
  }, []);

  // The focus follows the step; on opening, the name field (the panel takes
  // the focus first, the field right after).
  useEffect(() => {
    if (step === 0) inputRef.current?.focus();
    else if (step === 1) radiosRef.current?.querySelector<HTMLInputElement>("input:checked")?.focus();
    else titleRef.current?.focus();
  }, [step]);

  // Creation failed: the button, disabled during the call (the browser let the
  // focus fall on <body>), takes it back once enabled again.
  useEffect(() => {
    if (error && !busy && step === 1) submitRef.current?.focus();
  }, [error, busy, step]);

  function pick(c: Choice) {
    setChoice(c);
    saveChoice(c);
  }

  function next(e: FormEvent) {
    e.preventDefault();
    if (!valid) return;
    setError("");
    setStep(1);
  }

  async function create(e: FormEvent) {
    e.preventDefault();
    if (!valid || sending.current) return;
    sending.current = true;
    setBusy(true);
    setError("");
    try {
      const res = await api.post<CreatedProject>("/api/v1/projects", cache ? { name, cache: true } : { name });
      setConnection(res.connection);
      setStep(2);
      refreshBases();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Unexpected error.");
      sending.current = false;
    } finally {
      setBusy(false);
    }
  }

  async function retryCache() {
    if (retryingRef.current) return;
    retryingRef.current = true;
    setRetrying(true);
    setRetryError("");
    try {
      const c = await api.post<CacheConnection>(`/api/v1/projects/${encodeURIComponent(name)}/cache`);
      setConnection((prev) => (prev ? { ...prev, cache: c, warning: undefined } : prev));
      refreshBases();
    } catch (err) {
      setRetryError(err instanceof ApiError ? err.message : "Unexpected error.");
    } finally {
      retryingRef.current = false;
      setRetrying(false);
    }
  }

  const certMode = server?.certificate?.mode ?? "";
  const label = CHOICES.find((c) => c.id === choice)!.label;
  const title = step === 2 ? `${name} is ready` : "New database";
  const sub =
    step === 0 ? "A Postgres database with its role, migrations access and backups."
      : step === 1 ? name
        : `Created just now · ${label}`;

  const footer =
    step === 0 ? (
      <>
        <Button variant="ghost" onClick={onClose}>Cancel</Button>
        <Button variant="primary" type="submit" disabled={!valid}>Continue</Button>
      </>
    ) : step === 1 ? (
      <>
        <Button variant="ghost" disabled={busy} onClick={() => { setError(""); setStep(0); }}>Back</Button>
        <Button ref={submitRef} variant="primary" type="submit" disabled={busy}>{busy ? "Creating…" : "Create the database"}</Button>
      </>
    ) : (
      <>
        <Button variant="ghost" onClick={onClose}>Close</Button>
        {/* A real link, without router state: the password does not follow.
            The page change closes the panel. */}
        <Link to={`/projects/${encodeURIComponent(name)}`} className={buttonClass({ variant: "primary" })}>
          Open the database
        </Link>
      </>
    );

  return (
    <Sheet
      open
      wide
      onClose={onClose}
      title={<span className="[overflow-wrap:anywhere]">{title}</span>}
      titleRef={titleRef}
      closeDisabled={busy}
      veilCloses={step !== 2}
      busy={busy}
      onSubmit={step === 0 ? next : step === 1 ? create : undefined}
      footer={footer}
    >
      <p className="m-0 text-t2 [overflow-wrap:anywhere]">{sub}</p>
      <Steps steps={STEPS} current={step} aria-label="Steps" />

      {step === 0 && (
        <div>
          <label className="mb-1.5 block font-medium" htmlFor="db-name">Database name</label>
          <Input
            ref={inputRef}
            id="db-name"
            size="lg"
            className="font-mono text-[14px]"
            value={name}
            placeholder="myapp"
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
            aria-describedby="db-name-help"
            onChange={(e) => setName(e.target.value)}
          />
          <p id="db-name-help" className="mt-1.5 mb-0 text-[12px] text-t3">
            Lowercase letters, digits and _ · starts with a letter · 41 characters at most. This name is also the role name.
          </p>
          <h3 id="will-h" className="mt-[18px] mb-2 text-[13px] font-medium">Will be created</h3>
          <ul
            className="m-0 grid list-none grid-cols-2 gap-2 p-0 max-[480px]:grid-cols-1"
            aria-labelledby="will-h"
          >
            {[
              ["Database", shownName],
              ["Application role", shownName],
              ["Migrations access (session)", `${shownName}_migrate`],
              [
                "Backups",
                server
                  ? server.backupsEnabled ? `every night around ${formatServerClock(server.backupTime, server.utcOffsetMinutes)}` : "not backed up: Backups module turned off"
                  : "…",
              ],
            ].map(([k, v]) => (
              <li key={k} className="rounded-sm border border-line bg-bg-alt px-[11px] py-[9px] text-[12px] text-t2">
                <span>{k}</span>
                <code className="mt-0.5 block font-mono text-[13px] text-t1 [overflow-wrap:anywhere]">{v}</code>
              </li>
            ))}
          </ul>
          <div className="mt-[18px]">
            <Checkbox
              checked={cache && cacheOn}
              disabled={!cacheOn}
              onChange={(e) => setCache(e.target.checked)}
              aria-describedby="db-cache-help"
              label={<span className={cacheOn ? undefined : "text-t3"}>Add a Valkey cache</span>}
            />
            <p id="db-cache-help" className="mt-1 mb-0 pl-6 text-[12px] text-t3 [overflow-wrap:anywhere]">
              {cacheOff
                ? "The cache module is off. Turn it on on the server, then open this panel again:"
                : serverFailed
                  ? "Could not read the server, so the cache cannot be added here. You can add it later in the database Settings."
                  : server === null
                    ? "Checking the cache module…"
                    : <>A user on the shared Valkey, with its own password. Its keys start with <code className="font-mono">{shownName}:</code></>}
            </p>
            {cacheOff && <div className="pl-6"><CommandBlock cmd={CACHE_ON_CMD} /></div>}
            {cacheReserved && (
              <p className="mt-1.5 mb-0 pl-6 text-[12px] text-err-text">
                The name default and the names starting with basalith cannot have a cache.
              </p>
            )}
          </div>
        </div>
      )}

      {step === 1 && (
        <div>
          <h3 id="orm-h" className="m-0 mb-1 text-[15px] font-medium">What will you connect with?</h3>
          <p className="mt-0 mb-2.5 text-t2">
            We prepare the <code className="font-mono">.env</code> file and the first commands for you. You can change this later in "Connect".
          </p>
          <div
            ref={radiosRef}
            className="grid grid-cols-4 gap-2.5 max-[720px]:grid-cols-2 max-[480px]:grid-cols-1"
            role="radiogroup"
            aria-labelledby="orm-h"
          >
            {CHOICES.map((c) => (
              <ChoiceCard
                key={c.id}
                name="orm"
                value={c.id}
                checked={choice === c.id}
                onChange={() => pick(c.id)}
                title={c.label}
                className="gap-2 px-2.5"
                description={<span className="font-mono [overflow-wrap:anywhere]">{c.hint}</span>}
              />
            ))}
          </div>
          {error && <PageError className="mt-3.5">{error}</PageError>}
        </div>
      )}

      {step === 2 && connection && (
        <>
          <Callout tone="ok" role="status">
            <span className="text-t1">
              {connection.cache ? "Database, role, migrations access and cache created." : "Database, role and migrations access created."}{" "}
              The password is shown only here: copy the <code className="font-mono">.env</code> now.
            </span>
          </Callout>
          {connection.warning && (
            <Callout
              tone="warn"
              actions={cache && !connection.cache && (
                <Button size="sm" disabled={retrying} onClick={() => void retryCache()}>{retrying ? "Retrying…" : "Retry"}</Button>
              )}
            >
              <p className="m-0 text-t1 [overflow-wrap:anywhere]">{connection.warning}</p>
              {retryError && <p className="mt-1 mb-0 text-err-text [overflow-wrap:anywhere]" role="alert">{retryError}</p>}
            </Callout>
          )}
          <ConnVariables connection={connection} shown={shown} onToggleShown={() => setShown((s) => !s)} certMode={certMode} tool={choice} />
          <div>
            {choice === "other"
              ? <DirectView connection={connection} shown={shown} />
              : <OrmGuideView orm={choice} connection={connection} shown={shown} certMode={certMode} />}
            <ServerCertificate certMode={certMode} fingerprint={server?.certificate?.fingerprint} />
          </div>
          {connection.cache && (
            <CacheSection cache={connection.cache} shown={shown} certMode={certMode} fingerprint={server?.certificate?.fingerprint} />
          )}
          <p className="m-0 text-warn">
            Once you close this panel, the password is no longer shown. You can generate a new one in Settings.
          </p>
        </>
      )}
    </Sheet>
  );
}
