import { afterEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { useCopy } from "./useCopy";

function clipboard(writeText: (t: string) => Promise<void>) {
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
}

afterEach(() => {
  Reflect.deleteProperty(document, "execCommand");
  vi.useRealTimers();
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: undefined });
});

describe("useCopy", () => {
  it("copies, says 'ok' then goes back to idle after 2 s", async () => {
    vi.useFakeTimers();
    const writeText = vi.fn(async () => {});
    clipboard(writeText);
    const { result } = renderHook(() => useCopy());
    await act(async () => { await result.current.copy("abc"); });
    expect(writeText).toHaveBeenCalledWith("abc");
    expect(result.current.state).toBe("ok");
    await act(async () => { await vi.advanceTimersByTimeAsync(1999); });
    expect(result.current.state).toBe("ok");
    await act(async () => { await vi.advanceTimersByTimeAsync(1); });
    expect(result.current.state).toBe("idle");
  });

  it("without a clipboard: 'fail', onFail called, then idle", async () => {
    vi.useFakeTimers();
    const onFail = vi.fn();
    const { result } = renderHook(() => useCopy({ resetMs: 3000, onFail }));
    await act(async () => { await result.current.copy("abc"); });
    expect(result.current.state).toBe("fail");
    expect(onFail).toHaveBeenCalledTimes(1);
    await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
    expect(result.current.state).toBe("idle");
  });

  it("resetFailure false: the failure stays, a successful copy clears it", async () => {
    vi.useFakeTimers();
    clipboard(async () => { throw new Error("refus"); });
    const { result } = renderHook(() => useCopy({ resetFailure: false }));
    await act(async () => { await result.current.copy("abc"); });
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
    expect(result.current.state).toBe("fail");
    clipboard(async () => {});
    await act(async () => { await result.current.copy("abc"); });
    expect(result.current.state).toBe("ok");
  });

  it("unmounted during the copy: no state, no onFail, no timer", async () => {
    vi.useFakeTimers();
    let reject: (() => void) | null = null;
    clipboard(() => new Promise<void>((_, r) => { reject = () => r(new Error("refus")); }));
    const onFail = vi.fn();
    const { result, unmount } = renderHook(() => useCopy({ onFail }));
    let pending: Promise<void> | null = null;
    act(() => { pending = result.current.copy("abc"); });
    unmount();
    await act(async () => { reject!(); await pending; });
    expect(onFail).not.toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);
  });

  it("without navigator.clipboard: execCommand fallback, state ok, textarea removed", async () => {
    let seen = "";
    document.execCommand = vi.fn(() => {
      seen = document.querySelector("textarea")?.value ?? "";
      return true;
    });
    const { result } = renderHook(() => useCopy());
    await act(async () => { await result.current.copy("x"); });
    expect(document.execCommand).toHaveBeenCalledWith("copy");
    expect(seen).toBe("x");
    expect(result.current.state).toBe("ok");
    expect(document.querySelector("textarea")).toBeNull();
  });

  it("fallback in a modal window: textarea placed in the window (the rest is inert)", async () => {
    const dialog = document.createElement("dialog");
    dialog.setAttribute("open", "");
    const button = document.createElement("button");
    dialog.appendChild(button);
    document.body.appendChild(dialog);
    button.focus();
    let parent: Element | null = null;
    document.execCommand = vi.fn(() => {
      parent = document.querySelector("textarea")?.parentElement ?? null;
      return true;
    });
    try {
      const { result } = renderHook(() => useCopy());
      await act(async () => { await result.current.copy("x"); });
      expect(parent).toBe(dialog);
      expect(result.current.state).toBe("ok");
      expect(document.querySelector("textarea")).toBeNull();
      expect(document.activeElement).toBe(button);
    } finally {
      dialog.remove();
    }
  });

  it("fallback that fails too: state fail", async () => {
    document.execCommand = vi.fn(() => false);
    const { result } = renderHook(() => useCopy());
    await act(async () => { await result.current.copy("x"); });
    expect(result.current.state).toBe("fail");
    expect(document.querySelector("textarea")).toBeNull();
  });
  it("fallback: the focus goes back to the element active before the copy", async () => {
    const button = document.createElement("button");
    document.body.appendChild(button);
    button.focus();
    let during: Element | null = null;
    document.execCommand = vi.fn(() => {
      during = document.activeElement;
      return true;
    });
    const { result } = renderHook(() => useCopy());
    await act(async () => { await result.current.copy("x"); });
    expect(during).toBeInstanceOf(HTMLTextAreaElement);
    expect(document.activeElement).toBe(button);
    button.remove();
  });
});
