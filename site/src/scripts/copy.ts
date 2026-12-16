export type CopyResult = "copied" | "selected";

const timers = new WeakMap<HTMLButtonElement, ReturnType<typeof setTimeout>>();

function setLabel(button: HTMLButtonElement, label: string, original: string): void {
  button.textContent = label;
  const status = button.closest(".cmd")?.querySelector("[data-copy-status]");
  if (status) status.textContent = label;
  clearTimeout(timers.get(button));
  timers.set(
    button,
    setTimeout(() => {
      button.textContent = original;
      if (status) status.textContent = "";
    }, 2500),
  );
}

function selectCommand(button: HTMLButtonElement): void {
  const node = button.closest(".cmd")?.querySelector("code:not(.off)");
  if (!node) return;
  const range = document.createRange();
  range.selectNodeContents(node);
  const selection = window.getSelection();
  selection?.removeAllRanges();
  selection?.addRange(range);
}

export async function copyCommand(
  button: HTMLButtonElement,
  text: string,
  clipboard?: Pick<Clipboard, "writeText">,
): Promise<CopyResult> {
  const original = button.dataset.label ?? button.textContent ?? "Copy";
  button.dataset.label = original;
  if (clipboard) {
    try {
      await clipboard.writeText(text);
      setLabel(button, "Copied", original);
      return "copied";
    } catch {
      // Permission refused: fall through to the selection.
    }
  }
  selectCommand(button);
  setLabel(button, "Press Ctrl+C", original);
  return "selected";
}

export function initCopyButtons(): void {
  document.querySelectorAll<HTMLButtonElement>("button[data-copy]").forEach(button => {
    button.addEventListener("click", () => {
      const text = button.closest(".cmd")?.querySelector("code:not(.off)")?.textContent ?? "";
      void copyCommand(button, text, navigator.clipboard);
    });
  });
}
