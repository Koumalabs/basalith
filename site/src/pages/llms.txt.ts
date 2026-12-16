import type { APIRoute } from "astro";
import { INSTALL_COMMAND, REPO_URL, SITE_DOMAIN } from "../config";
import { SECTION_TITLES, docPages, repoSkills } from "../llms/pages";

// llms.txt (https://llmstxt.org): a summary, then the documentation pages by section.
export const GET: APIRoute = async () => {
  const pages = await docPages();
  const lines = [
    "# Basalith",
    "",
    "> Basalith turns a blank VPS into a Postgres 18 server ready for serverless apps: a PgBouncer pooler with TLS on port 6432, nightly backups, and a web console reached through an SSH tunnel. Open source (AGPL-3.0).",
    "",
    `Install on the server: \`${INSTALL_COMMAND}\`. Each database gets a \`DATABASE_URL\` (pooler, transaction mode, for the app) and a \`DIRECT_URL\` (database \`<name>_migrate\`, session mode, for migrations, pg_dump and pg_restore). Postgres itself is never exposed: everything goes through the pooler.`,
    "",
    `The whole documentation in one file: [llms-full.txt](https://${SITE_DOMAIN}/llms-full.txt). Source code: [GitHub](${REPO_URL}).`,
  ];
  for (const [section, title] of Object.entries(SECTION_TITLES)) {
    const inSection = pages.filter(p => p.section === section);
    if (!inSection.length) continue;
    lines.push("", `## ${title}`, "");
    for (const p of inSection) lines.push(`- [${p.title}](${p.url}): ${p.description}`);
  }
  lines.push(
    "",
    "## Agent skills",
    "",
    "Install them in a coding agent with `npx skills add Koumalabs/basalith` (one: `--skill <name>`). Details: " +
      `[AI agents](https://${SITE_DOMAIN}/docs/guides/ai-agents/).`,
    "",
  );
  for (const s of repoSkills()) lines.push(`- [${s.name}](${REPO_URL}/blob/main/skills/${s.name}/SKILL.md): ${s.description}`);
  return new Response(lines.join("\n") + "\n", { headers: { "Content-Type": "text/plain; charset=utf-8" } });
};
