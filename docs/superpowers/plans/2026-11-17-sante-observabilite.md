# Santé façon observabilité : plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Rendre la page Santé d'une base dense (tuiles, courbes avec axes, tableau des requêtes complet) et ajouter côté serveur le taux de cache, le temps max et le temps min par requête.

**Architecture:** Le collecteur ajoute les blocs lus/trouvés aux écarts de pg_stat_statements et aux tranches `base_queries` ; la santé d'une base somme ces blocs sur la période et lit en direct max/min pour les requêtes affichées. Le front réorganise `pages/base/Health.tsx` selon la maquette, en réutilisant useHealth, NowCard, QueryList, ErrorList.

**Tech Stack:** Go (pgx, Postgres), React 19, Tailwind v4, Vitest + Testing Library.

**Spec:** `docs/superpowers/specs/2026-11-17-sante-observabilite-design.md`. Maquette : `docs/design/maquettes/sante-v1.html`.

## Global Constraints

- Aucun attribut `style=` dans le JSX (CSP) ; largeurs et hauteurs dynamiques par CSSOM, comme `ProgressBar`.
- Aucun trait coloré sur un élément actif : onglet ou tri actif = fond `bg-surface-3` et texte `text-t1`, jamais de bordure colorée.
- Survol d'une ligne de tableau visible : `Table` du système de design (`bg-surface-2`).
- Textes en français, sans tiret long.
- Schéma : `ALTER TABLE … ADD COLUMN IF NOT EXISTS … bigint NOT NULL DEFAULT 0`, dans le bloc existant de `internal/store/schema.sql` qui évite le verrou quand la colonne existe.
- JSON : `cacheHit` (nombre 0 à 1 ou null), `maxMs` et `minMs` (nombre ou null), `statsSince` (chaîne ISO ou null) au niveau de `queries`.
- `go test ./...`, `npm run lint`, `npm test`, `npm run build` passent à chaque tâche.

## Review Focus

- Tranches anciennes sans blocs (0 et 0) : `cacheHit` null, jamais NaN ni 0 %.
- Requête évincée de pg_stat_statements depuis : `maxMs`/`minMs` null, la ligne s'affiche avec « – ».
- Lecture max/min en échec (Postgres lent, droits) : la santé répond quand même, champs nuls, erreur journalisée.
- Filtre SQL sans résultat : message « Aucune requête ne correspond. », onglets et en-têtes restent.
- Base sans aucune donnée (historique court) : tuiles avec « – », pas de courbe vide qui casse la grille.

---

### Task 1: Blocs de cache dans la collecte et le stockage

**Files:**
- Modify: `internal/status/statements.go` (stmtsSQL, stmtVal, add, stmtDeltas, readStmts, closeTranche)
- Modify: `internal/store/health.go` (TopQuery, InsertStatements, PeriodQuery, periodQueriesSQL, PeriodQueries)
- Modify: `internal/store/schema.sql` (base_queries)
- Test: `internal/status/collector_test.go` ou un test d'écarts existant, `internal/store/health_test.go`

**Interfaces:**
- Produces: `stmtVal{Calls, ExecMs, Rows, BlksHit, BlksRead int64}` ; `store.TopQuery.BlksHit, BlksRead int64` ; `store.PeriodQuery.BlksHit, BlksRead int64` (sommes de la période).

- [ ] Test d'écarts : deux lectures où `shared_blks_hit` passe de 10 à 25 et `shared_blks_read` de 2 à 3 donnent l'écart `BlksHit: 15, BlksRead: 1` ; compteur de blocs en baisse = entrée recréée (écart = valeur actuelle), comme les autres compteurs.
- [ ] Test store : deux tranches d'une même requête (hit 100/read 0 et hit 50/read 50) donnent `PeriodQuery{BlksHit:150, BlksRead:50}` ; une tranche insérée sans blocs donne 0 et 0.
- [ ] Lancer, voir échouer. Implémenter : `s.shared_blks_hit, s.shared_blks_read` dans stmtsSQL, colonnes `blks_hit`, `blks_read` dans `base_queries`, sommes dans periodQueriesSQL.
- [ ] `go test ./internal/status/... ./internal/store/...` passe. Commit `feat(sante): relève les blocs de cache par requête`.

### Task 2: Taux de cache, max et min dans la santé d'une base

**Files:**
- Modify: `internal/status/service.go` (fonction qui construit `Health`, autour de `PeriodQueries(ctx, name, since, topPerTranche)`), son type de requête renvoyée
- Modify: `internal/api/health.go` (`queryBody`, conversion, corps `queries`)
- Modify: `web/src/api-types.ts` (`PeriodQuery`, `BaseHealth.queries`)
- Test: `internal/status/service_test.go`, `internal/api/health_test.go`

**Interfaces:**
- Consumes: `store.PeriodQuery.BlksHit/BlksRead` (Task 1).
- Produces: JSON `queries.items[].cacheHit|maxMs|minMs`, `queries.statsSince` ; TS `PeriodQuery.cacheHit: number | null; maxMs: number | null; minMs: number | null` et `BaseHealth.queries.statsSince: string | null`.

- [ ] Tests service : hit 150/read 50 donne `cacheHit` 0,75 ; 0/0 donne nil. Avec un faux `pgxQuerier` qui renvoie max/min pour un queryid : valeurs posées ; queryid absent : nil ; requête en échec : `Health` sans erreur, max/min nil, message journalisé avec le code d'étape `query_extremes`.
- [ ] Implémenter la lecture en direct (une seule requête pour les ids affichés), mêmes filtres que stmtsSQL :
  `SELECT d.datname::text, s.queryid, max(s.max_exec_time), min(s.min_exec_time) FROM pg_stat_statements(showtext := false) s JOIN pg_database d ON d.oid = s.dbid JOIN pg_roles r ON r.oid = s.userid WHERE s.queryid = ANY($1) AND d.datname = $2 AND NOT r.rolsuper GROUP BY 1, 2`
  et `statsSince` = `coalesce(stats_reset, pg_postmaster_start_time())` de `pg_stat_statements_info`. Délai borné (contexte de 2 s).
- [ ] Test API : les champs sortent avec ces noms, null compris.
- [ ] `go test ./...` passe. Commit `feat(sante): taux de cache, temps max et min par requête`.

### Task 3: En-tête de la page : verdict en une ligne, tuiles, « En ce moment »

**Files:**
- Modify: `web/src/pages/base/Health.tsx`, `web/src/pages/health/Verdict.tsx`, `web/src/pages/health/Causes.tsx` (remplacé par les tuiles), `web/src/pages/base/NowCard.tsx`
- Create: `web/src/pages/health/Tiles.tsx`
- Test: `web/src/pages/base/Health.test.tsx`, `web/src/pages/health/Verdict.test.tsx`, nouveau `web/src/pages/health/Tiles.test.tsx`

**Interfaces:**
- Consumes: `BaseHealth` (Task 2), `Sparkline`, données du serveur déjà chargées (cpuPercent, memPercent, diskPercent).
- Produces: `Tiles({ h, server, onGo }: { h: BaseHealth; server: …; onGo: (section: string) => void })`, ids de sections `temps`, `requetes-s`, `connexions`, `erreurs`, `serveur`.

- [ ] Tests : le verdict est une seule ligne (`role="status"`), sans grand titre `h2` ; cinq tuiles, boutons nommés par leur libellé ; la tuile de la cause `main` porte un point de son niveau et `data-cause="main"` ; un clic appelle le défilement vers la section ; valeurs absentes = « – ». « En ce moment » : rien en cours = une ligne avec « Rien en cours » ; une requête longue = la carte détaillée actuelle.
- [ ] Implémenter selon la maquette (grille de 5 colonnes, 2 sous 900 px, 1 sous 520 px).
- [ ] Vérifier lint, tests, build. Commit `feat(sante): verdict en une ligne et tuiles de mesures`.

### Task 4: Courbes avec axes

**Files:**
- Modify: `web/src/charts/LineChart.tsx` (axes optionnels), `web/src/pages/base/Health.tsx` (`Charts`)
- Test: `web/src/charts/LineChart.test.tsx`, `Health.test.tsx`

**Interfaces:**
- Produces: `LineChart` accepte `axes?: boolean` : 3 graduations de valeurs (0, milieu, max arrondi) avec unité, 4 repères d'heures tirés de `starts`. Sans `axes`, rendu inchangé.

- [ ] Tests : avec `axes`, le SVG contient 3 libellés de valeurs et 4 d'heures (format HH:MM local) ; sans, aucun.
- [ ] Grille de 4 cartes, 2 par rangée (1 sous 900 px) : temps de réponse (ms), requêtes par seconde, connexions (limite dans l'aparté), erreurs (barres par heure sur 24 h depuis `errors[].hourly` sommées). Chaque carte : titre, aparté, grande valeur.
- [ ] Vérifier, commit `feat(sante): courbes avec axes, deux par rangée`.

### Task 5: Tableau des requêtes

**Files:**
- Modify: `web/src/pages/health/QueryList.tsx`, `Health.tsx`
- Test: `web/src/pages/health/QueryList.test.tsx` (créer s'il n'existe pas), `Health.test.tsx`

**Interfaces:**
- Consumes: `PeriodQuery.cacheHit/maxMs/minMs`, `queries.statsSince` (Task 2).

- [ ] Tests : onglets `role="tab"` « Plus de temps » (tri temps total), « Plus fréquentes » (appels), « Plus lentes » (moyen), `aria-selected` sur l'actif ; clic sur un en-tête trie par cette colonne, second clic inverse, `aria-sort` posé ; filtre « Filtrer le SQL… » insensible à la casse ; aucun résultat : « Aucune requête ne correspond. » ; colonnes Max et Min titrées avec « depuis le JJ/MM » quand `statsSince` est connu ; cache en pourcentage entier, null = « – » ; clic sur une ligne ouvre le SQL complet comme avant ; pied « N autres requêtes ».
- [ ] Implémenter avec `Table`, `Th numeric`, `Td numeric` ; la part du temps garde sa barre (`ProgressBar`).
- [ ] Vérifier, commit `feat(sante): tableau des requêtes, onglets, filtre et tri`.

### Task 6: Tableau des erreurs et finitions

**Files:**
- Modify: `web/src/pages/health/ErrorList.tsx`, `Health.tsx`
- Test: `ErrorList` (test existant ou nouveau), `Health.test.tsx`

- [ ] Tests : tableau avec colonnes Message, Code, Nombre, Dernière, 24 h ; une ligne par groupe ; aucun groupe : « Aucune erreur sur 24 h. ».
- [ ] Copier la maquette dans `docs/design/maquettes/sante-v1.html`.
- [ ] Captures à 1440 et 700 px sur l'API simulée, comparées à la maquette ; aucune erreur de console.
- [ ] Vérifier, commit `feat(sante): tableau des erreurs`.
