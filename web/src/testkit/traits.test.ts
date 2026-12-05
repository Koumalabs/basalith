import { describe, expect, it } from "vitest";
import { traits } from "./traits";

const el = (cls: string, inner = "") => {
  const d = document.createElement("div");
  d.className = cls;
  d.innerHTML = inner;
  return d;
};

describe("traits", () => {
  it("spots border, divider, shadow, ring, outline and underline", () => {
    expect(traits(el("border border-t-2 divide-y divide-line shadow-pop ring-1 outline-2 underline decoration-brand"))).toEqual([
      "border", "border-t-2", "divide-y", "divide-line", "shadow-pop", "ring-1", "outline-2", "underline", "decoration-brand",
    ]);
  });
  it("leaves border-0, outline-none, focus-visible: and the rest", () => {
    expect(traits(el("border-0 outline-none focus-visible:outline-2 bg-warn-soft text-t1 rounded-md"))).toEqual([]);
  });
  it("deep: goes down into the children", () => {
    const d = el("p-2", '<span class="divide-x"></span>');
    expect(traits(d)).toEqual([]);
    expect(traits(d, true)).toEqual(["divide-x"]);
  });
});
