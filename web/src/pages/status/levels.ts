import type { StatusLevel, StatusRange } from "../../api-types";

// Level text, shared by the Server health page and the health line of the home page.
export const LEVELS: Record<StatusLevel, string> = { ok: "All good", warning: "Needs attention", alert: "Alert" };

// Chart periods, shared by the Server health page and the database overview.
export const RANGES: { value: StatusRange; label: string }[] = [
  { value: "1h", label: "1 h" },
  { value: "24h", label: "24 h" },
  { value: "7d", label: "7 d" },
];

// Tone of the pill (Pill) and the tile of a level.
export const TONES: Record<StatusLevel, "ok" | "warn" | "err"> = { ok: "ok", warning: "warn", alert: "err" };
