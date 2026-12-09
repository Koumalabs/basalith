export type Verdict = "yes" | "partly" | "no";
export type ProductId = "basalith" | "neon" | "supabase";
export type CriterionId = "price" | "data" | "oss" | "branch" | "zero" | "pitr" | "baas" | "noops";

export interface Cell {
  verdict: Verdict;
  text: string;
  source?: string;
  checked?: string;
}

export const CHECKED_ON = "December 2026";

export const CRITERIA: { id: CriterionId; title: string; hint: string; defaultOn: boolean }[] = [
  { id: "price", title: "A fixed monthly price", hint: "No bill that grows with traffic", defaultOn: true },
  { id: "data", title: "Data on a server I control", hint: "The machine and the country are yours", defaultOn: true },
  { id: "oss", title: "All the code open source", hint: "Read it, run it, fork it", defaultOn: true },
  { id: "branch", title: "A database branch per pull request", hint: "Preview deployments with their own data", defaultOn: false },
  { id: "zero", title: "Scales to zero when idle", hint: "Side projects that cost nothing at rest", defaultOn: false },
  { id: "pitr", title: "Restore to any minute", hint: "Point-in-time recovery", defaultOn: false },
  { id: "baas", title: "Auth, storage and realtime", hint: "A backend next to the database", defaultOn: false },
  { id: "noops", title: "No server to look after", hint: "Someone else is on call", defaultOn: false },
];

export const PRODUCTS: { id: ProductId; name: string; verdicts: Record<CriterionId, Cell> }[] = [
  {
    id: "basalith",
    name: "Basalith",
    verdicts: {
      price: { verdict: "yes", text: "Fixed: your VPS" },
      data: { verdict: "yes", text: "On your own server" },
      oss: { verdict: "yes", text: "All of it, AGPL-3.0" },
      branch: { verdict: "no", text: "No branching" },
      zero: { verdict: "no", text: "Always on" },
      pitr: { verdict: "no", text: "Nightly dumps only" },
      baas: { verdict: "no", text: "Plain Postgres" },
      noops: { verdict: "partly", text: "You run it; security updates install themselves" },
    },
  },
  {
    id: "neon",
    name: "Neon",
    verdicts: {
      price: { verdict: "no", text: "Pay as you go, no monthly minimum", source: "https://neon.com/pricing", checked: "2026-12-09" },
      data: { verdict: "no", text: "Their cloud", source: "https://neon.com/pricing", checked: "2026-12-09" },
      oss: { verdict: "partly", text: "Open-source core", source: "https://github.com/neondatabase/neon", checked: "2026-12-05" },
      branch: { verdict: "yes", text: "Branches in seconds", source: "https://neon.com/docs/introduction/branching", checked: "2026-12-05" },
      zero: { verdict: "yes", text: "Scales to zero", source: "https://neon.com/docs/introduction/scale-to-zero", checked: "2026-12-05" },
      pitr: { verdict: "yes", text: "Point-in-time restore", source: "https://neon.com/docs/introduction/point-in-time-restore", checked: "2026-12-05" },
      baas: { verdict: "partly", text: "Auth and storage; realtime in beta", source: "https://neon.com/pricing", checked: "2026-12-09" },
      noops: { verdict: "yes", text: "Fully managed", source: "https://neon.com/pricing", checked: "2026-12-09" },
    },
  },
  {
    id: "supabase",
    name: "Supabase",
    verdicts: {
      price: { verdict: "partly", text: "Plans, plus usage", source: "https://supabase.com/pricing", checked: "2026-12-09" },
      data: { verdict: "partly", text: "Their cloud, or self-host", source: "https://supabase.com/docs/guides/self-hosting", checked: "2026-12-05" },
      oss: { verdict: "yes", text: "Open source, self-hostable", source: "https://github.com/supabase/supabase", checked: "2026-12-05" },
      branch: { verdict: "partly", text: "Branching on paid plans", source: "https://supabase.com/pricing", checked: "2026-12-09" },
      zero: { verdict: "no", text: "Always on; Free pauses when idle", source: "https://supabase.com/pricing", checked: "2026-12-09" },
      pitr: { verdict: "partly", text: "Point-in-time as an add-on", source: "https://supabase.com/docs/guides/platform/backups", checked: "2026-12-09" },
      baas: { verdict: "yes", text: "Auth, storage, realtime", source: "https://supabase.com/pricing", checked: "2026-12-09" },
      noops: { verdict: "yes", text: "Fully managed", source: "https://supabase.com/pricing", checked: "2026-12-09" },
    },
  },
];
