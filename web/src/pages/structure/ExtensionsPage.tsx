import { useState } from "react";
import { useParams } from "react-router";
import type { DbExtension, DbExtensionList } from "../../api-types";
import { Button, Table, Td, Th } from "../../ui";
import { ListTools, matches } from "./ListTools";
import { useOpenInEditor } from "./openInEditor";
import { ident } from "./sql";
import { StructurePage } from "./StructurePage";
import { useDbRead } from "./useDbRead";

const MONO = "font-mono text-[12px]";

export const createExtensionSql = (name: string) => `CREATE EXTENSION IF NOT EXISTS ${ident(name)};`;

function headline(list: DbExtensionList): string {
  const i = list.installed.length;
  const a = list.available.length;
  return `${i} ${i === 1 ? "extension" : "extensions"} installed, ${a} available on the server.`;
}

function ExtensionsView({ project }: { project: string }) {
  const read = useDbRead<DbExtensionList>(project, "extensions");
  const openInEditor = useOpenInEditor(project);
  const [query, setQuery] = useState("");
  const list = read.data;
  const keep = (e: DbExtension) => matches(query, e.name, e.comment);
  const installed = (list?.installed ?? []).filter(keep);
  const available = (list?.available ?? []).filter(keep);
  const heading = "mt-6 mb-2 text-[14px] font-medium";

  return (
    <StructurePage title="Extensions" line={list ? headline(list) : null} read={read} truncated={list?.truncated}>
      {list && (
        <>
          <ListTools search={query} onSearch={setQuery} placeholder="Search for an extension" schemas={[]} schema="" onSchema={() => {}} />
          {installed.length === 0 && available.length === 0 && <p className="m-0 py-3 text-t2">No extension matches.</p>}
          {installed.length > 0 && (
            <>
              <h2 className={heading}>Installed in this database</h2>
              <div className="overflow-x-auto">
                <Table aria-label="Installed">
                  <thead>
                    <tr>{["Extension", "Version", "Schema", "Description"].map((h) => <Th key={h} scope="col">{h}</Th>)}</tr>
                  </thead>
                  <tbody>
                    {installed.map((e) => (
                      <tr key={e.name}>
                        <Td className={MONO}>{e.name}</Td>
                        <Td className={MONO}>{e.version}</Td>
                        <Td className={MONO}>{e.schema}</Td>
                        <Td className="min-w-[240px] text-t2">{e.comment}</Td>
                      </tr>
                    ))}
                  </tbody>
                </Table>
              </div>
            </>
          )}
          {available.length > 0 && (
            <>
              <h2 className={heading}>Available on the server</h2>
              <div className="overflow-x-auto">
                <Table aria-label="Available">
                  <thead>
                    <tr>{["Extension", "Version", "Description", ""].map((h, i) => <Th key={i} scope="col">{h || <span className="sr-only">Action</span>}</Th>)}</tr>
                  </thead>
                  <tbody>
                    {available.map((e) => (
                      <tr key={e.name}>
                        <Td className={MONO}>{e.name}</Td>
                        <Td className={MONO}>{e.version}</Td>
                        <Td className="min-w-[240px] text-t2">{e.comment}</Td>
                        <Td className="text-right">
                          <Button size="sm" onClick={() => openInEditor(createExtensionSql(e.name))}>View query</Button>
                        </Td>
                      </tr>
                    ))}
                  </tbody>
                </Table>
              </div>
            </>
          )}
        </>
      )}
    </StructurePage>
  );
}

export default function ExtensionsPage() {
  const { name } = useParams();
  if (!name) return null;
  return <ExtensionsView key={name} project={name} />;
}
