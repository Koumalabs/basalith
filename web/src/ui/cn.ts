import { clsx, type ClassValue } from "clsx";
import { extendTailwindMerge } from "tailwind-merge";

// The design system shadows (pop, dlg) are declared so that
// tailwind-merge treats them as shadows, not as colors.
// Nothing to declare for the text colors (t1…t4): tailwind-merge, by
// default, files text-t2 with the colors and text-xs with the sizes, so
// one does not override the other (checked in tokens.test.ts).
const twMerge = extendTailwindMerge({
  extend: {
    classGroups: {
      shadow: [{ shadow: ["pop", "dlg"] }],
    },
  },
});

export function cn(...inputs: ClassValue[]): string {
  return twMerge(clsx(inputs));
}
