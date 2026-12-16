# Ne rien abîmer chez l'utilisateur : derniers correctifs de l'audit

Chantier 4 de l'audit du 2026-12-09. Les chantiers 1 (redémarrage sur accord),
2 (disque) et 3 (pare-feu souple, page Ports) sont faits.

## Pourquoi

Basalith est public. Il s'installe sur des serveurs qui font déjà tourner
autre chose : un site, Docker, un Postgres installé par apt, fail2ban. Une
seule machine abîmée ou un seul conseil qui fait supprimer un composant du
système coûterait la confiance des premiers utilisateurs. Règle du
propriétaire : Basalith ne casse rien, ne dégrade rien, et ne conseille
jamais une commande qui casse.

## Objectifs

1. Ne plus jamais rendre `apt` inutilisable (dépôt Docker en double).
2. Plus aucun conseil destructeur dans les textes affichés (install,
   doctor, console, désinstallation).
3. Cohabiter avec un Postgres installé par apt et avec un compte système qui
   occupe l'identifiant 999, au lieu de refuser l'installation.
4. Postgres ne prend plus pour lui la mémoire des autres programmes.
5. Ne pas ouvrir le port 80 quand rien ne s'en sert (mode IP).
6. Ne plus laisser grossir de fichier sans limite ; dire clairement ce qui
   reste après désinstallation, et retirer ce que Basalith a posé quand
   c'est sans risque.

## Non-objectifs

- Désinstaller Docker, fail2ban ou nftables à la place de l'utilisateur.
- Changer l'identifiant de Postgres sur un serveur déjà installé (pas de
  migration de fichiers).
- Limiter la taille du journal système (journald) : c'est la politique de
  l'hôte.
- Revoir le pare-feu (chantier 3).

## Anti-objectifs

- Une mise à jour qui redémarre Postgres ou change sa mémoire sans action de
  l'utilisateur.
- Un correctif qui touche à un fichier ou un paquet que Basalith n'a pas posé.
- Un message qui dit à l'utilisateur de supprimer quelque chose dont Basalith
  ne sait pas qui l'utilise.

## Contraintes

- Textes en anglais, simples, sans emoji. Chaque texte de correction affiché
  dans la console reste listé dans `internal/install/testdata/fix-commands.json`.
- basalith.conf n'est écrit que par `Settings.Put` sous le verrou commun ;
  une valeur par défaut n'est jamais écrite ; l'empreinte (digest) des
  serveurs existants ne change pas.
- Un serveur installé en v0.2.0 qui passe à cette version ne voit aucun
  changement de comportement visible (mêmes identifiants, même mémoire,
  mêmes ports), sauf les textes et le port 80 en mode IP (voir § 5).
- Retour à v0.2.0 possible (sauf le cas du choix 3 ci-dessous) : aucune clé nouvelle de basalith.conf n'est
  écrite par défaut.

## Approches retenues

### Identifiant de Postgres (choix du propriétaire : option 1)

1. **Retenue.** Comme le cache et le pooler : Postgres est lancé avec
   `--user <uid>:<gid>`. À la première installation, si 999 est libre on
   garde 999 (comportement actuel, aucun changement pour la plupart) ; si 999
   est pris, Basalith crée son compte `basalith-postgres` avec un identifiant
   système libre et lance le conteneur avec. L'identifiant choisi est retenu
   (état de l'installation) pour toutes les opérations suivantes. Les
   serveurs déjà installés gardent 999.
2. Écartée : la translation d'identifiants de Docker (userns-remap), qui
   change Docker pour tous les conteneurs de l'utilisateur.
3. Écartée : garder 999 même s'il appartient à un autre compte, qui pourrait
   alors lire les données de Postgres.

### Postgres installé par apt (choix du propriétaire : cohabiter)

Plus de refus parce qu'un paquet `postgresql-*` est installé ou qu'un dossier
`/var/lib/postgresql` existe. Le seul refus restant : le port Postgres choisi
par Basalith est déjà pris sur 127.0.0.1. L'installateur le dit et propose un
autre port (réglage `PostgresPort` existant ; question en mode texte et TUI,
option en ligne de commande déjà existante si elle l'est, sinon la créer).

## Le détail

### § 1 Dépôt Docker

- Avant d'écrire `/etc/apt/sources.list.d/docker.sources`, chercher toute
  source existante qui pointe vers `download.docker.com` (fichiers `.list` et
  `.sources` de `sources.list.d`, et `sources.list`). S'il y en a une, ne rien
  écrire : utiliser ce dépôt tel quel (`apt-get update` puis installation).
- Après toute écriture de source par Basalith, `apt-get update` doit réussir ;
  sinon Basalith retire ce qu'il vient d'écrire (source et clé) et s'arrête
  avec un message clair. `apt` n'est jamais laissé cassé.
- Si l'installation de Docker échoue après l'écriture, retirer aussi la
  source et la clé posées.
- Conflits de paquets : si `docker.io`, `containerd` ou `runc` (paquets de la
  distribution) sont installés sans que `docker` fonctionne, ne pas installer
  `docker-ce`/`containerd.io` par-dessus et ne rien retirer : arrêter avec un
  message qui explique la situation, sans commande de suppression.
- Noter dans l'état de l'installation si c'est Basalith qui a installé
  Docker (et s'il a posé la source et la clé). Inconnu pour les serveurs
  existants.

### § 2 Conseils sans danger

Remplacer chaque conseil destructeur par un conseil sûr. Liste connue (le
constructeur fouille pour en trouver d'autres) :

- `sudo userdel <compte>` (install, `units/users.go`, `hostcheck/conflicts.go`)
  : disparaît avec le § 3 (plus de refus sur l'identifiant 999).
- `sudo apt-get purge 'postgresql*'` : disparaît avec le § 3.
- `sudo apt-get remove docker.io docker-doc docker-compose podman-docker containerd runc`
  (Docker trop ancien) : remplacé par une explication (version trouvée,
  version requise) et un lien vers la documentation, sans commande de
  suppression.
- Désinstallation : le conseil de purger Docker n'apparaît que si l'état dit
  que Basalith l'a installé ; sinon une ligne neutre (« Docker was already
  there before Basalith: left as is. ») ; inconnu (serveurs existants) :
  « Docker stays installed. If you installed it only for Basalith, you can
  remove it with your package manager. » sans commande.
- Disque plein : `sudo docker image prune` (supprime les images de
  l'utilisateur) remplacé par la seule purge des images de Basalith devenues
  inutiles (commande Basalith ou liste précise) ; `journalctl --vacuum-size`
  reste possible mais présenté comme agissant sur tout le journal du
  système.
- « Free port 80 » quand Basalith n'en a pas besoin : supprimé (voir § 5).
- « stop it if it is useless » (ports) : formulation qui n'invite pas à
  arrêter un programme inconnu.
- `sudo rm` vague (health.go ~750) : remplacé par une instruction précise ou
  par la commande Basalith qui fait le ménage.

### § 3 Identifiant de Postgres et Postgres d'apt

- Voir les approches. Toutes les opérations qui supposent 999 (création des
  dossiers, `trim` des journaux, sauvegardes, restauration, `chown`) lisent
  l'identifiant retenu.
- Le test de conflit `existingPostgres` disparaît comme motif de refus ; il
  peut rester une ligne d'information (« A Postgres from apt is running on
  port 5432: Basalith uses port N. »).

### § 4 Mémoire de Postgres

- Nouvelle base de calcul : la mémoire dont Postgres peut disposer. À la
  première installation : si le serveur est presque vide (mémoire disponible
  au moins 80 % du total), la RAM totale comme aujourd'hui ; sinon la mémoire
  disponible à ce moment (MemAvailable), avec un plancher (le constructeur le
  choisit, par exemple 512 Mo). Cette base est retenue dans l'état de
  l'installation et réutilisée ensuite (le pool, les mises à jour), pour ne
  pas changer la mémoire de Postgres d'une fois sur l'autre.
- Serveurs existants (pas de base retenue) : RAM totale, comme aujourd'hui.
- Réglage `BASALITH_POSTGRES_MEMORY` (par exemple `2G`) pour imposer la base ;
  écrit seulement s'il est donné. Changer la valeur prend effet au prochain
  `sudo basalith install` (qui dit qu'il redémarre Postgres).
- Le cache (Valkey) est déjà dimensionné à part ; l'installateur affiche les
  deux montants.

### § 5 Port 80 en mode IP

- En mode IP (installation sans domaine), le pare-feu n'ouvre pas le port 80.
  `doctor` ne signale plus un programme étranger sur le port 80 en mode IP.
- Sur un serveur existant en mode IP, la mise à jour ferme le port 80 de
  Basalith : c'est voulu (rien de Basalith n'y écoute) et ne ferme pas un
  port qu'un service de l'utilisateur utilise. Si un programme de
  l'utilisateur écoute sur 80 à ce moment, il est gardé ouvert (règle du
  chantier 3 : « kept open »). Le constructeur vérifie que c'est bien ce que
  fait le mécanisme existant ; sinon il l'ajoute.

### § 6 Restes et fichiers qui grossissent

- `/var/lib/basalith/logs/pgbouncer.log` : limité en taille par le minuteur de
  ménage existant (`status.Trim`), en gardant la fin du fichier. Taille au
  choix du constructeur (par exemple 50 Mo).
- Désinstallation :
  - retirer la source et la clé Docker si c'est Basalith qui les a posées ET
    que Docker est retiré ; sinon les laisser (Docker en a besoin pour ses
    mises à jour) et le dire ;
  - fail2ban, `python3-systemd`, `nftables` : laissés, avec une ligne qui
    dit qu'ils ont été installés par Basalith si c'est le cas (noter dans
    l'état ce que Basalith a installé), et la commande de retrait seulement
    dans ce cas ;
  - lister à la fin ce qui reste, une ligne par élément.
- Images : à la mise à jour, retirer aussi les anciennes images Postgres et
  Valkey de Basalith qui ne servent plus (jamais une image utilisée par un
  autre conteneur).

## Choix faits après la relecture du constructeur (à vérifier par le propriétaire)

1. **D'où vient l'identifiant de Postgres.** Pas de nouveau stockage : la
   vérité est l'identifiant du compte `basalith-postgres` s'il existe (il
   survit à `uninstall --keep-data`, voir `KeptAccounts`), sinon 999 s'il est
   libre, sinon un identifiant système libre au moment de créer le compte. Une
   réinstallation après `--keep-data` retrouve donc le même identifiant que
   les données gardées.
2. **`--user` seulement si l'identifiant n'est pas 999.** Les serveurs en 999
   gardent exactement les mêmes arguments de conteneur : aucune recréation,
   aucun redémarrage de Postgres à la mise à jour.
3. **Retour à v0.2.0.** Sur un serveur dont Postgres n'est pas en 999, le
   retour à une version qui ne sait pas lancer Postgres avec `--user` est
   refusé par un garde-fou dans `internal/upgrade` (message clair : cette
   installation a besoin de la version X ou plus récente). Ces serveurs
   n'auraient de toute façon pas pu être installés en v0.2.0.
4. **Base de mémoire.** Gardée dans l'état de l'installation
   (`install-state.json`), à côté des marqueurs « posé par Basalith ». Après
   `uninstall --keep-data` elle est recalculée à la réinstallation, ce qui est
   une action de l'utilisateur (l'installateur affiche les montants). Le
   retour à v0.2.0 recalcule sur la RAM totale : accepté, c'est un retour
   arrière demandé ou déclenché par une mise à jour ratée, et Postgres est de
   toute façon redémarré à ce moment.
5. **Le cache suit la même base** : 10 % de la base au lieu de 10 % de la RAM
   totale. Serveurs existants (pas de base) : inchangé.
6. **Installation non interactive avec le port Postgres pris** : refus, avec
   un message qui donne l'option exacte à ajouter (port libre suggéré). Rien
   n'est écrit tout seul dans basalith.conf.
7. **Repli `docker.io`** : marqué « installé par Basalith » comme
   `docker-ce` ; à la désinstallation le conseil de retrait nomme les paquets
   réellement installés (`docker.io` dans ce cas). La source Docker posée puis
   abandonnée est retirée tout de suite (comme aujourd'hui).
8. **« Posé par Basalith » se suit fichier par fichier** (source, clé,
   chaque paquet). Une clé `/etc/apt/keyrings/docker.asc` déjà présente
   n'est jamais réécrite ni retirée : si son empreinte est la bonne, elle est
   réutilisée ; sinon Basalith s'arrête avec un message, sans rien toucher.

## Décisions déjà prises

- Option 1 pour l'identifiant ; cohabitation avec un Postgres d'apt.
- Pas de prison sshd à traiter : l'audit l'avait signalée, le code n'en écrit
  pas.

## Laissé au constructeur

- Où ranger « ce que Basalith a installé » (état existant de l'installation).
- Le plancher de mémoire et la taille limite de `pgbouncer.log`.
- La forme exacte de la question de port Postgres dans le TUI.
- Les autres conseils dangereux trouvés en fouillant.
