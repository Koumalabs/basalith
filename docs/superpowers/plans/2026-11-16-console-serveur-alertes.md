# Pages du serveur et alertes depuis la console — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** ranger les pages du serveur dans la barre latérale (Santé, Modules, Services, Mises à jour, Alertes, Configuration) et configurer Discord / Telegram depuis la console, sans donner de droit root à la console.

**Architecture:** partie 1, interface seulement : routes et barre latérale, les cartes existantes deviennent des pages. Partie 2 : la console dépose une demande JSON dans un dossier tmpfs (`/run/basalith/alertes`) ; une unité `.path` lance `basalith alertes demande` (root), qui valide, applique par les chemins de la CLI, supprime la demande et écrit un résultat sans secret (`/var/lib/basalith/alertes-resultat.json`). L'état des canaux et de la surveillance vient de `modules.json`.

**Tech Stack:** Go (cobra, testify, `system.Files`, `system.Runner`, systemd), React 19 + react-router + vitest.

**Spec:** `docs/superpowers/specs/2026-11-16-console-serveur-alertes-design.md`

## Global Constraints

- Aucun trait, liseré, soulignement, bordure ni halo de couleur sur un élément actif, choisi ou en alerte ; actif = fond + texte ; seul `:focus-visible` est permis ; `web/src/styles.test.tsx` garde chaque nouvelle classe.
- Un secret (URL du webhook, jeton Telegram, identifiant de discussion) n'est jamais réaffiché, renvoyé par l'API, journalisé, mis dans une URL, ni écrit sur un disque persistant.
- La console ne gagne qu'un seul chemin en écriture : `/run/basalith/alertes` ; jamais root, jamais `/etc/basalith`.
- Demande : JSON strict, champs inconnus refusés, ≤ 4 Kio, ignorée et supprimée si plus vieille que 45 s ; verrou commun attendu ≤ 10 s, sinon « occupé : une mise à jour ou une installation est en cours, réessaie dans quelques minutes » ; page : « Pas de réponse du serveur, rien n'a été fait : regarde « sudo journalctl -u basalith-alertes-demande » » après 60 s.
- Une demande à la fois (409 sinon).
- Textes console et CLI en français, tutoiement ; `docs/installation.md` au vouvoiement.
- Aucune donnée privée du porteur (exemples : monapp, exemple.fr, 203.0.113.10).
- Chaque commit se termine par `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Après toute nouvelle page ou route : compter les requêtes par page sur 20 s (tests à faux minuteurs) et le dire dans le rapport.

## Review Focus

1. URL collée avec espaces, retour à la ligne ou guillemets autour → espaces et retours de fin retirés, sinon refus clair ; jamais enregistrée avec un saut de ligne (T3).
2. Double clic ou deux onglets → une seule demande déposée, la seconde reçoit 409 et la page le dit (T5, T6).
3. Demande restée après un plantage ou un redémarrage → tmpfs vidé au démarrage ; une demande de plus de 45 s est supprimée sans être appliquée (T2, T3).
4. Activation de la surveillance refusée (modifications de `basalith.conf` non appliquées) → résultat partiel « Discord enregistré ; surveillance non activée : <raison> » (T3, T6).
5. Aller d'une page du serveur à l'autre ne multiplie pas les sondages : une lecture du relevé par minute et par page ouverte, aucune boucle (T1).

---

### Task 1: Pages du serveur dans la barre latérale

**Files:**
- Modify: `web/src/layout/Sidebar.tsx`, `web/src/main.tsx`, `web/src/layout/CommandPalette.tsx`, `web/src/layout/Shell.tsx` (titre de page), `web/src/layout/UpdateBanner.tsx` (lien « Détails »), `web/src/pages/server/Server.tsx`, `web/src/pages/server/ServerTabs.tsx`
- Create: `web/src/pages/server/ModulesPage.tsx`, `ServicesPage.tsx`, `UpdatesPage.tsx`, `ConfigPage.tsx`, `AlertsPage.tsx` (coquille « bientôt », remplie en T6), `useInventaire.ts` (le sondage du relevé partagé, extrait de `Server.tsx`)
- Test: `Sidebar.test.tsx`, `CommandPalette.test.tsx`, `UpdateBanner.test.tsx`, nouveaux `*Page.test.tsx`, `Server.test.tsx` réparti

**Interfaces:**
- Produces: routes `/serveur` (Santé, `Status`, inchangée), `/serveur/modules`, `/serveur/services`, `/serveur/mises-a-jour`, `/serveur/alertes`, `/serveur/configuration` ; `ServerFrame({ title, children })` (en-tête « Serveur » + version Postgres + titre, remplace `ServerTabs`) ; `useInventaire(): { snap, err, missing, stale, age, now }`.

- [ ] **Step 1: tests d'abord.** `Sidebar.test.tsx` : hors d'une base, le dernier groupe s'intitule « Serveur » et contient, dans l'ordre, Santé `/serveur`, Modules, Services, Mises à jour, Alertes, Configuration, chacune `end` ; dans une base, une seule entrée « Serveur » ; l'entrée active a `aria-current="page"` et aucune règle de trait (garde-fou `styles.test.tsx`). Pages : chaque page rend son titre et la carte attendue (`srv-mods`, `srv-svcs`, `srv-maj`, `srv-cfg`) ; `/serveur/configuration` ne contient plus Modules, Services ni Mises à jour. Redirections : `/serveur/configuration#srv-maj` → `/serveur/mises-a-jour`, `#srv-mods` → `/serveur/modules`, `#srv-svcs` → `/serveur/services`. `UpdateBanner` : « Détails » → `/serveur/mises-a-jour`. Palette : chaque page trouvée par son nom, et « état » / « configuration » trouvent toujours Santé / Configuration du serveur. Sondage : à faux minuteurs, sur 20 s, chaque page du relevé fait une requête `/api/v1/server/inventaire` (deux sous StrictMode) ; passer de Modules à Services n'en garde pas deux actives.
- [ ] **Step 2:** lancer `cd web && npx vitest run src/layout src/pages/server src/styles.test.tsx` — échecs attendus.
- [ ] **Step 3:** implémenter ; icônes lucide distinctes au choix ; `ServerTabs` supprimé.
- [ ] **Step 4:** vitest, `npx eslint .`, `npx tsc -b`, `npm run build` — tout vert.
- [ ] **Step 5:** commit `feat(console): pages du serveur dans la barre latérale`.

### Task 2: Format des demandes et du résultat

**Files:**
- Create: `internal/alertes/demande.go`, `internal/alertes/demande_test.go`

**Interfaces:**
- Produces:
  - `const SpoolDir = "/run/basalith/alertes"`, `const ResultPath = "/var/lib/basalith/alertes-resultat.json"`, `const MaxRequestSize = 4096`, `const MaxRequestAge = 45 * time.Second`
  - `type Action string` : `ActConfigure = "configurer"`, `ActRemove = "retirer"`, `ActTest = "tester"`, `ActWatch = "surveillance"`
  - `type Request struct { ID string \`json:"id"\`; At time.Time \`json:"at"\`; Action Action \`json:"action"\`; Channel string \`json:"channel,omitempty"\`; Values []string \`json:"values,omitempty"\`; Watch *bool \`json:"surveillance,omitempty"\` }`
  - `func ParseRequest(raw []byte, now time.Time) (Request, error)` — strict (`DisallowUnknownFields`, rien après l'objet), ≤ `MaxRequestSize`, `ID` 32 hex, `At` non nul et `now-At` dans `[−5 s, MaxRequestAge]`, action connue, canal `telegram|discord` requis sauf pour `surveillance`, `Values` seulement pour `configurer` (Discord : 1 valeur, Telegram : 2), `Watch` requis pour `surveillance`, facultatif pour `configurer`/`retirer`, interdit pour `tester` ; messages d'erreur sans le contenu reçu.
  - `func NormalizeValues(ch string, vals []string) ([]string, error)` — retire espaces et retours de fin, refuse un caractère de contrôle restant, puis `ValidateDiscordURL` ou les règles Telegram existantes.
  - `type Outcome struct { ID string \`json:"id"\`; Action Action \`json:"action"\`; Channel string \`json:"channel,omitempty"\`; OK bool \`json:"ok"\`; Message string \`json:"message"\`; At time.Time \`json:"at"\` }`
  - `type Result struct { Last *Outcome \`json:"last,omitempty"\`; Tests map[string]Outcome \`json:"tests,omitempty"\` }`
  - `func ReadResult(f system.Files) (Result, error)` (plafond 64 Kio, fichier ordinaire, absent ⇒ `Result{}` sans erreur) ; `func WriteResult(f system.Files, r Result) error` (atomique, 0640 root:basalith, `Message` ≤ 300 runes).

- [ ] **Step 1: tests.** `TestParseRequest` table : valide pour chaque action ; refus pour champ inconnu, > 4096 octets, JSON suivi de texte, ID non hex, demande de 46 s, datée de +10 s, canal `slack`, Discord avec 2 valeurs, `tester` avec `surveillance`, `surveillance` sans `Watch` ; aucun message d'erreur ne contient la valeur reçue. `TestNormalizeValues` : `"  https://discord.com/api/webhooks/1/abc\n"` → valeur sans espace ; `"https://discord.com/api/webhooks/1/abc\nX"` refusé ; `"\"https://…\""` refusé avec un message qui dit de coller l'URL sans guillemets. `TestResult_RoundTrip` : mode 0640, groupe basalith, message tronqué à 300.
- [ ] **Step 2:** `go test ./internal/alertes/ -run 'Request|Normalize|Result'` — échec.
- [ ] **Step 3:** implémenter.
- [ ] **Step 4:** `go test -race -count=1 ./internal/alertes/` et `make lint` — vert.
- [ ] **Step 5:** commit `feat(alertes): format des demandes de la console`.

### Task 3: `basalith alertes demande` (root)

**Files:**
- Modify: `internal/cli/alertes.go` (sous-commande cachée `demande`, `AlertesService.TestChannel`), `cmd/basalith/alertes.go` (câblage), `internal/alertes/check.go` (`Test` restreignable à un canal)
- Test: `internal/cli/alertes_demande_test.go`

**Interfaces:**
- Consumes: T2 (`ParseRequest`, `NormalizeValues`, `Result`, `ReadResult`, `WriteResult`, `SpoolDir`).
- Produces: `AlertesService.TestChannel(ctx, channel string) alertes.TestResult` ; commande `basalith alertes demande` (cachée, root, sort toujours 0 sauf erreur d'écriture du résultat).

- [ ] **Step 1: tests** (faux `AlertesService`, faux `ModuleService`, `system.Files{Root: t.TempDir()}`) :
  - chaque demande du dossier est lue puis supprimée, réussie ou non ; un lien, un dossier, un fichier d'un autre propriétaire que `basalith` ou de plus de 4 Kio est supprimé sans être lu, journalisé sans contenu ;
  - `configurer` Discord → `Configure("discord", [url nettoyée])`, résultat « Discord enregistré » ; avec `surveillance: true` et module coupé → `Plan(alertes, enable=true)` puis `Apply` ; `Plan` en erreur → `OK:false`, message « Discord enregistré ; surveillance non activée : <raison> » ;
  - `retirer` du dernier canal avec `surveillance: false` → `Remove` puis module coupé ; `ErrNoChannelLeft` sans `surveillance` → OK avec le texte de `ErrNoChannelLeft` ;
  - `tester` discord → `TestChannel("discord")` seulement ; résultat aussi rangé dans `Tests["discord"]` ; erreur d'envoi → message de `sendReason` ;
  - verrou commun tenu plus de 10 s → message « occupé : une mise à jour ou une installation est en cours, réessaie dans quelques minutes », rien appliqué ;
  - demande de 46 s → supprimée, aucun appel, aucun résultat écrit ;
  - aucun secret saisi n'apparaît dans `Result`, la sortie ou le journal (`system.Redact` avec les valeurs reçues et `alertes.ConfSecrets`).
- [ ] **Step 2:** `go test ./internal/cli/ -run Demande` — échec.
- [ ] **Step 3:** implémenter (traiter les demandes par date, une à une ; même verrou que `configurer` via `takeLock` avec attente 10 s).
- [ ] **Step 4:** `go test -race -count=1 ./internal/cli/ ./internal/alertes/ ./cmd/basalith/` et `make lint`.
- [ ] **Step 5:** commit `feat(alertes): demandes de la console appliquées par root`.

### Task 4: Unités, dossier tmpfs, cycle de vie

**Files:**
- Modify: `internal/units/units.go` (+ golden `internal/units/testdata/basalith-alertes-demande.{path,service}`, `basalith-console.service`), `internal/install/steps.go` (écriture de `/etc/tmpfiles.d/basalith-alertes.conf`, `systemd-tmpfiles --create`, `EnableNow` de la `.path`), `internal/install/health.go` (groupe du cœur), `internal/upgrade/upgrade.go` (`ForgottenUnits`, `StoppedOnRollback`), `internal/uninstall/uninstall.go` (fichier tmpfiles)
- Test: tests existants de ces paquets + golden

**Interfaces:**
- Produces: `units.AlertesDemandePath = "basalith-alertes-demande.path"`, `units.AlertesDemandeService = "basalith-alertes-demande.service"`, `units.AlertesDemandeUnits() (path, service []byte)` ; tmpfiles : `d /run/basalith/alertes 1730 root basalith -` (la console crée, ne liste pas, ne supprime pas les demandes d'un autre ; root lit).

- [ ] **Step 1: tests.** Golden : `.path` avec `DirectoryNotEmpty=/run/basalith/alertes` et `Unit=basalith-alertes-demande.service` ; service oneshot root, `ExecStart=… alertes demande`, durcissement comme `basalith-alertes.service`, `ReadWritePaths=/var/lib/basalith /run/basalith/alertes /etc/basalith`, `After=network-online.target` ; console : `ReadWritePaths` gagne exactement `/run/basalith/alertes`. `Names()` contient les deux unités ; `WriteUnits` les écrit que le module alertes soit actif ou non ; `ForgottenUnits` les contient ; `StoppedOnRollback` contient la `.path` ; doctor : `.path` absente = échec bloquant avec `Absent` (comme les minuteurs), `.path` inactive = échec ; l'`upgrade` qui ajoute les unités n'est pas bloqué par sa pré-vérification ; `uninstall` retire le fichier tmpfiles.
- [ ] **Step 2:** `go test ./internal/units/ ./internal/install/ ./internal/upgrade/ ./internal/uninstall/` — échec.
- [ ] **Step 3:** implémenter.
- [ ] **Step 4:** `go test -race -count=1` sur ces paquets + `make test-short && make lint`.
- [ ] **Step 5:** commit `feat(alertes): unité de demande et dossier de dépôt`.

### Task 5: API

**Files:**
- Create: `internal/api/alertes.go`, `internal/api/alertes_test.go`
- Modify: `internal/api/api.go` (enregistrement), `internal/console/run.go` (chemins)

**Interfaces:**
- Consumes: T2 (`Request`, `Result`, `ReadResult`, `SpoolDir`), `modules.ReadView`.
- Produces: `GET /api/v1/server/alertes` → `{ "watch": bool, "channels": ["discord"], "last": Outcome|null, "tests": {"discord": Outcome}, "pending": "<id>"|null, "viewUnreadable": bool }` ; `POST /api/v1/server/alertes/demandes` corps `{action, channel?, values?, surveillance?}` → 202 `{ "id": "<32 hex>" }`, 409 `{ "error": "demande_en_cours" }`, 400 `{ "error": "demande_invalide" }`.

- [ ] **Step 1: tests.** GET lit `watch` et `channels` dans `modules.json` (canaux présents même module coupé), `last`/`tests` dans le résultat ; résultat absent ⇒ `last: null`. POST : écrit dans `SpoolDir` un fichier temporaire puis renommé, `id` aléatoire 32 hex, `at` = maintenant, mode 0600 ; corps > 4 Kio ou champ inconnu → 400 ; deuxième POST avant résultat et dans les 60 s → 409 ; après résultat portant l'`id`, ou au-delà de 60 s → accepté ; session et CSRF exigés comme les autres routes ; le corps n'apparaît dans aucune ligne de journal ni réponse d'erreur (test qui capture le journal avec une URL repère).
- [ ] **Step 2:** `go test ./internal/api/ -run Alertes` — échec.
- [ ] **Step 3:** implémenter (la validation fine reste côté root ; ici forme et taille).
- [ ] **Step 4:** `go test -race -count=1 ./internal/api/ ./internal/console/` + `make lint`.
- [ ] **Step 5:** commit `feat(api): alertes, état et demandes`.

### Task 6: Page Alertes, documentation

**Files:**
- Modify: `web/src/pages/server/AlertsPage.tsx`, `web/src/api-types.ts`, `web/src/styles.css`, `web/src/styles.test.tsx`, `docs/installation.md` (« Les alertes »), `CHANGELOG.md`
- Test: `web/src/pages/server/AlertsPage.test.tsx`

**Interfaces:**
- Consumes: T5 (routes et formes JSON), T1 (`ServerFrame`).

- [ ] **Step 1: tests.** Canal non configuré : champ(s) de type mot de passe, `autoComplete="off"`, « Enregistrer » ; configuré : « configuré », « Envoyer un test », « Retirer », jamais de valeur affichée ; premier canal : case « Activer la surveillance » cochée envoyée en `surveillance: true` ; retirer le dernier canal demande confirmation et envoie `surveillance: false` ; interrupteur « Surveillance (toutes les 5 minutes) » ; pendant une demande : boutons désactivés, « en cours… », lecture `GET` au plus une fois par seconde, arrêt au résultat portant l'`id` ; à 60 s : « Pas de réponse du serveur, rien n'a été fait : regarde « sudo journalctl -u basalith-alertes-demande » » ; 409 : « Une demande est déjà en cours. » ; résultat partiel affiché tel quel ; « Dernier essai » par canal ; hors demande : une lecture par minute (faux minuteurs, 20 s ⇒ 1 requête, 2 sous StrictMode) ; garde-fou `styles.test.tsx` couvre les nouvelles classes (aucun trait de couleur).
- [ ] **Step 2:** vitest — échec.
- [ ] **Step 3:** implémenter ; docs : installation.md (vouvoiement) dit qu'on peut configurer les alertes depuis Serveur → Alertes, secrets toujours dans `/etc/basalith/alertes.conf` ; CHANGELOG.
- [ ] **Step 4:** vitest, eslint, `tsc -b`, `npm run build`, `make test-short && make lint`.
- [ ] **Step 5:** commit `feat(console): page Alertes`.
