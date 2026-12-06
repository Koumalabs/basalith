# Cache Valkey par base, exposé en TLS — conception

## 1. Intention

Le porteur veut pouvoir associer à une base Postgres un cache Valkey (le fork
libre de Redis), joignable depuis Internet, parce que ses applications tournent
sur Vercel et non sur le VPS. L'application s'y connecte directement, en
protocole Redis, avec une authentification forte.

Usages annoncés : **du cache et du rate limiting**. Rien d'autre (pas de files
de tâches, pas de sessions durables, pas de pub/sub).

Cette conception remplace, pour l'instant, la « v4 » de
`2026-11-10-basalith-design.md` (§ 11 : passerelle HTTP compatible Upstash).
La passerelle n'est pas abandonnée : elle pourra venir plus tard **au-dessus**
de ce Valkey, pour le runtime Edge et `@upstash/ratelimit`, sans rien casser.

## 2. Objectifs, non-objectifs, anti-objectifs

Objectifs :
- Un seul conteneur Valkey sur le serveur, joignable depuis Internet **en TLS
  seulement**, sur un port dédié (6380 par défaut).
- Pour chaque base qui le demande, un utilisateur Valkey `<nom>` qui ne voit que
  les clés `<nom>:*`, avec un mot de passe aléatoire montré une seule fois,
  comme celui de Postgres.
- À la création d'une base : une case « Ajouter un cache Valkey ». Sur une base
  existante : l'ajouter ou le retirer depuis ses réglages. Réinitialiser son mot
  de passe à part de celui de Postgres.
- Le panneau Connexion donne `REDIS_URL` et le code `ioredis` avec
  `keyPrefix: "<nom>:"`, et une recette de rate limiting
  (`rate-limiter-flexible` + `ioredis`).
- Une protection adaptée : pare-feu, mots de passe impossibles à deviner,
  limite de nouvelles connexions par IP, surveillance et alertes si le
  conteneur tombe ou si les échecs d'authentification grimpent (§ 5.6).

Non-objectifs (plus tard, chantiers à part) :
- La passerelle HTTP compatible Upstash (runtime Edge, `@upstash/ratelimit`).
- Un explorateur de clés dans la console, des mesures par base (mémoire, requêtes
  par seconde par base).
- Une limite de mémoire par base, un Valkey par base.
- Sauvegarder le contenu du cache.

Anti-objectifs (échec même si « ça marche ») :
- Un port Valkey en clair joignable hors du serveur, ou l'utilisateur `default`
  actif.
- Une base capable de lire, lister, compter ou effacer les clés d'une autre
  (`KEYS`, `SCAN`, `FLUSHALL`, `FLUSHDB`, `SELECT`, `DBSIZE`, `RANDOMKEY`…).
- Un mot de passe de cache stocké en clair par Basalith, ou visible dans une URL
  de la console, l'historique ou les journaux.
- Un cache qui prend la RAM de Postgres (pas de limite de mémoire).
- Une installation existante qui ouvre un nouveau port public sans que
  l'utilisateur l'ait demandé.

## 3. Contraintes (ce que le code impose)

- Tous les conteneurs tournent en `--network host` ; le pare-feu de Basalith
  (table nftables `inet basalith`, ou UFW) est la seule barrière
  (`internal/firewall/rules.go`). Valkey suit la même règle : aucun port publié
  par Docker.
- Images épinglées par digest (`internal/pgsetup/container.go:26`),
  surveillées par `deploy/release/image-watch.sh`.
- `basalith upgrade` rejoue toutes les étapes d'installation
  (`Installer.Reconcile`) : un nouveau conteneur s'ajoute comme une étape.
- La console tourne sous l'utilisateur `basalith`, sans root ni groupe docker
  (`internal/units/units.go:175`). Les opérations sur les bases se font sans
  root (DSN d'admin sur 127.0.0.1). Ce qui demande root passe par le spool de
  requêtes (`/run/basalith/*/requests` + unités `.path`).
- Pas de table « projets » : l'état d'une base vit dans Postgres et dans
  `projects.ini`. Le cache d'une base vivra dans le fichier d'ACL de Valkey.
- Noms de base : `^[a-z][a-z0-9_]{0,40}$` (`internal/engine/names.go:12`),
  valides tels quels comme nom d'utilisateur Valkey et préfixe de clés.
- Mots de passe : `engine.GeneratePassword` (32 caractères alphanumériques,
  `crypto/rand`).
- Certificat partagé avec le pooler : `/etc/basalith/tls/`, rechargé après
  renouvellement (`internal/install/renew.go`, `reload.go`), auto-signé en
  mode IP (`internal/certself`).
- Le site de démo (`web/src/demo/`) simule l'API : toute nouvelle route ou tout
  nouveau champ doit y être reproduit.

## 4. Approches envisagées

- **A. Un Valkey partagé, un utilisateur ACL par base, préfixe de clés
  (choisie par le porteur).** Un conteneur, un port public. Isolation par les
  ACL de Valkey (`~<nom>:*`). Coût : l'application doit préfixer ses clés
  (`keyPrefix` d'ioredis, une ligne) ; la mémoire est partagée, donc une base
  peut pousser les clés d'une autre hors du cache, sans pouvoir les lire.
- **B. Un Valkey par base.** Isolation et limite mémoire par base, sans
  préfixe, mais un port public de plus à ouvrir chez l'hébergeur à chaque base.
  Écartée : trop de friction pour du cache.
- **C. Passerelle HTTP compatible Upstash.** Marche depuis l'Edge et avec
  `@upstash/ratelimit`, mais un serveur HTTP à écrire et sécuriser, et une
  requête HTTPS par commande. Reportée : elle pourra se poser sur A.

## 5. Conception

### 5.1 Le conteneur

- Image officielle `valkey/valkey` épinglée par digest (dernière 8.x ou 9.x
  stable au moment de la construction), ajoutée à `image-watch.sh` et au
  manifeste de version.
- Conteneur `basalith-valkey`, `--network host`, `--restart unless-stopped`,
  `--log-driver journald`, utilisateur système dédié `basalith-valkey`.
- Configuration `/etc/basalith/valkey/valkey.conf` (écrite par l'installeur) :
  - `port 0` (aucun port en clair) ; `tls-port <BASALITH_CACHE_PORT>` ;
    `bind * -::*` (IPv6 facultatif : Valkey démarre aussi sur un hôte sans
    IPv6) ; `tls-auth-clients no` (pas de certificat client) ;
    `tls-protocols "TLSv1.2 TLSv1.3"` ; certificat et clé de
    `/etc/basalith/tls/`. La clé est `root:basalith-pgbouncer` 0640 et un
    groupe ne peut pas en inclure un autre : le conteneur reçoit
    `--group-add basalith-pgbouncer` (choix de l'assistant, plutôt qu'un
    nouveau groupe à propager dans tous les chemins de renouvellement).
  - `unixsocket /run/basalith/valkey/valkey.sock`, `unixsocketperm 770`, groupe
    partagé avec `basalith` : **c'est le seul accès d'administration**, pour la
    console et l'installeur, sans TLS ni port réseau.
  - `aclfile /var/lib/basalith/valkey-acl/users.acl`. **Aucun utilisateur
    dans `valkey.conf`** : Valkey refuse de démarrer si des utilisateurs sont
    définis à la fois dans la configuration et dans un `aclfile`. `ACL SAVE`
    écrit un fichier temporaire puis le renomme : le **dossier** entier est
    monté (jamais le fichier seul) et appartient à `basalith-valkey` en 0700 ;
    le fichier réécrit sort en 0644 dans ce dossier fermé, ce qui suffit (il
    ne contient que des empreintes).
  - Le fichier d'ACL initial, écrit par l'installeur s'il n'existe pas :
    `user default off` et `basalith-admin` (mot de passe généré à
    l'installation, dans `/etc/basalith/basalith.conf` en 0640), seul à avoir
    `+@all ~* &*`. À chaque `Reconcile`, l'installeur vérifie par le socket que
    `default` est désactivé et que `basalith-admin` existe, et corrige sinon.
  - `databases 1` : il n'existe qu'une base logique, donc `COPY … DB n` ou un
    `SELECT` oublié ne peuvent pas cacher des clés hors de portée du
    nettoyage.
  - Pas de persistance des données : `save ""`, `appendonly no`.
  - `maxmemory` : 10 % de la RAM par défaut, minimum 64 Mo, réglable
    (`BASALITH_CACHE_MAXMEMORY`) ; `maxmemory-policy allkeys-lru`.
  - `maxclients` réglable, 1 000 par défaut.
  - `protected-mode yes`, commandes dangereuses renommées ou retirées pour tous
    sauf l'admin via les ACL (pas via `rename-command`, qui casse
    l'administration).
- Rechargement du certificat : après renouvellement ACME, `ReloadCert` et le
  passage en certificat auto-signé, Basalith envoie
  `CONFIG SET tls-cert-file … tls-key-file …` par le socket (Valkey relit les
  fichiers même quand le chemin ne change pas), puis vérifie la poignée de main TLS sur le port public.

### 5.2 Un module `cache`, désactivé par défaut

- Nouveau module `cache` dans `internal/modules` : **désactivé par défaut**,
  pour qu'une mise à jour n'ouvre jamais de port public sans demande.
- `sudo basalith module enable cache` (et l'option correspondante dans
  l'installeur) : crée l'utilisateur système, écrit la configuration, démarre
  le conteneur, ouvre le port dans le pare-feu avec sa limite de nouvelles connexions par IP.
  `disable` fait l'inverse et efface tous les utilisateurs de cache des bases
  (avec confirmation tapée, puisque les applications perdront leur cache).
- Réglages : `BASALITH_CACHE_PORT` (6380, contrôlé contre les collisions comme
  les autres ports, et contre un Redis existant détecté par l'installeur),
  `BASALITH_CACHE_MAXMEMORY`, `BASALITH_CACHE_MAXCLIENTS`.
- Vérification de joignabilité : comme pour le pooler, l'installeur affiche
  `nc -vz <adresse> 6380` et attend la connexion (non bloquant).
- Activer le module depuis la console : hors de ce chantier (il demande root
  et l'ouverture du port chez l'hébergeur). La console explique la commande à
  lancer quand le module est désactivé.

### 5.3 Utilisateur ACL d'une base

Règle créée par la console (socket d'admin), puis `ACL SAVE` :

```
ACL SETUSER <nom> reset on #<sha256 du mot de passe>
    ~<nom>:* resetchannels
    -@all
    +@connection +@string +@hash +@list +@set +@sortedset +@bitmap
    +@hyperloglog +@keyspace +@read +@write +@transaction +@scripting
    -@dangerous -@admin -@pubsub
    -keys -scan -randomkey -dbsize -select -swapdb -move -flushdb -flushall
    -script|flush -script|kill -function -wait -waitaof -object -migrate
    -client|tracking -script|show
```

`-client|tracking` et `-script|show` : en mode `BCAST`, le suivi côté client enverrait à une
base le nom de toutes les clés que les autres modifient (fuite prouvée par un
test) ; `SCRIPT SHOW` rendrait le texte d'un script chargé par une autre
base. Conséquence : pas de cache côté client (`clientSideCache` de
node-redis), désactivé par défaut dans ioredis et node-redis. `INFO` reste
refusé (il donne le total des clés et les compteurs de tout le serveur) ;
`SCRIPT EXISTS` reste ouvert (il ne révèle qu'un script dont on connaît déjà
le texte exact).

- Le mot de passe n'est **jamais** stocké en clair : Valkey ne garde que son
  SHA-256 (`#…`). Comme pour Postgres, il n'existe dans la console qu'au retour
  d'une création ou d'une réinitialisation.
- La liste exacte des commandes est une **liste blanche** testée : un test
  d'intégration avec un vrai Valkey vérifie que l'utilisateur d'une base
  - peut faire `GET/SET/INCR/EXPIRE/PEXPIRE/MULTI/EXEC/EVAL/EVALSHA` sur ses
    clés, ce dont `rate-limiter-flexible` et les caches courants ont besoin ;
  - reçoit `NOPERM` pour une clé d'une autre base, y compris dans un script Lua ;
  - reçoit `NOPERM` pour chaque commande de la liste noire des anti-objectifs.
  Le constructeur ajuste les catégories si un client courant (ioredis,
  node-redis) envoie une commande de connexion refusée (`CLIENT SETINFO`,
  `HELLO`…), sans jamais ouvrir une commande qui liste ou touche l'espace de
  clés entier.
- Noms réservés : `default` et `basalith-admin` (et tout nom commençant par
  `basalith`) sont refusés pour un cache, sinon `ACL SETUSER default …`
  réactiverait l'utilisateur `default`. Le nom `default` est ajouté aux noms
  de base réservés dans `internal/engine/names.go` ; une base existante qui
  s'appellerait déjà `default` garde sa base Postgres, mais la console refuse
  de lui ajouter un cache et dit pourquoi.
- Scripts Lua : `+@scripting` reste ouvert (le rate limiting en a besoin),
  mais Valkey n'a qu'un fil d'exécution : un script qui boucle bloque toutes
  les bases. Garde-fou : `busy-reply-threshold 1000` dans `valkey.conf`, et une
  boucle de surveillance dédiée dans le processus du collecteur
  (`basalith-collector`), sur sa propre connexion d'admin par le socket. Toutes
  les 2 secondes environ elle envoie `PING` ; sur `BUSY`, elle envoie
  `SCRIPT KILL`. Si le script a déjà écrit (`UNKILLABLE`), elle envoie
  `SHUTDOWN NOSAVE` : Docker relance le conteneur (`unless-stopped`) et le
  cache repart vide, ce qui est acceptable pour un cache. Le redémarrage n'est
  compté que si Valkey a bien fermé la connexion. Cette boucle ne dépend ni du
  passage minute du collecteur, ni de son verrou Postgres, ni de Postgres : un
  script bloquant est donc arrêté environ 2 secondes après le seuil de
  1 seconde. Une nouvelle connexion ouverte pendant `BUSY` compte comme
  vivante (l'authentification passe, seul le `PING` reçoit `BUSY`), pour que la
  boucle agisse même après avoir perdu la sienne. Module `cache` désactivé :
  la boucle ne tourne pas. Le passage minute garde le relevé (`INFO`) et
  enregistre avec son échantillon ce que la boucle a fait ; un événement est
  journalisé et une alerte part.
- Pas de limite de connexions par utilisateur (Valkey n'en a pas) : la limite
  globale `maxclients` protège le serveur.

### 5.4 Cycle de vie d'une base

- **Création** (`engine.Create`, `POST /api/v1/projects`) : nouveau champ
  `cache: true|false` dans la requête. Si vrai et le module actif, l'utilisateur
  Valkey est créé **après** la base Postgres ; un échec côté cache ne défait pas
  la base, il revient en `warning` (même modèle que les réinitialisations
  partielles) avec un bouton « Réessayer » qui appelle l'ajout du cache.
- **Ajouter / retirer le cache** sur une base existante :
  `POST /api/v1/projects/{nom}/cache` (renvoie la connexion du cache, mot de
  passe compris, une seule fois) et `DELETE /api/v1/projects/{nom}/cache`
  (confirmation tapée ; supprime l'utilisateur, coupe ses clients
  `CLIENT KILL USER`, efface ses clés par `SCAN MATCH <nom>:*` + `UNLINK` côté
  admin).
- **Réinitialiser le mot de passe du cache** :
  `POST /api/v1/projects/{nom}/cache/reset-password`, puis
  `CLIENT KILL USER <nom>`. Même comportement que Postgres, sans période où
  l'ancien et le nouveau mot de passe marchent tous les deux (choix de
  l'assistant : comme il n'y a pas de bannissement, une app restée sur
  l'ancien mot de passe échoue jusqu'à sa mise à jour, sans faire bannir
  l'IP de Vercel).
- **Suppression de la base** : retire aussi son cache (même chemin que
  ci-dessus, reprise après plantage comme pour Postgres).
- **Restauration / remplacement** (`engine.Replace`) : le cache n'est pas
  touché.
- **Liste des bases** (`GET /api/v1/projects`) : champ `cache: bool`, lu par une
  seule commande `ACL USERS` par lecture, pas une par base.
- CLI : `basalith project create --cache`, `basalith project cache add|remove|reset-password <nom>`.

### 5.5 Connexion et console

- `REDIS_URL=rediss://<nom>:<mot de passe>@<hôte>:<port>` ; le préfixe de clés
  `<nom>:` est affiché à côté, avec l'explication courte « vos clés sont
  préfixées par `<nom>:` ; sans préfixe, Valkey refuse l'écriture ».
- Mode IP (certificat auto-signé) : jamais `rejectUnauthorized: false`. Le
  panneau donne le certificat du serveur (PEM, public) à mettre dans une
  variable `REDIS_CA`, et le code montre `tls: { ca: process.env.REDIS_CA }` :
  le certificat porte l'IP en SAN, donc la vérification passe et le client
  sait qu'il parle au bon serveur. Avec domaine, rien de particulier.
  Conséquence : changer de certificat auto-signé oblige à mettre à jour
  `REDIS_CA` ; la console le dit au moment du changement.
- Panneau Connexion : une section « Cache » sous les URL Postgres quand la base
  en a un ; `.env` complété par `REDIS_URL` ; extraits `ioredis` (avec
  `keyPrefix`) et rate limiting (`rate-limiter-flexible`). Rappel : le runtime
  Edge ne peut pas ouvrir de connexion TCP ; `proxy.ts` (Node) le peut.
- Nouvelle base : la case « Ajouter un cache Valkey » à l'étape du nom, grisée
  avec l'explication et la commande à lancer si le module est désactivé.
- Réglages de la base : ajouter, retirer, réinitialiser le mot de passe du cache.
- Liste des bases : une petite icône « cache » sur les bases qui en ont un.
- Page Serveur : le service « Cache (Valkey) » dans la liste des services, la
  mémoire utilisée / `maxmemory`, le nombre de clients et de clés évincées
  (`INFO` lu par le relevé de métriques existant).
- Démo : `web/src/demo/` reproduit les nouvelles routes et champs.

### 5.6 Protection, surveillance, mises à jour, désinstallation

- **Pas de bannissement par IP pour le cache** (choix de l'assistant, qui
  s'écarte de la règle du pooler). Valkey n'écrit pas les échecs
  d'authentification dans son journal, et `ACL LOG` ne peut pas servir à
  fail2ban : en 60 s, il fusionne les échecs sur un même nom d'utilisateur et
  ne garde que l'adresse du **dernier** client. Un attaquant suivi d'une app
  Vercel au mot de passe périmé ferait bannir l'IP de Vercel, partagée avec
  d'autres apps. À la place :
  - les mots de passe font 32 caractères aléatoires (environ 190 bits) :
    les essayer un par un est sans espoir, et l'utilisateur `default` est
    désactivé ;
  - le module `firewall` limite les **nouvelles connexions** par IP sur le
    port du cache (compteur nftables, par exemple 30 par seconde avec une
    rafale de 60 ; les connexions réutilisées des fonctions Vercel restent
    bien en dessous), ce qui freine les essais et les inondations ;
  - le relevé de métriques lit le nombre total d'échecs d'authentification
    (`INFO stats`, `acl_access_denied_auth`) et l'alerte « essais de mot de
    passe sur le cache » se déclenche au-delà d'un seuil.
- **Mémoire partagée et rate limiting** : avec `allkeys-lru`, une base qui
  remplit la mémoire évince d'abord les clés **les moins récemment
  utilisées**. Les compteurs de rate limiting actifs sont touchés à chaque
  requête : ce sont les derniers évincés. Un compteur évincé repart de zéro,
  ce qui laisse passer quelques requêtes de trop : c'est accepté et documenté
  (« rate limiting au mieux quand le cache est plein »). La page Serveur montre
  les clés évincées, et une alerte se déclenche quand la mémoire reste pleine.
- **Surveillance** : `basalith-valkey` ajouté à `containerNames`
  (`internal/install/health.go:239`), à l'inventaire et aux libellés : les
  alertes « service arrêté » suivent toutes seules. `doctor` vérifie en plus que
  le port public sert du TLS, qu'aucun port en clair n'écoute, que `default`
  est désactivé, et que la mémoire n'est pas sans limite.
- **Mises à jour** : l'étape Valkey de `Reconcile` recrée le conteneur si le
  digest change. Le cache se vide alors (pas de persistance) : c'est accepté
  et dit dans le journal des changements de la version concernée. Les
  utilisateurs ACL survivent (fichier sur disque).
- **Désinstallation** : conteneur, image, configuration, règle de limite de connexions,
  utilisateur système et règle de pare-feu ajoutés aux listes de
  `internal/uninstall`.
- **Certificat auto-signé (mode IP)** : la recette `tls: { ca: REDIS_CA }`
  doit être vérifiée avec Node (OpenSSL 3) dès le début de la construction.
  `internal/certself` crée aujourd'hui un certificat sans `IsCA` ni
  `CertSign`, que Node risque de refuser comme sa propre autorité. Si c'est le
  cas, `certself` le crée désormais avec `IsCA: true` et `CertSign`, et le
  certificat est régénéré à l'activation du module `cache`. C'est sans risque
  pour Postgres : en mode IP, ses clients utilisent `sslmode=require` et ne
  vérifient pas le certificat. Seule l'empreinte affichée dans la console
  change.
- **Sauvegardes** : aucune pour le cache. Le fichier d'ACL ne contient que des
  empreintes ; le perdre oblige à recréer les mots de passe, ce que la console
  permet.

### 5.7 Documentation

- Site : un guide « Ajouter un cache Valkey » (activer le module, ouvrir le
  port chez l'hébergeur, connecter une app Vercel, rate limiting, limites :
  pas d'Edge, mémoire partagée, cache vidé aux mises à jour).
- README : le port 6380 dans « Before you start » quand le module est utilisé.
- `docs/verify-modules.md` : la liste de vérification manuelle du module.

## 6. Laissé au constructeur

- Version exacte de Valkey et ajustement de la liste blanche de commandes
  (dans les limites du § 5.3).
- Découpage du code (paquet `internal/cachesetup` sur le modèle de
  `poolersetup`, ou autre).
- Valeurs exactes de la limite de nouvelles connexions et du seuil d'alerte
  sur les échecs d'authentification.
- Mise en page exacte des écrans, dans le système de design existant.
