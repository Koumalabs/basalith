import { useId, useState, type ReactNode } from "react";
import { Pencil } from "lucide-react";
import type { PoolBound, PoolReport, PoolSettingsView, PoolUsage, PoolValues } from "../../api-types";
import { Button, Callout, Card, CardHeader, Input, Segmented, cn } from "../../ui";
import { connections, num } from "./num";
import { RestartPanel, parseCount } from "./RestartPanel";
import { budgetWith, isBudgetRefusal, refusalOf } from "./settingsBudget";
import { SettingsOutcome, sentence } from "./SettingsOutcome";
import type { PoolSettingsState } from "./usePoolSettings";

// What a change costs: PgBouncer reloads its configuration without cutting
// anyone off (said once, in the note under the rows); max_connections only
// changes when Postgres restarts, the one row that carries its cost.
const sessionCost = "In session mode, each client keeps its server connection as long as it stays connected: the pool fills up faster.";
const ROW = "grid grid-cols-[minmax(0,1fr)_auto] items-center gap-4 border-b border-line px-4 py-3";
const CHIP = "rounded-xs px-1.5 py-px text-[11.5px] font-normal";

type Row = { key: string; title: string; scope: string; desc: ReactNode; value: string; cost?: string; action?: ReactNode };
type Draft = { size: string; reserve: string; mode: string; clients: string };
type Ready = { view: PoolSettingsView; cur: PoolValues; usage: PoolUsage };

// The settings that govern the pool: their scope (each database or the whole
// server) and what changing them costs. "Edit" turns the four PgBouncer
// settings into fields; "Change the maximum" opens a separate dialog. Never
// both together: a change without a cut must not be able to carry a restart.
export function PoolSettings({ report, settings }: { report: PoolReport; settings: PoolSettingsState }) {
  const id = useId();
  const [open, setOpen] = useState<"read" | "edit" | "max">("read");
  const [draft, setDraft] = useState<Draft | null>(null);
  const { view, phase } = settings;
  const busy = phase === "sending" || phase === "waiting";
  const ready: Ready | null = view?.values && view.digests && view.usage ? { view, cur: view.values, usage: view.usage } : null;
  const why = !view ? (settings.error ? `Could not read the settings: ${settings.error}` : null)
    : !view.values || !view.digests ? "pgbouncer.ini or basalith.conf cannot be read: the settings cannot be changed. Run \"sudo basalith doctor\"."
      : !view.usage ? "Postgres is not answering: the settings cannot be changed for now." : null;

  const startEdit = () => {
    if (!ready) return;
    const c = ready.cur;
    setDraft({ size: String(c.size), reserve: String(c.reserve), mode: c.mode, clients: String(c.clients) });
    setOpen("edit");
  };
  const submit = async (want: PoolValues, restart: boolean) => {
    if (await settings.submit(want, restart)) setOpen("read");
  };

  return (
    <div className="flex min-w-0 flex-col gap-3.5">
      <SettingsOutcome settings={settings} />
      <Card role="region" aria-labelledby={id}>
        <CardHeader
          title="Pool settings"
          titleAs="h2"
          id={id}
          className="flex-wrap"
          actions={open === "read" ? (
            <Button size="sm" disabled={!ready || busy} onClick={startEdit}>
              <Pencil size={13} strokeWidth={1.7} aria-hidden="true" />Edit
            </Button>
          ) : undefined}
        />
        {open === "edit" && ready && draft ? (
          <EditForm ready={ready} draft={draft} setDraft={setDraft} busy={busy} onCancel={() => setOpen("read")} onSubmit={(w) => submit(w, false)} />
        ) : (
          <ReadRows report={report} view={view} canChange={!!ready && !busy} restarting={settings.restarting} onMax={() => setOpen("max")} />
        )}
        {open !== "edit" && (
          <div className="rounded-b-md bg-bg-alt px-4 py-2.5 text-[12.5px] text-t2">
            {why && <p className="mt-0 mb-1 text-t1">{why}</p>}
            <p className="m-0">
              Pool size, reserve, mode and max clients: PgBouncer reloads its configuration, nobody is cut off. The Postgres maximum needs a restart: {ready?.cur.mode === "transaction" ? "requests through PgBouncer wait a few seconds, none is refused." : "all databases are cut off for a few seconds."}
            </p>
            <p className="mt-1 mb-0">The values are kept in basalith.conf: "sudo basalith install" takes them over as they are.</p>
          </div>
        )}
      </Card>
      {open === "max" && ready && (
        <RestartPanel view={ready.view} cur={ready.cur} usage={ready.usage} busy={busy} onClose={() => setOpen("read")} onSubmit={(w) => submit(w, true)} />
      )}
    </div>
  );
}

function ReadRows({ report, view, canChange, restarting, onMax }: {
  report: PoolReport; view: PoolSettingsView | null; canChange: boolean; restarting: boolean; onMax: () => void;
}) {
  const { config: c, postgres: pg } = report;
  // The values of basalith.conf (settings read); failing that, those of the pool report.
  const sv = view?.values;
  const v = (n: string) => (c.read ? n : "unreadable");
  const rows: Row[] = [
    { key: "pool", title: "Pool size", scope: "for each database", desc: c.read && c.serverIdleTimeoutSeconds > 0
      ? `The most connections a pool opens to Postgres; those idle for ${num(c.serverIdleTimeoutSeconds)} s are closed. One pool per database and per account.`
      : "The most connections a pool opens to Postgres. One pool per database and per account.", value: sv ? num(sv.size) : v(num(c.poolSize)) },
    { key: "reserve", title: "Reserve", scope: "for each database", desc: c.read ? `Extra connections, opened when a client waits more than ${num(c.reserveTimeoutSeconds)} s.` : "Extra connections, opened when a client waits.", value: sv ? num(sv.reserve) : v(num(c.reservePoolSize)) },
    { key: "mode", title: "Mode", scope: "whole server", desc: "Transaction shares better; session keeps the connection for a client. The migrations access stays in session mode.", value: sv ? sv.mode : v(c.mode) },
    { key: "clients", title: "Max clients", scope: "whole server", desc: "Connections the pooler accepts, all databases together.", value: sv ? num(sv.clients) : v(num(c.maxClientConn)) },
    { key: "max", title: "Postgres maximum", scope: "whole server",
      desc: restarting ? "Applying the change." : <><span className="font-mono">max_connections</span>. Changing it restarts Postgres: a cut of a few seconds.</>,
      value: num(sv ? sv.maxConnections : pg.max), cost: "restarts Postgres",
      action: <Button size="sm" disabled={!canChange} onClick={onMax}>Change the maximum</Button> },
  ];
  return (
    <ul className="m-0 list-none p-0">
      {rows.map((r) => (
        <li key={r.key} className={ROW}>
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2 font-medium">
              {r.title}
              <span className={cn(CHIP, "bg-surface-3 text-t3")}>{r.scope}</span>
              {r.cost && (
                <span className={cn(CHIP, "bg-warn-soft text-warn")}>
                  <span className="sr-only">Changing: </span>{r.cost}
                </span>
              )}
            </div>
            <div className="mt-0.5 text-[12px] text-t3">{r.desc}</div>
          </div>
          {r.action ? (
            <div className="flex items-center justify-end gap-2.5 max-sm:flex-col max-sm:items-end max-sm:gap-1.5">
              <span data-setting-value="" className="text-right text-[13px] font-medium tabular-nums">{r.value}</span>
              {r.action}
            </div>
          ) : (
            <span data-setting-value="" className="text-right text-[13px] font-medium tabular-nums">{r.value}</span>
          )}
        </li>
      ))}
    </ul>
  );
}

const between = (b: PoolBound) => `From ${num(b.min)} to ${num(b.max)}.`;

function EditForm({ ready, draft, setDraft, busy, onCancel, onSubmit }: {
  ready: Ready; draft: Draft; setDraft: (d: Draft) => void; busy: boolean; onCancel: () => void; onSubmit: (w: PoolValues) => Promise<void>;
}) {
  const { view, cur, usage } = ready;
  const want: PoolValues = { size: parseCount(draft.size), reserve: parseCount(draft.reserve), mode: draft.mode, clients: parseCount(draft.clients), maxConnections: cur.maxConnections };
  const refusal = refusalOf(cur, want, usage, view);
  const counted = Number.isInteger(want.size) && Number.isInteger(want.reserve);
  const b = budgetWith(want, usage);
  const over = counted && b.total > b.available;
  const blocked = refusal !== null && refusal.kind !== "nothing";
  const hint = refusal && blocked
    ? isBudgetRefusal(refusal) ? "Lower the pool size or the reserve, or raise the Postgres maximum first." : sentence(refusal.message)
    : refusal?.kind === "nothing" ? "Nothing to change: edit a value to apply."
    : draft.mode === "session" && cur.mode !== "session"
      ? "Reloaded without a cut: open connections finish in transaction mode, new ones go to session mode."
      : "Reloaded without a cut: nobody is disconnected.";
  const set = (k: keyof Draft) => (s: string) => setDraft({ ...draft, [k]: s });
  const bd = view.bounds;

  return (
    <>
      <ul className="m-0 list-none p-0">
        <EditRow title="Pool size" scope="for each database" desc={`The most connections a pool opens to Postgres. ${between(bd.size)}`}
          before={want.size !== cur.size ? num(cur.size) : null}>
          <NumberField label="Pool size" value={draft.size} onChange={set("size")} />
        </EditRow>
        <EditRow title="Reserve" scope="for each database" desc={`Extra connections, opened when a client waits. ${between(bd.reserve)}`}
          before={want.reserve !== cur.reserve ? num(cur.reserve) : null}>
          <NumberField label="Reserve" value={draft.reserve} onChange={set("reserve")} />
        </EditRow>
        <EditRow title="Mode" scope="whole server" desc="Transaction shares better; session keeps the connection for a client."
          before={draft.mode !== cur.mode ? cur.mode : null}
          extra={draft.mode === "session" && (
            <Callout tone="warn" title="What session mode costs" className="mt-2">{sessionCost}</Callout>
          )}>
          <Segmented aria-label="Mode" value={draft.mode} onChange={set("mode")} options={view.modes.map((m) => ({ value: m, label: m }))} />
        </EditRow>
        <EditRow title="Max clients" scope="whole server" desc={`Connections the pooler accepts, all databases together. ${between(bd.clients)}`}
          before={want.clients !== cur.clients ? num(cur.clients) : null}>
          <NumberField label="Max clients" value={draft.clients} onChange={set("clients")} />
        </EditRow>
        <li className={cn(ROW, "max-sm:px-3.5")}>
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2 font-medium text-t2">
              Postgres maximum<span className={cn(CHIP, "bg-surface-3 text-t3")}>whole server</span>
            </div>
            <div className="mt-0.5 text-[12px] text-t3">Changed separately, with "Change the maximum".</div>
          </div>
          <span data-setting-value="" className="text-right text-[13px] font-medium text-t2 tabular-nums">{num(cur.maxConnections)}</span>
        </li>
      </ul>
      <div className="px-4 py-3 max-sm:px-3.5">
        {counted ? (
          <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 tabular-nums">
            <b className={cn("font-medium", over && "text-warn")}>
              {over
                ? `The pools could open ${connections(b.total)}, Postgres accepts ${num(b.available)}`
                : `The pools could open ${connections(b.total)} out of ${num(b.available)}`}
            </b>
            <span className="text-[12px] text-t3">{over ? `over by ${num(b.total - b.available)}` : `${num(b.available - b.total)} spare`}</span>
          </div>
        ) : (
          <p className="m-0 text-t2">The budget is computed once the size and the reserve are filled in.</p>
        )}
        {counted && <BudgetLine total={b.total} available={b.available} max={want.maxConnections} />}
        <div className="mt-3 flex flex-wrap items-center gap-x-2.5 gap-y-2">
          <span className={cn("mr-auto text-[12px]", blocked ? "text-warn" : "text-t3")}>{hint}</span>
          <div className="ml-auto flex gap-1.5 max-sm:w-full max-sm:justify-end">
            <Button variant="ghost" size="sm" onClick={onCancel} disabled={busy}>Cancel</Button>
            <Button variant="primary" size="sm" disabled={refusal !== null || busy} loading={busy} onClick={() => void onSubmit(want)}>Apply</Button>
          </div>
        </div>
      </div>
    </>
  );
}

function EditRow({ title, scope, desc, before, extra, children }: {
  title: string; scope: string; desc: string; before: string | null; extra?: ReactNode; children: ReactNode;
}) {
  return (
    <li className={cn(ROW, extra && "items-start", "max-sm:grid-cols-1 max-sm:gap-3 max-sm:px-3.5")}>
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-2 font-medium">
          {title}<span className={cn(CHIP, "bg-surface-3 text-t3")}>{scope}</span>
        </div>
        <div className="mt-0.5 text-[12px] text-t3">{desc}</div>
        {extra}
      </div>
      <div className="flex flex-col items-end gap-[3px] max-sm:flex-row max-sm:items-center max-sm:justify-start max-sm:gap-2.5">
        {children}
        {before !== null && <small className="text-[11.5px] whitespace-nowrap text-t3">before: <b className="font-medium text-t2">{before}</b></small>}
      </div>
    </li>
  );
}

function NumberField({ label, value, onChange }: { label: string; value: string; onChange: (s: string) => void }) {
  return (
    <Input
      aria-label={label}
      inputMode="numeric"
      autoComplete="off"
      value={value}
      onChange={(e) => onChange(e.target.value)}
      frameClassName="w-[92px]"
      className="text-right tabular-nums"
    />
  );
}

// The simple bar of the recomputed budget: what the pools would open, out of
// the Postgres maximum, the reserved slots at the end; full and yellow when
// the budget is exceeded. Widths as SVG attributes (no inline style).
function BudgetLine({ total, available, max }: { total: number; available: number; max: number }) {
  const m = Math.max(max, 1);
  const pct = (n: number) => Math.min(100, Math.max(0, (n / m) * 100));
  const over = total > available;
  const res = pct(max - available);
  return (
    <svg width="100%" height={8} aria-hidden="true" className="mt-2 block overflow-hidden rounded-xs">
      <rect width="100%" height={8} className="fill-surface-3" />
      {over ? <rect width="100%" height={8} className="fill-warn" /> : (
        <>
          <rect width={`${Math.min(pct(total), 100 - res)}%`} height={8} className="fill-brand-line" />
          {res > 0 && <rect x={`${100 - res}%`} width={`${res}%`} height={8} className="fill-line-3" />}
        </>
      )}
    </svg>
  );
}
