import { describe, expect, it } from "vitest";
import { ACTIVE_STROKE, strokeOffenders } from "./guards";

describe("colored stroke guard", () => {
  it("spots a colored stroke", () => {
    expect(
      strokeOffenders("bg-surface-3 border-brand ring-2 ring-warn/40 text-t1 focus-visible:outline-brand"),
    ).toEqual(["border-brand", "ring-warn/40"]);
  });

  it("spots a stroke behind a variant", () => {
    expect(
      strokeOffenders("aria-pressed:border-brand-line data-[state=on]:ring-err/40 hover:focus-visible:ring-brand"),
    ).toEqual(["aria-pressed:border-brand-line", "data-[state=on]:ring-err/40"]);
  });

  it("covers the other prefixes and sides", () => {
    expect(strokeOffenders("outline-warn shadow-brand decoration-err divide-brand border-l-brand")).toHaveLength(5);
  });

  it("lets neutral strokes through", () => {
    expect(strokeOffenders("border border-line-3 ring-2 shadow-pop outline-offset-2 text-brand")).toEqual([]);
    expect(ACTIVE_STROKE.test("border-line-2")).toBe(false);
    expect(ACTIVE_STROKE.test("border-brand")).toBe(true);
  });

  it("accepts the keyboard focus ring under all its variants", () => {
    expect(
      strokeOffenders("has-focus-visible:outline-brand group-focus-visible:ring-brand peer-focus-visible:outline-brand"),
    ).toEqual([]);
  });

  it("refuses colored has-checked and group-hover", () => {
    expect(strokeOffenders("has-checked:border-brand group-hover:ring-brand")).toEqual([
      "has-checked:border-brand",
      "group-hover:ring-brand",
    ]);
  });
});
