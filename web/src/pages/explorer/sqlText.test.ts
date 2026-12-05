import { describe, expect, it } from "vitest";
import { compactType, hasExplicitCommit, isDestructive, quoteIdent, utf16Offset } from "./sqlText";

describe("utf16Offset", () => {
  it("counts the column in code points, not in UTF-16 units", () => {
    const text = "select 1;\nselect '😀', foo";
    // Line 2, column 17: the "f" of foo (😀 counts as 1 code point, 2 UTF-16 units).
    const col = Array.from("select '😀', ").length + 1;
    expect(text[utf16Offset(text, 2, col)]).toBe("f");
    expect(utf16Offset(text, 1, 1)).toBe(0);
  });
  it("stays within the text", () => {
    expect(utf16Offset("abc", 9, 1)).toBe(3);
    expect(utf16Offset("abc", 1, 99)).toBe(3);
    expect(utf16Offset("ab\ncd", 1, 99)).toBe(2);
  });
});

describe("isDestructive", () => {
  it.each([
    ["drop table t", true],
    ["  TRUNCATE t", true],
    ["select 1; drop table t;", true],
    ["-- drop\nselect 1", false],
    ["/* drop table */ select 1", false],
    ["select 'drop table'", false],
    ["select 1", false],
    ["SELECT '--'; DROP TABLE t;", true],
    ["SELECT '/*'; DROP TABLE t; SELECT '*/';", true],
    ["SELECT E'it\\'s'; DROP TABLE t", true],
    ["SELECT E'\\'; DROP TABLE t; '", false],
    ["SELECT 'a\\'; DROP TABLE t", true],
    ["select \"drop\" from t", false],
    ["/* a /* nested */ drop table t */ select 1", false],
    ["DO $$ BEGIN DROP TABLE t; END $$", true],
    ["DO $f$ BEGIN EXECUTE 'x'; TRUNCATE t; END $f$", true],
    ["DO $$ BEGIN PERFORM 1; END $$", false],
    ["CREATE FUNCTION f() RETURNS void AS $$ BEGIN DROP TABLE t; END $$ LANGUAGE plpgsql", true],
    ["CREATE FUNCTION f() RETURNS void AS 'DROP TABLE t' LANGUAGE sql", true],
    ["CREATE FUNCTION f() RETURNS int AS $$ SELECT 1 $$ LANGUAGE sql", false],
    ["select $$drop table t$$", false],
    ["ALTER TABLE t DROP COLUMN c", true],
    ["alter table t add column c int", false],
    ["EXPLAIN ANALYZE DELETE FROM t WHERE id = 1", true],
    ["EXPLAIN SELECT 1", false],
    ["DELETE FROM t", true],
    ["delete from t where id = 1", false],
    ["select 'where'; delete from t", true],
    ["WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d WHERE id > 1", true],
    ["WITH d AS (DELETE FROM t WHERE id = 1 RETURNING *) SELECT * FROM d", false],
    ["DELETE FROM t USING (SELECT id FROM u WHERE x) s", true],
    ["DELETE FROM t USING u WHERE t.id = u.id", false],
  ])("%j", (sql, want) => expect(isDestructive(sql)).toBe(want));
});

describe("hasExplicitCommit", () => {
  it.each([
    ["begin; insert into t values (1); commit;", true],
    ["begin; insert into t values (1); END", true],
    ["begin; select 1; commit work;", true],
    ["begin; insert into t values (1);", false],
    ["DO $$ BEGIN PERFORM 1; END $$;", false],
    ["select 1; -- commit", false],
    ["INSERT INTO t VALUES (1); SELECT '--'; COMMIT; SELECT 1/0;", true],
    ["select 'commit'; select 1/0", false],
    ["select '; commit; '", false],
    ["select $$ ; commit ; $$", false],
  ])("%j", (sql, want) => expect(hasExplicitCommit(sql)).toBe(want));
});

describe("quoteIdent", () => {
  it.each([
    ["cree_le", "cree_le"],
    ["t1$", "t1$"],
    ["user", '"user"'],
    ["order", '"order"'],
    ["Prénom", '"Prénom"'],
    ["prénom", '"prénom"'],
    ["ma table", '"ma table"'],
    ["Clients", '"Clients"'],
    ['says "yes"', '"says ""yes"""'],
    ["1col", '"1col"'],
  ])("%s → %s", (name, want) => expect(quoteIdent(name)).toBe(want));
});

describe("compactType", () => {
  it.each([
    ["timestamp with time zone", "timestamptz"],
    ["timestamp(3) with time zone", "timestamptz(3)"],
    ["timestamp without time zone", "timestamp"],
    ["time with time zone", "timetz"],
    ["character varying(80)", "varchar(80)"],
    ["character varying[]", "varchar[]"],
    ["double precision", "float8"],
    ["bigint", "bigint"],
    ["public.statut_commande", "statut_commande"],
  ])("%s → %s", (t, want) => expect(compactType(t)).toBe(want));
});
