import { useCallback } from "react";
import { useNavigate } from "react-router";

// Entry point "Open in the SQL editor": a page puts a text in the navigation
// state, the editor reads it once on opening, adds it under its draft,
// selects it, then clears the state. Nothing is executed. The tabbed editor
// (step 5) will take over this same entry point.

export const EDITOR_TEXT_KEY = "basalithSql";

export function editorState(sql: string): Record<string, string> {
  return { [EDITOR_TEXT_KEY]: sql };
}

// The text set by editorState, or null for any other state.
export function takeEditorText(state: unknown): string | null {
  if (!state || typeof state !== "object") return null;
  const v = (state as Record<string, unknown>)[EDITOR_TEXT_KEY];
  return typeof v === "string" && v.trim() !== "" ? v : null;
}

// The draft followed by the text (after a blank line), and the place of the text.
export function mergeDraft(draft: string, text: string): { doc: string; from: number; to: number } {
  const kept = draft.replace(/\s+$/, "");
  const head = kept === "" ? "" : `${kept}\n\n`;
  return { doc: head + text, from: head.length, to: head.length + text.length };
}

export function editorPath(project: string): string {
  return `/projects/${encodeURIComponent(project)}/sql`;
}

export function useOpenInEditor(project: string): (sql: string) => void {
  const navigate = useNavigate();
  return useCallback((sql: string) => navigate(editorPath(project), { state: editorState(sql) }), [navigate, project]);
}
