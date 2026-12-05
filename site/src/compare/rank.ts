import { PRODUCTS, type CriterionId, type ProductId, type Verdict } from "./data";

const POINTS: Record<Verdict, number> = { yes: 1, partly: 0.5, no: 0 };

export interface Ranked {
  id: ProductId;
  score: number;
  best: boolean;
}

export function rank(on: CriterionId[]): Ranked[] {
  const scored = PRODUCTS.map((p, index) => ({
    id: p.id,
    score: on.reduce((sum, c) => sum + POINTS[p.verdicts[c].verdict], 0),
    index,
  }));
  // Stable sort: equal scores keep PRODUCTS order (Basalith, Neon, Supabase).
  scored.sort((a, b) => b.score - a.score || a.index - b.index);
  // Only the leader gets the badge, and only when it strictly beats the runner-up.
  const leaderBeatsRunnerUp = scored[0].score > scored[1].score;
  return scored.map(({ id, score }, position) => ({
    id,
    score,
    best: position === 0 && leaderBeatsRunnerUp,
  }));
}

export function formatScore(score: number, total: number): string {
  const shown = Number.isInteger(score) ? String(score) : score.toFixed(1);
  return `${shown} of ${total}`;
}
