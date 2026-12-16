// The "For you / For your agent" switch above the install command. Tab i
// shows code i of the panel (the others get .off: hidden but still taking
// their width, so the box does not change size), and sets the copy button's
// label (data-label). Without JavaScript, the first command stays shown.
function select(root: Element, tab: HTMLButtonElement, focus: boolean): void {
  const tabs = [...root.querySelectorAll<HTMLButtonElement>('[role="tab"]')];
  const i = tabs.indexOf(tab);
  tabs.forEach(t => {
    const on = t === tab;
    t.setAttribute("aria-selected", String(on));
    t.tabIndex = on ? 0 : -1;
  });
  const panel = root.querySelector('[role="tabpanel"]');
  panel?.setAttribute("aria-labelledby", tab.id);
  panel?.querySelectorAll("code").forEach((c, j) => c.classList.toggle("off", j !== i));
  const copy = panel?.querySelector("[data-copy]");
  if (copy && tab.dataset.label) copy.setAttribute("aria-label", tab.dataset.label);
  if (focus) tab.focus();
}

export function initInstallTabs(): void {
  document.querySelectorAll("[data-install]").forEach(root => {
    const tabs = [...root.querySelectorAll<HTMLButtonElement>('[role="tab"]')];
    tabs.forEach((tab, i) => {
      tab.addEventListener("click", () => select(root, tab, false));
      tab.addEventListener("keydown", e => {
        const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key];
        if (step === undefined) return;
        e.preventDefault();
        select(root, tabs[(i + step + tabs.length) % tabs.length], true);
      });
    });
  });
}
