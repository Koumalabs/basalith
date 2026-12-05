import { useState } from "react";
import { useParams, useSearchParams } from "react-router";
import { ShieldAlert } from "lucide-react";
import type { DbFunction, DbFunctionList } from "../../api-types";
import { cn, Table, Td, Th } from "../../ui";
import { AttentionList } from "./Attention";
import { DefinitionPane } from "./DefinitionPane";
import { ListTools, matches, pickSchema, ROW_BUTTON } from "./ListTools";
import { schemasOf } from "./schemas";
import { StructurePage } from "./StructurePage";
import { useDbRead } from "./useDbRead";

const MONO = "font-mono text-[12px]";
const VOLATILITY: Record<DbFunction["volatility"], string> = { immutable: "immutable", stable: "stable", volatile: "volatile" };

// The key of a function comes from Go (schema.name(types)): two overloads
// each have their own, in the address (?f=) as in the table.
const signature = (f: DbFunction) => `${f.name}(${f.arguments})`;

function headline(list: DbFunctionList): string {
  const n = list.functions.length;
  const definers = list.functions.filter((f) => f.securityDefiner).length;
  const head = `${n} ${n === 1 ? "function" : "functions"}`;
  if (definers === 0) return `${head}.`;
  return `${head}, including ${definers} that ${definers === 1 ? "runs" : "run"} with the privileges of ${definers === 1 ? "its" : "their"} owner.`;
}

function FunctionsView({ project }: { project: string }) {
  const read = useDbRead<DbFunctionList>(project, "functions");
  const [params, setParams] = useSearchParams();
  const [query, setQuery] = useState("");
  const [schema, setSchema] = useState<string | null>(null);
  const list = read.data;
  const chosen = params.get("f");
  const selected = list?.functions.find((f) => f.key === chosen) ?? null;
  const schemas = list ? schemasOf(list.functions) : [];
  // A function named by the address fixes the displayed schema.
  const current = pickSchema(schemas, schema ?? selected?.schema ?? null);
  const shown = (list?.functions ?? []).filter((f) => f.schema === current && matches(query, f.name, f.arguments, f.language));
  const choose = (key: string | null) => setParams(key ? { f: key } : {}, { replace: true });

  return (
    <StructurePage title="Functions" line={list ? headline(list) : null} read={read} truncated={list?.truncated}>
      {list && (
        <>
          <AttentionList
            items={list.functions.filter((f) => f.securityDefiner).map((f) => ({
              key: f.key, icon: ShieldAlert, title: "A security definer function", target: signature(f),
              text: "runs with the privileges of its owner; check who can call it.",
              action: "View definition", onAction: () => choose(f.key),
            }))}
          />
          <div className={cn("grid gap-4", selected && "min-[1100px]:grid-cols-[minmax(0,1fr)_420px]")}>
            <div className="min-w-0">
              <ListTools search={query} onSearch={setQuery} placeholder="Search for a function" schemas={schemas} schema={current} onSchema={setSchema} />
              {shown.length === 0 ? (
                <p className="m-0 py-3 text-t2">{list.functions.length === 0 ? "No function in this database." : "No function matches."}</p>
              ) : (
                <div className="overflow-x-auto">
                  <Table aria-label="Functions">
                    <thead>
                      <tr>{["Signature", "Result", "Language", "Security", "Volatility"].map((h) => <Th key={h} scope="col">{h}</Th>)}</tr>
                    </thead>
                    <tbody>
                      {shown.map((f) => {
                        const key = f.key;
                        return (
                          <tr key={key} onClick={() => choose(key)} className={cn("cursor-pointer", chosen === key && "bg-surface-3")}>
                            <Td className={MONO}>
                              <button type="button" aria-pressed={chosen === key} className={ROW_BUTTON} onClick={(e) => { e.stopPropagation(); choose(key); }}>
                                {signature(f)}
                              </button>
                            </Td>
                            <Td className={cn(MONO, "text-t2")}>{f.kind === "procedure" ? "procedure" : f.result}</Td>
                            <Td className={MONO}>{f.language}</Td>
                            <Td>{f.securityDefiner ? <span className="text-warn">definer</span> : <span className="text-t3">invoker</span>}</Td>
                            <Td className="text-t2">{VOLATILITY[f.volatility]}</Td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </Table>
                </div>
              )}
            </div>
            {selected && (
              <DefinitionPane
                title={selected.name}
                meta={`${selected.kind === "procedure" ? "procedure" : "function"} ${selected.language}, ${VOLATILITY[selected.volatility]}${selected.securityDefiner ? ", definer" : ""}`}
                sql={selected.definition.trimEnd()}
                onClose={() => choose(null)}
              />
            )}
          </div>
        </>
      )}
    </StructurePage>
  );
}

export default function FunctionsPage() {
  const { name } = useParams();
  if (!name) return null;
  return <FunctionsView key={name} project={name} />;
}
