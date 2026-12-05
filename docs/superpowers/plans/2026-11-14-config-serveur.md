# Page « Serveur » Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Une page de la console qui montre, en lecture seule, la configuration du serveur, les modules, les services et leurs journaux, à partir d'un relevé fait en root chaque minute.

**Architecture:** `basalith inventaire` (root, lancé par `basalith-inventaire.timer`) rassemble les vérifications de `doctor`, l'état des unités et conteneurs, leurs journaux masqués et la configuration non secrète, puis écrit `/var/lib/basalith/inventaire.json` (0640 root:basalith). La console lit ce fichier par deux routes en lecture seule et l'affiche sur `/serveur`.

**Tech Stack:** Go 1.27 (cobra, pgx v5, testify), React 19 + react-router 7, vitest, CSS sans framework (`web/src/styles.css`).

**Spec:** `docs/superpowers/specs/2026-11-14-config-serveur-design.md` (§ 5.6 tranche les questions de relecture).

## Global Constraints

- Lecture seule : aucune route, aucun bouton qui agit sur le serveur ; les commandes `sudo basalith …` sont affichées à copier.
- Le compte `basalith` ne gagne aucun groupe, aucune règle sudo, aucun socket ; la console n'est jamais exposée (aucune règle d'écoute ne change).
- Fichier : `/var/lib/basalith/inventaire.json`, écrit atomiquement par `system.Files.Write`, mode `0640`, `root:basalith` ; plafond 1 Mo (au-delà, retirer les lignes les plus anciennes de chaque journal à parts égales).
- Minuterie : `OnBootSec=1min`, `OnUnitActiveSec=1min` ; service oneshot root.
- Journaux : 100 dernières lignes par service, chaque ligne coupée à 500 octets (UTF-8 valide) ; unités : `journalctl -u <unité> -n 100 --output=short-iso --no-pager` ; conteneurs : `docker logs --tail 100 --timestamps <nom>`.
- Masquage avant écriture, sur tout texte (détail et correctif des vérifications, lignes de journal) : secrets exacts (+ forme URL-encodée et base64) → `***` ; `postgres(ql)://user:pass@hôte…` → `postgresql://***@hôte` ; `password=…`, `PASSWORD '…'`, `secret=…`, `token=…` (mot-clé insensible à la casse) → valeur `***`.
- Journaux des conteneurs Postgres et pooler : en plus, lignes `DETAIL:`, `STATEMENT:`, `CONTEXT:` retirées ; littéraux `'…'` → `'…'` vidés (`''`→ `'…'`) ; `=(…)` après `Key (…)` vidé ; première ligne « Lignes de détail retirées ».
- Jamais de secret, de texte de journal ni de texte de requête dans un journal de la console ou une URL ; erreurs journalisées par code d'étape seulement.
- Âge : relevé de plus de 3 min → « Relevé arrêté depuis {durée} » + `sudo systemctl status basalith-inventaire.timer`.
- Page lue toutes les 60 s, seulement onglet visible (`useVisiblePoll`) ; journaux lus au dépliage et sur « Actualiser » seulement.
- Système de design : tailles 22/16/14/13/12 (11 pour capitales espacées), aucune couleur/ombre/arrondi en dur hors `:root`, un seul `.btn.primary` par zone (ici aucun), pas d'attribut `style=`, aucune ressource externe.
- Textes en français. Commits terminés par `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. Aucune donnée privée du porteur dans les fichiers.

## Review Focus

1. Un secret présent dans une ligne de journal sous une forme non exacte (encodé dans une URL, dans un DSN, après `PASSWORD`) doit sortir masqué — test dans la tâche 1 et la tâche 2 (fichier produit sans aucun secret semé).
2. Un module désactivé : ses unités absentes ne doivent pas être rapportées en erreur, et une unité absente d'un module actif doit l'être — test tâche 2.
3. Docker ou Postgres arrêté pendant le relevé : le fichier est quand même écrit, la partie concernée porte `error` — test tâche 2 ; la page l'affiche sans planter — test tâche 5.
4. Un `id` de journal forgé (`../../etc/shadow`, unité hors liste) → 404, rien n'est lu ni lancé — test tâche 4.
5. Relevé vieux de plus de 3 min ou absent : la page ne doit pas montrer l'état comme frais — test tâche 5.

---

### Task 1: Masqueur

**Files:**
- Create: `internal/system/mask.go`, `internal/system/mask_test.go`

**Interfaces:**
- Produces: `type Masker struct{ … }` ; `func NewMasker(secrets []string) *Masker` (ignore les vides et ceux de moins de 4 caractères) ; `func (m *Masker) Mask(s string) string` ; `func (m *Masker) MaskDBLog(s string) (line string, keep bool)` (masque puis applique les filtres des conteneurs ; `keep=false` pour `DETAIL:`/`STATEMENT:`/`CONTEXT:`).

- [ ] **Step 1: Tests** `TestMask_ExactAndEncoded` (secret `p@ss/w0rd+x` en clair, en `url.QueryEscape`, en `url.PathEscape`, en base64 standard → aucun ne subsiste, `***` à la place) ; `TestMask_DSN` (`postgres://app:s3cret@db:5432/x?sslmode=disable` → `postgresql://***@db:5432/x?sslmode=disable` ; idem `postgresql://`) ; `TestMask_Keywords` (`password=abc`, `PASSWORD 'abc'`, `Password: abc`, `secret=abc`, `token=abc` → `abc` absent) ; `TestMask_LeavesOrdinaryText` (« connexion acceptée sur 6432 » inchangé) ; `TestMaskDBLog` (`DETAIL:  Key (email)=(a@b.c) already exists.` → keep=false ; `ERROR:  duplicate key value violates unique constraint "u" Key (email)=(a@b.c)` → `a@b.c` absent ; `LOG:  statement: select 'secret-value'` → `secret-value` absent).
- [ ] **Step 2:** `go test ./internal/system/ -run 'Mask'` — FAIL.
- [ ] **Step 3:** Implémenter (regexp compilées une fois ; ordre : secrets exacts, DSN, mots-clés). `system.Redact` reste inchangé.
- [ ] **Step 4:** `go test ./internal/system/` — PASS ; `make lint`.
- [ ] **Step 5:** Commit `feat(system): masqueur de secrets pour les relevés`.

### Task 2: Relevé `internal/inventaire`

**Files:**
- Create: `internal/inventaire/inventaire.go` (types), `collect.go` (rassemblement), `services.go` (unités et conteneurs, noms en clair), `config.go` (groupes), `write.go` (plafond + écriture), et leurs `_test.go`.
- Modify: `internal/units/units.go` — `InventaireService = "basalith-inventaire.service"`, `InventaireTimer = "basalith-inventaire.timer"`, `InventairePath = "/var/lib/basalith/inventaire.json"` (les unités elles-mêmes : tâche 3) ; `func Label(unit string) string` (nom en clair, ex. « Recopie du journal du pooler », « Console », « Collecteur de mesures », « Nettoyage des journaux », « Renouvellement du certificat », « Sauvegardes de la nuit », « Vérification des alertes », « Pare-feu », « Relevé du serveur ») et `Label` des conteneurs `basalith-postgres` (« Postgres ») et `basalith-pgbouncer` (« Pooler PgBouncer »).

**Interfaces:**
- Consumes: `system.Masker` (tâche 1), `system.Runner`, `system.Files`, `hostcheck.Result`, `modules.All/Describe/NothingToDo/View`, `units.Names/ModuleUnits`.
- Produces:
  ```go
  type Snapshot struct {
      At time.Time `json:"at"`; Version string `json:"version"`; DurationMs int64 `json:"durationMs"`
      Checks []Check `json:"checks"`; Modules []Module `json:"modules"`
      Services []Service `json:"services"`; Config []Group `json:"config"`
      Logs map[string]Log `json:"logs"` // clé = Service.ID
  }
  type Check struct{ ID, Title, Status, Detail, Fix string; Blocking bool } // Status ok|failed|skipped (Pending → skipped)
  type Module struct{ Name string; On bool; Title, WhenOn, WhenOff, UserMustDo string; Units []string; Channels []string } // UserMustDo vide si NothingToDo
  type Service struct{ ID, Label, Kind, Module string; Present bool; Active, Sub string; Since *time.Time; Restarts int; LastRun *time.Time; LastResult string; NextRun *time.Time; Error string } // Kind service|timer|container
  type Log struct{ Lines []LogLine `json:"lines"`; Filtered bool `json:"filtered"`; Error string `json:"error,omitempty"` }
  type LogLine struct{ At string `json:"at"`; Text string `json:"text"` }
  type Group struct{ ID, Title string; Rows []Row; Error string `json:"error,omitempty"` }
  type Row struct{ Label, Value string; Mono bool; Secret bool } // Secret : Value vaut « défini »/« absent »
  type Deps struct{ Runner system.Runner; Health func(ctx context.Context) []hostcheck.Result; Config config.Config; ModuleSet modules.Set; View func() (modules.View, error); PG func(ctx context.Context) (map[string]string, error); Cert func() (mode string, notAfter *time.Time); Version string; Now func() time.Time; Masker *system.Masker }
  func Collect(ctx context.Context, d Deps) Snapshot
  func Write(f system.Files, path string, s Snapshot) error // plafond 1 Mo, 0640 root:basalith
  func Read(path string) (Snapshot, time.Time /*mtime*/, error)
  ```
  Tags JSON en camelCase pour tous les champs (`id`, `label`, `kind`, `module`, `present`, `active`, `sub`, `since`, `restarts`, `lastRun`, `lastResult`, `nextRun`, `error,omitempty`, `name`, `on`, `title`, `whenOn`, `whenOff`, `userMustDo`, `units`, `channels`, `status`, `detail`, `fix`, `blocking`, `rows`, `value`, `mono`, `secret`). Toutes les tranches émises `[]`, jamais `null`.
- Services : liste fixe = conteneurs (`basalith-postgres`, `basalith-pgbouncer`) puis `units.Names()` + `InventaireService`/`InventaireTimer` ; `Module` d'une unité via `units.ModuleUnits` ; unité d'un module désactivé → `Present:false`, pas de `systemctl`, pas de journal ; unité absente d'un module actif → `Present:false, Error:"absente"`. Lecture : une seule commande `systemctl show -p Id,LoadState,ActiveState,SubState,NRestarts,ActiveEnterTimestamp,ExecMainExitTimestamp,Result,NextElapseUSecRealtime,LastTriggerUSec <unités…>` ; conteneurs : `docker inspect -f '{{.Name}} {{.State.Status}} {{.RestartCount}} {{.State.StartedAt}}' …`.
- Config : groupes et lignes exactement ceux de la spec § 5.4 ; Postgres via `d.PG` (`SHOW server_version, max_connections, shared_buffers, effective_cache_size` + présence de l'extension `pg_stat_statements`) ; en échec → `Group.Error = "postgres_injoignable"` avec les lignes venant de la conf (port, locale ICU).
- Masquage : `d.Masker.Mask` sur `Check.Detail`, `Check.Fix` et chaque ligne de journal d'unité ; `MaskDBLog` sur les journaux des deux conteneurs (`Filtered:true`).

- [ ] **Step 1: Tests** (Runner simulé, dans le style de `internal/units` et `internal/install`) :
  - `TestCollect_ServicesStates` : sortie `systemctl show` simulée → service actif (`Since`), service en échec, minuterie (`LastRun`, `LastResult:"success"`, `NextRun`) ; conteneur `running` avec `RestartCount 2` → `Restarts:2`.
  - `TestCollect_DisabledModule` : `sauvegardes` désactivé → `basalith-backup.timer` `Present:false`, `Error:""`, absent de `Logs`, et `systemctl show` n'est pas appelé pour lui ; `certificat` actif sans fichier d'unité (LoadState `not-found`) → `Error:"absente"`.
  - `TestCollect_NoSecretAnywhere` : secrets `S3CRET-pass`, `admin-dsn-pw` dans la conf ; semés dans une ligne `journalctl`, une ligne `docker logs` (`postgres://u:S3CRET-pass@h/db`), un `Check.Detail` → `json.Marshal(snapshot)` ne contient ni `S3CRET-pass` ni `admin-dsn-pw`.
  - `TestCollect_DockerDown` : `docker inspect` échoue → conteneurs `Error:"docker_injoignable"`, le reste rempli.
  - `TestCollect_PostgresDown` : `d.PG` en erreur → groupe Postgres `Error:"postgres_injoignable"` avec la ligne Port.
  - `TestCollect_SecretsAsDefined` : `BASALITH_S3_SECRET_KEY` défini → ligne `Secret:true, Value:"définies"` (clés S3) ; absent → « absentes » ; mot de passe d'authentification du pooler → « défini ».
  - `TestCollect_LineCap` : une ligne de 2 000 octets UTF-8 (caractères accentués) → 500 octets au plus, UTF-8 valide.
  - `TestWrite_CapAndMode` : un relevé de 3 Mo de journaux → fichier ≤ 1 Mo, chaque journal a perdu ses lignes les plus anciennes, écrit `0640 root:basalith` (vérifié via `system.Files` simulé).
  - `TestCollect_PendingIsSkipped`, `TestCollect_NothingToDoIsEmpty`.
- [ ] **Step 2:** `go test ./internal/inventaire/` — FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test -race ./internal/inventaire/ ./internal/units/` — PASS ; `make lint`.
- [ ] **Step 5:** Commit `feat(inventaire): relevé du serveur, masqué, plafonné`.

### Task 3: Commande, unités, installation, doctor

**Files:**
- Create: `internal/cli/inventaire.go`, `internal/cli/inventaire_test.go`, `cmd/basalith/inventaire.go`
- Modify: `internal/cli/root.go` (`Deps.Inventaire func(ctx context.Context) error`, commande enregistrée), `cmd/basalith/main.go` (câblage), `internal/units/units.go` (unités dans `WriteUnits` et `Names()`), `internal/install/steps.go` (activer `InventaireTimer` avec `CollectorService`/`LogTrimTimer`), `internal/install/health.go` (`coreUnits` + `{units.InventaireTimer, true}`), tests existants concernés (`units_test.go`, tests d'install/health qui listent les unités).

**Interfaces:**
- Consumes: `inventaire.Collect`, `inventaire.Write` (tâche 2) ; `install.HealthWith`/`install.Health` comme `openHealth` ; `config.Load(config.DefaultFile)`.
- Produces: commande cachée `basalith inventaire` (root, sinon `ExitError` « Lance-la avec sudo : sudo basalith inventaire ») ; unités :
  - `basalith-inventaire.service` : `Type=oneshot`, root, `ExecStart=<binaire> inventaire`, même durcissement que `basalith-log-trim.service`, `TimeoutStartSec=2min`.
  - `basalith-inventaire.timer` : `OnBootSec=1min`, `OnUnitActiveSec=1min`, `AccuracySec=10s`.
- `cmd/basalith/inventaire.go` : construit `inventaire.Deps` — masqueur avec toutes les valeurs secrètes de la conf (§ Global Constraints) et, si lisible, les jetons de `/etc/basalith/alertes.conf` ; `PG` via la connexion superuser de `doctor` avec délai 2 s ; `Cert` via le statut de certificat existant ; `Version` = `buildinfo.Version`.

- [ ] **Step 1: Tests** : `TestInventaire_RequiresRoot` ; `TestInventaire_CallsDeps` ; `TestWriteUnits_Inventaire` (les deux fichiers écrits, contenu : `OnUnitActiveSec=1min`, `Type=oneshot`, `ExecStart=… inventaire`) ; `TestNames_IncludesInventaire` ; `TestHealth_CoreUnitsIncludeInventaireTimer` ; mise à jour des tests qui comptent les unités.
- [ ] **Step 2:** `go test ./internal/cli/ ./internal/units/ ./internal/install/` — FAIL.
- [ ] **Step 3:** Implémenter et câbler.
- [ ] **Step 4:** `make test-short && make lint` — PASS.
- [ ] **Step 5:** Commit `feat(inventaire): commande et minuterie root, suivies par doctor`.

### Task 4: API

**Files:**
- Create: `internal/api/inventaire.go`, `internal/api/inventaire_test.go`
- Modify: `internal/api/api.go` (`Deps.InventairePath string` ; routes), `internal/console` (passer `InventairePath` = variable `BASALITH_INVENTAIRE_PATH` si définie, sinon `units.InventairePath`).

**Interfaces:**
- Consumes: `inventaire.Read` (tâche 2).
- Produces:
  - `GET /api/v1/server/inventaire` → le `Snapshot` **sans** `logs`, plus `ageSeconds` (entier, depuis `At`) ; fichier absent → 404 `not_found` « Pas encore de relevé » ; illisible/JSON invalide → 500 `internal` (journal : `step=inventaire_read`, cause seulement).
  - `GET /api/v1/server/inventaire/journaux/{id}` → `{ "id", "lines", "filtered", "error"? , "at" }` ; `{id}` doit être une clé de `Logs` du relevé lu, sinon 404 `not_found` ; rien d'autre n'est lu ni lancé.
  - Les deux routes derrière la session (comme `/api/v1/server`), GET seulement ; sans `InventairePath` (vide) → routes absentes (404 du catch-all).
- [ ] **Step 1: Tests** : `TestInventaire_OK` (fichier de test → 200, pas de clé `logs`, `ageSeconds` ≥ 0) ; `TestInventaire_Missing` (404 « Pas encore de relevé ») ; `TestInventaire_Corrupt` (500, le journal ne contient pas le contenu du fichier) ; `TestInventaireLog_OK` ; `TestInventaireLog_UnknownID` (`basalith-x.service`, `..%2F..%2Fetc%2Fshadow` → 404) ; `TestInventaire_RequiresSession` (401).
- [ ] **Step 2:** `go test ./internal/api/ -run Inventaire` — FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `make test-short && make lint` — PASS.
- [ ] **Step 5:** Commit `feat(api): relevé du serveur et journaux en lecture seule`.

### Task 5: Page « Serveur »

**Files:**
- Create: `web/src/pages/server/Server.tsx`, `Server.test.tsx`, `ServiceRow.tsx`, `ModuleCard.tsx`, `CommandBlock.tsx` (si aucun composant « commande à copier » n'existe déjà — chercher d'abord, réutiliser `CopyButton`).
- Modify: `web/src/main.tsx` (route `/serveur`), `web/src/layout/Sidebar.tsx` (entrée « Serveur » après « État du serveur », icône lucide `Server`), `web/src/api-types.ts` (types du relevé), `web/src/styles.css` (section `/* == Serveur == */`, jetons seulement), `web/src/format.ts` si un format manque (durées « 3 j », « 2 h », « 40 s »).

**Interfaces:**
- Consumes: routes de la tâche 4 ; `useVisiblePoll`, `CopyButton`, `.pill ok|warn|err|mute`, `.card`, `.lab`.
- Produces: page conforme à la spec § 5.5 :
  1. Verdict : « Tout est en ordre » / « {n} point(s) à corriger » (échecs bloquants) / « {n} point(s) à regarder » (non bloquants seulement) ; une ligne par échec (titre, détail, `fix` dans un bloc monospace avec « Copier ») ; sous-titre « Relevé il y a {durée} · Basalith {version} ». Âge > 180 s → bandeau « Relevé arrêté depuis {durée} » + commande `sudo systemctl status basalith-inventaire.timer`, contenu en `.stale` (grisé). 404 → « Pas encore de relevé. Il arrive dans la minute qui suit l'installation ou la mise à jour. »
  2. Modules : carte par module ; pastille « Actif » (ok) / « Désactivé » (mute) ; `whenOn`/`whenOff` ; `userMustDo` en ambre si désactivé et non vide ; ligne des services (« Aucun service tant que le module est désactivé. » si off) ; commande `sudo basalith module enable|disable <nom>` à copier ; canaux pour `alertes`.
  3. Services : cœur d'abord (sans `module`), puis par module ; ligne = label, id monospace, pastille (ok / err / mute selon spec § 5.5 et § 5.6.2), état en clair (« actif depuis 3 j », « redémarré 4 fois », « dernier lancement il y a 2 h, réussi · prochain à 03 h 00 », « désactivé avec le module sauvegardes », « absente : lance sudo basalith upgrade ») ; ligne dépliable (`<details>` ou bouton `aria-expanded`) → lecture du journal à l'ouverture seulement, « Actualiser », « Copier le journal », lignes monospace (date + texte), dernière en bas, hauteur maximale avec défilement, lignes d'erreur (`/error|fatal|panic|failed|échec/i`) en `.log-err` ; « Lignes de détail retirées » si `filtered`.
  4. Configuration : groupes en deux colonnes (une sous 720 px), étiquette 11 px capitales, valeur 13 px, `mono` en monospace ; `error` de groupe → « Postgres ne répond pas ; réglages illisibles » (texte selon le code) au-dessus des lignes restantes.
- [ ] **Step 1: Tests** (`Server.test.tsx`, fetch simulé comme les autres pages) : lecture unique de `/api/v1/server/inventaire` puis relecture à 60 s seulement onglet visible (rien caché) ; aucun appel `journaux/` avant dépliage, un appel au dépliage, un de plus sur « Actualiser » ; verdicts (0 échec, 2 bloquants, 1 non bloquant) ; commande de correctif + bouton Copier ; relevé à 200 s → bandeau « Relevé arrêté depuis 3 min » ; 404 → « Pas encore de relevé » ; module désactivé → pastille « Désactivé », « Aucun service tant que le module est désactivé. », `sudo basalith module enable sauvegardes` ; service absent → texte « absente : lance sudo basalith upgrade » et pastille err ; groupe Postgres en erreur affiché ; ligne `FATAL` teintée ; « Lignes de détail retirées » ; entrée de barre latérale « Serveur » vers `/serveur` ; aucun `.btn.primary`.
- [ ] **Step 2:** `cd web && npx vitest run src/pages/server` — FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `cd web && npx vitest run && npx eslint . && npx tsc -b && cd .. && make build` — PASS.
- [ ] **Step 5:** Commit `feat(console): page Serveur (modules, services, journaux, configuration)`.

### Task 6: CHANGELOG et vérification de bout en bout locale

**Files:**
- Modify: `CHANGELOG.md` (section « Ajouté ») : « **Page Serveur** : la configuration du serveur, les six modules et ce qu'ils font, chaque service avec son état en clair et son journal récent, et les points à corriger avec la commande à copier. Lecture seule : un relevé est fait chaque minute par une minuterie root, secrets masqués ; la console ne gagne aucun droit. »

- [ ] **Step 1:** Écrire l'entrée.
- [ ] **Step 2:** Vérification locale (Linux non disponible en local : pas de systemd) : `go run ./cmd/basalith inventaire` hors root → message « Lance-la avec sudo » ; écrire un relevé de test via un petit test d'intégration `internal/inventaire` qui appelle `Collect` avec un Runner simulé et `Write` dans un dossier temporaire, puis lancer la console de développement avec `BASALITH_INVENTAIRE_PATH` pointant dessus (tâche 4) et vérifier `curl` sur les deux routes (200, sans `logs`, puis un journal).
- [ ] **Step 3:** `make test && make lint && cd web && npx vitest run && npx eslint . && npx tsc -b && cd .. && make build` — tout vert.
- [ ] **Step 4:** Commit `docs: page Serveur au CHANGELOG`.
