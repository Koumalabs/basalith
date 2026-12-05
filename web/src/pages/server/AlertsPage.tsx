import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { Button, Callout, Checkbox, Dialog, Label, Pill, Switch, inputClass } from "../../ui";
import { api, ApiError } from "../../api";
import type { AlertsChannel, AlertsOutcome, AlertsRequest, AlertsResponse } from "../../api-types";
import { formatAgo } from "../../format";
import { useVisiblePoll } from "../../useVisiblePoll";
import Card from "./Card";
import CommandBlock from "./CommandBlock";
import ServerFrame from "./ServerFrame";

const PATH = "/api/v1/server/alerts";
const REQUESTS = "/api/v1/server/alerts/requests";
// Outside a request: one read per minute, tab visible only.
const POLL_MS = 60_000;
// During a request: one read per second at most, 60 s at most. Root ignores
// a request older than 45 s: after 60 s, nothing was done.
const WAIT_STEP_MS = 1_000;
const WAIT_MAX_MS = 60_000;
const LOG_CMD = "sudo journalctl -u basalith-alerts-request";
const NO_ANSWER = `No answer from the server, nothing was done: look at "${LOG_CMD}"`;
const BUSY_ELSEWHERE = "A request is already in progress.";
const BUSY_TEXT = "in progress…";
const NOTE = "mt-2.5 mb-0 text-t3";

type Field = { label: string };
type ChannelDef = { id: AlertsChannel; title: string; fields: Field[] };
// Field order = order of the values sent (Discord: URL; Telegram: token
// then chat).
const CHANNELS: ChannelDef[] = [
  { id: "discord", title: "Discord", fields: [{ label: "Webhook URL" }] },
  {
    id: "telegram", title: "Telegram",
    fields: [{ label: "Bot token" }, { label: "Chat ID" }],
  },
];

// Request being awaited: `key` names the control that started it (empty:
// request found in progress when the page opened).
type Wait = { id: string; since: number; key: string };
type Notice = { tone: "ok" | "err"; text: string; cmd?: string };

function errorText(e: unknown): string {
  if (e instanceof ApiError) return e.code === "request_pending" ? BUSY_ELSEWHERE : e.message;
  return "Unexpected error.";
}

// Form of a channel. The values live only here: the parent remounts the form
// (key) after a successful save, which clears them.
function ChannelForm({ def, first, disabled, busy, onSave }: {
  def: ChannelDef;
  first: boolean;
  disabled: boolean;
  busy: boolean;
  onSave: (values: string[], watch: boolean) => void;
}) {
  const uid = useId();
  const [values, setValues] = useState<string[]>(() => def.fields.map(() => ""));
  const [watch, setWatch] = useState(true);
  const complete = values.every((v) => v.trim() !== "");

  function submit(e: FormEvent) {
    e.preventDefault();
    if (!complete || disabled) return;
    onSave(values, first && watch);
  }

  return (
    <form className="mt-2.5 flex flex-wrap items-end gap-x-3 gap-y-1" onSubmit={submit}>
      {def.fields.map((f, i) => (
        <div className="flex min-w-0 flex-[1_1_220px] flex-col gap-1.5" key={f.label}>
          <label htmlFor={`${uid}-${i}`}><Label as="span">{f.label}</Label></label>
          <input
            id={`${uid}-${i}`}
            className={inputClass({ className: "w-full" })}
            type="password"
            autoComplete="off"
            autoCapitalize="off"
            spellCheck={false}
            value={values[i]}
            disabled={disabled}
            onChange={(e) => setValues((vs) => vs.map((v, j) => (j === i ? e.target.value : v)))}
          />
        </div>
      ))}
      <div className="flex items-center gap-3 pb-1 max-[720px]:w-full max-[720px]:justify-between">
        {first && (
          <Checkbox
            checked={watch}
            disabled={disabled}
            onChange={(e) => setWatch(e.target.checked)}
            label={<span className="text-t2">Turn on monitoring</span>}
          />
        )}
        <Button type="submit" variant="primary" size="sm" disabled={!complete || disabled}>
          {busy ? BUSY_TEXT : "Save"}
        </Button>
      </div>
    </form>
  );
}

function LastTest({ o }: { o: AlertsOutcome }) {
  return (
    <p className="mt-2.5 mb-0 text-t3 [overflow-wrap:anywhere]">
      <Label as="span" dim className="mr-2 inline">Last test</Label>
      <span className={o.ok ? "text-brand" : "text-err-text"}>{o.message}</span>
      {" · "}
      <time dateTime={o.at}>{formatAgo(o.at, new Date())}</time>
    </p>
  );
}

// Confirmation before removing the last channel: monitoring is turned off
// with it (without a channel, the module is of no use).
function RemoveLastDialog({ title, onCancel, onConfirm }: { title: string; onCancel: () => void; onConfirm: () => void }) {
  return (
    <Dialog
      open
      onClose={onCancel}
      tone="danger"
      title={`Remove ${title}?`}
      footer={
        <>
          <Button onClick={onCancel}>Cancel</Button>
          <Button variant="danger-solid" onClick={onConfirm}>Remove and turn off monitoring</Button>
        </>
      }
    >
      <p className="m-0 text-t2">This is the last channel: monitoring will be turned off and no alert will be sent.</p>
    </Dialog>
  );
}

// Server Alerts page: monitoring, Discord and Telegram. The console files a
// request; root applies it and writes the result, which the page reads.
// Secrets are never shown again.
export default function AlertsPage() {
  const [data, setData] = useState<AlertsResponse | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [sending, setSending] = useState<string | null>(null);
  const [wait, setWait] = useState<Wait | null>(null);
  const [notice, setNotice] = useState<Notice | null>(null);
  const [confirm, setConfirm] = useState<ChannelDef | null>(null);
  // Generation of each channel form: changed after a successful save, it
  // clears the fields.
  const [gen, setGen] = useState<Record<string, number>>({});
  // True from a filing until its result: the per-minute read stays quiet.
  const busyRef = useRef(false);

  useVisiblePoll(async (signal, poll) => {
    if (busyRef.current) return;
    try {
      const r = await api.get<AlertsResponse>(PATH, { signal, poll });
      if (signal.aborted) return;
      setData(r);
      setErr(null);
      if (r.pending && !busyRef.current) {
        busyRef.current = true;
        setWait({ id: r.pending, since: Date.now(), key: "" });
      }
    } catch (e) {
      if (signal.aborted) return;
      setErr(errorText(e));
    }
  }, "server-alerts", true, POLL_MS);

  // Waiting for a result: one read per second, one after the other, until the
  // result that carries the ID or until 60 s.
  useEffect(() => {
    if (!wait) return;
    const ctl = new AbortController();
    let timer: ReturnType<typeof setTimeout> | null = null;
    const done = (n: Notice) => {
      busyRef.current = false;
      setWait(null);
      setNotice(n);
    };
    const step = async () => {
      try {
        const r = await api.get<AlertsResponse>(PATH, { signal: ctl.signal, poll: true });
        if (ctl.signal.aborted) return;
        setData(r);
        setErr(null);
        const o = r.last;
        if (o && o.id === wait.id) {
          if (o.ok && o.action === "configure" && o.channel) {
            const ch = o.channel;
            setGen((g) => ({ ...g, [ch]: (g[ch] ?? 0) + 1 }));
          }
          done({ tone: o.ok ? "ok" : "err", text: o.message });
          return;
        }
      } catch (e) {
        if (ctl.signal.aborted) return;
        setErr(errorText(e));
      }
      if (Date.now() - wait.since >= WAIT_MAX_MS) {
        done({ tone: "err", text: NO_ANSWER, cmd: LOG_CMD });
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

  const busy = sending !== null || wait !== null;
  const busyKey = sending ?? wait?.key ?? null;

  async function send(key: string, body: AlertsRequest) {
    if (busyRef.current) return;
    busyRef.current = true;
    setSending(key);
    setNotice(null);
    try {
      const r = await api.post<{ id: string }>(REQUESTS, body);
      setWait({ id: r.id, since: Date.now(), key });
    } catch (e) {
      busyRef.current = false;
      setNotice({ tone: "err", text: errorText(e) });
    } finally {
      setSending(null);
    }
  }

  const unknown = data?.viewUnreadable ?? false;
  const channels = data && !unknown ? data.channels : [];
  const watch = data !== null && !unknown && data.watch;

  return (
    <ServerFrame title="Alerts">
      <div className="flex flex-col gap-5">
        {err && <p className="m-0 text-t2">{`Could not read: ${err}`}</p>}
        {/* Empty, the area stays in the tree (out of the flow, no display:none): its content is announced. */}
        <div role="status" className="empty:absolute">
          {wait && wait.key === "" && <p className="m-0 rounded-md bg-surface-2 px-3 py-2.5">A request is in progress…</p>}
          {/* Result: a flat tinted Callout (green or red), no border. */}
          {notice && (
            <Callout tone={notice.tone}>
              <span className="[overflow-wrap:anywhere]">{notice.text}</span>
              {notice.cmd && <CommandBlock cmd={notice.cmd} />}
            </Callout>
          )}
        </div>
        {data && (
          <>
            <Card id="alr-watch" title="Monitoring">
              <div className="px-4 pt-3.5 pb-4">
                <div className="flex flex-wrap items-center gap-x-3.5 gap-y-2">
                  <Switch
                    checked={watch}
                    disabled={busy || unknown || channels.length === 0}
                    onChange={(on) => void send("monitoring", { action: "watch", watch: on })}
                    label={<span className="font-medium">Monitoring (every 5 minutes)</span>}
                  />
                  <span className="text-t2">{busyKey === "monitoring" ? BUSY_TEXT : watch ? "on" : "off"}</span>
                </div>
                {unknown ? (
                  <p className={NOTE}>Channels unreadable: modules.json could not be read.</p>
                ) : channels.length === 0 && (
                  <p className={NOTE}>Save a channel first: without a channel, no alert can be sent.</p>
                )}
              </div>
            </Card>
            <Card id="alr-channels" title="Channels" aside="secrets are never shown again">
              <div className="grid gap-3 p-4">
                {CHANNELS.map((def) => {
                  const configured = channels.includes(def.id);
                  const k = (a: string) => `${def.id}:${a}`;
                  const test = data.tests[def.id];
                  return (
                    <section className="min-w-0 rounded-md bg-bg-alt px-4 py-3.5" aria-labelledby={`alr-${def.id}`} key={def.id}>
                      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
                        <h3 id={`alr-${def.id}`} className="m-0 text-[14px] font-medium">{def.title}</h3>
                        {unknown ? (
                          <Pill tone="mute">unknown state</Pill>
                        ) : configured ? (
                          <Pill tone="ok">configured</Pill>
                        ) : (
                          <Pill tone="mute">not configured</Pill>
                        )}
                        {configured && (
                          <div className="ml-auto flex gap-2 max-[720px]:ml-0 max-[720px]:w-full">
                            <Button
                              size="sm"
                              disabled={busy}
                              onClick={() => void send(k("test"), { action: "test", channel: def.id })}
                            >
                              {busyKey === k("test") ? BUSY_TEXT : "Send a test message"}
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              className="text-err-text enabled:hover:bg-err-soft enabled:hover:text-err-text"
                              disabled={busy}
                              onClick={() => {
                                if (channels.length === 1) setConfirm(def);
                                else void send(k("remove"), { action: "remove", channel: def.id });
                              }}
                            >
                              {busyKey === k("remove") ? BUSY_TEXT : "Remove"}
                            </Button>
                          </div>
                        )}
                      </div>
                      {/* One webhook (or bot) per channel: once configured, remove it before entering another. */}
                      {!configured && <ChannelForm
                        key={gen[def.id] ?? 0}
                        def={def}
                        first={!unknown && channels.length === 0}
                        disabled={busy}
                        busy={busyKey === k("configure")}
                        onSave={(values, on) => void send(k("configure"), {
                          action: "configure", channel: def.id, values, ...(on ? { watch: true } : {}),
                        })}
                      />}
                      {configured && test && <LastTest o={test} />}
                    </section>
                  );
                })}
              </div>
            </Card>
          </>
        )}
      </div>
      {confirm && (
        <RemoveLastDialog
          title={confirm.title}
          onCancel={() => setConfirm(null)}
          onConfirm={() => {
            const def = confirm;
            setConfirm(null);
            void send(`${def.id}:remove`, { action: "remove", channel: def.id, watch: false });
          }}
        />
      )}
    </ServerFrame>
  );
}
