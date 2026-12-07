import { afterEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { publishCacheCount, readCacheCount, resetCacheCount, useCacheCount } from "./cacheCount";

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

afterEach(() => {
  vi.unstubAllGlobals();
  resetCacheCount();
});

describe("cacheCount", () => {
  it("published once, seen by every reader; null hides it", () => {
    const { result } = renderHook(() => useCacheCount());
    expect(result.current).toBeNull();
    act(() => publishCacheCount(4));
    expect(result.current).toBe(4);
    act(() => publishCacheCount(null));
    expect(result.current).toBeNull();
  });

  it("readCacheCount: one GET, the number of accesses; off, unreadable list or failure: null", async () => {
    const cases: [Response, number | null][] = [
      [json({ enabled: true, accesses: [{ name: "a" }, { name: "b" }] }), 2],
      [json({ enabled: false }), null],
      [json({ enabled: true, accesses: [], accessesError: "The cache did not answer." }), null],
      [json({ error: { code: "internal", message: "x" } }, 500), null],
    ];
    for (const [res, want] of cases) {
      publishCacheCount(7);
      const f = vi.fn(async () => res);
      vi.stubGlobal("fetch", f);
      await readCacheCount();
      expect(f).toHaveBeenCalledTimes(1);
      expect(String((f.mock.calls[0] as unknown[])[0])).toBe("/api/v1/cache");
      const { result } = renderHook(() => useCacheCount());
      expect(result.current).toBe(want);
    }
  });

  it("a count published while the read runs wins over the read", async () => {
    let answer!: (r: Response) => void;
    vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((r) => { answer = r; })));
    const read = readCacheCount();
    publishCacheCount(3);
    answer(json({ enabled: true, accesses: [{ name: "a" }] }));
    await read;
    const { result } = renderHook(() => useCacheCount());
    expect(result.current).toBe(3);
  });
});
