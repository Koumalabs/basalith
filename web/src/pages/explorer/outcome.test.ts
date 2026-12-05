import { describe, expect, it } from "vitest";
import { changeOf, isNumericType, shownIndex } from "./outcome";
import type { DbRunResult } from "../../api-types";

type R = DbRunResult["results"][number];
const sel = (rows = 2): R => ({ command: "SELECT", rowsAffected: rows, columns: [{ name: "x", type: "int4" }], rows: Array.from({ length: rows }, () => ["1"]), truncated: false });
const cmd = (command: string, rowsAffected = 0): R => ({ command, rowsAffected, columns: null, rows: null, truncated: false });
const run = (...results: R[]): DbRunResult => ({ results, error: null, elapsedMs: 3, truncated: false });

describe("changeOf", () => {
  it.each<[string, R[], string]>([
    // A SELECT can write (nextval, function, WITH ... DELETE): nothing is claimed.
    ["SELECT", [sel()], "no writes declared"],
    ["SELECT in a committed transaction", [cmd("BEGIN"), cmd("SET"), sel(), cmd("SHOW"), cmd("COMMIT")], "no writes declared"],
    ["EXPLAIN (ANALYZE runs the statement)", [{ ...sel(), command: "EXPLAIN" }], "no writes declared"],
    ["SHOW, SET alone: nothing changed", [cmd("SET"), cmd("SHOW"), cmd("RESET")], "read-only, nothing changed"],
    ["INSERT", [cmd("INSERT", 3)], "3 rows inserted"],
    ["INSERT one row", [cmd("INSERT", 1)], "1 row inserted"],
    ["extended statistics twice: no count", [cmd("CREATE STATISTICS"), cmd("CREATE STATISTICS")], "extended statistics created"],
    ["default privileges once: no count", [cmd("ALTER DEFAULT PRIVILEGES")], "default privileges altered"],
    ["default privileges twice: no count", [cmd("ALTER DEFAULT PRIVILEGES"), cmd("ALTER DEFAULT PRIVILEGES")], "default privileges altered"],
    ["INSERT no row", [cmd("INSERT", 0)], "0 rows inserted"],
    ["INSERT two rows", [cmd("INSERT", 2)], "2 rows inserted"],
    ["two indexes dropped", [cmd("DROP INDEX"), cmd("DROP INDEX")], "2 indexes dropped"],
    ["two policies created", [cmd("CREATE POLICY"), cmd("CREATE POLICY")], "2 access policies created"],
    ["UPDATE", [cmd("UPDATE", 2)], "2 rows updated"],
    ["DELETE", [cmd("DELETE", 0)], "0 rows deleted"],
    ["MERGE", [cmd("MERGE", 4)], "4 rows merged"],
    ["COPY", [cmd("COPY", 1200)], "1,200 rows copied"],
    ["CREATE TABLE", [cmd("CREATE TABLE")], "1 table created"],
    ["CREATE TABLE AS (SELECT without columns)", [cmd("SELECT", 5)], "1 table created"],
    ["DROP INDEX", [cmd("DROP INDEX")], "1 index dropped"],
    ["ALTER TABLE", [cmd("ALTER TABLE")], "1 table altered"],
    ["CREATE EXTENSION", [cmd("CREATE EXTENSION")], "1 extension created"],
    ["CREATE MATERIALIZED VIEW", [cmd("CREATE MATERIALIZED VIEW")], "1 materialized view created"],
    ["TRUNCATE", [cmd("TRUNCATE TABLE")], "1 table truncated"],
    ["unknown", [cmd("GRANT")], "GRANT executed"],
    ["several, counts added", [cmd("BEGIN"), cmd("CREATE TABLE"), cmd("INSERT", 2), cmd("INSERT", 1), cmd("CREATE TABLE"), cmd("COMMIT")], "2 tables created, 3 rows inserted"],
    ["CREATE POLICY", [cmd("CREATE POLICY")], "1 access policy created"],
    ["DROP SERVER", [cmd("DROP SERVER")], "1 foreign server dropped"],
    ["CREATE COLLATION", [cmd("CREATE COLLATION")], "1 collation created"],
    ["ALTER PUBLICATION", [cmd("ALTER PUBLICATION")], "1 publication altered"],
    ["CREATE SUBSCRIPTION", [cmd("CREATE SUBSCRIPTION")], "1 subscription created"],
    ["CREATE STATISTICS", [cmd("CREATE STATISTICS")], "extended statistics created"],
    ["CREATE OPERATOR", [cmd("CREATE OPERATOR")], "1 operator created"],
    ["DROP AGGREGATE", [cmd("DROP AGGREGATE")], "1 aggregate dropped"],
    ["CREATE CAST", [cmd("CREATE CAST")], "1 cast created"],
    ["two unknown objects", [cmd("CREATE TRANSFORM"), cmd("CREATE TEXT SEARCH TEMPLATE")], "2 objects created"],
    ["an unknown object: generic fallback", [cmd("ALTER TEXT SEARCH PARSER")], "1 object altered"],
  ])("%s", (_n, results, want) => expect(changeOf(run(...results))).toBe(want));

  // What Postgres records, simple protocol, connection closed at the end
  // (checked on Postgres 17): COMMIT and ROLLBACK close the current
  // transaction, implicit or not; a BEGIN pulls in what precedes it.
  it.each<[string, R[], string]>([
    ["insert; commit; insert; rollback: the first committed", [cmd("INSERT", 1), cmd("COMMIT"), cmd("INSERT", 1), cmd("ROLLBACK")], "1 row inserted, other writes rolled back by ROLLBACK"],
    ["insert; rollback: cancelled", [cmd("INSERT", 1), cmd("ROLLBACK")], "writes rolled back by ROLLBACK"],
    ["insert; begin; insert; rollback: both cancelled", [cmd("INSERT", 1), cmd("BEGIN"), cmd("INSERT", 1), cmd("ROLLBACK")], "writes rolled back by ROLLBACK"],
    ["begin; insert; savepoint; rollback to; commit: uncertain", [cmd("BEGIN"), cmd("INSERT", 1), cmd("SAVEPOINT"), cmd("ROLLBACK"), cmd("COMMIT")], "possible changes, see the statements"],
    ["begin; insert without commit: rolled back at the end", [cmd("BEGIN"), cmd("INSERT", 1)], "transaction not committed: rolled back at the end"],
    ["insert; begin; insert without commit: everything cancelled", [cmd("INSERT", 1), cmd("BEGIN"), cmd("INSERT", 2)], "transaction not committed: rolled back at the end"],
    ["committed then open transaction", [cmd("INSERT", 1), cmd("COMMIT"), cmd("BEGIN"), cmd("DELETE", 4)], "1 row inserted, transaction not committed: rolled back at the end"],
    ["begin; insert; commit; insert: everything committed", [cmd("BEGIN"), cmd("INSERT", 1), cmd("COMMIT"), cmd("INSERT", 2)], "3 rows inserted"],
    ["PREPARE TRANSACTION: uncertain", [cmd("BEGIN"), cmd("INSERT", 1), cmd("PREPARE TRANSACTION")], "possible changes, see the statements"],
    ["COMMIT PREPARED: uncertain", [cmd("COMMIT PREPARED")], "possible changes, see the statements"],
    ["SELECT then ROLLBACK: nothing is claimed", [cmd("BEGIN"), sel(), cmd("ROLLBACK")], "no writes declared"],
    ["declared write and SELECT", [cmd("UPDATE", 2), sel()], "2 rows updated"],
  ])("%s", (_n, results, want) => expect(changeOf(run(...results))).toBe(want));

  it("error or no result: nothing", () => {
    expect(changeOf({ ...run(cmd("INSERT", 1)), error: { code: "23505", message: "duplicate" } })).toBeNull();
    expect(changeOf(run())).toBeNull();
  });
});

describe("shownIndex", () => {
  it("the last statement that returns rows, otherwise the last", () => {
    expect(shownIndex(run(sel(), cmd("UPDATE", 1)))).toBe(0);
    expect(shownIndex(run(sel(), cmd("UPDATE", 1), sel(1), cmd("COMMIT")))).toBe(2);
    expect(shownIndex(run(cmd("BEGIN"), cmd("INSERT", 1)))).toBe(1);
    // Without rows: the last one that is not a transaction command.
    expect(shownIndex(run(cmd("BEGIN"), cmd("INSERT", 3), cmd("COMMIT")))).toBe(1);
    expect(shownIndex(run(cmd("COMMIT")))).toBe(0);
  });
});

describe("isNumericType", () => {
  it.each([["int8", true], ["integer", true], ["numeric(10,2)", true], ["double precision", true], ["float4", true], ["money", true], ["text", false], ["int8[]", false], ["timestamptz", false]])("%s", (t, want) => expect(isNumericType(t as string)).toBe(want));
});
