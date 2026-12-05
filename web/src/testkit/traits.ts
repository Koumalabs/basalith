// Test helper: strokes (border, shadow, ring, outline) set by Tailwind classes.

// Classes that draw a stroke (border except border-0, divider divide-*, shadow,
// ring, outline, underline and decoration-* underlining)
// outside focus-visible:, on `el` (and its descendants if `deep`).
// The state of a row reads from the fill and the text (updates, alerts).
export function traits(el: Element, deep = false): string[] {
  const out: string[] = [];
  for (const e of deep ? [el, ...el.querySelectorAll("[class]")] : [el])
    for (const c of (e.getAttribute("class") ?? "").split(/\s+/)) {
      if (!c || c.startsWith("focus-visible:")) continue;
      const u = c.split(":").pop()!;
      if (u === "border-0") continue;
      if ((/^(border|divide|shadow|ring|outline|decoration)(-|$)/.test(u) || u === "underline") && u !== "outline-none") out.push(c);
    }
  return out;
}
