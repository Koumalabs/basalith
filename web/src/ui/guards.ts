// Guard: no color stroke (brand, warn, err) on an active element.
// Only the `focus-visible:` ring and the "Copied" state carry green.

/** Utility (without variants) that paints a stroke in a semantic color. */
export const ACTIVE_STROKE =
  /^-?(?:border|ring|outline|shadow|decoration|divide)(?:-[xytblrse])?-(?:brand|warn|err)(?:-[a-z]+)*(?:\/\d+)?$/;

// Splits "variant:variant:utility" without cutting inside brackets
// (`data-[state=on]:`, `[&:hover]:`).
function decouper(classe: string): string[] {
  const parts: string[] = [];
  let depth = 0;
  let cur = "";
  for (const ch of classe) {
    if (ch === "[") depth++;
    if (ch === "]") depth--;
    if (ch === ":" && depth === 0) {
      parts.push(cur);
      cur = "";
    } else cur += ch;
  }
  parts.push(cur);
  return parts;
}

// Variants that stand for a keyboard focus ring.
const FOCUS_VISIBLE = new Set(["focus-visible", "has-focus-visible", "group-focus-visible", "peer-focus-visible"]);

/** Classes in `classes` that draw a colored stroke outside `focus-visible:`. */
export function strokeOffenders(classes: string): string[] {
  return classes
    .split(/\s+/)
    .filter(Boolean)
    .filter((c) => {
      const parts = decouper(c);
      const utilitaire = parts[parts.length - 1];
      if (parts.slice(0, -1).some((v) => FOCUS_VISIBLE.has(v))) return false;
      return ACTIVE_STROKE.test(utilitaire);
    });
}
