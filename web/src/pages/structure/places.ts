import type { Places } from "./layout";

// Place of the cards moved by hand, per database and per schema. Storage may
// be unavailable (private browsing): the plan then arranges itself.
const storageKey = (project: string, schema: string) => `basalith.schema.${project}.${schema}`;

export function loadPlaces(project: string, schema: string): Places {
  try {
    const raw = JSON.parse(localStorage.getItem(storageKey(project, schema)) ?? "{}") as unknown;
    if (!raw || typeof raw !== "object") return {};
    const out: Places = {};
    for (const [k, v] of Object.entries(raw as Record<string, unknown>)) {
      const p = v as { x?: unknown; y?: unknown } | null;
      if (p && typeof p.x === "number" && typeof p.y === "number" && Number.isFinite(p.x) && Number.isFinite(p.y)) out[k] = { x: p.x, y: p.y };
    }
    return out;
  } catch {
    return {};
  }
}

export function savePlaces(project: string, schema: string, places: Places): void {
  try {
    localStorage.setItem(storageKey(project, schema), JSON.stringify(places));
  } catch {
    // place not kept, no consequence
  }
}

export function clearPlaces(project: string, schema: string): void {
  try {
    localStorage.removeItem(storageKey(project, schema));
  } catch {
    // nothing to clear
  }
}
