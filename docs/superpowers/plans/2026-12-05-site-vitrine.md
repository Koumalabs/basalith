# Site vitrine Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Un site vitrine statique en anglais pour Basalith, dans `site/`, déployé par Vercel, avec la comparaison interactive Neon / Supabase et la page `/legal`.

**Architecture:** Projet Astro 7 en sortie statique dans `site/` (indépendant de `web/`). Une page `index.astro` faite de composants de section, un îlot de JavaScript sans framework pour la comparaison et le bouton de copie, une page `legal.astro` alimentée par des variables d'environnement lues au build. `site/vercel.json` porte la redirection `/install.sh` et l'en-tête `noindex`.

**Tech Stack:** Astro 7.4.14, TypeScript, Vitest, `@fontsource-variable/instrument-sans` et `@fontsource-variable/jetbrains-mono`, Node 24 (comme la CI).

**Spec:** `docs/superpowers/specs/2026-12-05-site-vitrine-design.md`. Maquette de référence pour les textes et la mise en page : `docs/design/maquettes/site-vitrine-v3.html`.

## Global Constraints

- Tout le texte visible en anglais ; le garde `internal/frenchguard` (fichiers suivis par git) doit passer.
- Couleurs : fond `#15171a`, `#111316` ; surfaces `#1b1e22`, `#22262b`, `#2b3036` ; lignes `#252a2f`, `#30363c`, `#414950` ; textes `#e8eaec`, `#a9b0b7`, `#8a929a`, `#555c63` ; accent unique olivine `#a3c27a` (fond doux `rgba(163,194,122,.11)`) ; « en partie » `#e0b64a`.
- Polices : Instrument Sans (texte), JetBrains Mono (commandes et terminal seulement), servies par le site via `@fontsource-variable`, jamais Google Fonts.
- Aucun emoji ni pictogramme Unicode (coches, ronds, croix, flèches : SVG) ; aucun liseré de couleur sur le bord d'un élément ; pas de libellé en majuscules espacées ; pas de « → » après un lien.
- Aucun cookie, aucun pisteur, aucune requête vers un tiers depuis la page.
- Versions npm exactes (pas de `^`), comme `web/package.json`.
- Logos Neon et Supabase : Simple Icons (CC0), couleurs `#00E599` et `#3FCF8E`, copiés dans `site/src/assets/`.
- Accessibilité : clavier, focus visible, `prefers-reduced-motion` coupe toutes les animations, comparaison annoncée par `aria-live="polite"`. Responsive jusqu'à 375 px sans défilement horizontal de la page.
- Dépôt et liens : `https://github.com/Koumalabs/basalith` ; docs : `…/blob/main/docs/installation.md` ; sécurité : `…/blob/main/SECURITY.md`.
- Commits terminés par `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>` ; ne jamais commiter `docs/design/maquettes/config-compte-v1.html` ni de `.DS_Store`.

## Review Focus

- Bouton « Copy » sans `navigator.clipboard` (page en HTTP, navigateur ancien, permission refusée) : le texte de la commande est sélectionné et le bouton dit « Press Ctrl+C » au lieu de rester muet. Test : Task 3.
- Écran de 375 px : la commande `curl` et les lignes du terminal défilent dans leur propre boîte ; la page ne défile jamais de côté. Test : Task 3 (règle CSS vérifiée dans le HTML construit) et contrôle visuel Task 8.
- Visiteur sans JavaScript ou avec `prefers-reduced-motion` : toutes les lignes du terminal sont visibles (aucune ne reste à opacité 0), la comparaison montre l'état de départ. Test : Tasks 3 et 4.
- Toutes les cases décochées, puis égalité en tête : aucun « NaN », aucun badge, message « Tick what matters to you. ». Test : Task 2.
- Build Vercel de prévisualisation (`VERCEL_ENV=preview`) ou local sans variables légales : il réussit avec des valeurs d'exemple évidentes ; seul le build de production échoue, en nommant les variables manquantes. Test : Task 6.

---

### Task 1: Squelette du site, déploiement et CI

**Files:**
- Create: `site/package.json`, `site/package-lock.json`, `site/astro.config.mjs`, `site/tsconfig.json`, `site/.gitignore` (`node_modules/`, `.astro/`), `site/src/config.ts`, `site/src/layouts/Base.astro`, `site/src/styles/tokens.css`, `site/src/pages/index.astro` (squelette), `site/public/robots.txt`, `site/public/` (favicon.svg, favicon.ico, apple-touch-icon.png, icon-192.png, icon-512.png, og-image.png copiés de `docs/design/assets/site/`), `site/vercel.json`, `site/test/deploy.test.ts`
- Modify: `.github/workflows/ci.yml` (job `site`), `.github/dependabot.yml` (npm, `/site`)

**Interfaces:**
- Produces: `site/src/config.ts` exporte `SITE_DOMAIN = "get.basalith.dev"`, `INSTALL_COMMAND = \`curl -fsSL https://${SITE_DOMAIN}/install.sh | sh\``, `REPO_URL = "https://github.com/Koumalabs/basalith"`, `DOCS_URL`, `SECURITY_URL`, `INSTALL_SCRIPT_URL = \`${REPO_URL}/releases/latest/download/install.sh\``, `LAUNCHED = false`.
- Produces: `Base.astro` (props `title: string`, `description: string`) : `<meta name="robots" content="noindex">` tant que `LAUNCHED` est faux, pas de `<link rel="canonical">` avant le lancement, `og:image` absolue construite depuis `process.env.VERCEL_PROJECT_PRODUCTION_URL` (absente en local : balise omise), favicons, polices importées, `tokens.css`.
- Scripts npm : `dev`, `build` (`astro build`), `check` (`astro check`), `test` (`vitest run`).

- [ ] **Step 1: Écrire `site/test/deploy.test.ts`** (lit les fichiers, pas de build)

```ts
test("install.sh redirects to the latest release asset", () => {
  const v = JSON.parse(readFileSync("vercel.json", "utf8"));
  expect(v.redirects).toContainEqual({ source: "/install.sh",
    destination: "https://github.com/Koumalabs/basalith/releases/latest/download/install.sh", permanent: false });
});
test("every response says noindex before launch", () => {
  const v = JSON.parse(readFileSync("vercel.json", "utf8"));
  expect(v.headers).toContainEqual({ source: "/(.*)", headers: [{ key: "X-Robots-Tag", value: "noindex" }] });
});
test("robots.txt disallows everything", () => {
  expect(readFileSync("public/robots.txt", "utf8")).toBe("User-agent: *\nDisallow: /\n");
});
test("config builds the command from the domain", () => {
  expect(INSTALL_COMMAND).toBe("curl -fsSL https://get.basalith.dev/install.sh | sh");
  expect(INSTALL_SCRIPT_URL).toBe("https://github.com/Koumalabs/basalith/releases/latest/download/install.sh");
});
```

- [ ] **Step 2: `cd site && npx vitest run`** — attendu : FAIL (fichiers absents).
- [ ] **Step 3: Créer le projet** : `npm install --save-exact astro@7.4.14 @fontsource-variable/instrument-sans @fontsource-variable/jetbrains-mono` et en dev `vitest typescript @astrojs/check` (versions exactes) ; `astro.config.mjs` en `output: "static"` ; les fichiers listés ci-dessus. `tokens.css` reprend les couleurs des contraintes globales en variables CSS. `index.astro` n'affiche pour l'instant que l'en-tête et un `<main>` vide.
- [ ] **Step 4: `npx vitest run && npm run check && npm run build`** — attendu : tests PASS, `astro check` sans erreur, `site/dist/index.html` contient `<meta name="robots" content="noindex">` et aucun `fonts.googleapis.com`.
- [ ] **Step 5: CI et Dependabot** : job `site` dans `ci.yml` calqué sur le job `web` (`working-directory: site`, Node 24, cache `site/package-lock.json`, `npm ci`, `npm run check`, `npm test`, `npm run build`) ; entrée npm hebdomadaire pour `/site` dans `dependabot.yml`. `actionlint .github/workflows/ci.yml` sans erreur.
- [ ] **Step 6: Commit** — `feat(site): Astro skeleton, Vercel redirect and noindex, CI job`

### Task 2: Données de comparaison et classement

**Files:**
- Create: `site/src/compare/data.ts`, `site/src/compare/rank.ts`, `site/test/rank.test.ts`

**Interfaces:**
- Produces (`data.ts`) : `type Verdict = "yes" | "partly" | "no"` ; `type ProductId = "basalith" | "neon" | "supabase"` ; `type CriterionId = "price" | "data" | "oss" | "branch" | "zero" | "pitr" | "baas" | "noops"` ; `CRITERIA: { id: CriterionId; title: string; hint: string; defaultOn: boolean }[]` (titres et lignes d'aide de la maquette, `defaultOn` vrai pour `price`, `data`, `oss`) ; `PRODUCTS: { id: ProductId; name: string; verdicts: Record<CriterionId, { verdict: Verdict; text: string; source?: string; checked?: string }> }[]` dans l'ordre Basalith, Neon, Supabase, avec les verdicts et textes du tableau de la spec ; `CHECKED_ON = "December 2026"` (provisoire, fixé par la Task 7).
- Produces (`rank.ts`) : `rank(on: CriterionId[]): { id: ProductId; score: number; best: boolean }[]` (trié) ; `formatScore(score: number, total: number): string`.

- [ ] **Step 1: Écrire `site/test/rank.test.ts`**

```ts
test("default criteria put Basalith first, alone", () => {
  const r = rank(["price", "data", "oss"]);
  expect(r.map(x => x.id)).toEqual(["basalith", "supabase", "neon"]);
  expect(r[0]).toMatchObject({ score: 3, best: true });
});
test("branching and scale to zero put Neon first", () => {
  expect(rank(["branch", "zero"])[0]).toMatchObject({ id: "neon", best: true });
});
test("auth, storage and realtime put Supabase first", () => {
  expect(rank(["baas"])[0].id).toBe("supabase");
});
test("a shared first place gets no badge, ties keep Basalith, Neon, Supabase order", () => {
  const r = rank(["noops"]); // neon 1, supabase 1, basalith 0.5
  expect(r.map(x => x.id)).toEqual(["neon", "supabase", "basalith"]);
  expect(r.every(x => !x.best)).toBe(true);
});
test("nothing ticked: all zero, no badge, original order", () => {
  const r = rank([]);
  expect(r.map(x => [x.id, x.score, x.best])).toEqual([["basalith", 0, false], ["neon", 0, false], ["supabase", 0, false]]);
});
test("scores show a decimal only for half points", () => {
  expect(formatScore(3, 3)).toBe("3 of 3");
  expect(formatScore(1.5, 3)).toBe("1.5 of 3");
  expect(formatScore(0, 2)).toBe("0 of 2");
});
test("every product has a verdict for every criterion", () => {
  for (const p of PRODUCTS) for (const c of CRITERIA) expect(p.verdicts[c.id]).toBeDefined();
});
```

- [ ] **Step 2: `npx vitest run test/rank.test.ts`** — attendu : FAIL (modules absents).
- [ ] **Step 3: Écrire `data.ts` et `rank.ts`** : oui = 1, en partie = 0,5, non = 0 ; tri stable par score décroissant puis ordre de `PRODUCTS` ; `best` vrai seulement pour le premier et seulement si son score dépasse strictement celui du deuxième.
- [ ] **Step 4: `npx vitest run`** — attendu : PASS.
- [ ] **Step 5: Commit** — `feat(site): comparison data and ranking`

### Task 3: En-tête, ouverture avec terminal, rappel final et pied de page

**Files:**
- Create: `site/src/components/Nav.astro`, `Hero.astro`, `Terminal.astro`, `InstallCommand.astro`, `FinalCall.astro`, `Footer.astro`, `site/src/scripts/copy.ts`, `site/src/components/icons/` (SVG : coche, rond, logo GitHub), `site/test/copy.test.ts`, `site/test/page.test.ts`
- Modify: `site/src/pages/index.astro`

**Interfaces:**
- Consumes: `config.ts` (Task 1).
- Produces: `InstallCommand.astro` (sans props, affiche `INSTALL_COMMAND` et un bouton « Copy ») ; `copy.ts` exporte `copyCommand(button: HTMLButtonElement, text: string, clipboard?: Pick<Clipboard, "writeText">): Promise<"copied" | "selected">` ; `site/test/page.test.ts` contient deux utilitaires, `builtHtml(path = "index.html"): string` (lit `dist/`) et `builtCss(): string` (concatène `dist/_astro/*.css`) ; le fichier lance `astro build` une fois dans un `beforeAll`, pour tester toujours le code courant. Les Tasks 4, 5 et 6 y ajoutent leurs tests.

- [ ] **Step 1: Écrire `site/test/copy.test.ts`** (environnement `jsdom` pour ce fichier)

```ts
test("copies with the clipboard and says Copied", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  expect(await copyCommand(button, "curl …", { writeText })).toBe("copied");
  expect(button.textContent).toBe("Copied");
});
test("without a clipboard, selects the command and says Press Ctrl+C", async () => {
  expect(await copyCommand(button, "curl …", undefined)).toBe("selected");
  expect(button.textContent).toBe("Press Ctrl+C");
  expect(window.getSelection()?.toString()).toBe("curl …");
});
test("a refused clipboard falls back to selecting", async () => {
  const writeText = vi.fn().mockRejectedValue(new Error("denied"));
  expect(await copyCommand(button, "curl …", { writeText })).toBe("selected");
});
```

- [ ] **Step 2: Écrire dans `site/test/page.test.ts`**

```ts
test("the page shows the install command twice and the hero title", () => {
  const html = builtHtml();
  expect(html.match(/curl -fsSL https:\/\/get\.basalith\.dev\/install\.sh \| sh/g)?.length).toBe(2);
  expect(html).toContain("Postgres for your serverless apps, on a server you own.");
});
test("terminal lines are visible without animation", () => {
  const css = builtCss(); // concatène dist/_astro/*.css
  expect(css).toMatch(/prefers-reduced-motion:\s*reduce\)[^}]*\.term-line[^}]*opacity:\s*1/);
});
test("long lines scroll inside their box", () => {
  expect(builtCss()).toMatch(/\.cmd[^}]*overflow-x:\s*auto/);
});
test("no Unicode pictograms in the page", () => {
  expect(builtHtml()).not.toMatch(/[✓✗○●→✕]/u);
});
```

- [ ] **Step 3: Lancer** `npx vitest run` — attendu : FAIL.
- [ ] **Step 4: Construire les composants** d'après la maquette (sections « nav », « hero », rappel final, pied de page) : textes de la maquette ; terminal `sudo basalith install` avec les lignes de la maquette, apparition une à une en CSS seul (`animation-delay`, aucune ligne à opacité 0 si `prefers-reduced-motion: reduce`) ; liens Compare, Open source, FAQ, Docs (`DOCS_URL`), GitHub (`REPO_URL`) ; pied de page : licence, GitHub, Docs, Security (`SECURITY_URL`), Legal notice (`/legal`). Le bouton « Copy » charge `copy.ts` via un `<script>` Astro.
- [ ] **Step 5: `npx vitest run && npm run check`** — attendu : PASS.
- [ ] **Step 6: Commit** — `feat(site): hero with the installer, install command, footer`

### Task 4: Section de comparaison

**Files:**
- Create: `site/src/components/Compare.astro`, `site/src/scripts/compare.ts`, `site/src/assets/neon.svg`, `site/src/assets/supabase.svg`
- Modify: `site/src/pages/index.astro`, `site/test/page.test.ts`

**Interfaces:**
- Consumes: `CRITERIA`, `PRODUCTS`, `CHECKED_ON` (Task 2) ; `rank`, `formatScore` (Task 2) ; `builtHtml` (Task 3).
- Produces: `compare.ts` exporte `mountCompare(root: HTMLElement): void` (lit les cases, appelle `rank`, réordonne les cartes avec un glissement FLIP coupé par `prefers-reduced-motion`, met à jour score, barre, verdicts, badge).

- [ ] **Step 1: Ajouter à `site/test/page.test.ts`**

```ts
test("without JavaScript, the comparison shows the default state", () => {
  const html = builtHtml();
  const order = ["Basalith", "Supabase", "Neon"].map(n => html.indexOf(`data-product-name="${n}"`));
  expect(order).toEqual([...order].sort((a, b) => a - b));
  expect(html).toContain("3 of 3");
  expect(html.match(/Best match/g)?.length).toBe(1);
  expect(html).toContain('aria-live="polite"');
  expect(html).toContain(`Based on the public pages of Neon and Supabase in ${CHECKED_ON}.`);
});
test("the three defaults are ticked, the five others are not", () => {
  const html = builtHtml();
  expect(html.match(/type="checkbox"[^>]*checked/g)?.length).toBe(3);
  expect(html.match(/type="checkbox"/g)?.length).toBe(8);
});
```

- [ ] **Step 2: Lancer** `npx vitest run test/page.test.ts` — attendu : FAIL.
- [ ] **Step 3: Écrire `Compare.astro`** : rendu côté serveur de l'état de départ avec `rank` (mêmes fonctions que le client), puis `mountCompare` ; disposition, textes et icônes de la maquette (section « sorter ») ; logos Simple Icons copiés dans `site/src/assets/`, avec le galet pour Basalith ; carte avec `data-product-name`.
- [ ] **Step 4: `npx vitest run && npm run check && npm run build`** — attendu : PASS.
- [ ] **Step 5: Commit** — `feat(site): interactive comparison with Neon and Supabase`

### Task 5: Sections open source, fonctionnalités, étapes et FAQ

**Files:**
- Create: `site/src/components/OpenSource.astro`, `Features.astro`, `Steps.astro`, `Faq.astro`
- Modify: `site/src/pages/index.astro`, `site/test/page.test.ts`

**Interfaces:**
- Consumes: `config.ts` (Task 1), `builtHtml` (Task 3).

- [ ] **Step 1: Ajouter à `site/test/page.test.ts`**

```ts
test("sections are in the order of the design", () => {
  const html = builtHtml();
  const heads = ["Why not Neon or Supabase?", "Open source, all of it.",
    "Everything a serverless app needs from Postgres", "From a blank VPS to a DATABASE_URL", "Questions"];
  const at = heads.map(h => html.indexOf(h));
  expect(at.every(i => i > 0)).toBe(true);
  expect(at).toEqual([...at].sort((a, b) => a - b));
});
test("the FAQ has its six questions, as details", () => {
  expect(builtHtml().match(/<details/g)?.length).toBe(6);
});
```

- [ ] **Step 2: Lancer** — attendu : FAIL.
- [ ] **Step 3: Écrire les sections** avec les textes de la maquette (sections « open-source », « Everything… », « From a blank VPS… », « Questions » ; six questions, la première ouverte). Puis **confronter chaque affirmation** à `README.md` et `docs/installation.md` (systèmes et versions pris en charge, mémoire minimale, durée de conservation des sauvegardes, alertes Telegram et Discord, fail2ban, mises à jour signées avec retour arrière, port 6432, alias `_migrate`, Tailscale et WireGuard) ; corriger le texte du site sur tout écart et lister les écarts dans le rapport de la tâche.
- [ ] **Step 4: `npx vitest run && npm run check`** — attendu : PASS.
- [ ] **Step 5: Commit** — `feat(site): open source, features, steps and FAQ`

### Task 6: Page `/legal`

**Files:**
- Create: `site/src/legal.ts`, `site/src/pages/legal.astro`, `site/test/legal.test.ts`
- Modify: `site/test/page.test.ts`

**Interfaces:**
- Produces: `LEGAL_VARS = ["LEGAL_PUBLISHER_NAME", "LEGAL_PUBLISHER_STATUS", "LEGAL_TRADE_NAME", "LEGAL_SIREN", "LEGAL_ADDRESS", "LEGAL_EMAIL", "LEGAL_DIRECTOR"] as const` ; `readLegal(env: Record<string, string | undefined>): Record<(typeof LEGAL_VARS)[number], string>` : si `env.VERCEL_ENV === "production"`, lève une erreur « Missing legal notice variables: … » qui nomme toutes les variables absentes ou vides ; sinon complète les absentes par des valeurs d'exemple qui commencent par « Example ».

- [ ] **Step 1: Écrire `site/test/legal.test.ts`**

```ts
test("production without the variables fails and names them all", () => {
  expect(() => readLegal({ VERCEL_ENV: "production", LEGAL_SIREN: "123" }))
    .toThrow("Missing legal notice variables: LEGAL_PUBLISHER_NAME, LEGAL_PUBLISHER_STATUS, LEGAL_TRADE_NAME, LEGAL_ADDRESS, LEGAL_EMAIL, LEGAL_DIRECTOR");
});
test("an empty value counts as missing in production", () => {
  const env = Object.fromEntries(LEGAL_VARS.map(k => [k, "x"]));
  expect(() => readLegal({ ...env, VERCEL_ENV: "production", LEGAL_EMAIL: " " })).toThrow("LEGAL_EMAIL");
});
test("preview and local builds use example values", () => {
  const l = readLegal({ VERCEL_ENV: "preview" });
  for (const k of LEGAL_VARS) expect(l[k]).toMatch(/^Example/);
});
test("production with every variable returns them", () => {
  const env = Object.fromEntries(LEGAL_VARS.map(k => [k, `v-${k}`]));
  expect(readLegal({ ...env, VERCEL_ENV: "production" }).LEGAL_SIREN).toBe("v-LEGAL_SIREN");
});
```

- [ ] **Step 2: Lancer** — attendu : FAIL.
- [ ] **Step 3: Écrire `legal.ts` et `legal.astro`** : utiliser le skill `mentions-legales` pour la liste exacte des mentions (éditeur entrepreneur individuel, nom commercial, SIREN, adresse, contact, directeur de la publication, hébergeur) ; l'hébergeur Vercel Inc. écrit en clair, adresse vérifiée sur le site de Vercel ; paragraphe « Personal data » de la spec (aucun cookie, aucune collecte, journaux techniques de l'hébergeur, contact = e-mail de l'éditeur). Page en anglais, même gabarit `Base.astro`. Ajouter à `page.test.ts` : `builtHtml("legal/index.html")` contient « Legal notice », « Vercel Inc. » et « Example » (build local).
- [ ] **Step 4: `npx vitest run && npm run check && npm run build`** — attendu : PASS ; et `VERCEL_ENV=production npm run build` échoue avec « Missing legal notice variables: ».
- [ ] **Step 5: Commit** — `feat(site): legal notice page from Vercel environment variables`

### Task 7: Vérifier Neon et Supabase

**Files:**
- Modify: `site/src/compare/data.ts`, `site/test/rank.test.ts` (seulement si un verdict change le classement attendu)

- [ ] **Step 1: Pour chaque case Neon et Supabase** (16 cases), lire la page publique qui en décide (tarifs, documentation, dépôt et licence) et renseigner `source` (URL) et `checked` (date du jour, AAAA-MM-JJ). Une case fausse change de verdict et de texte, même si Basalith y perd.
- [ ] **Step 2: Fixer `CHECKED_ON`** au mois et à l'année de la vérification.
- [ ] **Step 3: `npx vitest run`.** Si le test « default criteria put Basalith first, alone » échoue à cause d'un verdict corrigé : **ne pas** changer les critères de départ ni le test ; arrêter la tâche et le signaler (règle de la spec : le propriétaire décide). Sinon : PASS.
- [ ] **Step 4: Ajouter au test** : `every Neon and Supabase verdict has a source and a date` (`source` commence par `https://`, `checked` au format `\d{4}-\d{2}-\d{2}`).
- [ ] **Step 5: Commit** — `docs(site): Neon and Supabase verdicts checked against their public pages`

### Task 8: Liste du lancement et contrôle final

**Files:**
- Modify: `docs/release.md` (nouvelle section « The website »)

- [ ] **Step 1: Écrire la section** de `docs/release.md` : réglage Vercel « Root Directory » = `site` ; les sept variables `LEGAL_*` à remplir sur le projet Vercel (sans valeurs) ; au lancement : passer `LAUNCHED` à `true` dans `site/src/config.ts` (balise `noindex` retirée, URL canonique ajoutée), retirer l'en-tête `X-Robots-Tag` de `site/vercel.json`, remplacer `robots.txt` par une version qui autorise tout avec un sitemap (`@astrojs/sitemap`), remplacer `SITE_DOMAIN` par le vrai domaine et le brancher sur Vercel, vérifier `curl -fsSIL https://<domaine>/install.sh` (302 puis 200 sur l'asset de la release) et `/legal`. Mettre à jour les tests de la Task 1 dans le même changement.
- [ ] **Step 2: Contrôle final** : `cd site && npm ci && npm run check && npm test && npm run build` ; `go test ./internal/frenchguard/` ; `npx astro preview` puis vérifier à 1280 px et 375 px (pas de défilement horizontal, terminal et commande lisibles), au clavier (cases, bouton Copy, FAQ), et avec `prefers-reduced-motion` émulé.
- [ ] **Step 3: Commit** — `docs(release): website launch checklist`
