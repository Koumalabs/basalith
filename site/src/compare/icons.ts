import type { Verdict } from "./data";

// Shared by the server render and the browser script, so both draw the same markup.
export const VERDICT_ICON: Record<Verdict, string> = {
  yes: '<svg class="vi" viewBox="0 0 16 16" width="14" height="14" aria-hidden="true"><path d="M3.5 8.5l3 3 6-7" fill="none" stroke="#a3c27a" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"></path></svg>',
  partly:
    '<svg class="vi" viewBox="0 0 16 16" width="14" height="14" aria-hidden="true"><path d="M4 8h8" fill="none" stroke="#e0b64a" stroke-width="1.8" stroke-linecap="round"></path></svg>',
  no: '<svg class="vi" viewBox="0 0 16 16" width="14" height="14" aria-hidden="true"><path d="M5 5l6 6M11 5l-6 6" fill="none" stroke="#6b737b" stroke-width="1.6" stroke-linecap="round"></path></svg>',
};

export const VERDICT_LABEL: Record<Verdict, string> = { yes: "Yes", partly: "Partly", no: "No" };

export function verdictItem(verdict: Verdict, text: string): string {
  return `<li class="${verdict}">${VERDICT_ICON[verdict]}<span class="sr-only">${VERDICT_LABEL[verdict]}: </span><span>${text}</span></li>`;
}

export const EMPTY_ITEM = '<li class="no"><span>Tick what matters to you.</span></li>';
