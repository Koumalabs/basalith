import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { editorState, mergeDraft, takeEditorText, useOpenInEditor } from "./openInEditor";

function Where() {
  const l = useLocation();
  return <p data-testid="where">{`${l.pathname} ${JSON.stringify(l.state)}`}</p>;
}

function Opener() {
  const open = useOpenInEditor("ma base");
  return <button type="button" onClick={() => open("DROP INDEX CONCURRENTLY \"x\";")}>Ouvrir</button>;
}

describe("openInEditor", () => {
  it("mergeDraft: the text alone, or under the draft after a blank line, and its place", () => {
    expect(mergeDraft("", "X")).toEqual({ doc: "X", from: 0, to: 1 });
    expect(mergeDraft("SELECT 1;", "X")).toEqual({ doc: "SELECT 1;\n\nX", from: 11, to: 12 });
    expect(mergeDraft("SELECT 1;\n\n", "X")).toEqual({ doc: "SELECT 1;\n\nX", from: 11, to: 12 });
    expect(mergeDraft("  \n", "X")).toEqual({ doc: "X", from: 0, to: 1 });
  });

  it("takeEditorText reads only the state it set", () => {
    expect(takeEditorText(editorState("SELECT 2"))).toBe("SELECT 2");
    expect(takeEditorText(null)).toBeNull();
    expect(takeEditorText({ autre: "x" })).toBeNull();
    expect(takeEditorText({ basalithSql: 3 })).toBeNull();
    expect(takeEditorText(editorState(""))).toBeNull();
  });

  it("useOpenInEditor navigates to the database editor with the text", async () => {
    const user = userEvent.setup();
    render(
      <MemoryRouter initialEntries={["/projects/ma%20base/structure/indexes"]}>
        <Routes><Route path="*" element={<><Opener /><Where /></>} /></Routes>
      </MemoryRouter>,
    );
    await user.click(screen.getByRole("button", { name: "Ouvrir" }));
    expect(screen.getByTestId("where")).toHaveTextContent('/projects/ma%20base/sql {"basalithSql":"DROP INDEX CONCURRENTLY \\"x\\";"}');
  });
});
