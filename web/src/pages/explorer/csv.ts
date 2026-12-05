// Export of the displayed page, done in the browser: no request.

const NEEDS_QUOTES = /[",\r\n]/;
// Dangerous: a leading tab or return, or a first non-blank character
// among = + - @ and the quote (which a spreadsheet may strip, revealing a formula).
const FORMULA_START = /^[\t\r]|^\s*["=+\-@]/;
const PLAIN_NUMBER = /^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$/;

// The data comes from the tenant (hostile by principle) and the file is
// opened in a spreadsheet, which would run "=...", "+...", "-..." or "@..." as
// a formula, even after blanks or a quote: a leading apostrophe turns it into
// text (same rule as the TSV, see tsvField). A pure number (-5,
// +3.2) stays intact. An empty quoted field ("") stays distinct from
// NULL (empty field without quotes).
function field(v: string | null): string {
  if (v === null) return "";
  if (FORMULA_START.test(v) && !PLAIN_NUMBER.test(v)) v = `'${v}`;
  if (v === "" || NEEDS_QUOTES.test(v)) return `"${v.replace(/"/g, '""')}"`;
  return v;
}

// RFC 4180: "," separator, CRLF lines, doubled quotes. The leading UTF-8
// BOM makes spreadsheets read accents correctly. Column names and values
// are neutralized the same way (see field).
export function toCSV(columns: string[], rows: (string | null)[][]): string {
  const lines = [columns, ...rows].map((r) => r.map(field).join(","));
  return `\uFEFF${lines.join("\r\n")}`;
}

export const csvFileName = (table: string) => `${table.replace(/[^A-Za-z0-9_.-]/g, "_")}.csv`;

// Rows as an array of objects {column: text|null}, values as received.
export function toJSONRows(columns: string[], rows: (string | null)[][]): string {
  return JSON.stringify(rows.map((row) => Object.fromEntries(columns.map((c, i) => [c, row[i]]))), null, 2);
}

// Offers the file for download. Safari wants a link in the document
// and a URL still valid after the click: it is revoked on the next task.
export function download(name: string, text: string, type = "text/csv;charset=utf-8") {
  const url = URL.createObjectURL(new Blob([text], { type }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.style.display = "none";
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 0);
}

// Table for the clipboard (TSV): pasted as is into a spreadsheet.
// A spreadsheet does not always read the quotes of a pasted TSV: we do not rely
// on them. Every tab or return in a value becomes a space (the
// value stays in its cell), then the flattened value is neutralized as
// in the CSV, leading spaces included ("\n=..." becomes "' =...") and
// leading quote included. NULL
// gives an empty cell, the empty string "".
function tsvField(v: string | null): string {
  if (v === null) return "";
  if (v === "") return '""';
  const flat = v.replace(/[\t\r\n]/g, " ");
  // Dangerous first non-blank character: = + - @, or a quote that a
  // spreadsheet may strip, revealing a formula. A plain number stays intact.
  if (FORMULA_START.test(flat) && !PLAIN_NUMBER.test(flat)) return `'${flat}`;
  return flat;
}

export function toTSV(columns: string[], rows: (string | null)[][]): string {
  return [columns, ...rows].map((r) => r.map(tsvField).join("\t")).join("\n");
}
