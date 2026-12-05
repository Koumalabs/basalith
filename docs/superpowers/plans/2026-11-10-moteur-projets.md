# Moteur Basalith : cycle de vie des projets — plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal :** un binaire `basalith` qui crée, liste, re-chiffre et supprime des projets (rôle + base + accès migrations dans PgBouncer) et affiche `DATABASE_URL` / `DIRECT_URL`, testé contre de vrais Postgres 18 et PgBouncer en conteneurs.

**Architecture :** un paquet `internal/engine` sans dépendance à l'interface (règles de nommage, identifiants, URL, amorçage de Postgres, fichier d'alias PgBouncer, cycle de vie des projets). Une CLI cobra mince par-dessus (`cmd/basalith`). Les tests d'intégration démarrent Postgres et PgBouncer avec testcontainers via un paquet `internal/testenv`. La console (plan 2) et l'installeur (plan 3) réutiliseront `engine.Engine` tel quel.

**Tech Stack :** Go 1.27, `github.com/jackc/pgx/v5` v5.11.0, `github.com/spf13/cobra` v1.10.2, `github.com/testcontainers/testcontainers-go` v0.44.0 (+ module postgres), images `postgres:18.x` et PgBouncer construit depuis `deploy/pgbouncer/Dockerfile`.

**Spec :** `docs/superpowers/specs/2026-11-10-basalith-design.md` (§ 6 « Créer une base », « Connect », « Régénérer », « Supprimer » ; § 7 ; § 8).

## Découpage de la v1 en plans

1. **Ce plan** : moteur et CLI des projets.
2. Console : API `/api/v1`, authentification, interface React (connexion, projets, projet, nouvelle base, Connect), d'après `docs/design/maquettes/maquettes-v1.html`.
3. Installeur et préparation de l'hôte : vérifications préalables, Docker, pare-feu, certificat ACME, TLS du pooler, bannissements, sauvegardes et `restore`, `upgrade`, `uninstall`, `doctor`, interface Bubble Tea.
4. Distribution : GoReleaser, signatures cosign, SBOM, script `curl | sh`, liste de vérification manuelle avant version.

## Global Constraints

- Nom de projet : `^[a-z][a-z0-9_]{0,40}$` (minuscules, chiffres, `_`, 1 à 41 caractères, commence par une lettre).
- Mot de passe de rôle : 32 caractères aléatoires (`crypto/rand`), alphabet `[A-Za-z0-9]`.
- Base créée `TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER icu ICU_LOCALE '<locale>'`, appartenant au rôle du projet, `REVOKE ALL ON DATABASE ... FROM PUBLIC`, `CREATE EXTENSION IF NOT EXISTS pg_stat_statements` dans la base.
- Alias PgBouncer, une ligne par projet : `<nom>_migrate = host=<hôte_backend> port=<port_backend> dbname=<nom> pool_mode=session pool_size=3`.
- `DATABASE_URL=postgresql://<nom>:<mdp>@<hôte_public>:<port_pooler>/<nom>?sslmode=<sslmode>` et `DIRECT_URL` identique avec `/<nom>_migrate`. Port du pooler par défaut 6432, `sslmode` par défaut `verify-full`.
- Les superusers ne passent jamais par PgBouncer : `pgbouncer.get_auth` ne renvoie que `rolcanlogin AND NOT rolsuper`.
- Toute création qui échoue ne laisse rien derrière elle : ni rôle, ni base, ni alias.
- Les commandes CLI qui prennent un nom exigent **exactement un** argument (leçon du VPS : Ghostty rejoue les commandes SSH avec des arguments en plus).
- Les mots de passe n'apparaissent jamais dans les journaux ni dans les messages d'erreur.
- Chemin du module : `github.com/basalith/basalith` (compte à réserver, spec § 10).

## Review Focus

1. **Nom qui entre en collision** : `foo_migrate` (masquerait l'alias de `foo`), `postgres`, `template0`, `template1`, `pgbouncer`, `pgbouncer_auth`, `basalith` → refus clair avec `ErrInvalidName`, rien n'est créé. Test : Task 2, `TestValidateProjectName_Reserved`.
2. **Deux créations simultanées du même nom** → une seule réussit, l'autre reçoit `ErrProjectExists`, pas de rôle orphelin. Test : Task 6, `TestCreate_Concurrent`.
3. **Échec au milieu d'une création** (le fichier d'alias n'est pas modifiable) → retour arrière complet. Test : Task 6, `TestCreate_RollbackWhenPoolerFails`.
4. **Supprimer une base pendant que l'app y est connectée** (y compris les connexions serveur gardées par PgBouncer) → la suppression réussit et l'alias disparaît. Test : Task 7, `TestDelete_WithOpenConnections`.
5. **Régénérer le mot de passe d'un rôle qui n'est pas un projet** (`postgres`, `pgbouncer_auth`, un superuser) → `ErrNotAProject`, aucun mot de passe changé. Test : Task 7, `TestResetPassword_RefusesNonProject`.

---

### Task 1 : squelette du dépôt et commande `version`

**Files :**
- Create : `go.mod`, `cmd/basalith/main.go`, `internal/cli/root.go`, `internal/cli/version.go`, `internal/cli/version_test.go`, `internal/buildinfo/buildinfo.go`, `Makefile`, `.gitignore`, `.github/workflows/ci.yml`, `README.md`

**Interfaces :**
- Produces : `cli.NewRootCommand(deps Deps) *cobra.Command` ; `type Deps struct { Out io.Writer; Err io.Writer; In io.Reader; Projects func(ctx context.Context) (ProjectService, func(), error) }`. Le type `ProjectService` est complété en Task 8 ; déclare-le vide ici : `type ProjectService interface{}` ; `buildinfo.Version string` (valeur par défaut `"dev"`, remplacée par `-ldflags "-X github.com/basalith/basalith/internal/buildinfo.Version=..."`).

- [ ] **Step 1 : écrire le test**

```go
func TestVersionCommand(t *testing.T) {
	var out bytes.Buffer
	cmd := NewRootCommand(Deps{Out: &out, Err: io.Discard})
	cmd.SetArgs([]string{"version"})
	require.NoError(t, cmd.Execute())
	assert.Equal(t, "basalith dev\n", out.String())
}
```

- [ ] **Step 2 : lancer `go test ./internal/cli/ -run TestVersionCommand`** — attendu : échec de compilation.
- [ ] **Step 3 : implémenter** `NewRootCommand` (racine `basalith`, `SilenceUsage: true`, sorties branchées sur `Deps.Out`/`Deps.Err`) et la sous-commande `version`. `main.go` appelle `NewRootCommand` avec `os.Stdout`/`os.Stderr`/`os.Stdin` et sort avec le code 1 en cas d'erreur.
- [ ] **Step 4 : `Makefile`** avec `build` (`go build -o bin/basalith ./cmd/basalith`), `test` (`go test -race ./...`), `test-short` (`go test -short ./...`), `lint` (`go vet ./...`). `.gitignore` : `bin/`, `.superpowers/`. `README.md` : une phrase de présentation et `make build`.
- [ ] **Step 5 : CI** `.github/workflows/ci.yml` : sur `push` et `pull_request`, `ubuntu-latest`, `actions/setup-go` avec `go-version-file: go.mod`, puis `go vet ./...` et `go test -race ./...` (Docker est disponible sur ces machines, les tests d'intégration y tournent).
- [ ] **Step 6 : lancer `make test-short`** — attendu : PASS.
- [ ] **Step 7 : commit** `chore: squelette du dépôt et commande version`.

### Task 2 : règles de nommage des projets

**Files :**
- Create : `internal/engine/names.go`, `internal/engine/names_test.go`, `internal/engine/errors.go`

**Interfaces :**
- Produces : `func ValidateProjectName(name string) error` ; erreurs sentinelles dans `errors.go` : `ErrInvalidName`, `ErrProjectExists`, `ErrProjectNotFound`, `ErrNotAProject` ; `const MigrateSuffix = "_migrate"`.

- [ ] **Step 1 : écrire les tests** (table) :
  - valides : `"a"`, `"pilote"`, `"mon_app2"`, un nom de 41 caractères ;
  - invalides (`errors.Is(err, ErrInvalidName)`) : `""`, `"1app"`, `"_app"`, `"App"`, `"mon-app"`, `"mon app"`, un nom de 42 caractères, `"é"` ;
  - `TestValidateProjectName_Reserved` : `"postgres"`, `"template0"`, `"template1"`, `"pgbouncer"`, `"pgbouncer_auth"`, `"basalith"`, `"foo_migrate"` → `ErrInvalidName`, et le message d'erreur nomme la raison (« réservé » ou « se termine par _migrate »).
- [ ] **Step 2 : lancer `go test ./internal/engine/ -run TestValidateProjectName`** — attendu : échec.
- [ ] **Step 3 : implémenter `ValidateProjectName`** avec l'expression des contraintes globales, une liste de noms réservés et le refus du suffixe `MigrateSuffix`. Les erreurs enveloppent `ErrInvalidName` (`fmt.Errorf("%w : ...", ErrInvalidName)`).
- [ ] **Step 4 : relancer** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(engine): règles de nommage des projets`.

### Task 3 : mots de passe et URL de connexion

**Files :**
- Create : `internal/engine/credentials.go`, `internal/engine/credentials_test.go`

**Interfaces :**
- Produces :
  - `type Settings struct { PublicHost string; PoolerPort int; SSLMode string; ICULocale string; BackendHost string; BackendPort int }`
  - `func GeneratePassword() (string, error)`
  - `type Credentials struct { Role, Password, DatabaseURL, DirectURL string }`
  - `func BuildCredentials(s Settings, project, password string) Credentials`

- [ ] **Step 1 : écrire les tests**
  - `TestGeneratePassword` : 32 caractères, uniquement `[A-Za-z0-9]`, deux appels donnent deux valeurs différentes.
  - `TestBuildCredentials` : avec `Settings{PublicHost: "db.exemple.com", PoolerPort: 6432, SSLMode: "verify-full"}`, projet `pilote`, mot de passe `abc` → `DatabaseURL == "postgresql://pilote:abc@db.exemple.com:6432/pilote?sslmode=verify-full"` et `DirectURL == "postgresql://pilote:abc@db.exemple.com:6432/pilote_migrate?sslmode=verify-full"`.
  - `TestBuildCredentials_Escaping` : mot de passe `"p@ss/w:rd"` → l'URL contient `p%40ss%2Fw%3Ard`, et `pgx.ParseConfig(DatabaseURL)` redonne le mot de passe d'origine. Hôte IPv6 `"2001:db8::1"` → `[2001:db8::1]:6432`.
- [ ] **Step 2 : lancer les tests** — attendu : échec.
- [ ] **Step 3 : implémenter** avec `crypto/rand` (tirage sans biais sur l'alphabet de 62 caractères) et `net/url` (`url.UserPassword`, `net.JoinHostPort`).
- [ ] **Step 4 : relancer** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(engine): mots de passe et URL de connexion`.

### Task 4 : environnement de test Postgres + PgBouncer

**Files :**
- Create : `deploy/pgbouncer/Dockerfile`, `deploy/pgbouncer/pgbouncer.ini`, `deploy/pgbouncer/entrypoint.sh`, `internal/testenv/stack.go`, `internal/testenv/stack_test.go`

**Interfaces :**
- Produces :
  - `func StartStack(t *testing.T) *Stack` : saute le test si `testing.Short()`, arrête tout à la fin du test (`t.Cleanup`).
  - `type Stack struct { AdminDSN string; PoolerHost string; PoolerPort int; PoolerAdminDSN string; ProjectsFile string; AuthPassword string; BackendHost string; BackendPort int }`

Ce qu'il faut savoir :
- **Postgres :** l'image est `postgres:18.6`. Lance `docker pull postgres:18.6` ; si ce tag n'existe pas, prends la dernière version 18.x publiée et note-la dans `stack.go`. Le conteneur est démarré avec `-c shared_preload_libraries=pg_stat_statements -c password_encryption=scram-sha-256`.
- **PgBouncer :** `Dockerfile` construit sur `alpine:3.22`, avec `apk add --no-cache pgbouncer`. La version doit être au moins 1.21, sinon `max_prepared_statements` n'existe pas ; le test le vérifie.
- **`pgbouncer.ini` :** la section `[databases]` contient `%include /etc/pgbouncer/projects.ini` puis `* = host=<postgres> port=5432`. La section `[pgbouncer]` contient :
  - `listen_addr = *`, `listen_port = 6432` ;
  - `auth_type = scram-sha-256`, `auth_user = pgbouncer_auth`, `auth_dbname = postgres` ;
  - `auth_query = SELECT usename, passwd FROM pgbouncer.get_auth($1)` ;
  - `pool_mode = transaction`, `max_prepared_statements = 200` ;
  - `admin_users = pgbouncer_admin`, `auth_file = /etc/pgbouncer/userlist.txt`.
- **`userlist.txt` :** écrit par `entrypoint.sh` à partir des variables `PGBOUNCER_AUTH_PASSWORD` et `PGBOUNCER_ADMIN_PASSWORD`, en clair, comme l'exige `auth_user`. Le TLS du pooler n'est pas configuré ici : il arrive avec le plan 3.
- **Montage du fichier d'alias :** `projects.ini` est un fichier d'un dossier temporaire du test, monté dans le conteneur. `ProjectsFile` donne son chemin côté hôte.
- **Réseau :** les deux conteneurs partagent un réseau testcontainers. `BackendHost` est l'alias réseau de Postgres (`postgres`), et `BackendPort` vaut 5432.

- [ ] **Step 1 : écrire `TestStack_Smoke`** : `StartStack(t)`, puis `SELECT 1` sur `AdminDSN` ; `SHOW VERSION` sur `PoolerAdminDSN` (protocole simple, `pgx.QueryExecModeSimpleProtocol`) ; la version extraite doit être au moins 1.21.
- [ ] **Step 2 : lancer `go test ./internal/testenv/ -run TestStack_Smoke`** — attendu : échec.
- [ ] **Step 3 : implémenter** `Dockerfile`, `pgbouncer.ini`, `entrypoint.sh` et `StartStack` (image construite avec `testcontainers.FromDockerfile`, attente sur le port 6432).
- [ ] **Step 4 : relancer** — attendu : PASS.
- [ ] **Step 5 : commit** `test: environnement Postgres et PgBouncer en conteneurs`.

### Task 5 : amorçage de Postgres et fichier d'alias PgBouncer

**Files :**
- Create : `internal/engine/bootstrap.go`, `internal/engine/bootstrap_test.go`, `internal/engine/pooler.go`, `internal/engine/pooler_test.go`

**Interfaces :**
- Consumes : `testenv.StartStack` (Task 4), `MigrateSuffix` (Task 2).
- Produces :
  - `func Bootstrap(ctx context.Context, admin *pgxpool.Pool, authPassword string) error`
  - `type Pooler interface { AddMigrateAlias(ctx context.Context, project string) error; RemoveMigrateAlias(ctx context.Context, project string) error; KillDatabase(ctx context.Context, db string) error }`. `KillDatabase` envoie `KILL <db>` à la console d'administration et ignore l'erreur « no such database ».
  - `func NewPgBouncerPooler(projectsFile, adminDSN, backendHost string, backendPort int) *PgBouncerPooler` (implémente `Pooler`)

`Bootstrap` est idempotent. Il crée :
- le rôle `pgbouncer_auth` (`LOGIN`, mot de passe `authPassword`) ;
- le schéma `pgbouncer` ;
- la fonction `pgbouncer.get_auth(p_usename text) RETURNS TABLE(usename name, passwd text)`, en `LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog`, avec le corps `SELECT rolname, rolpassword FROM pg_authid WHERE rolname = p_usename AND rolcanlogin AND NOT rolsuper` ;
- les droits : `REVOKE ALL ON FUNCTION ... FROM PUBLIC`, `GRANT EXECUTE ... TO pgbouncer_auth`, `GRANT CONNECT ON DATABASE postgres TO pgbouncer_auth` ;
- le retrait de `CONNECT` à `PUBLIC` sur `postgres` et `template1`.

`AddMigrateAlias` ajoute la ligne des contraintes globales, si elle n'y est pas déjà. `RemoveMigrateAlias` retire la ligne qui commence par `<projet>_migrate `. Dans les deux cas :
- les autres lignes restent intactes ;
- l'écriture est atomique : fichier temporaire dans le même dossier, `fsync`, puis `rename`, en gardant les permissions du fichier ;
- les modifications sont protégées par un verrou (`sync.Mutex`) ;
- un `RELOAD;` est ensuite envoyé sur la console d'administration, en protocole simple.

- [ ] **Step 1 : écrire les tests unitaires de `pooler_test.go`**, avec un fichier temporaire et un rechargement remplacé par un faux (place un champ `reload func(ctx context.Context) error` non exporté) :
  - un ajout en double produit une seule ligne ;
  - retirer `foo` ne touche pas `foobar_migrate` ;
  - les commentaires existants sont conservés ;
  - si le rechargement échoue, l'erreur remonte.
- [ ] **Step 2 : écrire les tests d'intégration de `bootstrap_test.go`** :
  - `Bootstrap` appelé deux fois ne renvoie pas d'erreur ;
  - un rôle `LOGIN` ordinaire créé par le test se connecte via le pooler (`PoolerHost:PoolerPort`, base `postgres`, après `GRANT CONNECT`) ;
  - `postgres` (superuser, avec un mot de passe défini par le test) est refusé par le pooler ;
  - un rôle ordinaire ne peut pas se connecter à `template1`.
- [ ] **Step 3 : écrire `TestPgBouncerPooler_ReloadMakesAliasUsable`** : après `AddMigrateAlias(ctx, "postgres")`, `SHOW DATABASES` sur la console d'administration liste `postgres_migrate` en `pool_mode` `session`.
- [ ] **Step 4 : lancer `go test ./internal/engine/ -run 'Bootstrap|Pooler'`** — attendu : échec.
- [ ] **Step 5 : implémenter** `bootstrap.go` et `pooler.go`.
- [ ] **Step 6 : relancer** — attendu : PASS.
- [ ] **Step 7 : commit** `feat(engine): amorçage Postgres et alias PgBouncer`.

### Task 6 : créer et lister les projets

**Files :**
- Create : `internal/engine/engine.go`, `internal/engine/projects.go`, `internal/engine/projects_test.go`

**Interfaces :**
- Consumes : `ValidateProjectName`, erreurs sentinelles (Task 2) ; `Settings`, `GeneratePassword`, `BuildCredentials`, `Credentials` (Task 3) ; `Pooler`, `Bootstrap` (Task 5) ; `testenv.StartStack` (Task 4).
- Produces :
  - `func Open(ctx context.Context, adminDSN, authPassword string, pooler Pooler, s Settings) (*Engine, error)`, qui appelle `Bootstrap`, et `func (e *Engine) Close()`
  - `func (e *Engine) Create(ctx context.Context, name string) (Credentials, error)`
  - `type ProjectInfo struct { Name string; SizeBytes int64; Connections int; Tables int }`
  - `func (e *Engine) List(ctx context.Context) ([]ProjectInfo, error)` (triée par nom)

Ce qu'il faut savoir :
- **Marquer les projets :** une base est un projet Basalith si son commentaire vaut exactement `basalith:project` (`COMMENT ON DATABASE`). Basalith ne garde aucun autre état sur ses projets.
- **Sérialiser les créations et suppressions :** `Create` (et `Delete`, en Task 7) prennent le verrou `pg_advisory_lock(7022857781)` sur une connexion dédiée, et le libèrent quelle que soit l'issue.
- **Ordre de `Create` :**
  1. valider le nom ;
  2. prendre le verrou ;
  3. vérifier qu'aucun rôle ni aucune base ne porte ce nom, sinon `ErrProjectExists` ;
  4. créer le rôle avec un mot de passe généré ;
  5. créer la base ;
  6. `REVOKE` des droits de `PUBLIC` ;
  7. poser le commentaire de marquage ;
  8. ouvrir une connexion à la nouvelle base pour y créer l'extension ;
  9. `pooler.AddMigrateAlias`.
- **En cas d'échec à une étape quelconque**, défaire ce qui a été fait, dans l'ordre inverse : retirer l'alias, `DROP DATABASE ... WITH (FORCE)`, `DROP ROLE`. Renvoyer l'erreur d'origine, enveloppée et sans mot de passe.
- **Identifiants SQL :** ils passent toujours par `pgx.Identifier{name}.Sanitize()`. Le mot de passe passe par une chaîne littérale échappée, ou par `ALTER ROLE ... PASSWORD` avec la fonction d'échappement de pgx.
- **Contenu de `List` :** `pg_database_size`, le nombre de connexions actives d'après `pg_stat_activity`, et le nombre de tables utilisateur. Compter les tables demande une connexion à chaque base.

- [ ] **Step 1 : écrire les tests d'intégration**, chacun sur une pile fraîche ou avec des noms uniques :
  - `TestCreate_ConnectsThroughPooler` : `Create("app1")`, puis :
    - `DATABASE_URL` réécrite vers l'hôte et le port de test, `sslmode=disable` ; `SELECT current_database()` renvoie `app1` ;
    - `DIRECT_URL`, avec la même réécriture : un `SET application_name = 'x'` suivi de `SHOW application_name` sur la même connexion renvoie `x` (preuve du mode session) ;
    - `pg_stat_statements` est présent dans `app1`.
  - `TestCreate_Isolation` : `app1` et `app2` créés. Le rôle `app1` ne peut se connecter ni à `app2` ni à `postgres`.
  - `TestCreate_Exists` : un second `Create("app1")` renvoie `ErrProjectExists`.
  - `TestCreate_Concurrent` : 5 goroutines lancent `Create("dup")`. Une seule réussit, les autres renvoient `ErrProjectExists`, et `pg_roles` ne contient qu'un seul `dup`.
  - `TestCreate_RollbackWhenPoolerFails` : avec un `Pooler` factice dont `AddMigrateAlias` échoue, `Create("boom")` renvoie une erreur. Ensuite, ni rôle ni base `boom`, et l'erreur ne contient pas de mot de passe.
  - `TestList` : après la création de `b` puis de `a`, `List` renvoie `[a, b]`, avec `SizeBytes > 0`. Une base créée à la main sans marquage n'apparaît pas.
- [ ] **Step 2 : lancer `go test ./internal/engine/ -run 'Create|List'`** — attendu : échec.
- [ ] **Step 3 : implémenter** `Open`, `Close`, `Create` et `List`.
- [ ] **Step 4 : relancer** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(engine): créer et lister les projets`.

### Task 7 : régénérer le mot de passe et supprimer un projet

**Files :**
- Modify : `internal/engine/projects.go`
- Test : `internal/engine/projects_test.go`

**Interfaces :**
- Produces : `func (e *Engine) ResetPassword(ctx context.Context, name string) (Credentials, error)` ; `func (e *Engine) Delete(ctx context.Context, name string) error`

Ce qu'il faut savoir :
- **`ResetPassword` :** n'accepte que les projets marqués, dont le rôle n'est pas superuser. Les autres cas renvoient `ErrNotAProject`, et un nom inconnu renvoie `ErrProjectNotFound`.
- **`Delete` :** prend le verrou de la Task 6. Il appelle `KillDatabase` pour `<nom>` puis pour `<nom>_migrate` (Task 5). Il lance ensuite `DROP DATABASE ... WITH (FORCE)` et `DROP ROLE`, puis `RemoveMigrateAlias`. Il refuse les bases non marquées avec `ErrNotAProject`.

- [ ] **Step 1 : écrire les tests d'intégration**
  - `TestResetPassword` : l'ancien mot de passe est refusé par le pooler, le nouveau fonctionne, et les URL renvoyées contiennent le nouveau.
  - `TestResetPassword_RefusesNonProject` : `postgres`, `pgbouncer_auth` et un rôle superuser créé par le test renvoient `ErrNotAProject`. Le mot de passe de `pgbouncer_auth` fonctionne toujours ensuite.
  - `TestDelete_WithOpenConnections` : une connexion ouverte sur `DATABASE_URL`, une autre sur `DIRECT_URL`, puis `Delete`. Ni base, ni rôle, ni ligne `<nom>_migrate` dans `ProjectsFile` ne restent.
  - `TestDelete_Unknown` : renvoie `ErrProjectNotFound`.
  - `TestDelete_Unmarked` : une base créée à la main renvoie `ErrNotAProject`, et elle existe toujours.
- [ ] **Step 2 : lancer `go test ./internal/engine/ -run 'ResetPassword|Delete'`** — attendu : échec.
- [ ] **Step 3 : implémenter** `ResetPassword`, `Delete` et `KillDatabase`. Mets à jour le faux de `pooler_test.go`.
- [ ] **Step 4 : relancer tout le paquet `go test ./internal/engine/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(engine): régénérer le mot de passe et supprimer un projet`.

### Task 8 : commandes `basalith project`

**Files :**
- Create : `internal/cli/project.go`, `internal/cli/project_test.go`, `internal/config/env.go`, `internal/config/env_test.go`
- Modify : `internal/cli/root.go`, `cmd/basalith/main.go`

**Interfaces :**
- Consumes : `engine.Open`, `(*Engine).Create/List/ResetPassword/Delete`, `engine.Credentials`, `engine.ProjectInfo`, erreurs sentinelles.
- Produces :
  - `type ProjectService interface { Create(ctx, name) (engine.Credentials, error); List(ctx) ([]engine.ProjectInfo, error); ResetPassword(ctx, name) (engine.Credentials, error); Delete(ctx, name) error }`, qui remplace le type vide de la Task 1 ;
  - `config.FromEnv() (config.Config, error)`.

**Variables lues par `config.FromEnv`** (valeur par défaut entre parenthèses) :
- `BASALITH_ADMIN_DSN` (obligatoire) ;
- `BASALITH_AUTH_PASSWORD` (obligatoire) ;
- `BASALITH_POOLER_ADMIN_DSN` (obligatoire) ;
- `BASALITH_PGBOUNCER_PROJECTS_FILE` (`/etc/basalith/pgbouncer/projects.ini`) ;
- `BASALITH_PUBLIC_HOST` (obligatoire) ;
- `BASALITH_POOLER_PORT` (`6432`) ;
- `BASALITH_SSLMODE` (`verify-full`) ;
- `BASALITH_ICU_LOCALE` (`en-US`) ;
- `BASALITH_BACKEND_HOST` (`postgres`) ;
- `BASALITH_BACKEND_PORT` (`5432`).

Une variable obligatoire absente donne une erreur qui la nomme. Le plan 3 remplacera cette lecture par le fichier de configuration écrit à l'installation.

**Le service des projets** est créé à la demande par la fabrique `Deps.Projects` (Task 1), quand une sous-commande `project` s'exécute. Dans `main.go`, elle lit `config.FromEnv`, puis appelle `engine.NewPgBouncerPooler` et `engine.Open`. Elle renvoie l'`Engine` et sa fonction `Close`. Les tests de la CLI injectent une fabrique qui renvoie un faux.

**Les commandes :**
- `basalith project create <nom>` : affiche exactement deux lignes, `DATABASE_URL=...` et `DIRECT_URL=...`, puis sur la sortie d'erreur : `Mot de passe affiché une seule fois : copie ces deux lignes dans Vercel (Settings → Environment Variables).`
- `basalith project list` : un tableau `NOM  TAILLE  CONNEXIONS  TABLES` (taille lisible, par exemple `128 Mo`). S'il n'y a aucun projet : `Aucun projet. Crée le premier : basalith project create <nom>`.
- `basalith project reset-password <nom>` : même sortie que `create`.
- `basalith project delete <nom>` : demande de retaper le nom (« Tape le nom du projet pour confirmer : »). `--confirm <nom>` évite la question dans un script. Une saisie différente annule, avec le code 1 et le message `Annulé : rien n'a été supprimé.`
- Chaque commande qui prend un nom utilise `cobra.ExactArgs(1)`.
- Les erreurs sentinelles sont traduites en messages français : `ErrProjectExists` → `Le projet <nom> existe déjà.`, `ErrProjectNotFound` → `Aucun projet <nom>.`, `ErrNotAProject` → `<nom> n'est pas un projet Basalith.`

- [ ] **Step 1 : écrire les tests de la CLI avec un faux `ProjectService`**
  - `TestProjectCreate_Output` : la sortie standard vaut exactement `"DATABASE_URL=<u1>\nDIRECT_URL=<u2>\n"`.
  - `TestProjectCreate_ExtraArgs` : `project create pilote command -v tic` échoue, et le faux n'est jamais appelé.
  - `TestProjectDelete_Confirmation` : avec l'entrée `"autre\n"`, le faux n'est pas appelé et le code vaut 1 ; avec `"pilote\n"`, il est appelé une fois ; `--confirm pilote` sans entrée l'appelle aussi.
  - `TestProjectErrors_French` : chacune des trois erreurs produit le message ci-dessus.
  - `TestFromEnv` : les valeurs par défaut sont appliquées, et une variable obligatoire absente est nommée dans l'erreur.
- [ ] **Step 2 : écrire `TestCLI_EndToEnd`** (intégration) : `StartStack`, puis la CLI réelle branchée sur un vrai `Engine`. `create e2e` produit deux URL, `list` contient `e2e`, et `delete e2e --confirm e2e` le fait disparaître de `list`.
- [ ] **Step 3 : lancer `go test ./internal/cli/ ./internal/config/`** — attendu : échec.
- [ ] **Step 4 : implémenter**.
- [ ] **Step 5 : relancer `make test`** (tout le dépôt) — attendu : PASS.
- [ ] **Step 6 : commit** `feat(cli): commandes basalith project`.
