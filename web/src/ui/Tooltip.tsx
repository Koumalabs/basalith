import { cloneElement } from "react";
import type { ReactElement } from "react";

type Hint = { title?: string; "aria-label"?: string };

// Help bubble: native `title` and accessible name, no floating element.
export function Tooltip({ label, children }: { label: string; children: ReactElement<Hint> }) {
  return cloneElement(children, { title: label, "aria-label": children.props["aria-label"] ?? label });
}
