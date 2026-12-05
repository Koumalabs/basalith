# Refonte de la console : plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** une console où l'on voit d'un coup d'œil ce qui se passe sur une base et où l'on sait où aller : barre latérale nommée et groupée, accueil détaillé de chaque base, éditeur de tables soigné, pages Sauvegardes, Activité, Erreurs, Requêtes lentes et Réglages par base.

**Architecture:** côté Go, des lectures en plus seulement (aucune collecte ni table nouvelle) : séries par base déjà stockées dans `metrics_project`, filtres `database`, état d'une base à trois niveaux, liste des sauvegardes, état du certificat servi. Côté web, on garde React + CSS maison + TanStack, on ajoute `lucide-react`, on réécrit le Shell et les pages de base ; la logique de la grille (tri, filtres, édition, pagination) est conservée et habillée.

**Tech Stack:** Go 1.x (net/http, pgx v5, testcontainers), React 19, react-router 7, TanStack Table/Virtual, CodeMirror, vitest + Testing Library, lucide-react.

**Spec:** `docs/superpowers/specs/2026-11-14-refonte-console-design.md` (approuvée). Maquettes qui font foi pour la disposition : `docs/design/maquettes/refonte-accueil-base.html`, `docs/design/maquettes/refonte-editeur-tables.html`.

## Global Constraints

- Textes de l'interface et des erreurs d'API en français, tutoiement, comme le reste de la console.
- Aucun secret ni valeur de ligne dans une URL ou un journal (spec principale § 7). La navigation vers une ligne liée passe la valeur par l'état du routeur (`navigate(path, { state })`), jamais par la query string.
- Nouvelle dépendance web autorisée : `lucide-react` seulement, version exacte (`npm view lucide-react version` puis épinglée sans `^`), publiée depuis au moins deux semaines. Importer les icônes une par une (`import { Table2 } from "lucide-react"`).
- Pas de nouvel appel régulier : l'accueil d'une base fait au plus deux appels sondés (`useVisiblePoll`), arrêtés quand l'onglet est caché ; les données d'état restent à 60 s (`STATUS_POLL_MS`).
- Les tests existants restent verts ; un test qui vérifie une présentation qui change est mis à jour (message de commit : pourquoi), jamais supprimé sans remplaçant.
- Commandes de vérification : `go test -short ./...`, `go vet ./...`, `gofmt -l .` (vide) ; dans `web/` : `npx vitest run`, `npx eslint .`, `npm run build`.
- Commits : messages en français au format `type(portée): …`, terminés par `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Ne jamais écrire dans un fichier le nom, l'e-mail, l'hébergeur ou l'entreprise du porteur ; données d'exemple génériques (`monapp`, `alice@exemple.fr`).

## Review Focus

1. **Base sans aucune donnée** (créée il y a une minute : pas de relevé, pas de sauvegarde, pas d'erreur, collecteur arrêté) : l'accueil s'affiche sans erreur, graphiques vides avec « pas encore de mesure », état *sain*, pas « attention » pour une sauvegarde manquante si la base a moins de 26 h. → tests en Task 3 et Task 7.
2. **Routes `/status/*` absentes** (`Deps.Status` nil, console sans collecteur) : l'accueil et les pages Activité/Erreurs/Requêtes lentes disent « mesures indisponibles » au lieu de casser. → tests en Task 7 et Task 8.
3. **Pooler sans TLS** (`sslmode=disable`, cas du dev) ou poignée de main qui échoue : la ligne services dit « TLS désactivé » / « certificat illisible », jamais de plantage ni d'attente de plus de 3 s sur `/api/v1/server`. → tests en Task 4.
4. **Clé étrangère vers une table d'un autre schéma, ou valeur NULL** : le bouton → n'apparaît pas pour NULL ; pour un autre schéma, il ouvre la bonne table avec le filtre. → test en Task 10.
5. **Nom de base avec caractères à encoder** (`a_b`, majuscules interdites mais `_` et chiffres permis) et base supprimée pendant qu'une page est ouverte : liens encodés, 404 → message « Aucun projet » sur toutes les nouvelles pages. → tests en Task 6 et Task 9.

---

### Task 1 : Séries par base complètes et filtre `project`

**Files:**
- Modify: `internal/store/metrics.go` (`ProjectSeries`)
- Modify: `internal/status/service.go` (`Projects`)
- Modify: `internal/api/status.go` (`StatusService.Projects`, `getStatusProjects`)
- Test: `internal/store/metrics_test.go`, `internal/api/status_test.go`

**Interfaces:**
- Produces (Go) :
  ```go
  // store
  type ProjectPoint struct {
      QueriesPerSec *float64
      Connections   *float64 // moyenne sur la tranche
      SizeBytes     *int64   // dernière valeur de la tranche
  }
  func (s *Store) ProjectSeries(ctx context.Context, since time.Time, bucket time.Duration, project string) (map[string][]ProjectPoint, error) // project "" : toutes
  // status
  func (s *Service) Projects(ctx context.Context, rng, bucket time.Duration, project string) (map[string][]store.ProjectPoint, error)
  ```
- Produces (HTTP) : `GET /api/v1/status/projects?range=1h|24h|7d[&project=<nom>]` →
  `{"bucketSeconds": n, "projects": {"<nom>": [q, …]}, "series": {"<nom>": {"queriesPerSec": [..], "connections": [..], "sizeBytes": [..]}}}`. La clé `projects` (requêtes/s seules) reste pour `useActivity` et les cartes de la liste. `project` invalide → 400 (`engine.ValidateProjectName`) ; projet sans relevé → `series` sans cette clé (pas de 404 : la route ne connaît pas la liste des projets).
- Produces (TS, `web/src/api-types.ts`) : `export type ProjectSeries = { queriesPerSec: (number|null)[]; connections: (number|null)[]; sizeBytes: (number|null)[] };`

- [ ] **Step 1 : tests qui échouent.** `TestProjectSeries_AllColumns` (store, testcontainers) : deux relevés dans la même tranche pour `blog` (connexions 2 et 4, tailles 100 et 150, q/s 1 et 3) → point = `{QueriesPerSec: 2, Connections: 3, SizeBytes: 150}` ; `TestProjectSeries_FilterProject` : avec `project="blog"`, la carte n'a que `blog`. API : `TestStatusProjects_Series` (faux service) vérifie le JSON `series.blog.connections` et que `projects.blog` reste le tableau des q/s ; `TestStatusProjects_BadProject` : `?project=..%2F` → 400.
- [ ] **Step 2 :** `go test ./internal/store/ ./internal/api/ -run 'ProjectSeries|StatusProjects'` → FAIL (compilation).
- [ ] **Step 3 : implémenter.** SQL : `avg(queries_per_sec)`, `avg(connections)::float8`, et la taille de la dernière ligne de la tranche (`(array_agg(size_bytes ORDER BY at DESC))[1]`), avec `AND ($3 = '' OR project = $3)`. Garder l'alignement sur les tranches globales tel qu'il est.
- [ ] **Step 4 :** relancer → PASS ; `go test -short ./...`.
- [ ] **Step 5 : commit** `feat(status): séries par base complètes (connexions, taille) et filtre project`.

### Task 2 : Erreurs et requêtes lentes filtrées par base

**Files:**
- Modify: `internal/store/metrics.go` (`RecentErrors`, `ErrorGroups`), `internal/status/slow.go`, `internal/status/service.go`, `internal/api/status.go`
- Test: `internal/store/metrics_test.go`, `internal/status/slow_test.go`, `internal/api/status_test.go`

**Interfaces:**
- Produces (Go) : paramètre `database string` ajouté en dernier à `Store.RecentErrors`, `Store.ErrorGroups`, `status.SlowQueries`, `Service.SlowQueries`, `Service.Errors`, et à l'interface `api.StatusService` (`""` : toutes les bases).
- Produces (HTTP) : `?database=<nom>` sur `/api/v1/status/errors` et `/api/v1/status/slow-queries`. Nom invalide → 400 ; nom valide qui n'est pas un projet (absent de `Projects.List`) → 404 `codeProjectNotFound` « Aucun projet <nom>. ». Avec `database`, les erreurs sans base (`database = ''`, typiquement le pooler) sont exclues ; la limite porte sur la base.

- [ ] **Step 1 : tests.** `TestRecentErrors_Database` : 3 erreurs (`blog`, `shop`, `''`) → filtre `blog` rend 1 ligne ; `TestErrorGroups_Database` idem ; `TestSlowQueries_Database` (testcontainers, pg_stat_statements comme les tests existants) : la clause `datname = $2` ne garde que la base demandée ; API : `TestStatusErrors_UnknownDatabase` → 404, `TestSlowQueries_DatabasePassed` (le faux service reçoit `"blog"`).
- [ ] **Step 2 :** lancer → FAIL.
- [ ] **Step 3 :** SQL `AND ($n = '' OR database = $n)` ; dans `slowSQL`, même forme sur le nom de base. Le 404 réutilise `s.d.Projects.List`.
- [ ] **Step 4 :** PASS + `go test -short ./...`.
- [ ] **Step 5 : commit** `feat(status): erreurs et requêtes lentes filtrables par base`.

### Task 3 : État d'une base sur trois niveaux, avec sa raison

**Files:**
- Modify: `internal/api/projects.go` (`projectStatus`, `projectBody`, `toProjectBodies`)
- Test: `internal/api/projects_test.go`
- Modify: `web/src/api-types.ts` (`Project`)

**Interfaces:**
- Produces (HTTP) : `projectBody.status` ∈ `"sain" | "attention" | "alerte"` et nouveau champ `statusReason string` (vide si sain).
- Produces (Go) :
  ```go
  // store : premier relevé connu de chaque projet (min(at) de metrics_project).
  func (s *Store) ProjectsFirstSeen(ctx context.Context) (map[string]time.Time, error)
  // status.Service et api.StatusService
  FirstSeen(ctx context.Context) (map[string]time.Time, error)

  type statusInput struct {
      Connections, MaxConnections int
      BackupsEnabled bool
      LastBackup     *time.Time // nil : aucune
      FirstSeen      *time.Time // nil : inconnu (pas de relevé, ou pas de service d'état)
      RecentErrors   int        // erreurs Postgres de la base dans la dernière heure
      Now            time.Time
  }
  func projectStatus(in statusInput) (status, reason string)
  ```
  Postgres ne donne pas de date de création de base à un rôle non superuser : l'âge d'une base se lit dans le premier relevé du collecteur.
- Règles, dans l'ordre (la première qui s'applique gagne) :
  1. connexions ≥ 80 % du max → `alerte`, « N connexions sur M : la base approche de la limite. »
  2. sauvegardes actives et (dernière sauvegarde plus vieille que 26 h, ou aucune alors que `FirstSeen` est plus vieux que 26 h) → `attention`, « Pas de sauvegarde depuis plus de 26 h. » ; `FirstSeen` nil et aucune sauvegarde → règle ignorée.
  3. `RecentErrors ≥ 1` → `attention`, « N erreurs Postgres dans la dernière heure. » (« 1 erreur Postgres » au singulier)
  4. sinon `sain`, raison vide.

- [ ] **Step 1 : tests** table-driven `TestProjectStatus` : les 4 règles, l'ordre (alerte l'emporte), base vue depuis 2 h sans sauvegarde → sain, `FirstSeen` nil sans sauvegarde → sain, sauvegardes désactivées → jamais la règle 2, singulier/pluriel. `TestProjectsFirstSeen` (store, testcontainers). `TestListProjects_StatusWithoutStatusService` : `Deps.Status` nil → règles 2 (partie « aucune ») et 3 ignorées, pas d'erreur.
- [ ] **Step 2 :** FAIL.
- [ ] **Step 3 :** dans `listBodies`, au plus deux lectures par liste, jamais une par base : `Status.FirstSeen` et `Status.Errors(ctx, "postgres", 500, "")` (comptage par `database` sur la dernière heure). Une erreur de ces lectures est journalisée et ne casse pas la liste (règles concernées ignorées).
- [ ] **Step 4 :** PASS ; vérifier que `Projects.tsx` et `Project.tsx` compilent (le type TS passe à l'union de trois valeurs) ; `npx vitest run`.
- [ ] **Step 5 : commit** `feat(console): état d'une base sur trois niveaux, avec la raison`.

### Task 4 : Liste des sauvegardes et ligne « services » de `/api/v1/server`

**Files:**
- Create: `internal/tlsprobe/tlsprobe.go`, `internal/tlsprobe/tlsprobe_test.go`
- Modify: `internal/install/health.go` (`checkTLS` utilise `tlsprobe`), `internal/api/api.go` (`BackupService`, `Deps`), `internal/api/server.go`, `internal/api/projects.go` (nouvelle route), `internal/console/run.go`, `internal/console/backups.go` (ou le fichier qui définit `backups{dir}`)
- Test: `internal/api/server_test.go`, `internal/api/projects_test.go`, `internal/install/health_test.go` (inchangé, doit rester vert)
- Modify: `web/src/api-types.ts`

**Interfaces:**
- Produces (Go) :
  ```go
  package tlsprobe
  var ErrNoTLS = errors.New("le pooler ne propose pas TLS")
  // Handshake envoie la SSLRequest Postgres sur conn puis fait la poignée de main TLS.
  func Handshake(ctx context.Context, conn net.Conn, serverName string, roots *x509.CertPool) (tls.ConnectionState, error)
  ```
  `checkTLS` garde ses messages actuels en distinguant `errors.Is(err, ErrNoTLS)` et les autres étapes (l'erreur porte l'étape : écriture, lecture de la réponse, poignée de main — types d'erreur exportés au choix du constructeur).
- `api.BackupService` gagne `List(db string) ([]backup.Backup, error)` (implémenté par `backups{dir}` via `backup.List`).
- `api.Deps` gagne `BackupTime string` (`"03:00"`, constante partagée avec le minuteur : exporter `units.BackupOnCalendarTime = "03:00"` et l'utiliser dans le gabarit `basalith-backup.timer`) et `CertStatus func(ctx context.Context) CertInfo` (nil : inconnu).
  ```go
  type CertInfo struct {
      Mode     string     `json:"mode"`     // "letsencrypt" | "fourni" | "aucun" (sslmode=disable)
      NotAfter *time.Time `json:"notAfter"` // nil : illisible
  }
  ```
  Dans `console/run.go`, `CertStatus` fait la poignée de main avec `PublicHost:PoolerPort` (timeout 3 s) et **met le résultat en cache 1 h** (un mutex, une valeur, une date) : une poignée de main par heure au plus, jamais à chaque sondage. `Mode` vient de `cfg.Modules.On(modules.Certificat)` et `cfg.SSLMode`.
- Produces (HTTP) :
  - `/api/v1/server` gagne `"backupTime": "03:00"` et `"certificate": {"mode": …, "notAfter": …|null}`.
  - `GET /api/v1/projects/{name}/backups` → `{"backups": [{"file": "<nom de fichier seul>", "at": RFC3339, "sizeBytes": n}], "retentionDays": n, "enabled": bool}` ; projet inconnu → 404 comme les autres routes ; jamais le chemin complet.

- [ ] **Step 1 : tests.** `TestHandshake_NoTLS` (serveur de test qui répond `N`) → `ErrNoTLS` ; `TestHandshake_OK` (serveur `S` + `tls.Server` avec certificat de test) → `PeerCertificates[0].NotAfter` attendu. `TestServer_Certificate` : `CertStatus` faux → JSON ; `CertStatus` nil → `"certificate": {"mode": "", "notAfter": null}` ; `TestServer_BackupTime`. `TestProjectBackups_List` : 2 sauvegardes → fichiers sans chemin, du plus récent au plus ancien ; `TestProjectBackups_Unknown` → 404. `TestCertCache_OneHandshakePerHour` (horloge injectée) : deux appels à 10 min d'écart → une poignée de main.
- [ ] **Step 2 :** FAIL.
- [ ] **Step 3 :** implémenter ; `health_test.go` doit passer sans modification.
- [ ] **Step 4 :** `go test -short ./...`, `go vet ./...`, `gofmt -l .`.
- [ ] **Step 5 : commit** `feat(console): liste des sauvegardes d'une base et état du certificat servi`.

### Task 5 : Fondations visuelles — icônes, typographie, structure de page

**Files:**
- Modify: `web/package.json`, `web/package-lock.json` (lucide-react)
- Create: `web/src/layout/Sidebar.tsx`, `web/src/layout/Sidebar.test.tsx`, `web/src/layout/BaseSwitcher.tsx`
- Modify: `web/src/layout/Shell.tsx`, `web/src/layout/Shell.test.tsx`, `web/src/styles.css`, `web/src/main.tsx`
- Create: `web/src/pages/base/` (dossier des nouvelles pages de base)

**Interfaces:**
- Produces : routes (dans `main.tsx`, toutes sous `<Shell>`) :
  `/projets/:name` (Accueil), `/projets/:name/tables[/:schema/:table]`, `/projets/:name/sql`, `/projets/:name/connect`, `/projets/:name/sauvegardes`, `/projets/:name/activite`, `/projets/:name/erreurs`, `/projets/:name/requetes-lentes`, `/projets/:name/reglages`. Les pages pas encore écrites rendent `<Placeholder title=… />` jusqu'à leur tâche.
- `Sidebar` : dans une base, quatre groupes (`<nav aria-label="Navigation">`, chaque groupe un `<ul>` séparé par un trait) :
  1. Accueil (`House`) · Tables (`Table2`) · SQL (`SquareTerminal`)
  2. Connexion (`Plug`) · Sauvegardes (`Archive`)
  3. Activité (`Activity`) · Erreurs (`TriangleAlert`) · Requêtes lentes (`Timer`)
  4. en bas : Réglages de la base (`Settings`) · Tous les projets (`LayoutGrid`) · État du serveur (`Gauge`)
  Hors d'une base : Projets (`LayoutGrid`) · Nouvelle base (`Plus`) · État du serveur (`Gauge`).
  Chaque lien : icône 16 px trait 1,6 + nom ; repliable (bouton `PanelLeft` en bas, `aria-label="Replier la barre"` / « Déplier la barre ») ; état replié mémorisé dans `localStorage["basalith.sidebar"]` dans un try/catch ; replié, le nom reste en `aria-label` et `title`.
- `BaseSwitcher` : dans l'en-tête, bouton « <nom> ⌄ » qui ouvre la liste des bases (`/api/v1/projects`, lu à l'ouverture seulement) et « Tous les projets ». Le fil d'Ariane actuel est remplacé par : logo / BaseSwitcher / (titre de la page courante si ce n'est pas l'accueil).
- `TopActions` / `#connect-slot` : supprimés ; Connect devient un bouton fixe de l'en-tête dans une base (`Plug`, « Connect »).
- CSS : police du corps `-apple-system, BlinkMacSystemFont, "Segoe UI", Inter, sans-serif` 14 px ; monospace (`ui-monospace, Menlo, monospace`) seulement pour `.mono`, `code`, l'éditeur SQL et les cellules de la grille ; titres de page 28 px / 600 ; variables de couleur reprises des maquettes (`--line #262626`, `--mut #a1a1a1`, `--dim #707070`, accent `#3ecf8e`).

- [ ] **Step 1 : tests.** `Sidebar.test.tsx` : dans `/projets/monapp/tables`, les 11 liens existent avec leur nom accessible et `href` encodé, « Tables » a `aria-current="page"` ; hors base, 3 liens ; repli : clic → les noms disparaissent visuellement mais `getByRole("link", {name: "Tables"})` réussit encore, et la valeur est écrite dans `localStorage` ; `localStorage` qui lève une exception → la barre s'affiche dépliée sans erreur. `Shell.test.tsx` mis à jour : plus de `#connect-slot`, bouton Connect présent dans une base. Nom `a_b1` → `href="/projets/a_b1/erreurs"`.
- [ ] **Step 2 :** `npx vitest run src/layout` → FAIL.
- [ ] **Step 3 :** installer lucide-react (version exacte), écrire `Sidebar`, `BaseSwitcher`, refaire `Shell` et la base de `styles.css` ; retirer les `<svg>` écrits à la main du Shell.
- [ ] **Step 4 :** `npx vitest run`, `npx eslint .`, `npm run build` ; noter la taille du paquet JS avant/après dans le message de commit (attendu : moins de +30 Ko gzip).
- [ ] **Step 5 : commit** `feat(console): barre latérale nommée et groupée, icônes Lucide, nouvelle typographie`.

### Task 6 : Pages de base communes — chargement, 404, « mesures indisponibles »

**Files:**
- Create: `web/src/pages/base/useBase.ts`, `web/src/pages/base/useBase.test.tsx`, `web/src/pages/base/BasePage.tsx`

**Interfaces:**
- Produces :
  ```ts
  // Lit le projet et le serveur, sondés comme aujourd'hui (useVisiblePoll, 15 s).
  export function useBase(name: string): { project: Project | null; server: ServerInfo | null; notFound: boolean; error: string | null; pause: (on: boolean) => void };
  // Gabarit de page : titre, sous-titre, enfant ; gère notFound (« Aucun projet <nom>. » + lien Tous les projets) et error (role="alert").
  export function BasePage(props: { name: string; title: string; base: ReturnType<typeof useBase>; actions?: ReactNode; children: ReactNode }): JSX.Element;
  export function Unavailable(): JSX.Element; // « Mesures indisponibles : le collecteur ne tourne pas ou la console a démarré sans lui. »
  ```
- [ ] **Step 1 : tests** `useBase` : 404 → `notFound` et arrêt du sondage ; `pause(true)` arrête le sondage (utilisé pendant une suppression) ; `BasePage` rend le message 404 avec le nom.
- [ ] **Step 2 :** FAIL.
- [ ] **Step 3 :** extraire la logique aujourd'hui dans `Project.tsx` (`ProjectView`).
- [ ] **Step 4 :** PASS.
- [ ] **Step 5 : commit** `refactor(console): chargement commun des pages d'une base`.

### Task 7 : Accueil d'une base

**Files:**
- Modify: `web/src/pages/Project.tsx` (devient l'accueil), `web/src/pages/Project.test.tsx`
- Create: `web/src/pages/base/ServicesRow.tsx`, `web/src/pages/base/useBaseSeries.ts`

**Interfaces:**
- Consumes : Task 1 (`series`), Task 2 (`?database=`), Task 3 (`status`, `statusReason`), Task 4 (`certificate`, `backupTime`, liste des sauvegardes), Task 6 (`useBase`, `BasePage`, `Unavailable`), `LineChart` existant.
- `useBaseSeries(name, range: StatusRange)` : un appel sondé à 60 s qui lit **en parallèle** `/api/v1/status/projects?range=…&project=…`, `/api/v1/status/errors?database=…&limit=5&source=postgres` et `/api/v1/status/slow-queries?database=…&limit=5&order=mean` ; un 404 de `/status/*` (pas de collecteur) → `{ unavailable: true }`. Avec `useBase`, cela fait les deux appels sondés autorisés.
- Contenu, dans l'ordre (maquette `refonte-accueil-base.html`) :
  - titre = nom ; ligne `hôte:port/nom` en `.mono` + bouton Copier (presse-papiers, retour « Copié » 2 s) + bouton Connect.
  - 4 cases : État (pastille verte/ambre/rouge + `statusReason` ou « aucune erreur dans la dernière heure »), Taille (`formatSize` + « N tables »), Connexions (`actives / max`), Dernière sauvegarde (date + `formatAgo`, ou « Aucune sauvegarde » + « La première a lieu cette nuit à <backupTime>. » ; sauvegardes désactivées → « Sauvegardes désactivées »).
  - ligne services : Postgres `<version>` ; Pooler `TLS` / `sans TLS` ; Certificat (`letsencrypt` → « Let's Encrypt · valable N jours », `fourni` → « fourni · valable N jours », `aucun` → « TLS désactivé », `notAfter` nul → « certificat illisible ») ; Sauvegardes (« chaque nuit à 03:00 » / « désactivées »).
  - « Activité de la base » avec boutons 1 h / 24 h / 7 j et trois `LineChart` : Requêtes/s, Connexions, Taille ; série vide → « Pas encore de mesure ».
  - deux cartes : Dernières erreurs (5, sévérité colorée, date relative ; lien « Toutes les erreurs » → `/erreurs`) et Requêtes les plus lentes (5, SQL tronqué en `.mono`, durée moyenne et nombre d'appels ; lien → `/requetes-lentes`).
  - supprimés : boutons Régénérer et Supprimer, tuile « Base principale », texte « version 3 ».

- [ ] **Step 1 : tests** (`Project.test.tsx`, API simulée comme aujourd'hui) : les 4 cases avec leurs valeurs ; `status: "attention"` + raison affichée ; base sans relevé ni sauvegarde → « Pas encore de mesure » ×3 et « Aucune sauvegarde » ; `/status/*` en 404 → `Unavailable` à la place des graphiques et des deux cartes, le reste s'affiche ; `certificate.mode = "aucun"` → « TLS désactivé » ; changer de période relance la lecture avec `range=7d` ; plus aucun bouton « Supprimer la base » sur la page ; nombre d'appels sondés distincts ≤ 2 (compter les URL de sondage dans le faux `fetch` sur deux tours).
- [ ] **Step 2 :** FAIL.
- [ ] **Step 3 :** implémenter.
- [ ] **Step 4 :** PASS ; `npx eslint .`.
- [ ] **Step 5 : commit** `feat(console): accueil d'une base (état, services, activité, erreurs, requêtes lentes)`.

### Task 8 : Pages Activité, Erreurs, Requêtes lentes d'une base

**Files:**
- Create: `web/src/pages/base/Activity.tsx`, `web/src/pages/base/Errors.tsx`, `web/src/pages/base/SlowQueries.tsx` (+ tests)
- Modify: `web/src/pages/status/Status.tsx` (extraire les tableaux d'erreurs et de requêtes lentes en composants partagés `ErrorsTable`, `SlowQueriesTable`, sans changer son rendu), `web/src/main.tsx`

**Interfaces:**
- `ErrorsTable({ recent, groups, showDatabase })`, `SlowQueriesTable({ queries, order, onOrder, showDatabase })` : la colonne « Base » disparaît dans une base.
- Activité : mêmes trois graphiques que l'accueil, plus grands, avec la période dans l'URL (`?periode=1h|24h|7d`, valeur sans donnée sensible).
- Erreurs : `?database=<nom>&limit=50`, filtre Postgres / Pooler (le pooler sera souvent vide, c'est attendu : message « Aucune erreur du pooler attribuée à cette base. »).
- Requêtes lentes : `?database=<nom>&limit=50`, tri Moyenne / Total.
- [ ] **Step 1 : tests** : chaque page appelle la bonne URL avec `database` encodé ; `Status.test.tsx` existant reste vert sans modification ; 404 de `/status/*` → `Unavailable`.
- [ ] **Step 2 :** FAIL. **Step 3 :** implémenter. **Step 4 :** PASS.
- [ ] **Step 5 : commit** `feat(console): activité, erreurs et requêtes lentes par base`.

### Task 9 : Pages Sauvegardes et Réglages de la base

**Files:**
- Create: `web/src/pages/base/Backups.tsx`, `web/src/pages/base/Settings.tsx` (+ tests)
- Modify: `web/src/pages/Connect.tsx` (retirer « Régénérer le mot de passe » s'il y est encore : il vit dans Réglages ; Connect garde l'affichage des URL), `web/src/pages/Connect.test.tsx`, `web/src/main.tsx`

**Interfaces:**
- Consumes : `GET /api/v1/projects/{name}/backups` (Task 4), `POST …/reset-password`, `DeleteDialog` (inchangé).
- Sauvegardes : tableau Date · Taille (plus récente en premier) ; en tête la politique « Chaque nuit à 03:00 · conservées N jours » (ou « Sauvegardes désactivées » + la commande `sudo basalith module enable sauvegardes`) ; sous chaque ligne ou dans un bloc unique, la commande à copier `sudo basalith restore <nom> <fichier>` ; liste vide → « Aucune sauvegarde pour l'instant. La première a lieu cette nuit à 03:00. »
- Réglages : section « Mot de passe » (bouton Régénérer, confirmation, puis affichage des nouvelles URL comme aujourd'hui dans Connect) ; section « Zone dangereuse » encadrée de rouge, bouton « Supprimer la base » → `DeleteDialog` ; après suppression, `navigate("/", { state: { deleted, warning } })` comme aujourd'hui ; pendant la suppression, `useBase.pause(true)`.
- [ ] **Step 1 : tests** : Sauvegardes affiche 2 lignes et la commande avec le nom de fichier ; aucune URL d'appel ne contient de mot de passe ; Réglages : régénérer → nouvelles URL affichées ; supprimer → redirection vers `/` ; base supprimée pendant l'affichage (404) → message « Aucun projet ».
- [ ] **Step 2 :** FAIL. **Step 3 :** implémenter (déplacer, pas dupliquer, le code de régénération). **Step 4 :** PASS.
- [ ] **Step 5 : commit** `feat(console): pages Sauvegardes et Réglages d'une base`.

### Task 10 : Éditeur de tables — liste, en-têtes, cellules, navigation par clé étrangère

**Files:**
- Modify: `web/src/pages/explorer/TableList.tsx`, `Tables.tsx`, `DataGrid.tsx`, `cells.ts`, leurs tests ; `web/src/styles.css`
- Create: `web/src/pages/explorer/widths.ts`, `widths.test.ts`

**Interfaces:**
- `export function initialWidth(type: string, sample: (string | null)[], name: string): number` dans `widths.ts` : bornes 72–420 px ; base par type (entiers/booléens 90, numériques 110, uuid 300, dates/timestamps 210, texte 180, json 260) ; élargie si le nom de colonne ou les 50 premières valeurs (≈ 7,5 px par caractère + 32 de marge) dépassent ; redimensionnement manuel inchangé.
- `ColumnMeta` gagne la cible structurée : `fk: { schema: string; table: string; column: string } | null` (au lieu d'une chaîne) ; les libellés existants sont reconstruits à partir d'elle.
- Navigation : bouton → (`ArrowRight`, `aria-label="Ouvrir la ligne liée dans <schema>.<table>"`) dans chaque cellule non NULL d'une colonne clé étrangère ; clic → `navigate(/projets/<n>/tables/<schema>/<table>, { state: { filter: { column, op: "eq", value } } })` ; `Tables`/`DataGrid` lisent `location.state.filter` à l'ouverture et l'appliquent comme filtre actif (visible et retirable comme un filtre normal).
- Présentation (maquette `refonte-editeur-tables.html`) : icône `Table2` devant chaque table et onglet ; recherche avec `Search` ; ligne active marquée ; en-tête = icône (`KeyRound` ambre pour la clé primaire, `Link` pour une clé étrangère) + nom en gras + type en grisé + menu `ChevronDown` (Trier ↑, Trier ↓, Filtrer sur cette colonne) ; cases à cocher dessinées (CSS sur `input[type=checkbox]`, focus visible) ; hauteur de ligne 40 px ; nombres alignés à droite (`tabular-nums`) ; NULL en grisé ; icône `Maximize2` au survol pour ouvrir la ligne (Task 11).
- [ ] **Step 1 : tests** : `widths.test.ts` (int4 → 90, timestamp → 210, texte long → borné à 420, nom de colonne long élargit) ; DataGrid : clé étrangère `userId` → bouton présent pour une valeur, absent pour NULL ; clic → `navigate` appelé avec le state attendu et **une URL sans la valeur** ; ouverture avec `state.filter` → requête `rows` contenant ce filtre ; clé étrangère vers un autre schéma → bon chemin ; tests existants de tri, filtres, édition, suppression multiple, pagination : verts.
- [ ] **Step 2 :** FAIL. **Step 3 :** implémenter. **Step 4 :** PASS + `npx eslint .`.
- [ ] **Step 5 : commit** `feat(explorateur): en-têtes typés, largeurs selon le contenu, saut vers la ligne liée`.

### Task 11 : Éditeur de tables — actions rapides et panneau latéral

**Files:**
- Create: `web/src/pages/explorer/RowPanel.tsx` (remplace `RowDialog.tsx`, dont `initialEntries`/`toValues` sont déplacés, tests compris), `web/src/pages/explorer/csv.ts`, `csv.test.ts`
- Modify: `DataGrid.tsx`, `DataGrid.test.tsx`
- Delete: `RowDialog.tsx`, `RowDialog.test.tsx` (après déplacement de leurs tests vers `RowPanel.test.tsx`)

**Interfaces:**
- `RowPanel({ table, columns, initial?: Record<string, DbValue>, mode: "insert" | "view", error, busy, onSubmit(values, again: boolean), onClose })` : panneau à droite (`<aside role="dialog" aria-modal="false" aria-labelledby>`), Échap ferme, focus sur le premier champ modifiable ; chaque champ affiche nom + type + « obligatoire » (non nullable sans défaut) + défaut (`auto` pour identity, sinon l'expression) ; boutons Annuler, **Enregistrer et nouvelle** (`again = true` : vide les champs et garde le panneau ouvert), Enregistrer.
- Barre d'outils : Filtrer, Trier, Exporter CSV (`Download`), Actualiser (`RefreshCw`), **Insérer ▾** (`Plus`) → menu : « Nouvelle ligne » (raccourci ⌘I / Ctrl+I quand la grille a le focus), « Dupliquer la ligne choisie » (actif si exactement 1 ligne choisie ; pré-remplit le panneau en mettant en mode défaut les colonnes de la clé primaire, identity et generated).
- Sélection : barre « N ligne(s) choisie(s) » avec Dupliquer (si N = 1), Copier en JSON (tableau d'objets `{colonne: valeur texte|null}`, presse-papiers), Supprimer (confirmation existante).
- `export function toCSV(columns: string[], rows: (string | null)[][]): string` dans `csv.ts` : RFC 4180, séparateur `,`, guillemets doublés, NULL → champ vide, BOM UTF-8 en tête ; fichier `<table>.csv` produit dans le navigateur (`Blob`), page affichée seulement (le libellé le dit : « Exporter cette page en CSV »).
- Ouvrir une ligne (`Maximize2` au survol) → `RowPanel` en mode `view` (lecture, valeurs complètes via la route existante de lecture d'une ligne quand la cellule est tronquée).
- [ ] **Step 1 : tests** : `csv.test.ts` (virgule, guillemet, saut de ligne, NULL, BOM) ; Insérer → Nouvelle ligne → saisie → Enregistrer et nouvelle → 2 insertions consécutives, panneau toujours ouvert ; Dupliquer : la clé primaire est en « défaut », les autres champs repris ; Copier en JSON : contenu exact ; ⌘I ouvre le panneau ; tests de `RowDialog` déplacés et verts.
- [ ] **Step 2 :** FAIL. **Step 3 :** implémenter. **Step 4 :** PASS + eslint + build.
- [ ] **Step 5 : commit** `feat(explorateur): panneau latéral, insertion en série, dupliquer, copier en JSON, export CSV`.

### Task 12 : Harmonisation, documentation et vérification dans un vrai navigateur

**Files:**
- Modify: `web/src/pages/Projects.tsx` (cartes : état trois niveaux, typographie), `web/src/pages/status/Status.tsx` (présentation), `web/src/pages/explorer/SqlEditor.tsx` (en-tête et icônes seulement), `web/src/layout/CommandPalette.tsx` (entrées pour les nouvelles pages d'une base)
- Modify: `CHANGELOG.md`, `README.md` (captures ou description de la console si le README en a), `docs/` page qui décrit la console (la trouver avec `grep -rl "console" docs/*.md`)
- [ ] **Step 1 : tests** : palette ⌘K propose « Sauvegardes de monapp », « Erreurs de monapp »… quand on est dans une base ; carte de la liste des projets en `attention` → pastille ambre et raison en infobulle.
- [ ] **Step 2 :** FAIL. **Step 3 :** implémenter. **Step 4 :** `npx vitest run`, `npx eslint .`, `npm run build`, `go test -short ./...`.
- [ ] **Step 5 : vérification réelle.** Pile de dev (`make dev-stack`, binaire reconstruit avec `make build`, `bin/basalith console`) ; dans Chrome, parcourir chaque page d'une base, la liste et l'état du serveur ; comparer à la maquette ; **compter les requêtes `/api/` sur 20 s** depuis l'accueil d'une base : au plus 2 URL sondées, pas plus d'un passage par 15 s pour `useBase` et par 60 s pour les séries. Joindre les chiffres au rapport.
- [ ] **Step 6 : commit** `docs(console): refonte décrite, CHANGELOG` (et `feat(console): …` pour le code de cette tâche).
