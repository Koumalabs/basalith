// @vitest-environment jsdom
import { beforeEach, expect, test } from "vitest";
import { initInstallTabs } from "../src/scripts/installTabs";

beforeEach(() => {
  document.body.innerHTML = `
    <div class="install" data-install>
      <div role="tablist" aria-label="Install">
        <button role="tab" id="t-you" aria-selected="true" tabindex="0" data-label="Copy install command">For you</button>
        <button role="tab" id="t-agent" aria-selected="false" tabindex="-1" data-label="Copy agent skills command">For your agent</button>
      </div>
      <div class="cmd" role="tabpanel" aria-labelledby="t-you">
        <code>curl -fsSL https://basalith.dev/install.sh | sh</code><code class="off">npx skills add Koumalabs/basalith</code>
        <button type="button" data-copy aria-label="Copy install command">Copy</button>
      </div>
    </div>`;
  initInstallTabs();
});

const tab = (id: string) => document.getElementById(id) as HTMLButtonElement;
const code = () => document.querySelector("code:not(.off)")!.textContent;
const shown = () => document.querySelectorAll("code:not(.off)").length;

test("the agent tab shows the skills command and becomes the selected tab", () => {
  tab("t-agent").click();
  expect(code()).toBe("npx skills add Koumalabs/basalith");
  expect(shown()).toBe(1);
  expect(tab("t-agent").getAttribute("aria-selected")).toBe("true");
  expect(tab("t-you").getAttribute("aria-selected")).toBe("false");
  expect(tab("t-agent").tabIndex).toBe(0);
  expect(tab("t-you").tabIndex).toBe(-1);
  expect(document.querySelector(".cmd")!.getAttribute("aria-labelledby")).toBe("t-agent");
  expect(document.querySelector("[data-copy]")!.getAttribute("aria-label")).toBe("Copy agent skills command");
});
test("back to the first tab gives the install command again", () => {
  tab("t-agent").click();
  tab("t-you").click();
  expect(code()).toBe("curl -fsSL https://basalith.dev/install.sh | sh");
});
test("arrow keys move to the other tab, select it and focus it", () => {
  tab("t-you").focus();
  tab("t-you").dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
  expect(document.activeElement).toBe(tab("t-agent"));
  expect(code()).toBe("npx skills add Koumalabs/basalith");
  tab("t-agent").dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
  expect(document.activeElement).toBe(tab("t-you"));
});
