# Les réglages du pool depuis la console : plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Changer depuis la console, ou par `sudo basalith pool set`, la taille du pool, la réserve, le mode, les clients au plus et le maximum de Postgres, avec des valeurs qui font foi dans basalith.conf et une console qui dit toujours ce qui s'est réellement passé.

**Architecture:** Un paquet pur `internal/poolsettings` porte les valeurs, les bornes, le budget, la validation, le format de la demande et du résultat ; la console et root l'appellent tous deux. La console dépose une demande dans `/run/basalith/pool/demandes` (même mécanique que les alertes, code du dossier partagé) ; `basalith-pool-demande.path` lance `basalith pool demande` en root, qui appelle `install.Installer.ApplyPool`, la même fonction que `pool set`. PgBouncer est relu (RELOAD) puis vérifié par `SHOW CONFIG` ; Postgres est redémarré par une fonction étroite de `pgsetup` qui ne change que `max_connections` et `work_mem` et se défait si Postgres ne revient pas. basalith.conf et `SettingsDigest` ne sont écrits qu'une fois tout vérifié.

**Tech Stack:** Go (cobra, testify, `system.Files`, `system.Runner`, pgx, testcontainers, systemd), React 19 + Vite + Tailwind v4 + Vitest.

**Spec:** `docs/superpowers/specs/2026-11-17-reglages-pool-design.md`

## Global Constraints

- Défauts et bornes : taille du pool 10 (1 à 500), réserve 5 (0 à 100), mode `transaction` (`transaction` ou `session`), clients au plus 1000 (10 à 3000), maximum de Postgres 100 (20 à 1000).
- Descripteurs : refus si `clients + total du budget + 100 > 4096` (`--ulimit nofile=4096:4096` de PgBouncer).
- Budget : refus si le total dépasse `max_connections - superuser_reserved_connections - reserved_connections`, sauf si le budget dépassait déjà et que le dépassement diminue strictement ; message « les pools pourraient ouvrir N connexions, Postgres en accepte M ».
- Aucune valeur changée : refus « rien à changer ».
- Clés de basalith.conf : `BASALITH_POOL_TAILLE`, `BASALITH_POOL_RESERVE`, `BASALITH_POOL_MODE`, `BASALITH_POOL_CLIENTS`, `BASALITH_PG_MAX_CONNEXIONS`, écrites seulement hors valeur par défaut (`Put`).
- Demande : JSON strict, 4 Kio au plus, écartée sans rien faire après 2 minutes ; verrou commun attendu 10 s au plus, sinon « occupé : une mise à jour ou une installation est en cours, réessaie dans quelques minutes ».
- Délais : attente de Postgres 60 s sur ce chemin ; `TimeoutStartSec=6min` ; un `en-cours` de plus de 7 minutes est « interrompu » ; la page relit le résultat toutes les 2 s, 7 minutes au plus.
- Résultat : `/var/lib/basalith/pool-resultat.json`, 0640 root:basalith ; états stockés `applique`, `refuse`, `echoue`, `en-cours` ; `interrompu` est calculé, jamais écrit.
- La console n'écrit qu'un chemin de plus : `/run/basalith/pool` ; jamais root, jamais `/etc/basalith`.
- Textes en français, tutoiement (console et CLI) ; `docs/installation.md` au vouvoiement.
- Aucun emoji ni pictogramme Unicode (⌘ et ↵ tolérés), y compris les flèches : écrire « avant » et « après » ; pas de cadratin dans les textes.
- Aucun `style=` dans le JSX (CSP) ; aucun bord ni trait latéral coloré pour un état (actif = fond + texte) ; `web/src/ui/guards.test.ts` et `web/src/ui/source.test.ts` verts.
- Aucun alias, domaine ou détail privé du VPS dans le dépôt : `vps-prod.exemple.fr` dans les exemples, bases `boutique`, `blog`.
- Ne jamais proposer `ufw allow 22/tcp`.
- Ne jamais committer `docs/design/maquettes/config-compte-v1.html` ni les `.DS_Store` : `git add` fichier par fichier.
- Chaque commit se termine par la ligne `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Une anomalie se mesure (requêtes comptées dans le temps, par URL) ; un test ne se modifie jamais pour masquer un symptôme.

## Review Focus

1. Un `en-cours` écrit par `sudo basalith pool set` (source `commande`) ne doit pas passer « interrompu » parce que `basalith-pool-demande.service` est inactif : pour cette source, seule la règle des 7 minutes vaut (T5, T10).
2. Une demande que root ne prend jamais (unité `.path` arrêtée, dossier refusé) : la page cesse d'attendre à 2 min 15 s et dit « Pas de réponse du serveur, rien n'a été fait : regarde « sudo journalctl -u basalith-pool-demande » », et la console accepte une nouvelle demande (T10, T12).
3. basalith.conf modifié à la main et pas encore appliqué (`SettingsDigest` différent) : `ApplyPool` refuse au lieu de réécrire le fichier et le digest, ce qui masquerait la modification (T6).
4. Changement double dont la seconde moitié échoue (maximum monté, puis PgBouncer en échec) : résultat `echoue` qui dit l'état exact (Postgres a le nouveau maximum, PgBouncer l'ancien, basalith.conf inchangé), sans second redémarrage non confirmé (T6).
5. `basalith.conf` de Postgres modifié à la main (ligne `max_connections` ou `work_mem` absente ou en double), ou conteneur arrêté : refus sans rien toucher, « lance d'abord sudo basalith install » (T3).

---

### Task 1 : valeurs, bornes, budget et validation

**Files:**
- Create: `internal/poolsettings/values.go`, `internal/poolsettings/budget.go`, `internal/poolsettings/validate.go`, `internal/poolsettings/testdata/budget-cases.json`
- Modify: `internal/engine/poolreport.go` (`budgetOf` délègue), `internal/engine/poolstats.go` (`MigratePoolSize = poolsettings.MigratePoolSize`)
- Test: `internal/poolsettings/values_test.go`, `internal/poolsettings/budget_test.go`, `internal/poolsettings/validate_test.go`, tests existants de `internal/engine`

**Interfaces:**
- Produces:
  - `type Values struct { PoolSize int \`json:"taille"\`; Reserve int \`json:"reserve"\`; Mode string \`json:"mode"\`; MaxClients int \`json:"clients"\`; MaxConnections int \`json:"maxConnexions"\` }`
  - `func Defaults() Values` : `{10, 5, "transaction", 1000, 100}`
  - `type Bound struct { Min int \`json:"min"\`; Max int \`json:"max"\` }` ; `var Bounds = struct{ PoolSize, Reserve, MaxClients, MaxConnections Bound }{{1,500},{0,100},{10,3000},{20,1000}}` ; `var Modes = []string{"transaction", "session"}`
  - `const MigratePoolSize = 3`, `const PoolerNofile = 4096`, `const NofileMargin = 100`
  - `type Usage struct { Bases []string \`json:"bases"\`; AccountLimits []int \`json:"accountLimits"\`; ExplorerLimits []int \`json:"explorerLimits"\`; SuperuserReserved int \`json:"superuserReserved"\`; Reserved int \`json:"reserved"\` }`
  - `type Budget struct { PerBase, Migrations, Accounts, Explorer, Total, Available, Margin int }` ; `func BudgetOf(v Values, u Usage) Budget` (le calcul actuel de `engine.budgetOf`, `Available = v.MaxConnections - SuperuserReserved - Reserved`)
  - `type Refusal struct { Reason string }` (`Error()` rend `Reason`) ; `func Validate(cur, want Values, u Usage) error` (nil ou `*Refusal`)
  - `func (v Values) PoolerDiffers(o Values) bool` (l'un des quatre réglages de PgBouncer) ; `func (v Values) MaxDiffers(o Values) bool`

- [ ] **Step 1 : tests.** `TestBudgetOf_Cases` lit `testdata/budget-cases.json` (tableau `{ "values", "usage", "total", "available" }`, au moins : 2 bases sans compte à 10/5 et max 100 ⇒ total 46, disponible 97 ; un compte sans plafond (-1) ; un rôle d'explorateur à -1 compté 0 ; `reserved_connections` à 2) et compare `Total` et `Available`. `TestValidate` en table, messages exacts : `taille 0` ⇒ « la taille du pool doit être entre 1 et 500 » ; `reserve 101`, `clients 9`, `maxConnexions 1001` sur le même modèle (« la réserve », « les clients au plus », « le maximum de Postgres ») ; `mode "statement"` ⇒ « le mode doit être transaction ou session » ; plusieurs bornes fausses réunies par « ; » ; `want == cur` ⇒ « rien à changer » ; clients 3000 avec un total de 1000 ⇒ « PgBouncer aurait besoin de 4100 descripteurs de fichier (3000 clients, 1000 connexions des pools, 100 de marge), il en a 4096 : baisse les clients au plus » ; budget 132 pour 97 ⇒ Reason commence par « les pools pourraient ouvrir 132 connexions, Postgres en accepte 97 » ; budget déjà à 140 pour 97 et nouveau à 132 ⇒ nil ; déjà à 140 et nouveau à 150 ⇒ refus. `TestDefaults_InBounds` : chaque valeur de `Defaults()` est dans ses bornes et son mode dans `Modes`.
- [ ] **Step 2 :** `go test ./internal/poolsettings/` : échec (paquet absent).
- [ ] **Step 3 :** implémenter ; ordre des contrôles : bornes et mode, puis « rien à changer », puis descripteurs, puis budget. Le paquet n'importe que la bibliothèque standard et `internal/system`. `engine.budgetOf` construit `poolsettings.Values` depuis `PoolConfig` et `pg.Max`, appelle `BudgetOf` et recopie la décomposition dans `PoolBudget`.
- [ ] **Step 4 :** `go test -race -count=1 ./internal/poolsettings/ ./internal/engine/` vert (les tests existants du budget du moteur passent sans retouche) ; `make lint`.
- [ ] **Step 5 :** commit `feat(pool): valeurs, bornes et budget des réglages du pool`.

### Task 2 : les valeurs font foi dans basalith.conf

**Files:**
- Modify: `internal/config/settings.go` (clés, `Settings.Pool`, `ParseSettings`, `Validate`, `Put`), `internal/config/env.go` (`Load` lit les cinq clés), `internal/pgsetup/tune.go` (`Tune(ram, max)`), `internal/poolersetup/config.go` (`Config.Mode`, `Ini`, `validate`), `internal/install/steps.go` (`stepPostgres`, `stepPooler`), tous les appelants de `pgsetup.Tune(`
- Test: `internal/config/settings_test.go`, `internal/config/env_test.go`, `internal/pgsetup/tune_test.go`, `internal/poolersetup/config_test.go`, `internal/install/reconcile_test.go`, `internal/install/install_test.go`

**Interfaces:**
- Consumes: T1 (`Values`, `Defaults`, `Bounds`, `Modes`).
- Produces:
  - `config.KeyPoolTaille = "BASALITH_POOL_TAILLE"`, `KeyPoolReserve = "BASALITH_POOL_RESERVE"`, `KeyPoolMode = "BASALITH_POOL_MODE"`, `KeyPoolClients = "BASALITH_POOL_CLIENTS"`, `KeyPGMaxConnexions = "BASALITH_PG_MAX_CONNEXIONS"` ; `func PoolKeys() []string` (les cinq, dans cet ordre)
  - `Settings.Pool poolsettings.Values` (`DefaultSettings` : `poolsettings.Defaults()`)
  - `func Tune(ramBytes uint64, maxConnections int) Tuning` (la constante `maxConnections` disparaît)
  - `poolersetup.Config.Mode string` ; `DefaultConfig` : `"transaction"`

- [ ] **Step 1 : tests.** `TestParseSettings_Pool` : les cinq clés lues ; `BASALITH_POOL_TAILLE=abc` ⇒ erreur « BASALITH_POOL_TAILLE vaut « abc » : il faut un entier entre 1 et 500 » (valeur citée tronquée à 20 caractères) ; `=0` ⇒ même message avec « 0 » ; `BASALITH_POOL_MODE=statement` ⇒ « BASALITH_POOL_MODE vaut « statement » : il faut transaction ou session » ; aucune valeur par défaut n'est reprise en silence. `TestPut_PoolOnlyOffDefault` : à leurs défauts, aucune des cinq clés n'est écrite (et une clé présente est retirée) ; hors défaut, écrite. `TestDigest_UnchangedAtDefaults` : `DefaultSettings().Digest()` égal au digest d'un `Settings` construit sans les clés du pool (une installation existante ne voit pas d'écart à la mise à jour). `TestLoad_PoolKeys` : fichier et variable d'environnement. `TestTune_Max` : `Tune(8<<30, 100)` donne les mêmes valeurs qu'avant ; `Tune(1<<30, 1000).WorkMemMB == 4` ; `Tune(8<<30, 200).MaxConnections == 200` et `WorkMemMB` recalculé. `TestIni_Mode` : `pool_mode = session` quand `Mode` vaut session ; `validate` refuse un autre mode. Installeur (fixture existante, faux Runner, vrais fichiers) : `TestRun_PoolFromSettings` et `TestReconcile_KeepsPoolValues` : basalith.conf avec taille 20 et max 200 ⇒ pgbouncer.ini contient `default_pool_size = 20`, basalith.conf de Postgres `max_connections = 200` ; basalith.conf avec une valeur hors bornes ⇒ l'installation s'arrête sur la clé, la valeur lue et les bornes, aucun fichier de pgbouncer ni de Postgres réécrit.
- [ ] **Step 2 :** `go test ./internal/config/ ./internal/pgsetup/ ./internal/poolersetup/ ./internal/install/` : échecs attendus.
- [ ] **Step 3 :** implémenter. `stepPostgres` : `pgsetup.Tune(ram, r.settings.Pool.MaxConnections)` ; `stepPooler` : `c.Mode, c.MaxClientConn, c.DefaultPoolSize, c.ReservePoolSize` depuis `r.settings.Pool`, et son détail dit le mode réel au lieu de « mode transaction » en dur. Le commentaire d'en-tête de `Tuning.Conf()` reste.
- [ ] **Step 4 :** `go test -race -count=1 ./internal/config/ ./internal/pgsetup/ ./internal/poolersetup/ ./internal/install/ ./cmd/basalith/`, `make test-short && make lint`.
- [ ] **Step 5 :** commit `feat(pool): les réglages du pool font foi dans basalith.conf`.

### Task 3 : changer le maximum de Postgres, avec retour en arrière

**Files:**
- Create: `internal/pgsetup/max.go`
- Modify: `internal/pgsetup/container.go` (`Ensure` : retour en arrière si Postgres ne répond pas après un redémarrage), `internal/pgsetup/export_test.go` (délai raccourci)
- Test: `internal/pgsetup/max_test.go` (faux Runner), `internal/pgsetup/integration_test.go`

**Interfaces:**
- Consumes: T2 (`Tune(ram, max)`).
- Produces:
  - `var maxReadyTimeout = 60 * time.Second`
  - `func SetConnLines(conf []byte, maxConnections, workMemMB int) ([]byte, error)` : remplace la valeur des lignes `max_connections` et `work_mem`, chacune présente exactement une fois, sinon erreur
  - `type MaxResult struct { Downtime time.Duration }`
  - `type MaxError struct { Cause, Fix string; State MaxState; Downtime time.Duration }` avec `type MaxState string` : `MaxUntouched = "intact"`, `MaxRolledBack = "ancienne"`, `MaxDown = "arrete"`
  - `func SetMaxConnections(ctx context.Context, r system.Runner, f system.Files, t Tuning, superPassword string) (MaxResult, error)`
  - `func ShowMaxConnections(ctx context.Context, r system.Runner) (int, error)` (`docker exec basalith-postgres psql -U postgres -tAc 'SHOW max_connections'`)

- [ ] **Step 1 : tests (faux Runner).** `TestSetConnLines` : remplace les deux lignes ; ligne absente ou en double ⇒ erreur, fichier rendu nil. `TestSetMaxConnections_RefusesUntouched` : conteneur arrêté, image différente de `ImageDigest`, `PGPORT` différent de `t.Port`, ou fichier sans ligne `max_connections` ⇒ `*MaxError{State: MaxUntouched}`, Cause « Le conteneur Postgres ne correspond pas à ce que Basalith a installé. » ou « Le fichier de configuration de Postgres a été modifié à la main. », Fix « Lance d'abord « sudo basalith install ». », aucun `docker restart` ni écriture. `TestSetMaxConnections_TimeoutRollsBack` : `pg_isready` échoue jusqu'au délai ⇒ ancien fichier réécrit, second redémarrage, `State: MaxRolledBack`, Cause « Postgres n'est pas revenu en 60 s avec max_connections = 200 », Fix commence par « Postgres tourne avec l'ancienne valeur (100). » suivi de la fin du journal (`diagnose`). `TestSetMaxConnections_OtherValue` : Postgres répond mais `SHOW max_connections` rend l'ancienne valeur ⇒ même retour en arrière. `TestSetMaxConnections_RollbackFails` : le second démarrage échoue aussi ⇒ `State: MaxDown`, Cause commence par « Postgres ne redémarre pas : », Fix donne `sudo docker logs basalith-postgres` et `sudo basalith doctor`. `TestEnsure_RestoresWhenNotReady` : `Ensure` qui redémarre pour un fichier changé puis ne voit jamais Postgres prêt remet l'ancien fichier et redémarre une fois de plus (aujourd'hui il ne le fait que si `docker restart` échoue).
- [ ] **Step 2 : tests d'intégration** (ignorés avec `-short`), un conteneur `pgsetup.ImageDigest` avec `PGPORT=5432`, le fichier de `Tune(1<<30, 100).Conf()` monté depuis un dossier temporaire de l'hôte sur `/etc/postgresql/basalith.conf:ro` (`HostConfigModifier`), `-c config_file=…` ; un `system.Runner` de test remplace `basalith-postgres` par le nom du conteneur dans les arguments ; `system.Files{Root: <tmp>}`. `TestSetMaxConnections_Restart` : 100 vers 150 ⇒ `ShowMaxConnections` rend 150, `Downtime > 0`, `work_mem` du fichier recalculé. `TestSetMaxConnections_FailsThenRollsBack` : `Tuning` à `MaxConnections: 2` (sous `superuser_reserved_connections`, Postgres refuse de démarrer) ⇒ `MaxRolledBack`, `ShowMaxConnections` rend 100, le fichier de l'hôte est l'ancien octet pour octet, Fix contient `max_connections`.
- [ ] **Step 3 :** `go test ./internal/pgsetup/` : échecs attendus.
- [ ] **Step 4 :** implémenter `SetMaxConnections` : contrôles (état `running`, image, port) puis `SetConnLines`, écriture 0644 root:root, `docker restart`, attente `maxReadyTimeout`, `ShowMaxConnections` ; tout échec après l'écriture : ancien fichier, `docker restart`, attente `maxReadyTimeout`, puis `MaxRolledBack` ou `MaxDown`. Pas de recréation de conteneur sur ce chemin.
- [ ] **Step 5 :** `go test -race -count=1 ./internal/pgsetup/` (intégration comprise, Docker lancé), `make lint`.
- [ ] **Step 6 :** commit `feat(pgsetup): changer max_connections seul, défait si Postgres ne revient pas`.

### Task 4 : appliquer les réglages de PgBouncer sans coupure

**Files:**
- Create: `internal/poolersetup/apply.go`
- Modify: `internal/testenv/stack.go` (`Stack.PoolerConfDir`, renseigné avec `Options.TLSDir`)
- Test: `internal/poolersetup/apply_test.go`, `internal/poolersetup/integration_test.go`

**Interfaces:**
- Consumes: T2 (`Config.Mode`).
- Produces:
  - `type PoolSettings struct { Mode string; MaxClientConn, DefaultPoolSize, ReservePoolSize int }`
  - `func SetPoolLines(ini []byte, s PoolSettings) ([]byte, error)` : `pool_mode`, `max_client_conn`, `default_pool_size`, `reserve_pool_size`, chacune exactement une fois dans `[pgbouncer]`, sinon erreur
  - `func ShowConfig(ctx context.Context, adminDSN string) (map[string]string, error)` (clé vers `setting`, mot de passe masqué comme `Reload`)
  - `func ApplySettings(ctx context.Context, f system.Files, iniPath, adminDSN string, s PoolSettings) error` : écrit l'ini (0640 root:basalith-pgbouncer, comme `Ensure`), `Reload`, `ShowConfig`, compare les quatre ; échec ⇒ ancien fichier, `Reload`, erreur qui dit « PgBouncer tourne avec les anciens réglages » ou, si ce second RELOAD échoue aussi, « PgBouncer n'a pas relu l'ancien fichier : lance « sudo basalith install » »

- [ ] **Step 1 : tests unitaires.** `TestSetPoolLines` (remplacement, clé absente, clé en double, clé hors de `[pgbouncer]` ignorée) ; `TestApplySettings_RestoresOnMismatch` (faux `Reload` et `ShowConfig` injectés par variables du paquet, comme `reloadFn`) : valeur relue différente ⇒ ancien fichier remis, second RELOAD, erreur.
- [ ] **Step 2 : test d'intégration** `TestApplySettings_Reload` : `testenv.StartStackWith(t, Options{TLSDir: …})`, un client connecté avant, `ApplySettings` vers taille 7, réserve 2, `session`, clients 500 ⇒ `SHOW CONFIG` rend ces quatre valeurs, le client connecté avant répond toujours à `SELECT 1` (aucune coupure).
- [ ] **Step 3 :** `go test ./internal/poolersetup/` : échecs attendus.
- [ ] **Step 4 :** implémenter.
- [ ] **Step 5 :** `go test -race -count=1 ./internal/poolersetup/ ./internal/testenv/`, `make lint`.
- [ ] **Step 6 :** commit `feat(poolersetup): réglages du pool relus par RELOAD et vérifiés`.

### Task 5 : la demande, le résultat et l'état lu dans les fichiers

**Files:**
- Create: `internal/poolsettings/request.go`, `internal/poolsettings/result.go`, `internal/poolsettings/current.go`
- Test: `internal/poolsettings/request_test.go`, `internal/poolsettings/result_test.go`, `internal/poolsettings/current_test.go`

**Interfaces:**
- Consumes: T1 (`Values`), `poolersetup.ParseIni`, `poolersetup.IniPath`, `pgsetup.ConfPath`.
- Produces:
  - `const TempDir = "/run/basalith/pool"`, `SpoolDir = TempDir + "/demandes"`, `ResultPath = "/var/lib/basalith/pool-resultat.json"`, `MaxRequestSize = 4096`, `MaxRequestAge = 2 * time.Minute`, `RunningFor = 7 * time.Minute`
  - `type Digests struct { Ini string \`json:"pgbouncer"\`; Postgres string \`json:"postgres"\` }` (SHA-256 hexadécimal des octets lus)
  - `type Request struct { ID string \`json:"id"\`; At time.Time \`json:"at"\`; Want Values \`json:"valeurs"\`; Digests Digests \`json:"empreintes"\`; Restart bool \`json:"restart,omitempty"\` }`
  - `func ParseRequest(raw []byte, now time.Time) (Request, error)` : strict (`DisallowUnknownFields`, rien après l'objet), 4 Kio au plus, ID 32 hexadécimaux, `now-At` dans `[-5 s, MaxRequestAge]`, empreintes de 64 hexadécimaux, mode non vide
  - `type State string` : `StateApplied = "applique"`, `StateRefused = "refuse"`, `StateFailed = "echoue"`, `StateRunning = "en-cours"`, `StateInterrupted = "interrompu"` (jamais écrit)
  - `type Result struct { ID string \`json:"id"\`; Source string \`json:"source"\` ("console" ou "commande"); State State \`json:"state"\`; Message string \`json:"message"\`; Before *Values \`json:"avant,omitempty"\`; After *Values \`json:"apres,omitempty"\`; Restart bool \`json:"restart"\`; DowntimeSeconds float64 \`json:"coupureSecondes,omitempty"\`; Started time.Time \`json:"debut"\`; At time.Time \`json:"at"\` }`
  - `func ReadResult(f system.Files) (Result, bool, error)` (fichier ordinaire, 64 Kio au plus ; absent ⇒ `false`, sans erreur) ; `func WriteResult(f system.Files, r Result) error` (atomique, 0640 root:basalith, `Message` tronqué à 1000 caractères)
  - `func (r Result) Interrupted(now time.Time, serviceActive bool) bool` : `en-cours` et (`now - Started > RunningFor`, ou source `console` et service inactif)
  - `type Current struct { Values Values; Digests Digests }` ; `func ReadCurrent(f system.Files) (Current, error)` : `poolersetup.IniPath` (fichier ordinaire, 64 Kio) et `max_connections` de `pgsetup.ConfPath`

- [ ] **Step 1 : tests.** `TestParseRequest` en table : valide ; champ inconnu, plus de 4096 octets, texte après l'objet, ID non hexadécimal, demande de 2 min 1 s, datée de +10 s, empreinte courte ⇒ refus, message sans le contenu reçu. `TestResult_RoundTrip` : 0640, groupe basalith, message de 1200 caractères tronqué à 1000. `TestInterrupted` : console, en-cours depuis 1 min, service inactif ⇒ vrai ; commande, en-cours depuis 1 min, service inactif ⇒ faux ; commande depuis 7 min 1 s ⇒ vrai ; `applique` ⇒ toujours faux. `TestReadCurrent` : valeurs et empreintes d'un ini et d'un basalith.conf de test ; un octet changé change l'empreinte ; fichier absent ⇒ erreur qui dit « lance « sudo basalith install » ».
- [ ] **Step 2 :** `go test ./internal/poolsettings/` : échecs attendus.
- [ ] **Step 3 :** implémenter.
- [ ] **Step 4 :** `go test -race -count=1 ./internal/poolsettings/`, `make lint`.
- [ ] **Step 5 :** commit `feat(pool): format des demandes et du résultat`.

### Task 6 : l'application, sous le verrou

**Files:**
- Create: `internal/install/pool.go`, `internal/engine/poolusage.go`
- Modify: `internal/install/install.go` (hooks `poolUsage`, `applyPooler`, `setMax`), `internal/engine/poolreport.go` (les requêtes des bases et des rôles extraites pour être partagées)
- Test: `internal/install/pool_test.go`, `internal/engine/poolusage_test.go` (testenv), `internal/install/pool_integration_test.go` (testenv)

**Interfaces:**
- Consumes: T1 (`Validate`, `Refusal`), T2 (`Settings.Pool`, `Tune`), T3 (`SetMaxConnections`, `MaxError`), T4 (`ApplySettings`), T5 (`Request`, `Result`, `ReadCurrent`, `WriteResult`).
- Produces:
  - `func (e *Engine) PoolUsage(ctx context.Context) (poolsettings.Usage, error)` : bases de projets, plafonds des comptes (hors comptes en suppression), plafonds des rôles de l'explorateur, `superuser_reserved_connections`, `reserved_connections`
  - `type PoolChange struct { ID, Source string; Want poolsettings.Values; Digests *poolsettings.Digests (nil pour la commande); Restart bool; Journal io.Writer }`
  - `func (i *Installer) ApplyPool(ctx context.Context, ch PoolChange) poolsettings.Result` : le verrou commun est tenu par l'appelant ; écrit lui-même le résultat `en-cours` puis le résultat final, et une ligne dans `ch.Journal`

- [ ] **Step 1 : tests unitaires** (fixture de l'installeur, hooks factices) :
  - installation pas terminée ⇒ `refuse` « l'installation n'est pas terminée : relance « sudo basalith install » » ;
  - `SettingsDigest` différent du digest de basalith.conf ⇒ `refuse` « basalith.conf a des modifications pas encore appliquées : lance d'abord « sudo basalith install » », rien écrit ;
  - empreintes différentes de `ReadCurrent` ⇒ `refuse` « les réglages ont changé depuis l'ouverture de la page, recharge-la » ;
  - maximum changé sans `Restart` ⇒ `refuse` « le maximum de Postgres change : la demande doit confirmer le redémarrage » ;
  - `Validate` refuse ⇒ `refuse` avec sa raison, aucun hook d'application appelé ;
  - `poolUsage` en erreur ⇒ `echoue` « Postgres ne répond pas : rien n'est changé » ;
  - un `en-cours` (avec `Started`, `Before`, `Restart`) est écrit avant tout appel d'application ;
  - ordre : maximum qui monte ⇒ `setMax` puis `applyPooler` ; qui baisse ⇒ `applyPooler` puis `setMax` ; seul PgBouncer changé ⇒ `setMax` jamais appelé ;
  - succès ⇒ `applique` « Réglages appliqués » (« ; Postgres coupé 4,2 s » avec redémarrage), `After` rempli, basalith.conf réécrit (0640 root:basalith) avec les seules clés hors défaut, `SettingsDigest` mis à jour, puis `module enable` n'est pas refusé (`errPendingEdit`) ;
  - `setMax` en `MaxRolledBack` ⇒ `echoue` avec Cause et Fix, basalith.conf et digest inchangés ;
  - maximum monté puis `applyPooler` en erreur ⇒ `echoue` « Postgres a redémarré avec max_connections = 200 ; PgBouncer n'a pas pris les nouveaux réglages : <cause>. basalith.conf garde les anciennes valeurs : le prochain « sudo basalith install » remettra 100. », aucun second `setMax` ;
  - journal : une ligne « pool, console, demande 1a2b3c4d : avant taille=10 reserve=5 mode=transaction clients=1000 max_connections=100 ; après taille=20 … ; résultat applique » (source `commande` : « pool, commande : … »), sans mot de passe.
- [ ] **Step 2 : tests d'intégration** (testenv, ignorés avec `-short`) : `TestPoolUsage` (deux projets créés, un compte à 5, un compte sans plafond ⇒ `Usage` attendu, et `BudgetOf` égal au `Budget` de `Engine.Pool` pour la même base) ; `TestApplyPool_BudgetRefused` (taille 60 pour deux bases avec max 100 ⇒ `refuse` qui commence par « les pools pourraient ouvrir ») ; `TestApplyPool_StaleDigest` (pgbouncer.ini modifié après `ReadCurrent` ⇒ `refuse`, fichier non réécrit).
- [ ] **Step 3 :** `go test ./internal/install/ ./internal/engine/ -run 'Pool'` : échecs attendus.
- [ ] **Step 4 :** implémenter ; `Tune(ram, want.MaxConnections)` avec `i.ram()` et le port de Postgres des réglages ; le mot de passe du superutilisateur et les DSN viennent de `config.Load(config.DefaultFile)`.
- [ ] **Step 5 :** `go test -race -count=1 ./internal/install/ ./internal/engine/`, `make test-short && make lint`.
- [ ] **Step 6 :** commit `feat(pool): application des réglages sous le verrou, basalith.conf écrit en dernier`.

### Task 7 : dossier des demandes et unité root

**Files:**
- Modify: `internal/units/spool.go` (dossiers paramétrés), `internal/units/units.go` (unités, console), `internal/units/testdata/` (golden `basalith-pool-demande.path`, `basalith-pool-demande.service`, `basalith-console.service`), `internal/install/steps.go` (`EnableNow` de l'étape 7), `internal/install/health.go` (`coreUnits`, `withSpool`), `internal/upgrade/upgrade.go` (`ForgottenUnits`, `StoppedOnRollback`)
- Test: tests existants de ces paquets et golden

**Interfaces:**
- Produces:
  - `units.PoolDropDir = "/run/basalith/pool"`, `units.PoolSpoolDir = PoolDropDir + "/demandes"`, `units.PoolDemandePath = "basalith-pool-demande.path"`, `units.PoolDemandeService = "basalith-pool-demande.service"` (libellé « Demandes de la console pour le pool »)
  - `type SpoolPaths struct { Temp, Requests string }` ; `var AlertesSpool, PoolSpool SpoolPaths` ; `func OpenSpoolAt(f system.Files, ids SpoolIDs, p SpoolPaths) (*Spool, error)` (`OpenSpool` devient `OpenSpoolAt(…, AlertesSpool)`)
  - `func PoolDemandeUnits() (path, service []byte)`

- [ ] **Step 1 : tests.** Golden `.path` : `DirectoryNotEmpty=/run/basalith/pool/demandes`, `Unit=basalith-pool-demande.service`, `MakeDirectory=no`, `After=systemd-tmpfiles-setup.service`. Golden service : `Type=oneshot`, `User=root`, `ExecStart=… pool demande`, `After=docker.service`, `TimeoutStartSec=6min`, `StartLimitIntervalSec=60`, `StartLimitBurst=30`, `ProtectSystem=strict`, `ProtectHome=read-only`, `ReadWritePaths=/etc/basalith /var/lib/basalith -/run/basalith/pool`, `CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE`, `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6`, `PrivateTmp`, `PrivateDevices`, `NoNewPrivileges`. Console : `ReadWritePaths` gagne exactement `-/run/basalith/pool`. `SpoolTmpfiles()` gagne `d /run/basalith/pool 1730 root basalith -` et `d /run/basalith/pool/demandes 1730 root basalith -`. `EnsureSpool` remplace aussi ce qui occupe les deux nouveaux chemins sans être un dossier de root. `OpenSpoolAt(…, PoolSpool)` refuse un lien et un mauvais propriétaire comme pour les alertes. `Names()`, `WriteUnits`, `ForgottenUnits` contiennent les deux unités ; `StoppedOnRollback` contient la `.path` ; étape 7 : `EnableNow` de `PoolDemandePath` ; doctor : `.path` absente ou inactive = échec du groupe des services du cœur ; dossier du pool refusé = remarque non bloquante sur la ligne de la console, qui nomme la page Pool. Tests existants des alertes inchangés et verts.
- [ ] **Step 2 :** `go test ./internal/units/ ./internal/install/ ./internal/upgrade/ ./internal/uninstall/` : échecs attendus.
- [ ] **Step 3 :** implémenter (commentaire de l'unité : pourquoi elle est séparée de celle des alertes, et l'accès au socket Docker).
- [ ] **Step 4 :** `go test -race -count=1` sur ces paquets, `make test-short && make lint`.
- [ ] **Step 5 :** commit `feat(pool): unité de demande et dossier de dépôt du pool`.

### Task 8 : les commandes `pool demande`, `pool set` et `pool show`

**Files:**
- Create: `internal/cli/spool.go` (lecture partagée du dossier, extraite de `alertes_demande.go`), `internal/cli/pool.go`, `cmd/basalith/pool.go`
- Modify: `internal/cli/alertes_demande.go` (utilise `spool.go`), `internal/cli/root.go` (`Deps.Pool`, `Deps.PoolDemandes`, commande ajoutée), `docs/installation.md` (section « Les réglages du pool »)
- Test: `internal/cli/pool_test.go`, `internal/cli/alertes_demande_test.go` (inchangé, vert)

**Interfaces:**
- Consumes: T5 (`ParseRequest`, `WriteResult`, `SpoolDir`, `MaxRequestAge`), T6 (`PoolChange`, `ApplyPool`), T7 (`OpenSpoolAt`, `PoolSpool`).
- Produces:
  - `type spoolReader struct { spool *units.Spool; owner uint32; maxSize int64; maxAge time.Duration; now func() time.Time; log io.Writer }` ; `func (s spoolReader) collect() []pendingRequest` (lecture par descripteur, suppression de tout ce qui est dans le dossier, temporaires abandonnés balayés)
  - `type PoolService interface { Show(ctx context.Context) (PoolShow, error); Apply(ctx context.Context, ch install.PoolChange) poolsettings.Result }` ; `type PoolShow struct { Values poolsettings.Values; FromFile map[string]bool }` (clé de `config.PoolKeys()` vers « présente dans basalith.conf »)
  - `type PoolDemandes struct { Files system.Files; Owner uint32 }`
  - `Deps.Pool func() (PoolService, func(), error)`, `Deps.PoolDemandes func() (PoolDemandes, error)`

- [ ] **Step 1 : tests.**
  - `pool show` : « Taille du pool : 10 (défaut) », « Maximum de Postgres : 200 (basalith.conf) », une ligne par réglage dans l'ordre de la page.
  - `pool set` sans root ⇒ « lance la commande avec sudo », code 1 ; sans option ⇒ « rien à changer : donne au moins une option (--taille, --reserve, --mode, --clients, --max-connexions) » ; affiche un tableau avant et après, puis « Continuer ? [o/N] » ; avec `--max-connexions`, la question est précédée de « Postgres va redémarrer : toutes les bases seront coupées quelques secondes. » ; réponse vide ⇒ rien appliqué ; `--yes` saute la question ; `Apply` reçoit `Source: "commande"`, `Restart` vrai seulement avec `--max-connexions`, `Digests` nil ; résultat `refuse` ou `echoue` ⇒ message et code 1 ; verrou tenu ⇒ refus de `takeLock` habituel.
  - `pool demande` : demande valide ⇒ `Apply` avec `Source: "console"`, l'ID, les empreintes, `Restart` ; demande de 2 min 1 s ⇒ supprimée, aucun appel, aucun résultat ; demande illisible avec ID lisible ⇒ résultat `refuse` avec la raison ; verrou tenu plus de 10 s ⇒ résultat `refuse` « occupé : une mise à jour ou une installation est en cours, réessaie dans quelques minutes », rien appliqué ; lien, autre propriétaire ou plus de 4 Kio ⇒ supprimé sans être lu ; deux demandes ⇒ traitées par date, une à une ; dossier refusé ⇒ code 0, rien lu ; la commande est cachée.
- [ ] **Step 2 :** `go test ./internal/cli/ -run 'Pool|Demande'` : échecs attendus.
- [ ] **Step 3 :** implémenter ; `cmd/basalith/pool.go` branche l'installeur de la machine ; journal : `pool demande` écrit sur la sortie d'erreur (journal de l'unité), `pool set` sur `log/syslog` avec l'étiquette `basalith-pool` (échec d'ouverture ignoré). `docs/installation.md` : la commande, ce que coûte chaque réglage, la confirmation, et la limite du retour à une version précédente.
- [ ] **Step 4 :** `go test -race -count=1 ./internal/cli/ ./cmd/basalith/`, `make test-short && make lint`.
- [ ] **Step 5 :** commit `feat(pool): commandes pool set, pool show et pool demande`.

### Task 9 : doctor signale un écart

**Files:**
- Modify: `internal/install/health.go` (`HealthDeps.PoolLive`, `checkPool`), `cmd/basalith/health.go` (branchement)
- Test: `internal/install/health_test.go`

**Interfaces:**
- Consumes: T2 (`Settings.Pool`), T3 (`ShowMaxConnections`), T4 (`ShowConfig`).
- Produces: `HealthDeps.PoolLive func(ctx context.Context) (poolsettings.Values, error)` (nil : contrôle absent) ; ligne `ID "pool"`, titre « Réglages du pool », placée juste après les conteneurs, jamais bloquante.

- [ ] **Step 1 : tests.** Valeurs égales ⇒ OK « appliqués tels que basalith.conf les donne » ; `default_pool_size` à 10 pour 20 attendu ⇒ échec non bloquant, détail « PgBouncer applique default_pool_size = 10, basalith.conf dit 20 », Fix « Lance « sudo basalith install » pour appliquer basalith.conf, ou « sudo basalith pool set » pour changer la valeur. » ; écart de `max_connections` nommé de même ; `PoolLive` en erreur ⇒ remarque non bloquante « réglages en place non lus » ; un module désactivé n'y change rien ; `Blocked` reste faux.
- [ ] **Step 2 :** `go test ./internal/install/ -run Health` : échec.
- [ ] **Step 3 :** implémenter.
- [ ] **Step 4 :** `go test -race -count=1 ./internal/install/ ./cmd/basalith/`, `make lint`.
- [ ] **Step 5 :** commit `feat(doctor): écart entre basalith.conf et les réglages du pool en place`.

### Task 10 : l'API des réglages

**Files:**
- Create: `internal/api/poolsettings.go`, `internal/api/spool.go` (dépôt partagé, extrait de `depositAlertesRequest`), `internal/console/poolsettings.go`
- Modify: `internal/api/api.go` (`Deps.PoolSettings`, enregistrement), `internal/api/alertes.go` (utilise `spool.go`), `internal/console/run.go` (branchement, `systemctl show`)
- Test: `internal/api/poolsettings_test.go`, `internal/console/poolsettings_test.go`, `internal/api/alertes_test.go` (inchangé, vert)

**Interfaces:**
- Consumes: T1 (`Validate`, `Bounds`, `Modes`, `PoolerNofile`), T5 (`ReadCurrent`, `ReadResult`, `Interrupted`, `Request`, `TempDir`, `SpoolDir`, `MaxRequestAge`), T6 (`Engine.PoolUsage`).
- Produces:
  - `func depositRequest(f system.Files, tempDir, spoolDir, id string, data []byte) error`
  - `type PoolSettingsService interface { Settings(ctx context.Context) (PoolSettingsView, error); Submit(ctx context.Context, in PoolSettingsInput) (string, error) }` ; `var ErrPoolPending = errors.New("demande_en_cours")`
  - `GET /api/v1/pool/settings` ⇒ 200 `{ "values": Values|null, "bounds": { "taille", "reserve", "clients", "maxConnexions" }, "modes": [...], "nofile": 4096, "digests": Digests|null, "usage": Usage|null, "host": "vps-prod.exemple.fr", "last": Result|null, "pending": "<id>"|null }` (`last.state` vaut `interrompu` quand `Interrupted`)
  - `POST /api/v1/pool/settings` corps `{ "valeurs": Values, "empreintes": Digests, "restart": bool }` ⇒ 202 `{ "id": "<32 hex>" }` ; 400 `{ "error": "reglages_refuses", "message": "<raison>" }` ; 400 `demande_invalide` (forme) ; 409 `demande_en_cours`

- [ ] **Step 1 : tests.** GET : fichiers illisibles ⇒ `values: null` et 200 ; Postgres injoignable ⇒ `usage: null` et 200 ; résultat `en-cours` de source console, service inactif ⇒ `interrompu` ; de source commande ⇒ `en-cours`. POST : corps de plus de 4 Kio, champ inconnu ⇒ 400 `demande_invalide` ; `Validate` refuse ⇒ 400 avec la raison exacte ; empreintes périmées ⇒ 400 « les réglages ont changé depuis l'ouverture de la page, recharge-la » ; maximum changé sans `restart` ⇒ 400 ; succès ⇒ fichier temporaire « . » dans `TempDir` (0600) renommé dans `SpoolDir`, `id` 32 hexadécimaux, `at` maintenant, lisible par `ParseRequest` ; second POST avant résultat ⇒ 409 ; résultat `en-cours` non interrompu déposé par la commande ⇒ 409 ; après le résultat final portant l'`id`, ou 2 min 15 s sans aucun résultat pour cet `id`, ou résultat `interrompu` ⇒ accepté ; session et CSRF exigés comme les autres routes ; route hors de `/projects/{name}`. Console : `systemctl show -p ActiveState --value basalith-pool-demande.service` ; `active`, `activating`, `deactivating` ⇒ actif ; erreur ⇒ actif (seule la règle des 7 minutes vaut). Tests des alertes inchangés et verts.
- [ ] **Step 2 :** `go test ./internal/api/ ./internal/console/ -run 'PoolSettings|Alertes'` : échecs attendus.
- [ ] **Step 3 :** implémenter (validation complète côté console avant dépôt, la même que root).
- [ ] **Step 4 :** `go test -race -count=1 ./internal/api/ ./internal/console/`, `make test-short && make lint`.
- [ ] **Step 5 :** commit `feat(api): réglages du pool, lecture et dépôt des demandes`.

### Task 11 : maquette du bloc Réglages

**Files:**
- Create: `docs/design/maquettes/reglages-pool-v1.html`

- [ ] **Step 1 :** écrire une page HTML statique, sans ressource externe, aux couleurs des jetons de `web/src/index.css` (bg #15171a, surface #1b1e22, line #252a2f, t1 #e8eaec, t2 #a9b0b7, t3 #8a929a, brand #a3c27a, brand-solid #3a5424, warn #e0b64a, err #e5604f), polices `"Instrument Sans Variable"` et `"JetBrains Mono Variable"` avec leurs replis, montrant, chacun titré :
  1. le bloc en lecture, avec « Modifier » et « Changer le maximum » ;
  2. l'édition des quatre réglages de PgBouncer, budget recalculé sous les champs « les pools pourraient ouvrir 83 connexions sur 97 » ;
  3. la même édition en dépassement : « les pools pourraient ouvrir 132 connexions, Postgres en accepte 97 », « Appliquer » désactivé ;
  4. le mode `session` choisi, avec ce qu'il coûte ;
  5. le panneau « Changer le maximum » : toutes les bases coupées quelques secondes (`boutique`, `blog`), le champ du nom d'hôte, « Redémarrer Postgres » inactif, puis actif avec `vps-prod.exemple.fr` saisi ;
  6. les états après envoi : en cours (« Postgres redémarre »), appliqué, refusé avec la raison, échoué avec la fin du journal et l'état final, interrompu avec `sudo basalith pool show` et `sudo basalith doctor` ;
  7. le nouveau texte de bas de bloc.
- [ ] **Step 2 :** vérifier : `rg -n '[\x{1F300}-\x{1FAFF}\x{2600}-\x{27BF}\x{2190}-\x{21FF}\x{2014}]' docs/design/maquettes/reglages-pool-v1.html` ne rend rien ; aucune règle `border-left`, `border-right` ni `box-shadow` colorée pour un état ; aucun `<script src` ni `<link` externe.
- [ ] **Step 3 : montrer la maquette au porteur et attendre son accord.** Ouvrir le fichier dans le navigateur, donner une capture à 1440 px et à 390 px, et s'arrêter. Aucune tâche suivante ne commence sans accord explicite ; chaque retour est reporté dans la maquette puis remontré.
- [ ] **Step 4 :** une fois l'accord donné, commit `docs(design): maquette des réglages du pool` (`git add docs/design/maquettes/reglages-pool-v1.html` seul).

### Task 12 : le bloc Réglages de la page Pool

**Files:**
- Create: `web/src/pages/pool/settingsBudget.ts`, `web/src/pages/pool/usePoolSettings.ts`, `web/src/pages/pool/RestartPanel.tsx`, `web/src/pages/pool/SettingsOutcome.tsx`
- Modify: `web/src/pages/pool/PoolSettings.tsx`, `web/src/pages/pool/PoolPage.tsx` (« Postgres redémarre » au lieu de l'erreur de lecture), `web/src/api-types.ts`, `web/src/pages/pool/fixtures.ts`, `CHANGELOG.md`
- Test: `web/src/pages/pool/settingsBudget.test.ts`, `web/src/pages/pool/PoolSettings.test.tsx`, `web/src/pages/pool/PoolPage.test.tsx`

**Interfaces:**
- Consumes: T10 (routes et formes JSON), T11 (maquette approuvée).
- Produces:
  - `api-types.ts` : `PoolValues`, `PoolUsage`, `PoolBound`, `PoolResult` (avec `state: "applique" | "refuse" | "echoue" | "en-cours" | "interrompu"`), `PoolSettingsView`
  - `budgetWith(v: PoolValues, u: PoolUsage): { total: number; available: number }` et `refusalOf(cur: PoolValues, want: PoolValues, u: PoolUsage, view: PoolSettingsView): string | null` (mêmes règles et mêmes messages que `poolsettings.Validate`)
  - `usePoolSettings(): { view: PoolSettingsView | null; error: string | null; submit(want: PoolValues, restart: boolean): Promise<void>; phase: "idle" | "sending" | "waiting" | "done" | "lost"; restarting: boolean }`

- [ ] **Step 1 : tests.**
  - `settingsBudget.test.ts` lit `../internal/poolsettings/testdata/budget-cases.json` depuis le disque et retrouve chaque `total` et `available` (même fichier que le test Go : les deux calculs ne peuvent pas diverger) ; `refusalOf` rend les messages de T1 mot pour mot, dont l'exception du dépassement qui diminue.
  - Lecture : les cinq réglages, « Modifier » et « Changer le maximum » ; le texte de bas de bloc ne dit plus « Lecture seule ».
  - « Modifier » : quatre champs (taille, réserve, mode, clients), jamais le maximum ; budget sous les champs « les pools pourraient ouvrir 83 connexions sur 97 », recalculé à la saisie ; dépassement ⇒ « Appliquer » désactivé et le chiffre ; borne dépassée ⇒ désactivé avec le message ; mode `session` ⇒ « En session, chaque client garde sa connexion au serveur tant qu'il reste connecté : le pool se remplit plus vite. » ; « Annuler » rend la lecture ; envoi ⇒ `POST` avec `restart: false`.
  - « Changer le maximum » : un seul champ ; le panneau nomme chaque base de `usage.bases` ; « Redémarrer Postgres » inactif tant que le champ n'est pas exactement `vps-prod.exemple.fr` (« VPS-prod.exemple.fr » et « vps-prod.exemple.fr  » ne suffisent pas) ; envoi ⇒ `restart: true` ; les deux formulaires ne sont jamais ouverts ensemble.
  - Après envoi (faux minuteurs) : une lecture de `/api/v1/pool/settings` toutes les 2 s ; arrêt au premier état final portant l'`id` ; « Appliqué », le refus ou l'échec avec son message ; 7 minutes sans état final ⇒ « interrompu » avec `sudo basalith pool show` et `sudo basalith doctor` ; 2 min 15 s sans aucun résultat pour l'`id` ⇒ « Pas de réponse du serveur, rien n'a été fait : regarde « sudo journalctl -u basalith-pool-demande » » ; 409 ⇒ « Une demande est déjà en cours : attends son résultat. » ; 400 ⇒ le message reçu.
  - Pendant un `en-cours` avec redémarrage, une lecture du pool en échec affiche « Postgres redémarre » et non l'erreur.
  - Comptage : au repos, sur 20 s, une seule lecture de `/api/v1/pool/settings` (deux sous StrictMode) en plus des lectures du pool toutes les 10 s ; pendant l'attente, 10 lectures en 20 s ; après l'état final, plus aucune.
  - Aucun `style=`, aucun trait coloré (gardes `guards.test.ts` et `source.test.ts`).
- [ ] **Step 2 :** `cd web && npx vitest run src/pages/pool src/ui` : échecs attendus.
- [ ] **Step 3 :** implémenter fidèlement à la maquette approuvée ; `CHANGELOG.md` : la fonction, et la limite « revenir à une version précédente de Basalith remet les valeurs par défaut du pool à la réconciliation suivante ; basalith doctor le signale une fois revenu à cette version ».
- [ ] **Step 4 :** `cd web && npx vitest run && npx tsc -b && npx eslint . && npm run build` vert ; `make test-short && make lint`.
- [ ] **Step 5 :** commit `feat(console): réglages du pool modifiables depuis la page Pool`.

### Vérification finale

- [ ] `make test` (intégration comprise) et `cd web && npx vitest run && npx tsc -b && npm run build`.
- [ ] Console lancée sur une base : depuis la page Pool de chaque base, compter les requêtes par URL sur 20 s au repos puis pendant une demande (réseau du navigateur) ; plus d'une lecture des réglages au repos, ou des `?_rsc=` ou lectures en boucle, est une anomalie à expliquer, pas à masquer.
- [ ] Sur une VM de test (jamais le VPS de production sans accord) : `sudo basalith install`, puis depuis la console taille 20 (appliqué, aucune coupure), maximum 150 (coupure mesurée), maximum 120 avec `sudo systemctl kill basalith-pool-demande.service` pendant l'attente (la page dit « interrompu », `sudo basalith pool show` et `doctor` disent l'état réel, une nouvelle demande est acceptée), `sudo basalith upgrade` qui garde 20 et 150, `sudo basalith doctor` sans écart.
- [ ] Captures à 1440 px et 390 px du bloc dans chaque état, comparées à la maquette.
