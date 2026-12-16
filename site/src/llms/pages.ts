import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { getCollection } from "astro:content";
import { SITE_DOMAIN } from "../config";

// The documentation pages in the order of the sidebar: the introduction,
// then each section, by sidebar order then title.
const SECTIONS = ["", "getting-started", "guides", "reference", "troubleshooting"] as const;
export const SECTION_TITLES: Record<(typeof SECTIONS)[number], string> = {
  "": "Introduction",
  "getting-started": "Get started",
  guides: "Guides",
  reference: "Reference",
  troubleshooting: "Troubleshooting",
};

export type DocPage = {
  section: (typeof SECTIONS)[number];
  url: string;
  title: string;
  description: string;
  body: string;
};

export async function docPages(): Promise<DocPage[]> {
  const entries = await getCollection("docs", e => e.id === "docs" || e.id.startsWith("docs/"));
  const pages = entries.map(e => {
    // Starlight ids drop "index": docs, docs/guides/connect-an-app, docs/troubleshooting.
    const first = e.id.split("/")[1] ?? "";
    const section = (SECTIONS as readonly string[]).includes(first) ? (first as DocPage["section"]) : "";
    return {
      section,
      order: e.data.sidebar?.order ?? Number.MAX_SAFE_INTEGER,
      url: `https://${SITE_DOMAIN}/${e.id}/`,
      title: e.data.title,
      description: e.data.description ?? "",
      body: (e.body ?? "").trim(),
    };
  });
  pages.sort((a, b) =>
    SECTIONS.indexOf(a.section) - SECTIONS.indexOf(b.section) || a.order - b.order || a.title.localeCompare(b.title));
  return pages.map(({ order: _order, ...p }) => p);
}

// The agent skills of the repository (../skills), read at build time.
export type Skill = { name: string; description: string };

export function repoSkills(): Skill[] {
  const dir = join(process.cwd(), "..", "skills");
  return readdirSync(dir)
    .filter(d => !d.startsWith("."))
    .sort()
    .map(name => {
      const md = readFileSync(join(dir, name, "SKILL.md"), "utf8");
      const description = /^description: (.*)$/m.exec(md)?.[1] ?? "";
      return { name, description };
    });
}
