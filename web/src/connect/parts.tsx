// Pieces of the Connection panel shared with step 3 of New database:
// same render in both places. The password lives only in props
// (never in a URL, router state or storage).
import { useId, useState } from "react";
import { ChevronDown, Download, Info } from "lucide-react";
import type { KeyboardEvent as ReactKeyboardEvent, ReactNode } from "react";
import type { CacheConnection, CertMode, Connection } from "../api-types";
import { cacheSnippet, envFile, nodeRedisLimiterPrefix, ormGuide, rateLimitSnippet, withClientParams } from "../snippets";
import type { Orm } from "../snippets";
import { Button, Label, Tabs, Tag, buttonClass, cn } from "../ui";
import { Code, CopyButton } from "./Code";
import { connParams, maskUrl, urlParts } from "./url";

const MASK = "••••••••";

// Note under a block (secondary text, bold words in the main text color).
export const NOTE = "mt-1.5 mb-0 text-[13px] text-t2 [&_b]:font-medium [&_b]:text-t1";
// Command to copy, inset like the code.
const CMD =
  "mb-2 flex items-center justify-between gap-2.5 rounded-sm border border-line-2 bg-bg-alt py-2 pr-2 pl-3 text-[13px] [overflow-wrap:anywhere]";
// Connection parameters: the key-value pair of the board (.kv), as a table.
const KV = "w-full border-separate border-spacing-0 overflow-hidden rounded-md border border-line-2 text-[13px] [&_tr:last-child>*]:border-b-0";
const CELL = "border-b border-line px-3 py-[9px] text-left align-middle [overflow-wrap:anywhere]";
const KV_K = cn(CELL, "w-[130px] bg-bg-alt font-normal text-t2");
const KV_V = cn(CELL, "font-mono text-[12px]");
const KV_CP = cn(CELL, "w-[1%] text-right");

// Arrows, Home, End between the tabs of a list (focus follows).
export function arrowNav(e: ReactKeyboardEvent, i: number, count: number, go: (n: number) => void) {
  let next = i;
  if (e.key === "ArrowRight") next = (i + 1) % count;
  else if (e.key === "ArrowLeft") next = (i + count - 1) % count;
  else if (e.key === "Home") next = 0;
  else if (e.key === "End") next = count - 1;
  else return;
  e.preventDefault();
  go(next);
  const tabs = (e.currentTarget.parentElement?.querySelectorAll<HTMLElement>('[role="tab"]')) ?? [];
  tabs[next]?.focus();
}

// URL colored piece by piece; `mask` replaces the password with dots.
function ColoredUrl({ url, mask }: { url: string; mask: boolean }) {
  return (
    <>
      {urlParts(url, mask).map((p, i) => (
        <span key={i} className={`u-${p.kind}`}>{p.text}</span>
      ))}
    </>
  );
}

function Variable({ name, tag, url, mask }: { name: string; tag: string; url: string; mask: boolean }) {
  return (
    <div className="mb-3 rounded-md border border-line-2" role="group" aria-label={name}>
      <div className="flex flex-wrap items-center gap-2.5 rounded-t-md border-b border-line bg-bg-alt px-3.5 py-2.5">
        <b className="font-mono font-semibold">{name}</b>
        <Tag>{tag}</Tag>
        <span className="ml-auto flex gap-1.5">
          <CopyButton text={name} label="Copy the name" />
          <CopyButton text={url} label="Copy the value" />
        </span>
      </div>
      <div className="px-3.5 py-3 font-mono text-[12px] leading-[1.6] break-all"><ColoredUrl url={url} mask={mask} /></div>
    </div>
  );
}

// Guide step: number and title on one line, the content below over
// the full width of the panel (440 px).
export function Step({ n, title, text, children }: { n: number; title: string; text: ReactNode; children: ReactNode }) {
  return (
    <li className="grid grid-cols-[34px_170px_minmax(0,1fr)] gap-x-3.5 pb-[22px] last:pb-0 max-[720px]:grid-cols-[34px_minmax(0,1fr)]">
      <span
        data-step-num=""
        aria-hidden="true"
        className="grid size-[25px] place-items-center rounded-sm border border-line-2 bg-surface text-[12px] text-t2"
      >
        {n}
      </span>
      <div>
        <h3 className="mt-0.5 mb-1 text-[14px] font-semibold">{title}</h3>
        <p className="m-0 text-t2">{text}</p>
      </div>
      <div className="min-w-0 max-[720px]:col-span-full max-[720px]:mt-3">{children}</div>
    </li>
  );
}

function passwordOf(url: string): string {
  try {
    return decodeURIComponent(new URL(url).password);
  } catch {
    return "";
  }
}

// Masked while the real password is there and not requested; without a
// password (PASSWORD to replace), nothing to mask.
const masked = (c: Connection, shown: boolean) => c.passwordShown === true && !shown;

// DATABASE_URL and DIRECT_URL, copy of the .env. `onToggleShown` adds the
// show/hide button (the panel has its own in its header and does not pass it).
export function ConnVariables({ connection, shown, onToggleShown, certMode = "", tool = "other" }: {
  connection: Connection;
  shown: boolean;
  onToggleShown?: () => void;
  certMode?: CertMode;
  // Tool the URLs are for: on a self-signed server, each one needs its own sslmode.
  tool?: Orm | "other";
}) {
  const mask = masked(connection, shown);
  const databaseUrl = withClientParams(connection.databaseUrl, tool, "database", certMode);
  const directUrl = withClientParams(connection.directUrl, tool, "direct", certMode);
  // With a cache, the .env carries REDIS_URL (and REDIS_CA) too: one paste.
  const cache = connection.cache;
  return (
    <>
      <Variable name="DATABASE_URL" tag={`your app · ${connection.mode === "session" ? "session" : "transaction"} mode`} url={databaseUrl} mask={mask} />
      <Variable name="DIRECT_URL" tag="migrations · session mode" url={directUrl} mask={mask} />
      <div className="mt-1 flex flex-wrap gap-2">
        <CopyButton
          text={envFile(databaseUrl, directUrl, cache && { url: cache.url })}
          label={cache ? "Copy all in .env format" : "Copy both in .env format"}
          size="md"
        />
        {onToggleShown && connection.passwordShown && (
          <Button onClick={onToggleShown}>
            {shown ? "Hide the password" : "Show the password"}
          </Button>
        )}
      </div>
      {certMode === "selfsigned" && tool === "other" && <p className={NOTE}>{OTHER_NOTE}</p>}
    </>
  );
}

const OTHER_NOTE = "Node.js (pg, Prisma 7, Drizzle): use sslmode=no-verify instead of sslmode=require.";

// Server without a domain: the certificate to download and how to check it.
// Shown only when the server could read the certificate (it gives its
// fingerprint): a missing one must never turn into a downloaded file.
export function ServerCertificate({ certMode, fingerprint }: { certMode: CertMode; fingerprint?: string }) {
  if (certMode !== "selfsigned" || !fingerprint) return null;
  return (
    <div className="mt-3.5">
      <a className={buttonClass({})} href="/api/v1/server/certificate.pem" download="basalith-server.pem">
        <Download size={14} strokeWidth={1.6} aria-hidden="true" />
        Download the server certificate
      </a>
      <p className={NOTE}>To verify this server without a domain: sslmode=verify-full&sslrootcert=&lt;path to basalith-server.pem&gt;</p>
      <div className={cn(CMD, "mt-2 mb-0")}>
        <span className="min-w-0">
          <span className="text-t2">Fingerprint (SHA-256)</span>{" "}
          <span className="font-mono text-[12px] break-all">{fingerprint}</span>
        </span>
        <CopyButton text={fingerprint} label="Copy the fingerprint" />
      </div>
    </div>
  );
}

// The served certificate (PEM, public) to give the cache client as REDIS_CA,
// and the fingerprint it belongs to: an application keeps the REDIS_CA it was
// given, so a new self-signed certificate means a new REDIS_CA.
function CaVariable({ pem, fingerprint }: { pem: string; fingerprint?: string }) {
  return (
    <>
      <div className="mb-1.5 rounded-md border border-line-2" role="group" aria-label="REDIS_CA">
        <div className="flex flex-wrap items-center gap-2.5 rounded-t-md border-b border-line bg-bg-alt px-3.5 py-2.5">
          <b className="font-mono font-semibold">REDIS_CA</b>
          <Tag>server certificate</Tag>
          <span className="ml-auto flex gap-1.5">
            <CopyButton text="REDIS_CA" label="Copy the name" />
            <CopyButton text={pem} label="Copy the value" />
          </span>
        </div>
        <pre
          tabIndex={0}
          aria-label="Server certificate (PEM)"
          className="m-0 max-h-[96px] overflow-auto px-3.5 py-3 font-mono text-[11.5px] leading-[1.5] text-t2 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand"
        >
          {pem.trim()}
        </pre>
      </div>
      <p className={NOTE}>
        <b>Add REDIS_CA on its own in Vercel</b>: copy the value into the value field, which takes several lines. It
        is not in the .env copy.
      </p>
      <p className={cn(NOTE, "mb-3")}>
        {fingerprint
          ? <>REDIS_CA is the certificate with fingerprint <span className="font-mono text-[12px] break-all">{fingerprint}</span>. </>
          : "REDIS_CA is the certificate this server uses now. "}
        <b>When the server certificate changes, update REDIS_CA in your applications</b>: until then, they cannot reach
        the cache.
      </p>
    </>
  );
}

const CACHE_FILES = ["lib/redis.ts", "lib/rate-limit.ts"] as const;

// "Cache" section, under the Postgres URLs, when the database has one:
// REDIS_URL, REDIS_CA on a self-signed server, the key prefix, the ioredis
// client and the rate limiter. `note`: what to say when the URL holds
// PASSWORD (the panel leads to the Settings).
export function CacheSection({ cache, shown, certMode = "", fingerprint, note }: {
  cache: CacheConnection;
  shown: boolean;
  certMode?: CertMode;
  fingerprint?: string;
  note?: ReactNode;
}) {
  const uid = useId();
  const [file, setFile] = useState(0);
  const code = file === 0 ? cacheSnippet(cache.keyPrefix, certMode) : rateLimitSnippet(cache.keyPrefix);
  const mask = cache.passwordShown && !shown;
  return (
    <section aria-labelledby={`${uid}-h`} data-cache-section="" className="mt-[22px] border-t border-line pt-3.5">
      <div className="mb-2 flex items-center gap-2.5">
        <h3 id={`${uid}-h`} className="m-0 text-[14px] font-semibold">Cache</h3>
        <Tag>Valkey</Tag>
      </div>
      <Variable name="REDIS_URL" tag="your app · TLS" url={cache.url} mask={mask} />
      {!cache.passwordShown && note && <p className={cn(NOTE, "-mt-1.5 mb-3")}>{note}</p>}
      {cache.ca && <CaVariable pem={cache.ca} fingerprint={fingerprint} />}
      <div className={cn(CMD, "mb-0")}>
        <span className="min-w-0">
          <span className="text-t2">Key prefix</span>{" "}
          <span className="font-mono">{cache.keyPrefix}</span>
        </span>
        <CopyButton text={cache.keyPrefix} label="Copy the prefix" />
      </div>
      <p className={NOTE}>
        Your keys start with <span className="font-mono text-t1">{cache.keyPrefix}</span>; without the prefix, Valkey refuses the write.
      </p>

      <Label className="mt-[22px] mb-2">Connect with ioredis</Label>
      <div className={CMD}>
        <span className="font-mono">npm install ioredis rate-limiter-flexible</span>
        <CopyButton text="npm install ioredis rate-limiter-flexible" />
      </div>
      <div className="overflow-hidden rounded-md border border-line-2 bg-bg-alt">
        <Tabs
          aria-label="Cache files"
          className="flex-wrap border-b border-line px-1.5 py-1.5 font-mono text-[12px]"
          items={CACHE_FILES.map((f, i) => ({ id: String(i), label: f }))}
          value={String(file)}
          onChange={(id) => setFile(Number(id))}
          idPrefix={`${uid}-f`}
          controls={`${uid}-fp`}
        />
        <div role="tabpanel" id={`${uid}-fp`} aria-labelledby={`${uid}-f-${file}`}>
          <Code code={code} lang="ts" className="rounded-none border-0" />
        </div>
      </div>
      <p className={NOTE}>
        With node-redis, which has no prefix option, write <span className="font-mono">{cache.keyPrefix}</span> at the
        start of each key, and give the rate limiter <span className="font-mono">{`keyPrefix: "${nodeRedisLimiterPrefix(cache.keyPrefix)}"`}</span>.
      </p>
      <p className={NOTE}>
        <b>Not from the Edge runtime</b>: it cannot open a TCP connection. Use the cache from Node.js code: route
        handlers, server actions, <span className="font-mono">proxy.ts</span>.
      </p>
    </section>
  );
}

// ORM guide: pinned install, .env, all the files of
// `ormGuide(orm)` as tabs, migration note for Prisma.
export function OrmGuideView({ orm, connection, shown = false, certMode = "" }: { orm: Orm; connection: Connection; shown?: boolean; certMode?: CertMode }) {
  const uid = useId();
  const [file, setFile] = useState(0);
  // Changing the ORM goes back to the first file (state adjusted during render).
  const [fileFor, setFileFor] = useState(orm);
  if (fileFor !== orm) {
    setFileFor(orm);
    setFile(0);
  }
  const databaseUrl = withClientParams(connection.databaseUrl, orm, "database", certMode);
  const directUrl = withClientParams(connection.directUrl, orm, "direct", certMode);
  const env = envFile(databaseUrl, directUrl);
  const envShown = masked(connection, shown) ? envFile(maskUrl(databaseUrl), maskUrl(directUrl)) : env;
  const guide = ormGuide(orm);
  const current = guide.files[Math.min(file, guide.files.length - 1)];

  return (
    <ol className="m-0 list-none p-0">
      <Step n={1} title="Install" text="Add the ORM to your project.">
        {guide.install.map((c) => (
          <div className={CMD} key={c}>
            <span className="font-mono">{c}</span>
            <CopyButton text={c} />
          </div>
        ))}
      </Step>
      <Step n={2} title="Environment variables" text="Both URLs, in Vercel and in .env (also read by migrations).">
        <Code code={envShown} copyText={env} lang="env" />
      </Step>
      <Step n={3} title="Configure" text="Migrations go through DIRECT_URL, the app through DATABASE_URL.">
        <div className="overflow-hidden rounded-md border border-line-2 bg-bg-alt">
          {/* One tab per file: the open one reads from its fill (surface-3) and its text, no stroke. */}
          <Tabs
            aria-label="Files"
            className="flex-wrap border-b border-line px-1.5 py-1.5 font-mono text-[12px]"
            items={guide.files.map((f, i) => ({ id: String(i), label: f.file }))}
            value={String(guide.files.indexOf(current))}
            onChange={(id) => setFile(Number(id))}
            idPrefix={`${uid}-f`}
            controls={`${uid}-fp`}
          />
          <div role="tabpanel" id={`${uid}-fp`} aria-labelledby={`${uid}-f-${guide.files.indexOf(current)}`}>
            <Code code={current.code} lang={current.lang} className="rounded-none border-0" />
          </div>
        </div>
        {orm !== "drizzle" && (
          // Checked against a real database: migrate dev fails there (P3014).
          <p className={NOTE}>
            Against Basalith, run <span className="font-mono">prisma migrate deploy</span>.{" "}
            <span className="font-mono">prisma migrate dev</span> needs to create a temporary database, which the
            database account cannot do: run it against a local Postgres.
          </p>
        )}
      </Step>
    </ol>
  );
}

// Flat parameters and psql command (never a password in psql).
export function DirectView({ connection, shown = false }: { connection: Connection; shown?: boolean }) {
  const uid = useId();
  const p = connParams(connection.databaseUrl, connection.directUrl);
  const withPw = connection.passwordShown === true;
  const pw = withPw ? passwordOf(connection.databaseUrl) : "";
  return (
    <>
      <Label id={`${uid}-kv`} className="mb-2">Connection parameters</Label>
      <table className={KV} aria-labelledby={`${uid}-kv`}>
        <tbody>
          {([
            ["Host", p.host, "u-host", true],
            ["Port", p.port, "u-port", true],
            ["Database (app)", p.db, "u-db", true],
            ["Database (migrations)", p.migrateDb, "u-db", true],
            ["User", p.user, "u-user", true],
          ] as const).map(([k, v, cls]) => (
            <tr key={k}>
              <th scope="row" className={KV_K}>{k}</th>
              <td className={cn(KV_V, cls)}>{v}</td>
              <td className={KV_CP}><CopyButton text={v} /></td>
            </tr>
          ))}
          <tr>
            <th scope="row" className={KV_K}>Password</th>
            <td className={KV_V}><span className="u-pw">{withPw ? (shown ? pw : MASK) : "PASSWORD"}</span></td>
            <td className={KV_CP} />
          </tr>
          <tr>
            <th scope="row" className={KV_K}>TLS</th>
            <td className={KV_V}>
              {p.sslmode === "disable" ? "disabled" : "required"} · sslmode={p.sslmode}
            </td>
            <td className={KV_CP} />
          </tr>
        </tbody>
      </table>
      <Label className="mt-[22px] mb-2">psql</Label>
      <Code code={p.psql} lang="sh" label="psql" />
      <p className={NOTE}>The password is asked for at launch: it does not appear in the terminal history.</p>
      <TransactionLimits connection={connection} />
    </>
  );
}

const LIMITS_TITLE = "What DATABASE_URL does not keep between transactions";
const LIMITS: { no: ReactNode; ok: ReactNode }[] = [
  { no: <><code>SET</code> outside a transaction</>, ok: <><code>SET LOCAL</code> inside one, or the option in the URL</> },
  { no: <><code>LISTEN</code>, to receive notifications</>, ok: <>sending with <code>NOTIFY</code> works</> },
  { no: <>session locks, <code>pg_advisory_lock</code></>, ok: <><code>pg_advisory_xact_lock</code>, released at the end of the transaction</> },
  {
    no: <>temporary tables after the transaction, <code>WITH HOLD</code> cursors, <code>PREPARE</code> written in SQL</>,
    ok: <>nothing in transaction mode</>,
  },
];

// In transaction mode (or unknown), what belongs to the Postgres session does
// not follow the app from one transaction to the next: folded, since most
// apps never meet it. Nothing in session mode.
export function TransactionLimits({ connection }: { connection: Connection }) {
  if (connection.mode === "session") return null;
  return (
    <details aria-label={LIMITS_TITLE} className="group mt-3 rounded-md border border-line-2 bg-surface">
      <summary className="flex cursor-pointer list-none items-start gap-2.5 px-3 py-2.5 [&::-webkit-details-marker]:hidden">
        <Info size={16} strokeWidth={1.6} aria-hidden="true" className="mt-0.5 shrink-0 text-t3" />
        <span className="min-w-0 flex-1">
          <b className="block font-medium text-t1">{LIMITS_TITLE}</b>
          <span className="block text-[12px] text-t3">Most apps need nothing more. Four uses need DIRECT_URL.</span>
        </span>
        <ChevronDown size={16} strokeWidth={1.6} aria-hidden="true" className="mt-0.5 shrink-0 text-t3 transition-transform group-open:rotate-180 motion-reduce:transition-none" />
      </summary>
      <div className="px-3 pb-3 pl-[38px] text-[12.5px] text-t2 max-sm:pl-3 [&_code]:font-mono [&_code]:text-[12px]">
        <p className="mt-0 mb-2">
          Between two transactions, your app may get another Postgres connection. Queries, transactions and prepared
          statements work as usual; what belongs to the session does not follow:
        </p>
        <ul className="m-0 mb-2.5 grid list-none p-0">
          {LIMITS.map((l, i) => (
            <li key={i} className="grid grid-cols-2 gap-2.5 border-t border-line py-1.5 first:border-t-0 max-sm:grid-cols-1">
              <span className="text-t1">{l.no}</span>
              <span className="text-t3">{l.ok}</span>
            </li>
          ))}
        </ul>
        <p className="m-0">
          Migration tools often take a session lock: run them on DIRECT_URL. A connection that listens can use
          DIRECT_URL too; it keeps its own Postgres connection, taken from the pool for as long as it stays open.
        </p>
      </div>
    </details>
  );
}
