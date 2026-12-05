# Mises à jour sans coupure : plan d'exécution

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Une mise à jour de Basalith ne recrée plus PgBouncer quand il n'a pas changé, et un redémarrage de Postgres se fait PgBouncer en pause : les applications attendent, aucune connexion n'est refusée.

**Architecture:** L'étiquette de l'image PgBouncer devient une empreinte du contenu de `deploy/pgbouncer`. `pgsetup` définit une interface `Pauser` appelée juste avant d'arrêter Postgres ; `poolersetup` l'implémente par la console d'administration de PgBouncer (`PAUSE`, puis `RECONNECT` et `RESUME`). L'installation branche l'une sur l'autre et le rapport de mise à jour dit si la pause a servi.

**Tech Stack:** Go, pgx (console d'administration de PgBouncer en protocole simple), Docker, testify, testenv (Postgres et PgBouncer réels).

**Spec:** `docs/superpowers/specs/2026-11-19-mises-a-jour-sans-coupure-design.md`

## Global Constraints

- Textes affichés et commentaires du code en anglais ; jamais de tiret cadratin ; jamais d'emoji ni de pictogramme Unicode (sauf les ✓ et ⚠ déjà en usage dans la sortie).
- Délai de la pause : 30 secondes (`pauseTimeout`), réglable par les tests seulement.
- Après un `PAUSE` réussi, `RESUME` est envoyé sur tous les chemins de sortie, annulation du contexte comprise (`context.WithoutCancel` et un délai propre de 15 s).
- Si la pause échoue au délai : `RESUME`, Postgres n'est pas touché, l'ancien `basalith.conf` est remis, la mise à jour échoue avec un `*pgsetup.StartError` qui nomme les connexions qui bloquent (utilisateur, base, adresse, depuis quand).
- Pas de PgBouncer en marche, ou mot de passe d'administration illisible : pas de pause, Postgres redémarre comme aujourd'hui, sans erreur.
- Aucune erreur ni sortie ne contient le mot de passe `pgbouncer_admin` (réutiliser `scrub`).
- Les connexions directes à Postgres (console, moteur, sauvegardes) restent hors champ.
- Commits terminés par `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>` ; `git add` fichier par fichier ; ne jamais ajouter `docs/design/maquettes/config-compte-v1.html` ni les `.DS_Store`.

## Review Focus

1. Un nouveau client qui se connecte pendant la pause (son mot de passe passe par `auth_query`, donc par Postgres) entre après la reprise, sans erreur. Test : Task 2, `TestPause_NewClientDuringPause`.
2. Ctrl-C pendant le redémarrage de Postgres : PgBouncer reprend quand même. Test : Task 3, `TestEnsure_ResumesOnCancel`.
3. Une session de migration ouverte (mode session) ou un client « idle in transaction » bloque la pause : l'erreur le nomme et Postgres n'est pas touché. Test : Task 2, `TestPause_BlockedByOpenTransaction` ; Task 3, `TestEnsure_PauseBlockedTouchesNothing`.
4. PgBouncer arrêté, absent, ou `userlist.txt` illisible : redémarrage ordinaire, pas d'erreur. Test : Task 2, `TestNewPauser_NoPoolerIsNoop`.
5. Retour arrière vers un ancien binaire : il ne connaît que l'étiquette par version, il recrée PgBouncer une fois. Accepté ; écrit dans le CHANGELOG (Task 4), pas de test.

---

### Task 1: Étiquette d'image par contenu

**Files:**
- Modify: `internal/poolersetup/config.go:161-162` (`ImageTag`)
- Modify: `internal/poolersetup/container.go:193-350` (`Ensure`, nouvelle aide `imageID`)
- Modify: `internal/install/install.go:141` (type du crochet `pooler`), `internal/install/steps.go:678` (appel)
- Modify: `internal/testenv/stack.go:183,277-296` (utiliser `poolersetup.ImageTag()`, supprimer `contentHash`)
- Test: `internal/poolersetup/config_test.go`, `internal/poolersetup/container_test.go`, tests de `internal/install` qui fournissent un faux `pooler`

**Interfaces:**
- Produces: `func ImageTag() string` → `"basalith/pgbouncer:" + 12 premiers caractères hexadécimaux du sha256` du contenu de `deploy.PgBouncer` (chemin, `\x00`, longueur, `\x00`, octets, fichiers dans l'ordre de `fs.WalkDir` : le calcul actuel de `testenv.contentHash`).
- Produces: `func Ensure(ctx context.Context, r system.Runner, f system.Files, c Config, authPassword, adminPassword string, uid, gid int) (Result, error)` : le paramètre `version` disparaît, ainsi que l'erreur « empty PgBouncer image version ».

- [ ] **Step 1: Write the failing tests**

`config_test.go`, remplacer `TestImageTag` :
```go
func TestImageTag_FollowsContent(t *testing.T) {
	tag := poolersetup.ImageTag()
	assert.Regexp(t, `^basalith/pgbouncer:[0-9a-f]{12}$`, tag)
	assert.Equal(t, tag, poolersetup.ImageTag()) // stable
}
```
`container_test.go` (faux runner existant) :
- `TestEnsure_SameTagNoRecreate` : conteneur en marche sur `ImageTag()` ; aucun `stop`, `rm`, `run`, `restart` ; un `RELOAD` ; `res.Recreated == false`.
- `TestEnsure_OldTagSameImageIDNoRecreate` : conteneur sur `basalith/pgbouncer:a48a090`, `docker inspect -f {{.Image}} basalith-pgbouncer` et `docker image inspect -f {{.Id}} <ImageTag()>` rendent le même `sha256:…` ; pas de recréation, un `RELOAD`.
- `TestEnsure_OldTagOtherImageIDRecreates` : identifiants différents ; recréé une fois, `res.Recreated == true`, `pruneImages` garde la nouvelle et l'ancienne étiquette.

- [ ] **Step 2: Run them to verify they fail**

Run: `go test ./internal/poolersetup/ -run 'TestImageTag|TestEnsure_(SameTag|OldTag)' -count=1`
Expected: FAIL (compilation : `ImageTag` attend un argument).

- [ ] **Step 3: Implement**

`ImageTag()` sans argument. Dans `Ensure`, quand `oldImage != tag`, comparer `imageID(ctx, r, Container, tag)` : l'identifiant d'image du conteneur (`{{.Image}}`) et celui de l'étiquette (`docker image inspect -f {{.Id}}`) ; recréer seulement s'ils diffèrent ou si l'un des deux est illisible. Mettre à jour le commentaire de `Ensure` (plus de « new Basalith version »), le crochet `pooler` et son appel, `testenv`, et les faux `pooler` des tests d'install.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test -short ./internal/poolersetup/ ./internal/install/ ./internal/testenv/ -count=1`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/poolersetup/config.go internal/poolersetup/config_test.go internal/poolersetup/container.go internal/poolersetup/container_test.go internal/install/install.go internal/install/steps.go internal/testenv/stack.go
# plus chaque test d'install modifié, nommé un par un
git commit -m "feat(pooler): tag the PgBouncer image by its content, not by the Basalith version"
```

### Task 2: Mise en pause de PgBouncer

**Files:**
- Create: `internal/poolersetup/pause.go`
- Test: `internal/poolersetup/pause_test.go` (unitaires), `internal/poolersetup/integration_test.go` (testenv)

**Interfaces:**
- Consumes: `adminConn`, `adminDSN`, `adminPasswordOf`, `listenPortOf`, `inspect`, `scrub` (déjà dans le paquet) ; `pgsetup.Pauser` (Task 3, défini ci-dessous, à créer dans cette tâche pour compiler).
- Produces, dans `internal/pgsetup/pause.go` :
  ```go
  // Pauser holds the clients of Postgres while it restarts.
  type Pauser interface {
      // Pause returns resume == nil when nothing was paused (no pooler).
      Pause(ctx context.Context) (resume func(context.Context) error, err error)
  }
  ```
- Produces, dans `poolersetup` :
  - `func NewPauser(r system.Runner, f system.Files) *Pauser` ; `*Pauser` satisfait `pgsetup.Pauser`.
  - `var pauseTimeout = 30 * time.Second` (exporté aux tests par `export_test.go`).
  - `type PauseBlocked struct{ Clients []BusyClient }`, `type BusyClient struct{ User, Database, Addr string; Since time.Time }`, `func (e *PauseBlocked) Error() string`.

- [ ] **Step 1: Write the failing tests**

Unitaires (`pause_test.go`, faux runner et fichiers) :
- `TestNewPauser_NoPoolerIsNoop` : trois cas (conteneur absent ; conteneur `exited` ; `userlist.txt` sans ligne `pgbouncer_admin`) ; `resume == nil`, `err == nil`, aucune connexion tentée.
- `TestPauseBlocked_Message` : deux clients ; le message contient `app@duckar from 10.0.0.5 since` et ne contient pas le mot de passe.

Intégration (`integration_test.go`, `testenv.StartStack`, `pauseTimeout` réduit à 3 s) :
- `TestPause_HoldsQueriesDuringPostgresRestart` : un client par PgBouncer lance `SELECT 1` toutes les 100 ms ; `Pause`, `docker restart` du conteneur Postgres de la pile, attente qu'il réponde, `resume` ; zéro erreur côté client, au moins une requête a attendu plus d'1 s.
- `TestPause_NewClientDuringPause` : pendant la pause, un nouveau client se connecte avec un compte applicatif ; il obtient une réponse à `SELECT 1` après `resume`, sans erreur.
- `TestPause_BlockedByOpenTransaction` : un client ouvre `BEGIN` et ne fait plus rien ; `Pause` rend `*PauseBlocked` avec ce client (bon utilisateur et bonne base) en environ 3 s ; ensuite `SHOW STATE` (ou une requête d'un autre client) montre que PgBouncer n'est plus en pause.

- [ ] **Step 2: Run them to verify they fail**

Run: `go test ./internal/poolersetup/ -run 'Pause' -count=1`
Expected: FAIL (`NewPauser` non défini).

- [ ] **Step 3: Implement `pause.go`**

`Pause` : `inspect` doit dire `running`, sinon no-op ; port lu dans `IniPath` (`listenPortOf`), mot de passe dans `UserlistPath` (`adminPasswordOf`), sinon no-op. `PAUSE` sous `context.WithTimeout(ctx, pauseTimeout)`. Au délai : nouvelle connexion, `SHOW CLIENTS` (garder les clients `active`), `RESUME`, rendre `*PauseBlocked`. `resume` : nouvelle connexion sous `context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)`, `RECONNECT` puis `RESUME` ; erreurs passées par `scrub`. Si `RECONNECT` ne suffit pas à éviter une erreur dans `TestPause_HoldsQueriesDuringPostgresRestart`, chercher la bonne commande de PgBouncer 1.24 et le noter en commentaire ; ne pas affaiblir le test.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/poolersetup/ ./internal/pgsetup/ -count=1`
Expected: PASS (Docker requis).

- [ ] **Step 5: Commit**

```bash
git add internal/pgsetup/pause.go internal/poolersetup/pause.go internal/poolersetup/pause_test.go internal/poolersetup/integration_test.go internal/poolersetup/export_test.go
git commit -m "feat(pooler): pause PgBouncer while Postgres restarts"
```

### Task 3: Redémarrage de Postgres sous pause

**Files:**
- Modify: `internal/pgsetup/container.go:103-250` (`Result`, `Ensure`)
- Modify: appelants de `pgsetup.Ensure` (`internal/install/steps.go:617`, tests et `testenv` si concernés)
- Test: `internal/pgsetup/container_test.go`

**Interfaces:**
- Consumes: `pgsetup.Pauser` (Task 2).
- Produces: `func Ensure(ctx context.Context, r system.Runner, f system.Files, t Tuning, superPassword, locale string, p Pauser) (Result, error)` ; `p == nil` vaut « pas de pause ».
- Produces: `Result.Paused bool` (la pause a tenu les clients pendant le redémarrage ou la recréation).

- [ ] **Step 1: Write the failing tests**

Faux `Pauser` qui note les appels et l'ordre par rapport aux commandes Docker :
- `TestEnsure_PausesBeforeRestart` : réglage changé, conteneur en marche ; ordre `Pause`, `docker restart`, attente prête, `resume` ; `res.Paused == true`.
- `TestEnsure_PausesBeforeRecreate` : autre image ; `Pause` avant `docker stop` ; `resume` après que Postgres répond.
- `TestEnsure_NoRestartNoPause` : rien n'a changé ; `Pause` jamais appelé.
- `TestEnsure_PauseBlockedTouchesNothing` : `Pause` rend `*poolersetup.PauseBlocked`-like (une erreur quelconque) ; aucun `restart`, `stop`, `rm` ; l'ancien `basalith.conf` est remis ; l'erreur est un `*StartError` dont `Cause` est `Postgres was not restarted: transactions through PgBouncer did not finish within 30 s.` et dont `Fix` contient le message de l'erreur de pause puis `Let them finish or end them, then run the update again.`
- `TestEnsure_ResumesOnFailure` : `create` échoue après la pause ; `resume` appelé une fois.
- `TestEnsure_ResumesOnCancel` : contexte annulé pendant l'attente de Postgres ; `resume` appelé une fois, avec un contexte non annulé.
- `TestEnsure_NilPauserRestartsAsBefore` : `p == nil` ; comportement actuel, `res.Paused == false`.

- [ ] **Step 2: Run them to verify they fail**

Run: `go test ./internal/pgsetup/ -run 'TestEnsure_(Pauses|NoRestart|PauseBlocked|Resumes|NilPauser)' -count=1`
Expected: FAIL (compilation : `Ensure` n'a pas de paramètre `p`).

- [ ] **Step 3: Implement**

Appeler `p.Pause` juste avant `down = time.Now()` dans les cas `stale` et `running && confChanged`. Échec : `restoreConf`, rendre le `*StartError` ci-dessus. Succès avec `resume != nil` : `defer` qui appelle `resume` une fois ; une erreur de `resume` sur le chemin de succès devient l'erreur rendue (« PgBouncer is still paused: … Run: sudo docker restart basalith-pgbouncer ») ; sur un chemin d'erreur, elle est ajoutée au `Fix`. `stepPostgres` passe `nil` dans cette tâche (branché en Task 4).

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test -short ./internal/pgsetup/ ./internal/install/ -count=1`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/pgsetup/container.go internal/pgsetup/container_test.go internal/install/steps.go
git commit -m "feat(postgres): restart Postgres with PgBouncer paused"
```

### Task 4: Branchement, rapport et CHANGELOG

**Files:**
- Modify: `internal/install/install.go` (crochet `pauser`, `Summary.PostgresPaused`, ligne 925)
- Modify: `internal/install/steps.go:617` (passer le pauser)
- Modify: `internal/upgrade/upgrade.go:143-151` (`Report`), `:647-656` (lignes du résumé), `:949` (copie du champ)
- Modify: `CHANGELOG.md` (`[Unreleased]`)
- Test: `internal/install/*_test.go`, `internal/upgrade/upgrade_test.go`

**Interfaces:**
- Consumes: `poolersetup.NewPauser` (Task 2), `pgsetup.Ensure(…, p Pauser)` et `Result.Paused` (Task 3).
- Produces: crochet `hooks.pauser func(r system.Runner, f system.Files) pgsetup.Pauser` (défaut : `poolersetup.NewPauser`) ; `Summary.PostgresPaused bool` ; `Report.PostgresPaused bool \`json:"postgresPaused,omitempty"\``.

- [ ] **Step 1: Write the failing tests**

- install : `TestReconcile_PassesPauserToPostgres` : le pauser du crochet arrive à `pgsetup.Ensure` (par un faux runner où Postgres change d'image) et `Summary.PostgresPaused` reflète `Result.Paused`.
- upgrade, tableau `TestUpgrade_RestartSummary` :
  - recréé + en pause → `Postgres was recreated on its new image (data kept): requests through PgBouncer waited 6s, no connection was refused.` (durée = `Report.Downtime` arrondie à la seconde) ;
  - redémarré + en pause → `Postgres was restarted: requests through PgBouncer waited 6s, no connection was refused.` ;
  - recréé sans pause → ligne actuelle inchangée ;
  - `PoolerRecreated == false` → aucune ligne « the pooler was restarted ».
- Un rapport JSON sans `postgresPaused` (ancien candidat) se lit avec `PostgresPaused == false`.

- [ ] **Step 2: Run them to verify they fail**

Run: `go test -short ./internal/install/ ./internal/upgrade/ -run 'Pauser|RestartSummary' -count=1`
Expected: FAIL.

- [ ] **Step 3: Implement**

Brancher le crochet, copier `Paused` dans `Summary` puis dans `Report`, écrire les lignes ci-dessus. CHANGELOG, section `### Changed` :
- une mise à jour ne recrée plus PgBouncer quand son image n'a pas changé (la première avec ce changement le recrée encore une fois si l'image reconstruite diffère) ;
- un redémarrage de Postgres met PgBouncer en pause : les requêtes attendent quelques secondes au lieu d'être refusées ; si une transaction ne finit pas en 30 s, la mise à jour s'arrête sans toucher à Postgres et nomme la connexion ;
- les connexions directes à Postgres (console, sauvegardes) peuvent encore échouer pendant le redémarrage ;
- un retour arrière vers une version plus ancienne recrée PgBouncer une fois ;
- le résumé affiché par la mise à jour vient du binaire déjà installé : la nouvelle phrase n'apparaît qu'à partir de la mise à jour suivante.

- [ ] **Step 4: Run the whole short suite**

Run: `go test -short ./... -count=1`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/install/install.go internal/install/steps.go internal/upgrade/upgrade.go CHANGELOG.md
# plus chaque test modifié, nommé un par un
git commit -m "feat(upgrade): pause PgBouncer during Postgres restarts and say so"
```

## Vérification sur le VPS (après accord du propriétaire)

- Avant : `docker inspect -f '{{.Id}} {{.State.StartedAt}}' basalith-pgbouncer`.
- Déployer ; après : même identifiant de conteneur et même `StartedAt` si l'image reconstruite est identique, sinon une recréation annoncée.
- Le déploiement suivant (sans changement de `deploy/pgbouncer`) : aucune ligne « the pooler was restarted ».
