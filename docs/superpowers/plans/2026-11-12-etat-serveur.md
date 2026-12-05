# État du serveur (v3) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Une page « État du serveur » qui dit en un coup d'œil si tout va bien, et pourquoi sinon : CPU, RAM, disque, connexions, requêtes/s, requêtes lentes, erreurs récentes et taux d'erreur, conservés 7 jours.

**Architecture:** Un collecteur tourne dans la console (une passe par minute). Il relève l'hôte (gopsutil), Postgres (`pg_stat_database`, `pg_stat_statements`, `pg_stat_activity`) et PgBouncer (`SHOW POOLS`). Il ingère les erreurs des journaux et écrit le tout dans la base `basalith`. Les journaux de Postgres sont lus en SQL : `logging_collector` est activé en `jsonlog`, et la console, superuser Postgres, lit les fichiers avec `pg_ls_logdir` et `pg_read_binary_file`, sans nouveau droit système. Ceux de PgBouncer passent par journald, que la console ne peut pas lire. Un service séparé, `basalith-pooler-log`, les recopie dans un fichier que la console lit. L'API agrège les séries par tranches. Le web les dessine en SVG, sans bibliothèque de graphiques.

**Tech Stack:** Go 1.27, pgx v5, gopsutil (déjà présent), testcontainers (postgres:18.6, image PgBouncer du dépôt) ; React 19 + Vite + vitest, SVG maison.

**Spec:** `docs/superpowers/specs/2026-11-10-basalith-design.md` (§ 4 ligne v3, § 6, § 7, § 11 « v3 — État du serveur »).

**Branche :** `feat/etat-serveur`, depuis `main` (v2 fusionnée, `e0af395`).

## Global Constraints

- Métriques « relevées régulièrement par le moteur et conservées sur une période glissante (24 h à 7 j) » : relevé toutes les **60 s**, conservation **7 jours**.
- « requêtes lentes via `pg_stat_statements` ».
- « Postgres ne garde pas d'historique des erreurs. Il faut lire et agréger ses journaux (et ceux du pooler) ».
- § 7 : « La console a les droits d'un superuser Postgres, mais pas ceux de root » ; « un défaut dans l'interface web ne doit pas donner root ». La console (utilisateur `basalith`, `CapabilityBoundingSet=` vide) ne gagne ni groupe ni capacité.
- § 7 : secrets « jamais dans les journaux, jamais dans les URL de la console ». La console ne journalise jamais une requête, un message d'erreur de Postgres ou une ligne de journal ingérée : seulement des compteurs et des SQLSTATE.
- § 6 : ambiance sombre, un seul accent, petits libellés en majuscules en police à chasse fixe. Les messages à l'utilisateur sont en français et disent la cause puis l'action.
- JSON en camelCase ; erreurs `{"error":{"code","message"}}` (`internal/api/errors.go`).
- Aucune nouvelle dépendance web (pas de bibliothèque de graphiques). Aucune nouvelle dépendance Go sans justification dans le rapport de la tâche.
- Règle du porteur (CLAUDE.md global) : toute anomalie se mesure (requêtes comptées sur 10 à 20 s) avant d'être déclarée sans gravité. Ce qui coûte en production est signalé comme un problème.
- Chaque commit se termine par `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Décisions prises par ce plan (le spec les laisse au constructeur)

1. **Collecteur dans la console,** et non dans un nouveau démon : la console est le service toujours actif qui a déjà l'accès superuser. Une passe toutes les 60 s, bornée à 20 s. Elle tient `pg_try_advisory_lock(7022857783)` le temps de la passe : deux consoles n'écrivent pas deux fois. Coût si c'est faux : séparer le collecteur dans un service à lui.
2. **Journaux de Postgres en `jsonlog`, dans le dossier de données.** Réglages : `logging_collector = on`, `log_destination = 'jsonlog'`, `log_directory = 'log'`, `log_filename = 'postgresql-%a-%H.log'` (fichier `.json`), `log_rotation_age = 60`, `log_rotation_size = 0`, `log_truncate_on_rotation = on`. On a ainsi une rotation de 168 fichiers sur une semaine, et Docker ne reçoit plus le flux des erreurs. Lecture par `pg_read_binary_file`, pas `pg_read_file`, qui échoue sur un caractère multioctet coupé.
3. **Ce qu’on garde d’une erreur de Postgres :** l'heure, la source, la gravité (ERROR, FATAL, PANIC ; rien en dessous), le SQLSTATE, la base, l'utilisateur, et le message coupé à 300 octets sur une limite de caractère. On jette `detail`, `hint`, `statement` et `query`, qui portent des valeurs. On règle aussi `log_min_error_statement = panic` : le texte de l'instruction fautive n'est plus écrit dans le journal.
4. **`pg_stat_statements.track_utility = off`.** Sans ce réglage, les `ALTER ROLE … PASSWORD` de Basalith apparaîtraient avec leur vérificateur SCRAM. L'extension est créée dans la base `basalith` (`schema.sql`). Elle y voit, pour le superuser, les requêtes de toutes les bases.
5. **Journaux de PgBouncer :** un service `basalith-pooler-log`, utilisateur système dédié `basalith-logs`, `SupplementaryGroups=systemd-journal`. Il lance `journalctl --follow --output=cat --cursor-file=… CONTAINER_NAME=basalith-pgbouncer` et ajoute la sortie au fichier `/var/lib/basalith/logs/pgbouncer.log`. Ce fichier est créé à l'avance, `basalith-logs:basalith 0660`, dans un dossier `basalith-logs:basalith 2750`. La console le lit à partir d'une position. Une fois tout lu, au-delà de 16 Mio, elle le vide (`truncate`) ; l'écrivain, en ajout, continue au début. Le conteneur PgBouncer et fail2ban ne changent pas. Coût si c'est faux : quelques lignes perdues entre la lecture et le vidage, comptées comme manquantes.
6. **Première lecture sans rattrapage :** la première fois qu'un fichier de journal est vu, sa position de départ est sa taille. L'historique d'avant la v3 n'est pas ingéré, ce qui borne la première passe.
7. **Plafonds de lecture :** au plus 4 Mio par fichier et 8 Mio par passe. Une ligne de plus de 64 Kio est sautée jusqu'au saut de ligne suivant et comptée dans `skipped`. On garde au plus 50 000 erreurs, les plus anciennes partent d'abord, en plus de la limite de 7 jours.
8. **Verdict « en un coup d'œil »,** calculé côté serveur. Niveaux `ok`, `attention` et `alerte`, chacun avec ses raisons ; seuils dans la tâche 5.
9. **Report de la v2 :** `CONNECTION LIMIT 5` sur `basalith_x_<projet>`. Un 53300 renvoie 429 `explorer_busy`.
10. **Requêtes/s** = delta de la somme de `calls` de `pg_stat_statements` sur toutes les bases, divisé par la durée réelle entre deux relevés. **Taux d'erreur** = erreurs de Postgres ÷ requêtes, sur la même tranche. Un delta négatif (remise à zéro des statistiques, redémarrage) donne une tranche vide (`null`), jamais un nombre négatif.

## Review Focus

1. **Projet hostile qui inonde les journaux** (des milliers d'erreurs par seconde, ou une ligne de 100 Mo) : la passe reste bornée en temps et en mémoire, la console ne tombe pas, et la page affiche le taux plutôt que de se figer. Test dans la tâche 3 (`TestPgLog_HugeLineAndFlood`).
2. **Postgres redémarré ou statistiques remises à zéro entre deux relevés** : pas de requêtes/s négatives ni de pic absurde, juste une tranche vide. Test dans la tâche 4 (`TestCollector_CounterReset`).
3. **Collecteur arrêté** (Postgres coupé, verrou tenu ailleurs) : la page dit « relevé arrêté depuis … » au lieu d'afficher de vieilles valeurs comme actuelles. Test dans la tâche 5 (`TestVerdict_StaleSamples`).
4. **Fichier de journal tourné ou réutilisé après une semaine** (plus petit que la position mémorisée) : la lecture repart de 0, sans perte ni doublon. Test dans la tâche 3 (`TestPgLog_TruncatedFileRestarts`).
5. **Onglet ouvert toute la journée** : la page ne lance pas de requêtes en boucle, au plus une requête par série et par minute. Contrôlé par un comptage dans la tâche 9 (étape de vérification) et dans la tâche 10.

---

### Task 1: Limite de connexions de l'explorateur

**Files:**
- Modify: `internal/engine/bootstrap.go:46` (`explorerAttrs`)
- Modify: `internal/explorer/conn.go`, `internal/api/explorer.go` (correspondance d'erreur)
- Test: `internal/engine/explorer_role_test.go`, `internal/explorer/conn_test.go` (créer si absent), `internal/api/explorer_test.go`

**Interfaces:**
- Produces: `explorer.ErrBusy` (erreur sentinelle), réponse HTTP 429 `{"error":{"code":"explorer_busy","message":…}}`.

- [ ] **Step 1: Tests rouges**
  - `TestExplorerRole_ConnectionLimit` : après `Create("app")`, `SELECT rolconnlimit FROM pg_roles WHERE rolname='basalith_x_app'` vaut `5`. Après un amorçage sur un rôle remis à `-1` à la main, il revaut `5`.
  - `TestOpen_TooManyConnections` : six connexions ouvertes et tenues par `ConnectProject("app")`. La septième ouverture par l'explorateur renvoie `errors.Is(err, explorer.ErrBusy)`, et `repairExplorerPassword` n'est pas appelé (le mot de passe stocké ne change pas).
  - API : `fakeExplorer` renvoie `explorer.ErrBusy`, d'où 429 et le code `explorer_busy`. Message exact : `Trop de requêtes de l'explorateur en cours sur ce projet (5 au plus). Attends qu'une se termine, ou arrête-la, puis réessaie.`
- [ ] **Step 2: Lancer, constater l'échec** : `go test ./internal/engine ./internal/explorer ./internal/api -run 'ConnectionLimit|TooManyConnections|Busy' -count=1`. Échec attendu sur la valeur `-1` et sur l'absence de `ErrBusy`.
- [ ] **Step 3: Implémenter.** Dans `explorerAttrs`, `CONNECTION LIMIT -1` devient `CONNECTION LIMIT 5`. L'amorçage applique déjà l'attribut à chaque ouverture, donc les installations existantes le reçoivent sans rien faire. SQLSTATE `53300` à l'ouverture donne `ErrBusy`, ajouté à la correspondance de statuts de `internal/api/explorer.go`. La réparation sur 28P01 reste seule à déclencher `repairExplorerPassword`.
- [ ] **Step 4: Relancer** la même commande : PASS.
- [ ] **Step 5: Commit** `fix(explorer): 5 connexions au plus par projet pour l'explorateur`.

### Task 2: Réglages de Postgres et schéma de stockage

**Files:**
- Modify: `internal/pgsetup/tune.go` (`Tuning.Conf`), `internal/pgsetup/tune_test.go`
- Modify: `internal/testenv/stack.go:104-122` et `deploy/dev/compose.yaml` (mêmes réglages en `-c`)
- Modify: `internal/store/schema.sql`
- Create: `internal/store/metrics.go`, `internal/store/metrics_test.go`

**Interfaces:**
- Produces (paquet `store`) :
  ```go
  type Sample struct {
      At time.Time
      CPUPercent, MemPercent, DiskPercent *float64
      Connections, MaxConnections int
      QueriesPerSec, TransactionsPerSec *float64 // nil : tranche vide (remise à zéro)
      PgErrors, PoolerErrors int
      PoolerWaiting int
      LogBytes int64 // taille du dossier log de Postgres
  }
  type ProjectSample struct { At time.Time; Project string; Connections int; TransactionsPerSec *float64; SizeBytes int64 }
  type LogError struct { At time.Time; Source string /* "postgres" | "pooler" */; Severity, SQLState, Database, User, Message string }
  type Bucket struct { // agrégat d'une tranche
      Start time.Time
      CPUPercent, MemPercent, DiskPercent *float64      // moyenne
      Connections, MaxConnections *int                 // maximum
      QueriesPerSec, TransactionsPerSec *float64       // moyenne des relevés non nuls
      PgErrors, PoolerErrors int                       // somme
      ErrorRate *float64                               // PgErrors / (QueriesPerSec × durée couverte) ; nil si 0 requête
      PoolerWaiting *int                               // maximum
  }
  type ErrorGroup struct { Source, SQLState, Message string; Count int; Last time.Time }
  func (s *Store) InsertSample(ctx context.Context, x Sample, projects []ProjectSample) error
  func (s *Store) InsertErrors(ctx context.Context, errs []LogError) error
  func (s *Store) Series(ctx context.Context, since time.Time, bucket time.Duration) ([]Bucket, error)
  func (s *Store) ProjectSeries(ctx context.Context, since time.Time, bucket time.Duration) (map[string][]*float64, error) // transactions/s par tranche, alignées sur les mêmes Start
  func (s *Store) LatestSample(ctx context.Context) (Sample, bool, error)
  func (s *Store) RecentErrors(ctx context.Context, source string, limit int) ([]LogError, error) // source "" : toutes
  func (s *Store) ErrorGroups(ctx context.Context, since time.Time, limit int) ([]ErrorGroup, error)
  func (s *Store) LogCursor(ctx context.Context, name string) (offset int64, ok bool, err error)
  func (s *Store) SetLogCursor(ctx context.Context, name string, offset int64) error
  func (s *Store) Purge(ctx context.Context, before time.Time, maxErrors int) error
  func (s *Store) TryCollectLock(ctx context.Context, fn func(ctx context.Context) error) (ran bool, err error) // pg_try_advisory_lock(7022857783) sur une connexion dédiée
  ```

- [ ] **Step 1: Tests rouges**
  - `TestConf_Logging` : `Tuning.Conf()` contient exactement les lignes de la décision 2, plus `log_min_error_statement = panic` et `pg_stat_statements.track_utility = off`.
  - `TestSeries_Buckets` (intégration) : on insère 3 relevés à 60 s d'écart dans une tranche de 10 min. Les pourcentages sont la moyenne, `Connections` le maximum, les erreurs la somme. Un relevé à `QueriesPerSec` nil n'entre pas dans la moyenne. `ErrorRate` = erreurs ÷ (moyenne des requêtes/s × 60 s × relevés non nuls). Une tranche sans relevé n'apparaît pas dans la sortie.
  - `TestPurge` : les relevés et erreurs de plus de 7 jours partent. Avec `maxErrors = 3` et 5 erreurs, les 3 plus récentes restent.
  - `TestTryCollectLock` : pendant qu'un premier appel tient le verrou, un second renvoie `ran == false` sans attendre.
  - `TestStore_PgStatStatements` : après `store.Open`, `SELECT count(*) FROM pg_extension WHERE extname='pg_stat_statements'` vaut 1 dans la base `basalith`.
- [ ] **Step 2: Lancer, constater l'échec** : `go test ./internal/pgsetup ./internal/store -count=1`.
- [ ] **Step 3: Implémenter.**
  - Tables dans `schema.sql`, toutes en `IF NOT EXISTS` :
    - `metrics(at timestamptz PRIMARY KEY, …)`, une colonne par champ de `Sample` ;
    - `metrics_project(at, project, connections, transactions_per_sec, size_bytes, PRIMARY KEY (project, at))` ;
    - `log_errors(id bigserial PRIMARY KEY, at, source, severity, sqlstate, database, username, message)`, avec un index sur `at` ;
    - `log_cursors(name text PRIMARY KEY, "offset" bigint NOT NULL)` ;
    - `CREATE EXTENSION IF NOT EXISTS pg_stat_statements`.
  - Agrégation en SQL par `date_bin($bucket, at, 'epoch')`.
  - Mêmes réglages en `-c` dans `testenv` et dans `compose.yaml`.
- [ ] **Step 4: Relancer** : PASS. Puis `go test ./... -count=1` : le changement de `testenv` touche tous les paquets, et rien ne doit casser.
- [ ] **Step 5: Commit** `feat(store): relevés, erreurs et positions de lecture des journaux`.

### Task 3: Lecture des journaux de Postgres

**Files:**
- Create: `internal/status/pglog.go`, `internal/status/pglog_test.go` (unitaires, analyse), `internal/status/pglog_integration_test.go`
- Create: `internal/status/logscan.go` (découpage en lignes partagé avec la tâche 6)

**Interfaces:**
- Consumes: `store.LogCursor`, `SetLogCursor`, `LogError` (tâche 2).
- Produces:
  ```go
  type Cursors interface {
      LogCursor(ctx context.Context, name string) (int64, bool, error)
      SetLogCursor(ctx context.Context, name string, offset int64) error
  }
  type IngestResult struct { Errors []store.LogError; Skipped int; LogBytes int64 }
  // ReadPgLogs lit les fichiers de pg_ls_logdir() depuis leur position (clé "pg:<nom>"), via pg_read_binary_file.
  func ReadPgLogs(ctx context.Context, q pgxQuerier, c Cursors) (IngestResult, error)
  // scanLines rend les lignes complètes de buf, la position après la dernière ligne complète, et le nombre de lignes sautées (> maxLine).
  func scanLines(buf []byte, maxLine int, skipping bool) (lines [][]byte, consumed int, skipped int, stillSkipping bool)
  func parsePgJSON(line []byte) (store.LogError, bool) // false : gravité < ERROR ou JSON invalide
  ```
  `pgxQuerier` est l'interface minimale `Query`/`QueryRow` de pgx, implémentée par `*pgxpool.Pool`.

- [ ] **Step 1: Tests rouges**
  - `TestParsePgJSON` : une vraie ligne `jsonlog` de Postgres 18, copiée dans `testdata/pg18.jsonl` depuis le conteneur de test, avec `error_severity`, `state_code`, `dbname`, `user` et `message`. On obtient ces champs, et rien de `detail`, `statement` ou `hint`. `LOG` et `WARNING` donnent `false`. Un message de 1 000 caractères `é` est coupé à 300 octets au plus, en UTF-8 valide.
  - `TestScanLines` : une ligne partielle en fin de tampon n'est pas consommée. Une ligne de plus de `maxLine = 64<<10` octets est sautée jusqu'au saut de ligne, même à cheval sur deux lectures (`stillSkipping`).
  - `TestPgLog_ReadsNewErrors` (intégration) : un `SELECT 1/0` dans la base d'un projet apparaît avec SQLSTATE `22012` et le nom de la base. Une seconde lecture n'en renvoie aucun nouveau.
  - `TestPgLog_FirstSightNoBackfill` : des erreurs écrites avant la première lecture ne sont pas renvoyées.
  - `TestPgLog_TruncatedFileRestarts` : avec une position mémorisée plus grande que la taille du fichier, la lecture repart de 0.
  - `TestPgLog_HugeLineAndFlood` : `SELECT 1/0` lancé 20 000 fois, plus un `RAISE EXCEPTION` dont le message fait 1 Mo. Une passe lit au plus 8 Mio et finit en moins de 5 s. Les passes suivantes rattrapent le reste. La ligne énorme est comptée dans `Skipped` ou coupée, sans faire tomber la lecture.
- [ ] **Step 2: Lancer, constater l'échec** : `go test ./internal/status -count=1`.
- [ ] **Step 3: Implémenter.** Plafonds de la décision 7. La taille des fichiers vient de `pg_ls_logdir()` ; on lit avec `pg_read_binary_file('log/'||name, offset, n, true)`. La position n'avance qu'après la dernière ligne complète. `LogBytes` = somme des tailles. Aucun contenu de ligne n'est journalisé par la console.
- [ ] **Step 4: Relancer** : PASS.
- [ ] **Step 5: Commit** `feat(status): ingestion des erreurs des journaux de Postgres`.

### Task 4: Collecteur

**Files:**
- Create: `internal/status/collector.go`, `internal/status/collector_test.go`
- Modify: `internal/engine/pooler.go` (méthode `Waiting`), `internal/console/run.go` (démarrage)

**Interfaces:**
- Consumes: tâches 2 et 3 ; `hostinfo.NewSampler(diskPath)` ; `(*engine.Engine).List`.
- Produces:
  ```go
  // dans engine.Pooler et PgBouncerPooler
  Waiting(ctx context.Context) (int, error) // somme de cl_waiting de SHOW POOLS
  // paquet status
  type Collector struct { /* champs non exportés */ }
  type CollectorDeps struct {
      Store interface { /* InsertSample, InsertErrors, Purge, TryCollectLock, Cursors */ }
      PG pgxQuerier            // pool de la base basalith, superuser
      Host func(ctx context.Context) (hostinfo.Snapshot, error) // échantillonneur à lui, distinct de celui de /api/v1/server
      Pooler interface{ Waiting(context.Context) (int, error) }
      Projects func(ctx context.Context) ([]engine.ProjectInfo, error)
      PoolerLog func(ctx context.Context) (IngestResult, error) // tâche 6 ; nil tant qu'elle n'existe pas
      Now func() time.Time
      Log *slog.Logger
  }
  func NewCollector(d CollectorDeps) *Collector
  func (c *Collector) Run(ctx context.Context)           // une passe tout de suite, puis toutes les 60 s, jusqu'à ctx.Done()
  func (c *Collector) Collect(ctx context.Context) error // une passe, bornée à 20 s
  ```

- [ ] **Step 1: Tests rouges** (fakes en mémoire, sauf mention)
  - `TestCollector_Rates` : deux passes à 60 s d'écart, avec `calls` qui passe de 1 000 à 4 000 et des transactions de 100 à 700. La seconde donne `QueriesPerSec` 50 et `TransactionsPerSec` 10. La première passe donne nil pour les deux.
  - `TestCollector_CounterReset` : `calls` qui passe de 4 000 à 10 donne nil, pas une valeur négative.
  - `TestCollector_PartialFailure` : `Pooler.Waiting` et `Host` en erreur n'empêchent pas le relevé. Le champ concerné reste nul ou à 0, et le journal porte le code de l'étape sans texte d'erreur de Postgres.
  - `TestCollector_LockedElsewhere` : `TryCollectLock` qui renvoie `ran == false` n'insère rien.
  - `TestCollector_PurgeHourly` : `Purge` est appelé au plus une fois par heure (horloge simulée), avec `before = now - 7×24h` et `maxErrors = 50000`.
  - `TestPooler_Waiting` (intégration, `internal/engine`) : la valeur vaut 0 au repos sur la pile de test.
  - `TestCollector_Integration` (intégration) : une passe réelle sur la pile de test insère un relevé avec `MaxConnections` à 100 et `LogBytes` supérieur à 0.
- [ ] **Step 2: Lancer, constater l'échec** : `go test ./internal/status ./internal/engine -run 'Collector|Waiting' -count=1`.
- [ ] **Step 3: Implémenter.**
  - Sources de chaque compteur :
    - `calls` : `SELECT coalesce(sum(calls),0) FROM pg_stat_statements` ;
    - transactions : `sum(xact_commit + xact_rollback) FROM pg_stat_database` ;
    - connexions : comptage de `engine.Settings` / `ServerInfo` déjà existant.
  - Deltas en mémoire, divisés par la durée réelle entre les deux relevés.
  - Tâche 6 absente : `PoolerLog` nil, et `PoolerErrors` à 0.
  - `console.Run` lance `go collector.Run(ctx)` après `store.Open`, avec un `hostinfo.NewSampler(diskPath)` à lui. L'arrêt de la console annule `ctx` ; la passe en cours s'arrête dans la limite de 10 s d'arrêt.
- [ ] **Step 4: Relancer** : PASS. Puis `go test ./internal/console -count=1`.
- [ ] **Step 5: Commit** `feat(status): collecteur toutes les minutes dans la console`.

### Task 5: Verdict, requêtes lentes et API

**Files:**
- Create: `internal/status/verdict.go`, `internal/status/verdict_test.go`, `internal/status/slow.go`, `internal/status/slow_test.go`
- Create: `internal/api/status.go`, `internal/api/status_test.go`
- Modify: `internal/api/api.go` (`Deps.Status`, routes), `internal/console/run.go`

**Interfaces:**
- Produces:
  ```go
  type Level string // "ok" | "attention" | "alerte"
  type Reason struct { Code string `json:"code"`; Level Level `json:"level"`; Message string `json:"message"` }
  type Verdict struct { Level Level `json:"level"`; Reasons []Reason `json:"reasons"`; SampledAt *time.Time `json:"sampledAt"` }
  func Judge(now time.Time, last *store.Sample, recent []store.Bucket) Verdict // recent : tranches de 1 min des 15 dernières minutes
  type SlowQuery struct { Database string `json:"database"`; Query string `json:"query"`; Calls int64 `json:"calls"`; MeanMs, TotalMs float64 `json:"meanMs","totalMs"`; Rows int64 `json:"rows"` }
  func SlowQueries(ctx context.Context, q pgxQuerier, order string /* "mean" | "total" */, limit int) ([]SlowQuery, error)
  ```
  Routes (session requise, lecture seule) :
  - `GET /api/v1/status?range=1h|24h|7d` → `{"verdict":Verdict,"bucketSeconds":n,"series":[Bucket…],"logBytes":n}`. Tranches de 60 s pour `1h`, 600 s pour `24h`, 3 600 s pour `7d`. Toute autre valeur : 400.
  - `GET /api/v1/status/slow-queries?order=mean|total&limit=20` (limite entre 1 et 100).
  - `GET /api/v1/status/errors?source=|postgres|pooler&limit=100` (limite entre 1 et 500) → `{"recent":[…],"groups":[…]}` ; groupes sur 24 h.
  - `GET /api/v1/status/projects?range=24h` → `{"bucketSeconds":3600,"projects":{"<nom>":[n|null…]}}`.

- [ ] **Step 1: Tests rouges**
  - `TestJudge` : un cas par seuil, avec le message exact.

    | Code | Niveau | Condition | Message |
    |---|---|---|---|
    | `stale` | alerte | dernier relevé de plus de 3 min, ou aucun | `Relevé arrêté depuis {durée} : la console ne mesure plus le serveur. Regarde « basalith doctor » et le journal de la console.` |
    | `cpu` | attention ≥ 80 %, alerte ≥ 95 % | moyenne CPU sur 15 min | `Processeur à {n} % en moyenne sur 15 min. Regarde les requêtes lentes ci-dessous.` |
    | `memory` | attention ≥ 85 %, alerte ≥ 95 % | dernier relevé | `Mémoire utilisée à {n} %. Un manque de mémoire peut arrêter Postgres.` |
    | `disk` | attention ≥ 80 %, alerte ≥ 90 % | dernier relevé | `Disque rempli à {n} %. Supprime d'anciennes sauvegardes ou agrandis le disque avant qu'il soit plein.` |
    | `connections` | attention ≥ 80 % de max | dernier relevé | `{n} connexions sur {max} : on approche de la limite. Fais passer tes applications par le pooler.` |
    | `errors` | attention ≥ 1 %, alerte ≥ 5 % | taux sur 15 min, à partir de 20 erreurs | `{p} % des requêtes échouent depuis 15 min. Regarde les erreurs récentes.` |
    | `waiting` | attention | `PoolerWaiting` > 0 sur 5 relevés de suite | `Des clients attendent une connexion au pooler depuis 5 min : la taille du pool est trop petite pour la charge.` |

    Aucune raison : `ok` avec `Reasons` vide (non nul en JSON). Le niveau global est le plus grave.
  - `TestVerdict_StaleSamples` : un dernier relevé de 10 min donne `alerte` et `stale`. Les autres raisons ne sont pas calculées sur ces vieilles valeurs.
  - `TestSlowQueries` (intégration) : un `pg_sleep(0.2)` lancé 3 fois dans un projet sort en tête avec `order=mean`, avec `Database` égal au projet. Les requêtes des bases `basalith` et `postgres` sont exclues. `Query` est coupée à 2 000 octets, en UTF-8 valide.
  - API : 400 sur `range=2h`, 400 sur `limit=0` ; réponse vide `{"series":[]}` et non `null` ; aucune route sans session (401).
- [ ] **Step 2: Lancer, constater l'échec** : `go test ./internal/status ./internal/api -count=1`.
- [ ] **Step 3: Implémenter.** La valeur de chaque champ vient du store (tâche 2). Les noms de base viennent de `pg_database` par `dbid`, et on ne garde que les bases marquées projet (`COMMENT 'basalith:project'`). `writeInternal` en cas d'échec, sans texte de Postgres.
- [ ] **Step 4: Relancer** : PASS.
- [ ] **Step 5: Commit** `feat(api): état du serveur, verdict, requêtes lentes et erreurs`.

### Task 6: Journaux de PgBouncer

**Files:**
- Create: `internal/status/poolerlog.go`, `internal/status/poolerlog_test.go`, `internal/status/testdata/pgbouncer.log`
- Modify: `internal/units/units.go` et `layout.go`, `users.go` (unité, utilisateur `basalith-logs`, dossier), `internal/units/units_test.go`
- Modify: l'étape d'installation qui écrit les unités (celle de `ConsoleUnit`) et la console : `ReadWritePaths` ajoute `/var/lib/basalith/logs`
- Modify: `internal/install/health.go` (contrôle de `basalith-pooler-log` dans `doctor`)
- Modify: `internal/status/collector.go` (`PoolerLog` branché), `internal/console/run.go`

**Interfaces:**
- Produces:
  ```go
  const PoolerLogPath = "/var/lib/basalith/logs/pgbouncer.log"
  func ReadPoolerLog(ctx context.Context, path string, c Cursors, truncateAbove int64) (IngestResult, error) // clé "pooler" ; truncateAbove = 16<<20
  func parsePoolerLine(line []byte) (store.LogError, bool)
  func PoolerLogUnit() string // unité systemd basalith-pooler-log.service
  ```

- [ ] **Step 1: Tests rouges**
  - `TestParsePoolerLine` : des lignes réelles de PgBouncer 1.24 dans `testdata`, reprises du format documenté dans `internal/guard/fail2ban.go:28-82`.
    - `WARNING … pooler error: password authentication failed` donne la source `pooler`, la gravité `WARNING`, la base et l'utilisateur.
    - Une ligne `ERROR` est retenue ; une ligne `LOG` ne l'est pas.
    - Une ligne de suite qui commence par une tabulation est ignorée, contre l'injection de saut de ligne.
    - L'adresse IP du client n'est pas gardée dans `Message`.
  - `TestReadPoolerLog` : un fichier temporaire. On ajoute des lignes, on lit, et seules les nouvelles sont rendues. Au-delà de `truncateAbove`, le fichier est vidé une fois tout lu, la position repasse à 0, et une ligne ajoutée ensuite est lue. Si le fichier est absent, l'erreur reconnaissable `ErrNoPoolerLog` est renvoyée sans échec du collecteur.
  - `TestPoolerLogUnit` : l'unité contient `User=basalith-logs`, `SupplementaryGroups=systemd-journal`, `ExecStart=/usr/bin/journalctl --follow --output=cat --cursor-file=/var/lib/basalith/logs/pooler.cursor CONTAINER_NAME=basalith-pgbouncer`, `StandardOutput=append:/var/lib/basalith/logs/pgbouncer.log`, `Restart=always`, `NoNewPrivileges=yes`, `ProtectSystem=strict`, `ReadWritePaths=/var/lib/basalith/logs`, `PrivateNetwork=yes`, `CapabilityBoundingSet=`.
  - `TestLayout_Logs` : le dossier est `basalith-logs:basalith` en `2750`, et le fichier `pgbouncer.log` est créé à l'avance en `basalith-logs:basalith 0660`. `ConsoleUnit()` ajoute ce dossier à `ReadWritePaths`, et rien d'autre ne change pour la console (même `CapabilityBoundingSet=`, mêmes groupes).
- [ ] **Step 2: Lancer, constater l'échec** : `go test ./internal/status ./internal/units ./internal/install -count=1`.
- [ ] **Step 3: Implémenter** selon la décision 5. Une erreur de lecture du journal du pooler laisse `PoolerErrors` à 0 et ajoute le code d'étape au journal de la console.
- [ ] **Step 4: Relancer** : PASS.
- [ ] **Step 5: Commit** `feat(status): erreurs du pooler, recopiées de journald par un service dédié`.

### Task 7: Page « État du serveur »

**Files:**
- Create: `web/src/pages/status/Status.tsx`, `Status.test.tsx`, `web/src/charts/LineChart.tsx`, `LineChart.test.tsx`
- Modify: `web/src/main.tsx` (route `/etat`), `web/src/layout/Shell.tsx` (lien dans la barre d'icônes), `web/src/layout/CommandPalette.tsx`, `web/src/api-types.ts`, `web/src/styles.css`

**Interfaces:**
- Consumes: routes de la tâche 5.
- Produces: `LineChart({ series: {label: string; values: (number|null)[]; unit: string}[]; starts: string[]; max?: number; ariaLabel: string })`, en SVG pur. Une valeur `null` coupe la ligne (pas d'interpolation).

- [ ] **Step 1: Tests rouges**
  - `LineChart` : trois valeurs dont une `null` donnent deux segments `<path>`. L'`aria-label` contient la moyenne et le maximum (`CPU : moyenne 42 %, maximum 90 %`). Une série vide affiche `Pas encore de relevé.`
  - `Status` :
    - Le bandeau du verdict affiche le niveau, en texte et pas seulement en couleur, et chaque raison.
    - Le choix 1 h / 24 h / 7 j relance une seule requête `status?range=…`.
    - Le tableau des requêtes lentes peut se trier par moyenne ou par total.
    - Erreurs : on voit les groupes sur 24 h et la liste récente, filtrable par source.
    - Le texte des requêtes et des messages est rendu comme du texte, jamais comme du HTML (test avec `<img src=x onerror=…>`).
  - Interrogation : `useVisiblePoll` toutes les 60 s sur cette page, pas 15 s. Rien ne part quand l'onglet est caché.
- [ ] **Step 2: Lancer, constater l'échec** : `cd web && npx vitest run src/pages/status src/charts`.
- [ ] **Step 3: Implémenter.** Graphiques : CPU, RAM et disque en pourcentage ; connexions avec le maximum en pointillé ; requêtes/s ; erreurs de Postgres et du pooler avec le taux. Bas de page : `Journaux de Postgres : {taille}`. Libellés en majuscules en chasse fixe (§ 6). `useVisiblePoll` reçoit l'intervalle en paramètre ; la valeur par défaut reste 15 s ailleurs.
- [ ] **Step 4: Relancer** : vitest PASS ; `npx tsc -b`, `npx eslint .` sans erreur.
- [ ] **Step 5: Commit** `feat(web): page État du serveur`.

### Task 8: Activité des projets et ligne de santé

**Files:**
- Modify: `web/src/pages/Projects.tsx` (graphique par carte, ligne de santé reliée à `/etat`), `web/src/pages/Project.tsx`, tests associés
- Create: `web/src/charts/Sparkline.tsx`, `Sparkline.test.tsx`

**Interfaces:**
- Consumes: `GET /api/v1/status/projects?range=24h` et `verdict` de `GET /api/v1/status?range=1h`.

- [ ] **Step 1: Tests rouges**
  - Chaque carte de projet affiche un petit graphique de ses transactions/s sur 24 h, avec un `aria-label` (`Activité sur 24 h : maximum {n} transactions/s`). Sans données, rien d'affiché, sans erreur.
  - La ligne de santé de l'accueil affiche le niveau du verdict et renvoie vers `/etat`.
  - Les deux requêtes de l'accueil s'ajoutent aux appels existants : une de chaque par passage d'interrogation, partagée par toutes les cartes et non une par carte.
- [ ] **Step 2: Lancer, constater l'échec.**
- [ ] **Step 3: Implémenter.**
- [ ] **Step 4: Relancer** : vitest, `tsc` et `eslint` verts.
- [ ] **Step 5: Commit** `feat(web): activité des projets sur 24 h`.

### Task 9: Vérification de bout en bout

**Files:**
- Create: `docs/verification-etat-serveur.md`, `deploy/e2e/etat-serveur.sh`

- [ ] **Step 1: Pile de développement** (`make dev-stack`, console reconstruite) :
  - après 3 min, le verdict est `ok` et la série 1 h a au moins 2 points ;
  - un `SELECT 1/0` lancé 200 fois dans un projet apparaît dans les groupes d'erreurs avec `22012` ;
  - un `pg_sleep(0.3)` lancé 5 fois sort en tête des requêtes lentes ;
  - `pgbench -S` pendant 2 min donne des requêtes/s non nulles, cohérentes avec le compte de pgbench à ±20 %.
- [ ] **Step 2: Navigateur** (Chromium headless, playwright-core, comme pour la v2) :
  - 20 s sur `/etat` sans action : au plus 4 requêtes `/api`, une par route à l'ouverture, puis rien avant 60 s ;
  - 20 s sur l'accueil : le compte d'avant la v3, plus 2 requêtes au plus ;
  - aucune violation CSP ;
  - le graphique se dessine.
- [ ] **Step 3: VM Lima** (installation réelle, Ubuntu) :
  - `basalith-pooler-log` est actif ;
  - 3 connexions au pooler avec un mauvais mot de passe donnent 3 erreurs `pooler` dans la page ;
  - fail2ban bannit toujours au 5e essai ;
  - `systemctl restart basalith-pooler-log` ne crée pas de doublons, grâce au curseur ;
  - `ls -l /var/lib/basalith/logs` donne les droits de la décision 5.
  - *Retiré de ce plan, reporté au plan 4* : « une relance d'`install` sur une installation v2 ajoute les réglages de Postgres, redémarre Postgres une seule fois et pose le service ». Raison : mesuré en tâche 9 (contrôle 3f), la relance saute toute étape marquée faite dans `install-state.json` (`internal/install/install.go:351-355`) ; la mise à jour v2 → v3 demande un parcours de mise à jour à part (points (a) à (f) de « Reports au plan 4 »), qui touche l'installation et pas l'état du serveur.
- [ ] **Step 4: Sécurité** :
  - journal de la console après le parcours : aucune occurrence de `1/0`, `pg_sleep`, du mot de passe erroné ni d'une IP de client ;
  - `pg_stat_statements` ne contient aucun `ALTER ROLE … PASSWORD` après une régénération de mot de passe.
- [ ] **Step 5: Commit** `docs: vérification de l'état du serveur`.

## Reports au plan 4

### Mise à jour v2 → v3 (retirée de la tâche 9, étape 3)

Mesures de la tâche 9 (`docs/verification-etat-serveur.md`, contrôle 3f et l'expérience qui le suit). Le parcours de mise à jour doit faire, dans cet ordre :

| | Action | Pourquoi |
|---|---|---|
| (a) | `pgsetup.Ensure` réappliqué, avec **un seul** redémarrage de Postgres, mesuré (événements `docker events`) | la relance d'`install` saute l'étape faite : aucun réglage v3 n'est posé |
| (b) | `EnsureUsers` (compte `basalith-logs`) et `EnsureLayout` (`/var/lib/basalith/logs`, `pgbouncer.log`) **avant** `WriteUnits` | sinon `basalith-pooler-log` échoue en `209/STDOUT` (fichier absent) ou `226/NAMESPACE` (dossier absent) |
| (c) | `WriteUnits`, puis `enable --now basalith-pooler-log` | l'unité n'existe pas en v2 |
| (d) | `systemctl restart basalith-console` | `enable --now` ne redémarre pas une console déjà active : elle reste sur l'ancien binaire, sans collecteur |
| (e) | `pg_stat_statements_reset()` une fois `track_utility` à `off` | les restes de la v2 (`CREATE ROLE … PASSWORD 'SCRAM-SHA-256$…'`, `basalith_x_…`, `pgbouncer_auth`) survivent au redémarrage |
| (f) | `lc_messages = 'C'` | compris dans (a) |

### Reportés de la revue finale

- **M1** Croissance du dossier `log/` de Postgres avec `log_rotation_size = 0` : un composant root qui vide au-delà de N Mio (la console, sans droit sur ce dossier, ne peut pas le faire).
- **M2** Retard d'ingestion après une inondation du journal (lecture plafonnée à 8 Mio par passe) : le mesurer, puis l'annoncer sur la page.
- **M4** Indicateur « erreurs non relevées » (lignes sautées, octets du pooler vidés sans lecture) sur la page, plutôt qu'au seul journal de la console.
- **M7** Éviction de `pg_stat_statements` : suivre `pg_stat_statements_info.dealloc` ; une éviction fausse le débit et les requêtes lentes.
- **M9** Lignes `pgbouncer_admin` (≈ 4 lignes `LOG` par passe, issues du collecteur) recopiées et relues pour rien.
- **Coût v2 de l'accueil** : `/api/v1/projects` toutes les 15 s compte les tables de chaque projet, soit 4N connexions superuser par minute et par onglet ouvert : mettre ces comptes en cache.
- ~~**Test `tui` instable** (flaky) : à isoler.~~ Corrigé en 0c8cdad : course entre le dernier événement et le résultat de Run dans le test (`TestRunModel_ContextCancelledDuringInstall`, 10 échecs sur 50 → 0 sur 200).
- **`BASALITH_EXPLORER_PASSWORD` à la mise à jour** : le poser et le transmettre lors du parcours de mise à jour.

### Reportés de la relecture de la correction finale

- **Revérification sur VM après la correction finale** (non refaite) : 3 mauvais mots de passe → 3 entrées ; `systemctl kill -s KILL basalith-pooler-log` → aucun rejeu ; 20 × `SELECT 1/0` au repos → taux ≤ 100 % ; activité d'un projet sans client → 0 requête/s. À dérouler avec `deploy/e2e/etat-serveur.sh` au premier passage sur VM du plan 4.
- **Sondes TLS d'`install` et de `doctor`** (`tls_sbufio_recv`, `TLS handshake error`) : probablement écrites sans préfixe `C-0x…`, donc encore comptées comme erreurs du pooler (`internal/status/poolerlog.go`, épinglé par `poolerlog_test.go`). Relever le format réel sur la VM, puis les écarter ou faire terminer proprement la négociation TLS aux sondes.
- **Deux échecs de la même milliseconde n'en font qu'un** (`poolerlog.go`, marque haute comparée au maximum courant) : ne fusionner qu'à ligne brute identique ; ajouter le test qui épingle la limite. Les tests `readLog`/`withMark` doivent réinjecter la marque d'une passe à l'autre.
- **Graphique « Erreurs / Postgres »** : il ne compte que les ERROR des bases de projets, la liste montre aussi FATAL et les autres bases ; renommer la série ou stocker un second compte.
- **Migration de `metrics_project`** (`internal/store/schema.sql`) : `ALTER TABLE` sous verrou ACCESS EXCLUSIVE à chaque ouverture du magasin ; ne l'exécuter que si l'ancienne colonne existe.
- **Ligne du pooler datée dans le futur ou sans horodatage** : n'avance pas la marque, donc réingérée à chaque rejeu.
- **`metrics.transactions_per_sec` global** : compte encore les transactions de la console (`pg_stat_database` ne se filtre pas par rôle) ; n'alimente pas le verdict.
