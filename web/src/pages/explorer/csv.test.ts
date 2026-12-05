import { afterEach, describe, expect, it, vi } from "vitest";
import { csvFileName, download, toCSV, toJSONRows, toTSV } from "./csv";

const BOM = "\uFEFF";

describe("toCSV", () => {
  it("UTF-8 BOM first, header then rows separated by CRLF", () => {
    expect(toCSV(["id", "nom"], [["1", "Alice"], ["2", "Bob"]])).toBe(`${BOM}id,nom\r\n1,Alice\r\n2,Bob`);
  });

  it("comma, quote and line break: quoted field, doubled quotes", () => {
    const out = toCSV(["a", "b", "c"], [["x,y", 'he says "yes"', "l1\nl2"]]);
    expect(out).toBe(`${BOM}a,b,c\r\n"x,y","he says ""yes""","l1\nl2"`);
    expect(toCSV(["a"], [["fin\r"]])).toBe(`${BOM}a\r\n"fin\r"`);
  });

  it("NULL → empty field; empty text → \"\" (the two stay distinct)", () => {
    expect(toCSV(["a", "b", "c"], [[null, "", "z"]])).toBe(`${BOM}a,b,c\r\n,"",z`);
  });

  it("column names escaped like values", () => {
    expect(toCSV(['col "1"', "x,y"], [])).toBe(`${BOM}"col ""1""","x,y"`);
  });
});

describe("toCSV: formula injection", () => {
  it("leading =, +, -, @, tab, carriage return: apostrophe added", () => {
    expect(toCSV(["a"], [["=1+1"]])).toBe(`${BOM}a\r\n'=1+1`);
    expect(toCSV(["a"], [["@SUM(A1)"]])).toBe(`${BOM}a\r\n'@SUM(A1)`);
    expect(toCSV(["a"], [["-x"]])).toBe(`${BOM}a\r\n'-x`);
    expect(toCSV(["a"], [["+cmd"]])).toBe(`${BOM}a\r\n'+cmd`);
    expect(toCSV(["a"], [["\tx"]])).toBe(`${BOM}a\r\n'\tx`);
    expect(toCSV(["a"], [["\rx"]])).toBe(`${BOM}a\r\n"'\rx"`);
    // Apostrophe, then the usual quotes.
    expect(toCSV(["a"], [['=HYPERLINK("x","y")']])).toBe(`${BOM}a\r\n"'=HYPERLINK(""x"",""y"")"`);
  });

  it("leading blank then formula, or leading quote: apostrophe added, RFC 4180 quoting kept", () => {
    expect(toCSV(["a"], [[" =1+1"]])).toBe(`${BOM}a\r\n' =1+1`);
    expect(toCSV(["a"], [["\n=1+1"]])).toBe(`${BOM}a\r\n"'\n=1+1"`);
    expect(toCSV(["a"], [["  @SUM(A1)"]])).toBe(`${BOM}a\r\n'  @SUM(A1)`);
    expect(toCSV(["a"], [['"=1+1"']])).toBe(`${BOM}a\r\n"'""=1+1"""`);
    expect(toCSV(["a"], [[' "texte"']])).toBe(`${BOM}a\r\n"' ""texte"""`);
    // A number preceded by a blank stays a harmless text, but it is not a pure number.
    expect(toCSV(["a"], [[" -2"]])).toBe(`${BOM}a\r\n' -2`);
    expect(toCSV(["a"], [["texte -2"]])).toBe(`${BOM}a\r\ntexte -2`);
  });

  it("pure number intact", () => {
    expect(toCSV(["a", "b", "c", "d"], [["-5", "+3.2", "-1e5", "-.5"]])).toBe(`${BOM}a,b,c,d\r\n-5,+3.2,-1e5,-.5`);
  });

  it("column name neutralized too", () => {
    expect(toCSV(["=evil", "ok"], [])).toBe(`${BOM}'=evil,ok`);
  });
});

describe("csvFileName", () => {
  it("<table>.csv, characters outside [A-Za-z0-9_.-] replaced by _", () => {
    expect(csvFileName("clients")).toBe("clients.csv");
    expect(csvFileName("Order Items/é")).toBe("Order_Items__.csv");
    expect(csvFileName("v1.2-x_y")).toBe("v1.2-x_y.csv");
  });
});

describe("toJSONRows", () => {
  it("array of objects {column: text|null}, values as received", () => {
    expect(JSON.parse(toJSONRows(["id", "nom"], [["1", null], ["02", ""]]))).toEqual([
      { id: "1", nom: null },
      { id: "02", nom: "" },
    ]);
  });
});

// Safari does not download from a link outside the document, nor from a URL
// revoked in the same task as the click.
describe("download", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });
  it("link attached to the document during the click, removed afterwards; URL revoked afterwards", () => {
    vi.useFakeTimers();
    try {
      const revoked: string[] = [];
      // jsdom does not have these two functions: set for the test.
      vi.stubGlobal("URL", Object.assign(URL, { createObjectURL: () => "blob:x", revokeObjectURL: (u: string) => { revoked.push(u); } }));
      let attached = false;
      vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
        attached = document.body.contains(this);
      });
      download("t.csv", "a");
      expect(attached).toBe(true);
      expect(document.querySelector("a[download]")).toBeNull();
      expect(revoked).toEqual([]);
      vi.runAllTimers();
      expect(revoked).toEqual(["blob:x"]);
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("toTSV", () => {
  it("tabs between cells, LF rows, NULL empty, empty string \"\"", () => {
    expect(toTSV(["a", "b"], [["1", null], ["", "x"]])).toBe('a\tb\n1\t\n""\tx');
  });

  // A spreadsheet does not always read the quotes of a pasted TSV: no
  // value keeps a tab or a return, each becomes a space.
  it("tabs and returns in a value flattened to spaces, without quotes", () => {
    expect(toTSV(["c"], [["a\n=1+1"], ["x\t@SUM(A1)"], ["l1\r\nl2"], ['says "yes"']])).toBe('c\na =1+1\nx @SUM(A1)\nl1  l2\nsays "yes"');
  });

  it("formulas neutralized on the flattened value; pure number intact", () => {
    expect(toTSV(["c"], [["-2"], ["+33 6"], ["=1+1"], ["\n=HYPERLINK(\"x\")"], ["\t@SUM(A1)"]])).toBe(
      "c\n-2\n'+33 6\n'=1+1\n' =HYPERLINK(\"x\")\n' @SUM(A1)",
    );
  });

  // A spreadsheet may strip the leading quote of a paste and reveal the formula.
  it("leading quote: neutralized too", () => {
    expect(toTSV(["c"], [['"=1+1"'], [' "@x'], ['"texte"'], ["-2"]])).toBe(`c\n'"=1+1"\n' "@x\n'"texte"\n-2`);
  });
});
