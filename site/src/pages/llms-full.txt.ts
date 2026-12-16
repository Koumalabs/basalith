import type { APIRoute } from "astro";
import { SITE_DOMAIN } from "../config";
import { docPages } from "../llms/pages";

// Every documentation page in one Markdown file, in the order of the sidebar.
// Each page keeps its Markdown body; its title becomes a level-1 heading,
// followed by its address. Links to the site become absolute.
export const GET: APIRoute = async () => {
  const parts = ["# Basalith", "", "The complete Basalith documentation, one page after another.", ""];
  for (const p of await docPages()) {
    parts.push("---", "", `# ${p.title}`, "", `Source: ${p.url}`, "", p.description, "", p.body.replaceAll("](/", `](https://${SITE_DOMAIN}/`), "");
  }
  return new Response(parts.join("\n"), { headers: { "Content-Type": "text/markdown; charset=utf-8" } });
};
