import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from "react";
import { Link } from "react-router";
import { ArrowRight, CircleAlert, CircleCheck } from "lucide-react";
import { Button, Callout, Card as Surface, CardHeader, Field, Input, KeyValue, Spinner, Tag, buttonClass, cn } from "../../ui";
import { api, ApiError } from "../../api";
import type { CertMode, DomainCheck, DomainRecord, DomainResult, DomainView } from "../../api-types";
import { formatAgo } from "../../format";
import { useVisiblePoll } from "../../useVisiblePoll";
import CopyButton from "../base/CopyButton";
import CommandBlock from "./CommandBlock";
import ServerFrame from "./ServerFrame";

const PATH = "/api/v1/server/domain";
const CHECK = "/api/v1/server/domain/check";
// Outside a request: one read per minute, tab visible only.
const POLL_MS = 60_000;
// During a request: one read every 2 s. The service stops at 10 minutes and
// the console reads a "running" result older than 12 minutes as
// interrupted: past 15 minutes without an answer, the page gives up.
const WAIT_STEP_MS = 2_000;
const WAIT_MAX_MS = 15 * 60_000;
const LOG_CMD = "sudo journalctl -u basalith-domain-request";
const NO_ANSWER = `No answer from the server: look at "${LOG_CMD}"`;
const RESTART_CMD = "sudo systemctl restart basalith-console";
const INTERRUPTED = `The change stopped before the end: look at "${LOG_CMD}"`;
const DONE_SHOWN_MS = 24 * 3600_000;
const STEP_HEAD = "m-0 text-[14px] font-medium";
// Valkey serves the new certificate right away: the REDIS_CA an application
// kept no longer matches it, and its REDIS_URL names the IP address.
const CACHE_NOTE = "Applications using a cache stop reaching it until you update them: copy the new REDIS_URL from the Cache page, and remove REDIS_CA.";

const ISSUER: Record<CertMode, string> = {
  letsencrypt: "Let's Encrypt",
  selfsigned: "Self-signed by Basalith",
  provided: "Your own certificate",
  none: "None (unencrypted)",
  "": "Unknown",
};

// A domain as the server takes it (install.NormalizeDomain) and whether it
// is one (install.ValidDomain): never an IP address.
function normalize(d: string): string {
  return d.trim().replace(/\.$/, "").toLowerCase();
}
// Same rule as the server: lowercase letters, digits and hyphens per label
// (63 at most, 253 in all), a TLD that is not all digits.
const LDH_LABEL = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
function validDomain(d: string): boolean {
  const labels = d.split(".");
  return d.length <= 253 && labels.length >= 2 && labels.every((l) => LDH_LABEL.test(l)) && !/^[0-9]+$/.test(labels[labels.length - 1]);
}

function validUntil(iso: string | null | undefined): string {
  if (!iso) return "Unknown";
  return new Date(iso).toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" });
}

function errorText(e: unknown): string {
  return e instanceof ApiError ? e.message : "Unexpected error.";
}

// Number and title of a step; the content below, aligned with the title.
function Step({ n, title, done, children }: { n: number; title: string; done?: boolean; children: ReactNode }) {
  const id = useId();
  return (
    <section aria-labelledby={id} className="grid grid-cols-[22px_minmax(0,1fr)] gap-x-3 border-b border-line px-4 py-4 last:border-b-0">
      <b
        aria-hidden="true"
        className={cn(
          "grid size-[22px] place-items-center rounded-full border border-line-3 text-[11px] font-medium text-t2",
          done && "border-transparent bg-brand-soft text-brand",
        )}
      >
        {n}
      </b>
      <div className="min-w-0">
        <h3 id={id} className={STEP_HEAD}>{title}</h3>
        <div className="mt-2.5">{children}</div>
      </div>
    </section>
  );
}

// "A  vps-prod.exemple.fr  ->  203.0.113.10": type, name, value, each part
// copied on its own (the providers ask for them in separate fields).
function RecordRow({ r, domain }: { r: DomainRecord; domain: string }) {
  return (
    <li data-record="" className="grid grid-cols-[52px_minmax(0,1fr)_auto_minmax(0,1fr)] items-center gap-2 border-b border-line px-3 py-2 last:border-b-0 max-[640px]:grid-cols-[52px_minmax(0,1fr)]">
      <span><Tag>{r.type}</Tag></span>
      <span className="flex min-w-0 items-center gap-1">
        <span className="truncate font-mono text-[12.5px]" title={domain}>{domain}</span>
        <CopyButton icon text={domain} label={`Copy ${r.type} record name`} />
      </span>
      <span className="flex items-center text-t3 max-[640px]:hidden">
        <ArrowRight size={14} strokeWidth={1.7} aria-hidden="true" />
        <span className="sr-only">points to</span>
      </span>
      <span className="flex min-w-0 items-center gap-1 max-[640px]:col-start-2">
        <span className="truncate font-mono text-[12.5px]" title={r.value}>{r.value}</span>
        <CopyButton icon text={r.value} label={`Copy ${r.type} record value`} />
      </span>
    </li>
  );
}

// Result of the DNS check: one line, the fix under it.
function CheckLine({ c }: { c: DomainCheck }) {
  const Icon = c.ok ? CircleCheck : CircleAlert;
  return (
    <div className="mt-2.5 flex items-start gap-2 [overflow-wrap:anywhere]">
      <Icon size={15} strokeWidth={1.7} aria-hidden="true" className={cn("mt-0.5 shrink-0", c.ok ? "text-brand" : "text-err-text")} />
      <div className="min-w-0">
        <span className={c.ok ? "text-t1" : "text-err-text"}>{c.detail}</span>
        {c.fix && <p className="mt-1 mb-0 text-t2">{c.fix}</p>}
      </div>
    </div>
  );
}

// The result of the last request, when it is not a success.
function Failure({ last }: { last: DomainResult }) {
  if (last.state === "interrupted") {
    return (
      <Callout tone="err">
        <span className="[overflow-wrap:anywhere]">{INTERRUPTED}</span>
        <CommandBlock cmd={LOG_CMD} />
      </Callout>
    );
  }
  // A refusal stopped the request before anything ran (lock held, invalid
  // request); a request without a readable domain names none.
  const what = last.state === "refused"
    ? (last.domain ? `The request for ${last.domain} was refused` : "The request was refused")
    : (last.domain ? `Adding ${last.domain} failed` : "Adding the domain failed");
  return (
    <Callout tone="err" title={`${what} · ${formatAgo(last.at, new Date())}`}>
      <p className="m-0 [overflow-wrap:anywhere]">{last.cause}</p>
      {last.fix && <p className="mt-1 mb-0 text-t1 [overflow-wrap:anywhere]">{last.fix}</p>}
    </Callout>
  );
}

function Current({ data }: { data: DomainView }) {
  const mode = data.certificate?.mode ?? data.mode;
  return (
    <Surface>
      <CardHeader titleAs="h2" id="dom-current" title="Current address" />
      <div className="p-4">
        <KeyValue
          rows={[
            { k: "Address", v: data.host, action: <CopyButton icon text={data.host} label="Copy address" /> },
            { k: "Certificate", v: <span className="font-sans text-[13px]">{ISSUER[mode]}</span> },
            { k: "Valid until", v: <span className="font-sans text-[13px]">{validUntil(data.certificate?.notAfter)}</span> },
            // Self-signed: the fingerprint lets an application check it is this server.
            ...(mode === "selfsigned" && data.certificate?.fingerprint
              ? [{
                  k: "Fingerprint (SHA-256)",
                  v: <span className="block font-mono break-all whitespace-normal">{data.certificate.fingerprint}</span>,
                  action: <CopyButton icon text={data.certificate.fingerprint} label="Copy fingerprint" />,
                }]
              : []),
          ]}
        />
        {!data.canAdd && (
          <p className="mt-2.5 mb-0 text-t3">
            {mode === "letsencrypt"
              ? "Basalith renews this certificate on its own. Changing the domain is not supported."
              : mode === "provided"
                ? "The certificate is managed outside Basalith: the console does not change it."
                : "The console cannot add a domain to this server."}
          </p>
        )}
      </div>
    </Surface>
  );
}

// Server "Domain and certificate" page. Without a domain: the domain, the
// DNS record to create, then the Let's Encrypt certificate, through a request
// that root runs (basalith-domain-request.service). With one: read only.
export default function Domain() {
  const [data, setDataState] = useState<DomainView | null>(null);
  // When the data was read: a success stays shown for a day.
  const [readAt, setReadAt] = useState(0);
  const setData = (v: DomainView) => {
    setDataState(v);
    setReadAt(Date.now());
  };
  const [err, setErr] = useState<string | null>(null);
  const [input, setInput] = useState("");
  const [check, setCheck] = useState<{ domain: string; result: DomainCheck } | null>(null);
  const [checking, setChecking] = useState(false);
  const [sending, setSending] = useState(false);
  const [wait, setWait] = useState<{ id: string; domain: string; since: number } | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  // The request followed by this page reached its end.
  const [followed, setFollowed] = useState<string | null>(null);
  // The cache module is on (read with the page, never polled).
  const [cacheOn, setCacheOn] = useState(false);
  const busyRef = useRef(false);

  const domain = normalize(input);
  const valid = validDomain(domain);
  const checked = check !== null && check.domain === domain ? check.result : null;

  useVisiblePoll(async (signal, poll) => {
    if (busyRef.current) return;
    try {
      const r = await api.get<DomainView>(PATH, { signal, poll });
      if (signal.aborted) return;
      setData(r);
      setErr(null);
      const running = r.last?.state === "running" ? r.last : null;
      const id = r.pending ?? running?.id;
      if (id && !busyRef.current) {
        busyRef.current = true;
        setWait({ id, domain: running?.domain ?? "", since: Date.now() });
      }
    } catch (e) {
      if (signal.aborted) return;
      setErr(errorText(e));
    }
  }, "server-domain", true, POLL_MS);

  // Waiting for the result: one read every 2 s. AddDomain restarts the
  // console at the end of a success: while it is away, the reads fail; that
  // is not a failure, the page keeps reading until the console answers.
  useEffect(() => {
    if (!wait) return;
    const ctl = new AbortController();
    let timer: ReturnType<typeof setTimeout> | null = null;
    const done = (id: string | null, n: string | null) => {
      busyRef.current = false;
      setWait(null);
      setFollowed(id);
      setNotice(n);
    };
    const step = async () => {
      try {
        const r = await api.get<DomainView>(PATH, { signal: ctl.signal, poll: true });
        if (ctl.signal.aborted) return;
        setData(r);
        setErr(null);
        const last = r.last;
        if (last && last.id === wait.id) {
          if (last.state !== "running") {
            done(wait.id, null);
            return;
          }
        } else if (r.pending !== wait.id) {
          // The console forgot the request and root never answered it.
          done(null, NO_ANSWER);
          return;
        }
      } catch {
        if (ctl.signal.aborted) return;
        // Console restarting, or unreachable for a moment: keep reading.
      }
      if (Date.now() - wait.since >= WAIT_MAX_MS) {
        done(null, NO_ANSWER);
        return;
      }
      timer = setTimeout(() => void step(), WAIT_STEP_MS);
    };
    timer = setTimeout(() => void step(), WAIT_STEP_MS);
    return () => {
      ctl.abort();
      if (timer !== null) clearTimeout(timer);
    };
  }, [wait]);

  async function runCheck() {
    if (!valid || checking) return;
    setChecking(true);
    setNotice(null);
    const d = domain;
    try {
      const r = await api.post<DomainCheck>(CHECK, { domain: d });
      setCheck({ domain: d, result: r });
    } catch (e) {
      setCheck({ domain: d, result: { ok: false, detail: errorText(e), fix: "" } });
    } finally {
      setChecking(false);
    }
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!checked?.ok || busyRef.current) return;
    busyRef.current = true;
    setSending(true);
    setNotice(null);
    setFollowed(null);
    try {
      const r = await api.post<{ id: string }>(PATH, { domain });
      setWait({ id: r.id, domain, since: Date.now() });
    } catch (err) {
      busyRef.current = false;
      setNotice(errorText(err));
    } finally {
      setSending(false);
    }
  }

  const busy = sending || wait !== null;
  const last = data?.last ?? null;
  // A success with a note: the domain is set but the console did not restart,
  // so it still reads the old address (data.host, canAdd).
  const success = data !== null && last?.state === "done" && (last.domain === data.host || Boolean(last.note)) &&
    (followed === last.id || readAt - Date.parse(last.at) < DONE_SHOWN_MS);
  // The note holds only while the console still reads the old address: once
  // restarted, it reads the domain (data.host) and nothing is left to do.
  const restartLeft = success && last?.note && last.domain !== data?.host ? last.note : null;
  const failure = !busy && last && (last.state === "failed" || last.state === "refused" || last.state === "interrupted") && data?.canAdd ? last : null;
  const target = wait?.domain || domain;

  return (
    <ServerFrame title="Domain and certificate" onServer={(s) => setCacheOn(s.cache != null)}>
      <div className="flex flex-col gap-5">
        {err && !wait && <p className="m-0 text-t2">{`Could not read: ${err}`}</p>}
        <div role="status" className="flex flex-col gap-3 empty:absolute">
          {notice && <Callout tone="err"><span className="[overflow-wrap:anywhere]">{notice}</span></Callout>}
          {success && last && (
            <Callout tone="ok" title={`The server now uses ${last.domain}.`}>
              {restartLeft && (
                <div className="mb-2">
                  <p className="m-0 text-t1 [overflow-wrap:anywhere]">{restartLeft}</p>
                  <CommandBlock cmd={RESTART_CMD} />
                </div>
              )}
              <p className="m-0">Applications still using the IP address keep working (encrypted, not verified). Update their URLs to verify the server.</p>
              {cacheOn && <p className="mt-1 mb-0 text-t1">{CACHE_NOTE}</p>}
              <Link to="/" className={buttonClass({ variant: "link", className: "mt-1.5 font-medium text-t1" })}>Get the new connection URLs</Link>
            </Callout>
          )}
          {failure && <Failure last={failure} />}
        </div>
        {data && <Current data={data} />}
        {data?.canAdd && !restartLeft && (
          <section aria-labelledby="dom-add">
            <Surface>
              <CardHeader titleAs="h2" id="dom-add" title="Add a domain" actions="applications can then verify this server" />
              <form onSubmit={submit}>
                <Step n={1} title="Your domain" done={valid}>
                  <Field label="Domain" hint="A name you own, for example db.example.com. It cannot be changed afterwards." className="max-w-[420px]">
                    <Input
                      value={input}
                      onChange={(e) => setInput(e.target.value)}
                      placeholder="db.example.com"
                      autoComplete="off"
                      autoCapitalize="off"
                      spellCheck={false}
                      disabled={busy}
                    />
                  </Field>
                </Step>
                <Step n={2} title="DNS record" done={checked?.ok}>
                  {valid ? (
                    <>
                      <p className="m-0 text-t2">At your DNS provider, create this record, then check it. The change can take a few minutes to show.</p>
                      <ul aria-label="DNS records to create" className="m-0 mt-2.5 list-none overflow-hidden rounded-md border border-line-2 bg-bg-alt p-0">
                        {data.records.map((r) => <RecordRow key={r.type} r={r} domain={domain} />)}
                      </ul>
                      <p className="mt-2 mb-0 text-[12px] text-t3">With Cloudflare, set the record to DNS only (grey cloud): the proxy does not carry database connections.</p>
                    </>
                  ) : (
                    <p className="m-0 text-t3">The record to create appears once the domain is typed.</p>
                  )}
                  <div className="mt-3">
                    <Button type="button" size="sm" disabled={!valid || checking || busy} onClick={() => void runCheck()}>
                      {checking ? <><Spinner /> Checking…</> : "Check DNS"}
                    </Button>
                  </div>
                  {checked && <CheckLine c={checked} />}
                </Step>
                <Step n={3} title="Certificate">
                  <p className="m-0 text-t2">
                    Basalith asks Let's Encrypt for a certificate (port 80 must be open), then PgBouncer switches to it without cutting connections. The console restarts at the end.
                  </p>
                  <Callout tone="info" className="mt-3">
                    {data.pinnedNote}
                    {cacheOn && <p className="mt-1 mb-0">{CACHE_NOTE}</p>}
                  </Callout>
                  <div className="mt-3 flex flex-wrap items-center gap-3">
                    <Button type="submit" variant="primary" disabled={!checked?.ok || busy || domain !== check?.domain}>
                      Get the certificate
                    </Button>
                    {wait && (
                      <span className="flex items-center gap-2 text-t2">
                        <Spinner />
                        {`Getting the certificate for ${target}. This can take a few minutes.`}
                      </span>
                    )}
                  </div>
                </Step>
              </form>
            </Surface>
          </section>
        )}
      </div>
    </ServerFrame>
  );
}
