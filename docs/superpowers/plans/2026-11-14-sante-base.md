# Santé d'une base et état du serveur — plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Une page « Santé » par base (verdict, en ce moment, causes classées, courbes, requêtes et erreurs de la période) qui remplace Activité, Erreurs et Requêtes lentes, et un « État du serveur » refait sur la même logique.

**Architecture:** Le collecteur (`basalith-collector.service`) relève en plus, chaque minute, les écarts de `pg_stat_statements` par base et garde les 20 requêtes les plus coûteuses par tranche de 5 min ; la lecture des journaux alimente aussi une table d'erreurs par heure. Côté console, un juge pur `status.JudgeBase` apprécie une base à partir de signaux lus par `status.Service` (fenêtre de 15 min, référence des 7 jours, erreurs, verrous en ce moment, raisons du serveur) et des données de l'API (connexions, sauvegardes) ; l'API sert la santé d'une base, l'instant présent (cache 2 s) et les requêtes/erreurs de la période ; la page ne fait qu'afficher.

**Tech Stack:** Go 1.x, pgx v5, Postgres 18.6 (`pg_stat_statements`), testify, testcontainers via `internal/testenv` ; React 19, react-router 7.18.5, vitest 3 + Testing Library (jsdom), lucide-react 1.65.0, `@lezer/highlight` + `@codemirror/lang-sql` (déjà là).

**Spec:** `docs/superpowers/specs/2026-11-14-sante-base-design.md` (§ 6.3, 6.4, 6.5, 6.7 surtout). Maquette : `docs/design/maquettes/sante.html` (rendu ; ses données sont inventées). Règles visuelles : `docs/superpowers/specs/2026-11-14-systeme-design-design.md`.

## Global Constraints

- Textes de l'interface en français ; heures à l'heure du navigateur (« 14 h 20 »), jamais formatées côté Go.
- Système de design : tailles de texte 22, 16, 14, 13, 12, et 11 seulement pour les étiquettes en capitales espacées ; hors `:root`, aucune couleur, ombre ni arrondi en dur (`web/src/styles.test.tsx` le vérifie sur toutes les sections) ; un seul `.btn.primary` par zone ; ni dégradé ni flou ; aucune ressource externe ; pastilles `.pill` `ok` `warn` `err` (+ `mute`, nouvelle, en jetons).
- Ni secret ni texte de requête dans un journal ou une URL : on ne journalise qu'un code d'étape et le SQLSTATE (`statusFail`, `cause`) ; le SQL complet n'est passé à aucune route ni à `navigate`. Pas de bouton « Ouvrir dans SQL » ni « Arrêter » (actions hors chantier, § 3).
- La console n'est jamais exposée : aucune règle d'écoute ou d'accès ne change ; les nouvelles routes sont sous `/api/v1/status/…`, derrière la session, et n'existent pas sans service d'état (404 `bad_request`, « Mesures indisponibles »).
- Aucune donnée privée du porteur (nom, e-mail, domaine, IP, hébergeur) dans un fichier, un test ou une capture ; exemples : `db.exemple.fr`, bases `app`, `verif10`.
- Seuils (constantes nommées dans `internal/status/basejudge.go`) : `slowFactor = 3`, `alertFactor = 10`, `slowFloorMs = 50`, `minWindowCalls = 100`, `speedWindow = 15 * time.Minute`, `minHistory = 24 * time.Hour`, `minWindows = 20`, `mainShare = 0.5`, `lockAttentionAfter = 10 * time.Second` ; instant présent : `runningAfter = time.Second`, `nowCacheTTL = 2 * time.Second` ; top `topPerTranche = 20`, tranche `trancheLen = 5 * time.Minute` ; référence en cache `baselineTTL = 10 * time.Minute`. Règles reprises telles quelles : `alertRatio = 0.8`, `backupMaxAge = 26 * time.Hour`.
- Résolution des courbes de Santé : 1 min pour 1 h, 5 min pour 24 h, 1 h pour 7 j. Rétention 7 jours pour toutes les nouvelles tables, purge horaire existante.
- Coût en production, à tenir et à vérifier (tâche 8) :
  - Collecteur, par minute : +1 lecture `pg_stat_statements(false)` (sans texte, ≤ `pg_stat_statements.max` lignes, 5 000 par défaut, en mémoire partagée) et +N lignes `base_time` (N = nombre de bases) en une transaction. Toutes les 5 min : +1 lecture du texte des ≤ 20 × N `queryid` retenus et +≤ 20 × N lignes `base_queries`. Erreurs : un `upsert` par groupe distinct lu dans la passe. Volume : ~10 000 × N lignes `base_time` et ≤ ~40 000 × N lignes `base_queries` par semaine.
  - Console : Santé, une lecture sondée par onglet visible et par minute (requêtes indexées) ; « En ce moment », une route toutes les 5 s par onglet visible, mais au plus **une** lecture de `pg_stat_activity` toutes les 2 s pour tout le serveur (cache partagé), `pg_blocking_pids` seulement sur les sessions en attente de verrou ; rien quand aucun onglet n'est visible. Liste des projets (sondée à 15 s) : +1 somme des 15 dernières minutes de `base_time` pour toutes les bases, la référence des 7 jours en cache 10 min, l'instant présent via le même cache.
- Commits : messages en français au format du dépôt (`feat(status): …`), terminés par `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Tests verts à chaque tâche : `make test-short` (unitaires), `make test` (`go test -race ./...`, avec les tests d'intégration `testenv.StartStack`, qui demandent Docker), `make lint`, `cd web && npx vitest run && npx eslint . && npx tsc -b`, puis `make build` en fin de tâche web.

## Review Focus

- **`queryid` hors de la précision des nombres JS** (int64 jusqu'à ±9,2 × 10¹⁸) : il doit voyager en chaîne, sinon deux requêtes se confondent et le clic ouvre la mauvaise. Test : tâche 6, `TestHealth_QueryIDIsString`.
- **Remise à zéro de `pg_stat_statements` ou redémarrage de Postgres entre deux passes, et premier passage après un redémarrage du collecteur** : aucune ligne pour cette minute, jamais un pic ni une valeur négative ; la passe suivante repart normalement. Tests : tâche 2, `TestCollector_ResetGivesEmptyTranche`, `TestCollector_FirstPassWritesNothing`.
- **Base au repos ou jeune** : une base qui passe de 1 à 40 ms sur 99 appels, ou née il y a 23 h, ne « rame » jamais. Tests : tâche 5, `TestJudgeBase_FloorAndMinCalls`, `TestJudgeBase_HistoryShort`.
- **Plusieurs onglets ouverts, ou onglet caché** : une seule lecture de `pg_stat_activity` par 2 s pour tous, aucune requête `/now` quand l'onglet est caché. Tests : tâche 4, `TestServiceNow_SharedCache` ; tâche 7, `NowCard` « onglet caché : aucune lecture ».
- **Texte d'une requête bloquée qui contient une valeur sensible** (`… WHERE password = 'x'`) : il s'affiche coupé à 2 000 octets, n'apparaît dans aucun journal même quand la lecture échoue, et dans aucune URL. Tests : tâche 4, `TestReadNow_TruncatesQuery` ; tâche 6, `TestNow_FailureLogsNoText`.

---

### Task 1: Magasin — tables et écritures

**Files:**
- Modify: `internal/store/schema.sql` (trois tables, `CREATE TABLE IF NOT EXISTS`, sans `ALTER`)
- Create: `internal/store/health.go` (types et écritures ; les lectures de la tâche 3 y viennent aussi)
- Modify: `internal/store/metrics.go` (`SaveIngest` alimente la table horaire dans la même transaction ; `Purge` purge les trois tables)
- Test: `internal/store/health_test.go` (intégration : `openStore` de `store_test.go`, donc `testenv.StartStack`, Docker)

**Interfaces:**
- Produces (schéma) :
  - `base_time (project text, at timestamptz, calls bigint, exec_ms double precision, partial boolean, PRIMARY KEY (project, at))` + index `(at)`.
  - `base_queries (project text, start timestamptz, queryid bigint, query text, calls bigint, exec_ms double precision, rows bigint, PRIMARY KEY (project, start, queryid))` + index `(start)`.
  - `log_errors_hourly (hour timestamptz, database text, source text, sqlstate text, message text, count integer, first_at timestamptz, last_at timestamptz, PRIMARY KEY (hour, database, source, sqlstate, message))` + index `(database, hour)`.
- Produces (Go) :
  ```go
  type BaseTime struct { At time.Time; Project string; Calls int64; ExecMs float64; Partial bool }
  type TopQuery struct { Start time.Time; Project string; QueryID int64; Query string; Calls int64; ExecMs float64; Rows int64 }
  func (s *Store) InsertStatements(ctx context.Context, times []BaseTime, top []TopQuery) error
  ```
  `SaveIngest` et `Purge` gardent leur signature.

- [ ] **Step 1: Write the failing tests** (`health_test.go`, `t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)`) :
  - `TestInsertStatements_RoundTrip` : `BaseTime{t0, "app", 120, 600, true}` et `TopQuery{t0, "app", -9223372036854775807, "SELECT 1", 5, 12.5, 5}` relus par SQL direct (`st.pool`) à l'identique.
  - `TestInsertStatements_Idempotent` : le même `BaseTime` deux fois → pas d'erreur, une ligne (`ON CONFLICT DO NOTHING`), idem `TopQuery`.
  - `TestInsertStatements_StripsNUL` : `Query: "SELECT\x00 1"` → `"SELECT 1"` relu (`noNUL`).
  - `TestSaveIngest_HourlyAggregate` : trois erreurs `{postgres, 40P01, "deadlock detected", database "app"}` à 10:05, 10:20, 11:01 → lignes `(10:00, count 2, first 10:05, last 10:20)` et `(11:00, 1)` ; un second `SaveIngest` avec la même à 10:40 → `(10:00, 3, 10:05, 10:40)`.
  - `TestPurge_KeepsHourlyBeyondMaxErrors` : `Purge(t0, maxErrors: 1)` après 5 erreurs à t0+1h : `log_errors` en garde 1, `log_errors_hourly` garde son `count` 5.
  - `TestPurge_HealthTables` : des lignes à `t0-1min` et `t0+1min` dans les trois tables ; `Purge(t0, …)` ne garde que celles d'après.
- [ ] **Step 2: Run** `go test ./internal/store/ -run 'TestInsertStatements|TestSaveIngest_Hourly|TestPurge_' -v` — Expected: FAIL (`InsertStatements` indéfini, tables absentes).
- [ ] **Step 3: Implement** le schéma, `InsertStatements` (un `pgx.Batch` dans une transaction, `drainBatch`), dans `SaveIngest` l'agrégat par `(date_trunc('hour', at), database, source, sqlstate, message)` calculé en Go puis `INSERT … ON CONFLICT DO UPDATE SET count = count + EXCLUDED.count, first_at = least(…), last_at = greatest(…)`, et dans `Purge` trois `DELETE … WHERE at|start|hour < $1` (la limite `maxErrors` ne touche que `log_errors`).
- [ ] **Step 4: Run** `go test ./internal/store/ -v` — Expected: PASS (anciens tests compris).
- [ ] **Step 5: Commit** `feat(store): tables du temps par base, des requêtes par tranche et des erreurs par heure`

### Task 2: Collecteur — écarts de `pg_stat_statements`

**Files:**
- Create: `internal/status/statements.go` (lecture, écarts, top 20)
- Modify: `internal/status/collector.go` (état entre passes, appel dans `pass`, `CollectorStore` gagne `InsertStatements`)
- Test: `internal/status/statements_test.go` (unitaire), `internal/status/collector_test.go` (`fakePG`, `fakeStore`, intégration `TestCollector_StatementsIntegration` avec `testenv.StartStack`)

**Interfaces:**
- Consumes: `store.BaseTime`, `store.TopQuery`, `(*store.Store).InsertStatements` (tâche 1) ; `truncUTF8`, `maxQueryBytes` (`slow.go`).
- Produces :
  ```go
  type stmtKey struct { DB string; UserID uint32; QueryID int64; TopLevel bool }
  type stmtVal struct { Calls int64; ExecMs float64; Rows int64 }
  type queryKey struct { DB string; QueryID int64 }
  // Écarts entre deux lectures, sommés par (base, queryid), tous rôles confondus.
  // Entrée absente avant, ou compteurs en baisse : recréée, l'écart est sa valeur actuelle.
  // Entrée disparue (évincée) : ignorée.
  func stmtDeltas(prev, cur map[stmtKey]stmtVal) map[queryKey]stmtVal
  // Les n requêtes de chaque base au plus grand ExecMs (puis QueryID croissant).
  func topQueries(acc map[queryKey]stmtVal, n int) map[string][]queryKey
  ```
  `CollectorStore` : `InsertStatements(ctx, []store.BaseTime, []store.TopQuery) error`.
- SQL (constantes de `statements.go`) :
  - `stmtsSQL` : `SELECT d.datname::text, s.userid, s.queryid, s.toplevel, s.calls, s.total_exec_time, s.rows FROM pg_stat_statements(showtext := false) s JOIN pg_database d … JOIN pg_roles r … WHERE shobj_description(d.oid, 'pg_database') = 'basalith:project' AND NOT r.rolsuper` (mêmes filtres que `callsSQL`).
  - `resetSQL` : `SELECT coalesce(stats_reset::text, '') || '|' || pg_postmaster_start_time()::text FROM pg_stat_statements_info` — une marque qui change à chaque remise à zéro ou redémarrage.
  - `textSQL` : `SELECT d.datname::text, s.queryid, left(s.query, 2000) FROM pg_stat_statements s JOIN pg_database d … WHERE s.queryid = ANY($1) AND <mêmes filtres>`, coupé ensuite par `truncUTF8`.

Règles de la passe (après `evicted`, qui donne `partial := s.StatementsEvicted > 0`) :
- lecture échouée (`stmtsSQL` ou `resetSQL`) : `c.fail("statements", err)`, rien d'écrit, état conservé ;
- première lecture, ou marque de remise à zéro changée : on mémorise l'état, on vide l'accumulateur de la tranche, **aucune ligne** ;
- sinon : une `BaseTime{At: now, Calls, ExecMs, Partial: partial}` par base des projets (`projects`, 0 sans appel) et par base présente dans les écarts ; l'écart s'ajoute à la tranche `date_bin(5 min)` de l'instant du relevé précédent ; quand la tranche de `now` diffère de la tranche en cours, on lit `textSQL` pour ses `topQueries(acc, 20)` et on écrit les `TopQuery` (`Start` = début de la tranche, `Query` vide si le texte a disparu) ;
- `InsertStatements` en échec : `c.fail("statements_save", err)`, la passe continue (le relevé principal est déjà écrit).

- [ ] **Step 1: Write the failing tests.**
  - `statements_test.go` :
    ```go
    func TestStmtDeltas(t *testing.T) {
        k1 := stmtKey{"a", 10, 1, true}; k2 := stmtKey{"a", 10, 2, true}
        got := stmtDeltas(map[stmtKey]stmtVal{k1: {10, 100, 5}}, map[stmtKey]stmtVal{k1: {15, 160, 7}, k2: {3, 30, 1}})
        require.Equal(t, map[queryKey]stmtVal{{"a", 1}: {5, 60, 2}, {"a", 2}: {3, 30, 1}}, got)
    }
    ```
    `TestStmtDeltas_Recreated` (cur `{2, 8, 1}` < prev `{10, 100, 5}` → `{2, 8, 1}`), `TestStmtDeltas_Disappeared` (absente de cur → absente du résultat), `TestStmtDeltas_SumsRoles` (userid 10 et 11, même queryid → sommés), `TestTopQueries` (25 requêtes sur « a », 3 sur « b » → 20 et 3, triées par ExecMs décroissant, égalité départagée par QueryID croissant).
  - `collector_test.go` : `fakePG` gagne `stmts map[stmtKey]stmtVal`, `resetMark string`, `texts map[int64]string`, reconnus **avant** les cas existants par `showtext`, `stats_reset` et `ANY($1)` ; `fakeStore` enregistre `times [][]store.BaseTime` et `top [][]store.TopQuery`.
    - `TestCollector_FirstPassWritesNothing` : une passe → aucun `BaseTime`.
    - `TestCollector_BaseTimeRows` : passes à 10:00 et 10:01, « a » passe de `{10, 100}` à `{40, 1300}` → `BaseTime{10:01, "a", 30, 1200, false}` et `{10:01, "b", 0, 0, false}`.
    - `TestCollector_ResetGivesEmptyTranche` : la marque change à la 3ᵉ passe → aucune ligne à cette passe, des lignes normales à la 4ᵉ.
    - `TestCollector_PartialOnDealloc` : `dealloc` de 5 à 7 → `Partial: true`.
    - `TestCollector_TopQueriesAtTrancheEnd` : passes de 10:00 à 10:05 → après la passe de 10:05, `TopQuery` de `Start` 10:00 avec `Calls` = somme des cinq écarts et `Query` lu par `textSQL` ; rien avant.
    - `TestCollector_StatementsFailureKeepsState` : lecture en échec à 10:01 → aucune ligne ; à 10:02 l'écart est calculé depuis l'état de 10:00.
    - `TestCollector_StatementsIntegration` (Docker) : base `projet_app` marquée `COMMENT ON DATABASE … IS 'basalith:project'`, rôle `app` non superuser ; passe, 50 `SELECT 1` en `app`, passe → une `BaseTime` « projet_app » avec `Calls >= 50` dans la table (`st` réel).
- [ ] **Step 2: Run** `go test ./internal/status/ -run 'TestStmt|TestTopQueries|TestCollector_' -v` — Expected: FAIL (fonctions indéfinies) ; les anciens `TestCollector_*` doivent rester verts une fois le fake mis à jour.
- [ ] **Step 3: Implement** `stmtDeltas`, `topQueries`, la lecture et l'état (`stmts map[stmtKey]stmtVal`, `stmtsAt time.Time`, `resetMark string`, `tranche time.Time`, `acc map[queryKey]stmtVal`, `haveStmts bool`) et leur appel dans `pass`, après `evicted` et `projects`.
- [ ] **Step 4: Run** `go test -race ./internal/status/ -v` — Expected: PASS ; le journal de test ne contient aucun texte de requête.
- [ ] **Step 5: Commit** `feat(status): temps d'exécution par base et requêtes par tranche dans le collecteur`

### Task 3: Magasin — lectures de santé

**Files:**
- Modify: `internal/store/health.go`
- Test: `internal/store/health_test.go` (intégration, Docker)

**Interfaces:**
- Consumes: tables de la tâche 1 ; `metrics_project` (connexions, appels/s).
- Produces :
  ```go
  type BaseWindow struct { Calls int64; ExecMs float64; Partial bool; Last time.Time }
  // Sommes par base des lignes base_time d'at >= since.
  func (s *Store) BaseWindows(ctx context.Context, since time.Time) (map[string]BaseWindow, error)

  type Baseline struct { MedianMs float64; Windows int; FirstAt time.Time }
  // Par base : fenêtres de 15 min (date_bin) dans [since, until), temps moyen = Σexec ÷ Σcalls,
  // seules celles d'au moins minCalls appels ; médiane (percentile_cont 0.5). FirstAt :
  // premier relevé de la base dans base_time, toute la table.
  func (s *Store) BaseBaselines(ctx context.Context, since, until time.Time, minCalls int64) (map[string]Baseline, error)

  // Lignes d'une base depuis since, at croissant.
  func (s *Store) BaseMinutes(ctx context.Context, project string, since time.Time) ([]BaseTime, error)

  type BasePoint struct { Start time.Time; Calls int64; ExecMs float64; Partial bool; QueriesPerSec, Connections *float64 }
  // Tranches date_bin(bucket) depuis since : base_time sommé, metrics_project moyenné ;
  // une tranche n'existe que si l'une des deux tables y a une ligne.
  func (s *Store) BaseSeries(ctx context.Context, project string, since time.Time, bucket time.Duration) ([]BasePoint, error)

  type PeriodQuery struct { Project string; QueryID int64; Query string; Calls int64; ExecMs float64; Rows int64 }
  // base_queries de start >= since sommées par (project, queryid), texte le plus récent non vide,
  // ExecMs décroissant ; project "" : toutes les bases.
  func (s *Store) PeriodQueries(ctx context.Context, project string, since time.Time, limit int) ([]PeriodQuery, error)

  type ErrorSummary struct { Database, Source, SQLState, Message string; Count int; First, Last time.Time; Hourly [24]int }
  // log_errors_hourly d'hour >= since tronqué à l'heure, regroupé par (database, source, sqlstate, message),
  // Count décroissant puis Last décroissant ; Hourly[23] = heure de now, Hourly[0] = 23 h avant ;
  // database "" : toutes les bases.
  func (s *Store) ErrorSummaries(ctx context.Context, database string, since, now time.Time, limit int) ([]ErrorSummary, error)
  ```

- [ ] **Step 1: Write the failing tests** :
  - `TestBaseWindows` : lignes « app » à now-20m `{100, 1000}`, now-10m `{100, 2000, partial}`, now-1m `{50, 500}` → `BaseWindows(now-15m)["app"] == {150, 2500, true, now-1m}`.
  - `TestBaseBaselines` : 30 fenêtres de 15 min à partir de `t0`, une ligne de 100 appels chacune, `ExecMs` = 100, 200, 300 en boucle (temps moyens 1, 2, 3 ms), plus une fenêtre de 99 appels à 900 ms → `{MedianMs: 2, Windows: 30, FirstAt: t0}` ; une ligne dans `[until, …)` ne compte pas.
  - `TestBaseMinutes` : ordre croissant, `since` exclut les plus anciennes, autre base exclue.
  - `TestBaseSeries` : six lignes d'une minute (10:00–10:05) et `metrics_project` aux mêmes minutes, `bucket` 5 min → deux points (10:00 : somme de cinq lignes, `Connections` moyenne ; 10:05 : une ligne) ; une minute avec `metrics_project` seul → `Calls 0`.
  - `TestPeriodQueries` : même `queryid` dans deux tranches → sommé, texte de la plus récente ; `limit` respecté ; `project ""` rend aussi l'autre base avec `Project` rempli.
  - `TestErrorSummaries` : heures à now-30h, now-23h, now-1h, now → `since = now-24h` exclut now-30h ; `Hourly[0]` = compte de now-23h, `Hourly[23]` = compte de now ; filtre `database` ; tri par `Count`.
- [ ] **Step 2: Run** `go test ./internal/store/ -run 'TestBase|TestPeriodQueries|TestErrorSummaries' -v` — Expected: FAIL (méthodes indéfinies).
- [ ] **Step 3: Implement** les six lectures (requêtes indexées sur `(project, at)`, `(at)`, `(start)`, `(database, hour)` ; `BaseBaselines` en une requête pour toutes les bases).
- [ ] **Step 4: Run** `go test ./internal/store/ -v` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(store): lectures de la santé d'une base`

### Task 4: Instant présent

**Files:**
- Create: `internal/status/now.go`
- Modify: `internal/status/service.go` (cache partagé)
- Test: `internal/status/now_test.go` (unitaire, faux `pgxQuerier`), `internal/status/now_integration_test.go` (`testenv.StartStack`, Docker)

**Interfaces:**
- Produces :
  ```go
  type Session struct {
      Pid int32 `json:"pid"`; User string `json:"user"`; Application string `json:"application"`
      State string `json:"state"`; Seconds float64 `json:"seconds"` /* depuis query_start */
      StateSeconds float64 `json:"stateSeconds"`; Query string `json:"query"` /* coupé à 2000 octets */
  }
  type BlockedPair struct { Waiting Session `json:"waiting"`; Blocker Session `json:"blocker"`; WaitSeconds float64 `json:"waitSeconds"` }
  type Now struct { Running []Session `json:"running"`; Blocked []BlockedPair `json:"blocked"`; ReadAt time.Time `json:"readAt"` }
  // Toutes les bases de projet en deux requêtes : la liste des bases marquées, puis
  // pg_stat_activity (client backend, base marquée, pid <> pg_backend_pid()), avec
  // pg_blocking_pids seulement quand wait_event_type = 'Lock'. Running : actives depuis
  // plus de runningAfter, sans celles qui attendent un verrou. Blocked : une paire par
  // (attente, bloqueur) ; bloqueur hors des bases lues : Session{Pid} seul.
  // WaitSeconds = durée de la requête en attente.
  func ReadNow(ctx context.Context, q pgxQuerier, now time.Time) (map[string]Now, error)
  // Cache de nowCacheTTL partagé par tous les appelants (un seul ReadNow à la fois,
  // les autres attendent son résultat) ; une erreur n'est pas gardée.
  // found : database est une base de projet.
  func (s *Service) Now(ctx context.Context, database string) (n Now, found bool, err error)
  ```
  Une base sans session : `found` vrai, `Now{Running: [], Blocked: []}`.

- [ ] **Step 1: Write the failing tests** :
  - `TestReadNow_Integration` : base `projet_app` marquée, table `t(id int primary key)` ; session A `BEGIN; UPDATE t SET id = id WHERE id = 1;` puis inactive ; session B `UPDATE t …` bloquée (goroutine) ; session C `SELECT pg_sleep(3)` ; une session sur une base non marquée qui dort aussi. `require.Eventually` : `Blocked[0].Waiting.Pid` = pid de B, `Blocker.Pid` = pid de A, `Blocker.State == "idle in transaction"` ; `Running` contient C et pas B ; la base non marquée est absente ; la session du lecteur est absente.
  - `TestReadNow_TruncatesQuery` (faux querier) : une requête de 3 000 octets → `len(Query) == 2000` et UTF-8 valide.
  - `TestServiceNow_SharedCache` : querier compteur, horloge `s.now` réglable ; deux appels à 0 s et 1,9 s → 2 requêtes SQL (une lecture) ; à 2,1 s → 4 ; 10 goroutines simultanées → une seule lecture.
  - `TestServiceNow_ErrorNotCached` : premier `ReadNow` en échec → erreur ; l'appel suivant relit.
  - `TestServiceNow_NotProject` : `found == false` pour une base absente de la liste marquée.
- [ ] **Step 2: Run** `go test ./internal/status/ -run 'TestReadNow|TestServiceNow' -v` — Expected: FAIL.
- [ ] **Step 3: Implement** `ReadNow` et `Service.Now` (champ `nowMu sync.Mutex`, `nowAt time.Time`, `nowBy map[string]Now`).
- [ ] **Step 4: Run** `go test -race ./internal/status/ -v` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(status): requêtes en cours et verrous, en cache 2 s`

### Task 5: Juge d'une base et service

**Files:**
- Create: `internal/status/basejudge.go`
- Modify: `internal/status/service.go` (`ServiceStore` gagne les lectures de la tâche 3 ; nouvelles méthodes)
- Test: `internal/status/basejudge_test.go`, `internal/status/service_test.go`
- Move: le tableau de `TestProjectStatus` (`internal/api/projects_test.go`) devient `TestJudgeBase_TodayRules`

**Interfaces:**
- Consumes: `Judge`, `Reason`, `Level`, `rank` (`verdict.go`) ; tâche 3 ; `Service.Now` (tâche 4).
- Produces :
  ```go
  type BaseSignals struct {
      Window store.BaseWindow; Baseline store.Baseline; HaveBaseline bool
      Since *time.Time        // début du ralentissement (Slowdown), nil s'il ne rame pas
      TopShare *float64; TopQuery string // requête la plus lourde depuis Since
      Errors int; TopError string        // erreurs Postgres de la base, dernière heure
      LocksKnown bool; Blocked, BlockedOver10s int
      SampledAt *time.Time               // Window.Last
  }
  type ServerLoad struct { CPU, Mem, Disk *float64 }
  type ServerSignals struct { Reasons []Reason /* codes cpu, memory, disk de Judge */; Load ServerLoad; PoolerWaiting int }
  type BaseInput struct {
      BaseSignals; Server ServerSignals; Now time.Time
      Connections, MaxConnections int
      BackupsEnabled, BackupsUnreadable bool; LastBackup, FirstSeen *time.Time
  }
  type Slow struct { Since time.Time `json:"since"`; MeanMs float64 `json:"meanMs"`; BaselineMs float64 `json:"baselineMs"` }
  type Cause struct {
      Code string `json:"code"` /* slow, locks, connections, errors, server, backup */
      Level Level `json:"level"`; Title string `json:"title"`; Evidence string `json:"evidence"`
      Main bool `json:"main"`; Query string `json:"query,omitempty"`; Share *float64 `json:"share,omitempty"`
  }
  type BaseVerdict struct {
      Level Level; Slow *Slow; HistoryShort bool
      Causes []Cause // classées
      Likely string  // « Cause la plus probable : … », "" si ok
      Reason string  // une ligne pour la liste des projets, "" si ok
  }
  func JudgeBase(in BaseInput) BaseVerdict
  // Remonte les minutes depuis la plus récente : une minute avec appels et un temps moyen
  // > max(slowFactor × baselineMs, slowFloorMs) prolonge la suite ; une minute sans appel
  // est sautée ; une minute avec appels sous le seuil, ou un trou de plus de 90 s entre
  // deux lignes, arrête. ok faux si la plus récente minute avec appels est sous le seuil.
  // since = At de la dernière minute retenue moins une minute (début de sa tranche).
  func Slowdown(minutes []store.BaseTime, baselineMs float64) (since time.Time, ok bool)

  // Signaux de chaque base nommée et part serveur. Référence en cache baselineTTL ;
  // BaseMinutes (24 h) et PeriodQueries (depuis Since) lus seulement pour les bases
  // dont la fenêtre de 15 min enfreint la règle de vitesse ; l'instant présent en échec
  // laisse LocksKnown faux.
  func (s *Service) BaseSignals(ctx context.Context, names []string) (map[string]BaseSignals, ServerSignals, error)

  type QueryShare struct { store.PeriodQuery; MeanMs float64; Share *float64 /* ÷ temps total de sa base sur la période ; nil si 0 */ }
  type Health struct {
      Series []store.BasePoint
      Queries []QueryShare; Others *float64 /* 1 - Σ parts, nil si total 0 */; Partial bool
      Errors []store.ErrorSummary; Recent []store.LogError // 100 dernières de la base
  }
  func (s *Service) BaseHealth(ctx context.Context, name string, rng, bucket time.Duration) (Health, error)
  // Requêtes (20) et erreurs (50) de tout le serveur sur la période, avec le nom de la base.
  func (s *Service) Period(ctx context.Context, rng time.Duration) ([]QueryShare, []store.ErrorSummary, error)
  ```

Règles de `JudgeBase` (spec § 6.3 et 6.7) :
- vitesse jugée seulement si `HaveBaseline`, `Now − FirstAt ≥ minHistory` et `Windows ≥ minWindows` ; sinon `HistoryShort` et la cause `slow` dit « Historique trop court pour juger la vitesse. » au niveau ok ;
- fenêtre : `Calls ≥ minWindowCalls`, moyenne `ExecMs/Calls` > `slowFactor × MedianMs` et > `slowFloorMs` → attention ; > `alertFactor × MedianMs` → alerte ; `Slow{Since, MeanMs, BaselineMs}` (sans `Since` connu, `Since = Now`) ;
- connexions `≥ alertRatio × MaxConnections` → alerte ; sauvegardes illisibles ou en retard (règles et textes de `projectStatus`) → attention, cause `backup` montrée seulement hors ok ; `Errors ≥ 1` → attention ; `BlockedOver10s ≥ 1` → attention ; raisons serveur → cause `server` au niveau le plus haut des raisons ;
- niveau de la base = le plus haut des causes ; classement : alerte, puis attention, puis ok ; à niveau égal l'ordre `slow, locks, connections, errors, server, backup` ; quand la base rame et `TopShare > mainShare`, `slow` passe première ; `Causes[0].Main = Causes[0].Level != ok`.

Textes (copie fixée) :
- titres : « Requêtes lentes », « Verrous », « Connexions », « Erreurs », « Serveur », « Sauvegardes » ;
- `slow` : ok « Temps moyen {X} sur 15 min, {B} d'habitude. » ; rame « Temps moyen {X} au lieu de {B}. » suivi, si `TopShare` est connu, de « Une seule requête prend {p} % du temps. » (avec `Query` et `Share`) ;
- `locks` : « Aucune requête n'attend un verrou. » / « {n} requête(s) bloquée(s) par un verrou, la plus ancienne depuis {s} s. » / inconnu « Lecture impossible. » ;
- `connections` : « {c} sur {max}, aucun client en attente au pooler. » / « …, {w} clients en attente au pooler. » ;
- `errors` : « Aucune sur l'heure écoulée. » / « {n} sur l'heure écoulée, surtout « {msg} ». » ;
- `server` : ok « CPU {a} %, mémoire {b} %, disque {c} %. » (valeurs absentes omises) ; sinon les messages des raisons ;
- `Likely` : main `slow` → « une requête qui prend {p} % du temps de la base. » ; sinon l'`Evidence` de `Causes[0]` ;
- `Reason` : rame → « Elle rame depuis {durée} : {X} au lieu de {B}. » (durée « 25 min » / « 3 h ») ; sinon les textes d'aujourd'hui (`"%d connexions sur %d : la base approche de la limite."`, « Sauvegardes illisibles. », « Pas de sauvegarde depuis plus de 26 h. », « 1 erreur Postgres dans la dernière heure. », `"%d erreurs Postgres dans la dernière heure."`), et pour les autres causes leur `Evidence`.
- Durées `{X}` `{B}` : « 4 ms », « 310 ms », « 1,2 s » (une décimale à partir d'1 s, virgule).

- [ ] **Step 1: Write the failing tests** (`basejudge_test.go`, base `now := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)`, `hist := store.Baseline{MedianMs: 40, Windows: 600, FirstAt: now.Add(-72 * time.Hour)}`) :
  - `TestJudgeBase_Rame` : `Window{Calls: 300, ExecMs: 300 * 310}`, `hist` → `Level == LevelAttention`, `Slow.MeanMs == 310`, `Causes[0].Code == "slow"` ; avec `MedianMs: 4` → `LevelAlerte`.
  - `TestJudgeBase_FloorAndMinCalls` : moyenne 40 ms contre référence 4 ms (10×) → ok ; 99 appels à 500 ms → ok.
  - `TestJudgeBase_HistoryShort` : `FirstAt: now - 23h` → `Slow == nil`, `HistoryShort`, évidence « Historique trop court pour juger la vitesse. » ; `Windows: 19` → idem.
  - `TestSlowdown` : lignes d'`At` 14:17 (5 ms), 14:18 (300), 14:19 (0 appel), 14:20 (310), 14:21 (320) avec référence 4 → `since == 14:17` (début de la tranche de 14:18) ; sans la ligne de 14:19 et avec un trou de 14:18 à 14:20 → `since == 14:19` ; dernière ligne sous le seuil → `ok == false`.
  - `TestJudgeBase_Ranking` : connexions alerte, erreurs attention, rame attention sans requête dominante → codes `connections, slow, errors, locks, server` ; à égalité tout ok → `slow, locks, connections, errors, server`.
  - `TestJudgeBase_MainQuery` : rame, `TopShare 0.82`, connexions alerte → `Causes[0].Code == "slow"`, `Main`, `Share == 0.82`, `Likely == "une requête qui prend 82 % du temps de la base."`.
  - `TestJudgeBase_ServerRaisesLevel` : `Server.Reasons = [{disk, alerte, "Disque rempli à 92 % …"}]` → `Level == LevelAlerte`, cause `server` alerte avec ce message.
  - `TestJudgeBase_Locks` : `BlockedOver10s: 1` → attention ; `LocksKnown: false` → ok, « Lecture impossible. ».
  - `TestJudgeBase_TodayRules` : les cas de l'ancien `TestProjectStatus`, mêmes `Level`/`Reason` (sain ↔ ok).
  - `service_test.go` (faux `ServiceStore` qui compte) : `TestService_BaselineCached` (deux `BaseSignals` → un `BaseBaselines` ; après 10 min + 1 s → deux) ; `TestService_SlowdownOnlyWhenSlow` (`BaseMinutes` appelé pour la base lente seulement) ; `TestService_BaseHealthShares` (requêtes 82 et 9 sur un total de 100 → parts 0,82 et 0,09, `Others == 0.09` ; total 0 → `Share` et `Others` nil ; un point `Partial` → `Health.Partial`) ; `TestService_BaseHealthResolution` (`BaseSeries` reçoit le `bucket` passé).
- [ ] **Step 2: Run** `go test ./internal/status/ -run 'TestJudgeBase|TestSlowdown|TestService_' -v` — Expected: FAIL.
- [ ] **Step 3: Implement** `basejudge.go` et les méthodes du service (`ServerSignals` : `LatestSample` + `Series(15 min, 1 min)` passés à `Judge`, codes `cpu`, `memory`, `disk` gardés ; erreurs : `ErrorCountsByDatabase("postgres", now-1h)` et `ErrorSummaries` pour le message le plus fréquent).
- [ ] **Step 4: Run** `go test -race ./internal/status/ -v` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(status): juge d'une base et causes classées`

### Task 6: API

**Files:**
- Create: `internal/api/health.go` (routes de santé, instant présent, période ; assemblage des `BaseInput`)
- Modify: `internal/api/status.go` (`StatusService`, `registerStatus`, `getStatus` avec `bases`), `internal/api/projects.go` (`projectStatus` supprimé ; statut par `status.JudgeBase`)
- Test: `internal/api/health_test.go`, `internal/api/status_test.go` (`fakeStatus`), `internal/api/projects_test.go`

**Interfaces:**
- Consumes: tâches 4 et 5.
- Produces (`StatusService`, `ErrorCounts` retiré car repris par `BaseSignals`) :
  ```go
  BaseSignals(ctx context.Context, names []string) (map[string]status.BaseSignals, status.ServerSignals, error)
  BaseHealth(ctx context.Context, name string, rng, bucket time.Duration) (status.Health, error)
  Now(ctx context.Context, database string) (status.Now, bool, error)
  Period(ctx context.Context, rng time.Duration) ([]status.QueryShare, []store.ErrorSummary, error)
  ```
  `func (s *server) baseVerdicts(ctx context.Context, infos []engine.ProjectInfo, maxConns int) map[string]status.BaseVerdict` — partagé par la liste des projets et `/status` ; sans service d'état, `BaseSignals` vide (`LocksKnown` faux, pas de référence) : restent connexions et sauvegardes, comme aujourd'hui ; `BaseSignals` en échec : journalisé (`step`, SQLSTATE) et signaux vides.
- Routes :
  - `GET /api/v1/status/bases/{name}?range=1h|24h|7d` (défaut `1h`, tranches `healthRanges` : 1 min, 5 min, 1 h) →
    ```json
    { "verdict": { "level", "slow": {"since","meanMs","baselineMs"}|null, "historyShort", "likely", "meanMs": number|null, "errors", "sampledAt" },
      "causes": [Cause], "connections", "maxConnections",
      "bucketSeconds", "series": [{"start","meanMs":number|null,"queriesPerSec","connections","partial"}],
      "queries": { "items": [{"queryId":"<chaîne>","query","calls","meanMs","totalMs","rows","share":number|null}], "others": number|null, "partial" },
      "errors": [{"source","sqlState","message","count","first","last","hourly":[24]}],
      "recent": [logErrorBody] }
    ```
    nom invalide 400, base inconnue 404 `project_not_found` (via `Projects.List`, une fois par minute et par onglet).
  - `GET /api/v1/status/bases/{name}/now` → `status.Now` ; `found` faux → 404 `project_not_found` (pas de `Projects.List` : la liste des bases vient du cache) ; échec → `statusFail(…, "now", err)`.
  - `GET /api/v1/status/period?range=` (rangs de `statusRanges`) → `{ "queries": {…mêmes items, avec "database"}, "errors": [… avec "database"] }`.
  - `GET /api/v1/status` gagne `"bases": [{"name","level","slow":{…}|null,"reason","meanMs":number|null,"connections","maxConnections"}]`, classées par niveau décroissant puis nom.
  - `projectBody.Status` = `sain|attention|alerte` depuis `BaseVerdict.Level`, `StatusReason` = `BaseVerdict.Reason`.

- [ ] **Step 1: Write the failing tests** :
  - `TestHealth_Body` : `fakeStatus` rend un verdict rame et une `Health` ; le corps a `verdict.slow.since`, `causes[0].main == true`, `series[0].meanMs == ExecMs/Calls`, `null` quand `Calls == 0`, `queries.others`.
  - `TestHealth_QueryIDIsString` : `QueryID: -9223372036854775807` → `"queryId": "-9223372036854775807"` dans le JSON brut.
  - `TestHealth_Ranges` : `1h`→1 min, `24h`→5 min, `7d`→1 h passés à `BaseHealth` ; `range=1an` → 400 `msgBadRange`.
  - `TestHealth_UnknownProject` (404 `project_not_found`), `TestHealth_BadName` (400), `TestHealth_AbsentWithoutStatus` (404 `bad_request`).
  - `TestNow_Body`, `TestNow_NotProject` (404 `project_not_found`), `TestNow_FailureLogsNoText` : l'erreur rendue contient `SELECT secret_value` → réponse 500 `msgInternal`, le journal ne contient pas `secret_value`.
  - `TestStatus_BasesRanked` : trois bases (ok « a », alerte « c », attention « b ») → ordre `c, b, a`.
  - `TestPeriod_Body` : `database` présent sur chaque requête et erreur.
  - `TestProjects_StatusFromBaseVerdict` : signaux rame pour « app » → `status: "attention"`, `statusReason` commence par « Elle rame depuis » ; `TestProjects_WithoutStatusService` : connexions 85/100 → `alerte` et le texte d'aujourd'hui.
  - Les tests existants de `status_test.go` et `projects_test.go` restent verts (`fakeStatus` gagne les quatre méthodes, perd `ErrorCounts`).
- [ ] **Step 2: Run** `go test ./internal/api/ -run 'TestHealth|TestNow|TestStatus|TestPeriod|TestProjects' -v` — Expected: FAIL.
- [ ] **Step 3: Implement** `health.go`, l'extension de `getStatus`, `baseVerdicts`, et le branchement dans `toProjectBodies` ; `queryId` en `json:"queryId,string"`.
- [ ] **Step 4: Run** `go test -race ./internal/api/ ./internal/status/ ./internal/console/ -v && make lint` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(api): santé d'une base, instant présent et bases classées`

### Task 7: Web — page Santé, redirections, barre latérale, accueil

**Files:**
- Create: `web/src/pages/base/Health.tsx`, `web/src/pages/base/useHealth.ts`, `web/src/pages/base/NowCard.tsx`, `web/src/pages/base/ToHealth.tsx`
- Create: `web/src/pages/health/Verdict.tsx`, `Causes.tsx`, `QueryList.tsx`, `ErrorList.tsx`, `SqlBlock.tsx` (chargé paresseusement), `formatSql.ts` — partagés avec l'état du serveur
- Modify: `web/src/api-types.ts`, `web/src/format.ts`, `web/src/main.tsx`, `web/src/layout/Sidebar.tsx`, `web/src/pages/Project.tsx`, `web/src/charts/LineChart.tsx` (repère), `web/src/styles.css` (section `/* == Santé == */`, `.pill.mute`)
- Delete: `web/src/pages/base/Activity.tsx`, `Errors.tsx`, `SlowQueries.tsx` et leurs tests ; les sections CSS qui ne servent plus
- Test: `Health.test.tsx`, `NowCard.test.tsx`, `ToHealth.test.tsx`, `pages/health/formatSql.test.ts`, `format.test.ts`, `charts/LineChart.test.tsx`, `layout/Sidebar.test.tsx`, `layout/CommandPalette.test.tsx`, `layout/Shell.test.tsx`, `pages/Project.test.tsx`

**Interfaces:**
- Consumes: routes de la tâche 6 ; `useBaseRead` (sondage 60 s, classification des 404), `useVisiblePoll`, `BasePage`, `Unavailable`, `RangeSwitch`, `LEVELS`, `RANGES`, `Sparkline`, `CopyButton`, `testkit` (`mockApi`, `renderRoute`, `json`).
- Produces :
  ```ts
  // api-types.ts
  export type BaseCause = { code: "slow" | "locks" | "connections" | "errors" | "server" | "backup"; level: StatusLevel; title: string; evidence: string; main: boolean; query?: string; share?: number };
  export type PeriodQuery = { queryId: string; database?: string; query: string; calls: number; meanMs: number; totalMs: number; rows: number; share: number | null };
  export type ErrorSummary = { database?: string; source: StatusErrorSource; sqlState: string; message: string; count: number; first: string; last: string; hourly: number[] };
  export type BaseHealth = { verdict: { level: StatusLevel; slow: { since: string; meanMs: number; baselineMs: number } | null; historyShort: boolean; likely: string; meanMs: number | null; errors: number; sampledAt: string | null };
    causes: BaseCause[]; connections: number; maxConnections: number; bucketSeconds: number;
    series: { start: string; meanMs: number | null; queriesPerSec: number | null; connections: number | null; partial: boolean }[];
    queries: { items: PeriodQuery[]; others: number | null; partial: boolean }; errors: ErrorSummary[]; recent: RecentError[] };
  export type NowSession = { pid: number; user: string; application: string; state: string; seconds: number; stateSeconds: number; query: string };
  export type BaseNow = { running: NowSession[]; blocked: { waiting: NowSession; blocker: NowSession; waitSeconds: number }[]; readAt: string };
  // format.ts
  export function formatMs(ms: number): string;            // 4 → "4 ms", 1200 → "1,2 s", 102000 → "1,7 min", 4080000 → "68 min"
  export function formatSince(iso: string, now: Date): string; // même jour → "14 h 20", veille → "hier 23 h 10", sinon "12/11 14 h 20"
  // pages/health/formatSql.ts : retour à la ligne avant FROM, WHERE, AND, OR, GROUP BY, ORDER BY, LIMIT, JOIN…, hors chaînes
  export function formatSql(sql: string): string;
  // pages/base/useHealth.ts
  export function useHealth(name: string, range: StatusRange, enabled: boolean): BaseRead<BaseHealth>;
  // charts/LineChart.tsx : prop optionnelle `markAt?: number` (indice de tranche) et `markLabel?: string`
  ```
  Composants partagés : `<Verdict level title lines action? />`, `<Causes causes />`, `<QueryList items others partial showDatabase? onOpen? />` (tri « Part du temps » / « Temps moyen » par `.seg`), `<ErrorList groups recent showDatabase? />`.

Disposition (maquette, écran 1a et 1b), dans `BasePage` titre « Santé » + `RangeSwitch` (période dans `?periode=`, 1 h par défaut) :
1. Verdict : ok « Tout va bien » + « Temps moyen {formatMs} · {n} erreur(s) · {c} / {max} connexions » ; rame « Elle rame depuis {formatSince(slow.since)} », « Cause la plus probable : {likely} », « Temps moyen {X} au lieu de {B} · … » ; autre niveau `LEVELS[level]` + « Cause la plus probable : {likely} » ; `historyShort` : « Historique trop court pour juger la vitesse. » ; bouton `.btn.primary.sm` « Voir la requête » quand `causes[0]` est `slow` et `main` (va à `#requetes`, ouvre la première).
2. « En ce moment » (`NowCard`, `useVisiblePoll(load, key, true, 5000)`) : « Requêtes en cours depuis plus d'1 s » (durée, SQL sur une ligne, « session {pid} · {user} · {application} ») ; « Requêtes bloquées par un verrou » (« Bloque » : session, « transaction ouverte, inactive depuis {durée} » si `idle in transaction`, sinon son SQL ; « Attend depuis {s} s » : session et SQL) ; calme : « Rien en cours de plus d'une seconde. » ; échec : « Lecture impossible » en `.help` ; aide « en direct, toutes les 5 s ».
3. « Causes possibles » : une ligne par cause, pastille `err`/`warn` (« Cause principale » si `main`, sinon `LEVELS`), `mute` « Rien à signaler » ; la cause `slow` avec `query` montre le SQL et la barre de part ; chaque ligne mène à sa section (`#requetes`, `#erreurs`, « En ce moment », `/etat`, `sauvegardes`).
4. Courbes : « Temps de réponse » (`LineChart`, `markAt` = tranche de `slow.since`, libellé « {heure} · début du ralentissement »), cartes « Requêtes par seconde » et « Connexions » (`Sparkline`).
5. `#requetes` « Requêtes » : `<details>` par requête (SQL monospace sur une ligne, barre de part, « {formatMs(mean)} en moyenne · {calls} appels · {formatMs(total)} au total ») ; ouvert : `SqlBlock` (`formatSql` + coloration `classHighlighter` du langage SQL, classes `tok-*` de l'éditeur) et `CopyButton` ; ligne « Autres requêtes » avec `others` ; `partial` : « Mesure partielle : des requêtes ont été retirées de pg_stat_statements. ».
6. `#erreurs` « Erreurs » : une ligne par message (code SQL, nombre, « première {formatSince} · dernière {formatSince} », 24 barres par heure) ; ouverte : les occurrences de `recent` qui ont mêmes `source`, `sqlState`, `message` (heure, utilisateur, source) ; vide : « Aucune erreur sur la période. ».
- Au premier rendu des données, si `location.hash` vaut `#requetes` ou `#erreurs`, la section est amenée à l'écran (`scrollIntoView`).
- Routes : `/projets/:name/sante` → `Health` ; `/activite` → `<ToHealth />`, `/erreurs` → `<ToHealth hash="#erreurs" />`, `/requetes-lentes` → `<ToHealth hash="#requetes" />` (`Navigate replace`, nom ré-encodé, période non reportée).
- Barre latérale : le groupe Activité/Erreurs/Requêtes lentes devient une entrée `{ label: "Santé", to: \`${base}/sante\`, icon: HeartPulse, end: true }` avec la pastille de statut de la base courante (déjà lue par la barre). Accueil : « Toutes les erreurs » → `sante#erreurs`, « Toutes les requêtes lentes » → `sante#requetes`.

- [ ] **Step 1: Write the failing tests** :
  - `format.test.ts` : `formatMs(4) === "4 ms"`, `formatMs(310) === "310 ms"`, `formatMs(1200) === "1,2 s"`, `formatMs(102000) === "1,7 min"`, `formatMs(4080000) === "68 min"` ; `formatSince(new Date(2026, 10, 14, 14, 20).toISOString(), new Date(2026, 10, 14, 15, 0)) === "14 h 20"`, veille → `"hier 23 h 10"`, avant → `"12/11 14 h 20"`.
  - `formatSql.test.ts` : `formatSql("SELECT * FROM t WHERE a = $1 AND b = 'x WHERE y' ORDER BY c LIMIT $2")` → `"SELECT *\nFROM t\nWHERE a = $1\n  AND b = 'x WHERE y'\nORDER BY c\nLIMIT $2"`.
  - `LineChart.test.tsx` : `markAt={2}` → un élément `.mk` ; sans → aucun.
  - `Health.test.tsx` (faux `fetch` par `mockApi`, base `a&b`) :
    - première lecture `/api/v1/status/bases/a%26b?range=1h` ; clic « 24 h » → `range=24h`, `aria-pressed` ;
    - verdict ok : « Tout va bien » et « Temps moyen 4 ms » ;
    - verdict rame : `getByRole("heading", { name: \`Elle rame depuis ${formatSince(since, new Date())}\` })`, « Cause la plus probable : une requête qui prend 82 % du temps de la base. », un seul `.btn.primary` dans le verdict ;
    - `historyShort` : « Historique trop court pour juger la vitesse. » ;
    - requêtes : « 82 % », « 1,2 s en moyenne · 3 400 appels · 68 min au total », « Autres requêtes » ; clic sur la ligne → le SQL mis en forme apparaît ; `partial` → « Mesure partielle » ;
    - erreurs : « deadlock detected », « 41 », 24 barres ; clic → occurrences de `recent` correspondantes seulement ;
    - `#requetes` dans l'adresse → `scrollIntoView` appelé sur `#requetes` (`Element.prototype.scrollIntoView = vi.fn()`) ;
    - 404 `bad_request` → « Mesures indisponibles » ; 404 `project_not_found` → « Aucun projet ».
  - `NowCard.test.tsx` (`vi.useFakeTimers()`) : une lecture `/api/v1/status/bases/a%26b/now` au montage, une de plus à 5 s ; onglet caché (`visibilityState` « hidden » + `visibilitychange`) : aucune lecture sur 20 s ; vide → « Rien en cours de plus d'une seconde. » ; paire bloquée → « Bloque », « Attend depuis 38 s », « transaction ouverte, inactive depuis 2 min 10 s » ; 500 → « Lecture impossible ».
  - `ToHealth.test.tsx` : `/projets/a%26b/activite` → `/projets/a%26b/sante` ; `/erreurs` → `…/sante#erreurs` ; `/requetes-lentes` → `…/sante#requetes` (lecture de `useLocation` dans une route témoin).
  - `Sidebar.test.tsx`, `CommandPalette.test.tsx`, `Shell.test.tsx` : « Santé » → `/projets/monapp/sante` ; plus d'« Activité », « Erreurs », « Requêtes lentes ». `Project.test.tsx` : liens `…/sante#erreurs` et `…/sante#requetes`.
- [ ] **Step 2: Run** `cd web && npx vitest run src/pages/base src/pages/health src/format.test.ts src/charts src/layout src/pages/Project.test.tsx` — Expected: FAIL.
- [ ] **Step 3: Implement** les composants, la section `/* == Santé == */` en jetons (verdict teinté à plat comme `.verdict`, lignes de cause, barre de part `--ok` / `--warn`, barres horaires, `.pill.mute` en `--t3` / `--b2`), la suppression des anciennes pages et de leurs règles CSS.
- [ ] **Step 4: Run** `cd web && npx vitest run && npx eslint . && npx tsc -b && cd .. && make build` — Expected: tout vert.
- [ ] **Step 5: Commit** `feat(console): page Santé d'une base`

### Task 8: Web — État du serveur, CHANGELOG, vérification

**Files:**
- Modify: `web/src/pages/status/Status.tsx`, `web/src/styles.css` (section `/* == État du serveur == */`), `web/src/api-types.ts` (`StatusResponse.bases`, `PeriodResponse`), `CHANGELOG.md`
- Delete: `web/src/pages/status/ErrorsTable.tsx`, `SlowQueriesTable.tsx` (remplacés par `QueryList`, `ErrorList`)
- Test: `web/src/pages/status/Status.test.tsx`

**Interfaces:**
- Consumes: `/api/v1/status` avec `bases`, `/api/v1/status/period` (tâche 6) ; `Verdict`, `QueryList`, `ErrorList` (tâche 7) ; `Sparkline`, `LEVELS`, `RANGES`.
- Produces :
  ```ts
  export type StatusBase = { name: string; level: StatusLevel; slow: { since: string; meanMs: number; baselineMs: number } | null; reason: string; meanMs: number | null; connections: number; maxConnections: number };
  export type PeriodResponse = { queries: { items: PeriodQuery[]; others: number | null; partial: boolean }; errors: ErrorSummary[] };
  ```

Disposition (maquette, écran 2), deux lectures sondées à 60 s (`/status?range=` et `/status/period?range=`), plus de `/slow-queries` ni de `/errors` sur cette page :
1. Verdict : titre `LEVELS[level]`, une ligne par raison ; si le serveur est ok et une base ne l'est pas : « Le serveur tient ; {n} base(s) à regarder ci-dessous. » ; bouton `.btn.primary.sm` « Voir {base} » vers la Santé de la plus mal en point quand elle n'est pas ok.
2. « Bases » : une ligne par base, cliquable vers `/projets/{nom}/sante` : nom monospace, pastille (« Elle rame » si `slow`, sinon `LEVELS`), raison en une ligne (« Rien à signaler. » si vide), « {formatMs} temps moyen » (« – » si `null`), « {c} / {max} connexions ».
3. Tuiles CPU, Mémoire, Disque, Connexions : dernière valeur (22 px) et `Sparkline` de la série.
4. « Requêtes » et « Erreurs » de tout le serveur : `QueryList` et `ErrorList` avec `showDatabase`.
5. `<details>` « Fiabilité des mesures » : lignes « Journal de Postgres » (octets perdus, lignes sautées, retard de lecture, textes d'`ingestText`), « Requêtes retirées de pg_stat_statements » (`statementsEvicted`), « Taille des journaux » (`logBytes`) ; résumé « Rien de perdu sur la période » ou « Des mesures manquent sur la période » ; `open` seulement si `lostBytes`, `skippedLines`, `lagSeconds` ou `statementsEvicted` > 0.

- [ ] **Step 1: Write the failing tests** (`Status.test.tsx`, réécrit) :
  - lectures : `/api/v1/status?range=1h` et `/api/v1/status/period?range=1h`, rien d'autre ; « 24 h » relit les deux avec `range=24h` ;
  - verdict « À surveiller » et ses raisons en `listitem` ; serveur ok + une base en attention → « Le serveur tient ; 1 base à regarder ci-dessous. » et `link "Voir verif10"` vers `/projets/verif10/sante` ;
  - bases dans l'ordre servi, `link` vers `/projets/journal/sante`, pastille « Elle rame » pour la base `slow`, « – » pour `meanMs: null` ;
  - tuiles « CPU », « Mémoire », « Disque », « Connexions » chacune avec une `Sparkline` (`role="img"`) ;
  - requêtes et erreurs du serveur avec le nom de la base ;
  - « Fiabilité des mesures » fermé quand tout est à 0, ouvert avec `lostBytes: 1024` ;
  - au plus un `.btn.primary` dans la page.
- [ ] **Step 2: Run** `cd web && npx vitest run src/pages/status` — Expected: FAIL.
- [ ] **Step 3: Implement** la page et sa section CSS en jetons ; supprimer `ErrorsTable.tsx`, `SlowQueriesTable.tsx` et les règles qui ne servent plus. CHANGELOG, section « Modifié » : « **Santé d'une base** : une page par base remplace Activité, Erreurs et Requêtes lentes : verdict en une ligne (« Tout va bien », « Elle rame depuis 14 h 20 »), requêtes en cours et verrous en direct, causes classées de la plus probable à la moins probable, requêtes et erreurs sur la période choisie. L'état du serveur suit la même logique et classe les bases de la plus mal en point à la mieux portante. »
- [ ] **Step 4: Run** `make test && make lint && cd web && npx vitest run && npx eslint . && npx tsc -b && cd .. && make build` — Expected: tout vert.
- [ ] **Step 5: Vérifier dans le navigateur** (`make dev-stack`, console de développement, une base chargée avec `pgbench`) : comparer Santé (ok puis ralentie par un `pg_sleep` dans une requête fréquente) et État du serveur à la maquette ; provoquer un verrou entre deux sessions et le voir dans « En ce moment ». Puis **mesurer** sur 20 s dans l'onglet Réseau : `/now` ≈ 4 requêtes onglet visible, 0 onglet caché ; `/status/bases/…` 1 par minute ; aucun `/now` depuis l'accueil ou la liste ; et côté Postgres, sur 60 s avec deux onglets Santé ouverts, `pg_stat_statements` ne compte pas plus d'une lecture de `pg_stat_activity` par 2 s. Tout écart est expliqué avant de conclure, pas contourné.
- [ ] **Step 6: Commit** `feat(console): état du serveur refait, bases classées` puis `docs: santé d'une base au CHANGELOG`.
