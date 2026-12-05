# Système de design de la console — plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Donner à toute la console une grammaire visuelle (jetons, boutons à rôles et états, surfaces) et y passer chaque écran sans changer ce qu'il fait.

**Architecture:** Tout reste dans `web/src/styles.css`. La tâche 1 pose les jetons et les composants communs, et fait des anciens jetons des alias des nouveaux : toute la console change d'un coup. Les tâches 2 à 6 passent les écrans un par un ; chacune ajoute ses sections du fichier à la liste des sections « migrées », qu'un test vérifie sans couleur en dur. La tâche 6 retire les alias.

**Tech Stack:** React 19, CSS simple, vitest + Testing Library (jsdom), lucide-react 1.65.0.

**Spec:** `docs/superpowers/specs/2026-11-14-systeme-design-design.md`. Maquette : `docs/design/maquettes/systeme-design.html` (valeurs de `:root`, règles `.b*`, `.dlg*`, `.nav`, `.tile`, `.pill`, `.row` à reprendre).

## Global Constraints

- Textes en français ; aucun texte ne change hors fenêtre de suppression (§ 5.5).
- Aucune dépendance nouvelle, aucune ressource externe (police, script) ; polices système.
- Jetons (noms fixés par ce plan) : surfaces `--s0` `--s1` `--s2` `--s3` `--s4` ; bords `--b1` `--b2` `--b3` ; reflet `--hi` ; texte `--t1` `--t2` `--t3` ; sens `--ok` `--ok-hover` `--ok-press` `--ok-ink` `--ok-soft` `--ok-line`, `--err` `--err-hover` `--err-press` `--err-soft` `--err-line` `--err-text` `--on-err`, `--warn` `--warn-soft` `--warn-line` ; ombres `--e1` `--e2` `--e3` ; arrondis `--r-sm: 6px` `--r-md: 10px` `--r-lg: 14px` ; mouvement `--ease`. Valeurs : celles de la maquette, sauf `--t3: #8e8e96` (4,5:1 sur `--s3`).
- Tailles de texte permises : 22, 16, 14, 13, 12, et 11 seulement pour les étiquettes en capitales espacées.
- Hors `:root`, aucune couleur (`#…`, `rgb(a)…`), ombre ni arrondi en dur dans une section migrée. Exemptés : `--syn-*`, palettes des graphiques, dégradé du logo (via jetons `--brand-a` `--brand-b`).
- Boutons : classe de base `.btn` = secondaire ; rôles `.primary`, `.ghost`, `.danger` (contour), `.danger-solid` ; tailles `.sm` (28 px), défaut 32 px, `.lg` (40 px) ; `.icon` = carré ; `.on` = sélectionné (fond `--s4`, bord `--b3`, texte `--t1`, `--hi`). Anciennes classes : `solid` → `primary`, `pri` → `primary`, `xbtn` → `ghost icon sm`, `del-go` → `danger-solid`.
- États de chaque rôle : survol (fond plus clair), appui (`translateY(1px)`, sans ombre), `:focus-visible` (anneau `--ok` 2 px, décalé 2 px), désactivé (opacité .45, `cursor: not-allowed`) ; `.danger-solid:disabled` reste lisible (fond `--err-soft`, bord `--err-line`, texte `--err-text`, opacité 1).
- Transitions 120 ms (couleurs), 80 ms (appui) ; aucune sous `prefers-reduced-motion: reduce`.
- Un seul bouton `.primary` par zone ; le moins important passe en secondaire.
- Tuile en alerte : fond doux et contour de sa couleur, sans dégradé.
- Les tests existants restent verts ; renommer une classe permet de mettre à jour le test qui la vise.

## Review Focus

- Clavier : chaque bouton, entrée de barre et pastille a un anneau de focus visible, y compris dans une fenêtre (`overflow: hidden` ne doit pas le rogner).
- Bouton dangereux désactivé : texte lisible, pas un rouge délavé.
- Petit écran (375 px) : fenêtre de suppression et panneau Connect sans défilement horizontal.
- Mouvement réduit : aucune transition ni animation.
- Copie en HTTP simple (pas de `navigator.clipboard`) : la pastille du nom copie quand même (même mécanisme `useCopy`).

---

### Task 1: Jetons, composants communs, anciennes classes

**Files:**
- Modify: `web/src/styles.css` (bloc `:root` ; règles `.btn*`, `.input`, `.dialog`, `.tile`, `.dot`)
- Modify: les fichiers `.tsx` qui emploient `btn solid`, `btn pri`, `xbtn`, `del-go` : `pages/DeleteDialog.tsx`, `pages/Project.tsx`, `pages/Projects.tsx`, `connect/ConnectPanel.tsx`, `pages/NewDatabase.tsx`, `pages/Login.tsx`, `pages/explorer/Filters.tsx`, `pages/explorer/Toolbar.tsx`, `pages/explorer/SelectionBar.tsx`, `pages/explorer/SqlEditor.tsx`, `pages/base/Settings.tsx`, `pages/explorer/RowPanel.tsx`
- Modify: `connect/Code.tsx` (`CopyButton`), `pages/base/CopyButton.tsx`
- Test: `web/src/styles.test.tsx`, `web/src/useCopy.test.tsx` ou les tests des deux CopyButton

**Interfaces:**
- Produces: les jetons et classes des Global Constraints ; dans `styles.test.tsx`, une constante `MIGRATED: string[]` (titres de commentaires de section de `styles.css`, ex. `"Composants"`) et le test qui vérifie ces sections ; les tâches suivantes y ajoutent leurs titres.
- Produces: `CopyButton` (les deux) ajoute la classe `copied` quand la copie a réussi.

- [ ] **Step 1: Write the failing tests** dans `styles.test.tsx` :

```tsx
// Découpe la feuille par commentaires de section « /* Titre … */ » de premier niveau.
function sections(css: string): Map<string, string> { /* titre → texte jusqu'à la section suivante */ }
const MIGRATED = ["Jetons", "Composants"];
const HARD = /#[0-9a-fA-F]{3,8}\b|rgba?\(|hsla?\(/;

it("sections migrées : aucune couleur en dur", async () => {
  const s = sections(await stylesheet());
  for (const t of MIGRATED) {
    expect(s.has(t), t).toBe(true);
    const offenders = s.get(t)!.split("\n").filter((l) => HARD.test(l) && !/--(syn|brand)-/.test(l));
    expect(offenders, t).toEqual([]);
  }
});
it("chaque rôle de bouton a survol, appui, focus et désactivé", async () => {
  const css = await stylesheet();
  for (const r of ["", ".primary", ".ghost", ".danger", ".danger-solid"])
    for (const st of [":hover", ":active", ":disabled"])
      expect(css, `.btn${r}${st}`).toContain(`.btn${r}${st}`);
  expect(css).toContain(".btn:focus-visible");
  expect(css).toMatch(/\.btn\.danger-solid:disabled[^}]*opacity:\s*1/);
});
it("mouvement réduit : transitions coupées", async () => {
  expect(await stylesheet()).toMatch(/prefers-reduced-motion:\s*reduce\)\s*\{[^}]*transition:\s*none/);
});
```
Une section commence à un commentaire seul sur sa ligne et en colonne 0 (`/* … */`) ; son titre est le texte du commentaire, et une entrée de `MIGRATED` désigne la section dont le titre **commence** par elle. Le bloc `:root` est la section « Jetons » (commentaire `/* Jetons */` juste avant `:root`, ou équivalent que `sections` reconnaît) ; les composants communs vont dans une section `/* Composants */`. Test des CopyButton : après un clic qui réussit, le bouton a la classe `copied`.

- [ ] **Step 2: Run** `cd web && npx vitest run src/styles.test.tsx src/connect src/pages/base` — Expected: FAIL (sections absentes, classe `copied` absente).

- [ ] **Step 3: Implement.**
  - `:root` : les nouveaux jetons ; les anciens (`--bg`, `--panel`, `--line`, `--line2`, `--edge`, `--hover`, `--tx`, `--mut`, `--dim`, `--accent`, `--accent-bg`, `--accent-line`, `--err`, `--warn`, `--field`) deviennent des alias : `--bg: var(--s0)`, `--panel: var(--s1)`, `--line: var(--b1)`, `--line2: var(--b1)`, `--edge: var(--b2)`, `--hover: var(--s3)`, `--tx: var(--t1)`, `--mut: var(--t2)`, `--dim: var(--t3)`, `--accent: var(--ok)`, `--accent-bg: var(--ok-soft)`, `--accent-line: var(--ok-line)`, `--field: var(--s0)`.
  - Section « Composants » : `.btn` et ses rôles, tailles, `.icon`, `.on`, `.copied` (bord `--ok-line`, texte `--ok`) ; `.input` (§ 5.3 : fond `--s0`, bord `--b2`, ombre intérieure, survol `--b3`, focus bord `--ok` + halo `--ok-soft`) ; `.dialog` (fond `--s2`, bord `--b2`, `--r-lg`, `--e3`) ; `.tile` (fond `--s1`, bord `--b1`, `--r-md`, `--e1`) ; `.pill` (point + libellé, variantes `ok` `warn` `err`).
  - Supprimer les anciennes règles `.btn.solid`, `.btn.pri`, `.btn.del-go`, `.btn.icon.xbtn` et les doublons `.btn { display: … }` ; renommer dans les `.tsx` selon les Global Constraints.

- [ ] **Step 4: Run** `cd web && npx vitest run && npx eslint . && npx tsc -b && cd .. && make build` — Expected: tout vert.

- [ ] **Step 5: Commit** `feat(console): jetons et composants communs du système de design`

### Task 2: Fenêtre de suppression

**Files:**
- Modify: `web/src/pages/DeleteDialog.tsx`, `web/src/pages/base/Settings.tsx`, `web/src/styles.css` (section `/* Suppression */`)
- Test: `web/src/pages/DeleteDialog.test.tsx`, `web/src/pages/base/Settings.test.tsx`

**Interfaces:**
- Consumes: classes de la tâche 1 ; `useCopy()` (`{ state, copy }`) de `web/src/useCopy.ts`.
- Produces: `DeleteDialog` prend en plus `stats?: { tables: number; sizeBytes: number; tablesUnknown?: boolean } | null`. Settings passe `project.tables`, `project.sizeBytes`, `project.tablesUnknown`.

- [ ] **Step 1: Write the failing tests** (`DeleteDialog.test.tsx`, base `pilote`) :
  - titre : `getByRole("dialog", { name: "Supprimer pilote ?" })` ; sous-titre « C'est définitif. Rien ne pourra être restauré depuis la console. » ;
  - avec `stats={{ tables: 3, sizeBytes: 27 * 1024 * 1024 }}` : texte « La base, ses 3 tables et 27 Mo de données » (taille formatée par l'utilitaire de taille existant de `format.ts`) ; « 1 table » au singulier ; avec `tablesUnknown: true` ou sans `stats` : « La base et toutes ses données » ;
  - lignes « Son rôle et son accès migrations » et « Les connexions ouvertes, coupées tout de suite » ;
  - avec sauvegardes : case `{ name: /Garder les sauvegardes 14 jours/ }` cochée, dossier `/var/lib/basalith/backups/pilote` affiché ;
  - pastille : `getByRole("button", { name: "Copier le nom pilote" })` ; `navigator.clipboard` absent → un clic appelle `document.execCommand("copy")` ;
  - aide : « Le bouton s'active quand le nom est exact. » ; après « pil » : « Ce n'est pas encore le nom exact. » ; après « pilote » : « Nom exact : la suppression est possible. » ;
  - pied : `button "Annuler"` (ferme, sans requête) et `button "Supprimer la base"` désactivé puis actif ; la croix `button "Fermer"` reste ;
  - les tests existants qui cliquent « Je comprends, supprimer cette base » visent « Supprimer la base » dans la fenêtre (`within(dialog)`), dans `DeleteDialog.test.tsx` et `Settings.test.tsx`.
  - Settings : la fenêtre ouverte depuis Réglages affiche le nombre de tables et la taille du projet servi par le faux `fetch`.

- [ ] **Step 2: Run** `cd web && npx vitest run src/pages/DeleteDialog.test.tsx src/pages/base/Settings.test.tsx` — Expected: FAIL.

- [ ] **Step 3: Implement** la fenêtre de la maquette (§ 5.5 de la spec, classes `.dlg*` de la maquette rebaptisées sous la section `/* Suppression */`) : en-tête (pastille rouge douce + icône lucide `Trash2`, titre, sous-titre, croix `.btn.ghost.icon.sm`), liste « perdu » (icônes `X`), case sauvegardes, libellé « Pour confirmer, tape [pastille] ci-dessous » (la pastille est un `<button>` monospace avec icône `Copy` et « copier » / « copié » 1,5 s), champ `.input` monospace avec placeholder = nom, ligne d'aide `aria-live="polite"`, pied `.btn` « Annuler » + `.btn.danger-solid` « Supprimer la base ». Pendant l'envoi le bouton dit « Suppression… ». Ajouter `"Suppression"` à `MIGRATED`.

- [ ] **Step 4: Run** `cd web && npx vitest run && npx eslint . && npx tsc -b` — Expected: tout vert.

- [ ] **Step 5: Commit** `feat(console): fenêtre de suppression du système de design`

### Task 3: Coque (barre latérale, en-tête, palette, sélecteur de base)

**Files:**
- Modify: `web/src/styles.css` (sections `/* Coque… */`, `/* Entrée qui ouvre un panneau… */`, `/* Petit écran… */`, `/* Palette */`), `web/src/layout/*.tsx` si une classe change
- Test: `web/src/styles.test.tsx` (`MIGRATED`), tests `layout/` existants

- [ ] **Step 1:** ajouter les titres de ces sections à `MIGRATED`. **Run** `npx vitest run src/styles.test.tsx` — Expected: FAIL (couleurs en dur listées).
- [ ] **Step 2: Implement** : barre en `--s1` ; entrées hauteur 30 px, `--r-sm`, survol `--s3` + `--t1`, active `--s3` + `--hi` + trait `--ok` de 2 px à gauche (comme `.nav.on` de la maquette) ; `button.side-link` identique à un lien de la barre ; en-tête sur `--s0` avec séparateur `--b1` ; palette et menu du sélecteur en `--s2` + `--b2` + `--e2`, élément actif `--s3`. Logo : dégradé `--brand-a` → `--brand-b` (jetons, valeurs de la maquette).
- [ ] **Step 3: Run** `cd web && npx vitest run && npx eslint . && npx tsc -b` — Expected: tout vert.
- [ ] **Step 4: Commit** `feat(console): coque au système de design`

### Task 4: Accueil d'une base, projets, page d'un projet

**Files:**
- Modify: `web/src/styles.css` (sections `/* Projets */`, `/* Page d'un projet et suppression */`, `/* Accueil d'une base … */`), `web/src/pages/Projects.tsx`, `web/src/pages/Project.tsx`, `web/src/pages/base/ServicesRow.tsx` si besoin
- Test: `web/src/pages/Project.test.tsx`, `web/src/pages/Projects.test.tsx`, `web/src/styles.test.tsx`

- [ ] **Step 1: Write the failing tests** (`Project.test.tsx`) : le statut de la base est une pastille à côté du titre : `getByText("Attention").closest(".pill")` a la classe `warn` (et `ok` pour « Sain », `err` pour « Alerte ») ; la tuile de sauvegarde en retard a la classe `alert` ; une seule `.btn.primary` dans l'en-tête de la page (`Connect`). Ajouter les sections à `MIGRATED`. Les tests qui visent `.dot` restent tant que le point existe ailleurs ; s'il disparaît d'une tuile, le test vise la classe d'alerte de la tuile.
- [ ] **Step 2: Run** `npx vitest run src/pages/Project.test.tsx src/pages/Projects.test.tsx src/styles.test.tsx` — Expected: FAIL.
- [ ] **Step 3: Implement** la page de la maquette (§ 3) : titre 22 px + pastille ; adresse monospace `--t3` avec copie `.btn.ghost.icon.sm` ; actions « Ouvrir SQL » `.btn` et « Connect » `.btn.primary` ; tuiles `.tile` (étiquette 12 px `--t3`, valeur 22 px chiffres tabulaires, détail 12 px `--t2`), tuile en alerte `.tile.alert` (fond `--warn-soft`, bord `--warn-line`, valeur `--warn` ; `err` de même) ; cartes de listes avec en-tête, lignes cliquables au survol `--row-hover` (nouveau jeton, `rgba(255,255,255,.025)`). Liste des projets : mêmes cartes, mêmes pastilles.
- [ ] **Step 4: Run** `cd web && npx vitest run && npx eslint . && npx tsc -b` — Expected: tout vert.
- [ ] **Step 5: Commit** `feat(console): accueil d'une base et projets au système de design`

### Task 5: Explorateur de tables et éditeur SQL

**Files:**
- Modify: `web/src/styles.css` (sections `/* Explorateur */`, `/* Grille de données */` et ses sous-sections, `/* Panneau latéral d'une ligne… */`, `/* Barre d'outils et barre de sélection */`, `/* « Ouvrir la ligne »… */`, `/* Explorateur : structure et index */`, `/* Éditeur SQL */`), les `.tsx` de `pages/explorer/` si une classe change
- Test: `web/src/styles.test.tsx`, tests `pages/explorer/` existants

- [ ] **Step 1:** ajouter ces sections à `MIGRATED`. **Run** `npx vitest run src/styles.test.tsx` — Expected: FAIL.
- [ ] **Step 2: Implement** : onglets de table et bascules en `.btn.on` pour l'état sélectionné ; barre d'outils en `.btn` / `.btn.sm`, une seule `.primary` (« Exécuter » dans l'éditeur SQL ; dans l'explorateur, l'action d'enregistrement quand elle existe) ; grille : en-têtes `--s1`, lignes `--b1`, survol `--row-hover`, sélection `--ok-soft` ; panneau de ligne en `--s2` + `--e2` ; menus en `--s2` + `--e2` ; cases à cocher garder le dessin, couleurs en jetons. La palette des graphiques et `--syn-*` restent exemptées.
- [ ] **Step 3: Run** `cd web && npx vitest run && npx eslint . && npx tsc -b` — Expected: tout vert.
- [ ] **Step 4: Commit** `feat(console): explorateur et éditeur SQL au système de design`

### Task 6: Écrans restants, fin des alias, CHANGELOG

**Files:**
- Modify: `web/src/styles.css` (toutes les sections restantes : `/* Connexion */`, `/* Nouvelle base et Connect */`, `/* Boîte modale de formulaire… */`, `/* État du serveur */`, `/* Panneau Connect… */` et la suite, Réglages, Sauvegardes, Activité, Erreurs, Requêtes lentes), `CHANGELOG.md`
- Test: `web/src/styles.test.tsx`

- [ ] **Step 1: Write the failing test** : `MIGRATED` remplacé par « toutes les sections » ; et :

```tsx
it("plus d'anciens jetons", async () => {
  const css = await stylesheet();
  for (const old of ["--bg", "--panel", "--line", "--line2", "--edge", "--hover", "--tx", "--mut", "--dim", "--accent", "--accent-bg", "--accent-line", "--field"])
    expect(css, old).not.toMatch(new RegExp(`var\\(${old}\\)|${old}:`));
});
```
- [ ] **Step 2: Run** `npx vitest run src/styles.test.tsx` — Expected: FAIL.
- [ ] **Step 3: Implement** : chaque section restante passe aux jetons et composants (panneau Connect en `--s2` + `--e3`, cartes ORM sélectionnées en `.on`, bouton « J'ai copié » `.primary` ; page de connexion : carte `--s1`, bouton `.primary` ; Nouvelle base : `.dialog`, `.input` ; Réglages : zone dangereuse bord `--err-line`, bouton `.danger`) ; remplacer partout les anciens jetons par les nouveaux et retirer les alias de `:root`. CHANGELOG, section « Modifié » : « Console : nouveau système de design — surfaces distinctes, boutons à rôles (principal, secondaire, discret, danger) qui réagissent au survol, à l'appui et au clavier, fenêtre de suppression qui liste ce qui sera perdu. »
- [ ] **Step 4: Run** `cd web && npx vitest run && npx eslint . && npx tsc -b && cd .. && make build` — Expected: tout vert.
- [ ] **Step 5: Commit** `feat(console): écrans restants au système de design, fin des anciens jetons` puis `docs: système de design au CHANGELOG`.
