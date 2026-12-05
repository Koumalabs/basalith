import { useState } from "react";
import { Link, useParams } from "react-router";
import { PowerOff } from "lucide-react";
import type { DbTrigger, DbTriggerList } from "../../api-types";
import { cn, Table, Td, Th } from "../../ui";
import { AttentionList } from "./Attention";
import { DefinitionPane } from "./DefinitionPane";
import { tableLabel } from "./findings";
import { ListTools, matches, pickSchema, ROW_BUTTON } from "./ListTools";
import { schemasOf } from "./schemas";
import { StructurePage } from "./StructurePage";
import { useDbRead } from "./useDbRead";

const MONO = "font-mono text-[12px]";
const LINK = "font-mono text-[12px] text-t1 underline decoration-line-3 underline-offset-[3px] hover:decoration-t3";

const key = (t: DbTrigger) => `${t.schema}.${t.table}.${t.name}`;
// Disabled: neither enabled, nor reserved for the replica (ENABLE REPLICA).
const disabled = (t: DbTrigger) => !t.enabled && !t.replicaOnly;
const stateLabel = (t: DbTrigger) => (t.enabled ? "enabled" : t.replicaOnly ? "replica only" : "disabled");

export const moment = (t: DbTrigger) => `${t.timing} ${t.events.join(" OR ")}`;

function headline(list: DbTriggerList): string {
  const n = list.triggers.length;
  const off = list.triggers.filter(disabled).length;
  const replica = list.triggers.filter((t) => t.replicaOnly).length;
  const head = `${n} ${n === 1 ? "trigger" : "triggers"}`;
  const parts = [
    off > 0 && `${off} disabled`,
    replica > 0 && `${replica} on replica only`,
  ].filter(Boolean);
  return parts.length === 0 ? `${head}.` : `${head}, including ${parts.join(" and ")}.`;
}

function TriggersView({ project }: { project: string }) {
  const read = useDbRead<DbTriggerList>(project, "triggers");
  const [query, setQuery] = useState("");
  const [schema, setSchema] = useState<string | null>(null);
  const [chosen, setChosen] = useState<string | null>(null);
  const list = read.data;
  const schemas = list ? schemasOf(list.triggers) : [];
  const current = pickSchema(schemas, schema);
  const shown = (list?.triggers ?? []).filter((t) => t.schema === current && matches(query, t.name, t.table, t.functionName));
  const selected = list?.triggers.find((t) => key(t) === chosen) ?? null;
  const base = `/projects/${encodeURIComponent(project)}/structure/functions`;

  return (
    <StructurePage title="Triggers" line={list ? headline(list) : null} read={read} truncated={list?.truncated}>
      {list && (
        <>
          <AttentionList
            items={list.triggers.filter(disabled).map((t) => ({
              key: key(t), icon: PowerOff, title: "A disabled trigger", target: t.name,
              text: `disabled on ${tableLabel(t.schema, t.table)}, it no longer runs.`,
              action: "View definition", onAction: () => setChosen(key(t)),
            }))}
          />
          <div className={cn("grid gap-4", selected && "min-[1100px]:grid-cols-[minmax(0,1fr)_420px]")}>
            <div className="min-w-0">
              <ListTools search={query} onSearch={setQuery} placeholder="Search for a trigger" schemas={schemas} schema={current} onSchema={setSchema} />
              {shown.length === 0 ? (
                <p className="m-0 py-3 text-t2">{list.triggers.length === 0 ? "No trigger in this database." : "No trigger matches."}</p>
              ) : (
                <div className="overflow-x-auto">
                  <Table aria-label="Triggers">
                    <thead>
                      <tr>{["Trigger", "Table", "When", "For each", "Function", "State"].map((h) => <Th key={h} scope="col">{h}</Th>)}</tr>
                    </thead>
                    <tbody>
                      {shown.map((t) => (
                        <tr key={key(t)} onClick={() => setChosen(key(t))} className={cn("cursor-pointer", chosen === key(t) && "bg-surface-3")}>
                          <Td className={MONO}>
                            <button type="button" aria-pressed={chosen === key(t)} className={ROW_BUTTON} onClick={(e) => { e.stopPropagation(); setChosen(key(t)); }}>
                              {t.name}
                            </button>
                          </Td>
                          <Td className={MONO}>{t.table}</Td>
                          <Td className={cn(MONO, "text-t2")}>{moment(t)}</Td>
                          <Td className="text-t2">{t.forEach === "ROW" ? "row" : "statement"}</Td>
                          <Td>
                            <Link className={LINK} to={`${base}?f=${encodeURIComponent(t.functionKey)}`} onClick={(e) => e.stopPropagation()}>
                              {t.functionName}
                            </Link>
                          </Td>
                          <Td className="whitespace-nowrap">{disabled(t) ? <span className="text-warn">disabled</span> : <span className="text-t3">{stateLabel(t)}</span>}</Td>
                        </tr>
                      ))}
                    </tbody>
                  </Table>
                </div>
              )}
            </div>
            {selected && (
              <DefinitionPane
                title={selected.name}
                meta={`${moment(selected)} on ${tableLabel(selected.schema, selected.table)}, for each ${selected.forEach === "ROW" ? "row" : "statement"}${selected.enabled ? "" : `, ${stateLabel(selected)}`}`}
                sql={`${selected.definition};`}
                onClose={() => setChosen(null)}
              />
            )}
          </div>
        </>
      )}
    </StructurePage>
  );
}

export default function TriggersPage() {
  const { name } = useParams();
  if (!name) return null;
  return <TriggersView key={name} project={name} />;
}
