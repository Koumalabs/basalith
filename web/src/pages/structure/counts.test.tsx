import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import ExtensionsPage from "./ExtensionsPage";
import FunctionsPage from "./FunctionsPage";
import IndexesPage from "./IndexesPage";
import SchemaPage from "./SchemaPage";
import TriggersPage from "./TriggersPage";
import TypesPage from "./TypesPage";
import { extensionList, fkPaiements, functionList, indexList, relations, triggerList, typeList } from "./fixtures";
import { mockDb, renderPage } from "./testkit";
import type { DbRelTable } from "../../api-types";

// English plural rule on every count sentence of the Structure pages: 0 and 2
// take the plural, 1 the singular.

afterEach(() => vi.unstubAllGlobals());

const at = (page: string, element: React.ReactElement) => renderPage(`/projects/boutique/structure/${page}`, `/projects/:name/structure/${page}`, element);
const pick = <T,>(xs: T[], n: number) => xs.slice(0, n);

describe("extensions headline", () => {
  it.each([
    [0, "0 extensions installed, 0 available on the server."],
    [1, "1 extension installed, 1 available on the server."],
    [2, "2 extensions installed, 2 available on the server."],
  ])("%d", async (n, sentence) => {
    mockDb({ extensions: { ...extensionList, installed: pick(extensionList.installed, n), available: pick(extensionList.available, n) } });
    at("extensions", <ExtensionsPage />);
    expect(await screen.findByText(sentence)).toBeInTheDocument();
  });
});

describe("functions headline", () => {
  const definers = functionList.functions.filter((f) => f.securityDefiner);
  const plain = functionList.functions.filter((f) => !f.securityDefiner);
  const def = (key: string) => ({ ...definers[0], key, name: key, arguments: "" });
  it.each([
    [[], "0 functions."],
    [[plain[0]], "1 function."],
    [[def("a")], "1 function, including 1 that runs with the privileges of its owner."],
    [[def("a"), def("b")], "2 functions, including 2 that run with the privileges of their owner."],
    [[plain[0], plain[1]], "2 functions."],
  ])("%j", async (functions, sentence) => {
    mockDb({ functions: { truncated: false, functions } });
    at("functions", <FunctionsPage />);
    expect(await screen.findByText(sentence)).toBeInTheDocument();
  });
});

describe("triggers headline", () => {
  const on = triggerList.triggers[0];
  const off = { ...on, name: "off", enabled: false };
  const replica = { ...on, name: "rep", enabled: false, replicaOnly: true };
  it.each([
    [[], "0 triggers."],
    [[on], "1 trigger."],
    [[off], "1 trigger, including 1 disabled."],
    [[on, off], "2 triggers, including 1 disabled."],
    [[replica, { ...replica, name: "rep2" }], "2 triggers, including 2 on replica only."],
    [[off, replica], "2 triggers, including 1 disabled and 1 on replica only."],
  ])("%#", async (triggers, sentence) => {
    mockDb({ triggers: { truncated: false, triggers } });
    at("triggers", <TriggersPage />);
    expect(await screen.findByText(sentence)).toBeInTheDocument();
  });
});

describe("types headline and value count", () => {
  const [en, dom] = typeList.types;
  it.each([
    [[], "No enum or domain type."],
    [[en], "1 type: 1 enum."],
    [[dom], "1 type: 1 domain."],
    [[en, dom], "2 types: 1 enum, 1 domain."],
    [[dom, { ...dom, name: "other" }], "2 types: 2 domains."],
  ])("%#", async (types, sentence) => {
    mockDb({ types: { truncated: false, types } });
    at("types", <TypesPage />);
    expect(await screen.findByText(sentence)).toBeInTheDocument();
  });

  it.each([[0, "enum, 0 values"], [1, "enum, 1 value"], [2, "enum, 2 values"]])("enum with %d values", async (n, meta) => {
    mockDb({ types: { truncated: false, types: [{ ...en, values: pick(en.values, n), usedBy: en.usedBy }] } });
    const user = userEvent.setup();
    at("types", <TypesPage />);
    await user.click(await screen.findByRole("button", { name: en.name }));
    expect(screen.getByRole("complementary")).toHaveTextContent(meta);
  });
});

describe("indexes: headline, reads and foreign keys", () => {
  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-17T08:00:00Z"));
  });
  afterEach(() => vi.useRealTimers());

  it.each([
    [0, "0 indexes in the database, 0 B in total."],
    [1, "1 index in the database, 48 KB in total."],
    [2, "2 indexes in the database, 104 KB in total."],
  ])("%d indexes", async (n, start) => {
    mockDb({ indexes: { ...indexList, unindexedForeignKeys: [], indexes: pick(indexList.indexes, n) } });
    at("indexes", <IndexesPage />);
    expect(await screen.findByText(new RegExp(`^${start.replace(/\./g, "\\.")}`))).toBeInTheDocument();
  });

  it.each([[0, "0 reads"], [1, "1 read"], [2, "2 reads"]])("a pane for an index read %d times", async (scans, meta) => {
    const one = { ...indexList.indexes[2], scans, unique: true };
    mockDb({ indexes: { ...indexList, unindexedForeignKeys: [], indexes: [one] } });
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    at("indexes", <IndexesPage />);
    await user.click(await screen.findByRole("button", { name: one.name }));
    expect(screen.getByRole("complementary")).toHaveTextContent(`, ${meta}`);
  });

  it.each([
    [1, "And 1 foreign key without an index, at the top of the page."],
    [2, "And 2 foreign keys without an index, at the top of the page."],
  ])("%d foreign keys without an index", async (n, sentence) => {
    const fks = Array.from({ length: n }, (_, i) => ({ ...fkPaiements, name: `fk${i}` }));
    mockDb({ indexes: { ...indexList, unindexedForeignKeys: fks } });
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    at("indexes", <IndexesPage />);
    await user.click(await screen.findByRole("tab", { name: /To review/ }));
    expect(screen.getByText(sentence)).toBeInTheDocument();
  });
});

describe("schema counts", () => {
  const col = (name: string) => ({ name, type: "text", nullable: false, primaryKey: false, enum: false });
  const t = (name: string, columns: number, rows: number): DbRelTable => ({
    schema: "public", name, rowsEstimate: rows, sizeBytes: 8192, columns: Array.from({ length: columns }, (_, i) => col(`c${i}`)),
  });
  const fk = (n: number) => ({ ...relations.foreignKeys[0], name: `fk${n}`, schema: "public", table: "a", refSchema: "public", refTable: "b", columns: ["c0"], refColumns: ["c0"] });

  it.each([
    [0, 0, "0 tables, 0 relations"],
    [1, 1, "1 table, 1 relation"],
    [2, 2, "2 tables, 2 relations"],
  ])("%d tables, %d relations", async (tables, rels, line) => {
    const all = [t("a", 1, 1), t("b", 1, 1)].slice(0, tables);
    mockDb({ relations: { truncated: false, tables: all, foreignKeys: tables === 0 ? [] : Array.from({ length: rels }, (_, i) => fk(i)) } });
    at("schema", <SchemaPage />);
    expect(await screen.findByText(line)).toBeInTheDocument();
  });

  it.each([[0, "0 rows"], [1, "1 row"], [2, "2 rows"]])("a table of %d rows", async (rows, text) => {
    mockDb({ relations: { truncated: false, tables: [t("a", 1, rows)], foreignKeys: [] } });
    const user = userEvent.setup();
    at("schema", <SchemaPage />);
    const card = await screen.findByRole("button", { name: /^Table a,/ });
    expect(card).toHaveAccessibleName(`Table a, ${text}`);
    await user.click(card);
    expect(screen.getByRole("region", { name: "Summary of a" })).toHaveTextContent(`${text}, 8.0 KB`);
  });

  it.each([[0, "0 columns"], [1, "1 column"], [2, "2 columns"]])("a text line for a table of %d columns", async (n, text) => {
    mockDb({ relations: { truncated: false, tables: [t("a", n, 1)], foreignKeys: [] } });
    at("schema", <SchemaPage />);
    const list = await screen.findByRole("list", { name: "Tables and relations" });
    expect(within(list).getByRole("listitem")).toHaveTextContent(`a: ${text}.`);
  });
});
