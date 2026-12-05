import type { DbForeignKey, DbRelTable } from "../../api-types";
import { ident, qualified } from "./sql";

// SQL rebuilt from /db/relations: columns, primary key, foreign keys (after
// the tables, so the creation order does not matter).
export const schemaDdlHeader =
  "-- Rebuilt from the catalog: columns, primary and foreign keys. Not included: defaults, indexes, CHECK and UNIQUE constraints, privileges. Review before use.";

const createSql = (t: DbRelTable) => {
  const pk = t.columns.filter((c) => c.primaryKey).map((c) => ident(c.name));
  const lines = [
    ...t.columns.map((c) => `  ${ident(c.name)} ${c.type}${c.nullable ? "" : " NOT NULL"}`),
    ...(pk.length ? [`  PRIMARY KEY (${pk.join(", ")})`] : []),
  ];
  return `CREATE TABLE ${qualified(t.schema, t.name)} (\n${lines.join(",\n")}\n);`;
};

const fkSql = (f: DbForeignKey) =>
  `ALTER TABLE ${qualified(f.schema, f.table)} ADD CONSTRAINT ${ident(f.name)} FOREIGN KEY (${f.columns.map(ident).join(", ")}) REFERENCES ${qualified(f.refSchema, f.refTable)} (${f.refColumns.map(ident).join(", ")});`;

const fksOf = (t: DbRelTable, fks: DbForeignKey[]) => fks.filter((f) => f.schema === t.schema && f.table === t.name);

export function tableSql(t: DbRelTable, fks: DbForeignKey[]): string {
  return [createSql(t), ...fksOf(t, fks).map(fkSql)].join("\n");
}

export function schemaSql(tables: DbRelTable[], fks: DbForeignKey[]): string {
  return [schemaDdlHeader, ...tables.map(createSql), ...tables.flatMap((t) => fksOf(t, fks).map(fkSql))].join("\n\n");
}
