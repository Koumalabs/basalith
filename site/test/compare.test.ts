// @vitest-environment jsdom
import { beforeEach, expect, test } from "vitest";
import { CRITERIA, PRODUCTS } from "../src/compare/data";
import { mountCompare } from "../src/scripts/compare";

let root: HTMLElement;
const boxes = () => [...root.querySelectorAll<HTMLInputElement>("input[type=checkbox]")];
const names = () => [...root.querySelectorAll<HTMLElement>("[data-product-name]")].map(c => c.dataset.productName);
const badges = () => [...root.querySelectorAll(".badge")].filter(b => b.textContent === "Best match");
function tick(...ids: string[]) {
  for (const b of boxes()) {
    b.checked = ids.includes(b.value);
    b.dispatchEvent(new Event("change", { bubbles: true }));
  }
}

beforeEach(() => {
  window.matchMedia = ((q: string) => ({ matches: true, media: q })) as unknown as typeof window.matchMedia;
  const card = (p: (typeof PRODUCTS)[number]) =>
    `<li data-product-name="${p.name}" data-product="${p.id}"><span class="badge"></span><span class="score"></span><div class="bar"><i></i></div><ul class="verdicts"></ul></li>`;
  root = document.createElement("div");
  root.innerHTML =
    `<fieldset>${CRITERIA.map(c => `<input type="checkbox" value="${c.id}"${c.defaultOn ? " checked" : ""}>`).join("")}</fieldset>` +
    `<ol class="ranking" aria-live="polite">${PRODUCTS.map(card).join("")}</ol>`;
  document.body.replaceChildren(root);
  mountCompare(root);
});

test("default state: Basalith first with the badge", () => {
  expect(names()).toEqual(["Basalith", "Supabase", "Neon"]);
  expect(badges().length).toBe(1);
  expect(root.querySelector(".score")?.textContent).toBe("3 of 3");
});
test("nothing ticked: message, no NaN, no badge", () => {
  tick();
  expect(root.textContent).toContain("Tick what matters to you.");
  expect(root.textContent).not.toContain("NaN");
  expect(badges().length).toBe(0);
});
test("branch and zero put Neon first with the badge", () => {
  tick("branch", "zero");
  expect(names()[0]).toBe("Neon");
  expect(badges().length).toBe(1);
  expect(root.querySelector("[data-product-name=Neon] .badge")?.textContent).toBe("Best match");
});

test("the slide forces a reflow between the inverted transform and its release", () => {
  window.matchMedia = ((q: string) => ({ matches: false, media: q })) as unknown as typeof window.matchMedia;
  const list = root.querySelector(".ranking") as HTMLElement;
  const top = (el: Element) => [...list.children].indexOf(el) * 100;
  const proto = HTMLElement.prototype;
  const rect = proto.getBoundingClientRect;
  proto.getBoundingClientRect = function (this: HTMLElement) {
    return { top: top(this) } as DOMRect;
  };
  const events: string[] = [];
  Object.defineProperty(list, "offsetHeight", {
    configurable: true,
    get() {
      const moved = [...list.children].filter(c => (c as HTMLElement).style.transform);
      events.push(`reflow:${moved.length}`);
      return 0;
    },
  });
  let release: FrameRequestCallback | undefined;
  window.requestAnimationFrame = ((cb: FrameRequestCallback) => ((release = cb), 1)) as typeof window.requestAnimationFrame;
  try {
    tick("branch", "zero");
    expect(events.length).toBeGreaterThan(0);
    expect(events.some(e => /^reflow:[1-9]/.test(e))).toBe(true);
    
    expect(release).toBeDefined();
    release!(0);
    expect([...list.children].every(c => !(c as HTMLElement).style.transform)).toBe(true);
  } finally {
    proto.getBoundingClientRect = rect;
  }
});
