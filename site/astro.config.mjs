import { defineConfig } from "astro/config";
import starlight from "@astrojs/starlight";
import starlightLinksValidator from "starlight-links-validator";
import { LAUNCHED, REPO_URL, SITE_DOMAIN } from "./src/config.ts";

export default defineConfig({
  // With a site URL, Starlight adds @astrojs/sitemap itself: sitemap-index.xml
  // lists every page, the landing page and /legal included.
  site: `https://${SITE_DOMAIN}`,
  output: "static",
  integrations: [
    starlight({
      title: "Basalith",
      description: "Documentation of Basalith: Postgres for your serverless apps, on a server you own.",
      logo: { src: "./src/assets/pebble.svg", alt: "" },
      favicon: "/favicon.svg",
      social: [{ icon: "github", label: "GitHub", href: REPO_URL }],
      customCss: [
        "@fontsource-variable/instrument-sans",
        "@fontsource-variable/jetbrains-mono",
        "./src/styles/docs.css",
      ],
      // Dark only, like the rest of the site.
      components: {
        ThemeProvider: "./src/components/docs/ThemeProvider.astro",
        ThemeSelect: "./src/components/docs/ThemeSelect.astro",
      },
      expressiveCode: { themes: ["github-dark-default"] },
      head: LAUNCHED ? [] : [{ tag: "meta", attrs: { name: "robots", content: "noindex" } }],
      sidebar: [
        { label: "Introduction", link: "/docs/" },
        { label: "Get started", items: [{ autogenerate: { directory: "docs/getting-started" } }] },
        { label: "Guides", items: [{ autogenerate: { directory: "docs/guides" } }] },
        { label: "Reference", items: [{ autogenerate: { directory: "docs/reference" } }] },
        { label: "Troubleshooting", items: [{ autogenerate: { directory: "docs/troubleshooting" } }] },
      ],
      plugins: [starlightLinksValidator()],
    }),
  ],
});
