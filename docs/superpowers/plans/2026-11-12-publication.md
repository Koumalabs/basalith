# Plan 4 : publication et exploitation — plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal :** rendre Basalith publiable et exploitable : `basalith upgrade` avec retour arrière, `basalith uninstall`, script d'installation qui vérifie la signature, versions signées par GoReleaser et cosign, fichiers d'un dépôt open source, et les corrections reportées de la v3.

**Architecture :** un paquet `internal/release` vérifie une version (somme SHA-256 dans `checksums.txt`, signature ECDSA P-256 de ce fichier faite par `cosign sign-blob --key`). Le script `install.sh` fait la même vérification avec `openssl`, présent sur un VPS vierge. `basalith upgrade` remplace le binaire en gardant l'ancien, puis fait exécuter au **nouveau** binaire `basalith upgrade apply`, qui réapplique les 8 étapes en mode « remise en conformité ». Si cette exécution échoue ou si le contrôle de santé ne passe pas, l'ancien binaire revient et réapplique sa propre configuration.

**Tech Stack :** Go 1.27, cobra, pgx v5, testcontainers ; React 19 + vitest ; GoReleaser v2, cosign v2, syft (SBOM), GitHub Actions ; POSIX sh + openssl pour `install.sh`.

**Spec :** `docs/superpowers/specs/2026-11-10-basalith-design.md` (§ 5 « Autres commandes », § 7 « Chaîne de distribution », § 8 versions de Postgres, § 10 Open source), et la section « Reports au plan 4 » de `docs/superpowers/plans/2026-11-12-etat-serveur.md`.

## Choix du porteur (déjà faits)

- **Espaces réservés** : le compte GitHub, le domaine du script et le registre ne sont pas réservés. Le plan utilise des valeurs provisoires, toutes listées dans `docs/publication.md` (tâche 10) : `OWNER` pour le compte GitHub, `https://get.basalith.example/install.sh` pour le script.
- **cosign dans GitHub Actions, sur tag** `v*`.
- **AGPL-3.0 + CLA.**

## Décisions de ce plan (à relire par le porteur)

1. **Signature par clé, pas « keyless ».** `cosign sign-blob --key` produit une signature ECDSA P-256 que `openssl dgst -sha256 -verify` vérifie : le script n'a pas besoin d'installer cosign sur le serveur. La clé privée est un secret GitHub (`COSIGN_PRIVATE_KEY`, `COSIGN_PASSWORD`). La clé publique est dans le dépôt (`internal/release/cosign.pub`) et recopiée dans `install.sh`. Coût si c'est un mauvais choix : il faudrait ajouter une signature keyless en plus, ce qui reste possible plus tard.
2. **L'image PgBouncer reste construite sur le serveur** à partir de `deploy/pgbouncer`, embarqué dans le binaire signé. Il n'y a donc pas d'image à publier ni à signer tant qu'aucun registre n'est réservé. L'image de base `alpine:3.22` est épinglée par empreinte (`@sha256:…`) pour que la construction soit reproductible. `postgres:18.6` est épinglée de la même façon.
3. **Une sauvegarde de toutes les bases avant chaque mise à jour.** Le retour arrière ne concerne que le binaire et la configuration. Si une version abîmait des données, cette sauvegarde serait le seul recours.
4. **`uninstall` laisse Docker installé.** C'est un paquet du système que l'utilisateur peut utiliser ailleurs. Le message de fin le dit, avec la commande pour le retirer.
5. **`upgrade --file` accepte un binaire local non signé**, pour le développement et les tests sur VM. Il affiche un avertissement et demande de taper `non signé`, sauf avec `--yes`. L'utilisateur est déjà root, donc cela ne lui donne aucun droit de plus.

## Global Constraints

- Messages, commentaires et documentation en français, accents compris ; identifiants de code en anglais, comme dans le reste du dépôt.
- Aucun secret dans les journaux, les sorties ni les URL (§ 7). Les erreurs passent par `system.Redact` comme dans l'installeur.
- Linux amd64 et arm64 seulement ; systèmes pris en charge : Ubuntu 24.04 et 26.04, Debian 12 et 13 (§ 8).
- Images épinglées, jamais `latest` (§ 8). Postgres reste en 18 ; seule la version mineure change par `upgrade`. Le dossier des données est `/var/lib/basalith/postgres/18`.
- La console ne gagne aucun droit : `upgrade`, `uninstall` et le nettoyage des journaux tournent en root, hors de la console (§ 7).
- Commandes réservées à root : même garde et même message que `doctor` et `status` (`rootMsg`).
- Chaque commit se termine par `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Noms de fichiers de version, fixés pour toutes les tâches : `basalith_linux_amd64`, `basalith_linux_arm64`, `checksums.txt`, `checksums.txt.sig` (signature en base64, telle que `cosign sign-blob` l'écrit), `basalith.spdx.json` (SBOM). L'URL de base est `https://github.com/OWNER/basalith/releases`. La dernière version est servie sous `/latest/download/<nom>`, une version précise sous `/download/v<X.Y.Z>/<nom>`.

## Review Focus

1. **Coupure pendant `upgrade`** (SSH perdu, Ctrl-C, `kill`) entre le remplacement du binaire et la fin d'`apply` : la commande relancée doit reprendre ou revenir en arrière proprement, jamais laisser un binaire neuf avec une configuration ancienne sans le dire. Test dans la tâche 4 : `TestUpgrade_ResumesAfterInterruptedApply`.
2. **Disque plein pendant `upgrade`** (la sauvegarde ou la copie de l'ancien binaire échoue) : on s'arrête **avant** de toucher au binaire, avec la cause et `df -h`. Test dans la tâche 4 : `TestUpgrade_BackupFailureTouchesNothing`.
3. **Version téléchargée identique à l'installée, ou plus ancienne** : « déjà à jour » ; une version plus ancienne demande `--allow-downgrade`. Test dans la tâche 4 : `TestUpgrade_SameOrOlderVersion`.
4. **`uninstall` sur une installation à moitié faite** (étapes 1 à 4 seulement) : chaque retrait tolère l'absence de ce qu'il retire et le dit. Test dans la tâche 5 : `TestUninstall_PartialInstall`.
5. **`install.sh` derrière un proxy, ou sans `openssl` ni `curl`** : le script s'arrête avant d'exécuter quoi que ce soit, avec le paquet à installer. Test dans la tâche 12 : `TestInstallScript_MissingTools`.

---

## Partie A — mise à jour et désinstallation

### Task 1 : vérification d'une version (`internal/release`)

**Files :**
- Create : `internal/release/verify.go`, `internal/release/fetch.go`, `internal/release/cosign.pub`, `internal/release/release_test.go`

**Interfaces :**
- Produces :
  - `func VerifySignature(checksums, sigB64 []byte, pubPEM []byte) error`, qui vérifie l'ECDSA P-256 ASN.1 sur SHA-256(checksums) ;
  - `func ChecksumFor(checksums []byte, name string) ([32]byte, error)`, au format `sha256sum` (`<hex>  <nom>`) ;
  - `func AssetName(goarch string) (string, error)`, qui donne `basalith_linux_amd64` ou `basalith_linux_arm64` ;
  - `type Fetcher struct{ BaseURL string; Client *http.Client; PubPEM []byte }` ;
  - `func (f Fetcher) Fetch(ctx context.Context, version, goarch string) ([]byte, error)`. Une `version` vide désigne la dernière. La fonction télécharge `checksums.txt`, puis `.sig`, puis le binaire, et ne rend le binaire qu'une fois tout vérifié ;
  - `var PublicKey []byte` (`//go:embed cosign.pub`) ; `const DefaultBaseURL = "https://github.com/OWNER/basalith/releases"`.

- [ ] **Step 1 : tests.** Les tests génèrent une clé avec `ecdsa.GenerateKey(elliptic.P256())`, signent avec `ecdsa.SignASN1` et encodent en base64, comme `cosign sign-blob` :
  - `TestVerifySignature_Valid` ;
  - `TestVerifySignature_Tampered` : un octet de `checksums` change, l'erreur contient « signature invalide » ;
  - `TestVerifySignature_WrongKey` ;
  - `TestVerifySignature_NotBase64` ;
  - `TestChecksumFor_MissingName` ;
  - `TestChecksumFor_DuplicateName` : deux lignes pour le même nom donnent une erreur ;
  - `TestFetch_BinaryMismatch` (`httptest.Server`) : le binaire servi ne correspond pas à sa somme, l'erreur contient « somme de contrôle » ;
  - `TestFetch_Latest` : chemin `/latest/download/…` ;
  - `TestFetch_Version` : chemin `/download/v1.2.3/…` ;
  - `TestFetch_SizeLimit` : un binaire de plus de 200 Mio est refusé sans tout lire ;
  - `TestFetch_HTTPError` : un 404 donne une erreur qui contient l'URL, sans aucun en-tête.
- [ ] **Step 2 :** `go test ./internal/release`, qui doit échouer (paquet absent).
- [ ] **Step 3 :** implémenter. `cosign.pub` reçoit une clé de développement, générée avec `cosign generate-key-pair` ou en Go. Un commentaire dans `verify.go` dit qu'elle est remplacée avant la première version (liste de la tâche 10). La clé privée de développement n'est jamais commitée.
- [ ] **Step 4 :** `go test ./internal/release`, qui doit passer.
- [ ] **Step 5 :** commit `feat(release): vérification de la signature et des sommes d'une version`.

### Task 2 : Postgres réappliqué sans redémarrage inutile

**Files :**
- Modify : `internal/pgsetup/container.go`, `internal/pgsetup/*_test.go` ; `internal/install/steps.go` (appel d'`Ensure`)

**Interfaces :**
- Produces :
  - `func Ensure(ctx, r, f, t Tuning, password, locale string) (Result, error)`, avec `type Result struct{ Restarted, Recreated bool; Changed []string }`. `Changed` donne les noms des réglages modifiés dans `basalith.conf`, triés ;
  - `const ImageDigest` : l'image `postgres:18.6@sha256:<empreinte relevée avec docker buildx imagetools inspect>`.

- [ ] **Step 1 : tests,** avec le faux `system.Runner` déjà utilisé par `pgsetup` :
  - `TestEnsure_UnchangedConfigNoRestart` : aucun `docker restart` ni `docker rm` ; `Result{}` ;
  - `TestEnsure_ChangedSettingRestartsOnce` : exactement un redémarrage ; `Changed == []string{"track_utility"}` ;
  - `TestEnsure_NewImageRecreatesKeepingData` : le conteneur tourne sur une autre image, il est recréé une fois avec le même montage `/var/lib/basalith/postgres/18`, et `Recreated` vaut true ;
  - `TestEnsure_ImageIsPinnedByDigest` : l'argument d'image contient `@sha256:`.
- [ ] **Step 2 :** lancer les tests, qui doivent échouer.
- [ ] **Step 3 :** implémenter. Comparer le fichier écrit avec le fichier présent, et l'image du conteneur (`docker inspect -f '{{.Config.Image}}'`) avec `ImageDigest`. Recréer, ou bien redémarrer, au plus une fois. Mettre aussi l'empreinte dans `FROM alpine:3.22@sha256:…` de `deploy/pgbouncer/Dockerfile`, et adapter `hostcheck`/`units` s'ils citent `postgres:18.6` dans un commentaire.
- [ ] **Step 4 :** `go test ./internal/pgsetup ./internal/install`, qui doit passer.
- [ ] **Step 5 :** commit `feat(pgsetup): réglages réappliqués avec un seul redémarrage, image épinglée`.

### Task 3 : remise en conformité (`install.Reconcile`)

C'est le parcours v2 → v3 du plan précédent, actions (a) à (f), généralisé à toute mise à jour.

**Files :**
- Modify : `internal/install/install.go`, `internal/install/steps.go`, `internal/units/units.go`
- Test : `internal/install/reconcile_test.go`

**Interfaces :**
- Consumes : `pgsetup.Result` (tâche 2).
- Produces :
  - `func (i *Installer) Reconcile(ctx context.Context) (Summary, error)`, qui lit `install-state.json` et refuse si les 8 étapes ne sont pas faites (« l'installation n'est pas terminée : relance « sudo basalith install » ») ;
  - `func units.Restart(ctx, r system.Runner, names ...string) error` ;
  - `func units.DaemonReload(ctx, r) error`, si elle n'existe pas déjà dans `EnableNow`.

Reconcile exécute les 8 étapes dans l'ordre, sans tenir compte de `Done`, avec les différences suivantes :
- l'étape 3 garde le certificat valable (comportement actuel) ;
- l'étape 8 ne crée pas de compte administrateur ;
- `writeConf` génère seulement les secrets absents, dont `BASALITH_EXPLORER_PASSWORD`, sans changer ceux qui existent ;
- après l'étape 4, si `Changed` contient `track_utility`, on exécute `SELECT pg_stat_statements_reset()` ;
- après l'étape 8, `units.Restart(ConsoleService, PoolerLogService)`.

Les événements sont les mêmes que pour `Run`. Une étape qui ne change rien donne le détail « inchangé ».

- [ ] **Step 1 : tests** (faux runner, faux fichiers) :
  - `TestReconcile_RefusesUnfinishedInstall` ;
  - `TestReconcile_OrderUsersLayoutBeforeUnits` : `useradd basalith-logs` et la création de `/var/lib/basalith/logs/pgbouncer.log` viennent avant l'écriture de `basalith-pooler-log.service`, et l'unité est activée par `enable --now` ;
  - `TestReconcile_RestartsConsoleAndPoolerLog` : un `systemctl restart` pour chacun, après `enable` ;
  - `TestReconcile_GeneratesMissingExplorerPassword` : la clé absente est créée, et `BASALITH_AUTH_PASSWORD` garde sa valeur ;
  - `TestReconcile_ResetsStatementsWhenTrackUtilityChanged` ;
  - `TestReconcile_NoResetWhenUnchanged` ;
  - `TestReconcile_KeepsAdminAccount` : aucun appel à `createAdmin` ;
  - `TestReconcile_SecondRunChangesNothing` : la deuxième exécution ne lance aucun redémarrage de Postgres ni de PgBouncer.
- [ ] **Step 2 :** lancer les tests, qui doivent échouer.
- [ ] **Step 3 :** implémenter. `run` reçoit un champ `reconcile bool`, qu'utilisent les étapes 3, 8 et `writeConf`. La boucle de `Run` est factorisée et réutilisée telle quelle, sans être copiée.
- [ ] **Step 4 :** `go test ./internal/install ./internal/units`, qui doit passer.
- [ ] **Step 5 :** commit `feat(install): remise en conformité de toutes les étapes pour la mise à jour`.

### Task 4 : `basalith upgrade`

**Files :**
- Create : `internal/upgrade/upgrade.go`, `internal/upgrade/upgrade_test.go`, `internal/cli/upgrade.go`
- Modify : `internal/cli/root.go`

**Interfaces :**
- Consumes : `release.Fetcher` (tâche 1), `Installer.Reconcile` (tâche 3), `install.Health` (existant), la sauvegarde existante (`internal/backup`, même appel que `basalith backup run`).
- Produces :
  - `basalith upgrade [--version vX.Y.Z] [--file CHEMIN] [--allow-downgrade] [--yes]` ;
  - la sous-commande cachée `basalith upgrade apply`, qui appelle `Reconcile` puis attend `Health` sans échec bloquant, pendant 90 s au plus (un essai toutes les 3 s) ;
  - `const PreviousPath = "/usr/local/bin/basalith.previous"` ;
  - `const StatePath = "/var/lib/basalith/upgrade-state.json"`, qui contient `{from, to, phase, at}` avec `phase` ∈ `staged`, `applied`, `rolled-back`.

Déroulé (les dépendances système passent par une structure `Deps` injectée, comme `HealthDeps`) :
1. Contrôles : root ; installation terminée ; obtention du candidat (`Fetch`, ou `--file` avec la décision 5) ; version du candidat lue en exécutant `<candidat> version`.
   - même empreinte SHA-256 que le binaire installé → « Basalith X est déjà à jour », code 0 ;
   - version plus ancienne (semver) sans `--allow-downgrade` → refus.
2. Sauvegarde de toutes les bases (décision 3). Un échec arrête tout avant le moindre changement.
3. Copie du binaire installé vers `PreviousPath`. L'état passe à `staged`.
4. Écriture atomique du candidat sur `/usr/local/bin/basalith`, puis exécution de `/usr/local/bin/basalith upgrade apply` avec sa sortie recopiée à l'écran et dans `/var/log/basalith/upgrade.log`.
5. Code 0 → état `applied` ; message « Basalith X → Y : à jour », suivi d'une ligne si PgBouncer a été recréé (« le pooler a été redémarré : quelques secondes de connexions refusées »).
6. Sinon, retour arrière :
   - remise de `PreviousPath` sur `/usr/local/bin/basalith` ;
   - exécution de `basalith upgrade apply` de l'ancien binaire ;
   - état `rolled-back` ;
   - code 1, avec la cause et le chemin du journal.

   Si l'ancien `apply` échoue lui aussi, le message dit que la configuration est incohérente, puis donne la sauvegarde de l'étape 2 et la commande `sudo basalith doctor`.
7. Au lancement, un état `staged` trouvé dans `StatePath` (coupure pendant l'étape 4) déclenche le retour arrière de l'étape 6 avant toute autre chose, avec le message « une mise à jour interrompue a été annulée ».

- [ ] **Step 1 : tests** (faux `Deps` : fetch, exec, fichiers, sauvegarde, horloge) :
  - `TestUpgrade_HappyPath` : ordre exact sauvegarde → copie de l'ancien → écriture → apply ; état `applied` ;
  - `TestUpgrade_ApplyFailsRollsBack` : l'ancien binaire est remis, puis son `apply` est exécuté ; état `rolled-back` ; code 1 ;
  - `TestUpgrade_RollbackApplyFails` : le message contient `sudo basalith doctor` ;
  - `TestUpgrade_ResumesAfterInterruptedApply` : un état `staged` déclenche le retour arrière avant tout téléchargement ;
  - `TestUpgrade_BackupFailureTouchesNothing` : le binaire installé et `PreviousPath` ne changent pas ; le message contient `df -h` ;
  - `TestUpgrade_SameOrOlderVersion` ;
  - `TestUpgrade_UnsignedFileNeedsConfirmation` ;
  - `TestUpgrade_SignatureFailureTouchesNothing` ;
  - `TestUpgradeApply_WaitsForHealth` : deux contrôles en échec puis un bon donnent le code 0 ;
  - `TestUpgradeApply_HealthTimeout` : code 1 au bout de 90 s d'horloge factice ;
  - `TestUpgrade_RequiresRoot`.
- [ ] **Step 2 :** lancer les tests, qui doivent échouer.
- [ ] **Step 3 :** implémenter. Le texte d'`ExitError` suit celui des autres commandes.
- [ ] **Step 4 :** `go test ./internal/upgrade ./internal/cli`, qui doit passer.
- [ ] **Step 5 :** commit `feat(upgrade): mise à jour signée avec retour arrière`.

### Task 5 : `basalith uninstall`

**Files :**
- Create : `internal/uninstall/uninstall.go`, `internal/uninstall/uninstall_test.go`, `internal/cli/uninstall.go`
- Modify : `internal/firewall/apply.go` (`Remove`), `internal/guard/fail2ban.go` (`Remove`), `internal/units/units.go` (`Remove`), `internal/units/users.go` (`RemoveUsers`)

**Interfaces :**
- Produces :
  - `basalith uninstall --keep-data | --delete-data [--yes]`. Sans terminal et sans l'un des deux drapeaux, la commande refuse. En interactif, elle demande de taper le domaine de l'installation, lu dans `install-state.json` ;
  - `func firewall.Remove(ctx, r, f) error`, `func guard.Remove(ctx, r, f) error`, `func units.Remove(ctx, r, f) error` (stop, disable, suppression des fichiers d'unité, `daemon-reload`), `func units.RemoveUsers(ctx, r) error`. Chacune tolère ce qui est déjà absent.

Ordre :
1. unités (console, minuteurs, `basalith-pooler-log`, unité du pare-feu) ;
2. conteneurs PgBouncer puis Postgres ;
3. images `basalith/pgbouncer:*` et l'image Postgres épinglée ;
4. règles du pare-feu ;
5. prison et filtre fail2ban ;
6. `/etc/basalith`, `/var/log/basalith`, `PreviousPath` et `upgrade-state.json` ;
7. selon le choix : `--delete-data` supprime tout `/var/lib/basalith`, `--keep-data` garde `/var/lib/basalith/postgres/18` et `/var/lib/basalith/backups` et supprime le reste ;
8. comptes système ;
9. `/usr/local/bin/basalith` en dernier.

La fin du message donne ce qui a été gardé (chemins et taille), puis la phrase sur Docker (décision 4).

- [ ] **Step 1 : tests :**
  - `TestUninstall_KeepData` : aucun `rm` sur `postgres/18` ni `backups` ;
  - `TestUninstall_DeleteData` ;
  - `TestUninstall_PartialInstall` : il ne reste que les étapes 1 à 4 ; chaque retrait d'un élément absent donne une ligne « absent, rien à retirer » et le code 0 ;
  - `TestUninstall_NeedsChoiceWithoutTTY` ;
  - `TestUninstall_WrongDomainAborts` : rien n'est retiré ;
  - `TestUninstall_Order` : le binaire vient en dernier, les conteneurs avant les images ;
  - `TestFirewallRemove_Idempotent` ;
  - `TestGuardRemove_Idempotent`.
- [ ] **Step 2 :** lancer les tests, qui doivent échouer.
- [ ] **Step 3 :** implémenter. Une erreur sur un élément n'arrête pas les suivants. Elles sont toutes listées à la fin, avec le code 1.
- [ ] **Step 4 :** `go test ./internal/uninstall ./internal/firewall ./internal/guard ./internal/units ./internal/cli`, qui doit passer.
- [ ] **Step 5 :** commit `feat(uninstall): désinstallation complète, données gardées au choix`.

## Partie B — corrections reportées de la v3

### Task 6 : journaux du pooler

**Files :**
- Modify : `internal/status/poolerlog.go`, `internal/status/poolerlog_test.go`, `internal/units/units.go` (unité `basalith-pooler-log`), `internal/units/testdata/*`

- [ ] **Step 1 : tests :**
  - `TestReadPoolerLog_SameMillisecondDistinctLines` : deux échecs différents de la même milliseconde font deux erreurs. Une même ligne brute relue après la marque est ignorée ;
  - `TestReadPoolerLog_MarkCarriedAcrossPasses` : les tests `readLog`/`withMark` réinjectent la marque de la passe précédente ;
  - `TestReadPoolerLog_FutureLineIngestedOnce` : une ligne datée de plus de 5 min dans le futur ou sans horodatage est ingérée une seule fois sur trois passes, datée de l'heure de lecture ;
  - `TestPoolerLogUnit_DropsAdminLines` (M9) : le copieur ne recopie pas les lignes du compte `pgbouncer_admin`. On choisit le filtre le plus simple de `journalctl` ou du copieur, et le test épingle ce choix.
- [ ] **Step 2 :** lancer les tests, qui doivent échouer.
- [ ] **Step 3 :** implémenter. La marque haute devient le couple (horodatage, empreinte SHA-256 de la ligne brute) : à horodatage égal, une ligne n'est fusionnée que si l'empreinte est déjà connue. On garde les empreintes de la dernière milliseconde lue.
- [ ] **Step 4 :** `go test ./internal/status ./internal/units`, qui doit passer.
- [ ] **Step 5 :** commit `fix(status): échecs simultanés distincts, lignes datées dans le futur, lignes d'administration écartées`.

### Task 7 : page d'état plus honnête

**Files :**
- Modify : `internal/store/schema.sql`, `internal/store/metrics.go`, `internal/status/collector.go`, `internal/status/verdict.go`, `internal/api/status.go`, `web/src/pages/status/Status.tsx` et ses tests

**Interfaces :**
- Produces : le champ `ingest` dans la réponse de `GET /api/v1/status`.

```json
{"ingest": {"lostBytes": 0, "skippedLines": 0, "lagSeconds": 0, "statementsEvicted": 0}}
```

  Chaque nombre porte sur la période affichée. `lagSeconds` est l'âge de la plus ancienne ligne non lue au dernier relevé.

- [ ] **Step 1 : tests :**
  - `TestOpen_NoAlterWhenColumnAbsent` (intégration du magasin) : une deuxième ouverture n'exécute aucun `ALTER TABLE`. On le vérifie par `pg_stat_statements` ou par un verrou tenu par une autre connexion, qui ne doit pas bloquer ;
  - `TestCollector_RecordsDealloc` (M7) : la hausse de `pg_stat_statements_info.dealloc` est enregistrée ;
  - `TestCollector_RecordsLostAndSkipped` (M4) ;
  - `TestCollector_RecordsLag` (M2) ;
  - `TestVerdict_EvictionWarns` : une éviction pendant la période donne une raison de niveau alerte, « des requêtes ont été retirées de pg_stat_statements : débit et requêtes lentes sous-estimés » ;
  - test vitest `Status shows ingest warning` : une valeur non nulle affiche une ligne « Erreurs non relevées » avec les nombres ;
  - test vitest `chart labels` : la série « Erreurs / Postgres » devient « ERROR des bases de projets ». Le débit de transactions global est sous-titré « console comprise ».
- [ ] **Step 2 :** lancer les tests, qui doivent échouer.
- [ ] **Step 3 :** implémenter. L'`ALTER` n'est fait que si `information_schema.columns` montre l'ancienne colonne `transactions_per_sec` dans `metrics_project`.
- [ ] **Step 4 :** `go test ./internal/store ./internal/status ./internal/api` et `cd web && npm test && npx tsc --noEmit && npm run lint`, qui doivent passer.
- [ ] **Step 5 :** commit `fix(status): évictions, pertes et retard d'ingestion affichés ; libellés exacts`.

### Task 8 : taille du dossier des journaux de Postgres (M1)

**Files :**
- Create : `internal/cli/logs.go` (sous-commande cachée `basalith logs trim`), `internal/status/trim.go`, `internal/status/trim_test.go`
- Modify : `internal/units/units.go` (unités `basalith-log-trim.service` et `.timer`, toutes les 10 min, `User=root`), `internal/install/steps.go` (étape 7 : activation du minuteur), `internal/uninstall` (tâche 5 : retrait)

**Interfaces :**
- Produces : `func Trim(f system.Files, dir string, maxBytes int64) ([]string, error)`, avec `dir = /var/lib/basalith/postgres/18/log` et `maxBytes = 256 << 20`. Un fichier `.json` ou `.log` plus gros est tronqué à zéro (`O_TRUNC`, le fichier reste à sa place). La fonction rend les noms traités.

- [ ] **Step 1 : tests :**
  - `TestTrim_TruncatesOnlyOversize` ;
  - `TestTrim_IgnoresSymlinks` : un lien symbolique vers `/etc/shadow` n'est pas suivi ;
  - `TestReadPgLogs_FileShrunk` : un fichier plus court que la position lue repart de 0 et compte les octets perdus dans `lostBytes` (tâche 7) ;
  - `TestLogTrimUnits` : fichier d'unité attendu, `testdata`.
- [ ] **Step 2 :** lancer les tests, qui doivent échouer.
- [ ] **Step 3 :** implémenter. Ouverture avec `O_NOFOLLOW`, et contrôle du propriétaire (uid `units.PostgresUID`) avant de tronquer.
- [ ] **Step 4 :** `go test ./internal/status ./internal/units ./internal/install ./internal/cli`, qui doit passer.
- [ ] **Step 5 :** commit `fix(status): journaux de Postgres plafonnés par un minuteur root`.

### Task 9 : coût de la page d'accueil

**Files :**
- Modify : `internal/engine/projects.go`, `internal/api/projects.go`, leurs tests

**Interfaces :**
- Produces : le nombre de tables de chaque projet est mis en cache dans le moteur pour 5 min. Le cache est invalidé par toute action de l'explorateur qui change la structure, et par la création et la suppression de projet.

- [ ] **Step 1 : tests :**
  - `TestProjects_TableCountCached` : deux listes à 15 s d'écart n'ouvrent qu'une connexion par projet, compteur sur le faux pool ;
  - `TestProjects_CacheExpires` : horloge factice à +5 min 1 s ;
  - `TestProjects_CacheInvalidatedByDDL` : après un `CREATE TABLE` par l'éditeur SQL de l'explorateur, le compte est à jour à la liste suivante.
- [ ] **Step 2 :** lancer les tests, qui doivent échouer.
- [ ] **Step 3 :** implémenter.
- [ ] **Step 4 :** `go test ./internal/engine ./internal/api ./internal/explorer`, qui doit passer.
- [ ] **Step 5 :** commit `perf(engine): nombre de tables en cache pour la liste des projets`.

## Partie C — publication

### Task 10 : fichiers du dépôt open source

**Files :**
- Create :
  - `LICENSE`, texte exact de l'AGPL-3.0, téléchargé depuis `https://www.gnu.org/licenses/agpl-3.0.txt` et non retapé ;
  - `CLA.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CODE_OF_CONDUCT.md` (Contributor Covenant 2.1, texte officiel, en anglais avec une phrase d'introduction en français) ;
  - `CHANGELOG.md`, au format Keep a Changelog, avec une entrée « Non publié » résumant v1, v2, v3 et ce plan ;
  - `.github/ISSUE_TEMPLATE/bug.yml`, `.github/ISSUE_TEMPLATE/idee.yml`, `.github/ISSUE_TEMPLATE/config.yml` (les failles renvoient vers `SECURITY.md`) ;
  - `.github/pull_request_template.md` ;
  - `docs/installation.md`, `docs/depannage.md`, `docs/publication.md`.
- Modify : `README.md`

Contenu fixé :
- **`README.md`** : une phrase, la commande `curl -fsSL https://get.basalith.example/install.sh | sh`, ce qu'il faut avant (domaine, ports 80 et 6432 ouverts chez l'hébergeur, accès de secours), comment ouvrir la console, `upgrade` et `uninstall`, liens vers la documentation et la licence, logo `docs/design/logo/caillou-noir.svg`.
- **`docs/depannage.md`** : une entrée par message d'échec réel de l'installeur. Ces messages sont relevés dans le code (`Cause` et `Fix` de chaque `StepError`) et dans les vérifications (`hostcheck`). L'entrée recopie le message et donne quoi faire. On n'invente pas de message.
- **`CLA.md`** : un accord individuel qui reprend l'Apache ICLA 2.2 en l'adaptant au nom du projet, en tête la mention « à faire relire par un juriste avant la première contribution externe ». La signature passe par l'action `contributor-assistant/github-action`, dans `.github/workflows/cla.yml`, avec les signatures sur une branche `cla-signatures`.
- **`docs/publication.md`** : la liste à cocher avant la première version publique :
  - réserver le compte GitHub, le domaine et éventuellement un registre ;
  - remplacer `OWNER` et `get.basalith.example` (`grep -rn`) ;
  - générer la vraie clé cosign, mettre `cosign.pub` à jour dans `internal/release` et `deploy/install/install.sh`, créer les secrets ;
  - retirer le § 13 de la spec et tout ce qui décrit le VPS du porteur (`grep -rni ionos`) ;
  - faire une recherche de marque ;
  - faire relire `CLA.md` ;
  - créer la version simplifiée du logo pour le favicon ;
  - dérouler la vérification de la tâche 13 sur chaque système pris en charge.

- [ ] **Step 1 :** écrire les fichiers.
- [ ] **Step 2 : vérification.**
  - `sha256sum LICENSE` doit correspondre au texte officiel téléchargé ;
  - `grep -rn "OWNER\|get.basalith.example" --include='*.md' --include='*.go' --include='*.sh' --include='*.yml' --include='*.yaml' .` : chaque résultat doit être cité dans `docs/publication.md` ;
  - chaque message de `docs/depannage.md` doit se retrouver tel quel dans le code (`grep -F`).
- [ ] **Step 3 :** commit `docs: licence AGPL-3.0, CLA, guides et fichiers du dépôt`.

### Task 11 : versions par GoReleaser, signées sur tag

**Files :**
- Create : `.goreleaser.yaml`, `.github/workflows/release.yml`
- Modify : `.github/workflows/ci.yml`, `Makefile` (cible `release-snapshot`)

Contenu fixé :
- **`.goreleaser.yaml` (version 2)** :
  - `before.hooks` : `make web` ;
  - un build `CGO_ENABLED=0`, `goos: [linux]`, `goarch: [amd64, arm64]`, avec les mêmes `ldflags` que le `Makefile` (`{{.Version}}`) ;
  - `archives: [{formats: [binary], name_template: "basalith_{{ .Os }}_{{ .Arch }}"}]` ;
  - `checksum.name_template: checksums.txt` ;
  - `sboms: [{artifacts: binary, documents: ["basalith.spdx.json"]}]` ;
  - `signs` : `cosign sign-blob --yes --key env://COSIGN_PRIVATE_KEY --output-signature ${signature} ${artifact}` sur `checksum`, signature `checksums.txt.sig` ;
  - `release.github.owner: OWNER` ;
  - `deploy/install/install.sh` en `extra_files`.
- **`release.yml`** :
  - déclencheur `push: tags: ['v*']` ;
  - `permissions: contents: write` ;
  - étapes : setup Go (`go-version-file`), setup Node 24, `sigstore/cosign-installer`, `anchore/sbom-action/download-syft`, `goreleaser/goreleaser-action` (`version: '~> v2'`, `args: release --clean`) ;
  - secrets `COSIGN_PRIVATE_KEY` et `COSIGN_PASSWORD` ;
  - après la publication, une étape qui retélécharge `checksums.txt` et `.sig` et les vérifie avec `cosign verify-blob --key internal/release/cosign.pub`.
- **`ci.yml`** : ajouter `shellcheck deploy/install/install.sh deploy/e2e/*.sh` et `goreleaser check`. Les actions sont épinglées par version majeure, comme aujourd'hui.
- **`make release-snapshot`** : `goreleaser release --snapshot --clean --skip=sign,publish`.

- [ ] **Step 1 :** écrire les fichiers.
- [ ] **Step 2 : vérification.**
  - `goreleaser check` doit passer ;
  - `make release-snapshot` doit produire dans `dist/` `basalith_linux_amd64`, `basalith_linux_arm64`, `checksums.txt` et `basalith.spdx.json` ;
  - `dist/basalith_linux_amd64 version` (sous Lima ou `docker run --rm -v`) doit afficher la version du snapshot ;
  - `cosign sign-blob` avec une clé de test sur `dist/checksums.txt`, suivi de `release.VerifySignature`, doit réussir. On l'écrit en test Go avec la balise de construction `release`, lancé à la main.
- [ ] **Step 3 :** commit `build: versions GoReleaser signées par cosign sur tag`.

### Task 12 : script d'installation

**Files :**
- Create : `deploy/install/install.sh`, `deploy/install/install_test.go` (paquet `install_test` sous `deploy/install`, qui lance `sh` sur le script)

Contenu fixé, en POSIX sh avec `set -eu` :
1. Refus hors Linux, et hors amd64/arm64 (`uname -m` : `x86_64` → amd64, `aarch64` → arm64).
2. Outils requis : `curl`, `openssl`, `sha256sum`. S'il en manque un, le script s'arrête avec « installe-le : sudo apt install <paquet> ».
3. Dossier temporaire `mktemp -d`, supprimé par `trap`.
4. Téléchargement de `checksums.txt`, `checksums.txt.sig` et du binaire depuis `${BASALITH_BASE_URL:-https://github.com/OWNER/basalith/releases}/latest/download/`. `BASALITH_VERSION` désigne une version précise.
5. Vérification : `base64 -d` de la signature, puis `openssl dgst -sha256 -verify <clé publique écrite depuis le script> -signature …`, puis `sha256sum -c --ignore-missing`.
6. Seulement ensuite : `chmod 0755`, puis `exec sudo <binaire> install` (ou exécution directe si on est déjà root). Le binaire est copié vers `/usr/local/bin` par l'étape 2 de l'installeur, comme aujourd'hui.

La clé publique est recopiée de `internal/release/cosign.pub`. `BASALITH_BASE_URL` ne change que la provenance des fichiers : la clé, elle, ne change jamais par l'environnement.

- [ ] **Step 1 : tests** (`httptest.Server` qui sert une version signée par une clé de test ; le test recopie le script en y remplaçant la clé par `strings.Replace`) :
  - `TestInstallScript_VerifiesThenExecs` : le binaire servi est un script qui écrit un témoin ; le témoin existe ;
  - `TestInstallScript_BadSignature` : aucun témoin ; message « signature invalide » ;
  - `TestInstallScript_BadChecksum` : aucun témoin ;
  - `TestInstallScript_MissingTools` : `PATH` réduit sans `openssl`, le message cite le paquet ;
  - `TestInstallScript_KeyFileMatches` : la clé dans `install.sh` est identique, octet pour octet, à `internal/release/cosign.pub` ;
  - `TestInstallScript_UnsupportedArch` : un faux `uname` dans le `PATH`.

  Les tests sont sautés si `sh`, `openssl` ou `sha256sum` manquent (`t.Skip`, avec le nom de l'outil). Sous macOS, `sha256sum` peut manquer : le script accepte `shasum -a 256` en repli, et un test le couvre.
- [ ] **Step 2 :** `go test ./deploy/install`, qui doit échouer.
- [ ] **Step 3 :** écrire le script.
- [ ] **Step 4 :** `go test ./deploy/install` et `shellcheck deploy/install/install.sh`, qui doivent passer.
- [ ] **Step 5 :** commit `feat(install): script d'installation qui vérifie la signature avant d'exécuter`.

### Task 13 : vérification de bout en bout sur VM

**Files :**
- Create : `deploy/e2e/upgrade.sh`, `deploy/e2e/uninstall.sh`, `docs/verification-publication.md`
- Modify : `deploy/e2e/README.md`, `deploy/e2e/etat-serveur.sh` si besoin, `internal/status/poolerlog.go` et son test (sondes TLS, étape 4)

Sur une VM Lima jetable (`deploy/e2e/prepare-vm.sh`, Ubuntu 26.04), avec Pebble pour l'ACME, comme pour les plans précédents :

- [ ] **Step 1 : mise à jour depuis la v2.**
  - installer le binaire construit au commit de fusion de la v2 (`git log --merges --oneline`, la fusion de `feat/explorateur`) ;
  - créer un projet et y écrire une table ;
  - `sudo basalith upgrade --file <binaire HEAD> --yes` ;
  - relever : un seul redémarrage de Postgres (`docker events --filter container=… --since`) ; `basalith-pooler-log` actif ; console redémarrée sur le nouveau binaire (`systemctl show -p ExecMainStartTimestamp`) ; `pg_stat_statements` sans reste SCRAM ; données intactes ; `BASALITH_EXPLORER_PASSWORD` présente.
- [ ] **Step 2 : retour arrière.**
  - `upgrade --file` d'un faux binaire qui répond à `version` puis échoue à `apply` ;
  - l'ancien binaire doit revenir, `systemctl is-active basalith-console` doit répondre `active`, et l'état doit être `rolled-back` ;
  - recommencer avec un `kill -9` du processus `upgrade apply` en cours, puis relancer `upgrade` : « mise à jour interrompue annulée ».
- [ ] **Step 3 : revérification v3** (liste « Reportés de la relecture de la correction finale ») : `deploy/e2e/etat-serveur.sh`.
  - 3 mauvais mots de passe doivent donner 3 entrées ;
  - `systemctl kill -s KILL basalith-pooler-log` ne doit provoquer aucun rejeu ;
  - 20 × `SELECT 1/0` au repos doivent donner un taux ≤ 100 % ;
  - un projet sans client doit afficher 0 requête/s ;
  - le dossier `log/` doit rester sous 256 Mio après une inondation de 300 Mio (tâche 8) ;
  - compter les requêtes de la page d'accueil ouverte : connexions superuser par minute, mesurées sur 2 min (tâche 9).
- [ ] **Step 4 : sondes TLS.** Relever dans `/var/lib/basalith/logs/pgbouncer.log` les lignes exactes produites par `basalith doctor` (`tls_sbufio_recv`, `TLS handshake error`). Ajouter ces lignes en fixtures dans `poolerlog_test.go`, avec un test qui montre qu'elles ne comptent pas comme erreurs. Corriger `poolerlog.go`, de préférence en faisant terminer proprement la négociation TLS à la sonde. Commit séparé.
- [ ] **Step 5 : script d'installation.**
  - servir `dist/` (tâche 11, signé par une clé de test) depuis la machine hôte ;
  - `curl … | BASALITH_BASE_URL=… sh` sur une VM remise à zéro (`reset-vm.sh`), avec le script dont la clé a été remplacée ;
  - l'installeur doit démarrer ; on refait l'essai avec une signature altérée, qui doit être refusée.
- [ ] **Step 6 : désinstallation.**
  - `uninstall --keep-data` : plus aucune unité ni aucun conteneur, `ss -lntp` sans 6432 ni 7400, règles du pare-feu retirées, données gardées ;
  - réinstaller par-dessus les données gardées : la base du projet doit être retrouvée, sinon le dire et écrire la marche à suivre (`basalith restore`) ;
  - `uninstall --delete-data` : `/var/lib/basalith` doit être absent.
- [ ] **Step 7 :** consigner chaque mesure dans `docs/verification-publication.md` (commande, résultat attendu, résultat obtenu). Supprimer la VM.
- [ ] **Step 8 :** commit `test(e2e): mise à jour, retour arrière, script d'installation et désinstallation sur VM`.
