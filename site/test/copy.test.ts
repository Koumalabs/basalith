// @vitest-environment jsdom
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { copyCommand, initCopyButtons } from "../src/scripts/copy";

let button: HTMLButtonElement;
beforeEach(() => {
  document.body.innerHTML = `<div class="cmd"><code id="c">curl …</code><button type="button">Copy</button><span data-copy-status></span></div>`;
  button = document.querySelector("button")!;
});

test("copies with the clipboard and says Copied", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  expect(await copyCommand(button, "curl …", { writeText })).toBe("copied");
  expect(button.textContent).toBe("Copied");
});
test("without a clipboard, selects the command and says Press Ctrl+C", async () => {
  expect(await copyCommand(button, "curl …", undefined)).toBe("selected");
  expect(button.textContent).toBe("Press Ctrl+C");
  expect(window.getSelection()?.toString()).toBe("curl …");
});
test("a refused clipboard falls back to selecting", async () => {
  const writeText = vi.fn().mockRejectedValue(new Error("denied"));
  expect(await copyCommand(button, "curl …", { writeText })).toBe("selected");
});

test("two quick clicks reset the label once, 2.5 s after the last click", async () => {
  vi.useFakeTimers();
  const writeText = vi.fn().mockResolvedValue(undefined);
  await copyCommand(button, "curl …", { writeText });
  await vi.advanceTimersByTimeAsync(2000);
  await copyCommand(button, "curl …", { writeText });
  await vi.advanceTimersByTimeAsync(2000);
  expect(button.textContent).toBe("Copied");
  await vi.advanceTimersByTimeAsync(500);
  expect(button.textContent).toBe("Copy");
  expect(document.querySelector("[data-copy-status]")?.textContent).toBe("");
});
test("the result is announced in the status region", async () => {
  await copyCommand(button, "curl …", undefined);
  expect(document.querySelector("[data-copy-status]")?.textContent).toBe("Press Ctrl+C");
});
afterEach(() => vi.useRealTimers());

test("the Copy button copies the command shown, not the hidden one", async () => {
  document.body.innerHTML = `<div class="cmd"><code class="off">curl …</code><code>npx skills add Koumalabs/basalith</code><button type="button" data-copy>Copy</button></div>`;
  const writeText = vi.fn().mockResolvedValue(undefined);
  Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
  initCopyButtons();
  document.querySelector<HTMLButtonElement>("[data-copy]")!.click();
  await vi.waitFor(() => expect(writeText).toHaveBeenCalledWith("npx skills add Koumalabs/basalith"));
});
