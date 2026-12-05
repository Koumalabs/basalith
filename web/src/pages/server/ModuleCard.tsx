import type { InventoryModule, InventoryService } from "../../api-types";
import { Pill } from "../../ui";
import CommandBlock from "./CommandBlock";
import { moduleLine } from "./services";

const MODULE_ERRORS: Record<string, string> = {
  modules_unreadable: "Channels unreadable: modules.json could not be read.",
};

const P = "mt-1.5 mb-0 text-t2";

// Card of a module: state, sentence, what you must do yourself if it is
// disabled, its services, the command to enable or disable it.
export default function ModuleCard({ m, services, now }: { m: InventoryModule; services: InventoryService[]; now: number }) {
  const id = `mod-${m.name}`;
  const line = m.on ? moduleLine(m, services, now) : "No service while the module is disabled.";
  return (
    <article className="min-w-0 rounded-md border border-line-2 bg-bg-alt px-4 py-3.5" aria-labelledby={id}>
      <div className="flex items-center justify-between gap-2.5">
        <h3 id={id} className="m-0 text-[14px] font-medium">{m.title}</h3>
        {m.on ? <Pill tone="ok">Enabled</Pill> : <Pill tone="mute">Disabled</Pill>}
      </div>
      <p className={P}>{m.on ? m.whenOn : m.whenOff}</p>
      {!m.on && m.userMustDo !== "" && <p className="mt-1.5 mb-0 text-warn">{m.userMustDo}</p>}
      {line !== "" && <p className="mt-1.5 mb-0 font-mono text-[12px] text-t3 [overflow-wrap:anywhere]">{line}</p>}
      {m.name === "alerts" && m.on && (
        <p className={P}>
          {m.error
            ? MODULE_ERRORS[m.error] ?? `Channels unreadable (${m.error}).`
            : m.channels.length > 0 ? `Channels: ${m.channels.join(", ")}` : "No channel configured."}
        </p>
      )}
      <CommandBlock cmd={`sudo basalith module ${m.on ? "disable" : "enable"} ${m.name}`} />
    </article>
  );
}
