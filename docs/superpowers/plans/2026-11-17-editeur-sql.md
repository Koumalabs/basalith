# L'éditeur SQL en poste de travail : plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `/projets/:name/sql` devient un poste de travail pleine hauteur : schéma et requêtes gardées à gauche, onglets de requêtes, autocomplétion par le schéma, résultats et historique dans un volet du bas redimensionnable, barre d'état.

**Architecture:** Côté Go, le catalogue (`GET …/db/catalog`) gagne les lignes estimées par table et, par colonne, la nullabilité, le défaut (borné) et l'appartenance à la clé primaire, dans la même requête bornée à 2 000 tables. Côté console, la logique est sortie en modules purs testés (`workspace.ts` : onglets, gardées, partage, stockage ; `complete.ts` : contexte d'autocomplétion ; `outcome.ts` : ce que la requête a changé) ; `SqlEditor.tsx` garde une seule `EditorView` CodeMirror et échange l'`EditorState` de chaque onglet (annulation par onglet) ; la barre de gauche (`SchemaTree.tsx`, `SavedList.tsx`) et le volet du bas (`Results.tsx`, `HistoryList.tsx`) sont des composants à part. Aucun `style=` : la hauteur du partage est une classe prise dans un jeu fini (20 % à 80 %, pas de 5 %).

**Tech Stack:** Go + pgx v5 + testcontainers (`internal/testenv`) ; React 19, react-router, Tailwind v4, CodeMirror 6 (`@codemirror/autocomplete`, `@codemirror/lang-sql`), lucide-react, Vitest + Testing Library.

**Spec:** `docs/superpowers/specs/2026-11-17-direction-design.md`, section « Étape 5 : l'éditeur SQL en poste de travail » et « Règles valables pour toutes les étapes » ; maquette `docs/design/maquettes/direction-v2.html`, chapitre « L'éditeur SQL devient un vrai poste de travail » (identité proposée).

## Global Constraints

- Exécution inchangée : `POST …/db/query` tel quel ; rien de nouveau côté serveur hors du catalogue.
- Textes en français, sans tiret cadratin, sans emoji ni pictogramme Unicode (lucide ; ⌘ et ↵ permis).
- Aucun `style=` dans le JSX ; couleurs par jetons ; pas de `rounded-[Npx]`, d'uppercase ni de tracking ; aucun trait ni bord coloré pour l'actif (onglet actif = fond et texte). `guards.test.ts` et `source.test.ts` restent vertes.
- `localStorage` toujours dans `try/catch` ; la page marche sans stockage. Clés effacées à la déconnexion (préfixe `basalith.sql.`, `clearSqlStorage`).
- Bornes : 20 onglets ; 100 requêtes gardées ; 50 000 caractères par texte gardé (onglet ou requête gardée) ; nom d'une requête gardée : 80 caractères.
- Catalogue lu à l'ouverture et sur « Actualiser le schéma » seulement.

## Décisions (là où la spec ou la maquette se taisent ou divergent)

- Clés de stockage : `basalith.sql.onglets.<compte>|<base>` et `basalith.sql.gardees.<compte>|<base>`, comme l'historique et le brouillon (deux comptes sur un navigateur ne se lisent pas) ; `basalith.sql.partage` est global.
- Onglet « modifié » (point) : son texte diffère du texte de sa dernière exécution ; un onglet neuf vide n'a pas de point ; le brouillon repris en a un s'il n'est pas vide. Texte « non gardé » (confirmation à la fermeture) : non vide et égal à aucune requête gardée.
- Texte au-delà de 50 000 caractères : l'onglet garde tout en mémoire, le stockage n'en garde que le début, et la barre de l'éditeur le dit. « Garder » refuse au-delà, en le disant.
- « Ouvrir dans l'éditeur » avec 20 onglets ouverts : le texte s'ajoute sous celui de l'onglet actif (`mergeDraft`), sélectionné, et l'éditeur le dit.
- Barre de l'application : la maquette ne la montre pas sur cette page ; elle reste (navigation de toute la console, repliable comme partout).
- En-têtes de résultats : le type à côté du nom (maquette), pas dessous. NULL en t3 italique, pas t4 : t4 n'atteint pas 4,5:1 (test existant de `Results`).
- Plusieurs instructions : un sélecteur d'instruction n'apparaît que s'il y en a plusieurs ; la choisie d'abord est la dernière qui rend des lignes.
- « Copier » : TSV avec la même neutralisation des formules que le CSV ; « CSV » : `toCSV` + `download` de `csv.ts` (`csvOf` de `sqlText.ts` et ses tests partent, `csv.test.ts` couvre les mêmes cas).
- Ce qui a changé, d'après les commandes renvoyées : `SELECT` avec colonnes, `SHOW`, `EXPLAIN`, `BEGIN`, `COMMIT`, `ROLLBACK`, `SET`… seuls : « lecture seule, rien n'a changé » ; `INSERT n` « n lignes ajoutées », `UPDATE n` « n lignes modifiées », `DELETE n` « n lignes supprimées », `MERGE n` « n lignes fusionnées », `COPY n` « n lignes copiées », `SELECT` sans colonnes (CREATE TABLE AS, SELECT INTO) « table créée » ; `CREATE|DROP|ALTER <objet>` « <objet> créé(e)|supprimé(e)|modifié(e) », `TRUNCATE TABLE` « table vidée » ; autre commande : « <COMMANDE> exécutée ». Plusieurs : joints par des virgules, comptes additionnés. En erreur : rien (le message est dans le volet).
- Version de Postgres : `postgresVersion` de `/api/v1/server`, déjà lu par la coque ; la coque la passe par un contexte (aucune lecture de plus).
- Lignes estimées : `null` quand Postgres ne les connaît pas (`reltuples < 0`, table jamais analysée) ; la barre n'affiche alors pas de chiffre. Défaut coupé à 200 caractères.
- Sous 900 px : la barre de gauche s'ouvre par un bouton « Schéma » par-dessus l'éditeur ; au-dessus, un bouton la replie (non gardé).

## Review Focus

- Stockage indisponible ou qui lève à l'écriture : onglets, gardées et partage marchent en mémoire, aucune erreur (tâches 2, 5).
- Onglet changé pendant une exécution : le résultat et la ligne fautive restent à l'onglet qui l'a lancée, l'onglet affiché ne reçoit rien de travers (tâche 5).
- Noms à citer (majuscules, espaces, mot réservé `user`, accents) insérés depuis le schéma ou l'autocomplétion entre guillemets, les autres tels quels (tâches 3, 6).
- Données de stockage abîmées (JSON invalide, onglet sans texte, actif inconnu, plus de 20 onglets) : reprises sans planter, bornées (tâche 2).
- Déconnexion ou 401 : aucune clé `basalith.sql.*` ne reste, même avec une écriture différée en attente (tâches 2, 5).

---

### Task 1 : catalogue enrichi (Go)

**Files:** Modify `internal/explorer/catalog.go`, `internal/explorer/catalog_test.go`, `web/src/api-types.ts`.

**Interfaces:**
- Produces (JSON) : `CatalogTable.rowsEstimate: number | null` ; `CatalogColumn { name, type, nullable: boolean, default: string | null, primaryKey: boolean }`. TS : `DbCatalogColumn`, `DbCatalogTable`, `DbCatalog`.

- [ ] **Step 1:** Test `TestCatalog_ColumnDetails` : table `commandes (id bigint PRIMARY KEY, total numeric NOT NULL, cree_le timestamptz NOT NULL DEFAULT now(), note text)` analysée avec 3 lignes : `rowsEstimate` 3, `id` primaryKey et non nulle, `cree_le` défaut `now()`, `note` nullable sans défaut ; table jamais analysée : `rowsEstimate` nil ; défaut de 300 caractères coupé à 200 ; `TestCatalog_Truncated` adapté (colonnes avec les nouveaux champs).
- [ ] **Step 2:** `go test ./internal/explorer -run Catalog` : échec.
- [ ] **Step 3:** Ajouter dans la requête du catalogue les tableaux parallèles (attnotnull, `left(pg_get_expr(adbin, adrelid), 200)` hors colonnes générées, appartenance à `conkey` de la contrainte `p`) et `CASE WHEN c.reltuples < 0 THEN NULL ELSE c.reltuples END::bigint` (somme des feuilles pour une table partitionnée).
- [ ] **Step 4:** Vert, `go vet ./...`. Commit `feat(sql): catalogue avec lignes estimées, nullabilité, défaut et clé primaire`.

### Task 2 : modèle et stockage des onglets, gardées, partage

**Files:** Create `web/src/pages/explorer/workspace.ts`, `workspace.test.ts`.

**Interfaces:**
- Produces : `type QueryTab = { id: string; title: string; text: string; ran: string }` ; `type Tabs = { tabs: QueryTab[]; active: string }` ; `type Saved = { id: string; name: string; text: string; at: number }` ; constantes `TABS_MAX = 20`, `SAVED_MAX = 100`, `TEXT_MAX = 50_000`, `NAME_MAX = 80`, `SPLIT_MIN = 20`, `SPLIT_MAX = 80`, `SPLIT_STEP = 5`, `SPLIT_DEFAULT = 50` ;
  `loadTabs(owner, project): Tabs` (reprend le brouillon ancien dans « Sans titre 1 » à la première ouverture et efface la clé du brouillon ; données abîmées réparées) ; `saveTabs(owner, project, t: Tabs, gen: number): void` ; `newTab(t: Tabs, text?: string, title?: string): Tabs | null` (null à 20) ; `closeTab(t: Tabs, id): Tabs` (jamais vide : un onglet neuf remplace le dernier) ; `untitled(t: Tabs): string` ; `isDirty(tab): boolean` ; `needsConfirm(tab, saved: Saved[]): boolean` ;
  `loadSaved / saveSaved(owner, project, list, gen)` ; `addSaved(list, name, text, now): Saved[] | string` (chaîne = refus dit à l'utilisateur) ; `renameSaved`, `removeSaved` ;
  `loadSplit(): number` ; `saveSplit(n: number): void` ; `clampSplit(n: number): number` (arrondi au pas, borné).

- [ ] **Step 1:** Tests : reprise du brouillon et effacement de la clé ; aller-retour stockage ; `newTab` à 20 rend null ; « Sans titre N » suit le plus grand N ; fermer le dernier onglet en laisse un neuf ; `isDirty` et `needsConfirm` ; texte stocké coupé à 50 000 ; JSON invalide, 25 onglets, actif inconnu réparés ; `localStorage` qui lève (getItem et setItem) : valeurs par défaut, aucune exception ; `gen` périmé : rien d'écrit ; `clearSqlStorage` efface onglets, gardées et partage ; `clampSplit(13) = 20`, `clampSplit(47) = 45`, `clampSplit(99) = 80`.
- [ ] **Step 2:** `npx vitest run src/pages/explorer/workspace.test.ts` : échec.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** Vert. Commit `feat(sql): onglets, requêtes gardées et partage, gardés par base`.

### Task 3 : autocomplétion par le schéma

**Files:** Create `web/src/pages/explorer/complete.ts`, `complete.test.ts` ; Modify `sqlText.ts` (+ `quoteIdent`), `sqlText.test.ts`.

**Interfaces:**
- Produces : `quoteIdent(name: string): string` (tel quel si `^[a-z_][a-z0-9_$]*$` et pas réservé, sinon entre guillemets) ; `type SqlContext = { kind: "tables" } | { kind: "columns"; of: TableRef[] } | { kind: "any"; from: TableRef[] }` ; `contextAt(doc: string, pos: number, cat: DbCatalog): SqlContext` ; `sqlCompletion(getCat: () => DbCatalog | null): CompletionSource` (options : `label`, `detail` = type, `info` = ligne d'aide, `boost` 50 pour les colonnes du FROM, mots-clés de `PostgreSQL` derrière) ; `helpLine(table: string, col: DbCatalogColumn): string`.

- [ ] **Step 1:** Tests : après `FROM `/`JOIN ` → tables (publiques sans schéma, autres `schema.table`) ; `c.` avec `from commandes c` → colonnes de `commandes` seulement, alias déclaré après le curseur compris ; `commandes.` → idem ; `ventes.` → tables du schéma `ventes` ; ailleurs → colonnes des tables du FROM d'abord puis mots-clés ; l'instruction s'arrête aux `;` ; `helpLine` = « commandes.cree_le, non nulle, par défaut now() » / « commandes.note » ; `quoteIdent("user") = "\"user\""`, `quoteIdent("Prénom")`, `quoteIdent("ma table")` cités, `quoteIdent("cree_le")` tel quel.
- [ ] **Step 2:** Échec. **Step 3:** Implémenter (lexique du FROM par expression régulière sur l'instruction, sans parseur). **Step 4:** Vert. Commit `feat(sql): autocomplétion qui connaît le schéma`.

### Task 4 : volet des résultats et barre d'état (modules)

**Files:** Modify `web/src/pages/explorer/Results.tsx`, `Results.test.tsx`, `csv.ts`, `csv.test.ts`, `sqlText.ts`, `sqlText.test.ts` ; Create `outcome.ts`, `outcome.test.ts`.

**Interfaces:**
- Produces : `toTSV(columns, rows): string` ; `changeOf(run: DbRunResult): string | null` ; `shownIndex(run): number` (dernière instruction qui rend des lignes, sinon la dernière) ; `isNumericType(t: string): boolean` ; `<Results run={DbRunResult} />` : sélecteur d'instruction si plusieurs, en-têtes nom + type, numéros de ligne, NULL t3 italique, nombres à droite, « Copier » (TSV) et « CSV » (téléchargement `resultat.csv`).
- [ ] **Step 1:** Tests de `changeOf` (chaque cas des Décisions, combinaisons, erreur → null), `toTSV` (tabulation, retour à la ligne, formule), `Results` (numéros, alignement à droite d'un `numeric`, NULL, Copier TSV, CSV via `download`, la dernière instruction à lignes choisie d'abord), tests existants portés.
- [ ] **Step 2:** Échec. **Step 3:** Implémenter. **Step 4:** Vert. Commit `feat(sql): résultats numérotés, Copier et CSV, ce que la requête a changé`.

### Task 5 : le poste de travail (disposition, onglets, poignée, volet, barre d'état)

**Files:** Modify `web/src/pages/explorer/SqlEditor.tsx`, `SqlEditor.test.tsx`, `web/src/layout/Shell.tsx`, `web/src/ui/Tabs.tsx` (`FileTab` : `marker`) ; Create `web/src/layout/serverInfo.ts`, `web/src/pages/explorer/Splitter.tsx`, `HistoryList.tsx`.

**Interfaces:**
- Consumes : tâches 2 à 4.
- Produces : `ServerInfoContext` / `useServerInfoValue(): ServerInfo | null` ; `<Splitter value onChange onReset />` (`role="separator"`, `aria-orientation="horizontal"`, `aria-valuenow`, `aria-valuemin=20`, `aria-valuemax=80`, flèches ±5, double-clic 50) ; `SPLIT_ROWS: Record<number, string>` (classes `grid-rows-[…]` écrites en entier) ; dans `SqlEditor` une fonction `insertAtCursor(text)` passée à la barre de gauche (tâche 6) et `openTab(text, title)`.
- [ ] **Step 1:** Tests : onglets (« + », fermeture avec confirmation si texte non gardé, point de modification, reprise après remontage, reprise du brouillon ancien, stockage indisponible, 20 au plus) ; poignée (souris, clavier, bornes, gardée) ; volet Résultats / Historique (clic : texte dans l'onglet courant) ; barre d'état (Exécutée / Erreur / En cours…, lignes, durée, changement, « ligne L, colonne C », « PostgreSQL 18.1 ») ; « Ouvrir dans l'éditeur » ouvre un nouvel onglet, sans exécuter, état effacé ; tous les tests actuels portés (exécution, sélection, erreurs, rôle, annulation, nonce, 401, différé de 500 ms, pagehide).
- [ ] **Step 2:** Échec. **Step 3:** Implémenter ; la coque met `/sql` en pleine surface (`flush`). **Step 4:** Vert, `npx tsc -b`. Commit `feat(sql): poste de travail en onglets, volet redimensionnable et barre d'état`.

### Task 6 : barre de gauche (schéma et gardées)

**Files:** Create `web/src/pages/explorer/SchemaTree.tsx`, `SavedList.tsx`, `SqlSidebar.test.tsx` ; Modify `SqlEditor.tsx`.

**Interfaces:**
- Consumes : `insertAtCursor`, `openTab`, `quoteIdent`, `Saved` et ses fonctions.
- [ ] **Step 1:** Tests : filtre, choix du schéma (seulement s'il y en a plusieurs), lignes estimées (absentes si null), dépliage colonnes et types, clé primaire (icône, `text-pk`), clic sur table ou colonne → nom cité au curseur, « Actualiser le schéma » relit le catalogue ; Gardées : « Garder » demande un nom, ouvrir dans un nouvel onglet, renommer, supprimer avec confirmation, gardées par base.
- [ ] **Step 2:** Échec. **Step 3:** Implémenter. **Step 4:** Vert. Commit `feat(sql): schéma et requêtes gardées dans la barre de gauche`.

### Task 7 : petits écrans et finitions

**Files:** Modify `SqlEditor.tsx`, `SqlEditor.test.tsx`, styles de CodeMirror (thème).
- [ ] **Step 1:** Tests : bouton « Schéma » (sous 900 px, par classes `min-[900px]:hidden`), repli de la barre ; ligne d'aide de l'autocomplétion sous la liste (classe d'info posée par `positionInfo`).
- [ ] **Step 2–4:** Échec, implémenter, vert. Commit `feat(sql): petits écrans, ligne d'aide sous la liste`.

### Vérifications (sans commit sauf correction)

- `cd web && npx vitest run`, `npx tsc -b`, `npm run build` ; `go vet ./...`, `go test ./internal/explorer/ ./internal/api/`.
- Captures 1440 et 390 px (résultats, erreur, autocomplétion ouverte, plusieurs onglets) contre la maquette ; corrections.
- Requêtes par URL sur 15 s, au repos puis après une exécution : catalogue lu une fois, aucune boucle.
- Console d'un vrai Chrome (CDP) : aucune violation de CSP.
