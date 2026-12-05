import { CRITERIA, PRODUCTS, type CriterionId } from "../compare/data";
import { EMPTY_ITEM, verdictItem } from "../compare/icons";
import { formatScore, rank } from "../compare/rank";

const BEST_MATCH = "Best match";

export function mountCompare(root: HTMLElement): void {
  const list = root.querySelector<HTMLElement>(".ranking");
  if (!list) return;
  const boxes = [...root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')];
  const reduced = () => window.matchMedia?.("(prefers-reduced-motion: reduce)").matches ?? false;
  const known = new Set<string>(CRITERIA.map(c => c.id));

  function render(animate: boolean): void {
    const on = boxes.filter(b => b.checked && known.has(b.value)).map(b => b.value as CriterionId);
    const ranked = rank(on);
    const cards = [...list!.querySelectorAll<HTMLElement>("[data-product]")];
    // Drop any slide still in flight so a quick double-tick cannot compound transforms.
    for (const card of cards) {
      card.style.transition = "none";
      card.style.transform = "";
    }
    const before = new Map(cards.map(c => [c, c.getBoundingClientRect().top]));

    for (const { id, score, best } of ranked) {
      const card = list!.querySelector<HTMLElement>(`[data-product="${id}"]`)!;
      const product = PRODUCTS.find(p => p.id === id)!;
      card.querySelector(".verdicts")!.innerHTML = on.length
        ? on.map(c => verdictItem(product.verdicts[c].verdict, product.verdicts[c].text)).join("")
        : EMPTY_ITEM;
      card.querySelector(".score")!.textContent = on.length ? formatScore(score, on.length) : "";
      card.querySelector<HTMLElement>(".bar i")!.style.width = on.length ? `${(score / on.length) * 100}%` : "0";
      card.querySelector(".badge")!.textContent = best ? BEST_MATCH : "";
      card.classList.toggle("top", best);
      list!.appendChild(card);
    }

    if (!animate || reduced()) {
      for (const card of cards) card.style.transition = "";
      return;
    }
    for (const card of cards) {
      const delta = before.get(card)! - card.getBoundingClientRect().top;
      if (delta) card.style.transform = `translateY(${delta}px)`;
    }
    // One reflow so every inverted position is computed before the slide starts.
    void list!.offsetHeight;
    requestAnimationFrame(() => {
      for (const card of cards) {
        card.style.transition = "";
        card.style.transform = "";
      }
    });
  }

  for (const b of boxes) b.addEventListener("change", () => render(true));
  render(false);
}
