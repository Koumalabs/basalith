# Basalith — modules désactivables et alertes (avant la v1 publique)

Date : 2026-11-13. Complète et amende `2026-11-10-basalith-design.md` (dite « la spec principale ») : § 5 « Serveur dédié », § 5 étape 2, § 7 « Pare-feu ». Ce qui n'est pas dit ici reste régi par la spec principale.

## 1. Intention

Aujourd'hui, Basalith veut un serveur pour lui seul. L'installeur refuse de démarrer si un programme écoute sur 80, 5432, 7400 ou le port du pooler, si un Postgres est installé, ou si un conteneur Docker étranger existe. Après l'installation, Basalith renouvelle son certificat en ouvrant lui-même le port 80 et pose un pare-feu qui refuse tout sauf SSH, 80, le pooler et Tailscale.

Le porteur veut pouvoir faire tourner Basalith **à côté d'autres services** sur le même VPS : un Nginx en reverse proxy sur 80/443, des services sur d'autres ports, Docker déjà installé, et un pare-feu géré par lui (UFW d'Ubuntu ou celui de l'hébergeur).

Plutôt qu'un « mode avancé » vague (rejeté par le porteur), **chaque brique de Basalith porte un nom et peut être activée ou désactivée séparément**. Par défaut, tout est activé : c'est l'installation simplifiée d'aujourd'hui. Désactiver une brique veut dire « je m'en occupe moi-même », et Basalith dit clairement ce qu'il attend alors de l'utilisateur.

Une brique désactivée laisse un trou que personne ne surveille, par exemple un certificat qui expire. Le porteur veut donc aussi des **alertes envoyées sur Telegram ou Discord**.

Le porteur veut les deux avant la première publication publique.

## 2. Objectifs, non-objectifs, anti-objectifs

**Objectifs**
- Cinq modules désactivables, chacun avec un nom : `certificat`, `pare-feu`, `protection`, `sauvegardes`, `console` (§ 4).
- Ports de Postgres, du pooler et de la console réglables dans le fichier de configuration (§ 6).
- Coexistence avec les services et conteneurs Docker de l'utilisateur (§ 5).
- Changer l'état d'un module après l'installation, sans réinstaller et sans couper les apps (§ 7).
- Un module `alertes` qui prévient sur Telegram et/ou Discord (§ 8).

**Non-objectifs**
- Configurer Nginx, certbot ou le pare-feu de l'utilisateur. Basalith explique ; il ne touche pas.
- Cohabiter avec un autre Postgres installé sur la machine : il continue de bloquer (§ 5, choix du constructeur de la spec).
- D'autres canaux d'alerte que Telegram et Discord (e-mail, webhook générique) : plus tard.
- Exposer la console publiquement : toujours exclu en v1 (spec principale § 7).

**Anti-objectifs (échec même si « ça marche »)**
- Un réglage qui rend Postgres joignable depuis Internet.
- Un changement de module qui coupe l'accès SSH ou les apps Vercel déjà branchées.
- Un secret (jeton Telegram, URL de webhook Discord, mots de passe) dans un journal, une URL de la console ou un message d'alerte.
- Des alertes en rafale : un problème qui dure ne doit pas envoyer un message toutes les 5 minutes.
- Basalith qui désinstalle, reconfigure ou arrête Docker, ou qui supprime ce qu'il n'a pas posé : le certificat de l'utilisateur, ses règles de pare-feu, ses conteneurs.

## 3. Le cœur et Docker

**Le cœur** n'est pas un module : Postgres et le pooler (PgBouncer) sont toujours installés.

**Docker n'est pas un module** (décision du porteur). C'est un outil de la machine, dont Basalith se sert sans en être le propriétaire :
- absent : l'installeur l'installe, et l'annonce avant de le faire (« Docker n'est pas installé : je vais l'installer ») ;
- présent : il est utilisé tel quel, sans changer sa configuration ;
- jamais désinstallé, arrêté ou reconfiguré, y compris par `basalith uninstall` (c'est déjà le cas aujourd'hui) ;
- les conteneurs de l'utilisateur ne bloquent plus l'installation. Basalith ne touche qu'aux siens (`basalith-postgres`, `basalith-pgbouncer`, et ceux à venir, tous préfixés `basalith-`).

## 4. Les modules

| Module | Activé (par défaut) | Désactivé : ce que fait Basalith | Désactivé : ce que fait l'utilisateur |
|---|---|---|---|
| `certificat` | Let's Encrypt en HTTP-01 sur le port 80, renouvellement par `basalith-cert-renew.timer` | n'ouvre jamais le port 80 ; lit le certificat et la clé aux chemins donnés ; recharge PgBouncer quand on le lui demande ; surveille l'expiration (§ 8) | obtient et renouvelle le certificat du domaine de la base (ex. `certbot --nginx -d db.exemple.com`), et ajoute la commande de rechargement à son renouvellement |
| `pare-feu` | règles nftables de Basalith (ou règles ajoutées à UFW s'il est actif) : SSH, le pooler, Tailscale, le port 80 **seulement si `certificat` est actif**, et les ports listés par l'utilisateur dans la configuration (§ 6) | ne pose et ne modifie aucune règle | ouvre le port du pooler (et SSH) dans son pare-feu ou celui de l'hébergeur |
| `protection` | fail2ban sur les échecs d'authentification du pooler (règle de la spec principale § 7) | ne l'installe pas, ou le retire | rien |
| `sauvegardes` | sauvegardes quotidiennes (`basalith-backup.timer`) | ne sauvegarde pas ; `doctor`, `status` et la console affichent en permanence « sauvegardes désactivées » | sauvegarde lui-même, s'il le veut |
| `console` | interface web, en local ou sur Tailscale (spec principale § 7) | pas de service web ; tout passe par la ligne de commande | rien |

*Choix du rédacteur :* la collecte des mesures (CPU, mémoire, disque, état du pooler) et la lecture du journal du pooler (`basalith-pooler-log`) font partie du **cœur**, pas du module `console`. Aujourd'hui, la console collecte les mesures (`internal/console/run.go`, `internal/store/metrics.go`), et `doctor` range sous « console » les minuteurs du certificat et des sauvegardes (`internal/install/health.go:262`). Ce travail sort donc la collecte dans un service du cœur, et `doctor` range chaque unité sous son module. Désactiver la console ne coupe ni les mesures, ni l'alerte mémoire, ni `basalith status`.
| `alertes` | **désactivé par défaut** (il faut le configurer) | — | — (voir § 8) |

**Certificat fourni par l'utilisateur.**
- L'utilisateur donne deux chemins : le certificat complet (chaîne comprise, ex. `/etc/letsencrypt/live/db.exemple.com/fullchain.pem`) et la clé (ex. `…/privkey.pem`).
- Avant d'utiliser ces fichiers, Basalith vérifie quatre points :
  1. ils sont lisibles ;
  2. le certificat est valide aujourd'hui ;
  3. il couvre le domaine de la base ;
  4. la clé correspond au certificat.
  
  Si un point échoue, il refuse avec la cause et la correction, sans rien changer.
- La commande de rechargement (nom laissé au constructeur, par exemple `basalith cert reload`) refait ces vérifications, recopie le certificat là où PgBouncer le lit, puis recharge PgBouncer sans couper les connexions. Si un point échoue, elle garde l'ancien certificat, sort avec un code non nul et l'écrit dans le journal.
- L'installeur affiche la ligne exacte à ajouter au renouvellement. Avec certbot, c'est un « deploy hook », par exemple : `certbot renew --deploy-hook "basalith cert reload"`, ou un script dans `/etc/letsencrypt/renewal-hooks/deploy/`.
- Les fichiers de `/etc/letsencrypt` restent ceux de l'utilisateur : Basalith les lit et ne les modifie ni ne les supprime jamais.

**Pare-feu et autres services de la machine.** Dans nftables, un « drop » d'une table l'emporte sur les « accept » des autres. Si le pare-feu de Basalith est actif, il coupe donc tout ce qu'il n'ouvre pas, y compris le Nginx de l'utilisateur. C'est pourquoi la configuration a une liste de ports à ouvrir en plus (§ 6). L'installeur et `module enable pare-feu` affichent les ports où un programme écoute en public et qui ne sont pas dans cette liste, avec une confirmation : « nginx écoute sur 443 : ce port sera fermé. L'ajouter à la liste ? ».

*Amendement (revue finale, C-1) :* cette question ne vaut qu'avec nftables. Avec UFW, Basalith ajoute seulement ses propres règles et ne ferme rien : les autres ports restent gérés par les règles UFW de l'utilisateur. Aucune question n'est posée et aucun port n'est ajouté d'office à la liste, même avec `--yes` ; `module enable pare-feu` le dit en une ligne. Un port publié par un conteneur Docker (`docker-proxy`) n'est pas proposé non plus : son trafic ne traverse pas la table de Basalith.

**Règles UFW marquées.** Chaque règle UFW que Basalith ajoute porte le commentaire `basalith` (`ufw allow … comment basalith`). Basalith ne retire que les règles qui portent ce commentaire : une règle `allow 80/tcp` posée par l'utilisateur n'est jamais touchée. Aucune installation publique n'existe encore avec des règles non marquées, donc il n'y a rien à migrer.

**Règles qui restent vraies quels que soient les modules** (spec principale § 7) :
- Postgres écoute seulement sur `127.0.0.1` (déjà le cas : `internal/pgsetup/tune.go`, réseau `host`, sans port publié par Docker). Désactiver `pare-feu` ne l'expose donc pas.
- La console écoute seulement en local ou sur Tailscale.
- Seul le pooler écoute sur Internet, et seulement en TLS.

## 5. Vérifications de l'installeur

La vérification « Serveur dédié » est remplacée par des vérifications qui suivent les modules actifs :
- **Ports :** chaque port qu'utilisera Basalith doit être libre :
  - Postgres et le pooler, toujours ;
  - la console, si `console` est actif ;
  - le port 80, si `certificat` est actif.
  
  Un programme qui écoute sur un autre port n'est pas un conflit.
- **Port 80 joignable depuis Internet** (vrai test Let's Encrypt, inchangé) : seulement si `certificat` est actif. Sinon, l'installeur vérifie le certificat fourni (§ 4). *Amendement (revue finale, I-5) :* le test est sauté quand le module `certificat` est déjà actif et que le certificat en place couvre le même domaine pour plus de 30 jours ; le résultat dit « sauté : certificat valable jusqu'au … ».
- **Docker :** les conteneurs étrangers ne sont plus vérifiés. Un conteneur `basalith-*` qui existe déjà reste traité comme aujourd'hui (installation reprise).
- **Postgres déjà installé** sur la machine : bloque toujours. *Choix du rédacteur :* l'image utilise l'UID 999 et ses propres dossiers ; les faire cohabiter demande une étude à part, et le porteur n'en a pas besoin.

## 6. Fichier de configuration

- `/etc/basalith/basalith.conf` existe déjà, au format `CLÉ="valeur"`. Il contient les secrets générés et les réglages lus par la console et les commandes. Il garde l'état des modules, les ports, les chemins du certificat fourni et la liste des ports à ouvrir en plus dans le pare-feu.
- **Ce fichier fait foi** pour tous les réglages. *Choix du rédacteur :* aujourd'hui, `install-state.json` garde le port du pooler et `loadConf` réécrit `basalith.conf` à partir de lui (`internal/install/install.go:666`), donc une modification faite à la main serait écrasée. Avec ce travail, `install-state.json` ne garde que l'avancement des étapes. Un drapeau passé à `install` (ex. `--pooler-port`) écrit sa valeur dans `basalith.conf` et l'emporte sur l'ancienne, en le disant.
- Le nom des clés est laissé au constructeur, avec le préfixe `BASALITH_` (ex. `BASALITH_MODULE_CERTIFICAT="off"`, `BASALITH_POSTGRES_PORT="5432"`, `BASALITH_CONSOLE_PORT="7400"`, `BASALITH_TLS_CERT_FILE=…`).
- Valeurs par défaut : tous les modules actifs sauf `alertes`. Ports : Postgres 5432, console 7400, pooler 6432 (comme aujourd'hui). Aujourd'hui, 5432 et 7400 sont des constantes répétées dans plusieurs fichiers (`internal/firewall/rules.go`, `internal/install/install.go`, `internal/install/health.go`) : elles doivent toutes venir de la configuration.
- **Modifié à la main :** une valeur invalide (port hors limites, deux briques sur le même port, module inconnu) est refusée avec un message clair par toutes les commandes qui lisent le fichier. Un fichier invalide ne doit jamais laisser une installation à moitié appliquée. Pour appliquer un changement fait à la main, l'utilisateur relance `sudo basalith install`, qui remet la machine en conformité comme aujourd'hui.
- **Changer le port de Postgres ou du pooler après l'installation :** le changement est appliqué, mais un nouveau port du pooler change les URL données aux apps. L'installeur le dit avant d'appliquer, et la console montre les nouvelles URL.
- **À l'installation (TUI) :** une liste des modules, tous cochés sauf `alertes`. Chaque module décoché affiche une ligne qui dit ce qu'on attendra de l'utilisateur. Sans TUI, des drapeaux (noms laissés au constructeur, ex. `--sans certificat`) ou le fichier de configuration préparé à l'avance donnent le même résultat.

## 7. Changer un module après l'installation

- `basalith module list` (sans root) montre chaque module, son état, et ce qu'il demande quand il est désactivé.
- `sudo basalith module disable <nom>` et `sudo basalith module enable <nom>` changent l'état. La commande commence par vérifier les prérequis, puis montre ce qu'elle va faire et demande confirmation, sauf avec `--yes`.

| Changement | Prérequis vérifiés avant tout changement | Effet |
|---|---|---|
| `disable certificat` | certificat fourni valide (§ 4) | retire le minuteur de renouvellement, recharge PgBouncer avec le certificat fourni, affiche la ligne de renouvellement à ajouter ; le port 80 est libéré |
| `enable certificat` | port 80 libre et joignable (vrai test) | obtient un certificat Let's Encrypt, recharge PgBouncer, remet le minuteur |
| `disable pare-feu` | avec UFW actif : une règle UFW de l'utilisateur ouvre déjà le port du pooler (et le 80 si `certificat` est actif, et les ports de la liste « à ouvrir en plus ») ; sinon refus, même avec `--yes`, avec la commande à lancer (« sudo ufw allow 6432/tcp ») — *amendement (revue finale, I-1)* | rappelle d'ouvrir soi-même le port du pooler et SSH (confirmation obligatoire, même avec `--yes` si la sortie est un terminal), puis retire la table nftables de Basalith ou ses règles UFW, et seulement elles |
| `enable pare-feu` | ports SSH détectés (comme aujourd'hui) | pose les règles comme à l'installation |
| `disable` / `enable protection`, `sauvegardes`, `console` | — | retire ou installe le service et ses unités ; les sauvegardes déjà faites ne sont jamais supprimées |

- **Pendant le changement, les apps restent branchées :** le domaine et le port du pooler ne changent pas, et PgBouncer est rechargé, pas redémarré.
- **Relancer la même commande** ne change rien et le dit.
- **`basalith upgrade`** garde l'état des modules. *Choix du rédacteur :* le retour arrière vers un binaire qui ne connaît pas les modules est refusé si un module est désactivé, car ce binaire reposerait tout (port 80, pare-feu…). Comme la première version publique contiendra les modules, le cas ne vise que les versions de développement. Sa vérification de santé (avant et après) n'attend pas les unités des modules désactivés : un minuteur de renouvellement absent parce que `certificat` est désactivé n'est pas une panne.
- **`basalith doctor` et `basalith status`** listent l'état des modules et ne signalent pas l'absence d'une brique désactivée. Ils signalent ce qui compte quand elle est désactivée :
  - certificat fourni bientôt expiré ou illisible ;
  - port configuré occupé par un autre programme ;
  - « sauvegardes désactivées ».
- **`basalith uninstall`** ne retire que ce que Basalith a posé. Il ne touche jamais au certificat fourni, aux règles de pare-feu de l'utilisateur, à Docker ni aux autres conteneurs.

## 8. Module `alertes`

**Canaux** (l'un, l'autre ou les deux) :
- Telegram : jeton d'un bot et identifiant de la discussion ;
- Discord : URL d'un webhook du salon.

**Secrets.**
- Ils sont stockés dans un fichier lisible par root seulement (*choix du rédacteur :* un fichier à part, pas `basalith.conf`, que le groupe `basalith` de la console peut lire ; la console n'en a pas besoin).
- Ils n'apparaissent jamais dans un journal, un message, une URL de la console, ni dans la sortie de `module list` ou de `doctor`, qui affichent seulement « configuré ».

**Fonctionnement.**
- Un minuteur systemd lance une vérification toutes les **5 minutes**, en réutilisant les contrôles de `basalith doctor`.
- Un problème qui apparaît envoie un message. Tant qu'il dure, un rappel part toutes les **24 h**. Quand il disparaît, un message « résolu » est envoyé.
- *Choix du rédacteur :* le certificat fait exception à ce rythme. Le message part à 14 jours, puis à 3 jours, puis chaque jour une fois le certificat expiré.
- L'état déjà notifié est gardé sur le disque, pour qu'un redémarrage ne renvoie pas tout.
- Un envoi qui échoue (réseau, jeton refusé) est écrit dans le journal, sans le secret, et retenté à la vérification suivante. Il ne bloque jamais rien d'autre.
- `sudo basalith alertes test` (nom laissé au constructeur) envoie un message d'essai sur chaque canal configuré et dit lequel a échoué, et pourquoi.

**Ce qui déclenche une alerte** (validé par le porteur) :

| Problème | Seuil |
|---|---|
| Certificat bientôt expiré (Let's Encrypt ou fourni) | 14 jours avant, puis 3 jours avant |
| Sauvegarde en échec ou absente (si `sauvegardes` est actif) | aucune sauvegarde réussie depuis 36 h |
| Disque presque plein | 90 % |
| Service arrêté ou qui redémarre en boucle | Postgres, pooler, console (si active) |
| Mise à jour revenue en arrière | dès qu'elle a lieu |
| Mémoire | 90 % pendant plus de 10 minutes |

**Seuils propres aux alertes.** *Choix du rédacteur :* les alertes ont leurs propres seuils (tableau ci-dessus) et ne changent pas ceux de `doctor`. `doctor` signale un certificat à moins de 14 jours et une sauvegarde de plus de 26 h (`internal/install/health.go:37-39`). L'alerte de sauvegarde attend 36 h pour qu'une nuit ratée puis rattrapée ne réveille personne. Les alertes réutilisent les mesures et les textes de cause et de correction de `doctor`, pas ses seuils.

**Contenu d'un message :**
- le nom du serveur (domaine de la base), le problème en une phrase et ce qu'il faut faire, avec la commande quand c'est possible ;
- les mêmes textes que `doctor`, en français ;
- jamais de secret ni d'URL de connexion.

**Réseau :** seulement des requêtes HTTPS sortantes vers les API de Telegram et de Discord, avec un délai maximal court. Aucun port n'est ouvert.

## 9. Ce que le constructeur doit tester en priorité

1. **Coexistence :**
   - un faux service sur 80 et 443 et un conteneur Docker étranger : l'installation avec `certificat` et `pare-feu` désactivés passe ;
   - la même machine avec `certificat` actif : l'installation refuse, à cause du port 80.
2. **Bascule de `certificat` sur une installation qui tourne :**
   - une app connectée en continu au pooler ne voit aucune coupure ;
   - un certificat fourni invalide (mauvais domaine, expiré, clé qui ne correspond pas) est refusé sans rien changer.
3. **`disable pare-feu` :** seules les règles de Basalith disparaissent ; une règle UFW de l'utilisateur ajoutée avant, même identique (`allow 80/tcp`), reste en place ; SSH reste joignable. Avec `pare-feu` actif, un port de la liste « à ouvrir en plus » est joignable, et un port hors de la liste ne l'est pas.
4. **Postgres jamais public :** avec `pare-feu` désactivé, une connexion au port de Postgres depuis l'extérieur échoue (test sur la VM).
5. **Alertes :**
   - pas de rafale : un problème qui dure 1 h envoie exactement un message, et un rappel après 24 h ;
   - un « résolu » quand il disparaît ;
   - un envoi qui échoue ne bloque rien et ne journalise aucun secret.
6. **Upgrade avec modules désactivés :** la vérification de santé ne signale pas les unités absentes.

## 10. Laissé au constructeur

- Les noms exacts des commandes, drapeaux et clés de configuration, avec ces contraintes : en français, cohérents avec les commandes existantes, et le nom des modules tel qu'au § 4.
- La forme de la liste des modules dans la TUI.
- La façon de recharger le certificat dans PgBouncer sans coupure.
- La source des mesures de mémoire sur 10 minutes (les mesures de l'état du serveur existent déjà).
- Le découpage en tâches et l'ordre de livraison.

## 11. Mises à jour de la spec principale

À faire en même temps que ce travail :
- § 5 : remplacer « Serveur dédié (décision du porteur) » par un renvoi à ce document ; mettre la liste des étapes d'installation en accord avec les modules.
- § 7 « Pare-feu » : préciser que le module peut être désactivé, et que Postgres reste en local quoi qu'il arrive.
