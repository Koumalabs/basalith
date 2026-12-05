import { afterEach, describe, expect, it, vi } from "vitest";
import { clearPlaces, loadPlaces, savePlaces } from "./places";

afterEach(() => {
  vi.restoreAllMocks();
  localStorage.clear();
});

describe("places", () => {
  it("keeps the place of the cards per database and per schema", () => {
    savePlaces("boutique", "public", { "public.clients": { x: 10, y: 20 } });
    expect(localStorage.getItem("basalith.schema.boutique.public")).toBe('{"public.clients":{"x":10,"y":20}}');
    expect(loadPlaces("boutique", "public")).toEqual({ "public.clients": { x: 10, y: 20 } });
    expect(loadPlaces("boutique", "ventes")).toEqual({});
    expect(loadPlaces("blog", "public")).toEqual({});
    clearPlaces("boutique", "public");
    expect(loadPlaces("boutique", "public")).toEqual({});
  });

  it("unreadable value or storage unavailable: nothing kept, no error", () => {
    localStorage.setItem("basalith.schema.boutique.public", "{not json");
    expect(loadPlaces("boutique", "public")).toEqual({});
    localStorage.setItem("basalith.schema.boutique.public", '{"a":{"x":"1"}}');
    expect(loadPlaces("boutique", "public")).toEqual({});
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("blocked"); });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("blocked"); });
    vi.spyOn(Storage.prototype, "removeItem").mockImplementation(() => { throw new Error("blocked"); });
    expect(loadPlaces("boutique", "public")).toEqual({});
    expect(() => savePlaces("boutique", "public", {})).not.toThrow();
    expect(() => clearPlaces("boutique", "public")).not.toThrow();
  });
});
