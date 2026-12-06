import { useEffect, useId, useRef, useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { flushSync } from "react-dom";
import { useLocation } from "react-router";
import { Check, Copy, MemoryStick, X } from "lucide-react";
import { api, ApiError } from "../../api";
import type { CacheConnection, Project } from "../../api-types";
import { useConnect } from "../../connect/ConnectContext";
import { Button, Card, CardBody, Dialog, Input, Label, PageError, cn } from "../../ui";
import { useCopy } from "../../useCopy";
import CommandBlock from "../server/CommandBlock";

const CACHE_ON_CMD = "sudo basalith module enable cache";

function errorText(e: unknown): string {
  return e instanceof ApiError ? e.message : "Unexpected error.";
}

// Removal of the cache, confirmed by typing the name (as for a deletion):
// the keys are erased and the applications lose their cache.
function RemoveCacheDialog({ name, onClose, onRemoved }: { name: string; onClose: () => void; onRemoved: () => void }) {
  const formId = useId();
  const hintId = useId();
  const sending = useRef(false);
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const { state: copied, copy } = useCopy({ resetMs: 1500 });
  const exact = typed === name;

  function close() {
    if (!sending.current) onClose();
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!exact || sending.current) return;
    sending.current = true;
    setBusy(true);
    setError(null);
    try {
      await api.del(`/api/v1/projects/${encodeURIComponent(name)}/cache`, { confirm: typed });
    } catch (err) {
      sending.current = false;
      setBusy(false);
      setError(errorText(err));
      return;
    }
    onRemoved();
  }

  const hint = exact
    ? "Exact name: removal is possible."
    : typed ? "Not the exact name yet." : "The button is enabled once the name matches.";

  return (
    <Dialog
      open
      onClose={close}
      closeDisabled={busy}
      tone="danger"
      icon={<MemoryStick size={18} strokeWidth={1.6} />}
      title={<>Remove the cache of <code className="font-mono break-all">{name}</code>?</>}
      description="The database stays. Its cache cannot be brought back."
      footer={
        <>
          <Button onClick={close} disabled={busy}>Cancel</Button>
          <Button type="submit" form={formId} variant="danger-solid" disabled={!exact || busy}>
            {busy ? "Removing…" : "Remove the cache"}
          </Button>
        </>
      }
    >
      <form id={formId} className="flex flex-col gap-4" onSubmit={(e) => void submit(e)}>
        <ul aria-label="What will be lost" className="m-0 flex list-none flex-col gap-1.5 p-0 text-t2">
          {[`Every key starting with ${name}:`, "The cache user and its password", "Open cache connections, cut right away"].map((t) => (
            <li key={t} className="flex items-center gap-2 [overflow-wrap:anywhere]">
              <X size={14} strokeWidth={1.6} aria-hidden className="shrink-0 text-err-text" />
              {t}
            </li>
          ))}
        </ul>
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
            size="lg"
            frameClassName="mt-1.5"
            className="font-mono placeholder:font-sans"
            aria-label={`To confirm, type ${name} below`}
            aria-describedby={hintId}
            placeholder={name}
            autoComplete="off"
            autoCapitalize="off"
            spellCheck={false}
            value={typed}
            onChange={(e) => setTyped(e.target.value)}
          />
          <p
            id={hintId}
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

type Done = "added" | "regenerated" | "removed" | null;
const DONE_TEXT: Record<Exclude<Done, null>, string> = {
  added: "Cache added: REDIS_URL is in the Connect panel, to copy into your applications.",
  regenerated: "Cache password regenerated: the new REDIS_URL is in the Connect panel, to copy into your applications.",
  removed: "Cache removed.",
};

// "Cache" section of the Settings: add the database's cache, regenerate its
// password, remove it. A password received here only goes to the Connect
// panel's state (openCache): no URL, no router state, no log.
export function CacheSettings({ name, project, moduleOn }: { name: string; project: Project; moduleOn: boolean }) {
  const { openCache } = useConnect();
  // What an action of this page decided, until the polled project says the same.
  const [has, setHas] = useState<boolean | null>(null);
  if (has !== null && !project.cacheUnknown && Boolean(project.cache) === has) setHas(null);
  const cache = has ?? (project.cacheUnknown ? null : Boolean(project.cache));

  const [confirming, setConfirming] = useState(false);
  const [removing, setRemoving] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState<Done>(null);
  const acting = useRef(false);
  const addRef = useRef<HTMLButtonElement>(null);
  const regenRef = useRef<HTMLButtonElement>(null);
  const sectionRef = useRef<HTMLElement>(null);

  // Arrival through "Regenerate it in Settings" of the cache in the Connect
  // panel: the section scrolls into view and its action takes focus.
  const location = useLocation();
  useEffect(() => {
    if (location.hash !== "#cache") return;
    sectionRef.current?.scrollIntoView?.({ block: "start" });
    (regenRef.current ?? addRef.current)?.focus();
  }, [location.key, location.hash]);

  // Add or regenerate: the new connection opens the panel. Focus first goes
  // to "Regenerate cache password", which the panel keeps as its opener.
  async function run(kind: "added" | "regenerated") {
    if (acting.current) return;
    acting.current = true;
    setBusy(true);
    setError("");
    setDone(null);
    const path = `/api/v1/projects/${encodeURIComponent(name)}/cache${kind === "regenerated" ? "/reset-password" : ""}`;
    try {
      const c = await api.post<CacheConnection>(path);
      flushSync(() => {
        setConfirming(false);
        setHas(true);
        setDone(kind);
      });
      regenRef.current?.focus();
      openCache(c);
    } catch (e) {
      setError(errorText(e));
    } finally {
      acting.current = false;
      setBusy(false);
    }
  }

  function removed() {
    flushSync(() => {
      setRemoving(false);
      setHas(false);
      setDone("removed");
    });
    addRef.current?.focus();
  }

  let text: ReactNode;
  if (!moduleOn) text = "The cache module is off. Turn it on on the server to give this database a Valkey cache:";
  else if (cache === null) text = "Valkey did not answer: whether this database has a cache is unknown for now. The page reads it again on its own.";
  else if (cache) text = <>This database has a Valkey cache. Its keys start with <code className="font-mono text-t1">{name}:</code></>;
  else text = <>A Valkey user for this database, with its own password. Its keys start with <code className="font-mono text-t1">{name}:</code></>;

  return (
    <section id="cache" ref={sectionRef} className="mt-4">
      <Card>
        <CardBody className="flex flex-col gap-3">
          <div>
            <Label as="h2" className="m-0">Cache</Label>
            <p className="mt-1.5 mb-0 text-t2 [overflow-wrap:anywhere]">{text}</p>
            {!moduleOn && <CommandBlock cmd={CACHE_ON_CMD} />}
          </div>
          {moduleOn && cache === false && (
            <div>
              <Button ref={addRef} disabled={busy} onClick={() => void run("added")}>{busy ? "Adding…" : "Add a cache"}</Button>
            </div>
          )}
          {moduleOn && cache === true && (
            <div>
              {!confirming ? (
                <div className="flex flex-wrap items-center gap-2">
                  <Button ref={regenRef} onClick={() => setConfirming(true)}>Regenerate cache password</Button>
                  <Button variant="danger" onClick={() => setRemoving(true)}>Remove the cache</Button>
                </div>
              ) : (
                // Confirmation in place, as for the database password (flat tint, no border).
                <div role="alertdialog" aria-labelledby="cache-regen-msg" className="rounded-md bg-warn-soft p-3">
                  <p id="cache-regen-msg" className="m-0 text-t1">The cache connections open with the old password will be cut.</p>
                  <div className="mt-3 flex items-center gap-2">
                    <Button disabled={busy} onClick={() => setConfirming(false)}>Cancel</Button>
                    <Button variant="primary" disabled={busy} onClick={() => void run("regenerated")}>Regenerate</Button>
                  </div>
                </div>
              )}
            </div>
          )}
          {moduleOn && (
            // Empty, the region stays in the tree (out of the flow): its content is announced.
            <p className="m-0 text-t2 empty:absolute" role="status">{done ? DONE_TEXT[done] : ""}</p>
          )}
          {error && <PageError>{error}</PageError>}
        </CardBody>
      </Card>
      {removing && <RemoveCacheDialog name={name} onClose={() => setRemoving(false)} onRemoved={removed} />}
    </section>
  );
}
