# Installeur Basalith (v1) — plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal :** sur un VPS vierge, `sudo basalith install` vérifie les prérequis puis installe Docker, le pare-feu, le certificat TLS, Postgres 18 réglé selon la RAM, PgBouncer en TLS, la protection contre les essais de mots de passe, les sauvegardes nocturnes et la console comme service. Il affiche ensuite comment ouvrir la console. `basalith status`, `basalith doctor`, `basalith backup` et `basalith restore` complètent l'exploitation.

**Architecture :**
- **Paquets purs**, qui génèrent fichiers et commandes sans rien toucher : réglages Postgres, configuration PgBouncer, règles du pare-feu, filtre fail2ban, unités systemd. Testés par comparaison exacte.
- **Une couche système** (`internal/system`) : exécution des commandes avec masquage des secrets, et écriture atomique de fichiers avec propriétaire et droits. Tout le reste passe par elle, ce qui permet de tester les étapes avec un faux exécuteur.
- **Un orchestrateur** (`internal/install`) : les 8 étapes idempotentes, leur état mémorisé et la reprise.
- **Une interface Bubble Tea** (`internal/tui`) branchée sur l'orchestrateur par des événements. Un mode texte sans terminal sert aux scripts et aux tests.
- **Ce qui touche un vrai Postgres, PgBouncer ou une autorité ACME** est testé contre des conteneurs, avec testcontainers et Pebble.

**Tech Stack :**
- Go 1.27, plus les dépendances déjà en place : pgx v5.11.0, cobra, testcontainers v0.44.0.
- `github.com/go-acme/lego/v5` v5.6.0 pour l'ACME (HTTP-01, serveur intégré sur le port 80).
- `charm.land/bubbletea/v2` v2.1.0, `charm.land/lipgloss/v2` v2.0.6 et `charm.land/bubbles/v2` v2.2.1 pour l'interface du terminal.
- `github.com/minio/minio-go/v7` v7.4.1 pour l'envoi optionnel vers S3.
- Sur le serveur :
  - Docker Engine ;
  - `postgres:18.6` ;
  - l'image PgBouncer construite sur place depuis `deploy/pgbouncer`, embarquée dans le binaire ;
  - nftables (ou UFW s'il est actif) ;
  - fail2ban ;
  - systemd.

**Spec :** `docs/superpowers/specs/2026-11-10-basalith-design.md`. Sections concernées :
- § 5 en entier ;
- § 6, pour la dernière sauvegarde et l'option de la garder à la suppression ;
- § 7 ;
- § 8, pour Docker, PgBouncer, le réglage de Postgres, le certificat, les sauvegardes, la restauration et la version majeure ;
- § 12.

Maquette : `docs/design/maquettes/maquettes-v1.html`, écrans 6 à 9.

## Découpage de la fin de la v1

Ce plan change le découpage annoncé dans le plan 1. `upgrade` et `uninstall` passent au plan 4, avec la distribution : une mise à jour a besoin de versions publiées, et une désinstallation se teste avec elle.

- **Plan 3 (ce plan) :** `install`, `status`, `doctor`, `backup`, `restore` et `cert renew`. La console affiche la dernière sauvegarde.
- **Plan 4 :**
  - GoReleaser, cosign, SBOM, le script `curl | sh` et l'image PgBouncer publiée ;
  - `upgrade` avec retour arrière, et `uninstall` ;
  - la documentation d'installation et de dépannage, et la liste de vérification avant chaque version.

Tant que le plan 4 n'est pas fait, le binaire arrive sur le serveur par `make build-linux` puis `scp`.

## Décisions prises par ce plan (le spec les laisse au constructeur, § 12)

1. **Réseau des conteneurs : `--network host`, aucun port publié.**
   - Postgres écoute sur `127.0.0.1:5432` seulement. PgBouncer écoute sur `*:<port du pooler>`.
   - Docker ne crée aucune règle NAT, donc il ne peut pas contourner le pare-feu (spec § 7) : seules comptent les règles d'entrée de l'hôte.
   - Un test vérifie que les arguments `docker run` contiennent `--network host` et aucun `-p`/`--publish`. `doctor` vérifie les sockets en écoute.
   - Coût si c'est faux : passer à un réseau bridge, avec la chaîne `DOCKER-USER`.
2. **Pare-feu :**
   - **Si UFW est actif**, on s'y ajoute : `ufw allow 80/tcp` et `ufw allow <pooler>/tcp`.
   - **Sinon**, une table nftables à nous, `inet basalith`, avec une politique `drop` en entrée. Elle accepte :
     - `lo`, les connexions établies et ICMP/ICMPv6 ;
     - **chaque port où sshd écoute réellement**, lu avec `ss -ltnpH` ;
     - les ports 80 et du pooler ;
     - l'interface `tailscale0` et l'UDP 41641, si Tailscale est présent.
   - La table est rechargée au démarrage par `basalith-firewall.service`.
   - **Garde-fou contre le verrouillage SSH :** avant d'appliquer, on programme `systemd-run --on-active=120` qui supprime la table. Ce minuteur n'est annulé que si l'installeur, toujours vivant, confirme une connexion TCP vers son propre port SSH après application.
3. **Protection contre les essais de mots de passe :**
   - fail2ban, avec `backend = systemd`, sur le journal du conteneur PgBouncer (pilote de journaux `journald`, `CONTAINER_NAME=basalith-pgbouncer`).
   - Règles : `maxretry = 5`, `findtime = 10m`, `bantime = 1h`, `bantime.increment = true`, `banaction = nftables-multiport`, sur le seul port du pooler.
   - C'est la règle du VPS actuel, et c'est un outil éprouvé plutôt que du code maison.
4. **Image PgBouncer :**
   - construite sur le serveur (`docker build`) à partir de `deploy/pgbouncer`, embarqué dans le binaire, avec le tag `basalith/pgbouncer:<version de basalith>` ;
   - la publication et la signature viennent au plan 4 ;
   - en production, l'image est lancée avec `--user` vers un utilisateur système dédié, `--entrypoint pgbouncer`, et une configuration montée en lecture seule depuis `/etc/basalith/pgbouncer`.
5. **Séparation des droits (spec § 7, « un défaut dans l'interface web ne doit pas donner root ») :**
   - la console tourne en service systemd sous l'utilisateur `basalith`, sans être membre du groupe `docker`, avec `NoNewPrivileges` et un système de fichiers en lecture seule sauf ses deux dossiers ;
   - tout ce qui demande root se fait par des commandes lancées par root, jamais par un démon qui écoute : l'installeur, `basalith cert renew` (minuteur deux fois par jour) et `basalith backup run` (minuteur chaque nuit). Ce dernier utilise `docker exec … pg_dump` ;
   - la console lit les sauvegardes (groupe `basalith`) et peut supprimer celles d'un projet supprimé.
6. **Utilisateurs, groupes et droits :**

   | Chemin | Propriétaire | Droits | Contenu |
   |---|---|---|---|
   | `/etc/basalith/basalith.conf` | `root:basalith` | `0640` | configuration et secrets de la console |
   | `/etc/basalith/pgbouncer/` (ini, hba) | `root:root` | `0644` | |
   | `/etc/basalith/pgbouncer/userlist.txt` | `root:basalith-pgbouncer` | `0640` | |
   | `/etc/basalith/pgbouncer/aliases/` | `basalith:basalith-pgbouncer` | `2775` | dossier setgid : le moteur y remplace `projects.ini` par renommage |
   | `/etc/basalith/tls/` | `root:basalith-pgbouncer` | `0750` | |
   | `/etc/basalith/tls/privkey.pem` | | `0640` | |
   | `/etc/basalith/acme/` | `root` | `0700` | |
   | `/var/lib/basalith/postgres/` | | | monté sur `/var/lib/postgresql` : les données sont dans `/var/lib/basalith/postgres/18/docker`, disposition des images Postgres 18, prête pour `pg_upgrade` (spec § 8) |
   | `/var/lib/basalith/backups/` | `root:basalith` | `2770` | |
   | `/var/lib/basalith/install-state.json` | `root` | `0600` | |
   | `/var/log/basalith/` | `root` | `0700` | |

   `basalith-pgbouncer` est un utilisateur système sans shell, membre du seul groupe `basalith-pgbouncer`.
7. **Configuration :**
   - un seul fichier, `/etc/basalith/basalith.conf`, au format `CLÉ=valeur` compatible avec `EnvironmentFile=` de systemd ;
   - `config.Load()` le lit, puis les variables d'environnement l'emportent. Le comportement de `FromEnv` du plan 1 est conservé quand le fichier est absent ;
   - les secrets (mot de passe du superuser Postgres, `pgbouncer_auth`, `pgbouncer_admin`, clés S3) y sont générés une seule fois, puis relus à la reprise.
8. **Port du pooler joignable depuis Internet** (question ouverte du § 12) :
   - pendant les vérifications, l'installeur écoute temporairement sur le port du pooler et affiche la commande à lancer depuis l'ordinateur de l'utilisateur : `nc -vz <domaine> <port>` ;
   - il passe à ✓ dès qu'une connexion arrive depuis une adresse qui n'est ni locale ni privée ;
   - c'est une vérification non bloquante (touche `p` pour passer), sans service extérieur, et rien n'est transmis à un tiers.
9. **Port 80 joignable :** un vrai certificat est demandé à l'environnement de test (staging) de Let's Encrypt pendant les vérifications, puis jeté (spec § 5). Les échecs sont traduits en causes lisibles (pare-feu, DNS, CAA).
10. **Réglage du pooler :**
    - `max_client_conn = 1000` ;
    - `default_pool_size = 10` et `reserve_pool_size = 5` ;
    - `server_idle_timeout = 60` ;
    - côté Postgres, `max_connections = 100` ;
    - le conteneur reçoit `--ulimit nofile=4096:4096`.

    Coût si c'est faux : des projets nombreux et chargés atteignent `max_connections` ; la console signale déjà l'alerte à 80 %.
11. **Accès depuis Internet aux comptes du pooler (`auth_type = hba`) :**
    - la base d'administration `pgbouncer` n'est joignable que depuis `127.0.0.1` ;
    - toute autre connexion distante doit être en `hostssl` ;
    - TLS 1.2 au minimum (`client_tls_protocols = tlsv1.2,tlsv1.3`).
12. **Restauration :**
    - par défaut dans un nouveau projet `<base>_restore_<AAAAMMJJ>`, créé par `engine.Create`, avec un nouveau mot de passe affiché une fois ;
    - un nom trop long (plus de 41 caractères) est refusé, avec la suggestion `--into <nom>` ;
    - `--replace` exige de retaper le nom de la base. Il coupe les connexions, vide la base par `DROP DATABASE` puis la recrée pour le même rôle (le mot de passe ne change pas), puis restaure.

## Global Constraints

- Systèmes pris en charge : Ubuntu 24.04 et 26.04, Debian 12 et 13, sur amd64 et arm64 (spec § 8). Tout autre système est refusé avant la moindre modification.
- Rien n'est modifié tant qu'une vérification bloquante échoue (spec § 5, étape 1).
- **Serveur dédié (spec § 5) :** l'installeur s'arrête avant toute modification s'il trouve :
  - un programme qui écoute sur 80, 5432, le port du pooler ou 7400 ;
  - un Postgres déjà installé : paquet `postgresql*`, service `postgresql`, ou dossier `/var/lib/postgresql` non vide ;
  - un conteneur Docker existant qui n'est pas à Basalith.

  SSH et les paquets du système ne sont pas des conflits.
- **Les 8 étapes, dans cet ordre et avec ces libellés :**
  1. Docker
  2. Pare-feu
  3. Certificat TLS
  4. Postgres
  5. Pooler
  6. Protection contre les essais de mots de passe
  7. Sauvegardes
  8. Console et compte administrateur
- Chaque étape est idempotente. Son état est écrit dans `/var/lib/basalith/install-state.json` après sa réussite. Relancer `basalith install` saute les étapes faites.
- Le journal complet est `/var/log/basalith/install.log`, en `0600`.
- Un secret n'apparaît jamais dans un journal, dans un argument de commande (visible dans `ps`), ni dans un message d'erreur. Les secrets passent aux conteneurs par `--env-file` (fichier `0600` supprimé après usage) ou par des fichiers montés.
- Postgres n'est jamais joignable depuis Internet : `listen_addresses = '127.0.0.1'`. Seul le pooler l'est, et seulement en TLS 1.2 minimum (spec § 7).
- Port du pooler : 6432 par défaut. Port de la console : `127.0.0.1:7400`. Le port 443 reste fermé (spec § 7).
- **Réglage de Postgres d'après la RAM totale `R` (spec § 8) :**
  - `shared_buffers` = R/4 ;
  - `effective_cache_size` = 3R/4 ;
  - `maintenance_work_mem` = min(R/16, 2GB) ;
  - `work_mem` = max(4MB, min(64MB, R/(4·max_connections))) ;
  - `max_connections = 100` ;
  - `shared_preload_libraries = 'pg_stat_statements'` et `track_io_timing = on` ;
  - `random_page_cost = 1.1` et `effective_io_concurrency = 200` ;
  - `password_encryption = 'scram-sha-256'`.

  Valeurs écrites en MB entiers (arrondi inférieur). À partir de 64 MB, elles sont arrondies au multiple de 16 MB inférieur. L'affichage arrondit au Go le plus proche à partir de 1 GB, comme dans la maquette : « shared_buffers = 2GB · effective_cache_size = 6GB » pour 7,8 Go.
- Image Postgres épinglée : `postgres:18.6`, jamais `latest` (spec § 8). Noms des conteneurs : `basalith-postgres` et `basalith-pgbouncer`, avec `--restart unless-stopped`.
- **Certificat :**
  - ACME HTTP-01 sur le port 80, client en Go ;
  - renouvelé quand il lui reste moins de 30 jours ;
  - PgBouncer est rechargé (`RELOAD`) après chaque renouvellement.
- **Sauvegardes :**
  - chaque nuit (`OnCalendar=*-*-* 03:00:00`, `RandomizedDelaySec=30min`), un dump `pg_dump -Fc` par base de projet et pour `basalith` ;
  - conservées 14 jours. La plus récente d'une base n'est jamais supprimée ;
  - envoi optionnel vers un stockage compatible S3.
- Restauration : `basalith restore <base> [sauvegarde]`, dans une nouvelle base par défaut. `--replace` exige une confirmation tapée (spec § 8).
- **Textes de l'interface du terminal :** en français, en tutoyant, comme dans la maquette.
  - Chaque échec affiche la cause, l'action à faire (avec la commande quand c'est possible) et le chemin du journal.
  - Touches : `Entrée` revérifier, `q` quitter, `l` journal détaillé, `p` passer une vérification non bloquante.
- Les commandes qui prennent un nom exigent exactement un argument (règle du plan 1).

## Review Focus

1. **Le port SSH n'est pas 22, ou sshd écoute sur plusieurs ports, ou SSH passe par l'activation par socket de systemd (Ubuntu 24.04 et plus)** → les règles acceptent chaque port réellement écouté. Si la connexion SSH tombe quand même, le minuteur supprime la table dans les 120 s. Tests : Task 7, `TestRules_AllSSHPorts` et `TestApply_ArmsAndDisarmsRevert`.
2. **Les secrets ne fuient ni par `ps` ni par le journal :** le mot de passe Postgres, ceux de `pgbouncer_auth` et `pgbouncer_admin`, les clés S3 et le mot de passe de l'administrateur → absents des arguments de commande et du journal. Tests : Task 2, `TestExecRunner_RedactsSecrets`, et Task 13, `TestInstall_NoSecretInArgsOrLog`.
3. **Reprise après un arrêt au milieu d'une étape**, par exemple le conteneur Postgres déjà créé alors que l'étape n'est pas marquée faite → la relance termine l'étape sans erreur ni doublon, et ne régénère pas les secrets. Test : Task 13, `TestInstall_ResumeMidStep`.
4. **DNS qui pointe ailleurs, ou derrière le proxy Cloudflare** (adresses dans les plages publiées par Cloudflare) → ✗, avec un message propre à chaque cas : « nuage orange : passe en DNS only ». Test : Task 3, `TestCheckDNS_Cloudflare`.
5. **Disque plein pendant une sauvegarde** → le fichier partiel est supprimé, la sauvegarde précédente reste la « dernière », et la rotation ne supprime jamais la seule sauvegarde d'une base. Tests : Task 10, `TestRun_PartialRemovedOnError` et `TestPrune_KeepsLatest`.

---

### Task 1 : `config` — fichier de configuration

**Files :**
- Create : `internal/config/file.go`, `internal/config/file_test.go`
- Modify : `internal/config/env.go`, `internal/cli/root.go` (là où `FromEnv` est appelé)

**Interfaces :**
- Produces :
  - `const DefaultFile = "/etc/basalith/basalith.conf"`.
  - `Load(path string) (Config, error)` : lit le fichier s'il existe, puis les variables d'environnement l'emportent clé par clé. Valide comme `FromEnv`, qui devient `Load("")`.
  - `ParseFile(r io.Reader) (map[string]string, error)`.
  - `FormatFile(values map[string]string) []byte`.
  - Nouvelles clés :
    - `BASALITH_POSTGRES_PASSWORD` : lu par `backup` et `restore`, pas par la console ;
    - `BASALITH_POOLER_ADMIN_PASSWORD` ;
    - `BASALITH_BACKUP_DIR`, par défaut `/var/lib/basalith/backups` ;
    - `BASALITH_BACKUP_RETENTION_DAYS`, par défaut `14` ;
    - `BASALITH_S3_ENDPOINT`, `BASALITH_S3_BUCKET`, `BASALITH_S3_ACCESS_KEY`, `BASALITH_S3_SECRET_KEY`, `BASALITH_S3_REGION`, `BASALITH_S3_PREFIX` : tous optionnels, mais tous ou aucun (`ENDPOINT`, `BUCKET` et les deux clés).

Format, celui qu'accepte systemd :
- une ligne `CLÉ=valeur` ;
- les lignes vides et celles qui commencent par `#` sont ignorées ;
- une valeur peut être entre guillemets doubles, avec `\"` et `\\` échappés.

`FormatFile` trie les clés et met toujours la valeur entre guillemets.

- [ ] **Step 1 : tests**
  - `TestFormatParse_RoundTrip` : des valeurs avec espace, `"`, `\`, `#` et `=` reviennent identiques.
  - `TestLoad_EnvOverridesFile` : un fichier avec `BASALITH_POOLER_PORT="7000"` et l'environnement `BASALITH_POOLER_PORT=8000` donnent `8000`.
  - `TestLoad_MissingFileFallsBackToEnv` : le comportement des tests existants de `FromEnv` est inchangé.
  - `TestLoad_S3AllOrNothing` : seulement `BASALITH_S3_BUCKET` donne une erreur qui nomme les clés manquantes.
  - `TestParseFile_RejectsGarbage` : une ligne sans `=` donne une erreur avec son numéro de ligne, sans afficher la valeur.
- [ ] **Step 2 : `go test ./internal/config/`** — attendu : échec.
- [ ] **Step 3 : implémenter.** Les commandes de la CLI appellent `config.Load(config.DefaultFile)`.
- [ ] **Step 4 : `go test ./internal/config/ ./internal/cli/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(config): fichier /etc/basalith/basalith.conf`.

### Task 2 : `internal/system` — commandes et fichiers

**Files :**
- Create : `internal/system/runner.go`, `internal/system/runner_test.go`, `internal/system/files.go`, `internal/system/files_test.go`, `internal/system/systemtest/fake.go`

**Interfaces :**
- Produces :
  - `type Cmd struct { Name string; Args []string; Stdin io.Reader; Env []string; Secrets []string; Dir string }`.
  - `type Result struct { Stdout, Stderr []byte; ExitCode int }`.
  - `type Runner interface { Run(ctx context.Context, c Cmd) (Result, error) }`. Un code de sortie non nul donne une `*ExitError{Cmd string; Code int; Stderr string}`, dont les champs sont déjà masqués.
  - `NewExecRunner(log io.Writer) Runner` : journalise `$ <commande masquée>`, la durée, le code de sortie, et les 20 dernières lignes de stderr, masquées. Chaque chaîne de `Secrets` est remplacée par `••••`.
  - `type Files struct { Root string }` : préfixe pour les tests, `""` en production.
  - `(Files) Write(path string, data []byte, perm fs.FileMode, owner, group string) error` : écriture atomique (fichier temporaire dans le même dossier, `fsync`, `chown`, `chmod`, renommage), puis `fsync` du dossier.
  - `(Files) MkdirAll(path string, perm fs.FileMode, owner, group string) error`.
  - `(Files) Read(path string) ([]byte, error)`.
  - `(Files) Remove(path string) error`.
  - `owner`/`group` vides : propriétaire inchangé. Avec `Root != ""`, le `chown` est sauté et seuls les droits sont vérifiés, pour que les tests tournent sans root.
  - `systemtest.Fake` : un `Runner` qui enregistre chaque `Cmd` et répond selon des règles `On(prefix string, Result, error)`. Une commande sans règle fait échouer le test qui l'appelle, avec un message qui la nomme.

- [ ] **Step 1 : tests**
  - `TestExecRunner_RedactsSecrets` : `sh -c 'echo s3cr3t >&2; exit 3'` avec `Secrets: ["s3cr3t"]` → le journal et `ExitError.Stderr` contiennent `••••` et jamais `s3cr3t`. Le code vaut 3.
  - `TestExecRunner_Stdin` : `cat` reçoit `Stdin` et le renvoie dans `Stdout`.
  - `TestFiles_WriteAtomicAndPerm` : sous `t.TempDir()`, le fichier a les droits `0640`, et aucun fichier temporaire ne reste, y compris quand l'écriture échoue sur un dossier en lecture seule.
  - `TestFake_UnknownCommandFails`.
- [ ] **Step 2 : `go test ./internal/system/...`** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : `go test ./internal/system/...`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(system): exécution masquée et écriture atomique`.

### Task 3 : `internal/hostcheck` — vérifications préalables (sauf ports 80 et pooler)

**Files :**
- Create : `internal/hostcheck/check.go`, `internal/hostcheck/os.go`, `internal/hostcheck/conflicts.go`, `internal/hostcheck/dns.go`, `internal/hostcheck/net.go`, ainsi que leurs `_test.go` et `testdata/`

**Interfaces :**
- Consumes : `system.Runner`, `system.Files`.
- Produces :
  - `type Status int` : `Pending`, `OK`, `Failed`, `Skipped`.
  - `type Result struct { ID, Title, Detail, Fix string; Status Status; Blocking bool }`. `Detail` est la ligne affichée. `Fix` est l'action à faire, avec la commande si possible.
  - `type Host struct { Runner system.Runner; Files system.Files; Resolver Resolver; Interfaces func() ([]net.Addr, error) }`.
  - `type Resolver interface { LookupIP(ctx context.Context, network, host string) ([]net.IP, error) }`.
  - Les vérifications :
    - `(Host) System(ctx) Result` : lit `/etc/os-release`, puis l'architecture, les cœurs, la RAM et le disque libre de `/var/lib`. Le titre vaut `Système`, et le détail par exemple `Ubuntu 26.04 · 4 cœurs · 7,8 Go RAM · 76 Go libres`.
    - `(Host) Dedicated(ctx, ports []int) Result` : le titre vaut `Serveur dédié`. Une réussite donne `aucun Postgres, aucun service sur 80, 5432, 6432`.
    - `(Host) Docker(ctx) Result` : `absent → sera installé` est un OK non bloquant. Une version présente mais inférieure à 24 donne un échec bloquant.
    - `(Host) DNS(ctx, domain string) Result`.
  - `PublicIPs(ifaces []net.Addr) []net.IP` : les adresses globales unicast, hors adresses privées, CGNAT, lien local et Tailscale.
  - `SSHPorts(ctx, r system.Runner) ([]int, error)` : lit `ss -ltnpH` et garde les sockets dont le processus est `sshd` ou `systemd` avec le service `ssh.socket`. Repli sur `sshd -T`, puis sur 22.
  - `Tailscale(ctx, r system.Runner) (ip4 string, dnsName string, ok bool)` : lit `tailscale status --json`, avec `Self.TailscaleIPs[0]` et `Self.DNSName` sans le point final.

**Seuils de `System` :**
- **bloquant :** 1 cœur, 1 GiB de RAM, 10 GiB libres ;
- **avertissement non bloquant :** moins de 2 GiB de RAM.

Un système hors liste est bloquant, avec le détail `Debian 11 n'est pas pris en charge (Ubuntu 24.04, 26.04, Debian 12, 13)`.

**`Dedicated` :**
- **ports :** lit `ss -ltnH`. Le détail nomme le port et le processus (`nginx écoute sur 80`), et `Fix` vaut `Arrête-le (sudo systemctl disable --now nginx) ou utilise un autre serveur.` ;
- **Postgres déjà installé :** cherché avec `dpkg-query -W -f='${Package}\n' 'postgresql*'`, `systemctl is-active postgresql`, ou un dossier `/var/lib/postgresql` non vide ;
- **conteneurs étrangers :** si Docker est présent, `docker ps -a --format '{{.Names}}'`. Tout nom autre que `basalith-postgres` et `basalith-pgbouncer` est un conflit.

**`DNS` :**
- les enregistrements A et AAAA doivent tous appartenir à `PublicIPs`, et il en faut au moins un A ;
- si une adresse est dans les plages Cloudflare, le détail vaut `db.exemple.com passe par le proxy Cloudflare (nuage orange)` et `Fix` vaut `Passe l'enregistrement en « DNS only » (nuage gris), puis appuie sur Entrée.` Les plages sont copiées dans `testdata/` et codées en dur dans `dns.go`, avec leur date ;
- si aucun enregistrement n'existe, `Fix` donne l'enregistrement exact : `A  db.exemple.com → <IP>` ;
- si l'enregistrement pointe vers une autre IP, le détail nomme les deux adresses.

- [ ] **Step 1 : tests**, avec `systemtest.Fake` et des fichiers dans `testdata/` :
  - `TestSystem_Supported` : les quatre `os-release` passent. `debian-11` et `centos` sont refusés, avec le message exact.
  - `TestSystem_Thresholds` : 768 MiB de RAM est bloquant. 1,5 GiB est OK, avec l'avertissement.
  - `TestDedicated_PortBusy` : une sortie `ss` contenant `users:(("nginx",pid=1,fd=6))` sur `0.0.0.0:80` donne un échec, avec le détail et le `Fix` exacts.
  - `TestDedicated_ExistingPostgres` et `TestDedicated_ForeignContainer`.
  - `TestDedicated_SSHIsNotAConflict` : sshd sur 22 et 2222 ne fait pas échouer la vérification.
  - `TestCheckDNS_OK`, `TestCheckDNS_Missing`, `TestCheckDNS_WrongIP` et `TestCheckDNS_Cloudflare` (avec `104.16.1.1`).
  - `TestPublicIPs_FiltersPrivate` : `10.x`, `100.64.x`, `fe80::` et `fd7a:115c:a1e0::` sont exclus.
  - `TestSSHPorts_SocketActivated` : une ligne `ss` avec `users:(("systemd",pid=1,fd=50))` sur `*:2222`, plus `systemctl show ssh.socket -p Listen` qui contient `[::]:2222`, donnent `[2222]`.
  - `TestTailscale_Parse`.
- [ ] **Step 2 : `go test ./internal/hostcheck/`** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : `go test ./internal/hostcheck/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(hostcheck): système, serveur dédié, Docker et DNS`.

### Task 4 : `internal/acme` — certificat, test réel du port 80, renouvellement

**Files :**
- Create : `internal/acme/acme.go`, `internal/acme/explain.go`, `internal/acme/acme_test.go`, `internal/acme/integration_test.go`

**Interfaces :**
- Consumes : `system.Files`.
- Produces :
  - `type Options struct { Directory string; CACertPEM []byte; Email string; AccountDir string; HTTPPort string }`.
    - `Directory` vaut par défaut `lego.LEDirectoryProduction`. `const StagingDirectory = lego.LEDirectoryStaging`.
    - `CACertPEM` sert seulement aux tests (Pebble).
    - `HTTPPort` vaut `"80"` par défaut.
  - `Obtain(ctx, o Options, domain string) (certPEM, keyPEM []byte, notAfter time.Time, err error)` : le compte ACME est créé ou relu dans `AccountDir` (clé `0600`), avec HTTP-01 et un serveur intégré sur `:HTTPPort`.
  - `CheckReachable(ctx, o Options, domain string) error` : `Obtain` sur `StagingDirectory` (ou sur `o.Directory` s'il est fourni). Le certificat est jeté.
  - `Explain(err error) (detail, fix string)` : traduit les erreurs ACME :
    - **connexion refusée ou délai dépassé** → `injoignable depuis Internet` et `Ouvre 80/tcp dans le pare-feu de ton hébergeur, puis appuie sur Entrée.` ;
    - **NXDOMAIN ou mauvaise IP** → message DNS ;
    - **CAA** → `un enregistrement CAA interdit Let's Encrypt` ;
    - **limite de débit** → `Let's Encrypt limite les demandes : réessaie dans une heure`.
  - `Install(f system.Files, dir string, certPEM, keyPEM []byte) error` : écrit `fullchain.pem` en `0644` et `privkey.pem` en `0640 root:basalith-pgbouncer`, de façon atomique.
  - `NeedsRenewal(certPEM []byte, now time.Time) (bool, time.Time, error)` : vrai s'il reste moins de 30 jours.

- [ ] **Step 1 : tests**
  - `TestNeedsRenewal` : 31 jours restants donne faux, 29 jours donne vrai.
  - `TestExplain` : un cas par famille d'erreur, avec des erreurs `acme.ProblemDetails` construites à la main.
  - `TestInstall_Perms`.
  - `TestObtain_Pebble` (intégration, sautée avec `-short`) :
    - démarrer `ghcr.io/letsencrypt/pebble` et `ghcr.io/letsencrypt/pebble-challtestsrv` avec testcontainers, à des versions épinglées publiées depuis au moins deux semaines ;
    - le défi doit résoudre le domaine vers l'hôte de test ;
    - obtenir un certificat, vérifier que `NotAfter` est dans le futur et que le compte est réutilisé au second appel (un seul fichier de compte) ;
    - `CheckReachable` sur un port où rien n'écoute donne une erreur que `Explain` classe « injoignable ».
- [ ] **Step 2 : `go test ./internal/acme/`** — attendu : échec.
- [ ] **Step 3 : implémenter avec lego v5.6.0.**
- [ ] **Step 4 : `go test ./internal/acme/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(acme): certificat HTTP-01 et test réel du port 80`.

### Task 5 : `internal/pgsetup` — Postgres réglé et son conteneur

**Files :**
- Create : `internal/pgsetup/tune.go`, `internal/pgsetup/tune_test.go`, `internal/pgsetup/container.go`, `internal/pgsetup/container_test.go`, `internal/pgsetup/integration_test.go`

**Interfaces :**
- Consumes : `system.Runner`, `system.Files`.
- Produces :
  - `type Tuning struct { SharedBuffersMB, EffectiveCacheMB, MaintenanceWorkMemMB, WorkMemMB, MaxConnections int }`.
  - `Tune(ramBytes uint64) Tuning`, selon la formule des Global Constraints.
  - `(Tuning) Conf() []byte` : le fichier `basalith.conf` de Postgres. Il contient les valeurs ci-dessus, plus `listen_addresses = '127.0.0.1'`, `port = 5432` et les réglages fixes des Global Constraints, ainsi que `log_line_prefix = '%m [%p] %q%u@%d '`.
  - `(Tuning) Summary() string` : `shared_buffers = 2GB · effective_cache_size = 6GB`.
  - `const Image = "postgres:18.6"` et `const Container = "basalith-postgres"`.
  - `RunArgs(confPath, dataDir, envFile string, shmMB int) []string`. Les arguments de `docker run` :

    ```
    run -d --name basalith-postgres --restart unless-stopped --network host
    --shm-size <shmMB>m --env-file <envFile>
    -v <dataDir>:/var/lib/postgresql
    -v <confPath>:/etc/postgresql/basalith.conf:ro
    postgres:18.6 -c config_file=/etc/postgresql/basalith.conf
    ```

    `shmMB` vaut 256, ou 25 % de la RAM si c'est moins.
  - `Ensure(ctx, r system.Runner, f system.Files, t Tuning, superPassword string) error`, idempotente :
    - écrit le fichier de configuration ;
    - crée le conteneur s'il n'existe pas. Le fichier d'environnement contient `POSTGRES_PASSWORD` et `POSTGRES_INITDB_ARGS=--locale-provider=icu --icu-locale=<locale>` ; il est en `0600` et supprimé à la fin ;
    - le démarre s'il est arrêté ;
    - attend que `docker exec basalith-postgres pg_isready -h 127.0.0.1` réussisse, au plus 120 s ;
    - en cas d'échec, récupère les 30 dernières lignes de `docker logs` et en extrait la cause : `No space left on device` donne la cause « disque plein », avec le `Fix` de la maquette.

  Le fichier de configuration complet sert de `config_file`. Il contient aussi `hba_file = '/var/lib/postgresql/18/docker/pg_hba.conf'` et `data_directory = '/var/lib/postgresql/18/docker'`.

- [ ] **Step 1 : tests**
  - `TestTune_Table` :

    | RAM | shared_buffers | effective_cache_size | maintenance_work_mem | work_mem |
    |---|---|---|---|---|
    | 1 GiB | 256MB | 768MB | 64MB | 4MB |
    | 7,8 GiB (8 375 000 000 o) | 1984MB | 5984MB | 496MB | 19MB |
    | 64 GiB | 16384MB | 49152MB | 2048MB | 64MB |

    Le `Summary` pour 7,8 GiB vaut exactement `shared_buffers = 2GB · effective_cache_size = 6GB`.
  - `TestRunArgs_HostNetworkNoPublish` : les arguments contiennent `--network host`, et aucun ne commence par `-p` ou `--publish`. Aucun ne contient le mot de passe.
  - `TestEnsure_Idempotent` (avec `Fake`) : si `docker inspect` montre le conteneur en marche, il n'y a ni `docker run` ni réécriture de l'environnement.
  - `TestEnsure_DiskFullExplained`.
  - `TestConf_AcceptedByPostgres` (intégration) : démarrer `postgres:18.6` avec testcontainers et le fichier généré pour 2 GiB. Vérifier `SHOW shared_buffers` = `512MB`, `SHOW shared_preload_libraries` = `pg_stat_statements`, et `CREATE EXTENSION pg_stat_statements` qui réussit. Le réseau du conteneur de test reste celui de testcontainers : seul le fichier est testé, pas `--network host`.
- [ ] **Step 2 : `go test ./internal/pgsetup/`** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : `go test ./internal/pgsetup/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(pgsetup): réglage selon la RAM et conteneur Postgres`.

### Task 6 : `internal/poolersetup` — PgBouncer en TLS et son conteneur

**Files :**
- Create : `internal/poolersetup/config.go`, `internal/poolersetup/config_test.go`, `internal/poolersetup/container.go`, `internal/poolersetup/container_test.go`, `internal/poolersetup/integration_test.go`, `deploy/embed.go` (`//go:embed pgbouncer`)
- Modify : `internal/testenv/stack.go` (option `TLS bool` pour l'intégration)

**Interfaces :**
- Consumes : `system.Runner`, `system.Files`, et `engine.Bootstrap` pour l'intégration.
- Produces :
  - `type Config struct { Port int; CertFile, KeyFile string; MaxClientConn, DefaultPoolSize, ReservePoolSize int }`.
  - `(Config) Ini() []byte` :
    - `[databases]` contient `%include /etc/pgbouncer/aliases/projects.ini` et `* = host=127.0.0.1 port=5432` ;
    - `[pgbouncer]` contient :
      - `listen_addr = *` et `listen_port = <Port>` ;
      - `auth_type = hba`, `auth_hba_file = /etc/pgbouncer/hba.conf` et `auth_file = /etc/pgbouncer/userlist.txt` ;
      - `auth_user = pgbouncer_auth`, `auth_dbname = postgres` et `auth_query = SELECT usename, passwd FROM pgbouncer.get_auth($1)` ;
      - `pool_mode = transaction` et `max_prepared_statements = 200` ;
      - `admin_users = pgbouncer_admin` ;
      - `client_tls_sslmode = allow`, `client_tls_cert_file`, `client_tls_key_file` et `client_tls_protocols = tlsv1.2,tlsv1.3` ;
      - les valeurs de pool de la décision 10.
  - `HBA() []byte`, exactement, dans cet ordre :

    ```
    host    pgbouncer  pgbouncer_admin  127.0.0.1/32  scram-sha-256
    host    pgbouncer  all              0.0.0.0/0     reject
    host    pgbouncer  all              ::/0          reject
    hostssl all        all              0.0.0.0/0     scram-sha-256
    hostssl all        all              ::/0          scram-sha-256
    ```

  - `Userlist(authPassword, adminPassword string) []byte`, au même format que `deploy/pgbouncer/entrypoint.sh`.
  - `const Container = "basalith-pgbouncer"` et `ImageTag(version string) string` → `basalith/pgbouncer:<version>`.
  - `BuildImage(ctx, r system.Runner, tag string) error` : extrait `deploy.PgBouncer` dans un dossier temporaire, puis `docker build -t <tag> <dir>`. Ne fait rien si `docker image inspect <tag>` réussit.
  - `RunArgs(tag string, uid, gid int, confDir, tlsDir string) []string` : `--network host`, `--restart unless-stopped`, `--log-driver journald`, `--ulimit nofile=4096:4096`, `--user <uid>:<gid>`, `--entrypoint pgbouncer`, `-v <confDir>:/etc/pgbouncer:ro`, `-v <tlsDir>:/etc/basalith/tls:ro`, puis le chemin `/etc/pgbouncer/pgbouncer.ini`. Le dossier `aliases/` est dans `confDir`.
  - `Ensure(ctx, r, f, c Config, version string, authPassword, adminPassword string) error`, idempotente : écrit les fichiers, construit l'image, crée ou démarre le conteneur, puis attend que le port réponde (au plus 30 s).
  - `Reload(ctx, adminDSN string) error` : envoie `RELOAD` à la console d'administration.

- [ ] **Step 1 : tests**
  - `TestHBA_Exact` et `TestIni_Golden` : comparaison avec `testdata/pgbouncer.ini`.
  - `TestRunArgs_HostNetworkNoPublish`, `TestRunArgs_JournaldAndUser`.
  - `TestBuildImage_SkipsWhenPresent` (`Fake`).
  - **Intégration (`TestPooler_TLS`)**, avec l'image construite depuis l'embarqué, une CA de test et un certificat pour `localhost` générés par `crypto/x509` dans le test, et une pile testenv (Postgres et pooler sur le même réseau Docker) :
    - un rôle de projet se connecte avec `sslmode=verify-full` et la CA de test ;
    - le même rôle avec `sslmode=disable` est refusé ;
    - `pgbouncer_admin` depuis l'hôte de test, une adresse qui n'est pas 127.0.0.1 dans le conteneur, est refusé, même en TLS ;
    - `pgbouncer_admin` depuis l'intérieur du conteneur, en `127.0.0.1`, est accepté (`docker exec … psql` n'existe pas dans l'image : lancer le test admin depuis un conteneur `postgres:18.6` qui partage le réseau du pooler, avec `--network container:<pooler>`) ;
    - un superuser est refusé (règle du plan 1) ;
    - un client en TLS 1.1 forcé est refusé ;
    - `RELOAD` après un changement de certificat : la nouvelle chaîne est servie.
- [ ] **Step 2 : `go test ./internal/poolersetup/`** — attendu : échec.
- [ ] **Step 3 : implémenter.** Le paquet `deploy` n'exporte que `var PgBouncer embed.FS`.
- [ ] **Step 4 : `go test ./internal/poolersetup/ ./internal/engine/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(poolersetup): PgBouncer en TLS, admin en local seulement`.

### Task 7 : `internal/firewall` — règles et application sans se verrouiller

**Files :**
- Create : `internal/firewall/rules.go`, `internal/firewall/rules_test.go`, `internal/firewall/apply.go`, `internal/firewall/apply_test.go`, `internal/firewall/testdata/basalith.nft`

**Interfaces :**
- Consumes : `system.Runner`, `system.Files`, `hostcheck.SSHPorts`.
- Produces :
  - `type Spec struct { SSHPorts []int; PoolerPort int; Tailscale bool }`.
  - `(Spec) Nft() []byte` : la table `inet basalith`, avec une chaîne `input` (`type filter hook input priority 0; policy drop;`) et, dans l'ordre :
    1. `iif lo accept`
    2. `ct state established,related accept`
    3. `ct state invalid drop`
    4. `meta l4proto { icmp, ipv6-icmp } accept`
    5. `tcp dport { <ssh> } accept`
    6. `tcp dport { 80, <pooler> } accept`
    7. si Tailscale : `iifname "tailscale0" accept` et `udp dport 41641 accept`

    La première ligne du fichier est `table inet basalith; delete table inet basalith;`, pour que le rechargement soit idempotent.
  - `Mode(ctx, r system.Runner) (string, error)` : `"ufw"` si `ufw status` affiche `Status: active`, sinon `"nftables"`.
  - `Apply(ctx, r system.Runner, f system.Files, s Spec, probe func(ctx context.Context) error) error` :
    - **en mode `ufw` :** `ufw allow 80/tcp` et `ufw allow <pooler>/tcp`, sans rien d'autre ;
    - **en mode `nftables` :**
      1. écrire `/etc/basalith/firewall.nft` ;
      2. armer `systemd-run --unit=basalith-firewall-revert --on-active=120 nft delete table inet basalith` ;
      3. `nft -f` ;
      4. `probe`, qui ouvre une connexion TCP vers `127.0.0.1:<premier port SSH>` puis vers l'IP publique sur ce port ;
      5. si elle réussit : `systemctl stop basalith-firewall-revert.timer`, et installer et activer `basalith-firewall.service` ;
      6. si elle échoue : `nft delete table inet basalith` tout de suite, puis renvoyer une erreur dont `Fix` explique le cas.
  - `Unit() []byte` : `basalith-firewall.service`, de type oneshot, avec `After=network-pre.target`, `ExecStart=/usr/sbin/nft -f /etc/basalith/firewall.nft` et `WantedBy=multi-user.target`.

- [ ] **Step 1 : tests**
  - `TestRules_Golden` : comparaison avec `testdata/basalith.nft`.
  - `TestRules_AllSSHPorts` : `[22, 2222]` donne `tcp dport { 22, 2222 } accept`.
  - `TestRules_NoSSHPortsRefused` : `Nft` refuse une `Spec` sans port SSH, par une erreur renvoyée par `Validate()`, appelée par `Apply`.
  - `TestApply_ArmsAndDisarmsRevert` (`Fake`) : l'ordre exact des commandes est armer, `nft -f`, probe OK, `stop`. Avec une probe en échec : armer, `nft -f`, `nft delete table`, puis l'erreur.
  - `TestApply_UFWMode` : aucune commande `nft`.
  - `TestNft_Syntax` (intégration, sautée si Docker est absent) : `nft -c -f` sur le fichier généré, dans un conteneur `debian:13` qui a `nftables`, lancé avec `--cap-add NET_ADMIN`.
- [ ] **Step 2 : `go test ./internal/firewall/`** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : `go test ./internal/firewall/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(firewall): nftables ou UFW, avec retour arrière automatique`.

### Task 8 : `internal/guard` — fail2ban sur le pooler

**Files :**
- Create : `internal/guard/fail2ban.go`, `internal/guard/fail2ban_test.go`, `internal/guard/integration_test.go`

**Interfaces :**
- Consumes : `system.Runner`, `system.Files`, `testenv`.
- Produces :
  - `Filter() []byte` : `/etc/fail2ban/filter.d/basalith-pgbouncer.conf`, avec `[Definition]`, `failregex` et `journalmatch = CONTAINER_NAME=basalith-pgbouncer`.
  - `Jail(poolerPort int) []byte` : `/etc/fail2ban/jail.d/basalith.conf`, avec `[basalith-pgbouncer]`, `enabled = true`, `backend = systemd`, `filter = basalith-pgbouncer`, `port = <pooler>`, `maxretry = 5`, `findtime = 10m`, `bantime = 1h`, `bantime.increment = true`, `bantime.maxtime = 1w` et `banaction = nftables-multiport`.
  - `FailRegex []string` : les expressions de `failregex`, exportées pour le test.
  - `Ensure(ctx, r, f, poolerPort int) error` :
    - `apt-get install -y fail2ban python3-systemd` ;
    - écrire les deux fichiers ;
    - `fail2ban-client reload`, ou `systemctl enable --now fail2ban` si le service est arrêté ;
    - vérifier `fail2ban-client status basalith-pgbouncer`.

- [ ] **Step 1 : tests**
  - `TestFailRegex_RealPgBouncerLines` (intégration) :
    - avec la pile testenv, provoquer un mauvais mot de passe, un rôle inconnu et un superuser refusé ;
    - lire `docker logs` du pooler ;
    - pour chaque ligne d'échec, remplacer `<HOST>` par `(?P<host>\S+)` comme le fait fail2ban : la regex doit capturer exactement l'IP du client ;
    - une connexion réussie ne doit être capturée par aucune regex.
  - `TestFailRegex_NoUserControlledHost` : une ligne fabriquée avec le nom d'utilisateur `x@1.2.3.4:5` ne doit pas donner `1.2.3.4`. Les regex sont ancrées sur la partie du message que PgBouncer écrit lui-même.
  - `TestJail_Exact`.
- [ ] **Step 2 : `go test ./internal/guard/`** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : `go test ./internal/guard/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(guard): bannissement fail2ban sur le pooler`.

### Task 9 : `internal/units` — Docker, utilisateurs, dossiers et services systemd

**Files :**
- Create : `internal/units/units.go`, `internal/units/units_test.go`, `internal/units/layout.go`, `internal/units/layout_test.go`, `internal/units/docker.go`, `internal/units/docker_test.go`, `internal/units/testdata/*.service`, `*.timer`

**Interfaces :**
- Consumes : `system.Runner`, `system.Files`.
- Produces :
  - `EnsureDocker(ctx, r, f, osID, codename string) (detail string, err error)` : l'étape 1. Si `docker version --format '{{.Server.Version}}'` donne 24 ou plus, rien n'est fait et le détail vaut `Docker <version> déjà présent`. Sinon, la méthode de la documentation Docker pour Debian et Ubuntu :
    - `apt-get install -y ca-certificates curl` ;
    - la clé `https://download.docker.com/linux/<ubuntu|debian>/gpg` dans `/etc/apt/keyrings/docker.asc` ;
    - la source `/etc/apt/sources.list.d/docker.sources` pour `<codename>` ;
    - `apt-get update`, puis `apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin`, puis `systemctl enable --now docker`.

    Si le dépôt Docker ne publie pas encore ce `codename` (`apt-get update` signale l'absence du fichier `Release` pour cette source), la source est retirée et on installe le paquet `docker.io` de la distribution, à condition qu'il soit en version 24 ou plus. Sinon, l'étape échoue, avec la cause et le `Fix`. Toutes les commandes `apt-get` tournent avec `DEBIAN_FRONTEND=noninteractive`.
  - `EnsureUsers(ctx, r) (basalithUID, pgbouncerUID, pgbouncerGID int, err error)` : `useradd --system --no-create-home --shell /usr/sbin/nologin` pour `basalith` et `basalith-pgbouncer`, s'ils n'existent pas.
  - `EnsureLayout(ctx, f system.Files) error` : crée les dossiers du tableau de la décision 6, avec leurs droits.
  - Les unités :
    - `ConsoleUnit() []byte` : `basalith-console.service` ;
    - `CertRenewUnits() (service, timer []byte)` : `basalith-cert-renew.*`, avec `OnCalendar=*-*-* 03,15:17:00` et `RandomizedDelaySec=1h` ;
    - `BackupUnits() (service, timer []byte)` : `basalith-backup.*`, avec la planification des Global Constraints et `Persistent=true`.
  - `EnableNow(ctx, r, units ...string) error` : `systemctl daemon-reload`, puis `systemctl enable --now`.

Contenu imposé de `basalith-console.service` :

```
[Unit]
Description=Console Basalith
After=network-online.target docker.service tailscaled.service
Wants=network-online.target

[Service]
User=basalith
Group=basalith
EnvironmentFile=/etc/basalith/basalith.conf
ExecStart=/usr/local/bin/basalith console
Restart=on-failure
RestartSec=5
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ReadWritePaths=/etc/basalith/pgbouncer/aliases /var/lib/basalith/backups
CapabilityBoundingSet=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
SystemCallFilter=@system-service
LockPersonality=yes
MemoryDenyWriteExecute=yes

[Install]
WantedBy=multi-user.target
```

Si l'adresse Tailscale n'est pas encore montée au démarrage, `basalith console` réessaie de s'y attacher toutes les 5 s pendant 2 min, puis continue avec les adresses qui ont fonctionné, en le signalant dans le journal. C'est une modification de `console.Serve`, à faire dans cette tâche avec son test.

- [ ] **Step 1 : tests**
  - `TestUnits_Golden` : une comparaison exacte par unité.
  - `TestEnsureLayout_Perms` : sous `Root`, chaque dossier a les droits du tableau, y compris le bit setgid de `aliases/` et de `backups/`.
  - `TestEnsureUsers_Idempotent` (`Fake`) : `id -u basalith` réussit, donc pas de `useradd`.
  - `TestEnsureDocker_AlreadyPresent`, `TestEnsureDocker_OfficialRepo` (l'ordre exact des commandes pour `ubuntu`/`noble`), `TestEnsureDocker_FallbackDistroPackage` et `TestEnsureDocker_TooOldFails`.
  - `TestServe_RetriesLateAddress` (dans `internal/console`) : une adresse qui ne se lie qu'au troisième essai finit par écouter. Une adresse qui ne se lie jamais est abandonnée après le délai, et les autres adresses continuent de servir.
- [ ] **Step 2 : `go test ./internal/units/ ./internal/console/`** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : `go test ./internal/units/ ./internal/console/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(units): utilisateurs, dossiers et services systemd`.

### Task 10 : `internal/backup` — sauvegardes, rotation, S3, `basalith backup`

**Files :**
- Create : `internal/backup/backup.go`, `internal/backup/backup_test.go`, `internal/backup/s3.go`, `internal/backup/s3_test.go`, `internal/backup/integration_test.go`, `internal/cli/backup.go`, `internal/cli/backup_test.go`

**Interfaces :**
- Consumes : `system.Runner`, `config.Config`, et `engine.Engine.List` pour la liste des projets.
- Produces :
  - `type Backup struct { DB string; Path string; Time time.Time; Size int64 }`.
  - Fichiers : `<dir>/<db>/<db>-<AAAAMMJJTHHMMSSZ>.dump`, en `0640 root:basalith`. Chaque sous-dossier `<dir>/<db>` est créé en `2770 root:basalith`, pour que la console puisse en supprimer le contenu.
  - `Run(ctx, r system.Runner, dir string, dbs []string, now time.Time) ([]Backup, error)` :
    - pour chaque base, `docker exec basalith-postgres pg_dump -Fc -U postgres -d <db>`. La sortie va dans `<fichier>.partial`, suivi d'un `fsync` et d'un renommage ;
    - en cas d'erreur, le `.partial` est supprimé et la base suivante est quand même sauvegardée ;
    - l'erreur renvoyée regroupe les bases en échec.
  - `List(dir, db string) ([]Backup, error)` : du plus récent au plus ancien. Les `.partial` sont ignorés.
  - `Latest(dir, db string) (Backup, bool, error)`.
  - `Prune(dir string, retention time.Duration, now time.Time) ([]string, error)` : supprime ce qui est plus vieux que la rétention, sauf la plus récente sauvegarde de chaque base.
  - `RemoveAll(dir, db string) error` : appelé par la console quand on choisit de ne pas garder les sauvegardes.
  - `type Uploader interface { Upload(ctx, b Backup) error }`, et `NewS3(c config.Config) (Uploader, error)`, avec minio-go v7.4.1 et la clé `<prefix>/<db>/<fichier>`. L'envoi a lieu après une sauvegarde locale réussie. Un échec d'envoi est journalisé et rend le code de sortie non nul, sans supprimer le fichier local.
  - Commandes :
    - `basalith backup run` : sauvegarde toutes les bases des projets plus `basalith`, puis `Prune`, puis l'envoi S3. Code 0 seulement si tout a réussi ;
    - `basalith backup list [<base>]` : tableau `BASE  DATE  TAILLE`, avec `formatSize` du plan 1.

- [ ] **Step 1 : tests**
  - `TestPrune_KeepsLatest` : avec une seule sauvegarde vieille de 30 jours, elle est gardée. Avec des sauvegardes de 1, 13, 15 et 30 jours, seules celles de 15 et 30 jours sont supprimées.
  - `TestRun_PartialRemovedOnError` (`Fake`) : `pg_dump` sort avec le code 1 pour `a` → pas de fichier `a`, aucun `.partial` qui reste. `b` est sauvegardée, et l'erreur nomme `a`.
  - `TestList_IgnoresPartialAndForeignFiles`.
  - `TestDump_Restorable` (intégration) : avec testcontainers `postgres:18.6`, créer une table et une ligne, `Run` en passant par `docker exec` sur le conteneur de test (l'exécuteur réel avec un nom de conteneur paramétrable), puis `pg_restore --list` sur le fichier, qui réussit.
  - `TestS3_Upload` (intégration) : contre `minio/minio` à une version épinglée publiée depuis au moins deux semaines, l'objet existe sous la bonne clé.
  - `TestBackupCommand_ExitCode` : une base en échec donne un code 1, avec la liste des échecs sur stderr.
- [ ] **Step 2 : `go test ./internal/backup/ ./internal/cli/`** — attendu : échec.
- [ ] **Step 3 : implémenter.** Le nom du conteneur vient d'un champ `Container string`, `basalith-postgres` par défaut, pour que les tests visent leur propre conteneur.
- [ ] **Step 4 : `go test ./internal/backup/ ./internal/cli/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(backup): sauvegardes nocturnes, rotation et envoi S3`.

### Task 11 : `basalith restore`

**Files :**
- Create : `internal/backup/restore.go`, `internal/backup/restore_test.go`, `internal/cli/restore.go`, `internal/cli/restore_test.go`
- Modify : `internal/engine/projects.go` (ajouter `Recreate`)

**Interfaces :**
- Consumes : `engine.Engine.Create` (plan 1), `backup.List` et `backup.Latest`.
- Produces :
  - `(*Engine) Recreate(ctx, name string) error` : pour `--replace`. Sous le verrou du moteur, il coupe les connexions (`pg_terminate_backend` et `KILL` de l'alias dans PgBouncer), puis `DROP DATABASE` et `CREATE DATABASE` avec les mêmes options que `Create`, pour le même rôle (owner). Il réactive `pg_stat_statements` et refait les `REVOKE`. Le rôle et son mot de passe ne changent pas. Il refuse ce qui n'est pas un projet (`ErrNotAProject`).
  - `RestoreNames(base string, now time.Time) (string, error)` : `<base>_restore_<AAAAMMJJ>`, ou `engine.ErrInvalidName` avec la suggestion `--into`.
  - `Restore(ctx, r system.Runner, b Backup, target, owner string) error` : `docker exec -i basalith-postgres pg_restore --no-owner --role=<owner> --exit-on-error -U postgres -d <target>`, avec le fichier sur l'entrée standard.
  - Commande : `basalith restore <base> [<fichier ou date AAAAMMJJ>] [--into <nom>] [--replace]`. Le comportement est celui de la décision 12. La confirmation de `--replace` affiche `Tape <base> pour remplacer la base <base> par la sauvegarde du <date> :`. Une saisie différente donne `Annulé : rien n'a été modifié.` et le code 1. À la fin, la commande affiche les URL (avec mot de passe pour une nouvelle base, avec `MOT_DE_PASSE` pour `--replace`).

- [ ] **Step 1 : tests**
  - `TestRestoreNames` : `app` le 2026-11-11 donne `app_restore_20261111`. Un nom de 30 caractères donne une erreur qui contient `--into`.
  - `TestRestore_NewProject` (intégration, pile testenv) : sauvegarder `app` qui contient une ligne, restaurer, puis vérifier que la nouvelle base contient la ligne, que son rôle s'y connecte par le pooler, et que `app` est inchangée.
  - `TestRestore_ReplaceKeepsPassword` : après `--replace`, l'ancien mot de passe se connecte toujours, et une ligne ajoutée après la sauvegarde a disparu.
  - `TestRestore_ReplaceWrongConfirm` : rien n'est modifié, et le code de sortie vaut 1.
  - `TestRecreate_RefusesNonProject`.
- [ ] **Step 2 : `go test ./internal/backup/ ./internal/engine/ ./internal/cli/`** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : la même commande** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(restore): restauration dans une nouvelle base ou par remplacement`.

### Task 12 : console — dernière sauvegarde et option à la suppression

**Files :**
- Modify : `internal/api/projects.go`, `internal/api/projects_test.go`, `internal/console/run.go` (fournir le répertoire des sauvegardes), `web/src/api-types.ts`, `web/src/pages/Projects.tsx`, `web/src/pages/Project.tsx`, `web/src/pages/DeleteDialog.tsx` et leurs tests

**Interfaces :**
- Consumes : `backup.Latest` et `backup.RemoveAll`.
- Produces :
  - `projectBody` gagne `lastBackupAt *string`, en RFC 3339 UTC, ou `null`.
  - `DELETE /api/v1/projects/{name}` accepte `{"confirm": "...", "keepBackups": bool}`. `keepBackups` vaut `true` s'il est absent. Avec `false`, `RemoveAll` est appelé après la suppression réussie. Un échec de `RemoveAll` est journalisé et renvoyé dans `warning`, mais la suppression reste un succès (204 devient 200 avec `{"warning": "..."}`).
  - `Deps` de l'API gagne `Backups interface { Latest(db string) (time.Time, bool, error); RemoveAll(db string) error }`.

**Interface :**
- **Carte d'un projet :** une ligne « Sauvegarde », avec `il y a 3 h`, ou `aucune` en orange s'il n'y en a pas ou si elle a plus de 36 h.
- **Tuile « Dernière sauvegarde » :** elle remplace le texte provisoire du plan 2, au format `11 nov., 03:12 · il y a 9 h`, ou `Aucune sauvegarde` suivi de `La première a lieu cette nuit à 3 h.`
- **Boîte de suppression :** une case « Garder les sauvegardes de `<nom>` », cochée par défaut. L'aide dit « Elles restent dans /var/lib/basalith/backups/`<nom>` 14 jours. ». La case n'apparaît que si `lastBackupAt` n'est pas nul.
- **Temps relatif :** une seule fonction `formatAgo(iso, now)` dans `format.ts`, avec ses tests : `à l'instant` sous 1 min, `il y a 5 min`, `il y a 3 h`, `il y a 2 j`.

- [ ] **Step 1 : tests**
  - Go : `TestProjects_LastBackup` (`null` puis une date), `TestDelete_KeepBackupsDefault`, `TestDelete_RemoveBackups` et `TestDelete_RemoveBackupsFailureIsWarning`.
  - Web : `format.test.ts › formatAgo`, `Project.test.tsx › dernière sauvegarde`, `DeleteDialog.test.tsx › décocher envoie keepBackups:false` et `DeleteDialog.test.tsx › sans sauvegarde, pas de case`.
- [ ] **Step 2 : `go test ./internal/api/` et `npm test`** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : `go test ./internal/api/ ./internal/console/` et `cd web && npm run lint && npm test && npm run build`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(console): dernière sauvegarde et option de garder les sauvegardes`.

### Task 13 : `internal/install` — orchestrateur, état, reprise, mode texte

**Files :**
- Create : `internal/install/steps.go`, `internal/install/state.go`, `internal/install/install.go`, `internal/install/checks.go`, `internal/install/install_test.go`, `internal/install/state_test.go`, `internal/install/checks_test.go`, `internal/cli/install.go`, `internal/cli/install_test.go`
- Modify : `Makefile` (cible `build-linux` : `GOOS=linux GOARCH=amd64` et `arm64`, après `web`, vers `bin/basalith-linux-<arch>`)

**Interfaces :**
- Consumes : tout ce qui précède, plus `store.Open` et `store.CreateAdmin` (plan 2).
- Produces :
  - `type Inputs struct { Domain, Email, AdminEmail string; AdminPassword string; PoolerPort int; UseTailscale bool; ACMEDirectory string; ACMECACert []byte }`.
    - `AdminEmail` vaut `Email` par défaut.
    - `AdminPassword` n'est jamais écrit sur le disque.
    - `ACMEDirectory` et `ACMECACert` servent aux tests et à la vérification sur VM, avec les options cachées `--acme-directory` et `--acme-ca-cert`.
  - `type Event struct { Kind EventKind; Step int; Title, Detail string; Err *StepError; Elapsed time.Duration }`. Les `EventKind` : `CheckUpdated`, `StepStarted`, `StepDetail`, `StepDone`, `StepFailed` et `Finished`.
  - `type StepError struct { Cause, Fix, Log string }`. Le texte de la maquette, par exemple : `Le conteneur n'a pas démarré : le disque est plein (0,3 Go libres).`
  - `type Installer struct { Runner system.Runner; Files system.Files; Host hostcheck.Host; Version string; Now func() time.Time; Events chan<- Event }`.
  - `(*Installer) Checks(ctx, in Inputs) []hostcheck.Result` : toutes les vérifications, dans l'ordre de la maquette :
    1. Système
    2. Serveur dédié
    3. Docker
    4. DNS
    5. Port 80 (`acme.CheckReachable`, puis `acme.Explain`)
    6. Port du pooler (décision 8, non bloquant)

    Les quatre premières tournent en parallèle, le port 80 seulement après un DNS OK.
  - `PoolerProbe(ctx, port int, accept func(net.IP) bool) (got net.IP, err error)` : écoute jusqu'à `ctx.Done()`, et renvoie dès qu'une connexion vient d'une IP publique.
  - `(*Installer) Run(ctx, in Inputs) (Summary, error)` : exécute les 8 étapes en sautant celles marquées faites, et envoie les événements.
    - **Avant l'étape 1 :** les secrets sont générés et écrits dans `basalith.conf` s'ils n'y sont pas, sinon relus.
    - **Étape 8 :** `EnableNow` de la console, puis `store.CreateAdmin`. Si le compte existe déjà (`ErrAdminExists`), l'étape est faite sans changer le mot de passe, et le récapitulatif le dit.
    - **Valeurs écrites dans `basalith.conf` :**
      - `BASALITH_PUBLIC_HOST` vaut le domaine ;
      - `BASALITH_BACKEND_HOST=127.0.0.1` ;
      - `BASALITH_SSLMODE=verify-full` ;
      - `BASALITH_PGBOUNCER_PROJECTS_FILE=/etc/basalith/pgbouncer/aliases/projects.ini` ;
      - `BASALITH_ADMIN_DSN` et `BASALITH_POOLER_ADMIN_DSN` vers `127.0.0.1`, avec `sslmode=disable` : des connexions locales, déjà autorisées par le HBA ;
      - `BASALITH_CONSOLE_LISTEN`, qui ajoute `<ip tailscale>:7400` si Tailscale est choisi ;
      - `BASALITH_CONSOLE_HOSTS` : le nom MagicDNS.
  - `type Summary struct { Elapsed time.Duration; SSHCommand, ConsoleURL, TailscaleURL, AdminEmail, LogDir string; AdminExisted bool }`.
    - `SSHCommand` vaut `ssh -L 7400:127.0.0.1:7400 <SUDO_USER>@<IP publique>`, avec `-p <port>` si le port SSH n'est pas 22.
  - `State` : `Load(f, path)` et `(State) MarkDone(step int, at time.Time)`. Le fichier contient `{"version":1,"inputs":{domain,email,adminEmail,poolerPort,useTailscale},"done":{"1":"<RFC 3339>",…}}`, sans aucun secret.
  - **Commande** `basalith install [--domain d] [--email e] [--pooler-port 6432] [--tailscale|--no-tailscale] [--yes]` :
    - exige root, sinon `Lance-la avec sudo : sudo basalith install` et le code 1 ;
    - avec un terminal et sans `--yes` : l'interface de la Task 14 ;
    - sinon, le **mode texte** : le mot de passe administrateur est lu sur la première ligne de l'entrée standard, chaque vérification et chaque étape s'affiche sur une ligne `✓`, `✗` ou `…`, et le code de sortie vaut 1 au premier échec bloquant, avec la cause, le `Fix` et le chemin du journal.

- [ ] **Step 1 : tests**, avec `systemtest.Fake`, `Files{Root: t.TempDir()}`, et un faux `hostcheck.Host` :
  - `TestInstall_StepsInOrder` : les titres et l'ordre exacts des 8 étapes, d'après les événements `StepStarted`.
  - `TestInstall_ResumeSkipsDone` : un état avec les étapes 1 à 3 faites → aucune commande des étapes 1 à 3, et la première commande appartient à l'étape 4.
  - `TestInstall_ResumeMidStep` : le conteneur Postgres existe déjà sans que l'étape 4 soit marquée → l'étape réussit sans `docker run` et les secrets de `basalith.conf` sont inchangés.
  - `TestInstall_FailureStopsAndExplains` : `pg_isready` échoue toujours et `docker logs` contient `No space left on device` → `StepFailed` porte la cause et le `Fix` de la maquette, et l'état ne marque pas l'étape 4.
  - `TestInstall_NoSecretInArgsOrLog` : aucun `Cmd.Args` ni le contenu du journal ne contient l'un des secrets générés ou le mot de passe administrateur.
  - `TestChecks_NothingModifiedOnBlockingFailure` : un DNS en échec → le `Fake` n'a reçu que des commandes de lecture (liste blanche : `ss`, `dpkg-query`, `systemctl is-active`, `docker ps`, `docker version`, `tailscale status`).
  - `TestPoolerProbe_IgnoresLocal` : une connexion depuis 127.0.0.1 est ignorée, une depuis une IP publique simulée est acceptée.
  - `TestInstallCommand_RequiresRoot` et `TestInstallCommand_TextMode`.
- [ ] **Step 2 : `go test ./internal/install/ ./internal/cli/`** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : `go test ./internal/install/ ./internal/cli/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(install): orchestrateur, reprise et mode texte`.

### Task 14 : `internal/tui` — interface Bubble Tea

**Files :**
- Create : `internal/tui/model.go`, `internal/tui/prepare.go`, `internal/tui/progress.go`, `internal/tui/done.go`, `internal/tui/styles.go`, `internal/tui/model_test.go`, `internal/tui/testdata/*.golden`

**Interfaces :**
- Consumes : `install.Installer`, `install.Inputs`, `install.Event`, `install.Summary` et `hostcheck.Result`.
- Produces : `tui.Run(ctx, inst *install.Installer, defaults install.Inputs) error`.

**Écrans, d'après la maquette 6 à 9 :**
- **Saisie :** domaine, e-mail, puis deux fois le mot de passe administrateur (masqué, 12 caractères au moins), puis la question Tailscale si détecté (`Rendre aussi la console accessible sur Tailscale (100.64.0.10) ? [O/n]`).
- **Préparation :** l'en-tête `étape 1/3 · préparation`, les 3 consignes avec l'IP détectée, puis les vérifications `✓`/`✗`/`⠼`. Sous chaque échec : la ligne `→ <Fix>`. Les touches `[Entrée] revérifier   [q] quitter`, et `[p] passer` sur la vérification du port du pooler.
- **Installation :** l'en-tête `étape 2/3 · installation`, puis les 8 étapes avec leur durée, la ligne de détail de l'étape en cours, une barre de 30 caractères avec `n/8`, et `[l] voir le journal détaillé`, qui affiche les 20 dernières lignes de `install.log`.
- **Échec :** la cause, la ligne `→ Fix`, `Journal complet : /var/log/basalith/install.log`, puis `Relance « basalith install » : les N étapes terminées ne seront pas refaites.`
- **Fin :** le texte de la maquette 9, sans la ligne « Mise à jour », qui viendra au plan 4. Les lignes `ssh -L …`, `http://localhost:7400`, et `Tailscale détecté : aussi sur http://<ip>:7400` si Tailscale est choisi. Puis le compte administrateur (`<e-mail> · mot de passe choisi à l'étape 1`, ou `compte déjà existant, mot de passe inchangé`), et les journaux.
- **Couleurs :** ✓ en vert `#3ecf8e`, ✗ en rouge `#e5484d`, en cours en orange `#f5a524`, libellés atténués `#a1a1a1`. Rien d'autre ne dépend de la couleur : les symboles suffisent sans elle (`NO_COLOR` respecté).

- [ ] **Step 1 : tests**, sur le modèle pur (`Update` et `View`) avec des messages fabriqués, sans vrai terminal. Les rendus sont comparés à des fichiers `.golden` en 80 colonnes, sans couleurs :
  - `prepare_port80_failed.golden` : correspond au texte de la maquette 6.
  - `progress_step4.golden` : correspond à la maquette 7.
  - `failed_disk_full.golden` : correspond à la maquette 8.
  - `done_tailscale.golden` : correspond à la maquette 9, sans « Mise à jour ».
  - `TestEnterRechecks` : `Entrée` relance seulement les vérifications en échec.
  - `TestPasswordMismatch` : deux saisies différentes donnent `Les deux mots de passe ne correspondent pas.` et un retour à la première saisie.
  - `TestQuitBeforeInstallTouchesNothing`.
  - Une option `-update` régénère les fichiers `.golden`. Le relecteur compare leur contenu à la maquette.
- [ ] **Step 2 : `go test ./internal/tui/`** — attendu : échec.
- [ ] **Step 3 : implémenter avec bubbletea v2, lipgloss v2 et bubbles v2** (champ texte, spinner).
- [ ] **Step 4 : `go test ./internal/tui/`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(tui): interface de l'installeur`.

### Task 15 : `basalith status`, `basalith doctor`, `basalith cert renew`

**Files :**
- Create : `internal/install/health.go`, `internal/install/health_test.go`, `internal/cli/status.go`, `internal/cli/doctor.go`, `internal/cli/cert.go`, et leurs tests

**Interfaces :**
- Consumes : `hostcheck`, `acme`, `backup`, `poolersetup.Reload`, `firewall.Mode` et `config.Load`.
- Produces :
  - `Health(ctx, deps) []hostcheck.Result`. Chaque vérification, avec la cause et le `Fix` en cas d'échec :
    1. conteneurs `basalith-postgres` et `basalith-pgbouncer` en marche ;
    2. `basalith-console.service` actif, et ses deux minuteurs actifs ;
    3. certificat valable plus de 14 jours, lu depuis `/etc/basalith/tls/fullchain.pem` ;
    4. vraie poignée de main TLS vers `<domaine>:<pooler>` avec vérification du nom, et une version de TLS de 1.2 au moins ;
    5. **sockets en écoute** (`ss -ltnH`) : 5432 et 7400 seulement sur le bouclage ou l'adresse Tailscale, le pooler sur `*` ou les adresses publiques. Tout autre port non SSH ouvert sur `*` est signalé (non bloquant) : c'est le test « Docker ne contourne pas le pare-feu » de la spec § 7 ;
    6. table `inet basalith` présente ou règles UFW présentes, et port SSH accepté ;
    7. `fail2ban-client status basalith-pgbouncer` répond ;
    8. dernière sauvegarde de moins de 26 h pour chaque base ;
    9. disque libre de `/var/lib` supérieur à 10 % ;
    10. DNS toujours correct.
  - `basalith status` : un résumé court, avec une ligne par service, le certificat jusqu'au `<date>`, la dernière sauvegarde, le nombre de projets et la version. Il renvoie le code 0 même si quelque chose ne va pas, et affiche alors `→ lance « sudo basalith doctor »`.
  - `basalith doctor` : toutes les vérifications de `Health`, au format ✓/✗ avec le `Fix`. Code 1 si une vérification bloquante échoue.
  - `basalith cert renew [--force]` : `NeedsRenewal`, puis `Obtain`, puis `Install`, puis `Reload`. Sans renouvellement nécessaire, il affiche `Certificat valable jusqu'au <date> : rien à faire.` et renvoie le code 0.

- [ ] **Step 1 : tests**, avec `Fake` et `Files{Root}` :
  - `TestHealth_ListeningSockets` : `0.0.0.0:5432` donne un ✗ avec `Fix`. `127.0.0.1:5432` et `*:6432` donnent un ✓. Un `*:8080` inconnu est signalé comme non bloquant.
  - `TestHealth_CertExpiringSoon` : un certificat généré dans le test qui expire dans 10 jours donne un ✗, avec le `Fix` `sudo basalith cert renew --force`.
  - `TestHealth_BackupStale`.
  - `TestCertRenew_NothingToDo` et `TestCertRenew_ReloadsPooler` (`Fake` : l'ordre est installation des fichiers, puis `RELOAD`).
  - `TestStatus_AlwaysExitZero` et `TestDoctor_ExitCode`.
- [ ] **Step 2 : `go test ./internal/install/ ./internal/cli/`** — attendu : échec.
- [ ] **Step 3 : implémenter.**
- [ ] **Step 4 : `go test ./...`** — attendu : PASS.
- [ ] **Step 5 : commit** `feat(cli): status, doctor et renouvellement du certificat`.

### Task 16 : vérification de bout en bout sur une machine jetable

**Files :**
- Create : `docs/verification-installeur.md` (la liste de vérification manuelle, spec § 10), `deploy/e2e/README.md` et les scripts utilisés

**Cible :** une VM Ubuntu 24.04 ou Debian 13 jetable, avec systemd et un vrai noyau, donc pas un conteneur, et un sous-domaine de test.
- **Si le porteur fournit une VM** (son VPS après réinstallation, ou une VM cloud jetable) : un vrai Let's Encrypt en staging, puis en production.
- **Sinon :** une VM locale (Lima ou équivalent, à installer avec l'accord du porteur), avec Pebble comme CA (`--acme-directory` et `--acme-ca-cert`) et un DNS local qui résout le domaine de test vers la VM.

**Étapes de la liste (chacune avec son résultat attendu) :**
1. `make build-linux`, `scp` du binaire, puis `sudo ./basalith install`.
2. Les vérifications s'affichent.
   - **Ports et DNS :** fermer le port 80 chez l'hébergeur (ou ne pas lancer Pebble), constater le ✗ avec le bon `Fix`, le rouvrir, puis Entrée → ✓.
   - **Port du pooler :** `nc -vz <domaine> 6432` depuis l'ordinateur → ✓.
3. Installation complète. Noter la durée totale (objectif de la spec : moins de 5 min hors DNS).
4. **Interrompre** l'installation pendant l'étape 4 (Ctrl-C), relancer → reprise sans refaire 1 à 3.
5. **Depuis l'ordinateur :**
   - le tunnel `ssh -L` affiché ouvre la console ;
   - connexion, création d'un projet ;
   - les URL fonctionnent depuis l'extérieur avec `psql "<DATABASE_URL>"` (`sslmode=verify-full`) et `DIRECT_URL` ;
   - une app Prisma de test fait ses migrations sur `DIRECT_URL` et ses requêtes sur `DATABASE_URL`.
6. **Depuis l'extérieur :**
   - `nmap -Pn -p 1-10000 <domaine>` : seuls 22 (ou le port SSH), 80 et 6432 sont ouverts ;
   - `psql` vers 5432 échoue ;
   - un superuser par le pooler est refusé ;
   - `pgbouncer_admin` par le pooler est refusé.
7. **Six mauvais mots de passe** depuis une IP → elle est bannie (`fail2ban-client status basalith-pgbouncer`), puis débannir.
8. **Après un redémarrage de la VM :** tout remonte, `basalith doctor` est tout ✓, et la table du pare-feu est présente.
9. **Sauvegarde et restauration :**
   - `sudo systemctl start basalith-backup.service` → une sauvegarde par base, visible dans la console ;
   - `basalith restore <base>` donne une nouvelle base qui contient les données ;
   - `--replace` donne la base remplacée, avec l'ancien mot de passe toujours valable.
10. `sudo basalith cert renew --force` → le pooler sert le nouveau certificat, sans couper les connexions déjà ouvertes.
11. **Console :** compter les requêtes `/api/v1` sur 20 s, onglet visible (au plus 4), puis onglet caché (0), avec la méthode du plan 2.

- [ ] **Step 1 : écrire `docs/verification-installeur.md`** avec les étapes ci-dessus, chacune suivie de son résultat attendu et d'une case à cocher.
- [ ] **Step 2 : dérouler la liste sur la machine disponible**, et noter dans le document les écarts et les durées. Tout écart bloquant devient un correctif dans la tâche concernée, avant de clore ce plan.
- [ ] **Step 3 : commit** `docs: liste de vérification de l'installeur`.
