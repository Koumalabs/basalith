# Plan 5 — modules désactivables et alertes

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal :** faire tourner Basalith à côté d'autres services : cinq modules désactivables (`certificat`, `pare-feu`, `protection`, `sauvegardes`, `console`), des ports réglables, une bascule après l'installation sans couper les apps, et un module `alertes` qui prévient sur Telegram et Discord.

**Architecture :** `basalith.conf` devient la seule source des réglages (`config.Settings`, validé par `config.ParseSettings`) ; `install-state.json` ne garde que l'avancement et une empreinte des réglages appliqués. Les 8 étapes restent, chacune lit l'état de son module : une étape désactivée retire ce que Basalith avait posé et dit ce que l'utilisateur doit faire. `basalith module enable|disable` vérifie les prérequis, écrit le réglage, puis rejoue seulement les étapes du module. La collecte des mesures sort de la console dans `basalith-collector.service`. Les alertes sont un minuteur root qui réutilise `install.HealthWith` avec ses propres seuils et un état de déduplication sur le disque.

**Tech Stack :** Go 1.27, cobra, pgx v5, testcontainers ; Bubble Tea v2 ; React 19 + vitest ; systemd, nftables, UFW ; API HTTPS de Telegram et des webhooks Discord.

**Spec :** `docs/superpowers/specs/2026-11-13-modules-alertes-design.md` (§ 3 à § 9, § 11), qui amende `docs/superpowers/specs/2026-11-10-basalith-design.md` (§ 5, § 7). Les « Choix du rédacteur » de la spec sont des décisions prises.

## Décisions de ce plan (à relire par le porteur)

1. **`sudo basalith install` sur une installation existante rejoue les étapes quand les réglages ont changé.** Aujourd'hui, une étape faite est toujours sautée : une modification de `basalith.conf` à la main ne serait jamais appliquée, contrairement à ce que suppose la spec (§ 6). L'état garde l'empreinte des réglages appliqués (`settingsDigest`, sans aucune valeur) ; si elle diffère, les étapes faites sont refaites comme dans `Reconcile` (certificat gardé, aucun compte créé).
2. **`module list` sans root lit `/etc/basalith/modules.json`** (0644, sans secret), réécrit par chaque commande qui écrit `basalith.conf`. `basalith.conf` (0640 root:basalith) contient les mots de passe et ne peut pas devenir lisible par tous. Avec root, ou membre du groupe `basalith`, la commande lit `basalith.conf` directement.
3. **Port de Postgres : `PGPORT` dans l'environnement du conteneur.** `docker exec … psql`, `pg_dump`, `pg_isready` passent par le socket Unix, dont le nom dépend du port : sans `PGPORT`, sauvegardes et restaurations casseraient sur un autre port que 5432. Changer de port recrée le conteneur une fois.
4. **Les 8 étapes gardent leur numéro.** Les titres 5 et 7 changent : « Pooler et recopie de son journal », « Sauvegardes et surveillance » (collecte des mesures, plafond des journaux, minuteur des alertes). Le minuteur du certificat passe de l'étape 8 à l'étape 3.
5. **`--yes` ajoute à la liste les ports exposés.** Un port public hors liste (le 443 d'un Nginx) est ajouté à `BASALITH_FIREWALL_EXTRA_PORTS` et la commande le dit : sans réponse possible, garder le service joignable est le choix le moins surprenant. Le port de Postgres et celui de la console ne sont jamais ajoutés.
6. **Anti-rafale :** un problème n'est « résolu » qu'après deux vérifications sans lui (10 min) ; un problème intermittent reste ouvert et ne donne qu'un rappel par 24 h.
7. **UFW :** Basalith n'ajoute pas une règle identique à une règle de l'utilisateur sans commentaire (UFW la dédoublonnerait ou lui mettrait le commentaire `basalith`) ; il ne retire que les règles commentées `basalith`, par numéro.
8. **Retour vers un binaire sans modules, tous modules actifs :** les unités que seul le nouveau binaire connaît (`basalith-collector.service`, `basalith-alertes.*`) sont retirées avant, sinon elles redémarreraient en boucle sur une commande inconnue.
9. **Console désactivée à l'installation : aucun mot de passe d'administrateur n'est demandé.** `module enable console` donne ensuite la commande `sudo basalith admin create <email>` s'il n'existe aucun compte.
10. **Une mise à jour revenue en arrière est un événement :** un message, ni rappel ni « résolu ».

## Global Constraints

- Messages, commentaires et documentation en français, accents compris ; identifiants de code en anglais, comme dans le reste du dépôt. Chaque message d'échec donne la cause, puis la correction avec la commande quand c'est possible (forme `StepError{Cause, Fix}`, `firewall.Error`, `units.Error`).
- Jamais de secret (mots de passe, jeton Telegram, URL de webhook Discord, clé privée) dans un journal, une sortie, une URL de la console, un message d'alerte, la sortie de `module list` ou de `doctor` (ces deux dernières affichent « configuré »). Les erreurs passent par `system.Redact` ; une erreur réseau n'est jamais recopiée avec `err.Error()` quand l'URL contient un secret.
- Postgres n'écoute que sur `127.0.0.1`, quel que soit l'état des modules ; le pare-feu de Basalith n'ouvre jamais le port de Postgres ni celui de la console, et `BASALITH_FIREWALL_EXTRA_PORTS` les refuse.
- La console n'écoute qu'en local ou sur Tailscale ; elle et le collecteur tournent sous l'utilisateur `basalith`, jamais root.
- Basalith ne touche qu'à ce qu'il a posé : conteneurs `basalith-*`, table `inet basalith`, règles UFW commentées `basalith`, ses unités, `/etc/basalith`, `/var/lib/basalith`. Jamais Docker (configuration, service, autres conteneurs), jamais `/etc/letsencrypt`, jamais les règles de pare-feu de l'utilisateur.
- Commandes réservées à root : même garde et même message que `doctor` (`rootMsg`), sauf `module list`.
- Aucune donnée personnelle du porteur (nom, e-mail, hébergeur, nom d'entreprise) dans les fichiers : exemples avec `db.exemple.com`, `toi@exemple.com`, `203.0.113.10`.
- Chaque commit est conventionnel, en français, et se termine par la ligne exacte `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Tests complets : `go test -p 4 -timeout 25m ./...` ; web : `cd web && npx vitest run && npx tsc -b && npm run lint`.
- **Noms fixés pour tout le plan :**
  - modules (§ 4) : `certificat`, `pare-feu`, `protection`, `sauvegardes`, `console`, `alertes` ;
  - clés de `basalith.conf`, valeurs `"on"`/`"off"` pour les modules : `BASALITH_MODULE_CERTIFICAT`, `BASALITH_MODULE_PARE_FEU`, `BASALITH_MODULE_PROTECTION`, `BASALITH_MODULE_SAUVEGARDES`, `BASALITH_MODULE_CONSOLE`, `BASALITH_MODULE_ALERTES` ; `BASALITH_POSTGRES_PORT` (5432), `BASALITH_POOLER_PORT` (6432, existante), `BASALITH_CONSOLE_PORT` (7400) ; `BASALITH_TLS_CERT_FILE`, `BASALITH_TLS_KEY_FILE` ; `BASALITH_FIREWALL_EXTRA_PORTS` (`"443,8080"`) ; `BASALITH_ACME_EMAIL`, `BASALITH_ADMIN_EMAIL`, `BASALITH_CONSOLE_TAILSCALE` (`"on"`/`"off"`) ;
  - clés dérivées, recalculées à chaque écriture : `BASALITH_BACKEND_PORT` (= port de Postgres), `BASALITH_ADMIN_DSN`, `BASALITH_POOLER_ADMIN_DSN`, `BASALITH_CONSOLE_LISTEN`, `BASALITH_CONSOLE_HOSTS` ;
  - fichier des secrets d'alerte `/etc/basalith/alertes.conf` (0600 root:root) : `BASALITH_TELEGRAM_BOT_TOKEN`, `BASALITH_TELEGRAM_CHAT_ID`, `BASALITH_DISCORD_WEBHOOK_URL`, et `BASALITH_ALERTES_API_URL` (tests seulement, adresse de bouclage) ;
  - `/var/lib/basalith/alertes-etat.json` (0600 root) ; `/etc/basalith/modules.json` (0644 root) ;
  - unités : `basalith-collector.service`, `basalith-alertes.service`, `basalith-alertes.timer` (toutes les 5 min) ;
  - commandes : `basalith module list`, `sudo basalith module enable <nom>`, `sudo basalith module disable <nom>` (`--yes`, `--certificat`, `--cle`) ; `sudo basalith cert reload` ; `sudo basalith alertes configurer telegram|discord`, `sudo basalith alertes retirer telegram|discord`, `sudo basalith alertes test` ; cachées : `basalith alertes verifier` (minuteur, `--maintenant` pour les tests), `basalith collect` ;
  - drapeaux de `install` : `--sans <module>` (répétable), `--certificat CHEMIN`, `--cle CHEMIN`, `--postgres-port`, `--console-port`, `--pooler-port` (existant), `--ports-ouverts 443,8080` ;
  - ligne de renouvellement affichée : `certbot renew --deploy-hook "basalith cert reload"`, ou un script `/etc/letsencrypt/renewal-hooks/deploy/basalith` qui lance `/usr/local/bin/basalith cert reload`.

## Review Focus

1. **Certificat fourni renouvelé par certbot sans le crochet** : le fichier de l'utilisateur est neuf, la copie servie par PgBouncer expire. `doctor` et les alertes doivent le dire et donner `sudo basalith cert reload` et la ligne du crochet. Tests : tâche 10 `TestHealth_ProvidedCertRenewedButNotReloaded`, tâche 13 `TestDetect_CertUsesServedCopy`.
2. **Règle UFW de l'utilisateur identique à une règle de Basalith** (`allow 80/tcp` posée avant) : Basalith ne la double pas, ne la renomme pas, et `disable pare-feu` la laisse. Tests : tâche 6 `TestApplyUFW_KeepsUserIdenticalRule`, `TestRemoveUFW_OnlyCommented`.
3. **Erreur réseau qui recopie l'URL** : l'erreur de `net/http` contient l'URL, donc le jeton Telegram (dans le chemin) ou le webhook Discord. Elle ne doit jamais arriver dans un journal. Tests : tâche 12 `TestTelegram_ErrorHidesToken`, `TestDiscord_ErrorHidesWebhook`.
4. **Un Nginx installé après Basalith prend le port 80** alors que `certificat` est actif : le renouvellement échouera dans deux mois sans prévenir. `doctor` doit le signaler tout de suite, avec les deux sorties (libérer le port, ou désactiver `certificat`). Test : tâche 10 `TestHealth_Port80HeldByOtherProgram`.
5. **Problème intermittent** (un service qui redémarre une vérification sur deux) : ni rafale de « problème »/« résolu », ni silence. Test : tâche 13 `TestPlan_FlappingNoBurst`.

---

## Partie A — le socle

### Task 1 : modèle des modules et réglages qui font foi

**Files :**
- Create : `internal/modules/modules.go`, `internal/modules/view.go`, `internal/modules/modules_test.go`, `internal/config/settings.go`, `internal/config/settings_test.go`
- Modify : `internal/config/env.go` (`Config` embarque `Settings`, `Load` appelle `ParseSettings`) ; les littéraux `config.Config{PublicHost: …, PoolerPort: …}` des tests (`internal/install/renew_test.go`, `internal/install/health_test.go`, `internal/backup/*_test.go`, `internal/console/console_test.go`) deviennent `config.Config{Settings: config.Settings{…}}`

**Interfaces :**
- Produces (`internal/modules`, qui n'importe que `internal/system`) :
  - `type Name string` ; `const Certificat Name = "certificat"`, `PareFeu = "pare-feu"`, `Protection = "protection"`, `Sauvegardes = "sauvegardes"`, `Console = "console"`, `Alertes = "alertes"` ;
  - `func All() []Name` dans l'ordre ci-dessus ; `func Parse(s string) (Name, error)` ; `func (n Name) Key() string` (`PareFeu.Key() == "BASALITH_MODULE_PARE_FEU"`) ;
  - `type Set map[Name]bool` ; `func Defaults() Set` (tout `true` sauf `Alertes`) ; `func (s Set) On(n Name) bool` ; `func (s Set) Off() []Name` (ordre de `All`) ;
  - `type Info struct{ Name Name; Title, WhenOn, WhenOff, UserMustDo string }` ; `func Describe(n Name) Info`. Ces textes sont la seule source : `module list` (tâche 9), la TUI (tâche 14) et les détails d'étapes (tâche 6) les reprennent sans les réécrire. `WhenOn` :
    - `certificat` : « Let's Encrypt sur le port 80, renouvelé deux fois par jour » ;
    - `pare-feu` : « règles de Basalith : SSH, le pooler, Tailscale, et les ports de la liste » ;
    - `protection` : « fail2ban sur le pooler » ;
    - `sauvegardes` : « chaque nuit vers 3 h » ;
    - `console` : « interface web, en local ou sur Tailscale » ;
    - `alertes` : « Telegram ou Discord ».

    `UserMustDo` :
    - `certificat` : « obtiens et renouvelle toi-même le certificat du domaine de la base (par exemple certbot), et ajoute « basalith cert reload » à son renouvellement » ;
    - `pare-feu` : « ouvre toi-même le port du pooler et SSH dans ton pare-feu ou celui de ton hébergeur » ;
    - `sauvegardes` : « sauvegarde toi-même tes bases, si tu le veux » ;
    - `protection` et `console` : « rien » ;
  - `const ViewPath = "/etc/basalith/modules.json"` ; `type View struct{ Modules map[Name]bool; Expect map[Name]string; AlertChannels []string }` (JSON) ; `func WriteView(f system.Files, v View) error` (0644 root:root, atomique) ; `func ReadView(f system.Files) (View, error)`.
- Produces (`internal/config`) :
  - `type Settings struct{ PublicHost, ACMEEmail, AdminEmail string; Tailscale bool; PostgresPort, PoolerPort, ConsolePort int; Modules modules.Set; TLSCertFile, TLSKeyFile string; ExtraPorts []int }` ; `Config` l'embarque (`cfg.PoolerPort`, `cfg.PublicHost` restent valides) ;
  - les clés en constantes exportées (`KeyPostgresPort = "BASALITH_POSTGRES_PORT"`, etc., noms des Global Constraints) ;
  - `func DefaultSettings() Settings` (5432, 6432, 7400, `modules.Defaults()`) ;
  - `func ParseSettings(vals map[string]string) (Settings, error)` :
    - une clé absente prend la valeur par défaut ;
    - toutes les erreurs sont réunies, et chacune nomme sa clé ;
    - un message ne cite jamais une valeur brute qui ne se lit pas comme un port ; les ports, une fois validés, peuvent être cités (messages ci-dessous) ;
    - appelle `Validate` ;
  - `func (s Settings) Validate() error` ; `func (s Settings) Put(vals map[string]string)` (écrit toutes les clés de réglage, `ExtraPorts` triés et dédoublonnés) ; `func (s Settings) Digest() string` (SHA-256 hexadécimal de la sortie canonique de `Put`) ; `func (s Settings) View(alertChannels []string) modules.View`. `Expect[PareFeu]` est le seul texte de consigne du pare-feu, avec les ports réels : « ouvre toi-même le port du pooler (6432) et SSH (22) dans ton pare-feu ou celui de ton hébergeur ». `func (s Settings) Expect(n modules.Name, sshPorts []int) string` le calcule ; `View` l'appelle sans ports SSH (« et SSH »).

Règles de `Validate`, messages exacts :
- port hors limites : « BASALITH_CONSOLE_PORT doit être un entier entre 1 et 65535 » (forme actuelle) ;
- deux briques sur le même port (Postgres, pooler, console) : « BASALITH_CONSOLE_PORT et BASALITH_POOLER_PORT valent tous deux 6432 : chaque brique a besoin de son propre port » ;
- un des trois ports vaut 80 alors que `certificat` est actif : « BASALITH_CONSOLE_PORT vaut 80, que le module certificat utilise pour Let's Encrypt : choisis un autre port ou désactive le module certificat » ;
- pooler sur 443 : « le port du pooler ne peut pas être 443 (réservé) » ;
- clé `BASALITH_MODULE_*` inconnue : « module inconnu : BASALITH_MODULE_X (modules : certificat, pare-feu, protection, sauvegardes, console, alertes) » ; valeur autre que on/off : « BASALITH_MODULE_CERTIFICAT doit valoir on ou off » ;
- `certificat` désactivé sans les deux chemins : « le module certificat est désactivé : BASALITH_TLS_CERT_FILE et BASALITH_TLS_KEY_FILE doivent donner le certificat complet (chaîne comprise) et sa clé » ; chemin relatif : « BASALITH_TLS_CERT_FILE doit être un chemin absolu » ;
- port de la liste hors limites, ou égal au port de Postgres ou de la console : « BASALITH_FIREWALL_EXTRA_PORTS contient 5432, le port de Postgres : Postgres n'est jamais ouvert sur Internet » (même forme pour la console).

- [ ] **Step 1 : tests.**
  - `TestDefaults_AllOnExceptAlertes`, `TestParse_Unknown` (message ci-dessus), `TestKey_Hyphen` ;
  - `TestParseSettings_Defaults` : carte vide → 5432, 6432, 7400, `modules.Defaults()` ;
  - `TestParseSettings_RoundTrip` : `Put` puis `ParseSettings` rend la même valeur, `ExtraPorts` `"8080,443,443"` → `[]int{443, 8080}` ;
  - `TestParseSettings_UnknownModule`, `TestParseSettings_BadModuleValue`, `TestParseSettings_SamePort`, `TestParseSettings_Port80WithCertificat` (accepté quand `certificat` vaut off), `TestParseSettings_CertificatOffNeedsPaths`, `TestParseSettings_ExtraPortsRefusePostgresAndConsole` ;
  - `TestParseSettings_ErrorsNeverQuoteValues` : `BASALITH_POSTGRES_PORT="s3cr3t-x"` → le message ne contient pas `s3cr3t-x` ; `TestParseSettings_SamePort` vérifie au contraire que le message cite 6432 ;
  - `TestDescribe_Texts` : `WhenOn` et `UserMustDo` exacts pour les six modules ; `TestSettingsExpect_PareFeu` : pooler 7000, SSH 22 → « ouvre toi-même le port du pooler (7000) et SSH (22) dans ton pare-feu ou celui de ton hébergeur » ;
  - `TestLoad_InvalidSettingsRefused` : `config.Load` d'un fichier où console et pooler partagent 6432 rend une erreur qui nomme les deux clés ;
  - `TestDigest_ChangesWithModule` et `TestDigest_IgnoresSecrets` (changer `BASALITH_POSTGRES_PASSWORD` ne change pas l'empreinte) ;
  - `TestView_RoundTrip` ; `TestView_FileMode` (0644).
- [ ] **Step 2 :** `go test ./internal/modules ./internal/config`, qui doit échouer (paquet absent).
- [ ] **Step 3 :** implémenter, puis corriger les littéraux de tests cités.
- [ ] **Step 4 :** `go test ./internal/modules ./internal/config ./internal/install ./internal/backup ./internal/console`, qui doit passer.
- [ ] **Step 5 :** commit `feat(config): modules nommés et réglages validés dans basalith.conf`.

### Task 2 : `basalith.conf` fait foi pour l'installeur

**Files :**
- Modify : `internal/install/install.go` (`Inputs`, `normalize`, `Validate`, `prepare`, `readConf`, `loadConf`, `Saved`, `drive`, champ `AlertChannels`), `internal/install/state.go`, `internal/install/renew.go`, `internal/uninstall/uninstall.go` (`confirm`), `internal/cli/install.go` (`InstallService` gagne `Preview` ; drapeaux ; mode texte), `internal/tui/model.go` (`withSaved`, `validPort` ; l'interface `service` gagne `Preview`)
- Test : `internal/install/install_test.go`, `internal/install/state_test.go`, `internal/install/reconcile_test.go`, `internal/install/renew_test.go`, `internal/uninstall/uninstall_test.go`, `internal/cli/install_test.go`

**Interfaces :**
- Consumes : `config.Settings`, `ParseSettings`, `Put`, `Digest`, `View` (tâche 1).
- Produces :
  - `Inputs` gagne `PostgresPort, ConsolePort int`, `Without []modules.Name`, `CertFile, KeyFile string`, `ExtraPorts []int`. Zéro ou nil veut dire « non donné » : la valeur de `basalith.conf` (ou la valeur par défaut) est gardée. `PoolerPort` suit la même règle (plus de 6432 forcé par `normalize`) ;
  - `type SettingChange struct{ Key, Old, New string }` ; `type Preview struct{ Settings config.Settings; Changes []SettingChange; Warnings []string }` ;
  - `func (i *Installer) Preview(in Inputs) (Preview, error)`, en lecture seule. Elle fusionne `basalith.conf` et les options, valide, et rend les changements et les avertissements :
    - « Le port du pooler passe de 6432 à 7000 : les URL des apps changent (DATABASE_URL et DIRECT_URL). Recopie-les depuis la console une fois l'installation finie. » si l'étape 5 est faite ;
    - « Le port de Postgres passe de 5432 à 5433 : Postgres va redémarrer (quelques secondes de connexions refusées). » si l'étape 4 est faite ;
  - `State` : `SettingsDigest string json:"settingsDigest,omitempty"` ; `Inputs *StateInputs json:"inputs,omitempty"` n'est plus que lu, pour la migration, et `Save` ne l'écrit plus ;
  - `run.reapply bool` : une étape **déjà faite** se refait comme dans `Reconcile` (certificat valable gardé, aucun compte créé, unités redémarrées), mais l'état est écrit comme dans `Run`. `reapply` ne touche jamais une étape pas encore faite : l'étape 8 non faite crée le compte, comme dans `Run` ;
  - `Installer.AlertChannels func() ([]string, error)`, nil-sûr (nil ou erreur : aucun canal). `prepare` et `ApplyModule` (tâche 9) passent son résultat à `Settings.View`. Il est branché sur `alertes.LoadChannels` à la tâche 13 ;
  - `Preview` et la vérification de l'empreinte lisent les mêmes réglages fusionnés que `prepare` : `func (i *Installer) settings(in Inputs) (config.Settings, error)`, en lecture seule. `Checks` (tâche 4) s'en sert aussi.

Déroulé de `prepare` :
1. Lecture de `basalith.conf`.
2. Migration : les clés absentes parmi `BASALITH_PUBLIC_HOST`, `BASALITH_ACME_EMAIL`, `BASALITH_ADMIN_EMAIL`, `BASALITH_POOLER_PORT`, `BASALITH_CONSOLE_TAILSCALE` sont reprises de `st.Inputs`.
3. Fusion avec les options, puis `ParseSettings`. Un échec rend `StepError{Cause: "basalith.conf est invalide : <message>.", Fix: "Corrige /etc/basalith/basalith.conf, puis relance « sudo basalith install »."}`, avant toute écriture et toute commande.
4. Écriture de `basalith.conf` (`Put` et clés dérivées), de `modules.json` (`Settings.View(AlertChannels())`) et de l'état sans `inputs`. Quand aucune étape n'est faite (`DoneCount() == 0`), `SettingsDigest` est écrit ici : une installation neuve interrompue garde ainsi l'empreinte des réglages avec lesquels elle a commencé.

Dans `drive`, une étape faite est sautée seulement si `st.SettingsDigest == settings.Digest()`. Sinon `r.reapply = true`, et seules les étapes déjà faites se refont comme dans `Reconcile`. Après la dernière étape réussie (`Run` comme `Reconcile`), `SettingsDigest` est écrit. `prepare` ne refuse plus un port du pooler différent de l'installation commencée : c'est un changement. Un domaine différent reste refusé, en comparant à `BASALITH_PUBLIC_HOST` de `basalith.conf` (et non plus à `st.Inputs.Domain`), avec le message d'aujourd'hui (`install.go:487`). `RenewCert` prend l'e-mail dans `d.Config.ACMEEmail`. `uninstall.confirm` prend le domaine dans `BASALITH_PUBLIC_HOST`.

Drapeaux de `install` (Global Constraints) : `--sans` est un `StringSlice` répétable, chaque valeur passe par `modules.Parse` ; `--ports-ouverts` est une liste d'entiers séparés par des virgules ; `--pooler-port` vaut 0 par défaut, et son aide dit « 6432 par défaut ». En mode texte, la commande affiche `Preview` avant les vérifications : une ligne `Réglage changé : BASALITH_POOLER_PORT 6432 → 7000`, puis chaque avertissement.

- [ ] **Step 1 : tests.**
  - `TestRun_WritesSettingsToConf` : après `Run(Inputs{…, PoolerPort: 7000})`, `basalith.conf` contient `BASALITH_POOLER_PORT="7000"`, `BASALITH_POSTGRES_PORT="5432"`, `BASALITH_CONSOLE_PORT="7400"`, les cinq modules à `"on"` et `BASALITH_MODULE_ALERTES="off"`, `BASALITH_ACME_EMAIL` ; `install-state.json` ne contient ni `inputs` ni `poolerPort` ;
  - `TestRun_HandEditKeptWithoutFlag` : `basalith.conf` écrit à la main avec 7000, `Run` sans port → le pooler reçoit 7000 ;
  - `TestPreview_FlagOverridesConfAndSaysSo` : fichier à 7000, option 7100, étape 5 faite → `Changes == []SettingChange{{"BASALITH_POOLER_PORT", "7000", "7100"}}`, un avertissement contient « les URL des apps changent » ;
  - `TestRun_InvalidConfChangesNothing` : `BASALITH_CONSOLE_PORT="6432"` → `*StepError` dont la cause nomme les deux clés ; aucun appel `docker`, `nft`, `ufw` ni `systemctl enable` ; `basalith.conf` identique octet pour octet ;
  - `TestPrepare_MigratesStateInputs` : un état ancien (domaine, e-mail, port 7000) et un fichier sans les nouvelles clés → le fichier les reçoit, l'état réécrit n'a plus `inputs` ;
  - `TestRun_UnchangedSettingsSkipsDoneSteps` : un second `Run` identique → huit « déjà fait », aucun `docker run` ;
  - `TestRun_HandEditRedoesDoneSteps` : pooler passé à 7000 à la main → les étapes se refont, `basalith-console.service` est redémarré, `createAdmin` n'est pas appelé, `BASALITH_POOLER_ADMIN_DSN` contient `127.0.0.1:7000`, l'empreinte de l'état est mise à jour (la variante de la console est à la tâche 3) ;
  - `TestRun_ResumeKeepsDoneSteps` : une installation neuve arrêtée après l'étape 3, relancée sans changement → trois « déjà fait », puis les étapes 4 à 8, et `createAdmin` est appelé une fois ;
  - `TestPrepare_OtherDomainRefused` : `BASALITH_PUBLIC_HOST="db.exemple.com"`, `--domain autre.exemple.com` → `StepError` « L'installation commencée est pour db.exemple.com. » ;
  - `TestReconcile_ReadsConfNotState` ; `TestRenewCert_EmailFromConf` ; `TestUninstall_ConfirmDomainFromConf` ;
  - cli : `TestInstall_SansFlag` (`--sans certificat --sans pare-feu` → `Without == []modules.Name{"certificat", "pare-feu"}`), `TestInstall_SansUnknownModule` (code 1, « module inconnu »), `TestInstall_PrintsSettingChanges`.
- [ ] **Step 2 :** `go test ./internal/install ./internal/uninstall ./internal/cli ./internal/tui`, qui doit échouer.
- [ ] **Step 3 :** implémenter. `Saved` rend les choix lus dans `basalith.conf` et `DoneCount`. Les tests existants qui attendaient le refus d'un autre port du pooler sont réécrits en tests de changement.
- [ ] **Step 4 :** même commande, qui doit passer.
- [ ] **Step 5 :** commit `feat(install): basalith.conf fait foi, l'état ne garde que l'avancement`.

### Task 3 : ports de Postgres, du pooler et de la console réglables

**Files :**
- Modify : `internal/pgsetup/tune.go`, `internal/pgsetup/container.go`, `internal/poolersetup/config.go`, `internal/engine/pooler.go`, `internal/install/install.go` (`localDSN`, clés dérivées, `summary`, `consolePort` retiré), `internal/install/steps.go` (étapes 4, 5, 8), `internal/install/checks.go` (ports lus dans les réglages, plus de `5432` ni de `consolePort`), `internal/install/health.go` (`portPostgres`, `portConsole`), `internal/config/env.go` (les défauts de `BASALITH_BACKEND_PORT` et `BASALITH_CONSOLE_LISTEN` viennent de `DefaultSettings()`), `internal/firewall/rules.go`, `internal/cli/install.go` (ligne Tailscale), `internal/testenv/stack.go`
- Test : `internal/pgsetup/*_test.go`, `internal/poolersetup/config_test.go`, `internal/engine/pooler_test.go`, `internal/install/install_test.go`, `internal/install/checks_test.go`, `internal/install/health_test.go`, `internal/firewall/rules_test.go`, `internal/config/env_test.go`

**Interfaces :**
- Produces :
  - `pgsetup.Tuning.Port int` (`Tune` le met à 5432) ; `Conf()` écrit `port = <Port>` ;
  - `func pgsetup.RunArgs(confPath, dataDir, envFile string, shmMB, port int) []string`, qui ajoute `"--env", "PGPORT=<port>"` (décision 3) ;
  - `Ensure` recrée le conteneur (une fois, `Result.Recreated`) si son `PGPORT` (`docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}'`) diffère de `t.Port` ;
  - `poolersetup.Config.BackendPort int` (`DefaultConfig` met 5432) ; `Ini()` écrit `* = host=127.0.0.1 port=<BackendPort>` ;
  - `func (p *PgBouncerPooler) Repoint(ctx context.Context) (int, error)` : réécrit chaque ligne d'alias de `projects.ini` dont l'hôte ou le port diffère de ceux du pooler, recharge PgBouncer et rend le nombre de lignes réécrites ; 0 sans aucune écriture ni rechargement ;
  - hook d'installeur `repoint func(ctx context.Context, cfg config.Config) (int, error)`, appelé à l'étape 5 après `poolersetup.Ensure` ;
  - `firewall.Spec` gagne `PostgresPort, ConsolePort int` (JSON `postgres_port`, `console_port`, `omitempty` ; 0 vaut 5432 et 7400) ; les constantes `portPostgres` et `portConsole` disparaissent de `rules.go` et de `health.go`.

- [ ] **Step 1 : tests.**
  - `TestTuningConf_Port` : `Tuning{Port: 5433}.Conf()` contient `"port = 5433\n"` ;
  - `TestRunArgs_PGPORT` ;
  - `TestEnsure_PortChangeRecreatesOnce` : conteneur avec `PGPORT=5432`, `t.Port = 5433` → un seul `docker rm` et un seul `docker run`, même montage `/var/lib/basalith/postgres`, `Recreated == true` ;
  - `TestIni_BackendPort` ;
  - `TestRepoint_RewritesAliases` (intégration, `testenv.StartStack`) : un alias écrit avec `port=5432`, puis `Repoint` avec un port 5433 → la ligne contient `port=5433` et `SHOW DATABASES` liste l'alias sur 5433 ; un second appel rend 0 ;
  - `TestRun_PostgresPort5433` : `BASALITH_ADMIN_DSN` contient `127.0.0.1:5433`, `BASALITH_BACKEND_PORT="5433"`, `docker run` porte `PGPORT=5433` ;
  - `TestRun_ConsolePort7500` : `Summary.SSHCommand` contient `-L 7500:127.0.0.1:7500`, `ConsoleURL == "http://localhost:7500"`, le détail de l'étape 8 dit `127.0.0.1:7500` ;
  - `TestRun_HandEditConsolePortRedoesSteps` (venu de la tâche 2) : installation finie, console passée à 7500 à la main → les étapes se refont, `basalith-console.service` est redémarré, `createAdmin` n'est pas appelé, `BASALITH_CONSOLE_LISTEN` vaut `127.0.0.1:7500` ;
  - `TestChecks_ConfiguredPorts` : avec `BASALITH_POSTGRES_PORT="5433"` et `BASALITH_CONSOLE_PORT="7500"`, `Dedicated` reçoit 80, 5433, 6432 et 7500 ;
  - `TestLoad_DefaultsFromSettings` : un fichier sans `BASALITH_BACKEND_PORT` ni `BASALITH_CONSOLE_LISTEN` donne 5432 et `127.0.0.1:7400`, valeurs de `DefaultSettings()` ;
  - `TestHealth_SocketsUseConfiguredPorts` : avec `PostgresPort: 5433`, une écoute `0.0.0.0:5433` est un échec « Postgres écoute sur … » ;
  - `TestSpecValidate_PoolerOnConfiguredPostgresPort`.
- [ ] **Step 2 :** lancer ces tests, qui doivent échouer.
- [ ] **Step 3 :** implémenter.
- [ ] **Step 4 : vérification.**
  - `go test ./internal/pgsetup ./internal/poolersetup ./internal/engine ./internal/install ./internal/firewall ./internal/config`, qui doit passer ;
  - `grep -rnE '\b(5432|7400)\b' internal cmd --include='*.go' | grep -v _test.go` ne doit plus montrer que les valeurs par défaut (`config/settings.go`, `pgsetup.Tune`, `poolersetup.DefaultConfig`), des commentaires et `testenv` ; en particulier plus rien dans `install/checks.go` ni dans `config/env.go`.
- [ ] **Step 5 :** commit `feat(install): ports de Postgres, du pooler et de la console lus dans la configuration`.

## Partie B — les modules

### Task 4 : vérifications de l'installeur selon les modules

**Files :**
- Modify : `internal/hostcheck/conflicts.go` (`Dedicated` → `Conflicts`), `internal/hostcheck/net.go` (`socket` garde l'adresse), `internal/hostcheck/os.go` (texte de Docker absent), `internal/install/checks.go` (`Checks`, `Exposed`, `ExposedQuestion`), `internal/cli/install.go` (`InstallService` gagne `Exposed` ; question en mode texte), `internal/tui/prepare.go` (`checkTitles`), `internal/tui/model.go` (l'interface `service` gagne `Exposed`)
- Test : `internal/hostcheck/hostcheck_test.go`, `internal/install/checks_test.go`, `internal/cli/install_test.go`

**Interfaces :**
- Produces :
  - `type PortUse struct{ Port int; What, Owner string }`. `What` vaut « Postgres », « le pooler », « la console » ou « Let's Encrypt (module certificat) » ; `Owner` est le processus de Basalith attendu à la reprise : `postgres`, `pgbouncer`, `basalith`, ou vide ;
  - `func (h Host) Conflicts(ctx context.Context, ports []PortUse, resumed bool) Result` (ID `conflicts`, titre « Ports et Postgres ») : un port voulu occupé est un conflit, sauf à la reprise par son `Owner` ; un Postgres installé et l'uid 999 tenu bloquent comme aujourd'hui ; les conteneurs Docker ne sont plus listés ;
  - `type Exposed struct{ Port int; Program string }` ; `func (h Host) Exposed(ctx context.Context, known []int) ([]Exposed, error)` : ports en écoute publique (joker ou adresse publique) hors de `known`, triés ;
  - `func (i *Installer) Exposed(ctx context.Context, in Inputs) ([]hostcheck.Exposed, error)`, en lecture seule, sur les réglages fusionnés (`i.settings(in)`, tâche 2). `known` vaut les ports SSH, le pooler, 80 si `certificat` est actif, et la liste `ExtraPorts`. C'est la seule entrée vers `Host.Exposed` pour le mode texte, la TUI (tâche 14) et `PlanModule` (tâche 9) ;
  - `func ExposedQuestion(e hostcheck.Exposed) string` rend « nginx écoute sur 443 : ce port sera fermé. L'ajouter à la liste ? ». C'est le seul endroit où ce texte est écrit : le mode texte, `module enable` et la TUI y ajoutent seulement « [O/n] » ou « (O/n) » ;
  - mode texte d'`install` : si `pare-feu` est actif et que les vérifications ont réussi, une question par port d'`Exposed` (Entrée vaut oui). Les réponses vont dans `Inputs.ExtraPorts`. Avec `--yes`, les ports sont ajoutés et la commande le dit (décision 5) ;
  - `Checks` lit les réglages fusionnés (`i.settings(in)`), jamais des constantes, et garde 6 résultats. Le n° 2 est `Conflicts`, avec : Postgres et le pooler toujours, la console si `console` est actif, 80 si `certificat` est actif. Le n° 5 est le test Let's Encrypt si `certificat` est actif, sinon `certfile.Check` (tâche 5), avec l'ID `provided-cert` et le titre « Certificat fourni ». Tant que la tâche 5 n'est pas faite, ce résultat reste « en attente » ;
  - Docker absent : détail « Docker n'est pas installé : je vais l'installer ».

- [ ] **Step 1 : tests.**
  - `TestConflicts_ForeignContainersIgnored` : `docker ps -a` liste `autre-app` → OK, et `docker ps` n'est même pas appelé ;
  - `TestConflicts_OnlyWantedPorts` : nginx sur 80 et 443, ports voulus 5432/6432/7400 → OK ; avec 80 voulu → échec « nginx écoute sur 80 » ;
  - `TestConflicts_ResumedOwnPortsOK` : `postgres` sur 5432, reprise → OK ; `nginx` sur 5432, reprise → échec ;
  - `TestConflicts_ExistingPostgresStillBlocks` (reprend `TestDedicated_ExistingPostgres`) ; les autres `TestDedicated_*` sont renommés et gardés ;
  - `TestExposed_PublicOnly` : `127.0.0.1:631` ignoré, `*:443 nginx` rendu ;
  - `TestChecks_CertificatOffSkipsPort80` : `reachable` n'est pas appelé, le résultat n° 5 a l'ID `provided-cert` ;
  - `TestChecks_ConsoleOffPortFree` : la console désactivée, nginx sur 7400 → pas de conflit ;
  - `TestDocker_AbsentAnnounced` ;
  - `TestInstallerExposed_KnownPorts` : nginx sur `*:443`, sshd sur 22, `certificat` actif → seul 443 est rendu ; avec `ExtraPorts: []int{443}` → rien ;
  - `TestExposedQuestion` : texte exact ;
  - cli : `TestInstall_ExposedPortAsked` (`o` → `ExtraPorts` contient 443) ; `TestInstall_YesAddsExposedAndSays`.
- [ ] **Step 2 :** `go test ./internal/hostcheck ./internal/install ./internal/cli`, qui doit échouer.
- [ ] **Step 3 :** implémenter.
- [ ] **Step 4 :** `go test ./internal/hostcheck ./internal/install ./internal/cli ./internal/tui`, qui doit passer (les fichiers `.golden` qui affichent « Serveur dédié » sont régénérés par `go test ./internal/tui -update`, puis relus à l'œil).
- [ ] **Step 5 :** commit `feat(hostcheck): vérifications d'après les modules, conteneurs étrangers acceptés`.

### Task 5 : module `certificat`

**Files :**
- Create : `internal/certfile/certfile.go`, `internal/certfile/certfile_test.go`, `internal/install/reload.go`, `internal/install/reload_test.go`
- Modify : `internal/units/units.go` (`RemoveUnits`), `internal/install/install.go` (`hooks.reload`, `Summary.ProvidedCert`), `internal/install/steps.go` (étape 3, `currentCert`, `toStepError` traite `*certfile.Error`), `internal/install/checks.go` (résultat n° 5), `internal/install/renew.go`, `internal/cli/cert.go`, `cmd/basalith/health.go` (`certService`), `internal/poolersetup/integration_test.go`

**Interfaces :**
- Produces :
  - `type certfile.Error struct{ Cause, Fix string }` ; `type certfile.Info struct{ NotAfter time.Time; CertPEM, KeyPEM []byte }` ;
  - `func certfile.Check(f system.Files, certPath, keyPath, domain string, now time.Time) (Info, error)`. Elle vérifie les quatre points du § 4 dans l'ordre et suit les liens symboliques (les dossiers `live` de certbot en sont faits). Aucun message ne cite le contenu de la clé. Messages :
    1. « Le certificat fourni (<chemin>) est illisible : <raison>. » → « Vérifie le chemin et les droits (sudo ls -l <chemin>), puis relance. » (de même pour la clé) ;
    2. « Le certificat fourni a expiré le <date>. » ou « Le certificat fourni ne sera valable qu'à partir du <date>. » → « Renouvelle-le (par exemple « sudo certbot renew »), puis relance. » ;
    3. « Le certificat fourni ne couvre pas <domaine> (il couvre : <noms>). » → « Demande un certificat pour <domaine> (par exemple « sudo certbot certonly --nginx -d <domaine> »), puis relance. » ;
    4. « La clé <chemin> ne correspond pas au certificat <chemin>. » → « Donne la clé de ce certificat (privkey.pem du même dossier), puis relance. » ;
  - marqueur d'origine de la copie servie : `const CertSourcePath = "/etc/basalith/tls/source"` (0644 root), qui vaut `acme` ou `fourni`. Il est écrit à chaque copie, juste après `acme.Install` ;
  - étape 3, `certificat` actif : comme aujourd'hui, plus l'écriture et l'activation de `basalith-cert-renew.timer`, qui quittent l'étape 8. `currentCert` ne garde la copie que si `CertSourcePath` vaut `acme` ; un marqueur absent (installation d'avant ce plan) compte comme `acme`. Une copie `fourni` est donc remplacée par un certificat Let's Encrypt ;
  - étape 3, `certificat` désactivé :
    - `certfile.Check`, puis `acme.Install` dans `poolersetup.TLSDir` si les octets diffèrent de la copie ;
    - rechargement de PgBouncer (`hooks.reload`, qui vaut `poolersetup.Reload`) si son conteneur tourne déjà ;
    - retrait de `basalith-cert-renew.service` et `.timer` (`units.RemoveUnits`, ci-dessous) ;
    - détail « certificat fourni (<chemin>), valable jusqu'au <date> » ;
  - `func units.RemoveUnits(ctx context.Context, r system.Runner, f system.Files, names ...string) error`, qui a le comportement de l'actuel `Remove` pour les seules unités nommées (`disable --now`, suppression, `daemon-reload`, `reset-failed`) ; `Remove` devient `RemoveUnits(ctx, r, f, Names()...)` (les tâches 6 et 8 s'en servent) ;
  - `type ReloadResult struct{ Changed bool; NotAfter time.Time }` ; `func ReloadCert(ctx context.Context, d RenewDeps) (ReloadResult, error)` :
    - module actif → `StepError` « Le module certificat est actif : Basalith gère lui-même le certificat. » / « Pour le renouveler : sudo basalith cert renew --force. » ;
    - sinon `Check`, copie, puis rechargement. Un point en échec garde l'ancienne copie, rend une `StepError` et écrit une ligne horodatée `cert reload : refusé : <cause>` dans `d.Log`. Une copie identique donne `Changed == false`, sans rechargement ;
  - `RenewCert` refuse quand le module est désactivé : « Le module certificat est désactivé : ton certificat est géré hors de Basalith. » / « Après son renouvellement, lance « sudo basalith cert reload ». » ;
  - `const DeployHookLine = "certbot renew --deploy-hook \"basalith cert reload\""`, `const DeployHookScript = "/etc/letsencrypt/renewal-hooks/deploy/basalith"` ; un message de fin de l'installeur les affiche quand le module est désactivé (`Summary.ProvidedCert bool`) ;
  - `CertService` gagne `Reload(ctx context.Context) (install.ReloadResult, error)` ; commande `basalith cert reload` (root, code 1 sur échec, message `✗ cause` puis `→ action`, comme `renew`).

- [ ] **Step 1 : tests.**
  - certfile : `TestCheck_OK`, `TestCheck_Unreadable`, `TestCheck_Expired`, `TestCheck_NotYetValid`, `TestCheck_WrongDomain`, `TestCheck_KeyMismatch`, `TestCheck_FollowsSymlink` (`live/` → `archive/`), `TestCheck_NeverQuotesKey` (aucune erreur ne contient « PRIVATE KEY ») ;
  - `TestStepCert_ProvidedCopiesAndRemovesTimer` : `privkey.pem` puis `fullchain.pem` écrits dans `/etc/basalith/tls`, `disable --now basalith-cert-renew.timer`, `obtain` jamais appelé ;
  - `TestStepCert_ProvidedInvalidStops` : `StepError` de `certfile`, la copie reste intacte ;
  - `TestStepCert_LetsEncryptEnablesTimer` : `enable --now basalith-cert-renew.timer` vient de l'étape 3 ;
  - `TestStepCert_LetsEncryptReplacesProvidedCopy` : copie valable 80 jours, marqueur `fourni`, module actif → `obtain` appelé une fois, marqueur `acme` ; même copie avec le marqueur `acme` → `obtain` jamais appelé ;
  - `TestReloadCert_RefusesWhenModuleOn` ; `TestReloadCert_InvalidKeepsOld` (copie inchangée, ligne dans le journal, code d'erreur) ; `TestReloadCert_CopiesThenReloads` (ordre : clé, certificat, `reload`) ; `TestReloadCert_UnchangedNoReload` ; `TestRenewCert_RefusesWhenModuleOff` ;
  - `TestReload_ProvidedCertNoDisconnect` (intégration, `testenv.StartStackWith(Options{TLSDir})`) : une connexion TLS ouverte fait `SELECT 1` toutes les 50 ms pendant que les fichiers sont remplacés par un autre certificat et que `poolersetup.Reload` est appelé ; zéro erreur sur cette connexion ; une nouvelle connexion voit le numéro de série du nouveau certificat ;
  - `TestRemoveUnits_Named` : seules les unités nommées sont arrêtées et supprimées ;
  - cli : `TestCertReload_PrintsResult`, `TestCertReload_RequiresRoot`.
- [ ] **Step 2 :** `go test ./internal/certfile ./internal/units ./internal/install ./internal/poolersetup ./internal/cli`, qui doit échouer.
- [ ] **Step 3 :** implémenter.
- [ ] **Step 4 :** même commande, qui doit passer.
- [ ] **Step 5 :** commit `feat(cert): certificat fourni vérifié, recopié et rechargé sans coupure`.

### Task 6 : module `pare-feu`

**Files :**
- Modify : `internal/firewall/rules.go`, `internal/firewall/apply.go`, `internal/install/steps.go` (étape 2)
- Test : `internal/firewall/rules_test.go`, `internal/firewall/apply_test.go`, `internal/firewall/testdata/*`, `internal/install/install_test.go`

**Interfaces :**
- Produces :
  - `Spec` gagne `ExtraPorts []int json:"extra_ports,omitempty"` et `CloseHTTP bool json:"close_http,omitempty"`. Le zéro garde 80 ouvert : un `firewall.json` ancien relu par `Boot` ne ferme pas 80 ;
  - `Validate` refuse un port de la liste hors limites, ou égal au port de Postgres ou de la console ;
  - `Nft()` écrit une seule ligne `tcp dport { … } accept` : le pooler, 80 sauf `CloseHTTP`, la liste ; triée, sans doublon ;
  - `const UFWComment = "basalith"` ;
  - avec UFW, `Apply` remet en conformité, à partir d'une lecture de `ufw status numbered` (locale C) :
    - les règles voulues sont `80/tcp` (sauf `CloseHTTP`), `<pooler>/tcp` et chaque port de la liste en `/tcp` ;
    - une règle voulue déjà commentée `basalith` est gardée ;
    - une règle identique sans ce commentaire appartient à l'utilisateur : rien n'est ajouté (décision 7) ;
    - sinon : `ufw allow <règle> comment basalith` ;
    - une règle commentée `basalith` qui n'est plus voulue est supprimée par `ufw --force delete <n>`, par numéro décroissant, lignes `(v6)` comprises ;
  - `Remove` (mode UFW) supprime seulement les règles commentées `basalith`, par numéro décroissant, et les rend dans `Removed.UFWRules`. `poolerPortFromConfig` disparaît ;
  - étape 2, `pare-feu` actif : `Spec` construite depuis les réglages, avec `CloseHTTP = !Modules.On(Certificat)`. Le détail liste les ports ouverts ;
  - étape 2, `pare-feu` désactivé : binaire installé, puis `firewall.Remove` et `units.RemoveUnits(ctx, r, f, "basalith-firewall.service")` (tâche 5). Détail : « désactivé : » suivi de `Settings.Expect(modules.PareFeu, sshPorts)` (tâche 1), soit « désactivé : ouvre toi-même le port du pooler (6432) et SSH (22) dans ton pare-feu ou celui de ton hébergeur ». Le texte n'est pas réécrit ici.

- [ ] **Step 1 : tests.**
  - `TestNft_ExtraPortsAndNoHTTP` (fichier `testdata/extra-no-http.nft`), `TestSpecValidate_ExtraPortPostgresRefused`, `TestBoot_OldSpecKeepsHTTP` ;
  - `TestApplyUFW_AddsCommented` : appel exact `ufw allow 6432/tcp comment basalith` ;
  - `TestApplyUFW_KeepsUserIdenticalRule` : `[ 1] 80/tcp ALLOW IN Anywhere`, sans commentaire → aucun appel `ufw allow 80/tcp…` ;
  - `TestApplyUFW_RemovesStaleBasalithRule` : `6432/tcp … # basalith` alors que le pooler est passé à 7000 → `ufw --force delete` sur ses numéros, du plus grand au plus petit ;
  - `TestRemoveUFW_OnlyCommented` : la règle `80/tcp` de l'utilisateur n'est jamais citée ; les deux règles `basalith` (IPv4 et `(v6)`) sont supprimées dans l'ordre décroissant ;
  - `TestStepFirewall_Disabled` : aucun `nft -f`, `Remove` est appelé, le détail est celui du dessus ;
  - `TestStepFirewall_CertificatOffClosesHTTP`.
- [ ] **Step 2 :** `go test ./internal/firewall ./internal/install`, qui doit échouer.
- [ ] **Step 3 :** implémenter.
- [ ] **Step 4 :** même commande, qui doit passer.
- [ ] **Step 5 :** commit `feat(firewall): ports en plus, port 80 selon le certificat, règles UFW marquées basalith`.

### Task 7 : collecte des mesures dans le cœur

**Files :**
- Create : `internal/console/collect.go`, `internal/cli/collect.go`, `internal/units/testdata/basalith-collector.service`
- Modify : `internal/console/run.go`, `internal/units/units.go`, `internal/install/steps.go` (étapes 5, 7, 8), `internal/tui/progress.go` (`pendingLabels`, `shortLabels`, `donePrefixes`), `internal/cli/root.go`, `cmd/basalith/main.go`

**Interfaces :**
- Produces :
  - `func console.RunCollector(ctx context.Context, cfg config.Config, log *slog.Logger) error`. Elle ouvre le moteur, le magasin et le pool `basalith` comme `startCollector` aujourd'hui, et tourne jusqu'à l'annulation ;
  - `console.Run` ne lance plus de collecteur. Il garde `status.NewService` grâce à une fonction `openStatus(ctx context.Context, cfg config.Config, st *store.Store) (*status.Service, func(), error)` ;
  - commande cachée `basalith collect` ; `Deps.Collect func(ctx context.Context) error` ;
  - `units.CollectorService = "basalith-collector.service"` et `func units.CollectorUnit() []byte`, sur le modèle de `ConsoleUnit` :
    - `User=basalith`, `ExecStart=/usr/local/bin/basalith collect` ;
    - `ReadWritePaths=/var/lib/basalith/logs` ;
    - `StartLimitIntervalSec=300`, `StartLimitBurst=5`, `Restart=on-failure`, `RestartSec=5` ;
    - aucune écoute ;
  - `Names()` inclut `CollectorService` ;
  - l'étape 5 (titre « Pooler et recopie de son journal ») écrit et active `basalith-pooler-log.service` ; l'étape 7 (titre « Sauvegardes et surveillance ») écrit et active `basalith-collector.service` et `basalith-log-trim.timer` ;
  - en remise en conformité, ces unités sont redémarrées comme la console aujourd'hui ;
  - `upgrade.rollbackUnits` ne change pas. Il ne sert qu'avec un ancien binaire sans `upgrade apply`, qui n'a pas non plus `collect` : y ajouter le collecteur le ferait redémarrer en boucle. Le retrait des unités nouvelles au retour arrière est fait à la tâche 11 (`ForgetUnits`).

- [ ] **Step 1 : tests.**
  - `TestCollectorUnit` (fichier attendu dans `testdata`) ; `TestCollectorUnit_NotRoot` (`User=basalith`, aucun `CAP_`) ;
  - `TestRun_CoreUnitsOrder` : `enable --now basalith-pooler-log.service` arrive pendant l'étape 5, `enable --now basalith-collector.service basalith-log-trim.timer` pendant l'étape 7 ;
  - `TestReconcile_RestartsCollector` (complète `TestReconcile_RestartsConsoleAndPoolerLog`) ;
  - `TestStepTitles` : titres exacts des étapes 5 et 7.
- [ ] **Step 2 :** `go test ./internal/units ./internal/install ./internal/console ./internal/cli`, qui doit échouer.
- [ ] **Step 3 :** implémenter, en mettant à jour `pendingLabels`, `shortLabels` et `donePrefixes` de `internal/tui/progress.go` pour les étapes 5 et 7.
- [ ] **Step 4 :** même commande et `go test ./internal/tui`, qui doivent passer.
- [ ] **Step 5 :** commit `feat(status): collecte des mesures dans un service du cœur, hors de la console`.

### Task 8 : modules `protection`, `sauvegardes` et `console`

**Files :**
- Modify : `internal/units/units.go`, `internal/install/steps.go` (étapes 6, 7, 8), `internal/install/install.go` (mot de passe seulement si la console est active), `internal/cli/install.go` (lecture du mot de passe), `internal/api/api.go`, `internal/api/server.go`, `internal/console/run.go`, `web/src/api-types.ts`, `web/src/layout/Shell.tsx` (bandeau), `web/src/pages/Projects.tsx` (cartes)
- Test : `internal/units/units_test.go`, `internal/install/install_test.go`, `internal/api/*_test.go`, `web/src/layout/Shell.test.tsx`, `web/src/pages/Projects.test.tsx`

**Interfaces :**
- Consumes : `modules.Set` (tâche 1).
- Produces :
  - `func units.WriteUnits(f system.Files, set modules.Set) error` : les unités du cœur toujours, celles d'un module seulement s'il est actif ;
  - `func units.ModuleUnits(n modules.Name) []string` :
    - `Certificat` → `CertRenewService`, `CertRenewTimer` ;
    - `Sauvegardes` → `BackupService`, `BackupTimer` ;
    - `Console` → `ConsoleService` ;
    - `PareFeu` → `basalith-firewall.service` ;
    - `Alertes` → `AlertesService`, `AlertesTimer` ;
  - `units.AlertesService = "basalith-alertes.service"` et `units.AlertesTimer = "basalith-alertes.timer"` sont déclarés ici, et `Names()` les inclut. `units.Remove` (désinstallation) et `ForgetUnits` (tâche 11) les couvrent donc déjà. Leur contenu (`AlertesUnits`) et leur écriture viennent à la tâche 13 : d'ici là, aucun fichier n'existe et `Remove` les ignore ;
  - étape 6 désactivée : `guard.Remove` (le paquet fail2ban reste) ; détail « désactivée » ;
  - étape 7 sans `sauvegardes` : `RemoveUnits(BackupService, BackupTimer)`, sans jamais toucher `/var/lib/basalith/backups`. Détail : « sauvegardes désactivées (celles déjà faites restent dans /var/lib/basalith/backups) · mesures collectées » ;
  - étape 8 sans `console` : `RemoveUnits(ConsoleService)`, aucun compte créé ; détail « désactivée : tout passe par la ligne de commande » ;
  - `prepare` n'exige le mot de passe administrateur (12 caractères) que si la console est active et que l'étape 8 n'est pas faite. Le mode texte ne lit le mot de passe que dans ce cas (`Preview.Settings`) ;
  - `api.Deps.BackupsEnabled bool` ; `serverBody.BackupsEnabled bool json:"backupsEnabled"` ; `console.Run` passe `cfg.Modules.On(modules.Sauvegardes)` ;
  - web : `ServerInfo.backupsEnabled: boolean`. Si la valeur est fausse, la mise en page commune de la console (toutes les pages après connexion) affiche en tête un bandeau `role="status"` : « Sauvegardes désactivées : Basalith ne sauvegarde pas tes bases. Pour les réactiver : sudo basalith module enable sauvegardes ». La « dernière sauvegarde » de chaque carte dit « désactivées ».

- [ ] **Step 1 : tests.**
  - `TestWriteUnits_OnlyActiveModules` : sans console ni sauvegardes, ni `basalith-console.service` ni `basalith-backup.*` dans `/etc/systemd/system` ; `basalith-collector.service` présent ;
  - `TestStepGuard_DisabledRemovesJail` ;
  - `TestStepBackups_DisabledKeepsFiles` : aucun appel `rm` et aucune suppression sous `/var/lib/basalith/backups` (un fichier témoin reste) ;
  - `TestStepConsole_DisabledNoAdmin` ;
  - `TestRun_ConsoleOffNoPasswordNeeded` : `AdminPassword` vide accepté ; `TestRun_ConsoleOnPasswordStillRequired` ;
  - `TestServer_BackupsEnabled` (`"backupsEnabled":false`) ;
  - `TestNames_IncludesAlertesUnits` ; `TestModuleUnits_Alertes` ;
  - vitest : `Shell shows backups disabled banner` (sur la page des projets et sur celle de l'état du serveur), `project card says désactivées`.
- [ ] **Step 2 :** `go test ./internal/units ./internal/install ./internal/api ./internal/cli` et `cd web && npx vitest run`, qui doivent échouer.
- [ ] **Step 3 :** implémenter.
- [ ] **Step 4 :** `go test ./internal/units ./internal/install ./internal/api ./internal/cli ./internal/console` et `cd web && npx vitest run && npx tsc -b && npm run lint`, qui doivent passer.
- [ ] **Step 5 :** commit `feat(install): modules protection, sauvegardes et console désactivables`.

## Partie C — bascule après l'installation

### Task 9 : `basalith module list|enable|disable`

**Files :**
- Create : `internal/install/module.go`, `internal/install/module_test.go`, `internal/cli/module.go`, `internal/cli/module_test.go`, `cmd/basalith/module.go`
- Modify : `internal/install/install.go` (champs de l'`Installer`, `hooks.hasAdmin`), `internal/store/admins.go` (`HasAdmin`), `internal/upgrade/upgrade.go` (`ErrBusy`), `internal/cli/upgrade.go` (`upgradeCheck`), `internal/cli/root.go`
- Test : `internal/store/admins_test.go` (intégration), `internal/upgrade/upgrade_test.go`, `internal/cli/upgrade_test.go`

**Interfaces :**
- Consumes : étapes 2, 3, 6, 7, 8 (tâches 5 à 8), `run.reapply` et `Installer.AlertChannels` (tâche 2), `Installer.Exposed` et `ExposedQuestion` (tâche 4), `certfile.Check` (tâche 5), `modules.Describe` et `Settings.View` (tâche 1).
- Produces :
  - `Installer.Lock func() (func(), error)`, qui vaut `upgrade.FileLock` dans `cmd/basalith`. Tant que `alertes.LoadChannels` n'est pas branché (tâche 13), `Installer.AlertChannels` rend nil et `enable alertes` est toujours refusé faute de canal ;
  - `upgrade.ErrBusy` devient générique : « Une mise à jour, une désinstallation ou un changement de module est déjà en cours (verrou /var/lib/basalith/upgrade.lock) : attends qu'il se termine, puis relance. » La ligne « Mise à jour » de `doctor` et `status` (`upgradeCheck`, `internal/cli/upgrade.go`) dit « une mise à jour, une désinstallation ou un changement de module est en cours » ;
  - `func (s *Store) HasAdmin(ctx context.Context) (bool, error)` ; crochet `hooks.hasAdmin func(ctx context.Context, adminDSN string) (bool, error)` ;
  - `type ModuleOptions struct{ CertFile, KeyFile, ACMEDirectory string; ACMECACert []byte }` ;
  - `type ModulePlan struct{ Module modules.Name; Enable, Noop, StrongConfirm bool; Actions, Expect []string; Exposed []hostcheck.Exposed; AddPorts []int; CertFile, KeyFile string }` ;
  - `func (i *Installer) PlanModule(ctx context.Context, name modules.Name, enable bool, o ModuleOptions) (ModulePlan, error)`, en lecture seule. Elle refuse :
    - une installation non terminée (`errUnfinished`) ;
    - un `basalith.conf` modifié et pas encore appliqué (`st.SettingsDigest` différent de l'empreinte du fichier actuel) : « basalith.conf a été modifié depuis la dernière installation. » / « Relance d'abord « sudo basalith install » pour l'appliquer, puis relance cette commande. »

    Prérequis du § 7 :
    - `disable certificat` : `certfile.Check` des chemins donnés, sinon de ceux de la configuration ;
    - `enable certificat` : port 80 libre (`ss -ltnpH`) seulement. Le vrai test Let's Encrypt est fait par `ApplyModule` (ci-dessous) : avec `pare-feu` actif, 80 est fermé par Basalith tant que `certificat` est désactivé ;
    - `enable pare-feu` : ports SSH trouvés, puis `Installer.Exposed` ;
    - `disable pare-feu` : `StrongConfirm = true` ;
    - `enable alertes` : au moins un canal configuré, sinon « Aucun canal d'alerte n'est configuré. » / « Lance « sudo basalith alertes configurer telegram » (ou discord), puis relance. » ;
    - un module déjà dans l'état voulu donne `Noop` ;
  - `func (i *Installer) ApplyModule(ctx context.Context, p ModulePlan) ([]string, error)`. Elle prend le verrou, puis :
    1. refait le contrôle de l'empreinte de `PlanModule` (rien n'a changé entre-temps) ;
    2. écrit dans `basalith.conf` la clé du module (plus les chemins, et `AddPorts` ajoutés à la liste) ;
    3. réécrit `modules.json` avec `Settings.View(AlertChannels())` ;
    4. rejoue les étapes du module avec `reapply` :
       - `certificat` → 2 (si `pare-feu` est actif) puis 3. Pour `enable certificat`, le vrai test Let's Encrypt (`reachable`) est fait entre l'étape 2, qui vient de rouvrir 80, et l'étape 3. S'il échoue : l'ancienne valeur de la clé est remise, l'étape 2 est rejouée avec elle (80 refermé), et l'erreur de `acme.Explain` est rendue ;
       - `pare-feu` → 2 ; `protection` → 6 ; `sauvegardes` → 7 ; `console` → 8 ; `alertes` → 7.

    Elle met à jour `SettingsDigest` (juste, puisque rien d'autre n'était en attente) et rend les lignes de détail. PgBouncer n'est jamais redémarré : le certificat est rechargé (`RELOAD`). `disable certificat` ajoute aux lignes `DeployHookLine` et `DeployHookScript`. `enable console` ajoute « Crée le compte : sudo basalith admin create <email> » si `hooks.hasAdmin` rend faux ;
  - `type ModuleService interface{ Plan(ctx context.Context, name modules.Name, enable bool, o install.ModuleOptions) (install.ModulePlan, error); Apply(ctx context.Context, p install.ModulePlan) ([]string, error) }` ; `Deps.Modules func() (ModuleService, func(), error)` ;
  - `Deps.ModuleView func() (view modules.View, stale bool, err error)` : les états et `Expect` viennent de `basalith.conf` s'il est lisible, sinon de `modules.json`. `AlertChannels` vient toujours de `modules.json` (`alertes.conf` n'est lisible que par root). `stale` vaut vrai quand `basalith.conf` est plus récent que `modules.json`. `func ModuleViewFrom(f system.Files) (modules.View, bool, error)` (`internal/cli`) la construit, et `cmd/basalith/module.go` la branche.

Sortie de `module list`, une ligne par module, sans root. Un module actif affiche `modules.Describe(n).WhenOn` ; un module désactivé affiche « à faire : » suivi de `View.Expect[n]`. Ces textes ne sont pas réécrits ici :
```
certificat   activé      Let's Encrypt sur le port 80, renouvelé deux fois par jour
pare-feu     désactivé   à faire : ouvre toi-même le port du pooler (6432) et SSH dans ton pare-feu ou celui de ton hébergeur
alertes      désactivé   Telegram : configuré · Discord : non configuré
```
Avec `stale`, une dernière ligne : « basalith.conf a été modifié depuis : relance « sudo basalith install » pour l'appliquer. »

`module enable|disable` :
- demande root et un nom connu ;
- affiche les actions et ce qui est attendu de l'utilisateur ;
- demande « Continuer ? [o/N] », sauf avec `--yes` ;
- avec `StrongConfirm` et une sortie terminal, fait taper `pare-feu`, même avec `--yes` ;
- pour chaque port de `Exposed`, demande `install.ExposedQuestion(e) + " [O/n] "`. Avec `--yes`, les ports sont ajoutés et la commande le dit (décision 5) ;
- `Noop` → « Le module certificat est déjà désactivé : rien à faire. », code 0.

- [ ] **Step 1 : tests** (`internal/install`, faux exécuteur) :
  - `TestPlanModule_DisableCertificat_Invalid` : mauvais domaine, expiré, clé qui ne correspond pas → l'erreur `certfile`, aucun fichier écrit, `basalith.conf` inchangé ;
  - `TestApplyModule_DisableCertificat` : `basalith-cert-renew.timer` retiré, copie écrite, `reload` appelé une fois, aucun `docker restart` ni `docker rm` du pooler, lignes contenant `DeployHookLine`, `BASALITH_MODULE_CERTIFICAT="off"` ;
  - `TestPlanModule_EnableCertificat_Port80Busy` : « nginx écoute sur 80 » ; `reachable` n'est pas appelé par `PlanModule` ;
  - `TestApplyModule_EnableCertificat` : avec `pare-feu` actif, ordre `nft -f` (80 ouvert), `reachable`, `obtain`, `Install`, `reload`, puis minuteur activé ;
  - `TestApplyModule_EnableCertificat_UnreachableRestores` : `reachable` en échec → `BASALITH_MODULE_CERTIFICAT` reste `"off"`, l'étape 2 est rejouée sans 80, `obtain` jamais appelé ;
  - `TestPlanModule_PendingHandEditRefused` : `basalith.conf` modifié à la main après la dernière installation → refus, texte exact, rien d'écrit ;
  - `TestApplyModule_DisablePareFeu_RemovesOnlyOurs` ;
  - `TestApplyModule_EnablePareFeu_AddsAnsweredPorts` (`AddPorts: []int{443}` → `BASALITH_FIREWALL_EXTRA_PORTS="443"`) ;
  - `TestApplyModule_DisableSauvegardesKeepsBackups` ; `TestApplyModule_ConsoleEnableWithoutAdmin` (`hasAdmin` faux → la ligne « Crée le compte » ; vrai → pas de ligne) ; `TestApplyModule_KeepsAlertChannelsInView` (`AlertChannels` rend `telegram` → `modules.json` le garde) ; `TestPlanModule_AlertesNeedsChannel` ; `TestPlanModule_Noop` ; `TestApplyModule_LockBusy` (rien d'écrit) ; `TestPlanModule_Unfinished` ;
  - `TestHasAdmin` (intégration du magasin) ; `TestErrBusy_Generic` (`internal/upgrade`) ; `TestUpgradeCheck_RunningSaysModule` (`internal/cli`).
- [ ] **Step 2 : tests** (`internal/cli`) :
  - `TestModuleList_NoRoot` (`IsRoot` faux, code 0) ; `TestModuleList_StaleView` ;
  - `TestModuleList_NeverShowsSecrets` : un `Files{Root}` contient un vrai `alertes.conf` (0600) avec un jeton, et un `modules.json` où `AlertChannels` vaut `["telegram"]`. La sortie de `module list`, construite par `ModuleViewFrom`, ne contient pas le jeton et contient « Telegram : configuré » ;
  - `TestModuleDisable_Noop` ;
  - `TestModuleDisablePareFeu_StrongConfirmEvenWithYes` (sortie terminal simulée, comme `stdinIsTerminal`) ; `TestModuleDisablePareFeu_YesWithoutTerminal` ;
  - `TestModuleEnablePareFeu_AsksPerExposedPort` ; `TestModuleEnablePareFeu_YesAddsAndSays` ;
  - `TestModuleDisableCertificat_InvalidCertChangesNothing` (`Apply` jamais appelé) ; `TestModule_RequiresRoot` ; `TestModule_UnknownName`.
- [ ] **Step 3 :** `go test ./internal/install ./internal/cli`, qui doit échouer.
- [ ] **Step 4 :** implémenter (options cachées `--acme-directory` et `--acme-ca-cert` sur `module enable`, comme `cert renew`).
- [ ] **Step 5 :** `go test ./internal/install ./internal/cli ./internal/store ./internal/upgrade ./cmd/basalith`, qui doit passer.
- [ ] **Step 6 :** commit `feat(module): bascule des modules après l'installation, sans couper les apps`.

### Task 10 : `doctor` et `status` par module

**Files :**
- Modify : `internal/install/health.go`, `internal/cli/status.go`, `internal/cli/doctor.go`, `cmd/basalith/health.go`
- Test : `internal/install/health_test.go`, `internal/install/unitprops_test.go`, `internal/cli/health_test.go`

**Interfaces :**
- Produces :
  - `type Thresholds struct{ CertMinRemaining, BackupMaxAge time.Duration; DiskMinFreePercent float64 }` ;
  - `var DoctorThresholds = Thresholds{14 * 24 * time.Hour, 26 * time.Hour, 10}` ; `var AlertThresholds = Thresholds{14 * 24 * time.Hour, 36 * time.Hour, 10}` ;
  - `func HealthWith(ctx context.Context, d HealthDeps, t Thresholds) []hostcheck.Result` ; `Health` devient `HealthWith(ctx, d, DoctorThresholds)`.

Résultats, dans cet ordre (une seule attente de stabilité, comme aujourd'hui ; `Failures`, `Absent` et `FailureDetails` nomment chaque unité ou conteneur) :
1. `modules` : OK, par exemple « certificat désactivé · pare-feu désactivé · protection, sauvegardes, console actifs · alertes désactivées ». L'état des canaux suit, lu dans `modules.json` (`View.AlertChannels`), jamais dans `alertes.conf` : « · alertes : Telegram configuré, Discord non configuré ».
2. `containers` : cœur, comme aujourd'hui, avec `FailureDetails`.
3. `services` (« Services du cœur ») : `basalith-pooler-log.service`, `basalith-collector.service`, `basalith-log-trim.timer`.
4. `console` : `basalith-console.service` seulement ; module désactivé → OK « désactivée ».
5. `cert` :
   - Let's Encrypt : fichier et `basalith-cert-renew.timer` ;
   - certificat fourni : la source passe `certfile.Check`, et un certificat à moins de `CertMinRemaining` est un échec « le certificat fourni expire le <date> (dans N jours) » ;
   - la copie servie est plus ancienne que la source : échec « ton certificat a été renouvelé, mais PgBouncer sert encore l'ancien (jusqu'au <date>) » → « Lance « sudo basalith cert reload », et ajoute-le au renouvellement : <DeployHookLine>. ».
6. `tls`.
7. `sockets`, avec `ss -ltnpH`. Postgres et la console en local seulement, comme aujourd'hui. Un port configuré d'un module actif tenu par un autre programme que celui attendu est un échec bloquant :
   - « nginx écoute sur le port 7400 de la console » ;
   - sur le port 80 avec `certificat` actif : « nginx écoute sur le port 80 : le renouvellement du certificat (Let's Encrypt, port 80) échouera » → « Libère le port 80, ou désactive le module certificat et donne ton certificat (sudo basalith module disable certificat --certificat … --cle …). ».
8. `ports` : non bloquant. Les ports connus incluent la liste. Si `pare-feu` est désactivé, le texte dit « filtre-les dans ton pare-feu ».
9. `firewall` : module désactivé → OK « désactivé : géré hors de Basalith ». Sinon, contrôle des ports attendus (SSH, le pooler, 80 seulement si `certificat` est actif, et la liste) :
   - UFW : un port compte comme ouvert dès qu'une règle ALLOW le couvre, commentée `basalith` ou non (`ufwPorts`, comme aujourd'hui). Une règle identique de l'utilisateur suffit (décision 7) ; le commentaire ne sert qu'au retrait ;
   - nftables : contrôle dans la table.
10. `fail2ban` : désactivée → OK « désactivée ».
11. `backups` : module désactivé → `Failed`, non bloquant, « sauvegardes désactivées », action « Pour les réactiver : sudo basalith module enable sauvegardes. » ; sinon comme aujourd'hui avec `t.BackupMaxAge`, plus le minuteur `basalith-backup.timer`.
12. `backups-orphans`, `disk` (avec `t.DiskMinFreePercent`), `dns`.

`status` affiche la ligne des modules en tête, « Dernière sauvegarde : désactivées » si le module est désactivé, et la console « désactivée » au lieu de son état.

- [ ] **Step 1 : tests.**
  - `TestHealth_ModulesLine` (avec « Telegram configuré », sans le jeton présent dans un `alertes.conf` de test) ;
  - `TestHealth_DisabledModulesNotReported` : `certificat`, `console` et `sauvegardes` désactivés, unités absentes → aucun `Failures` ne cite `basalith-cert-renew.timer`, `basalith-console.service` ni `basalith-backup.timer` ; `Blocked(rs) == false` ;
  - `TestHealth_BackupsDisabledWarns` (non bloquant, texte exact) ;
  - `TestHealth_ProvidedCertExpiring` (10 jours), `TestHealth_ProvidedCertUnreadable` ;
  - `TestHealth_ProvidedCertRenewedButNotReloaded` (Review Focus 1) : source valable 80 jours, copie valable 5 jours → le détail et l'action ci-dessus ;
  - `TestHealth_Port80HeldByOtherProgram` (Review Focus 4) ; `TestHealth_ConfiguredPortHeldByOther` ;
  - `TestHealth_UnitsGroupedByModule` : un minuteur du certificat arrêté est dans `cert`, un collecteur arrêté dans `services` ;
  - `TestHealthWith_AlertThresholds` : une sauvegarde de 30 h échoue avec `DoctorThresholds` et passe avec `AlertThresholds` ;
  - `TestHealth_FirewallDisabledOK` ; `TestHealth_UFWUserRuleCounts` : `6432/tcp ALLOW IN Anywhere`, sans commentaire → OK ; `TestHealth_UFWMissingPort` : aucune règle sur 6432 → échec ;
  - cli : `TestStatus_ModulesAndBackupsDisabled`, `TestDoctor_DisabledModulesExitZero` (code 0, « remarque(s) non bloquante(s) »).
- [ ] **Step 2 :** `go test ./internal/install ./internal/cli`, qui doit échouer.
- [ ] **Step 3 :** implémenter.
- [ ] **Step 4 :** même commande, plus `go test ./internal/upgrade`, qui doivent passer.
- [ ] **Step 5 :** commit `feat(doctor): vérifications rangées par module, sans signaler ce qui est désactivé`.

### Task 11 : `upgrade` et `uninstall` avec les modules

**Files :**
- Modify : `internal/upgrade/upgrade.go`, `cmd/basalith/upgrade.go`, `internal/uninstall/uninstall.go`
- Test : `internal/upgrade/upgrade_test.go`, `internal/uninstall/uninstall_test.go`, `internal/install/reconcile_test.go`

**Interfaces :**
- Produces :
  - `upgrade.Deps` gagne :
    - `SupportsModules func(ctx context.Context, path string) bool` ;
    - `ModulesOff func() []modules.Name` ;
    - `ForgetUnits func(ctx context.Context) error`, qui retire `units.CollectorService`, `units.AlertesService` et `units.AlertesTimer` (constantes des tâches 7 et 8) par `units.RemoveUnits` ;
  - `func ExecSupportsModules(ctx context.Context, path string) bool` (`<path> module list --help`, même délai que `ExecSupportsApply`) ;
  - avant `replace`, si le candidat ne connaît pas les modules :
    - un module est désactivé → refus, rien n'est modifié : « Basalith <version> ne connaît pas les modules, et <liste> est désactivé : il reposerait tout ce que tu as désactivé (port 80, pare-feu…). Rien n'a été modifié. Réactive d'abord ces modules (sudo basalith module enable <nom>), ou reste sur cette version. » ;
    - tous actifs → `ForgetUnits` juste avant l'`apply` du candidat (décision 8) ;
  - retour arrière automatique (la mise à jour a échoué et l'ancien binaire revient) : si l'ancien binaire ne connaît pas les modules (`SupportsModules` sur `PreviousPath`), `ForgetUnits` est appelé avant son `apply`, ou avant `Restart(rollbackUnits…)` s'il ne connaît pas non plus `upgrade apply`. `rollbackUnits` reste inchangé (tâche 7) ;
  - `uninstall` :
    - `firewall.Remove` ne retire que les règles UFW commentées `basalith` ;
    - `units.Remove` couvre les nouvelles unités ;
    - `/etc/basalith` (avec `alertes.conf` et `modules.json`) et `alertes-etat.json` partent avec le reste ;
    - le chemin de `BASALITH_TLS_CERT_FILE` n'est jamais touché, et le message de fin dit « Ton certificat (<chemin>) n'a pas été touché. » ;
    - aucun conteneur autre que `basalith-*` n'est touché.

- [ ] **Step 1 : tests.**
  - `TestUpgrade_ToNoModulesRefusedWhenModuleOff` : le binaire installé, `PreviousPath` et l'état ne changent pas ; le message nomme le module ;
  - `TestUpgrade_ToNoModulesAllOnForgetsNewUnits` : `ForgetUnits` est appelé avant `Apply` ;
  - `TestUpgrade_RollbackToNoModulesForgetsNewUnits` : le candidat échoue à la vérification de santé, l'ancien binaire ne connaît pas les modules → `ForgetUnits` avant l'`apply` de l'ancien binaire ; sans `upgrade apply`, avant `Restart`, et `Restart` ne reçoit que `rollbackUnits` ;
  - `TestReconcile_KeepsModuleState` : `certificat` désactivé → `obtain` jamais appelé, minuteur jamais activé, `BASALITH_MODULE_CERTIFICAT` toujours `"off"` ;
  - `TestUninstall_KeepsProvidedCert` (un fichier sous `/etc/letsencrypt/live/db.exemple.com/` existe encore) ; `TestUninstall_UFWUserRulesKept` ; `TestUninstall_RemovesCollectorAndAlertUnits` ; `TestUninstall_ForeignContainersUntouched` (aucun `docker rm` d'`autre-app`).
- [ ] **Step 2 :** `go test ./internal/upgrade ./internal/uninstall ./internal/install`, qui doit échouer.
- [ ] **Step 3 :** implémenter.
- [ ] **Step 4 :** même commande, qui doit passer.
- [ ] **Step 5 :** commit `feat(upgrade): état des modules gardé, retour vers un binaire sans modules encadré`.

## Partie D — alertes

### Task 12 : canaux et envoi (`internal/alertes`)

**Files :**
- Create : `internal/alertes/channels.go`, `internal/alertes/send.go`, `internal/alertes/channels_test.go`, `internal/alertes/send_test.go`

**Interfaces :**
- Produces :
  - `const ConfPath = "/etc/basalith/alertes.conf"` ;
  - `type Channels struct{ TelegramToken, TelegramChat, DiscordWebhook, APIURL string }` ;
  - `func LoadChannels(f system.Files) (Channels, error)` : `Files.ReadTrusted(ConfPath, 0o600)`, format de `config.ParseFile` ; absent → zéro ; `BASALITH_ALERTES_API_URL` n'est accepté que si son hôte est une adresse de bouclage ;
  - `func SaveChannels(f system.Files, c Channels) error` (0600 root:root, atomique) ;
  - `func (c Channels) Configured() []string` (`"telegram"`, `"discord"`, dans cet ordre) ; `func (c Channels) Secrets() []string` ;
  - `func ValidateDiscordURL(u string) error` : `https://discord.com/api/webhooks/…` ou `https://discordapp.com/api/webhooks/…`. Le message ne cite pas l'URL ;
  - `type Sender interface{ Name() string; Send(ctx context.Context, text string) error }` ; `func Senders(c Channels, client *http.Client) []Sender` ; `const SendTimeout = 10 * time.Second` ;
  - Telegram : `POST <base>/bot<jeton>/sendMessage`, JSON `{"chat_id","text"}`, texte coupé à 4096 caractères ;
  - Discord : `POST <webhook>`, JSON `{"content"}`, texte coupé à 2000 caractères ;
  - `APIURL` (bouclage, tests seulement) remplace le schéma et l'hôte des deux canaux : Telegram vise `<APIURL>/bot<jeton>/sendMessage`, et Discord vise `<APIURL>` suivi du chemin du webhook (`/api/webhooks/…`). `ValidateDiscordURL` s'applique toujours au webhook enregistré, jamais à l'adresse réécrite ;
  - `type SendError struct{ Channel, Reason string }`. `Reason` vaut « délai dépassé », « réseau injoignable », « jeton ou webhook refusé (HTTP 401) » (aussi pour 403 et 404), « trop de messages (HTTP 429) » ou « HTTP <code> ». Elle est construite depuis le type d'erreur et le code HTTP, jamais depuis `err.Error()`.

- [ ] **Step 1 : tests** (`httptest.Server`) :
  - `TestChannels_RoundTrip`, `TestChannels_FileMode0600`, `TestChannels_RejectsLooseFile` (0644 refusé), `TestChannels_APIURLLoopbackOnly` ;
  - `TestValidateDiscordURL` ;
  - `TestTelegram_SendsJSON` (chemin, `chat_id`, `text`) ; `TestDiscord_SendsJSON` ;
  - `TestDiscord_APIURLOverride` : webhook `https://discord.com/api/webhooks/1/abc`, `APIURL` vers un `httptest.Server` → le serveur reçoit `POST /api/webhooks/1/abc`, et aucune requête ne part vers discord.com ;
  - `TestTelegram_ErrorHidesToken` (Review Focus 3) : un serveur fermé, puis un 401, puis un délai dépassé → `err.Error()` ne contient jamais le jeton ;
  - `TestDiscord_ErrorHidesWebhook` : même chose avec l'URL du webhook ;
  - `TestSend_TimeoutBounded` : un serveur qui ne répond pas → retour en moins de `SendTimeout` + 1 s ;
  - `TestSend_Truncates`.
- [ ] **Step 2 :** `go test ./internal/alertes`, qui doit échouer.
- [ ] **Step 3 :** implémenter.
- [ ] **Step 4 :** `go test ./internal/alertes`, qui doit passer.
- [ ] **Step 5 :** commit `feat(alertes): canaux Telegram et Discord, secrets jamais dans les erreurs`.

### Task 13 : détection, rythme, commandes et minuteur

**Files :**
- Create : `internal/alertes/detect.go`, `internal/alertes/plan.go`, `internal/alertes/check.go`, `internal/alertes/detect_test.go`, `internal/alertes/plan_test.go`, `internal/alertes/check_test.go`, `internal/cli/alertes.go`, `internal/cli/alertes_test.go`, `cmd/basalith/alertes.go`, `internal/units/testdata/basalith-alertes.service`, `internal/units/testdata/basalith-alertes.timer`
- Modify : `internal/store/metrics.go` (+ test d'intégration), `internal/units/units.go`, `internal/install/steps.go` (étape 7), `internal/cli/root.go`, `cmd/basalith/main.go` et `cmd/basalith/module.go` (`Installer.AlertChannels` branché sur `alertes.LoadChannels(…).Configured()`)

**Interfaces :**
- Consumes : `install.HealthWith`, `AlertThresholds`, `Summarize`, `FormatAge`, `FormatDate` (tâche 10) ; `upgrade.ReadState` ; `Channels`, `Senders` (tâche 12) ; `units.AlertesService`, `units.AlertesTimer`, `ModuleUnits(Alertes)` (tâche 8) ; `Settings.View`, `modules.WriteView` (tâche 1).
- Produces :
  - `type store.MemPoint struct{ At time.Time; Percent *float64 }` ; `func (s *Store) MemSince(ctx context.Context, since time.Time) ([]MemPoint, error)`, trié par date ;
  - contenu de `units.AlertesService` (déclaré à la tâche 8) : `Type=oneshot`, root, `rootHardening`, `ExecStart=/usr/local/bin/basalith alertes verifier` ;
  - contenu de `units.AlertesTimer` (déclaré à la tâche 8) : `OnBootSec=5min`, `OnUnitActiveSec=5min` ;
  - `func units.AlertesUnits() (service, timer []byte)` ;
  - l'étape 7 active ces deux unités si `alertes` est actif, et les retire sinon ;
  - `const StatePath = "/var/lib/basalith/alertes-etat.json"` ; `RemindEvery = 24 * time.Hour` ; `ResolveAfter = 2` ; `MemThreshold = 90.0` ; `MemWindow = 10 * time.Minute` ;
  - `type Problem struct{ Key, Title, Detail, Fix, Stage string; Repeat time.Duration; Event bool }` ;
  - `type DetectDeps struct{ Health func(ctx context.Context) []hostcheck.Result; Overview func(ctx context.Context) install.Overview; Memory func(ctx context.Context, since time.Time) ([]store.MemPoint, error); Upgrade func() (upgrade.State, error); Modules modules.Set; Now func() time.Time }` ;
  - `func Detect(ctx context.Context, d DetectDeps) []Problem` (`Health` vaut `HealthWith(…, AlertThresholds)`) :

    | Clé | Source | Étape (`Stage`) et rythme |
    |---|---|---|
    | `cert` | `Overview.CertUntil` (la copie servie) ; textes du résultat `cert` | `14j` (≤ 14 j), `3j` (≤ 3 j), `expiré` (répété toutes les 24 h), `illisible` (24 h) ; `Repeat` 0 pour `14j` et `3j` |
    | `backups` | résultat `backups` bloquant, si `sauvegardes` est actif | 24 h |
    | `disk` | résultat `disk` en échec | 24 h |
    | `service:<nom>` | `Failures` et `FailureDetails` de `containers`, et de `console` si elle est active | 24 h |
    | `upgrade:<at>` | `upgrade.State` en phase `rolled-back` | `Event`, une fois |
    | `memory` | `MemSince(now - MemWindow - 30 s)` : au moins 10 points, tous non nuls et ≥ `MemThreshold` | 24 h |

    `Title`, `Detail` et `Fix` reprennent les textes de `doctor`. Avec un certificat fourni, l'action est celle de la tâche 10 (« sudo basalith cert reload » ou renouvellement) ;
  - `type Entry struct{ Problem; Since time.Time; Sent map[string]time.Time; Absent int; ResolvedSent map[string]bool }` ; `type State struct{ Version int; Entries map[string]*Entry }` ;
  - `func LoadState(f system.Files) (State, error)` (absent → vide) ; `func SaveState(f system.Files, st State) error` (0600 root) ;
  - `type Message struct{ Channel, Key, Kind, Text string }`. `Kind` vaut `problème`, `rappel` ou `résolu` ;
  - `func Plan(st State, found []Problem, channels []string, host string, now time.Time) (State, []Message)` ;
  - `func Record(st State, delivered []Message, now time.Time) State` : `Sent[ch] = now` pour `problème` et `rappel`, `ResolvedSent[ch] = true` pour `résolu`. `Record` alloue `Sent` et `ResolvedSent` quand elles sont nil (une `Entry` neuve de `Plan` n'a pas de `ResolvedSent`) ; il ne retire aucune entrée, c'est le `Plan` suivant qui le fait ;
  - `func Text(kind, host string, e Entry, now time.Time) string` :
    - problème : `Basalith · <host>\nProblème : <Title> — <Detail>\nÀ faire : <Fix>` ;
    - rappel : `Basalith · <host>\nRappel (depuis <FormatAge>) : <Title> — <Detail>\nÀ faire : <Fix>` ;
    - résolu : `Basalith · <host>\nRésolu : <Title>` ;
  - `type CheckDeps struct{ Files system.Files; Detect DetectDeps; Channels Channels; Senders []Sender; Host string; Log io.Writer; Now func() time.Time }` ;
  - `func Check(ctx context.Context, d CheckDeps) error` : `Detect`, puis `Plan`, envoi de chaque message, `Record`, puis `SaveState`. Un envoi en échec écrit `alertes : envoi <canal> échoué : <Reason> (nouvel essai dans 5 min)` et ne fait pas échouer la commande. Seule une configuration illisible rend une erreur ;
  - `type TestResult struct{ Channel string; Err error }` ; `func Test(ctx context.Context, senders []Sender, host string) []TestResult` (texte « Basalith · <host>\nMessage d'essai : les alertes arrivent bien ici. ») ;
  - commandes :
    - `sudo basalith alertes configurer telegram` : jeton (saisie masquée) puis identifiant de la discussion ;
    - `sudo basalith alertes configurer discord` : URL du webhook (saisie masquée) ;
    - sans terminal, une valeur par ligne de l'entrée standard, jamais en argument ;
    - `retirer <canal>` ;
    - `configurer` et `retirer` réécrivent `modules.json` (`Settings.View(Configured())`, puis `modules.WriteView`) après `SaveChannels`, pour que `module list` et `doctor` voient les canaux sans lire `alertes.conf`. Retirer le dernier canal alors que le module est actif ajoute « Plus aucun canal : désactive le module (sudo basalith module disable alertes) ou configure un canal. » ;
    - `test` : ✓ ou ✗ par canal, avec la raison ;
    - cachée : `verifier [--maintenant RFC3339]` ;
    - `type AlertesService interface{ Configure(ctx context.Context, channel string, values []string) error; Remove(ctx context.Context, channel string) error; Test(ctx context.Context) []alertes.TestResult; Verify(ctx context.Context, now time.Time) error }` ; `Deps.Alertes func() (AlertesService, error)`.

L'algorithme de `Plan`, que ses tests ne déterminent pas entièrement :

```go
func Plan(st State, found []Problem, channels []string, host string, now time.Time) (State, []Message) {
	next := State{Version: stateVersion, Entries: map[string]*Entry{}}
	var out []Message
	seen := map[string]bool{}
	for _, p := range found {
		seen[p.Key] = true
		e := st.Entries[p.Key].clone() // nil s'il est nouveau
		if e == nil || e.Absent >= ResolveAfter || stageRank(p.Stage) > stageRank(e.Stage) {
			since := now
			if e != nil && e.Absent < ResolveAfter {
				since = e.Since // le problème s'aggrave : même début
			}
			e = &Entry{Problem: p, Since: since, Sent: map[string]time.Time{}}
		}
		e.Detail, e.Fix, e.Absent = p.Detail, p.Fix, 0
		for _, ch := range channels {
			last, told := e.Sent[ch]
			switch {
			case !told: // jamais reçu pour cette étape, ou envoi précédent en échec
				out = append(out, Message{ch, p.Key, "problème", Text("problème", host, *e, now)})
			case p.Repeat > 0 && now.Sub(last) >= p.Repeat:
				out = append(out, Message{ch, p.Key, "rappel", Text("rappel", host, *e, now)})
			}
		}
		next.Entries[p.Key] = e
	}
	for key, old := range st.Entries {
		if seen[key] || old.Event { // un événement disparu ne se « résout » pas
			continue
		}
		e := old.clone()
		e.Absent++
		if e.Absent < ResolveAfter { // une seule vérification sans lui : on attend
			next.Entries[key] = e
			continue
		}
		pending := false
		for ch := range e.Sent { // seuls les canaux prévenus reçoivent « résolu »
			if !e.ResolvedSent[ch] && slices.Contains(channels, ch) {
				out = append(out, Message{ch, key, "résolu", Text("résolu", host, *e, now)})
				pending = true
			}
		}
		if pending {
			next.Entries[key] = e
		}
	}
	return next, out
}
```

- [ ] **Step 1 : tests de `Plan`** (horloge factice, deux canaux) :
  - `TestPlan_OneHourOneMessage` : 12 vérifications à 5 min d'écart → exactement un message par canal ;
  - `TestPlan_ReminderAfter24h` : à +24 h un `rappel`, à +24 h 05 rien ;
  - `TestPlan_ResolvedAfterTwoAbsentChecks` : rien à la première vérification sans le problème, un `résolu` par canal à la seconde ; après `Record`, l'entrée est encore là, et elle disparaît au `Plan` suivant, sans aucun message ;
  - `TestRecord_AllocatesMaps` : `Record` d'un `résolu` sur une entrée sans `ResolvedSent` ne panique pas ;
  - `TestPlan_FlappingNoBurst` (Review Focus 5) : présent puis absent en alternance pendant 2 h → un seul `problème` par canal, aucun `résolu` ;
  - `TestPlan_CertStages` : 13 j → 1 message ; 10 j → 0 ; 2 j → 1 ; 1 j → 0 ; expiré → 1 ; +23 h → 0 ; +24 h → 1 ;
  - `TestPlan_FailedChannelRetriedNext` : `Record` sans Discord → la vérification suivante n'envoie qu'à Discord ;
  - `TestPlan_NewChannelGetsOpenProblems` ;
  - `TestPlan_UpgradeEventOnceNoResolved` ;
  - `TestText_NoSecretNoURL` : aucun texte ne contient `postgres://` ni le jeton.
- [ ] **Step 2 : tests de `Detect`, `Check` et du magasin :**
  - `TestDetect_Backups36h` (30 h → rien, 37 h → `backups`) ; `TestDetect_BackupsSkippedWhenDisabled` ;
  - `TestDetect_Memory10Minutes` : 9 points ≥ 90 → rien ; 11 points ≥ 90 → `memory` ; un point à 85 → rien ;
  - `TestDetect_ConsoleOnlyIfActive` ; `TestDetect_Disk90` ; `TestDetect_CertUsesServedCopy` (Review Focus 1) ;
  - `TestCheck_SendFailureLogsNoSecret` : journal sans jeton ni webhook, code nil, état qui garde l'entrée non envoyée ;
  - `TestCheck_RestartDoesNotResend` : `SaveState`, `LoadState`, puis une nouvelle vérification n'envoie rien ;
  - `TestMemSince` (intégration du magasin, `testenv`) ;
  - `TestAlertesUnits` (fichiers attendus dans `testdata`) ; `TestStepBackups_AlertesOnEnablesTimer` ;
  - cli : `TestAlertesConfigurer_ReadsStdinNotArgs`, `TestAlertesConfigurer_RewritesModulesView` (`AlertChannels` vaut `["telegram"]`, sans le jeton), `TestAlertesRetirer_LastChannelWarns`, `TestAlertesTest_ReportsEachChannel`, `TestAlertes_RequiresRoot`, `TestAlertesVerifier_Maintenant`.
- [ ] **Step 3 :** `go test ./internal/alertes ./internal/store ./internal/units ./internal/install ./internal/cli`, qui doit échouer.
- [ ] **Step 4 :** implémenter. `cmd/basalith/alertes.go` branche `CheckDeps` : `HealthWith` avec les mêmes dépendances que `openHealth`, `store.Open` pour `Memory`, `upgrade.ReadState`, `Host = cfg.PublicHost`, `Log = os.Stderr` (journal de l'unité).
- [ ] **Step 5 :** même commande, qui doit passer.
- [ ] **Step 6 :** commit `feat(alertes): vérification toutes les 5 minutes, sans rafale, avec rappel et résolution`.

## Partie E — interface, documentation, vérification

### Task 14 : TUI — modules, certificat fourni, ports exposés

**Files :**
- Modify : `internal/tui/prepare.go`, `internal/tui/model.go` (le faux `service` des tests gagne `Preview` et `Exposed`), `internal/tui/done.go`, `internal/tui/styles.go` si besoin
- Test : `internal/tui/model_test.go`, `internal/tui/testdata/prepare_modules.golden`, `internal/tui/testdata/prepare_exposed_ports.golden`

**Interfaces :**
- Consumes : `Installer.Preview` (tâche 2), `modules.Describe` (tâche 1), `Installer.Exposed` et `ExposedQuestion` (tâche 4, déjà dans l'interface `service` de la TUI), `DeployHookLine` (tâche 5).
- Produces (forme laissée au constructeur par la spec, fixée ici) :
  - un champ `fieldModules` après Tailscale. C'est une liste de six lignes `[x] <nom>  <modules.Describe(n).WhenOn>` (par exemple `[x] certificat  Let's Encrypt sur le port 80, renouvelé deux fois par jour`) : ↑/↓ pour se déplacer, Espace pour cocher. Tout est coché sauf `alertes`. Aucun texte de module n'est écrit dans la TUI ;
  - une ligne décochée affiche en dessous `UserMustDo`, en style atténué ;
  - `alertes` ne se coche pas ici, avec le message « Configure d'abord un canal : sudo basalith alertes configurer telegram, puis sudo basalith module enable alertes » ;
  - `certificat` décoché fait apparaître deux champs, « Certificat complet (fullchain.pem) » et « Clé (privkey.pem) » ; `console` décochée masque les deux champs du mot de passe ;
  - les consignes du port 80 chez l'hébergeur ne sont affichées que si `certificat` est coché ; celles du port du pooler, toujours ;
  - les avertissements de `Preview` s'affichent au-dessus des vérifications ;
  - après des vérifications réussies, si `pare-feu` est coché, une question par port de `Installer.Exposed` : `install.ExposedQuestion(e) + " (O/n)"`. Entrée vaut oui, et les réponses vont dans `Inputs.ExtraPorts` ;
  - l'écran de fin affiche `DeployHookLine` si `certificat` est décoché.

- [ ] **Step 1 : tests.**
  - `TestModules_AllCheckedExceptAlertes`, `TestModules_UncheckCertificatAsksPaths`, `TestModules_UncheckConsoleHidesPassword`, `TestModules_AlertesNotToggleable` ;
  - `TestModules_InputsCarryWithout` (`inputs(true).Without`) ;
  - `TestChecks_ExposedPortQuestion` (`o` → `ExtraPorts` contient 443 ; `n` → non) ;
  - `TestPrepare_ShowsPoolerPortWarning` ; `TestDone_ShowsDeployHook` ;
  - fichiers `.golden` `prepare_modules` et `prepare_exposed_ports` (80 colonnes, `NO_COLOR`).
- [ ] **Step 2 :** `go test ./internal/tui`, qui doit échouer.
- [ ] **Step 3 :** implémenter, puis `go test ./internal/tui -update` et relire les deux fichiers `.golden`.
- [ ] **Step 4 :** `go test ./internal/tui`, qui doit passer.
- [ ] **Step 5 :** commit `feat(tui): choix des modules, certificat fourni et ports exposés à l'installation`.

### Task 15 : documentation et spec principale

**Files :**
- Modify :
  - `docs/superpowers/specs/2026-11-10-basalith-design.md` (§ 5 et § 7) ;
  - `docs/installation.md` (la ligne « Serveur dédié » devient « Modules » ; nouvelle section « À côté d'autres services ») ;
  - `docs/depannage.md`, `CHANGELOG.md`, `README.md` (une ligne sur les modules), `deploy/e2e/README.md`.

Contenu fixé :
- **Spec principale, § 5** : le paragraphe « Serveur dédié (décision du porteur) » devient un renvoi à `2026-11-13-modules-alertes-design.md`. La liste des étapes devient : 1 Docker, 2 Pare-feu (module), 3 Certificat TLS (module ; certificat fourni sinon), 4 Postgres, 5 Pooler et recopie de son journal, 6 Protection (module), 7 Sauvegardes (module) et surveillance, 8 Console (module) et compte administrateur. La ligne des ports à vérifier dit « selon les modules ».
- **Spec principale, § 7 « Pare-feu »** : le module peut être désactivé ; Postgres reste sur 127.0.0.1 quoi qu'il arrive ; seuls les ports de `BASALITH_FIREWALL_EXTRA_PORTS` s'ajoutent.
- **`docs/installation.md`, section « À côté d'autres services »** :
  - le tableau des modules (§ 4) avec les clés ;
  - l'exemple Nginx sur 80/443 : `sudo basalith install --sans certificat --sans pare-feu --certificat /etc/letsencrypt/live/db.exemple.com/fullchain.pem --cle /etc/letsencrypt/live/db.exemple.com/privkey.pem` ;
  - `DeployHookLine` et `DeployHookScript` ;
  - UFW : les règles marquées `basalith` ;
  - la liste des ports à ouvrir en plus ;
  - changer un port après l'installation (les URL changent) ;
  - les alertes : `configurer`, `test`, `module enable alertes`.
- **`docs/depannage.md`** : une entrée par message nouveau relevé dans le code (`certfile`, `Settings.Validate`, `PlanModule`, `ReloadCert`, refus d'`upgrade`, `SendError`), recopié tel quel, avec quoi faire. L'entrée « Serveur dédié » devient « Ports et Postgres ».

- [ ] **Step 1 :** écrire.
- [ ] **Step 2 : vérification.**
  - chaque message cité dans `docs/depannage.md` se retrouve tel quel dans le code (`grep -F`) ;
  - `grep -rn "Serveur dédié" docs internal` ne rend plus que l'historique (plans, CHANGELOG) ;
  - aucune donnée personnelle : relire les exemples (seuls `db.exemple.com`, `toi@exemple.com`, `203.0.113.10` sont permis) et chercher dans les fichiers modifiés le nom, l'e-mail, l'hébergeur et l'entreprise du porteur, qui ne doivent apparaître nulle part.
- [ ] **Step 3 :** commit `docs: modules, coexistence avec Nginx, certificat fourni et alertes`.

### Task 16 : vérification de bout en bout sur VM Lima

**Files :**
- Create : `deploy/e2e/modules.sh` (VM, root), `deploy/e2e/alertes-mock.py` (VM, faux Telegram et Discord sur `127.0.0.1:18089`, qui compte les requêtes par chemin haché, sans écrire le corps), `docs/verification-modules.md`
- Modify : `deploy/e2e/prepare-vm.sh` (copie des deux scripts), `deploy/e2e/README.md`

`modules.sh` fournit ces commandes :
- `web on|off` : services factices sur 80 et 443 (`systemd-run --unit e2e-web80 python3 -m http.server 80`) ;
- `foreign on|off` : `docker run -d --name autre-app busybox sleep infinity` ;
- `certs` : une autorité de test et quatre certificats pour `203-0-113-10.nip.io` (valide, expiré, mauvais domaine, clé d'un autre) sous `/opt/e2e/fourni/{valide,expire,domaine,cle}/` ;
- `listen <port>` ;
- `app start|stop|report` : dans le conteneur client, une connexion persistante qui fait `SELECT 1` toutes les 100 ms, plus une nouvelle connexion par seconde ; erreurs comptées séparément ;
- `count` : requêtes reçues par le faux service d'alertes, par tranche de 5 min.

Sur une VM Lima jetable (`prepare-vm.sh`, Ubuntu 26.04), avec Pebble, comme pour les plans précédents. Chaque mesure est consignée dans `docs/verification-modules.md` (commande, résultat attendu, résultat obtenu) :

- [ ] **Step 1 : coexistence (§ 9.1).**
  - `modules.sh web on`, `foreign on`, `certs` ;
  - `sudo basalith install --yes …` avec `certificat` actif → refus, avec « écoute sur 80 » ; `/etc/basalith` absent ; `docker ps -a` ne montre qu'`autre-app` ;
  - puis `--sans certificat --sans pare-feu --certificat /opt/e2e/fourni/valide/fullchain.pem --cle …` → réussite ; `autre-app` tourne toujours ; depuis le client, `curl` sur 443 répond ; `doctor` rend 0 ;
  - `basalith module list`, lancé par l'utilisateur sans sudo, affiche les deux modules désactivés.
- [ ] **Step 2 : bascule de `certificat` (§ 9.2).**
  - `modules.sh app start` ;
  - `module enable certificat --yes --acme-directory … --acme-ca-cert …`, après `web off` ;
  - puis `module disable certificat --yes --certificat …/valide/… --cle …` ;
  - `app report` doit donner 0 erreur sur la connexion persistante et 0 échec de nouvelle connexion, avec le nombre de requêtes faites ;
  - `docker inspect -f '{{.State.StartedAt}}' basalith-pgbouncer` doit être inchangé ;
  - avec `expire`, `domaine` et `cle` : refus ; `sha256sum /etc/basalith/tls/*` et `systemctl is-enabled basalith-cert-renew.timer` inchangés ; `BASALITH_MODULE_CERTIFICAT` inchangé.
- [ ] **Step 3 : `pare-feu` (§ 9.3).**
  - avant `module enable pare-feu` (l'installation des étapes 1 et 2 tourne déjà, `pare-feu` désactivé) : `ufw allow 22/tcp`, `ufw allow 80/tcp`, `ufw --force enable` ;
  - `module enable pare-feu --yes` avec `BASALITH_FIREWALL_EXTRA_PORTS="8443"` ; `modules.sh listen 8443` et `listen 9000` ;
  - depuis le client : 8443 joignable, 9000 non (`nc -vz -w 3`) ; `ufw status numbered` consigné ;
  - `module disable pare-feu`, en tapant `pare-feu` dans tmux (`tui.sh`) : seules les lignes `# basalith` disparaissent, `80/tcp` de l'utilisateur reste, `ssh` depuis le client répond ;
  - même chose sans UFW : `nft list table inet basalith` absent après `disable`.
- [ ] **Step 4 : Postgres jamais public (§ 9.4).**
  - `pare-feu` désactivé : `nc -vz -w 3 203-0-113-10.nip.io 5432` depuis le client échoue ; `ss -ltn` ne montre que `127.0.0.1:5432` ;
  - `BASALITH_POSTGRES_PORT="5433"` écrit à la main, puis `sudo basalith install --yes` : même contrôle sur 5433 ; `DIRECT_URL` de l'app répond (alias repointés) ; `sudo basalith backup run` réussit (`PGPORT`).
- [ ] **Step 5 : alertes (§ 9.5), mesurées dans le temps.**
  - lancer le faux service ; `alertes configurer telegram` et `discord` (valeurs de test lues dans un fichier, jamais en argument), `BASALITH_ALERTES_API_URL=http://127.0.0.1:18089` ; `module enable alertes --yes` ; `alertes test` doit donner deux requêtes ;
  - `docker stop basalith-pgbouncer` pendant 60 min réelles ; `modules.sh count` toutes les 5 min : exactement 1 requête par canal sur l'heure ;
  - `basalith alertes verifier --maintenant <+24 h 05>` : 1 rappel par canal ;
  - `docker start basalith-pgbouncer` : 0 requête à la vérification suivante, puis 1 `résolu` par canal à la seconde ;
  - envoi en échec : faux service arrêté, problème créé. `journalctl -u basalith-alertes` contient « échoué » ; `grep -rF <jeton>` et `grep -rF <webhook>` sur `journalctl -u basalith-alertes -o cat` et `/var/log/basalith` ne rendent rien ; `systemctl is-failed basalith-alertes.service` répond `inactive` ; la console et le pooler restent actifs. Le service redémarré, le message part à la vérification suivante.
- [ ] **Step 6 : upgrade avec modules désactivés (§ 9.6).**
  - `certificat`, `console` et `sauvegardes` désactivés ; `sudo basalith upgrade --file <binaire HEAD reconstruit avec une autre version> --yes` → « à jour » ;
  - la sortie ne cite ni `basalith-cert-renew.timer`, ni `basalith-console.service`, ni `basalith-backup.timer` ; `upgrade-state.json` est en `applied` ; les clés `BASALITH_MODULE_*` sont identiques avant et après (`diff`).
- [ ] **Step 7 : collecte sans console.** Console désactivée : `SELECT count(*) FROM metrics WHERE at > now() - interval '5 min'` donne entre 4 et 6, relevé deux fois à 5 min d'écart ; `sudo basalith status` affiche les mesures.
- [ ] **Step 8 :** consigner, supprimer la VM, puis commit `test(e2e): modules, certificat fourni, pare-feu, Postgres local et alertes sur VM`.
