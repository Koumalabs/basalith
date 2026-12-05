# Panneau Connect : plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** remplacer la page `/projets/:nom/connect` par un panneau latéral à trois cartes (Variables, ORM, Direct), coloré, ouvert par-dessus la page courante.

**Architecture:** un contexte `ConnectProvider` monté dans `Shell` garde l'état du panneau (ouvert, connexion reçue à la création ou à la régénération) et l'expose par `useConnect()`. Les points d'entrée appellent `openConnect()`. Les extraits et la coloration sont des fonctions pures dans `web/src/connect/`, testées seules. L'ancienne route redirige.

**Tech Stack:** React 19, react-router 7, vitest + Testing Library, lucide-react 1.65.0 (exact). Aucune nouvelle dépendance.

**Spec:** `docs/superpowers/specs/2026-11-14-panneau-connect-design.md`. Maquette qui fait foi pour la disposition, les textes et les couleurs : `docs/design/maquettes/connect-panneau.html`.

## Global Constraints

- Textes de l'interface en français, repris de la maquette quand elle les donne.
- Le mot de passe ne passe jamais par l'URL, `localStorage`, `sessionStorage` ni un journal ; il vit dans l'état du routeur le temps d'arriver, puis dans l'état React du panneau.
- Hors création et régénération, l'API renvoie les URL avec `MOT_DE_PASSE` à la place du mot de passe (`internal/api/projects.go`, `passwordPlaceholder`).
- Mot de passe présent : masqué à l'écran (`••••••••`) avec un bouton pour l'afficher ; la copie donne toujours la vraie valeur.
- Couleurs par les jetons CSS existants de `web/src/styles.css` (`--line`, `--edge`, `--hover`, `--mut`, `--dim`…) ; nouveaux jetons de coloration déclarés sur `:root` à côté des autres.
- Icônes : lucide-react, `size={16} strokeWidth={1.6}` comme le reste de la console.
- Pas de sondage dans le panneau : une lecture de `/connection` et une de `/server` à l'ouverture.
- Rôle `dialog`, `aria-modal="true"`, focus gardé dans le panneau, Échap ferme, focus rendu à l'élément d'origine.
- Sous 720 px, le panneau prend toute la largeur.

## Review Focus

1. **Console servie en HTTP par Tailscale** (cas réel du porteur : `http://100.x:7400`, contexte non sécurisé) : `navigator.clipboard` n'existe pas. La copie doit marcher quand même (repli `document.execCommand("copy")`), sinon le panneau ne sert à rien. Test en Task 1.
2. **Mot de passe avec caractères encodés** (`%40`, `%2F`) : le découpage coloré et le masque ne doivent ni casser l'URL affichée ni changer la valeur copiée. Test en Task 1.
3. **Changer de base panneau ouvert** (sélecteur de base, palette) : le panneau se ferme ; il ne montre jamais les URL d'une autre base. Test en Task 3.
4. **Recharger la page juste après la création** : l'état du routeur est effacé, le panneau ne se rouvre pas avec un mot de passe périmé. Test en Task 3.
5. **`/connection` en échec** (base supprimée, 404) : message dans le panneau, pas d'écran vide ni de boucle. Test en Task 2.

---

### Task 1: extraits, coloration, découpage d'URL, copie sans presse-papiers

**Files:**
- Create: `web/src/connect/highlight.ts`, `web/src/connect/highlight.test.ts`
- Create: `web/src/connect/url.ts`, `web/src/connect/url.test.ts` (reçoit `maskUrl` déplacé de `pages/ConnectionUrls.tsx`)
- Modify: `web/src/snippets.ts` (réécrit), `web/src/snippets.test.ts` s'il existe (sinon le créer)
- Modify: `web/src/useCopy.ts`, `web/src/useCopy.test.tsx`

**Interfaces:**
- Produces:
  - `type Lang = "env" | "ts" | "prisma" | "sh"`
  - `type TokenKind = "plain" | "key" | "str" | "com" | "num" | "kw"`
  - `highlight(code: string, lang: Lang): { text: string; kind: TokenKind }[][]` : une liste de jetons par ligne. La concaténation des `text` de chaque ligne, jointe par `\n`, redonne exactement `code`.
  - `type UrlPart = { kind: "scheme" | "user" | "pw" | "host" | "port" | "db" | "query" | "sep"; text: string }`
  - `urlParts(url: string, mask: boolean): UrlPart[]` : la concaténation des `text` redonne l'URL (ou l'URL masquée si `mask`). URL illisible : un seul morceau `sep`.
  - `maskUrl(url: string): string` (comportement actuel inchangé)
  - `connParams(databaseUrl: string, directUrl: string): { host: string; port: string; db: string; migrateDb: string; user: string; sslmode: string; psql: string }` ; `psql` = `psql "postgresql://<user>@<host>:<port>/<db>?sslmode=<sslmode>"`, **sans mot de passe**.
  - `type Orm = "prisma7" | "prisma6" | "drizzle"`
  - `ormGuide(orm: Orm): { install: string[]; files: { file: string; lang: Lang; code: string }[] }`
  - `envFile(databaseUrl: string, directUrl: string): string` → `DATABASE_URL="…"\nDIRECT_URL="…"`
- Consumes: rien.

Contenu des guides (fichiers dans cet ordre, texte de la maquette) :
- `prisma7` : install `npm install prisma --save-dev`, `npm install @prisma/client @prisma/adapter-pg` ; fichiers `prisma.config.ts` (datasource `env("DIRECT_URL")`), `prisma/schema.prisma` (generator `prisma-client`, output `../generated/prisma` ; datasource `postgresql` sans url), `lib/db.ts` (adaptateur `PrismaPg` avec `process.env.DATABASE_URL`).
- `prisma6` : install `npm install prisma --save-dev`, `npx prisma init` ; fichier `prisma/schema.prisma` avec `url = env("DATABASE_URL")` et `directUrl = env("DIRECT_URL")`.
- `drizzle` : install `npm install drizzle-orm pg`, `npm install drizzle-kit @types/pg --save-dev` ; fichiers `drizzle.config.ts` (`dbCredentials: { url: process.env.DIRECT_URL! }`), `db/index.ts` (`drizzle(process.env.DATABASE_URL!)` depuis `drizzle-orm/node-postgres`).
- Plus aucun `@vercel/functions`, plus de kind `pg` ni `env` (la carte Direct et `envFile` les remplacent).

- [ ] **Step 1: tests qui échouent**

```ts
// highlight.test.ts
it("redonne le texte exact, ligne par ligne", () => {
  for (const g of (["prisma7", "prisma6", "drizzle"] as const).map(ormGuide))
    for (const f of g.files)
      expect(highlight(f.code, f.lang).map((l) => l.map((t) => t.text).join("")).join("\n")).toBe(f.code);
});
it("env : nom en key, valeur entre guillemets en str", () => {
  const [line] = highlight('DATABASE_URL="postgresql://a"', "env");
  expect(line.find((t) => t.text === "DATABASE_URL")?.kind).toBe("key");
  expect(line.some((t) => t.kind === "str" && t.text.includes("postgresql://a"))).toBe(true);
});
it("ts : import en kw, chaîne en str, commentaire en com", () => {
  const lines = highlight('// note\nimport { x } from "y"', "ts");
  expect(lines[0][0]).toEqual({ text: "// note", kind: "com" });
  expect(lines[1].find((t) => t.text === "import")?.kind).toBe("kw");
  expect(lines[1].find((t) => t.text === '"y"')?.kind).toBe("str");
});
// url.test.ts
const U = "postgresql://monapp:p%40ss%2Fw@db.exemple.com:6432/monapp?sslmode=verify-full";
it("urlParts recompose l'URL, mot de passe encodé compris", () => {
  expect(urlParts(U, false).map((p) => p.text).join("")).toBe(U);
  expect(urlParts(U, false).find((p) => p.kind === "pw")?.text).toBe("p%40ss%2Fw");
});
it("urlParts masqué : seul le mot de passe change", () => {
  expect(urlParts(U, true).map((p) => p.text).join("")).toBe(maskUrl(U));
});
it("URL illisible : un seul morceau", () => {
  expect(urlParts("pas une url", false)).toEqual([{ kind: "sep", text: "pas une url" }]);
});
it("connParams : psql sans mot de passe", () => {
  const p = connParams(U, U.replace("/monapp?", "/monapp_migrate?"));
  expect(p).toMatchObject({ host: "db.exemple.com", port: "6432", db: "monapp", migrateDb: "monapp_migrate", user: "monapp", sslmode: "verify-full" });
  expect(p.psql).toBe('psql "postgresql://monapp@db.exemple.com:6432/monapp?sslmode=verify-full"');
});
// snippets.test.ts
it("envFile", () => expect(envFile("a", "b")).toBe('DATABASE_URL="a"\nDIRECT_URL="b"'));
it("prisma7 : trois fichiers dans l'ordre", () =>
  expect(ormGuide("prisma7").files.map((f) => f.file)).toEqual(["prisma.config.ts", "prisma/schema.prisma", "lib/db.ts"]));
it("aucun extrait ne contient d'URL ni @vercel/functions", () => {
  for (const o of ["prisma7", "prisma6", "drizzle"] as const)
    for (const f of ormGuide(o).files) { expect(f.code).not.toMatch(/postgresql:\/\//); expect(f.code).not.toContain("@vercel/functions"); }
});
// useCopy.test.tsx
it("sans navigator.clipboard : repli execCommand, état ok", async () => { /* clipboard undefined, document.execCommand mocké → true ; copy("x") ; state === "ok" ; le textarea temporaire est retiré du DOM */ });
it("repli qui échoue aussi : état fail", async () => { /* execCommand → false */ });
```

- [ ] **Step 2:** `cd web && npx vitest run src/connect src/snippets src/useCopy` → FAIL (modules absents, repli absent).

- [ ] **Step 3:** écrire `highlight.ts` (découpage maison par expressions régulières, par langage ; mots-clés `ts` : `import from export default const new` ; `prisma` : `generator datasource model` ; `sh` : premier mot de la ligne en `kw`), `url.ts`, `snippets.ts`, et le repli de `useCopy` (textarea hors écran, `readOnly`, sélection, `execCommand("copy")`, retrait dans un `finally`). Mettre à jour les imports de `maskUrl` dans `Connect.tsx`/`Settings.tsx` vers `connect/url` pour que tout compile.

- [ ] **Step 4:** `npx vitest run` → tout passe ; `npx eslint . && npx tsc -b` → propre.

- [ ] **Step 5: commit** `feat(console): extraits ORM, coloration et copie sans presse-papiers pour le panneau Connect`

---

### Task 2: vérifier les extraits sur de vrais projets, puis le panneau

**Files:**
- Create: `web/src/connect/ConnectPanel.tsx`, `web/src/connect/ConnectPanel.test.tsx`, `web/src/connect/Code.tsx` (bloc coloré avec numéros de ligne et bouton copier)
- Modify: `web/src/snippets.ts` seulement si la vérification réelle l'impose
- Modify: `web/src/styles.css` (classes `cx-*` du panneau, jetons de coloration)

**Interfaces:**
- Consumes: Task 1 (`highlight`, `urlParts`, `connParams`, `ormGuide`, `envFile`, `maskUrl`, `useCopy`).
- Produces: `export default function ConnectPanel(props: { name: string; connection: Connection | null; onClose: () => void }): JSX.Element` ; `connection` non nul = connexion reçue à la création ou à la régénération (pas de lecture de `/connection`).

- [ ] **Step 1: vérification réelle des extraits.** Dans un dossier du scratchpad (hors dépôt), contre la pile de dev locale (`make dev-stack`, une base créée avec `bin/basalith project create`), monter un projet Prisma 7 et un projet Drizzle à partir des seuls extraits de `ormGuide` et des deux URL : une migration par `DIRECT_URL`, puis une écriture et une lecture par `DATABASE_URL`. Faire de même avec Prisma 6 (`prisma@6`). Versions exactes installées notées dans le rapport. Tout extrait qui ne marche pas tel quel est corrigé dans `snippets.ts` (avec son test). Supprimer la base de test ensuite.

- [ ] **Step 2: tests du panneau qui échouent** (`fetch` simulé comme dans `pages/Connect.test.tsx`) :
  - ouvert sans connexion : lit `/api/v1/projects/monapp/connection` une fois, affiche la carte Variables, `DATABASE_URL` et `DIRECT_URL` avec « Copier le nom » / « Copier la valeur », `MOT_DE_PASSE` visible, note « Régénère-le dans Réglages ».
  - carte ORM : radios Prisma 7 / Prisma 6 / Drizzle ; Prisma 7 montre les étapes 1 à 3 et les onglets `prisma.config.ts`, `prisma/schema.prisma`, `lib/db.ts` ; passer à Drizzle change les onglets en `drizzle.config.ts`, `db/index.ts`.
  - carte Direct : hôte, port, `monapp`, `monapp_migrate`, utilisateur ; la commande psql ne contient pas `MOT_DE_PASSE`.
  - avec connexion (mot de passe) : aucune lecture de `/connection` ; bandeau « affiché une seule fois » ; le mot de passe est masqué à l'écran, « Afficher le mot de passe » le montre ; « Copier la valeur » écrit l'URL complète dans le presse-papiers.
  - avec connexion : ✕, Échap et « J'ai copié, c'est bon » demandent d'abord « Le mot de passe ne sera plus affiché. Tu l'as copié ? » ; confirmer appelle `onClose`, annuler garde le panneau. Sans mot de passe, ils ferment directement.
  - `warning` de l'API affiché en tête.
  - `/connection` en 404 : message d'erreur dans le panneau (rôle `alert`), aucune nouvelle requête.
  - région Vercel lue sur `/api/v1/server` affichée en note ; échec de cette lecture : note générique, pas d'erreur.
  - focus : à l'ouverture sur le panneau ; Tab reste dans le panneau.

- [ ] **Step 3:** `npx vitest run src/connect/ConnectPanel.test.tsx` → FAIL.

- [ ] **Step 4:** écrire `ConnectPanel.tsx` et `Code.tsx` d'après la maquette (cartes, radios, étapes numérotées, onglets de fichiers avec flèches clavier comme l'actuel `Connect.tsx`, URL colorées par `urlParts`, « Copier les deux au format .env », compte affiché « `<nom>` · propriétaire » sans menu). Styles dans `styles.css`, jetons de coloration `--syn-key`, `--syn-str`, `--syn-com`, `--syn-num`, `--syn-kw` (valeurs de la maquette : `#7cacf8`, `#3ecf8e`, `#6b6b6b`, `#e5a23a`, `#c792ea`), panneau 880 px de large, pleine largeur sous 720 px.

- [ ] **Step 5:** `npx vitest run && npx eslint . && npx tsc -b` → propre.

- [ ] **Step 6: commit** `feat(console): panneau Connect (Variables, ORM, Direct)`

---

### Task 3: brancher le panneau partout, retirer l'ancienne page

**Files:**
- Create: `web/src/connect/ConnectContext.tsx`, `web/src/connect/ConnectContext.test.tsx`
- Modify: `web/src/layout/Shell.tsx`, `web/src/layout/Sidebar.tsx`, `web/src/layout/CommandPalette.tsx`, `web/src/pages/Project.tsx`, `web/src/pages/NewDatabase.tsx`, `web/src/pages/base/Settings.tsx`, `web/src/main.tsx` et leurs tests
- Delete: `web/src/pages/Connect.tsx`, `web/src/pages/Connect.test.tsx`, `web/src/pages/ConnectionUrls.tsx` (après avoir repris dans les tests du panneau ce que les anciens tests couvraient encore)

**Interfaces:**
- Consumes: `ConnectPanel` (Task 2).
- Produces:
  - `ConnectProvider({ children })`, monté dans `Shell` autour de la rangée et de la palette.
  - `useConnect(): { openConnect: (connection?: Connection) => void }`
  - `Entry` de `Sidebar.tsx` gagne `action?: "connect"` ; l'entrée « Connexion » garde `to: \`${base}/connect\`` (titre de page, palette) et reçoit `action: "connect"`.
  - Arrivée avec `location.state.connection` (création) ou `location.state.connect === true` (redirection) : le provider ouvre le panneau puis efface cet état (`navigate(pathname, { replace: true, state: null })`), comme l'actuel `Connect.tsx`.

Comportement :
- En-tête : le lien Connect devient un bouton `openConnect()`. Accueil d'une base : idem. Barre latérale : l'entrée à `action` est un `<button className="side-link">`, jamais actif. Palette : l'entrée Connexion appelle `openConnect()` au lieu de naviguer.
- `/projets/:name/connect` → `<Navigate to="/projets/:name" replace state={{ connect: true }} />`.
- `NewDatabase` : `navigate(\`/projets/${enc}\`, { state: { connection } })`.
- `Settings` : après la régénération, `openConnect(connexion reçue)` à la place des `ConnectionUrls` affichées dans la page.
- Le panneau se ferme quand la base de l'URL change.

- [ ] **Step 1: tests qui échouent**
  - Shell : clic sur « Connect » dans l'en-tête → `dialog` « Brancher monapp » ; l'URL ne change pas.
  - Sidebar : « Connexion » est un bouton ; le clic ouvre le panneau ; les onze entrées gardent leur ordre et leurs noms.
  - Palette : choisir « Connexion » ouvre le panneau sans changer d'adresse.
  - `/projets/monapp/connect` → adresse `/projets/monapp`, panneau ouvert.
  - NewDatabase : après création, adresse `/projets/monapp`, panneau ouvert avec le mot de passe, et `window.history.state` ne contient plus la connexion.
  - Rechargement simulé après création (nouveau rendu à `/projets/monapp` sans état) : panneau fermé.
  - Settings : régénération → panneau ouvert avec le nouveau mot de passe.
  - Panneau ouvert sur `monapp`, navigation vers `/projets/autre` → panneau fermé.

- [ ] **Step 2:** `npx vitest run` → les nouveaux tests échouent.

- [ ] **Step 3:** implémenter, supprimer les fichiers listés, retirer les styles devenus inutiles (`.urlfield`, `.urlrow`, `.urlbox` s'ils ne servent plus).

- [ ] **Step 4:** `npx vitest run && npx eslint . && npx tsc -b && cd .. && make build` → propre.

- [ ] **Step 5: vérification dans le navigateur** (contrôleur, avec Chrome) : console de la branche sur 127.0.0.1:7401 avec la pile de dev ; ouvrir le panneau depuis les quatre entrées, créer une base et vérifier le bandeau et la confirmation de fermeture, régénérer un mot de passe dans Réglages, fenêtre étroite ; compter les requêtes `/api/` sur 20 s panneau ouvert (attendu : celles de la page en fond seulement, plus `/connection` et `/server` une fois).

- [ ] **Step 6: commit** `feat(console): Connect ouvre le panneau depuis l'en-tête, l'accueil, la barre et la palette`

- [ ] **Step 7:** `CHANGELOG.md` (section non publiée) : une ligne « Connect ouvre un panneau latéral : variables à copier, guides Prisma 7, Prisma 6 et Drizzle, paramètres directs ». Commit `docs: panneau Connect au CHANGELOG`.
