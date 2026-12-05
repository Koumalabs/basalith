import { describe, expect, it } from "vitest";
import { connections } from "./num";

describe("connections", () => {
  it.each([
    [0, "0 connections"],
    [1, "1 connection"],
    [2, "2 connections"],
    [1000, "1,000 connections"],
  ])("%d", (n, text) => {
    expect(connections(n)).toBe(text);
  });
});
