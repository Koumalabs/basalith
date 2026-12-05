# La rubrique Structure : plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Un groupe Structure dans la barre de la base (Schéma, Index, Fonctions, Déclencheurs, Types, Extensions), six lectures côté serveur en lecture seule et six pages qui les montrent ; toute correction passe par l'éditeur SQL avec la requête écrite, jamais exécutée.

**Architecture:** Côté Go, un fichier `internal/explorer/structure.go` ajoute six lectures à `Explorer`, toutes par `x.with` (rôle d'exploration de la base, `search_path` épinglé, délai `catalogTimeout`), sur `userSchemas` sans les objets d'extensions, bornées à `maxStructureItems` (2 000) avec un drapeau `truncated`. `internal/api/explorer.go` les sert sous `/api/v1/projects/{name}/db/…` par `s.explore`. Côté console, un dossier `web/src/pages/structure/` : une coque commune (`StructurePage`), une lecture à l'ouverture et sur « Actualiser » (`useDbRead`), une liste filtrable avec un volet de définition (`DefinitionPane`), et le point d'entrée `openInEditor` que l'éditeur SQL lit une fois. Le plan du schéma est entièrement en SVG (géométrie par attributs `x`, `y`, `transform`), sans aucun `style=`.

**Tech Stack:** Go 1.x + pgx v5 + testcontainers (`internal/testenv`) ; React 19, react-router, Tailwind v4, lucide-react, Vitest + Testing Library.

**Spec:** `docs/superpowers/specs/2026-11-17-direction-design.md`, section « Étape 4 : la structure et le pool de connexions » (parties Barre de la base, Lectures côté serveur, Pages Structure, Tests) ; maquette `docs/design/maquettes/direction-v2.html`, chapitres « Une rubrique Structure… », « Le schéma, sur un plan », « Les index… » (identité proposée). Le pool de connexions est hors de cette branche (`feat/pool`).

## Global Constraints

- Textes en français, sans tiret cadratin, sans emoji ni pictogramme Unicode (icônes lucide ; ⌘ et ↵ permis).
- Aucun `style=` dans le JSX, y compris en SVG ; couleurs par jetons (`index.css`) seulement ; pas de `rounded-[Npx]` ; type énuméré en `text-(--syn-sql-type)` / `fill-(--syn-sql-type)`.
- Aucun trait latéral ni bord coloré pour un élément actif ou un état : la fiche choisie se lit au fond et au texte. `ui/guards.test.ts` et `ui/source.test.ts` verts, jamais affaiblis.
- Pas d'`uppercase` ni de tracking ; étiquettes par `Label`.
- Lecture seule : aucune page n'envoie de requête d'écriture. Le SQL proposé cite chaque identifiant (`"…"` avec `"` doublé, comme `Structure.tsx`) : `DROP INDEX CONCURRENTLY`, `CREATE INDEX CONCURRENTLY`, `CREATE EXTENSION`.
- Go : paramètres liés, aucun nom venu de l'utilisateur concaténé ; bornes `maxStructureItems = 2000` par liste ; erreurs par `catalogFailure`.
- Lecture à l'ouverture et sur « Actualiser » seulement : aucun minuteur, aucun `useVisiblePoll`, pas de `useBase`.
- Adresses : `/projets/:name/structure/{schema,index,fonctions,declencheurs,types,extensions}` ; « Pool de connexions » n'est pas encore dans la barre.
- Adresse d'exemple : `vps-prod.exemple.fr`.

## Décisions (là où la spec se tait)

- Tables du plan et de `relations` : tables ordinaires et partitionnées (`relkind` `r`, `p`), sans partitions ni vues.
- Clé couverte : un index non partiel de la table source dont les `n` premières colonnes sont exactement (dans un ordre quelconque) les `n` colonnes de la clé.
- `indexes` porte en plus `unindexedForeignKeys` (schéma, table, nom, colonnes, table cible) : la page Index n'a qu'une lecture.
- En double : même table, mêmes colonnes ou expressions dans l'ordre, même méthode, même prédicat ; l'index désigné est un non unique qui ne porte pas de contrainte (le moins lu, puis le nom le plus grand) ; deux uniques : pas de constat.
- Jamais lu : `scans = 0`, non unique, ne porte pas de contrainte, et statistiques comptées depuis plus de 7 jours.
- Les onglets Tous / À revoir / Uniques sont le composant `Tabs` (une teinte), pas le soulignement de la maquette (règle du trait coloré).
- « Créer un index » (maquette) ouvre l'éditeur avec un modèle `CREATE INDEX CONCURRENTLY … ;` commenté, à compléter.
- « Ouvrir dans l'éditeur » : le texte est ajouté sous le brouillon (séparé par une ligne vide) et sélectionné, pour qu'« Exécuter la sélection » ne lance que lui ; rien n'est exécuté.
- Fonctions : `prokind` `f` et `p` (pas d'agrégats ni de fonctions de fenêtre, que `pg_get_functiondef` refuse).

## Review Focus

- Schéma vide ou base sans table : le plan dit « Aucune table dans ce schéma. », pas un cadre vide (tâche 8).
- Plus de 60 tables : la liste seule, avec la phrase qui le dit (tâche 8).
- `localStorage` qui lève : le plan se dispose seul, sans erreur (tâche 8).
- Identifiants avec guillemets, espaces ou majuscules dans le SQL proposé : cités (tâches 5 et 7).
- Lecture qui échoue (403, 504, projet inconnu) : message et « Réessayer », jamais de page blanche (tâche 4).

---

### Task 1 : lecture des relations (Go)

**Files:** Create `internal/explorer/structure.go`, `internal/explorer/structure_test.go` ; Modify `internal/api/explorer.go`, `internal/api/explorer_test.go`, `internal/api/integration_test.go`.

**Interfaces:**
- Produces: `const maxStructureItems = 2000` ; `func (x *Explorer) Relations(ctx, project string) (Relations, error)` ;
  `Relations{ Tables []RelTable "tables"; ForeignKeys []RelForeignKey "foreignKeys"; Truncated bool "truncated" }` ;
  `RelTable{ Schema, Name string; RowsEstimate, SizeBytes int64; Columns []RelColumn }` ;
  `RelColumn{ Name, Type string; Nullable, PrimaryKey, Enum bool }` ;
  `RelForeignKey{ Name, Schema, Table string; Columns []string; RefSchema, RefTable string; RefColumns []string; Indexed bool }` (JSON en camelCase).
- Route `GET /api/v1/projects/{name}/db/relations`.

- [ ] **Step 1:** Test d'intégration `TestRelations` : base avec `clients(id pk, email)`, type `statut` enum, `commandes(id pk, client_id fk indexée, statut statut, adresse_id fk sans index)`, `adresses(id pk)`, un schéma `ventes` avec une table ; attentes : tables triées `public` d'abord, colonnes dans l'ordre, `PrimaryKey` sur `id`, `Enum` sur `statut`, `Nullable`, deux clés avec `Indexed` vrai/faux, pas de table de `pg_stat_statements`, JSON sans `null`. `TestRelations_Truncated` : 2 001 tables, 2 000 rendues, `Truncated`. `TestRelations_NoPrivileges` : une table d'un autre rôle sans `GRANT` reste listée sans erreur.
- [ ] **Step 2:** `go test ./internal/explorer -run TestRelations` : échec (méthode absente).
- [ ] **Step 3:** Implémenter : une requête pour les tables (avec colonnes en tableaux), une pour les clés (`LIMIT $1` = `maxStructureItems+1` chacune).
- [ ] **Step 4:** Test API : la route figure dans `explorerRoutes` (session exigée), `fakeExplorer.Relations` ; dans `TestExplorerAPI_RealPostgres`, `GET db/relations` répond 200.
- [ ] **Step 5:** `go test ./internal/explorer/... ./internal/api/...` vert. Commit `feat(structure): lecture des tables et des relations`.

### Task 2 : lecture des index (Go)

**Interfaces:**
- Produces: `func (x *Explorer) Indexes(ctx, project string) (IndexList, error)` ;
  `IndexList{ Indexes []IndexInfo; UnindexedForeignKeys []RelForeignKey; StatsSince time.Time "statsSince"; Truncated bool }` ;
  `IndexInfo{ Schema, Table, Name string; Columns []string; Method string; Predicate *string; Unique, Primary, BacksConstraint bool; SizeBytes, Scans int64; Definition string }`.
- Route `GET …/db/indexes`.

- [ ] **Step 1:** Test `TestIndexes` : clé primaire, index unique, index d'expression `lower(email)`, deux index en double sur `stocks(produit_id)`, index `gin`, index partiel ; attentes sur colonnes (`lower(email)`), méthode, `Primary`, `BacksConstraint`, `Predicate`, `StatsSince` non nul et dans le passé ; `UnindexedForeignKeys` ne contient que la clé sans index. Borne : 2 001 index, `Truncated`.
- [ ] **Step 2–4:** échec, implémentation (`pg_get_indexdef(oid, k, true)` pour chaque colonne, `pg_am.amname`, `pg_get_expr(indpred, indrelid)`, `coalesce(stats_reset, pg_postmaster_start_time())`), route + test API.
- [ ] **Step 5:** Commit `feat(structure): lecture des index et des clés sans index`.

### Task 3 : fonctions, déclencheurs, types, extensions (Go)

**Interfaces:**
- `Functions(ctx, project) (FunctionList, error)` : `Function{ Schema, Name, Arguments, Result, Language, Kind ("function"|"procedure"), Volatility ("immutable"|"stable"|"volatile"); SecurityDefiner bool; Definition string }`.
- `Triggers(ctx, project) (TriggerList, error)` : `Trigger{ Schema, Table, Name, Timing ("BEFORE"|"AFTER"|"INSTEAD OF"); Events []string; ForEach ("ROW"|"STATEMENT"); FunctionSchema, FunctionName string; Enabled bool; Definition string }`.
- `Types(ctx, project) (TypeList, error)` : `UserType{ Schema, Name, Kind ("enum"|"domain"); Values []string; BaseType string; NotNull bool; Checks []string; UsedBy []ColumnRef }`, `ColumnRef{ Schema, Table, Column string }`.
- `Extensions(ctx, project) (ExtensionList, error)` : `ExtensionList{ Installed []Extension; Available []Extension; Truncated bool }`, `Extension{ Name, Version, Schema, Comment string }` (disponible : `Version` = version par défaut, `Schema` vide).
- Toutes les listes : `{ <nom> []…, Truncated bool }` (`functions`, `triggers`, `types`).
- Routes `GET …/db/functions`, `…/db/triggers`, `…/db/types`, `…/db/extensions`.

- [ ] **Step 1:** Tests d'intégration : fonction `plpgsql` `SECURITY DEFINER` stable et procédure SQL ; déclencheur `BEFORE UPDATE OR INSERT … FOR EACH ROW` désactivé (`ALTER TABLE … DISABLE TRIGGER`), et une clé étrangère (ses déclencheurs internes absents) ; enum à trois valeurs dans l'ordre de création (dont une ajoutée avec `BEFORE`), domaine `CHECK`, colonnes qui les utilisent ; extension `pg_trgm` installée (si disponible dans l'image, sinon `plpgsql`), disponibles sans les installées. Objets d'extension écartés (fonctions de `pg_stat_statements`). Bornes de chaque liste (2 001 fonctions).
- [ ] **Step 2–4:** échec, implémentation, routes et tests API.
- [ ] **Step 5:** Commit `feat(structure): lecture des fonctions, déclencheurs, types et extensions`.

### Task 4 : barre de la base, routes, coque commune et point d'entrée de l'éditeur

**Files:** Modify `web/src/layout/Sidebar.tsx`, `web/src/layout/Shell.tsx` (schéma en pleine surface), `web/src/main.tsx`, `web/src/api-types.ts`, `web/src/pages/explorer/SqlEditor.tsx` ; Create `web/src/pages/structure/{StructurePage.tsx,useDbRead.ts,openInEditor.ts,DefinitionPane.tsx,sql.ts}` ; Tests `Sidebar.test.tsx`, `CommandPalette.test.tsx`, `structure/openInEditor.test.tsx`, `structure/sql.test.ts`, `SqlEditor.test.tsx`.

**Interfaces:**
- `baseGroups(name)` : groupes (Accueil, Tables, SQL) ; « Structure » (Schéma `Network`, Index `ListOrdered`, Fonctions `SquareFunction`, Déclencheurs `Zap`, Types `Shapes`, Extensions `Puzzle`) ; « Surveiller » ; « Accès » ; Tous les projets.
- `useDbRead<T>(project: string, path: string): { data: T | null; error: string | null; busy: boolean; reload: () => void }` : une lecture au montage et à `reload`, annulée au démontage.
- `StructurePage({ title, line, actions, read, children })` : titre 26 px, ligne de chiffres, « Actualiser », erreur + « Réessayer ».
- `openInEditor.ts` : `EDITOR_TEXT_KEY = "basalithSql"` ; `editorState(sql: string)` ; `takeEditorText(state: unknown): string | null` ; `useOpenInEditor(project: string): (sql: string) => void` (navigue vers `/projets/:name/sql` avec l'état) ; `mergeDraft(draft: string, text: string): { doc: string; from: number; to: number }`.
- `sql.ts` : `ident(s)`, `qualified(schema, name)`.
- `DefinitionPane({ title, meta, sql, onClose, actions })` : SQL coloré (`SqlBlock`), « Copier », croix.

- [ ] **Step 1:** Tests : groupes et adresses de la barre (Structure titré, six entrées dans l'ordre, pas de « Pool de connexions ») ; la palette trouve « Index » et « Déclencheurs » dans une base ; `ident('a"b')` = `"a""b"` ; `mergeDraft("", "X")` = `{ doc: "X", from: 0, to: 1 }`, `mergeDraft("SELECT 1;", "X")` = `{ doc: "SELECT 1;\n\nX", from: 11, to: 12 }` ; l'éditeur ouvert avec l'état contient le texte sélectionné, n'a rien envoyé à `/db/query`, et l'état est effacé (`replace`) ; `useOpenInEditor` navigue avec l'état.
- [ ] **Step 2–4:** échecs, implémentation (six routes, chacune un composant provisoire « Chargement… » remplacé par les tâches suivantes), `npx vitest run` vert.
- [ ] **Step 5:** Commit `feat(structure): groupe Structure dans la barre, coque commune et ouverture dans l'éditeur`.

### Task 5 : page Index

**Files:** Create `web/src/pages/structure/{IndexesPage.tsx,findings.ts}` + tests.

**Interfaces:** `findings(list: DbIndexList, now: Date): Finding[]` avec `Finding = { kind: "unused" | "duplicate" | "fk"; key: string; title: string; target: string; text: string; sql: string }` ; `usage(ix): string` (« clé primaire », « contrainte unique », « en double », « jamais lu », vide).

- [ ] **Step 1:** Tests : phrase « 12 index, 3,4 Mo en tout. Lectures comptées depuis le 2 nov. » ; trois constats (jamais lu non unique avec stats > 7 j, absent si stats de 3 j ; en double désigne le non unique ; clé sans index) ; « Voir la requête » ouvre l'éditeur avec `DROP INDEX CONCURRENTLY "public"."stocks_produit_id_idx";` ou `CREATE INDEX CONCURRENTLY ON "public"."paiements" ("commande_id");` ; onglets Tous / À revoir / Uniques avec leurs nombres ; recherche ; choix du schéma ; colonnes du tableau Index, Table, Colonnes, Méthode, Taille, Lectures, Usage ; clic sur une ligne : volet avec la définition et « Copier » ; erreur : message et « Réessayer ».
- [ ] **Step 2–4:** échec, implémentation, vert.
- [ ] **Step 5:** Commit `feat(structure): la page Index, avec ses constats`.

### Task 6 : pages Fonctions et Déclencheurs

- [ ] **Step 1:** Tests : Fonctions : « 4 fonctions » ; signature `schema.nom(args)`, langage, « définisseur » en `text-warn`, volatilité ; filtre ; volet de définition ; `?f=public.payer` ouvre le volet de cette fonction. Déclencheurs : table, « BEFORE INSERT OR UPDATE, pour chaque ligne », lien de la fonction vers `structure/fonctions?f=…`, « désactivé » ; volet.
- [ ] **Step 2–4:** échec, implémentation, vert.
- [ ] **Step 5:** Commit `feat(structure): les pages Fonctions et Déclencheurs`.

### Task 7 : pages Types et Extensions

- [ ] **Step 1:** Tests : Types : genre « énuméré » / « domaine », valeurs dans l'ordre, colonnes qui l'utilisent (liens vers la table), volet (`CREATE TYPE … AS ENUM (…)` reconstruit, valeurs en chaînes citées). Extensions : installées en tête (nom, version, schéma), puis disponibles ; « Voir la requête » ouvre l'éditeur avec `CREATE EXTENSION IF NOT EXISTS "pg_trgm";` ; recherche.
- [ ] **Step 2–4:** échec, implémentation, vert.
- [ ] **Step 5:** Commit `feat(structure): les pages Types et Extensions`.

### Task 8 : page Schéma, le plan

**Files:** Create `web/src/pages/structure/{SchemaPage.tsx,SchemaPlan.tsx,layout.ts,places.ts}` + tests.

**Interfaces:**
- `layout.ts` : `CARD_W = 220`, `ROW_H = 24`, `HEAD_H = 30` ; `cardHeight(t)` ; `autoLayout(tables: RelTable[], fks: RelForeignKey[]): Record<string, {x: number; y: number}>` (couches : une table est à droite de celles qu'elle vise ; colonnes de 300 px, fiches empilées à 28 px d'écart) ; `edgePath(from, fromRow, to, toRow)` (courbe de Bézier d'un bord de colonne à l'autre).
- `places.ts` : `loadPlaces(project, schema)`, `savePlaces(project, schema, places)` sous `basalith.schema.<base>.<schéma>`, sans erreur quand le stockage lève.
- `SchemaPlan` : SVG, groupe racine `transform="translate(x y) scale(k)"`, fiches `<g transform>` ; souris (glisser le fond = déplacer le plan, glisser une fiche = la déplacer), molette et boutons zoom, clavier (flèches déplacent, + et - zooment, 0 recadre) ; sélection estompe les autres (`opacity` par classe).

- [ ] **Step 1:** Tests : `autoLayout` met `clients` à gauche de `commandes`, elle-même à gauche de `lignes_commande` ; pas de chevauchement ; `edgePath` part du bord droit de la ligne de la colonne ; places gardées et relues, stockage qui lève ; page : une fiche par table avec colonnes, `pk`, type énuméré en `text-(--syn-sql-type)`, un trait par clé ; clic sur `commandes` : résumé « Elle vise » / « Elle est visée par » avec « sans index », lien Données vers `/projets/boutique/tables/public/commandes`, Copier en SQL ; les autres fiches estompées ; « Disposer » efface les places ; choix du schéma ; recherche d'une table ; liste pour lecteur d'écran ; 61 tables : pas de plan, phrase « Plus de 60 tables : le plan laisse place à la liste. ».
- [ ] **Step 2–4:** échec, implémentation, vert.
- [ ] **Step 5:** Commit `feat(structure): le schéma sur un plan`.

### Vérifications finales

- `go test ./internal/explorer/... ./internal/api/...`, `go vet ./...` ; `cd web && npx vitest run`, `npx tsc -b`, `npm run build`.
- Mock étendu (8 tables, 8 relations, 12 index, 4 fonctions, 3 déclencheurs, 2 types, extensions) ; captures 1440 et 390 px des six pages, comparées à la maquette ; comptage des requêtes par URL sur 15 s sur chaque page (une lecture par page à l'ouverture, aucune boucle).
