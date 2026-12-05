# Explorateur de tables et éditeur SQL (v2) — plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal :** dans la console, on consulte et on corrige les données d'un projet sans autre outil. On y trouve la liste des tables, une grille (filtres, tri, pagination, modification, insertion, suppression), la structure et les index, et un éditeur SQL avec autocomplétion et historique.

**Architecture :**
- **Un paquet moteur `internal/explorer`.** Il ouvre une connexion à la base du projet, en administrateur, puis exécute `SET ROLE <projet>` avant toute requête de l'utilisateur. Il lit le catalogue, construit les requêtes de la grille à partir de données structurées (jamais de SQL venu du navigateur, sauf dans l'éditeur), et exécute l'éditeur SQL. Testé contre un vrai Postgres (testcontainers, `internal/testenv`).
- **L'API** passe par `/api/v1/projects/{name}/db/...`, derrière la session et le CSRF existants. L'interface n'appelle jamais la base directement (spec § 9).
- **L'interface** comprend une page « Tables » (une liste à gauche et des onglets de tables) et une page « SQL ». Elle utilise TanStack Table pour la grille et CodeMirror 6 pour l'éditeur (spec § 8).

**Tech Stack :**
- Go 1.27 et pgx v5.11.0, déjà en place.
- Côté web :
  - `@tanstack/react-table` v8 et `@tanstack/react-virtual` v3 ;
  - `codemirror` v6 et `@codemirror/lang-sql` v6.

  Versions exactes épinglées dans `package.json`, publiées depuis au moins 14 jours.

**Spec :** `docs/superpowers/specs/2026-11-10-basalith-design.md`. Sections concernées :
- § 4, la ligne v2 ;
- § 6, pour l'ambiance ;
- § 7 ;
- § 9 ;
- § 11, pour la v2.

**Décision du porteur (2026-11-11) :** l'éditeur SQL et les modifications de la grille s'exécutent sous le rôle du projet, par `SET ROLE`. Les tables créées appartiennent ainsi au rôle de l'application. `RESET ROLE` reste possible pour l'administrateur : c'est une commodité, pas une frontière de sécurité. L'administrateur de la console a déjà les droits d'un superuser (spec § 7).

## Global Constraints

- Les textes de l'interface sont en français et tutoient. Chaque erreur dit la cause et ce qu'il faut faire.
- **Ambiance (spec § 6) :** fond gris très sombre, bordures fines, un seul accent, petits libellés en majuscules en chasse fixe. Aucune copie de l'identité visuelle de Supabase : ni logo, ni nom, ni composants reconnaissables (spec § 3).
- **Toutes les routes passent par `/api/v1/projects/{name}/db/...`,** avec la session et le jeton CSRF exigés pour toute méthode non sûre (middleware existant). Le nom du projet est validé par `engine.ValidateProjectName`, et le projet doit exister. La base interne `basalith` et les bases système ne sont jamais accessibles.
- **Chaque connexion :**
  - s'ouvre sur la base du projet ;
  - exécute `SET ROLE "<projet>"` ;
  - fixe `statement_timeout`, `lock_timeout = '5s'` et `idle_in_transaction_session_timeout = '30s'` ;
  - est fermée à la fin de la requête HTTP, sans pool persistant.

  `statement_timeout` vaut `10s` pour la grille et le catalogue, et `30s` pour l'éditeur.
- **Les identifiants** (schéma, table, colonne) viennent du catalogue et sont cités par `pgx.Identifier{...}.Sanitize()`. Les valeurs passent en paramètres `$n`, convertis par `CAST($n AS <format_type de la colonne>)`. Aucune chaîne venue du navigateur n'est insérée dans une requête, sauf le texte de l'éditeur SQL.
- **Ni le texte SQL ni les valeurs des cellules n'apparaissent dans les journaux** : ils peuvent contenir des secrets ou des données personnelles. On journalise le projet, la route, la durée et le code d'erreur SQLSTATE.
- **Limites :**
  - corps de requête : 1 Mo ;
  - texte SQL : 200 Ko ;
  - grille : 100 lignes par page par défaut, 500 au plus ;
  - cellule affichée dans la grille : 10 Ko au plus, avec un marqueur « tronquée » ;
  - éditeur : 1 000 lignes et 5 Mo par résultat, avec un marqueur « résultat tronqué » ;
  - suppression : 500 lignes par requête.
- **Format des valeurs :** chaque cellule est transmise en texte, dans la représentation de sortie de Postgres (`::text`), ou en `null`. `NULL` et la chaîne vide restent distincts partout, à l'affichage comme à la saisie.
- **Aucune boucle de requêtes :** l'explorateur et l'éditeur n'interrogent l'API que sur une action de l'utilisateur (ouverture, filtre, page, exécution). Le catalogue de l'autocomplétion est lu une fois par ouverture de l'éditeur, puis sur « Actualiser ».

## Review Focus

1. **Noms de tables et de colonnes inhabituels :** guillemets, espaces, majuscules, accents, mots réservés (`user`, `"Order Items"`, `"prénom"`). La grille les affiche, les filtre, les trie et les modifie correctement. Tests : Task 2, `TestRows_OddIdentifiers`, et Task 3, `TestUpdate_OddIdentifiers`.
2. **Grande table (200 000 lignes) :** la première page arrive en moins d'une seconde. Le total vient de l'estimation (`reltuples`) au-delà de 100 000 lignes, sans `count(*)` complet, et il est marqué « environ ». Test : Task 2, `TestRows_LargeTableUsesEstimate`.
3. **Requête sans fin dans l'éditeur** (`SELECT pg_sleep(600)`) : « Arrêter » l'interrompt en moins de 2 s, sinon `statement_timeout` l'arrête à 30 s, avec un message clair dans les deux cas. Test : Task 4, `TestRun_CancelStopsQuery`.
4. **Types autres que du texte :** `bytea`, `jsonb`, tableaux, `timestamptz`, `numeric(20,10)`, `boolean`, et `NULL` face à `''`. Une modification aller-retour ne perd rien. Test : Task 3, `TestUpdate_TypesRoundTrip`.
5. **La ligne a changé entre l'affichage et la modification** (supprimée, ou clé primaire modifiée par l'application) : la modification touche 0 ligne et renvoie l'erreur « Cette ligne n'existe plus : actualise la grille. ». Rien d'autre n'est écrit. Test : Task 3, `TestUpdate_RowGone`.

---

### Task 1 : `internal/explorer` — connexion sous le rôle du projet, catalogue

**Files :**
- Create : `internal/explorer/conn.go`, `internal/explorer/catalog.go`, `internal/explorer/explorer_test.go`, `internal/explorer/catalog_test.go`
- Modify : `internal/engine/engine.go`, pour exposer `ConnectProject(ctx, name string, timeout time.Duration) (*pgx.Conn, error)`

**Interfaces :**
- Produces :
  - `type Explorer struct { Connect func(ctx context.Context, project string, timeout time.Duration) (*pgx.Conn, error) }`. En production, `Connect` vaut `engine.ConnectProject`.
  - `(*Explorer) Schemas(ctx, project) ([]string, error)` renvoie les schémas, hors `pg_*` et `information_schema`, dans l'ordre : `public` d'abord, puis l'ordre alphabétique.
  - `(*Explorer) Tables(ctx, project, schema string) ([]Table, error)`, avec `type Table struct { Name, Kind string; RowsEstimate int64; SizeBytes int64 }`. `Kind` vaut `table`, `view`, `materialized_view`, `foreign_table` ou `partitioned_table`.
  - `(*Explorer) Structure(ctx, project, schema, table string) (Structure, error)` :
    - `Columns []Column{Name, Type string; Nullable bool; Default *string; Comment *string; Identity bool; Generated bool}` ;
    - `PrimaryKey []string` ;
    - `ForeignKeys []ForeignKey{Name string; Columns []string; RefSchema, RefTable string; RefColumns []string}` ;
    - `Indexes []Index{Name, Definition string; Unique, Primary bool; SizeBytes, Scans int64}` ;
    - `Checks []Check{Name, Definition string}`.

    Les colonnes sont dans l'ordre `attnum`.
  - `(*Explorer) Catalog(ctx, project) (Catalog, error)` sert à l'autocomplétion : les schémas, leurs tables et vues, et les colonnes avec leur type. Il s'arrête à 2 000 tables et met alors `Truncated` à `true`.
  - `var ErrNotFound`, pour un schéma ou une table inconnus.
- `ConnectProject` :
  - valide le nom ;
  - ouvre la base `<name>` avec la configuration administrateur (`connectDB`) ;
  - exécute `SET ROLE` avec l'identifiant cité, puis les trois réglages des Global Constraints, sur la même connexion ;
  - si le rôle n'existe pas, renvoie `engine.ErrProjectNotFound`.

- [ ] **Step 1 : tests** (testenv, vrai Postgres) :
  - `TestConnectProject_RunsAsProjectRole` : `SELECT current_user` donne le projet, et `CREATE TABLE t()` crée une table dont le propriétaire est le projet.
  - `TestConnectProject_RefusesInternalDB` : `basalith`, `postgres`, `template1` et un nom inconnu sont refusés.
  - `TestSchemas_Order`.
  - `TestTables_Kinds` : une table, une vue, une vue matérialisée et une table partitionnée.
  - `TestStructure_Full` : clé primaire composite, clé étrangère, `CHECK`, index unique, commentaire, colonne `GENERATED ALWAYS AS IDENTITY`, colonne générée stockée.
  - `TestStructure_UnknownTable` renvoie `ErrNotFound`.
  - `TestCatalog_Truncated` : 2 001 tables donnent 2 000 tables et `Truncated` à `true`.
- [ ] **Step 2 : `go test ./internal/explorer/`** — attendu : échec.
- [ ] **Step 3 : implémenter.** Lire le catalogue par `pg_class`, `pg_namespace`, `pg_attribute`, `pg_constraint`, `pg_index` et `pg_stat_user_indexes`, avec `format_type` et `pg_get_indexdef`/`pg_get_constraintdef`. Les noms de schéma et de table passent en paramètres, jamais dans le texte SQL.
- [ ] **Step 4 : `go test ./internal/explorer/ ./internal/engine/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(explorer): connexion sous le rôle du projet et lecture du catalogue`.

### Task 2 : grille — lecture avec filtres, tri et pagination

**Files :**
- Create : `internal/explorer/rows.go`, `internal/explorer/rows_test.go`

**Interfaces :**
- Produces :
  - `type RowsQuery struct { Filters []Filter; Sort []Sort; Limit, Offset int }`, avec `Filter{Column, Op string; Value *string}` et `Sort{Column string; Desc bool}`.
  - Valeurs de `Op` :
    - `eq` (`=`), `neq` (`<>`), `lt`, `lte`, `gt`, `gte` ;
    - `contains` (`CAST(col AS text) ILIKE '%' || $n || '%'`, avec `%`, `_` et `\` échappés dans la valeur) ;
    - `is_null`, `is_not_null`, qui ne prennent pas de valeur.
  - `(*Explorer) Rows(ctx, project, schema, table string, q RowsQuery) (RowsResult, error)` :
    - `Columns []GridColumn{Name, Type string; Editable bool}` ;
    - `Rows [][]*string` ;
    - `Truncated [][]bool`, présent seulement si au moins une cellule est tronquée ;
    - `Total int64` et `TotalExact bool` ;
    - `Key []string`, la clé primaire, vide si la table n'en a pas.
  - `var ErrBadQuery`, pour une colonne inconnue, un opérateur inconnu, une valeur manquante, ou `Limit` hors de 1 à 500.
- Règles :
  - **Colonnes :** chacune doit exister dans `Structure`.
  - **Valeurs :** une valeur est comparée par `col <op> CAST($n AS <type>)`. Une valeur invalide pour le type (par exemple `abc` pour un `integer`) renvoie `ErrBadQuery` avec le message de Postgres : SQLSTATE `22P02`, « Valeur invalide pour la colonne <col> ».
  - **Tri :** sans tri demandé, la grille trie par la clé primaire, ou par `ctid` sans clé.
  - **Cellules :** chaque cellule est lue en `CAST(col AS text)`, et une cellule de plus de 10 240 octets est coupée à cette taille et marquée tronquée.
  - **Total :** si `reltuples` dépasse 100 000, il vaut l'estimation, sans filtre, ou `-1` avec des filtres, et `TotalExact` vaut `false`. Sinon, c'est `count(*)` avec les mêmes filtres, sous un `statement_timeout` local de 2 s. Si ce délai est dépassé, le total vaut `-1` et `TotalExact` vaut `false`.
  - **`Editable` :** `false` pour les colonnes générées ou identité `ALWAYS`, pour une table sans clé primaire, et pour une vue.

- [ ] **Step 1 : tests :**
  - `TestRows_FilterSortPaginate`.
  - `TestRows_ContainsEscapesWildcards` : `50%` ne trouve que les valeurs qui contiennent `50%`.
  - `TestRows_OddIdentifiers` : la table `"Order Items"` et les colonnes `user`, `"prénom"` et `"a""b"`.
  - `TestRows_RejectsUnknownColumnAndOp`.
  - `TestRows_InvalidValueForType`.
  - `TestRows_TruncatesLargeCells`.
  - `TestRows_NullVersusEmpty`.
  - `TestRows_LargeTableUsesEstimate` : 200 000 lignes, puis `ANALYZE`. La réponse arrive en moins d'une seconde et `TotalExact` vaut `false`.
  - `TestRows_ViewIsReadOnly`.
- [ ] **Step 2 : `go test ./internal/explorer/ -run Rows`** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : `go test ./internal/explorer/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(explorer): grille avec filtres, tri et pagination`.

### Task 3 : grille — insertion, modification et suppression par clé primaire

**Files :**
- Create : `internal/explorer/mutate.go`, `internal/explorer/mutate_test.go`

**Interfaces :**
- Produces :
  - `type Value struct { Text *string; Default bool }`. `Text` nil avec `Default` faux donne `NULL` ; `Default` vrai donne `DEFAULT`.
  - `(*Explorer) Insert(ctx, project, schema, table string, values map[string]Value) ([]*string, error)`. Il renvoie la ligne insérée, par `RETURNING`, dans l'ordre des colonnes.
  - `(*Explorer) Update(ctx, project, schema, table string, key map[string]string, set map[string]Value) ([]*string, error)`.
  - `(*Explorer) Delete(ctx, project, schema, table string, keys []map[string]string) (int64, error)`.
  - `var ErrNoPrimaryKey`, `ErrRowGone` et `ErrReadOnlyColumn`.
- Règles :
  - **Transaction :** chaque opération tourne dans une transaction.
  - **Update :** il doit toucher exactement une ligne. Avec 0 ligne, c'est `ErrRowGone` et un retour arrière. La clé doit nommer toutes les colonnes de la clé primaire, et rien d'autre.
  - **Delete :** il refuse plus de 500 clés. Si moins de lignes que de clés sont supprimées, il renvoie `ErrRowGone`, avec un retour arrière : tout ou rien.
  - **Colonnes non modifiables :** les colonnes `Editable=false` sont refusées par `ErrReadOnlyColumn`.
  - **Messages :** ils viennent des erreurs de Postgres, par exemple unicité, clé étrangère ou `NOT NULL`. Ils citent la contrainte, puis disent quoi faire.

- [ ] **Step 1 : tests :**
  - `TestInsert_DefaultsAndNull`.
  - `TestUpdate_TypesRoundTrip` : `bytea` (`\x00ff`), `jsonb`, `int[]`, `timestamptz`, `numeric(20,10)`, `boolean`, `''` et `NULL`.
  - `TestUpdate_OddIdentifiers`.
  - `TestUpdate_RowGone`.
  - `TestUpdate_CompositeKey`.
  - `TestUpdate_RefusesGeneratedColumn`.
  - `TestDelete_AllOrNothing`.
  - `TestDelete_Max500`.
  - `TestMutate_NoPrimaryKey`.
  - `TestMutate_ConstraintMessage` : un doublon unique donne la cause et la contrainte.
- [ ] **Step 2 : test** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : `go test ./internal/explorer/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(explorer): insertion, modification et suppression par clé primaire`.

### Task 4 : éditeur SQL — exécution

**Files :**
- Create : `internal/explorer/sql.go`, `internal/explorer/sql_test.go`

**Interfaces :**
- Produces :
  - `(*Explorer) Run(ctx, project, sql string) (RunResult, error)`, avec :
    - `RunResult { Results []StatementResult; Error *SQLError; ElapsedMs int64 }` ;
    - `StatementResult { Command string; RowsAffected int64; Columns []ResultColumn{Name, Type string}; Rows [][]*string; Truncated bool }` ;
    - `SQLError { Message, Detail, Hint, Code string; Position, Line, Column int }`.
- Règles :
  - **Exécution :** le texte part en protocole simple (`PgConn().Exec`), qui accepte plusieurs instructions et renvoie un résultat par instruction. Pas de transaction implicite en plus de celle de Postgres.
  - **Ligne et colonne :** `Position` (1-based, en caractères) est convertie en `Line` et `Column` par rapport au texte envoyé.
  - **Erreur au milieu :** les résultats des instructions qui l'ont précédée sont renvoyés, puis l'erreur.
  - **Taille :** au-delà de 1 000 lignes ou 5 Mo par résultat, la lecture s'arrête et `Truncated` vaut `true`.
  - **Annulation :** le contexte annulé, par exemple quand le navigateur abandonne, envoie l'annulation à Postgres. La réponse donne alors « Requête arrêtée. ».
  - **`statement_timeout` :** il vaut 30 s. Quand il est dépassé, le message est « La requête a dépassé 30 s : elle a été arrêtée. Ajoute un LIMIT ou un index. ».
  - **Texte trop long :** au-delà de 200 Ko, l'erreur est `ErrBadQuery`.

- [ ] **Step 1 : tests :**
  - `TestRun_MultipleStatements` : `CREATE`, `INSERT`, `SELECT`.
  - `TestRun_ErrorPositionLineColumn` : erreur à la ligne 3, colonne 8.
  - `TestRun_PartialResultsThenError`.
  - `TestRun_TruncatesRows`.
  - `TestRun_CancelStopsQuery` : `pg_sleep(600)`, contexte annulé après 200 ms, retour en moins de 2 s, puis `pg_stat_activity` ne montre plus la requête.
  - `TestRun_Timeout` : timeout injecté à 1 s pour le test.
  - `TestRun_AsProjectRole` : `CREATE TABLE` appartient au projet, et `SELECT * FROM pg_authid` est refusé.
- [ ] **Step 2 : test** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : `go test -race ./internal/explorer/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(explorer): exécution de l'éditeur SQL`.

### Task 5 : API de l'explorateur

**Files :**
- Create : `internal/api/explorer.go`, `internal/api/explorer_test.go`
- Modify : `internal/api/api.go` (routes, `Deps.Explorer`), `internal/console/run.go` (branchement), `web/src/api-types.ts`

**Interfaces :**
- Consumes : l'`Explorer` des Tasks 1 à 4.
- Produces :
  - **Routes**, toutes sous `/api/v1/projects/{name}/db` :

    | Méthode et chemin | Corps ou paramètres | Réponse |
    |---|---|---|
    | `GET /schemas` | | `{"schemas":[…]}` |
    | `GET /tables` | `?schema=` | `{"tables":[…]}` |
    | `GET /catalog` | | `Catalog` |
    | `GET /tables/{schema}/{table}/structure` | | `Structure` |
    | `POST /tables/{schema}/{table}/rows/query` | `RowsQuery` | `RowsResult` |
    | `POST /tables/{schema}/{table}/rows` | `{"values":{…}}` | `{"row":[…]}` |
    | `PATCH /tables/{schema}/{table}/rows` | `{"key":{…},"set":{…}}` | `{"row":[…]}` |
    | `DELETE /tables/{schema}/{table}/rows` | `{"keys":[…]}` | `{"deleted":n}` |
    | `POST /query` | `{"sql":"…"}` | `RunResult` |

  - **Valeurs en JSON :** `null` donne `NULL`, une chaîne donne du texte, `{"default":true}` donne `DEFAULT`.
  - **Codes d'erreur :**

    | Cas | Code |
    |---|---|
    | `ErrNotFound`, projet inconnu | 404 |
    | `ErrBadQuery`, `ErrReadOnlyColumn`, `ErrNoPrimaryKey` | 400 |
    | `ErrRowGone` | 409 |
    | contrainte violée (classe SQLSTATE 23) | 409 |

    Le message est en français. Une erreur SQL de l'éditeur n'est pas une erreur HTTP : elle donne 200, avec `error` dans `RunResult`.
  - **Corps :** limité par `http.MaxBytesReader` à 1 Mo.
  - **Journal :** une ligne par appel, avec le projet, la route, la durée et le SQLSTATE, sans le SQL ni les valeurs.

- [ ] **Step 1 : tests** avec un faux `Explorer` :
  - `TestExplorerAPI_RequiresSessionAndCSRF`.
  - `TestExplorerAPI_ErrorMapping`.
  - `TestExplorerAPI_BodyLimit`.
  - `TestExplorerAPI_LogsNoSQLNorValues` : le journal capturé ne contient ni le texte SQL ni une valeur sentinelle.
  - `TestExplorerAPI_ValueEncoding` : `null`, `""` et `{"default":true}`.
  - Plus un test d'intégration `TestExplorerAPI_RealPostgres`, de bout en bout sur testenv.
- [ ] **Step 2 : test** — attendu : échec.
- [ ] **Step 3 : implémenter et brancher `Deps.Explorer` dans `run.go`.**
- [ ] **Step 4 : `go test ./internal/api/ ./internal/console/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(api): routes de l'explorateur et de l'éditeur SQL`.

### Task 6 : interface — navigation, liste des tables, onglets

**Files :**
- Create : `web/src/pages/explorer/Tables.tsx`, `web/src/pages/explorer/TableList.tsx`, `web/src/pages/explorer/tabs.ts`, et leurs tests
- Modify : `web/src/main.tsx`, `web/src/layout/Shell.tsx` (rail et fil d'Ariane), `web/src/pages/Project.tsx` (liens « Tables » et « SQL »), `web/src/layout/CommandPalette.tsx`, `web/src/styles.css`

**Interfaces :**
- Produces :
  - **Routes :**
    - `/projets/:name/tables` ;
    - `/projets/:name/tables/:schema/:table`, qui ouvre ou active l'onglet de la table ;
    - `/projets/:name/sql`.
  - **Rail :** dans un projet, deux icônes, « Tables » et « SQL ». Le fil d'Ariane donne `Projets / <nom> / Tables / <schéma>.<table>`.
  - **Liste de gauche :**
    - un sélecteur de schéma, `public` par défaut ;
    - un champ de recherche qui filtre côté client, sans requête ;
    - les tables avec leur icône selon le type, leur nombre de lignes estimé et leur taille.
    - S'il n'y en a aucune : « Aucune table dans <schéma>. Crée-en une dans l'éditeur SQL. », avec un lien vers l'éditeur.
  - **Onglets :**
    - **Ouverture :** plusieurs tables peuvent être ouvertes en même temps. Un clic simple remplace l'onglet d'aperçu, en italique. Un double-clic ou une modification l'épingle.
    - **Persistance :** les onglets ouverts sont gardés par projet dans `sessionStorage`, chaque lecture et écriture dans un `try/catch`.
    - **Contenu :** chaque onglet a trois sous-onglets, « Données », « Structure » et « Index ».
  - **Raccourcis :**
    - ⌘K propose les tables du projet, à partir de la liste déjà chargée ;
    - `Échap` ferme les menus.

- [ ] **Step 1 : tests vitest :**
  - `Tables.test.tsx › liste, recherche locale sans requête`.
  - `Tables.test.tsx › schéma changé → une seule requête /tables`.
  - `tabs.test.ts › aperçu remplacé, épinglé gardé`.
  - `Tables.test.tsx › aucune table`.
  - `Shell.test.tsx › fil d'Ariane de l'explorateur`.
- [ ] **Step 2 : `npm test`** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : `cd web && npm run lint && npm test && npm run build`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(console): navigation de l'explorateur et liste des tables`.

### Task 7 : interface — grille de données

**Files :**
- Create : `web/src/pages/explorer/DataGrid.tsx`, `web/src/pages/explorer/Filters.tsx`, `web/src/pages/explorer/RowDialog.tsx`, `web/src/pages/explorer/cells.ts`, et leurs tests
- Modify : `web/package.json` (`@tanstack/react-table`, `@tanstack/react-virtual`), `web/src/styles.css`

**Interfaces :**
- Consumes : les routes `rows/query`, `rows` (POST, PATCH et DELETE) et `structure` de la Task 5.
- Produces :
  - **En-têtes :** nom et type de chaque colonne. Une icône de clé marque la clé primaire, une flèche marque la clé étrangère.
  - **Défilement :** virtualisé dans la page, avec une ligne de 32 px et des colonnes redimensionnables.
  - **Barre d'outils :**
    - « Filtrer » ouvre une liste de filtres colonne, opérateur et valeur. Les libellés des opérateurs sont « égal », « différent », « contient », « vide (NULL) », « non vide », `<`, `≤`, `>` et `≥`.
    - « Trier » : clic sur l'en-tête, Maj-clic pour ajouter une colonne au tri.
    - « + Ligne » ouvre `RowDialog`.
    - « Supprimer (n) » s'affiche quand des lignes sont cochées.
    - « Actualiser ».
  - **Pied :**
    - « Lignes 1–100 sur 1 234 » ;
    - « Lignes 1–100 sur environ 1,2 M » quand le total n'est pas exact ;
    - ou « Lignes 1–100 » si le total vaut `-1` ;
    - précédent et suivant ;
    - le nombre de lignes par page : 50, 100 ou 500.
  - **Cellules :**
    - **`NULL` :** affiché `NULL` en gris italique, et la chaîne vide reste vide.
    - **Cellule tronquée :** elle se termine par `…` et n'est pas modifiable. Une infobulle dit : « Valeur trop longue pour la grille : modifie-la dans l'éditeur SQL. »
    - **Modification :** un double-clic sur une cellule modifiable ouvre l'éditeur en place, sur une ligne, ou dans une zone de texte pour le JSON et les textes longs. `Entrée` valide, `Échap` annule. Une case « NULL » permet de saisir `NULL`.
    - **Validation :** pendant l'envoi, la cellule est marquée « en cours ». En cas d'erreur, elle reprend sa valeur et le message s'affiche sous la barre.
    - **409 « ligne disparue » :** le message propose « Actualiser ».
  - **Table sans clé primaire ou vue :** un bandeau dit « Lecture seule : cette table n'a pas de clé primaire. Modifie-la dans l'éditeur SQL. », ou « Lecture seule : c'est une vue. ».
  - **`RowDialog` :** une rangée par colonne, avec le même gabarit que la boîte « Nouvelle base » (`.dialog.sheet`). Chaque colonne propose « valeur », « NULL » et « défaut », et « défaut » est présélectionné si la colonne a un défaut.
  - **Suppression :** une boîte de confirmation, « Supprimer 3 lignes de <table> ? Cette action est définitive. », avec un bouton « Supprimer ».

- [ ] **Step 1 : tests :**
  - `DataGrid.test.tsx › NULL distinct de vide`.
  - `DataGrid.test.tsx › double-clic, Entrée → PATCH avec clé et valeur`.
  - `DataGrid.test.tsx › Échap annule sans requête`.
  - `DataGrid.test.tsx › 409 : valeur restaurée, Actualiser proposé`.
  - `DataGrid.test.tsx › cellule tronquée non modifiable`.
  - `DataGrid.test.tsx › lecture seule sans clé`.
  - `Filters.test.tsx › contient + vide → corps RowsQuery exact`.
  - `RowDialog.test.tsx › défaut, NULL, valeur`.
  - `DataGrid.test.tsx › suppression confirmée → DELETE avec les clés`.
  - `DataGrid.test.tsx › total approché`.
- [ ] **Step 2 : test** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : `cd web && npm run lint && npm test && npm run build`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(console): grille de données modifiable`.

### Task 8 : interface — Structure et Index

**Files :**
- Create : `web/src/pages/explorer/Structure.tsx`, `web/src/pages/explorer/Indexes.tsx`, et leurs tests

**Interfaces :**
- Consumes : `GET …/structure`, lu une seule fois par onglet et partagé avec la grille.
- Produces :
  - **Structure :**
    - un tableau des colonnes : nom, type, NULL possible, défaut, identité ou générée, commentaire ;
    - les clés étrangères, avec un lien qui ouvre la table cible ;
    - les contraintes `CHECK`.
  - **Index :** nom, définition en chasse fixe, unique ou primaire, taille, nombre de lectures (`idx_scan`).
    - Un index à 0 lecture, qui n'est pas primaire, porte la mention « jamais utilisé depuis le dernier redémarrage des statistiques ».
  - Dans les deux sous-onglets, un bouton « Copier le SQL » copie la définition.
- [ ] **Step 1 : tests :**
  - `Structure.test.tsx › clé étrangère → ouvre l'onglet cible`.
  - `Indexes.test.tsx › index inutilisé signalé`.
- [ ] **Step 2 à 4 :** comme la Task 7.
- [ ] **Step 5 : commit** `feat(console): structure et index des tables`.

### Task 9 : interface — éditeur SQL

**Files :**
- Create : `web/src/pages/explorer/SqlEditor.tsx`, `web/src/pages/explorer/Results.tsx`, `web/src/pages/explorer/history.ts`, et leurs tests
- Modify : `web/package.json` (`codemirror`, `@codemirror/lang-sql`)

**Interfaces :**
- Consumes : `POST …/query` et `GET …/catalog`.
- Produces :
  - **Éditeur :**
    - CodeMirror 6 en dialecte PostgreSQL, avec le thème sombre de la console, défini par les variables de `styles.css` ;
    - autocomplétion des mots-clés, des schémas, des tables et des colonnes, à partir de `catalog` ;
    - « Actualiser le schéma » relit le catalogue.
  - **Exécution :**
    - « Exécuter » ou ⌘/Ctrl+Entrée exécute tout le texte ;
    - avec une sélection, seule la sélection part, et le bouton dit « Exécuter la sélection ».
  - **Arrêt :** pendant l'exécution, le bouton devient « Arrêter », qui abandonne le `fetch` (`AbortController`) : le serveur annule alors la requête.
  - **Résultats :**
    - un onglet par instruction, avec la commande, le nombre de lignes et la durée totale ;
    - le tableau des lignes, en lecture seule, avec `NULL` distinct de la chaîne vide ;
    - « Copier en CSV » ;
    - « Résultat tronqué à 1 000 lignes » si `Truncated` vaut `true`.
  - **Erreur :**
    - le message, le détail et le conseil ;
    - la ligne fautive soulignée dans l'éditeur, avec le curseur placé à `Line:Column`.
  - **Historique :**
    - les 50 dernières requêtes exécutées, gardées par projet dans `localStorage`, chaque lecture et écriture dans un `try/catch` ;
    - chaque entrée affiche le début de la requête, la date et le résultat (succès ou erreur) ;
    - un clic recharge la requête dans l'éditeur ;
    - « Effacer l'historique » vide la liste.
  - **Brouillon :** le texte en cours est gardé par projet dans `localStorage`.
  - **Bandeau :** le rôle d'exécution est rappelé en haut, « Exécuté en tant que <projet> », avec une infobulle qui explique `SET ROLE`.
  - **Écriture :** aucune confirmation n'est demandée, comme dans tout éditeur SQL, mais une instruction qui commence par `DROP` ou `TRUNCATE` affiche « Action destructive » à côté du bouton.
- [ ] **Step 1 : tests :**
  - `SqlEditor.test.tsx › ⌘Entrée envoie le texte`.
  - `SqlEditor.test.tsx › sélection seule`.
  - `SqlEditor.test.tsx › Arrêter abandonne la requête`.
  - `SqlEditor.test.tsx › erreur : ligne soulignée et curseur placé`.
  - `history.test.ts › 50 entrées, plus récente d'abord, stockage indisponible sans erreur`.
  - `Results.test.tsx › un onglet par instruction, CSV, tronqué`.
  - `SqlEditor.test.tsx › catalogue lu une seule fois`.
- [ ] **Step 2 à 4 :** comme la Task 7, plus une vérification de taille : `npm run build` doit montrer que CodeMirror est chargé à la demande (`import()` sur la route `/sql`), pas dans le paquet principal.
- [ ] **Step 5 : commit** `feat(console): éditeur SQL`.

### Task 10 : vérification de bout en bout

**Files :**
- Create : `docs/verification-explorateur.md`

**Étapes, chacune avec son résultat attendu, déroulées sur la pile de développement** (`make dev-stack`, puis `basalith console`) :
1. **Schéma réel :** créer avec une app Prisma 7 (`deploy/e2e/prisma-app`, migrations sur `DIRECT_URL`). Les tables apparaissent, appartiennent au rôle du projet, et l'app lit les lignes modifiées dans la grille.
2. **Grande table :** une table de 200 000 lignes. La première page arrive en moins d'une seconde, avec le total approché.
3. **Noms inhabituels et types :** `bytea`, `jsonb`, tableaux, `NULL` et `''`. Modifier dans la grille puis relire en SQL donne des valeurs identiques.
4. **Éditeur :** `pg_sleep(600)`, puis « Arrêter » : la requête s'arrête en moins de 2 s. Ensuite, une erreur de syntaxe sur la ligne 3 est soulignée.
5. **Comptage des requêtes**, d'après la règle du porteur : compter les requêtes `/api/v1` sur 20 s, page des tables ouverte et sans action. On attend 0 requête de l'explorateur, et seulement celles déjà connues de la console. Faire de même avec l'éditeur ouvert.
6. **Sécurité :**
   - Depuis l'éditeur, `SELECT * FROM pg_authid` est refusé.
   - `\c` ne sert à rien.
   - Une requête vers une autre base, par `dblink` absent, ne passe pas.
   - Le journal de la console ne contient ni SQL ni valeurs.
- [ ] **Step 1 : écrire la liste**, puis **dérouler** et noter les durées et les écarts. Un écart bloquant devient un correctif dans la tâche concernée.
- [ ] **Step 2 : commit** `docs: liste de vérification de l'explorateur`.

## Reports vers les plans suivants

Constats de la revue finale, laissés de côté parce que bornés, à reprendre :

- Plan 3 (état du serveur) : `CONNECTION LIMIT` des rôles `basalith_x_<projet>`
  (aujourd'hui -1), pour qu'un onglet qui boucle ne puisse pas épuiser
  `max_connections`, partagé avec les projets.
- Plan 4 (mise à jour) : la commande de mise à jour génère
  `BASALITH_EXPLORER_PASSWORD` si elle manque ; sans elle, `backup run` ne
  sauvegarde que la base `basalith` et sort en erreur.
- Plan 4 : `TestRunModel_ContextCancelledDuringInstall` (`internal/tui`) échoue
  parfois sous charge (1 fois sur `go test ./...`, 0 sur 100 seul) :
  l'événement StepStarted arrive au modèle après l'annulation, et l'écran
  final montre « ○ Postgres 18 » au lieu de « annulé ». Même course en vrai
  sur un SIGTERM au début d'une étape.
- Un projet hostile peut retarder chaque amorçage d'environ 21 s (deux essais
  à 10 s de `lock_timeout`, puis la neutralisation).
- Une page de la grille coupée à 5 Mo laisse Postgres calculer et envoyer le
  reste des lignes, jetées par la console (jusqu'à environ 1 Go en local,
  borné à 10 s) : borner le `LIMIT` à `maxResultBytes / (colonnes × 16) + 1`
  ou annuler la requête à l'arrêt.
- Sur une table de plus de 51 colonnes, une clé primaire de texte longue peut
  être coupée : la ligne n'est alors plus modifiable (aucune mauvaise ligne
  n'est visée) ; garder 10 240 octets pour les colonnes de la clé.
- « Précédent » après une page coupée recule de `limit` : pages qui se
  recouvrent, sans perte.
- Tables nommées `.` ou `..` : ne s'ouvrent pas dans la grille.
