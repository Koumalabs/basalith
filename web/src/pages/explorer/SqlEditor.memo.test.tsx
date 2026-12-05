// The left bar (memo) does not redraw on every keystroke in the editor:
// its props, callbacks included, stay the same.
import { beforeAll, beforeEach, expect, it, vi } from "vitest";
import { act, render, screen } from "@testing-library/react";
import { memo, type ReactNode } from "react";
import { MemoryRouter, Route, Routes } from "react-router";
import { EditorView } from "@codemirror/view";
import type { DbCatalog } from "../../api-types";

const renders = vi.hoisted(() => ({ n: 0 }));
vi.mock("./SchemaTree", async (orig) => {
  const Real = ((await orig()) as { default: (p: object) => ReactNode }).default;
  return {
    default: memo(function Spy(p: object) {
      renders.n++;
      return <Real {...p} />;
    }),
  };
});
vi.mock("../../session", () => ({ useSession: () => ({ email: "admin@x.fr", ready: true }) }));
import SqlEditor from "./SqlEditor";

beforeAll(() => {
  const rect = { x: 0, y: 0, top: 0, left: 0, bottom: 0, right: 0, width: 0, height: 0, toJSON() {} };
  Range.prototype.getClientRects = () => ({ length: 0, item: () => null, [Symbol.iterator]: function* () {} }) as unknown as DOMRectList;
  Range.prototype.getBoundingClientRect = () => rect as DOMRect;
  Element.prototype.scrollIntoView = () => {};
});
beforeEach(() => localStorage.clear());

const catalog: DbCatalog = { schemas: [{ name: "public", tables: [{ name: "clients", kind: "table", rowsEstimate: 5, columns: [] }] }], truncated: false };

it("typing in the editor does not redraw the schema", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify(catalog), { headers: { "Content-Type": "application/json" } })));
  const r = render(
    <MemoryRouter initialEntries={["/projects/pilote/sql"]}>
      <Routes><Route path="/projects/:name/sql" element={<SqlEditor />} /></Routes>
    </MemoryRouter>,
  );
  await screen.findByText("clients");
  const view = EditorView.findFromDOM(r.container.querySelector(".cm-editor") as HTMLElement)!;
  const before = renders.n;
  for (const ch of "select 1") act(() => view.dispatch({ changes: { from: view.state.doc.length, insert: ch } }));
  expect(renders.n - before).toBe(0);
});

