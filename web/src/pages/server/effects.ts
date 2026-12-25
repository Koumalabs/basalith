import type { UpdateComponent } from "../../api-types";

export const COMPONENT_LABELS = { postgres: "Postgres", pgbouncer: "PgBouncer", valkey: "Valkey" } as const;

// What the applications see of an update, for a service that restarts (or may
// restart) and for Basalith itself. short: on its row. text: in the dialog.
// cut: connections are lost, not only held.
export type Effect = { name: UpdateComponent["name"] | "basalith"; label: string; short: string; text: string; cut: boolean };

// In transaction mode PgBouncer holds the requests while Postgres restarts; in
// any other mode, or one that is not known, the databases are cut off.
export function effects(components: UpdateComponent[], poolMode: string | undefined): Effect[] {
  const held = poolMode === "transaction";
  const moved = components.filter((c) => c.kind !== "none");
  // PgBouncer restarts too: its clients lose their connection anyway.
  const pooler = moved.some((c) => c.name === "pgbouncer");
  const out = moved.map((c): Effect => {
    const label = COMPONENT_LABELS[c.name];
    const verb = c.kind === "unknown" ? "may restart" : "restarts";
    // Next to the name of the service.
    const Verb = c.kind === "unknown" ? "May restart" : "Restarts";
    switch (c.name) {
      case "postgres":
        return held
          ? {
              name: c.name, label, cut: false, short: `${verb}, requests wait a few seconds`,
              text: `${Verb}. ${pooler ? "Requests" : "Connections through PgBouncer are kept; requests"}, reads included, wait a few seconds. Called off if a transaction lasts more than 30\u00a0s or if a migration connection stays open.`,
            }
          : { name: c.name, label, cut: true, short: `${verb}, a few seconds of downtime`, text: `${Verb}: the databases are cut off for a few seconds and the applications reconnect.` };
      case "pgbouncer":
        return { name: c.name, label, cut: true, short: `${verb}, connections refused for a few seconds`, text: `${Verb}: open connections are closed, and new ones refused for a few seconds.` };
      case "valkey":
        return { name: c.name, label, cut: false, short: `${verb}, keys are kept`, text: `${Verb}. Writes wait while the keys are copied, then the cache does not answer for about 1\u00a0s. The keys are kept.` };
    }
  });
  const settings = held ? "requests wait a few seconds" : "the databases are cut off for a few seconds";
  out.push({
    name: "basalith", label: "Basalith", cut: false, short: "the console restarts",
    text: `The console restarts, this page waits for it.${moved.some((c) => c.name === "postgres") ? "" : ` If this version changes the Postgres settings, ${settings}.`}`,
  });
  return out;
}
