# Page « Serveur » : configuration, modules, services et journaux

Statut : écrite par l'assistant après le « ok go » du porteur (il a laissé les choix de conception à l'assistant). Deuxième des trois chantiers « intention ». Le système de design (`2026-11-14-systeme-design-design.md`) reste la règle pour les couleurs, les tailles et les composants.

## 1. Pourquoi

Demande du porteur : « une page configuration globale du serveur pour voir les configurations et les services qui sont actifs, par exemple les modules qui sont actifs et leur état. peut-être même les logs de ces services. »

Aujourd'hui, tout cela n'existe qu'en ligne de commande, en root : `sudo basalith status`, `sudo basalith doctor`, `sudo basalith module list`, `journalctl`. La console n'en montre qu'une ligne, « Postgres · Pooler · Certificat · Sauvegardes », sur la page d'une base.

L'intention retenue : **ouvrir la console et savoir, sans SSH, comment le serveur est réglé, ce qui tourne, ce qui ne va pas, et quoi taper pour le corriger.**

## 2. Objectifs

- En haut, un verdict en une ligne : « Tout est en ordre » ou « 2 points à corriger ». Chaque point donne son explication et la commande à taper, avec un bouton pour la copier. Ce sont les mêmes vérifications que `basalith doctor`.
- Les six modules (certificat, pare-feu, protection, sauvegardes, console, alertes) : actif ou non, ce que ça fait en clair, l'état de ce qui le porte, la commande pour l'activer ou le désactiver.
- Les services : chaque unité systemd et chaque conteneur de Basalith, avec son état en clair.
  - Service : « actif depuis 3 j », « redémarré 4 fois ».
  - Minuterie : « dernier lancement il y a 2 h, réussi · prochain à 03 h 00 ».
  - Un clic ouvre son journal récent.
- La configuration lisible de `basalith.conf` et de Postgres, rangée par thème. Un secret n'apparaît jamais ; on lit seulement « défini » ou « absent ».
- La page dit l'âge de ce qu'elle montre (« relevé il y a 40 s »), et alerte si le relevé s'est arrêté.

## 3. Non-objectifs

- **Agir depuis la page** : activer un module, redémarrer un service, modifier un réglage. Les commandes restent dans `sudo basalith …` ; la page les donne à copier.
  - *(Choix de l'assistant : la console tourne sous un compte sans droits, `basalith`, et ne doit pas en gagner. Une page qui agit ferait de la console une porte vers root. Ce sera une spec à part si le porteur le veut.)*
- Un journal en direct qui défile, ou une recherche dans l'historique des journaux. On montre les dernières lignes, au moment du relevé.
- Les alertes Telegram et Discord (page à part, plus tard), la liste des projets et la barre latérale hors entrée « Serveur » (chantier 3).

**Anti-objectifs** :
- un secret visible : mot de passe, DSN, clé S3, jeton, y compris dans une ligne de journal ;
- une page qui ment sur son âge : un relevé arrêté affiché comme s'il était frais ;
- donner à la console un droit qu'elle n'a pas aujourd'hui ;
- un mur de texte brut, comme l'ancien état du serveur.

## 4. Approches considérées

- **Un relevé fait en root par une minuterie, écrit dans un fichier que la console lit (retenu).** La commande `basalith inventaire` tourne chaque minute en root. Elle lance les vérifications de `doctor`, lit l'état des unités et des conteneurs et les dernières lignes de leur journal, masque les secrets, puis écrit `/var/lib/basalith/inventaire.json`. La console ne fait que lire ce fichier. C'est le modèle déjà en place pour `logs trim`, qui écrit `log-trim.json` (root, lu par le compte `basalith`).
- **Donner des groupes au compte `basalith`** : `systemd-journal`, `docker`, et une règle sudo pour `ufw status` et `fail2ban-client`. Écarté : le groupe `docker` vaut root, et une règle sudo élargit la surface.
- **Un petit service root qui répond à la console sur un socket local, à la demande.** Écarté : plus frais, mais c'est un processus privilégié qui écoute. Il est attaquable depuis la console, ce qu'on refuse en § 3.

## 5. Ce qui est décidé

### 5.1 Le relevé : `basalith inventaire`

- C'est une commande cachée, en root, comme `logs trim`, qui refuse de tourner sans root. Elle est lancée par `basalith-inventaire.service` (oneshot root) et `basalith-inventaire.timer` (`OnBootSec=1min`, `OnUnitActiveSec=1min`).
- Elle écrit `/var/lib/basalith/inventaire.json` de façon atomique, en `0640 root:basalith`, pour que seule la console le lise.
- Le fichier contient :
  - `at` (heure du relevé), `version` (Basalith), `durationMs` ;
  - `checks` : les résultats de `install.Health` (mêmes vérifications que `doctor`), réduits à `id, title, status (ok|failed|skipped), blocking, detail, fix`. Rien ne garantit dans le code qu'ils sont sans secret : on les passe au masquage (§ 5.3).
  - `modules` : pour chacun des six modules, `name, on`, et les textes de `modules.Describe` (`title, whenOn, whenOff, userMustDo`). Si `alertes` est actif, les canaux viennent de `modules.json` (noms des canaux seulement, jamais les jetons).
  - `services` : une entrée par unité de `units.Names()` présente sur la machine et par conteneur (`basalith-postgres`, `basalith-pgbouncer`).
    - Champs : `id`, `kind (service|timer|container)`, `module` (ou vide pour le cœur), `active, sub`, `since`, `restarts`, `lastRun`, `lastResult`, `nextRun`.
    - Ils viennent de `systemctl show` pour les unités et de `docker inspect` pour les conteneurs.
    - Pour une minuterie, `lastRun` et `lastResult` sont ceux de son service.
  - `logs` : pour chaque service, les **100 dernières lignes**, chaque ligne coupée à 500 octets.
    - Unités : `journalctl -u <unité> -n 100 --output=short-iso --no-pager`.
    - Conteneurs : `docker logs --tail 100 --timestamps`.
    - Les lignes sont masquées (§ 5.3).
  - `config` : la liste du § 5.4, déjà mise en forme.
- **Coût** : le relevé dure environ 6 s, à cause de la double lecture de stabilité de `doctor` et de la poignée de main TLS.
  - Un relevé, c'est une poignée de main TLS, quelques `systemctl show`, une douzaine de `journalctl`, deux `docker logs`, `ufw status` et `fail2ban-client status`.
  - Chaque minute, c'est acceptable sur un VPS. Le relevé est sauté si le précédent tourne encore : un oneshot ne se relance pas tant qu'il est actif.
  - *(Choix de l'assistant : 1 min plutôt que 5, pour que la page reste vraie juste après une correction.)*
- **Si une lecture échoue** (Docker arrêté, `journalctl` absent), seule la partie concernée porte `"error": "<code>"`, et le reste est écrit.

### 5.2 Ce que la console en fait

- Route `GET /api/v1/server/inventaire`, derrière la session comme les autres. Elle lit le fichier et renvoie son contenu avec `ageSeconds`.
  - Fichier absent : 404 `not_found`, « Pas encore de relevé ».
  - Fichier illisible : 500 avec un code d'étape seulement.
- Relevé vieux de plus de **3 min** : la page affiche en tête « Relevé arrêté depuis {durée} ». Elle donne la commande `sudo systemctl status basalith-inventaire.timer` et garde le reste en gris.
- La page lit cette route toutes les **60 s**, seulement quand l'onglet est visible (`useVisiblePoll`).
- Le texte des journaux n'est jamais journalisé ni mis dans une URL.

### 5.3 Masquage des secrets

Le masquage se fait au relevé, avant l'écriture, pour que le fichier ne contienne déjà plus rien. Il passe sur chaque texte : détail des vérifications, lignes de journal.

- Toute valeur de secret connue de `basalith.conf` est remplacée par `***`, quelle que soit la casse. Ce sont les clés `*_PASSWORD`, `*_DSN`, `BASALITH_S3_ACCESS_KEY`, `BASALITH_S3_SECRET_KEY`, et les mots de passe dans les DSN. Les jetons de `alertes.conf` sont aussi masqués s'ils sont présents. On utilise `system.Redact`.
- Les URL `postgres://` et `postgresql://` gardent seulement le schéma et l'hôte : `postgresql://***@hôte`, comme le `redact` de `internal/api`.
- Les motifs `password=…`, `PASSWORD '…'` et `secret=…` deviennent `***`.
- Tests : un fichier produit avec des secrets connus semés dans les journaux et le détail ne contient aucun d'eux.

### 5.4 Configuration affichée

On montre des valeurs, rangées en groupes. Un secret apparaît seulement comme « défini » ou « absent ».

| Groupe | Lignes |
|---|---|
| Serveur | Version de Basalith, adresse publique (`BASALITH_PUBLIC_HOST`), région Vercel si définie |
| Postgres | Version, port, `max_connections`, `shared_buffers`, `effective_cache_size`, locale ICU, `pg_stat_statements` (actif ou non) |
| Pooler | Port, TLS (mode du certificat : Let's Encrypt, fourni ou aucun), mode transaction et accès migrations, mot de passe d'authentification (« défini ») |
| Console | Écoute (`BASALITH_CONSOLE_LISTEN`), port, accès Tailscale (oui ou non), hôtes acceptés, e-mail de l'administrateur |
| Sauvegardes | Dossier, rétention en jours, heure, copie S3 (point d'accès et compartiment, ou « non »), clés S3 (« définies » ou « absentes ») |
| Pare-feu | Ports ouverts, ports en plus (`BASALITH_FIREWALL_EXTRA_PORTS`), règles SSH constatées |
| Certificat | Mode, e-mail ACME, date de fin |

*(Choix de l'assistant : l'e-mail de l'administrateur et l'e-mail ACME sont montrés. La console est privée et ces e-mails sont ceux du porteur.)*

### 5.5 Page « Serveur », de haut en bas

L'adresse est `/serveur`. Dans la barre latérale, l'entrée « Serveur » suit « État du serveur » *(choix de l'assistant ; le chantier 3 réorganisera la barre)*.

1. **Verdict.**
   - Titre :
     - « Tout est en ordre » s'il n'y a aucun échec ;
     - « {n} point(s) à corriger » s'il y a des échecs bloquants ;
     - « {n} point(s) à regarder » s'il n'y a que des échecs non bloquants.
   - Puis une ligne par échec, dans l'ordre de `doctor` : titre, détail, commande à corriger dans un bloc monospace avec bouton « Copier ».
   - Sous le titre : « Relevé il y a 40 s · Basalith {version} ».
2. **Modules** : une carte par module, dans l'ordre de `modules.All()`.
   - Nom, pastille « Actif » (ok) ou « Désactivé » (mute), puis une phrase (`whenOn` ou `whenOff`).
   - Si `userMustDo` est donné et le module est désactivé : ce texte, en ambre.
   - L'état des services du module, en une ligne (« basalith-backup.timer · prochain à 03 h 00 »).
   - La commande pour basculer (`sudo basalith module disable sauvegardes` ou `enable`), à copier.
   - Pour `alertes` : les canaux configurés.
3. **Services** : une liste, avec le cœur d'abord (conteneurs, collecteur, recopie du journal du pooler, nettoyage des journaux, console), puis les services des modules.
   - Chaque ligne donne :
     - le nom en clair (« Recopie du journal du pooler »),
     - l'identifiant en monospace,
     - une pastille : ok si actif ou si la minuterie a un dernier lancement réussi, err si en échec ou arrêté alors qu'il devrait tourner, mute si désactivé avec son module,
     - l'état en clair : « actif depuis 3 j », « redémarré 4 fois depuis le démarrage », « dernier lancement il y a 2 h, réussi · prochain à 03 h 00 ».
   - Un clic sur la ligne la déplie et montre son journal : les 100 dernières lignes, monospace, la plus récente en bas, avec la date de chaque ligne et une hauteur maximale avec défilement.
   - Les lignes contenant `error`, `fatal`, `panic`, `failed` ou `échec` sont teintées en rouge. *(Choix de l'assistant.)*
   - Bouton « Copier le journal ».
4. **Configuration** : les groupes du § 5.4 en deux colonnes. L'étiquette est en petites capitales (11 px), la valeur en 13 px, les valeurs techniques en monospace.

### 5.6 Précisions (choix de l'assistant, après relecture)

1. **Journaux de Postgres et du pooler : données des utilisateurs.** On applique le masquage du § 5.3 aux lignes des deux conteneurs, puis trois filtres en plus :
   - les lignes `DETAIL:`, `STATEMENT:` et `CONTEXT:` sont retirées ;
   - les littéraux entre apostrophes deviennent `'…'` ;
   - les valeurs `Key (…)=(…)` deviennent `Key (…)=(…)` vidé, soit `=(…)`.

   Une ligne en tête du journal dit « Lignes de détail retirées ». Le journal complet reste dans `journalctl` et `docker logs`, en root.
2. **Module désactivé.** Ses unités n'existent pas sur la machine, puisque `WriteUnits` ne les écrit pas. La liste des services part donc de la liste fixe `units.Names()` et des modules qui les portent (`units.ModuleUnits`).
   - Une unité d'un module désactivé apparaît en `mute` : « désactivé avec le module {nom} », sans journal.
   - Une unité absente alors que son module est actif est une erreur : « absente : lance sudo basalith upgrade ».
   - Sur la carte d'un module désactivé, la ligne des services dit « Aucun service tant que le module est désactivé. ».
3. **Masqueur.** Un seul masqueur, `Mask`, dans un nouveau fichier de `internal/system`. Il applique dans l'ordre :
   1. les valeurs de secret exactes, avec aussi leur forme encodée pour une URL et leur forme base64 ;
   2. les URL `postgres://` et `postgresql://` réduites à `postgresql://***@hôte` ;
   3. les motifs `password=…`, `PASSWORD '…'`, `secret=…` et `token=…`, sans tenir compte de la casse du mot-clé.

   « Quelle que soit la casse » vaut pour les mots-clés, pas pour les valeurs. `system.Redact` existant n'est pas modifié.
4. **Réglages de Postgres.** Ils sont lus par `SHOW` sur la connexion superuser que `doctor` ouvre déjà, avec un délai de 2 s.
   - Si Postgres ne répond pas, le groupe Postgres porte `"error": "postgres_injoignable"`. La page affiche « Postgres ne répond pas ; réglages illisibles », et garde ce qui vient de `basalith.conf` (port, locale).
   - Tout groupe dont une lecture échoue porte son propre `error`.
5. **Taille et coût.**
   - Les journaux ne font pas partie de la réponse sondée.
   - `GET /api/v1/server/inventaire` renvoie tout sauf les journaux, soit quelques kilo-octets.
   - Le journal d'un service est lu au dépliage, par `GET /api/v1/server/inventaire/journaux/{id}`, puis à nouveau seulement sur clic de « Actualiser ».
     - `{id}` est cherché dans la liste du relevé : jamais de chemin ni de nom libre.
     - Un `id` inconnu donne 404.
   - Le fichier est plafonné à 1 Mo : au-delà, on retire les lignes les plus anciennes de chaque journal à parts égales.
   - Sans ce découpage, un onglet ouvert relirait jusqu'à environ 750 Ko par minute, soit environ 1 Go par jour.
6. **Droits de lecture.**
   - `/var/lib/basalith` est en `0711 root:root` : traversable. `inventaire.json` en `0640 root:basalith` est donc lisible par le compte `basalith`.
   - `ProtectSystem=strict` sur la console laisse `/var/lib` en lecture seule, ce qui suffit.
   - À vérifier sur le vrai serveur après la mise à jour : la route doit répondre 200.
7. **États des vérifications.**
   - `Pending` est rendu comme `skipped`.
   - Un `userMustDo` égal à la sentinelle `modules.NothingToDo` (« rien ») est traité comme absent.

## 6. Sécurité (rappel de la spec principale § 7)

- La console n'est jamais exposée à Internet. Aucune règle d'écoute ou d'accès ne change.
- Le compte `basalith` ne gagne aucun groupe, aucune règle sudo, aucun socket.
- Les deux nouvelles routes sont en lecture seule. La seule entrée est l'`id` d'un service, cherché dans le relevé (jamais un chemin, jamais passé à une commande).
- Le fichier est en `0640 root:basalith`. Il est masqué avant écriture et ne contient aucun secret (§ 5.3).

## 7. Installation, mise à jour, désinstallation, doctor

- `WriteUnits` écrit les deux unités, et l'installation active la minuterie. La mise à jour fait de même, puisqu'elle réécrit les unités. La désinstallation les retire : elles sont ajoutées à `units.Names()`.
- `doctor` ajoute `basalith-inventaire.timer` aux « Services du cœur ».
- CHANGELOG, section « Ajouté ».

## 8. Laissé au constructeur

- La forme exacte des noms en clair de chaque unité, à écrire une fois dans `internal/units` à côté des noms.
- Le découpage des fichiers Go : un paquet `internal/inventaire` est probable.
- La façon de lire `shared_buffers` et les autres réglages Postgres : `SHOW` par la connexion superuser déjà utilisée par `doctor`, ou le fichier de configuration écrit par `pgsetup`.
