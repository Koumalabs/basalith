// The seed scripts, imported with PGlite (pg.ts), never on the first paint.
import type { SeedName } from "../pg";
import { analyticsSeed } from "./analytics";
import { blogSeed } from "./blog";
import { shopSeed } from "./shop";

export function seedSQL(seed: SeedName): string {
  return { shop: shopSeed, blog: blogSeed, analytics: analyticsSeed }[seed];
}
