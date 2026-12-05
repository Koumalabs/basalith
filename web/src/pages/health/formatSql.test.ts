import { describe, expect, it } from "vitest";
import { formatSql } from "./formatSql";

describe("formatSql", () => {
  it("one clause per line, outside strings", () => {
    expect(formatSql("SELECT * FROM t WHERE a = $1 AND b = 'x WHERE y' ORDER BY c LIMIT $2")).toBe(
      "SELECT *\nFROM t\nWHERE a = $1\n  AND b = 'x WHERE y'\nORDER BY c\nLIMIT $2",
    );
  });

  it("joins, groups, lowercase and multiple spaces", () => {
    expect(formatSql("select a,\n  count(*)   from t left join u on u.id = t.u group by a")).toBe(
      "select a, count(*)\nfrom t\nleft join u on u.id = t.u\ngroup by a",
    );
  });

  it("nothing inside parentheses, quoted identifiers or dollar strings", () => {
    expect(formatSql(`SELECT "from" FROM t WHERE x IN (SELECT y FROM u WHERE z) OR w = $q$ AND $q$`)).toBe(
      `SELECT "from"\nFROM t\nWHERE x IN (SELECT y FROM u WHERE z)\n  OR w = $q$ AND $q$`,
    );
  });

  it("a line comment keeps its line break", () => {
    expect(formatSql("SELECT 1 -- note\n, 2 FROM t")).toBe("SELECT 1 -- note\n, 2\nFROM t");
  });
});
