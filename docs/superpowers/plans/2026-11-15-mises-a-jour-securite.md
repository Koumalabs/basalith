# Mises à jour de sécurité — plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Le serveur vérifie chaque jour Basalith, Postgres amont, le redémarrage demandé et les correctifs Ubuntu ; il prévient partout (alertes, `status`, `doctor`, console) et, si le module `mises-a-jour` est actif (par défaut), installe seul les mises à jour de sécurité de Basalith et redémarre dans un créneau.

**Architecture:** Un nouveau paquet `internal/maj` porte l'état (deux fichiers JSON lus par la console), les vérifications et l'application. `internal/release` gagne la lecture signée de `release.json` (sans binaire). Deux minuteurs systemd : `basalith-maj-verif` (quotidien) et `basalith-maj-auto` (créneau, si le module est actif). L'application appelle `upgrade.Run` en processus ; `upgrade` gagne une erreur sentinelle qui distingue « rien n'a été modifié ».

**Tech Stack:** Go (cobra, testify, `system.Files`/`system.Runner`), systemd ; React 19, vitest ; GoReleaser + cosign ; GitHub Actions.

**Spec:** `docs/superpowers/specs/2026-11-15-mises-a-jour-securite-design.md`

## Global Constraints

- Aucune action déclenchée par une source non signée (flux postgresql.org, apt, `reboot-required`) — elles ne produisent que des constats. Seule action automatique : `upgrade.Run` vers un numéro lu dans un `release.json` signé, et le redémarrage.
- `upgrade` automatique : `Options{Version: <numéro signé>}` ; jamais `Yes`, jamais `AllowUnhealthy`, jamais `AllowDowngrade`, jamais `File`.
- Une tentative consommée par version (seulement si la machine a été touchée) ; un refus avant changement est retenté la nuit suivante. Au plus un redémarrage automatique par jour, jamais à moins d'1 h de fonctionnement, jamais deux fois de suite pour les mêmes paquets.
- `doctor` : constats de mises à jour en **attention** = `hostcheck.Failed` + `Blocking: false` ; seules les unités absentes sont `Blocking: true` (avec `Absent`/`Failures` remplis comme les autres minuteurs, pour ne pas bloquer l'`upgrade` qui les ajoute).
- Rollback vers un binaire qui ignore le module : `BASALITH_MODULE_MISES_A_JOUR` et `BASALITH_MAJ_HEURE` ne sont écrits dans la configuration **que s'ils diffèrent de leur valeur par défaut** (`on`, `04:00`) — un ancien binaire refuse toute clé inconnue (`config/env.go:176`).
- Créneau `BASALITH_MAJ_HEURE` au format `HH:MM` 24 h, défaut `04:00`, refusé de `03:00` à `03:59` (sauvegarde à 3 h + 30 min de décalage, marge d'une demi-heure : *ruling du plan*). Heure locale du serveur, dite telle quelle dans les messages.
- Réseau : seules destinations l'adresse des versions (`release.Fetcher.BaseURL`) et `https://www.postgresql.org/versions.json` ; GET sans cookie ni paramètre, `User-Agent: basalith` ; délais bornés ; réponses ≤ `release.maxTextSize` (1 Mio). Réglage `BASALITH_MAJ_RESEAU=off` (même règle d'écriture que ci-dessus, défaut `on`) coupe le réseau.
- Source absente : `strings.Contains(baseURL, "OWNER")` ou binaire non publié (`buildinfo.Version` qui n'est pas `vX.Y.Z`, ou `v0.0.0`) ⇒ statut `non-configure`, jamais d'action, jamais d'alerte ni de bandeau pour Basalith ou « Postgres en retard ».
- Fichiers : `/var/lib/basalith/mises-a-jour.json` (vérifications, écrit par `maj verifier`) et `/var/lib/basalith/mises-a-jour-tentatives.json` (tentatives, écrit par `maj appliquer`), 0640 `root:basalith`, atomiques (`system.Files.Write`), lus avec une borne de 1 Mio. Aucun secret ; tout texte venu du réseau passe une lecture stricte (longueur bornée, sans caractère de contrôle).
- Console : aucun trait, liseré, bordure, contour, soulignement ni halo de couleur (`--ok|--warn|--err`) sur le bandeau ni sur un élément actif ou choisi ; l'état se lit par le fond, l'icône et le texte. Ne pas réutiliser `.banner` ni `.tile.alert` (bordure colorée, épinglée par un test) : nouvelle classe.
- Textes : CLI, console et alertes en français, tutoiement ; `docs/installation.md` au vouvoiement (comme le fichier).
- Aucune donnée privée du porteur : `monapp`, `exemple.fr`, `203.0.113.10`.
- Commits terminés par `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Vérification : `make test-short && make lint` ; Go ciblé `go test -race -count=1 ./internal/<paquet>/…` ; web dans `web/` : `npx vitest run && npx eslint . && npx tsc -b`. Un test qui ne peut pas tourner est signalé, jamais `t.Skip`.

## Review Focus

1. Minuteur rattrapé hors créneau (serveur éteint à 4 h, `Persistent=true`, réveil à 14 h) : rien n'est installé ni redémarré en pleine journée → `Persistent=false` sur `basalith-maj-auto.timer` **et** `Apply` refuse hors `[créneau, créneau+1 h[` → test tâche 5.
2. Binaire de développement ou instantané (`dev`, `v0.0.0`) en place : jamais d'installation automatique, statut `non-configure` → test tâche 2.
3. Dernière version publiée sans `release.json` (publiée avant cette fonction) ou `release.json` incohérent avec `version.txt` : `impossible`, jamais « à jour » → test tâche 1.
4. `maj verifier` et `maj appliquer` qui tournent en même temps (vérification lancée à la main pendant le créneau) : aucun fichier écrasé par l'autre → deux fichiers séparés, chacun à un seul écrivain ; test tâche 5 que `appliquer` ne réécrit jamais `mises-a-jour.json` sauf par `Check` sous le verrou commun.
5. `appliquer` remplace le binaire qui l'exécute (`upgrade.Run` en processus) puis redémarre : la tentative est écrite **avant** le redémarrage et contient le résultat et la durée de coupure → test tâche 5.

---

### Task 1: `release.json` signé, lu sans binaire

**Files:**
- Create: `internal/release/manifest.go`, `internal/release/releasetest/server.go` (aide de test exportée)
- Modify: `internal/release/fetch.go`, `internal/release/release_test.go` (passer sur `releasetest`), `internal/release/snapshot_release_test.go:30`
- Test: `internal/release/manifest_test.go`

**Interfaces:**
- Produces:
  - `type Manifest struct { Version, SecuritySince, Postgres, PgBouncer, Summary string }` (JSON `version`, `securitySince`, `postgres`, `pgbouncer`, `summary`).
  - `func (f Fetcher) Latest(ctx context.Context) (Manifest, error)` : `checksums.txt` + `.sig` vérifiés, `version.txt` et `release.json` vérifiés par `ChecksumFor`, jamais le binaire.
  - `func ParseManifest(raw []byte, signedVersion string) (Manifest, error)` : champs inconnus refusés ; `Version` = `signedVersion` ; `SecuritySince` vide ou `vX.Y.Z` ≤ `Version` ; `Postgres` ~ `^\d+\.\d+$` ; `PgBouncer` ~ `^\d+\.\d+\.\d+$` ; `Summary` ≤ 280 runes, sans caractère de contrôle.
  - `func NeedsSecurity(installed string, m Manifest) bool` : `installed` < `SecuritySince` (faux si l'un n'est pas comparable ou vide).
  - `func Published(version string) bool` : `vX.Y.Z` et ≠ `v0.0.0`. `func Configured(baseURL string) bool` : non vide après défaut et sans `OWNER`.
  - `releasetest.Server(t, releasetest.Opts{Version, Manifest string, NoManifest bool, Binary []byte, TamperManifest bool}) (baseURL string, pubPEM []byte)`.

- [ ] **Step 1: tests** — `TestLatest_ReadsSignedManifest` (manifeste lu, aucune requête vers `basalith_linux_*` : le faux serveur compte les chemins) ; `TestLatest_NoManifest` → erreur ; `TestLatest_TamperedManifest` → erreur de somme ; `TestParseManifest` (table : version différente de `version.txt`, `securitySince` futur, résumé de 281 runes, `\x1b` dans le résumé, champ inconnu → erreurs ; cas valides) ; `TestNeedsSecurity` (`v1.4.1`/`v1.4.2` vrai, `v1.4.2`/`v1.4.2` faux, `dev` faux, `SecuritySince` vide faux) ; `TestPublished` (`v0.0.0`, `dev` faux) ; `TestConfigured` (`DefaultBaseURL` faux). Le test d'instantané exige `release.json` dans `checksums.txt`.
- [ ] **Step 2:** `go test ./internal/release/` → FAIL.
- [ ] **Step 3:** implémenter ; `Fetch` partage la vérification des sommes avec `Latest` (une fonction interne, pas de copie).
- [ ] **Step 4:** `go test -race -count=1 ./internal/release/` → PASS.
- [ ] **Step 5:** commit `feat(release): release.json signé, lu sans le binaire`.

### Task 2: Vérifications et fichier d'état (`internal/maj`)

**Files:**
- Create: `internal/maj/state.go`, `internal/maj/check.go`, `internal/maj/pgversions.go`, `internal/maj/host.go`, `internal/maj/testdata/versions.json`
- Modify: `internal/pgsetup/container.go` (ajouter `func Version() string` tiré de `Image`)
- Test: `internal/maj/check_test.go`, `internal/maj/pgversions_test.go`, `internal/maj/host_test.go`

**Interfaces:**
- Consumes: tâche 1 (`Fetcher.Latest`, `NeedsSecurity`, `Published`, `Configured`).
- Produces:
  - `const StatePath = "/var/lib/basalith/mises-a-jour.json"`.
  - `type Status string` : `StatusOK = "ok"`, `StatusAttention = "attention"`, `StatusImpossible = "impossible"`, `StatusNotConfigured = "non-configure"`, `StatusOff = "coupe"`.
  - `type State struct { CheckedAt time.Time; Basalith BasalithCheck; Postgres PostgresCheck; Reboot RebootCheck; Ubuntu UbuntuCheck }` (JSON camelCase), avec :
    `BasalithCheck{Status; Installed, Latest, SecuritySince, Postgres, PgBouncer, Summary string; Security bool; LastSuccess time.Time; Error string}` (`Security` = `NeedsSecurity`) ;
    `PostgresCheck{Status; Embedded, Upstream string; EOL time.Time; Detail string}` ;
    `RebootCheck{Required bool; Since time.Time; Packages []string}` ;
    `UbuntuCheck{Status; Unattended bool; SecurityPending int; PendingSince time.Time}`.
  - `func ReadState(f system.Files) (State, error)` / `func WriteState(f system.Files, s State) error`.
  - `type CheckDeps struct { Files system.Files; Runner system.Runner; Latest func(ctx) (release.Manifest, error); PGVersions func(ctx) ([]byte, error); Installed string; BaseURL string; Network bool; Now func() time.Time; Previous State }`.
  - `func Check(ctx context.Context, d CheckDeps) State` (jamais d'erreur : chaque partie porte son statut ; `LastSuccess`, `Since`, `PendingSince` repris de `Previous` tant que l'état dure).
  - `func ParsePGVersions(raw []byte, major int) (latestMinor string, eol time.Time, err error)`.

- [ ] **Step 1: relever le format réel** de `https://www.postgresql.org/versions.json` (une requête, `User-Agent: basalith`), l'enregistrer dans `testdata/versions.json`, et décrire les champs utilisés en tête de `pgversions.go`.
- [ ] **Step 2: tests** — `TestParsePGVersions` (18 → mineure et fin de support de l'exemple ; majeure absente, JSON tronqué, mineure non numérique → erreur) ; `TestCheck_Basalith` (table : sécurité due → `attention` + `Security`; à jour → `ok`; `Latest` en erreur → `impossible` avec `LastSuccess` conservé ; `BaseURL` avec `OWNER` → `non-configure` sans appel ; `Installed` = `dev` ou `v0.0.0` → `non-configure` ; `Network:false` → `coupe` sans appel) ; `TestCheck_PostgresBehind` (amont 18.7, embarquée 18.6 → `attention`, détail « en attente d'une version de Basalith » ou « installe vX » si `Manifest.Postgres` = 18.7 ; fin de support à moins de 183 jours → `attention`) ; `TestCheck_Reboot` (fichier `/var/run/reboot-required` présent → `Required`, `Since` = date du fichier, paquets lus de `.pkgs`) ; `TestCheck_Ubuntu` (unattended désactivé → `attention` ; 3 correctifs de sécurité en attente depuis 3 jours → `attention`, depuis 1 jour → `ok`).
- [ ] **Step 3:** implémenter. Ubuntu : `/usr/lib/update-notifier/apt-check` si présent (sortie `N;M` sur stderr, M = sécurité), sinon `apt-get -s -o Debug::NoLocking=1 upgrade` filtré sur `-security` ; unattended lu dans `/etc/apt/apt.conf.d/*` (`APT::Periodic::Unattended-Upgrade "0"`) et `systemctl is-enabled unattended-upgrades`. `pgsetup.Version()` rend `"18.6"`.
- [ ] **Step 4:** `go test -race -count=1 ./internal/maj/ ./internal/pgsetup/` → PASS.
- [ ] **Step 5:** commit `feat(maj): vérifications et fichier d'état`.

### Task 3: Commande `maj verifier`, minuteur, `doctor` et `status`

**Files:**
- Create: `internal/cli/maj.go`, `cmd/basalith/maj.go`
- Modify: `internal/units/units.go` (unités, `labels`, `WriteUnits`, `Names`), `internal/install/steps.go` (activation), `internal/install/health.go` (`coreUnits` + vérification « Mises à jour »), `internal/cli/status.go`, `internal/cli/root.go`, `cmd/basalith/main.go`, `internal/upgrade/upgrade.go` (`ForgottenUnits`, `StoppedOnRollback`)
- Test: `internal/cli/maj_test.go`, `internal/units/units_test.go` (+ `testdata`), `internal/install/health_test.go`, `internal/cli/status_test.go`

**Interfaces:**
- Consumes: tâche 2 (`maj.Check`, `ReadState`, `WriteState`).
- Produces:
  - Unités `units.MajVerifService = "basalith-maj-verif.service"`, `units.MajVerifTimer = "basalith-maj-verif.timer"` : timer `OnCalendar=daily`, `RandomizedDelaySec=6h`, `OnBootSec=15min`, `Persistent=true` ; service oneshot `ExecStart=<bin> maj verifier`, `After=/Wants=network-online.target`, durci comme `InventaireUnits` mais avec accès réseau, `ReadWritePaths=/var/lib/basalith`. Libellé « vérification des mises à jour ». Cœur (pas de module).
  - Commande cachée `basalith maj verifier` (root, `Deps.MajVerify func(ctx) error`) ; saute (exit 0) si `deps.UpgradeRunning()` ; **sort toujours 0** quand le relevé est écrit, même avec des constats.
  - `func install.MajResult(s maj.State, now time.Time) hostcheck.Result` (ID `maj`, titre « Mises à jour ») : tout `ok` → `OK` ; un constat → `Failed`, `Blocking:false`, détail et correctif (commande) ; fichier absent → `Failed`, `Blocking:false`, « pas encore vérifié ».

- [ ] **Step 1: tests** — `TestMajVerify_SkipsDuringUpgrade`, `TestMajVerify_NotRoot`, `TestMajVerify_ExitZeroWithFindings` ; `TestMajUnits` (contenu des deux fichiers comparé à `testdata`) ; `TestHealth_MajNeverBlocking` (pour chaque statut du fichier, `Blocking == false`) et unités absentes → `Blocking:true` avec `Absent` ; `TestStatus_MajLine` (« ✓ à jour (vérifié il y a 3 h) », « ⚠ sécurité : v1.4.2 disponible », « ⚠ redémarrage en attente depuis le 14 nov. »).
- [ ] **Step 2:** `go test ./internal/cli/ ./internal/units/ ./internal/install/` → FAIL.
- [ ] **Step 3:** implémenter ; l'unité de vérification est ajoutée à `ForgottenUnits` et `StoppedOnRollback` comme l'inventaire (un ancien binaire ne la connaît pas).
- [ ] **Step 4:** les mêmes paquets avec `-race -count=1` → PASS ; `make test-short && make lint`.
- [ ] **Step 5:** commit `feat(maj): vérification quotidienne, doctor et status`.

### Task 4: Module `mises-a-jour` et réglages

**Files:**
- Modify: `internal/modules/modules.go` (`MisesAJour Name = "mises-a-jour"`, `All`, `Defaults` vrai, `Describe`), `internal/config/settings.go` (`KeyMajHeure = "BASALITH_MAJ_HEURE"`, `KeyMajReseau = "BASALITH_MAJ_RESEAU"`, parse, `Validate`, `Put`), `internal/config/env.go:~170`, `internal/units/units.go` (`MajAutoService`, `MajAutoTimer`, `ModuleUnits`, `moduleOf`), et chaque énumération listée : `install/install.go:542`, `install/module.go:98,214,382,444`, `install/health.go:586,607` (et un groupe d'unités du module : `{unit: MajAutoTimer, timer: true}` vérifié seulement module actif), `tui/prepare.go:179,270,278,535`, `cli/install.go:133`, `cli/module.go:62-71`, `inventaire/collect.go:84-102`, `inventaire/services.go:36`, `upgrade/upgrade.go:359` (exempter comme `Alertes`), `uninstall/uninstall.go:506`
- Test: `internal/config/settings_test.go`, `internal/modules/modules_test.go`, `internal/units/units_test.go`, `internal/install/module_test.go`, `internal/upgrade/upgrade_test.go`

**Interfaces:**
- Produces:
  - `Settings.MajHour string` (défaut `"04:00"`), `Settings.MajNetwork bool` (défaut vrai).
  - `units.MajAutoTimer = "basalith-maj-auto.timer"` : `OnCalendar=*-*-* <HH:MM>:00`, **`Persistent=false`**, pas de décalage aléatoire ; service oneshot `ExecStart=<bin> maj appliquer`, `rootHardening` seulement (il lance `upgrade`). `func MajAutoUnits(hour string) (service, timer []byte)`.
  - `Describe(MisesAJour)` : titre « Mises à jour de sécurité automatiques », actif « installe seul les mises à jour de sécurité de Basalith et redémarre si Ubuntu le demande, chaque nuit à <heure> », inactif « prévient seulement », à faire `rien` / « lancer `sudo basalith upgrade` quand Basalith le signale ».

- [ ] **Step 1: tests** — `TestPut_OmitsDefaultMajKeys` (réglages par défaut → ni `BASALITH_MODULE_MISES_A_JOUR` ni `BASALITH_MAJ_HEURE` ni `BASALITH_MAJ_RESEAU` dans la sortie ; module coupé → `BASALITH_MODULE_MISES_A_JOUR="off"`) ; `TestValidate_MajHour` (`03:00`, `03:59`, `4h`, `24:00`, `4:00` refusés avec un message ; `04:00`, `23:15` acceptés) ; `TestDefaults_MajOn` ; `TestModuleUnits_MajAuto` (module coupé → unité absente, `WriteUnits` ne l'écrit pas) ; `TestModuleChange_MajHour` (changer l'heure réécrit l'unité et relance le minuteur) ; `TestCheckModules_IgnoresMisesAJour` ; `TestUpgradeAnnouncesMaj` (première montée vers une version qui connaît le module, clé absente : `upgrade` affiche « Mises à jour de sécurité automatiques activées, chaque nuit à 04:00 ; `sudo basalith module disable mises-a-jour` pour les couper. »).
- [ ] **Step 2:** `go test ./internal/config/ ./internal/modules/ ./internal/units/ ./internal/install/ ./internal/upgrade/` → FAIL.
- [ ] **Step 3:** implémenter ; chaque énumération de la liste ci-dessus reçoit le module (sinon le test d'exhaustivité existant le signale) ; la paire de mots de `health.go:586` est `{"actives","désactivées"}`.
- [ ] **Step 4:** les mêmes paquets avec `-race -count=1` → PASS ; `make test-short && make lint`.
- [ ] **Step 5:** commit `feat(maj): module mises-a-jour et créneau`.

### Task 5: Application automatique (`maj appliquer`)

**Files:**
- Create: `internal/maj/apply.go`, `internal/maj/attempts.go`
- Modify: `internal/upgrade/upgrade.go` (sentinelle), `internal/cli/maj.go`, `cmd/basalith/maj.go`
- Test: `internal/maj/apply_test.go`, `internal/upgrade/upgrade_test.go`, `internal/cli/maj_test.go`

**Interfaces:**
- Consumes: tâches 1-4 ; `upgrade.Run`, `upgrade.Running`, `upgrade.Deps.SupportsApply`, `backupAll` (`internal/cli/backup.go:97`).
- Produces:
  - `var upgrade.ErrNothingChanged = errors.New("rien n'a été modifié")` : **chaque** sortie d'erreur avant tout changement (étapes 1 à 13 du relevé : versions, verrou, état, installation, téléchargement/signature, lecture, comparaison, modules, `Preflight`, `checkHealth`, confirmation, sauvegarde avant mise à jour, copie de `PreviousPath`, écriture de `Staged`) l'enveloppe (`fmt.Errorf("…: %w", ErrNothingChanged)`), le texte affiché ne change pas ; aucune sortie après changement ne l'enveloppe.
  - `upgrade.Deps.OnReport func(Report)` (nouveau, facultatif) : appelé avec le `Report` d'`apply`.
  - `const AttemptsPath = "/var/lib/basalith/mises-a-jour-tentatives.json"` ; `type Attempt struct { At time.Time; Version string; Result string /* "installee", "echouee", "bloquee", "redemarre", "annoncee" */; Reason string; DowntimeSeconds int; Consumed bool; Packages []string }` ; `ReadAttempts`/`WriteAttempts` (100 dernières).
  - `type ApplyDeps struct { Files; Runner; Now; Hour string; Uptime func() (time.Duration, error); Check func(ctx) (maj.State, error) /* relance la vérification et écrit le fichier */; Upgrade func(ctx, version string) (upgrade.Report, error); SupportsApply func(ctx, version string) (bool, error); BackupsOn bool; LastBackup func() (time.Time, error); Backup func(ctx) error; Reboot func(ctx) error; UpgradeRunning func() bool }`.
  - `func Apply(ctx context.Context, d ApplyDeps) ([]Attempt, error)` : dans l'ordre du spec § 7.2-7.3 ; écrit les tentatives **avant** de lancer le redémarrage.

- [ ] **Step 1: tests** — `TestRun_NothingChangedSentinel` (table sur les fakes d'`upgrade_test.go` : chaque sortie avant changement `errors.Is(err, ErrNothingChanged)` ; échec d'`applyCandidate` et retour en arrière → pas la sentinelle) ; `TestApply_OutsideWindow` (créneau 04:00, `Now` 14:00 → aucune action, aucune tentative) ; `TestApply_InstallsSecurity` (version due → `Upgrade("v1.4.3")`, tentative `installee` avec la durée tirée du `Report`) ; `TestApply_NormalReleaseNotInstalled` ; `TestApply_RefusalRetried` (erreur enveloppant `ErrNothingChanged` → `bloquee`, `Consumed:false` ; la nuit suivante, nouvel essai) ; `TestApply_FailureConsumed` (autre erreur → `echouee`, `Consumed:true` ; la nuit suivante, aucun appel pour cette version, appel pour une version plus récente) ; `TestApply_NoRollbackVersion` (`SupportsApply` faux → `annoncee`, pas d'appel) ; `TestApply_StaleCheckReruns` (vérification de plus de 24 h → `Check` appelé d'abord) ; `TestApply_BackupFirst` (dernière sauvegarde de plus de 24 h → `Backup` puis upgrade ; `Backup` en erreur → `bloquee`, pas d'upgrade) ; `TestApply_Reboot` (redémarrage demandé → tentative `redemarre` écrite puis `Reboot` ; uptime 50 min → pas de redémarrage ; déjà redémarré aujourd'hui → non ; mêmes paquets qu'au dernier redémarrage automatique → non, constat seulement ; upgrade `echouee` cette nuit → pas de redémarrage) ; `TestApply_UpgradeRunning` → rien ; `TestMajAppliquer_FakeReleaseServer` (dans `internal/cli`, serveur `releasetest` + `upgrade.Deps` factices dont `Apply` enregistre l'appel : version « sécurité » signée installée ; `release.json` modifié → refus, `bloquee` ; version plus ancienne que l'installée → aucun appel ; `Apply` en échec puis retour en arrière → `echouee`, et la nuit suivante aucun appel) ; `TestApply_NeverTouchesStateFileDirectly` (le faux `Files` refuse toute écriture de `StatePath` hors `Check`).
- [ ] **Step 2:** `go test ./internal/maj/ ./internal/upgrade/` → FAIL.
- [ ] **Step 3:** implémenter ; la commande cachée `basalith maj appliquer` (root) construit `ApplyDeps` avec `upgrade.Run` en processus (`Options{Version: v}` seulement, `OnReport` pour la durée), `backupAll`, `systemctl reboot` ; elle ne prend **pas** le verrou commun (que `upgrade.Run` prend lui-même) et sort 0 sauf erreur d'écriture des tentatives.
- [ ] **Step 4:** `go test -race -count=1 ./internal/maj/ ./internal/upgrade/ ./internal/cli/` → PASS ; `make test-short && make lint`.
- [ ] **Step 5:** commit `feat(maj): mises à jour de sécurité appliquées dans le créneau`.

### Task 6: Alertes

**Files:**
- Modify: `internal/alertes/detect.go` (`DetectDeps.Maj func() (maj.State, []maj.Attempt, error)`), `cmd/basalith/alertes.go`
- Test: `internal/alertes/detect_test.go`

**Interfaces:**
- Consumes: tâches 2 et 5 (fichiers d'état et de tentatives).
- Produces: problèmes, `Repeat: RemindEvery` sauf événements :
  - `maj:securite` « Mise à jour de sécurité disponible » — `Security` et (module coupé, ou dernière tentative de cette version `echouee`/`annoncee`) ;
  - `maj:installee:<version>` (`Event:true`) « Mise à jour de sécurité installée » avec la durée de coupure ;
  - `maj:echec:<version>` « Mise à jour automatique échouée », correctif `sudo basalith upgrade --version <v>` ;
  - `maj:bloquee` « Mise à jour automatique bloquée : <raison> » ;
  - `maj:postgres` « Postgres en retard » — amont plus récent depuis plus de 7 jours, seulement si Basalith n'est pas `non-configure` ;
  - `maj:redemarrage` « Redémarrage en attente » — depuis plus de 24 h et (module coupé ou redémarrage automatique refusé) ;
  - `maj:ubuntu` « Correctifs Ubuntu bloqués » — `Ubuntu.Status == attention` ;
  - `maj:verification` « Vérification des mises à jour impossible » — `impossible` et `LastSuccess` de plus de 3 jours.
  Fichier illisible ou absent : aucun problème (« doctor le dit »).

- [ ] **Step 1: tests** — `TestDetect_Maj` (table : un cas par problème ci-dessus, plus `non-configure` → aucun `maj:postgres` ni `maj:securite` ; fichier absent → rien ; `maj:installee` n'est émis qu'une fois pour une version, même si l'état ne change pas pendant 3 vérifications).
- [ ] **Step 2:** `go test ./internal/alertes/` → FAIL.
- [ ] **Step 3:** implémenter.
- [ ] **Step 4:** `go test -race -count=1 ./internal/alertes/` → PASS.
- [ ] **Step 5:** commit `feat(alertes): mises à jour et redémarrage`.

### Task 7: API et console

**Files:**
- Create: `internal/api/maj.go`, `web/src/layout/UpdateBanner.tsx`, `web/src/pages/server/UpdatesCard.tsx`
- Modify: `internal/api/api.go:145`, `internal/console/run.go:109`, `web/src/api-types.ts`, `web/src/layout/Shell.tsx`, `web/src/pages/server/Server.tsx`, `web/src/styles.css`, `web/src/styles.test.tsx`
- Test: `internal/api/maj_test.go`, `web/src/layout/UpdateBanner.test.tsx`, `web/src/pages/server/UpdatesCard.test.tsx`

**Interfaces:**
- Consumes: tâches 2 et 5 (`ReadState`, `ReadAttempts`), réglages (module, créneau) lus comme le relevé les lit.
- Produces:
  - `GET /api/v1/server/mises-a-jour` (session requise, `no-store`) → `{ state: State | null, attempts: Attempt[], auto: boolean, hour: string }` ; fichier absent → `state: null` (200, pas 404) ; erreur de lecture → 500, cause journalisée, jamais renvoyée.
  - TS : `UpdatesResponse`, `UpdatesState`, `UpdateAttempt`.
  - `<UpdateBanner/>` dans `<main className="body">` avant `<Outlet/>`, une lecture à l'ouverture de la console (comme `BackupsOffBanner`), pas de sondage :
    - avertissement : sécurité due non installée seule / échec / redémarrage en attente / Ubuntu bloqué → « ⚠ Mise à jour de sécurité : Basalith v1.4.3 (Postgres 18.7) » + « Sera installée cette nuit à 04:00. » ou « Installe-la : sudo basalith upgrade » ;
    - information (fermable, fermeture gardée dans `localStorage` par version, `try/catch`) : installée dans les 7 derniers jours → « Mise à jour de sécurité installée le 16 nov. à 04:02 (coupure : 12 s). » ;
    - lien « Détails » vers `/serveur#srv-maj`.
  - `<UpdatesCard/>` (`Card id="srv-maj" title="Mises à jour"`) dans `Server.tsx` : une ligne par vérification (état en texte + icône, date), version en place / disponible, résumé, créneau, 10 dernières tentatives, `CommandBlock` quand il faut agir.
  - Classes `.upd-banner`, `.upd-banner.warn`, `.upd-banner.info` : fond `--warn-soft` / `--s2`, texte `--warn` / `--t1`, `border: 0`, aucune ombre.

- [ ] **Step 1: tests** — `TestGetUpdates` (sans session 401 ; fichier absent → `state:null` ; contenu relu ; `Cache-Control: no-store`) ; vitest : bannière par état (sécurité due auto/manuelle, échec, redémarrage, installée récente, rien → pas de bannière) ; fermeture de l'info gardée et `localStorage` qui lève → la page s'affiche quand même ; une seule requête en 5 min (faux minuteurs) ; `UpdatesCard` affiche chaque statut en texte ; `styles.test.tsx` : règle « `.upd-banner*` sans `border*`, `box-shadow`, `outline*`, `text-decoration*` coloré ».
- [ ] **Step 2:** `go test ./internal/api/` et `npx vitest run` → FAIL.
- [ ] **Step 3:** implémenter.
- [ ] **Step 4:** `go test -race -count=1 ./internal/api/` ; dans `web/` `npx vitest run && npx eslint . && npx tsc -b` → PASS.
- [ ] **Step 5:** commit `feat(console): bandeau et section Mises à jour`.

### Task 8: Publication, suivi de Postgres, documentation

**Files:**
- Create: `deploy/release/security-since` (vide), `deploy/release/manifest/main.go` (écrit `release.json`), `.github/workflows/suivi-images.yml`, `deploy/release/suivi-images.sh`, `docs/verification-mises-a-jour.md`
- Modify: `deploy/release/prepare.sh`, `.goreleaser.yaml` (`checksum.extra_files`, `release.extra_files`), `.github/workflows/release.yml` (listes d'actifs), `.github/workflows/ci.yml` (`workflow_call`), `deploy/pgbouncer/Dockerfile:5` (`pgbouncer=<version exacte>-r<N>`), `docs/publication.md`, `docs/installation.md`, `CHANGELOG.md`
- Test: `deploy/release/manifest/main_test.go`, `internal/guard` (test existant du Dockerfile)

**Interfaces:**
- Consumes: tâche 1 (`ParseManifest` valide la sortie).
- Produces:
  - `go run ./deploy/release/manifest -version vX.Y.Z -summary "<texte>" -out build/release/release.json` : `securitySince` lu dans `deploy/release/security-since` (refus s'il est plus récent que la version), `postgres` = `pgsetup.Version()`, `pgbouncer` tiré de la ligne `apk add … pgbouncer=` du Dockerfile ; sortie relue par `ParseManifest`. Résumé : message d'annotation du tag (première ligne), vide sinon.
  - Workflow `suivi-images.yml` : `schedule` quotidien + `workflow_dispatch`, `permissions: contents: write, pull-requests: write` ; le script compare la dernière mineure de Postgres 18 (flux officiel) et l'image Alpine / le paquet PgBouncer épinglés, relève l'empreinte de l'index multi-architecture, met à jour `internal/pgsetup/container.go`, `deploy/dev/compose.yaml`, `internal/testenv`, le Dockerfile, pousse une branche `suivi/<image>-<version>` et ouvre une demande (une seule à la fois par image) ; puis le même workflow appelle `ci.yml` (`uses: ./.github/workflows/ci.yml`) sur cette branche.

- [ ] **Step 1: tests** — `TestManifest` (fichier `security-since` vide → `securitySince:""` ; `v1.4.2` avec version `v1.4.3` → repris ; `v1.5.0` avec `v1.4.3` → refus ; `postgres` = `18.6`, `pgbouncer` lu du Dockerfile) ; le test de garde du Dockerfile accepte la ligne épinglée exacte.
- [ ] **Step 2:** `go test ./deploy/release/... ./internal/guard/` → FAIL.
- [ ] **Step 3:** implémenter ; relever la version exacte de PgBouncer 1.24 dans Alpine 3.22 (`docker run --rm alpine:3.22@<empreinte> apk policy pgbouncer`) ; `prepare.sh` appelle le générateur ; `release.yml` vérifie `release.json` dans `checksums.txt` comme les autres. `bash -n` sur les scripts ; `actionlint` s'il est installé, sinon le dire.
- [ ] **Step 4: documentation** — `docs/publication.md` : section « Publier une mise à jour de sécurité » (alerte « Postgres en retard » → demande ouverte par `suivi-images` → fusion → écrire le numéro dans `deploy/release/security-since` → tag annoté dont la première ligne est le résumé), et la case « Allow GitHub Actions to create and approve pull requests » dans la liste. `docs/installation.md` (vouvoiement) : ce que vérifie le serveur, le module et le créneau (`sudo basalith module disable mises-a-jour`, `BASALITH_MAJ_HEURE`), la coupure (pooler quelques secondes, Postgres recréé si son image change, redémarrage environ une minute), `BASALITH_MAJ_RESEAU=off`, les deux seules adresses contactées. `CHANGELOG.md` « Non publié / Ajouté » : « Mises à jour de sécurité : le serveur vérifie chaque jour Basalith, Postgres et Ubuntu, prévient (console, `status`, `doctor`, alertes) et installe seul les mises à jour de sécurité de Basalith chaque nuit à 4 h, puis redémarre si Ubuntu le demande. Module `mises-a-jour`, activé par défaut. » `docs/verification-mises-a-jour.md` : liste à dérouler sur un vrai serveur après la première version publiée.
- [ ] **Step 5:** `make test-short && make lint && make build` → PASS ; commit `feat(release): release.json, suivi des images et documentation`.
