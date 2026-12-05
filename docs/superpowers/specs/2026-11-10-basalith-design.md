# Basalith — document de conception

Date : 2026-11-10 · Statut : brouillon à valider

## 1. Intention

Basalith transforme un VPS vierge en **serveur de bases Postgres (et plus tard de cache) prêt pour des apps serverless** (Vercel en premier), avec une **console web moderne** pour créer des bases, récupérer les URL de connexion, explorer les données et surveiller le serveur.

Pourquoi : les développeurs qui hébergent leurs apps sur Vercel paient un service par brique (Supabase, Neon, Upstash…), avec des offres gratuites limitées à un projet par compte. Le porteur du projet a vécu ce problème : un compte Upstash par projet pour rester dans l'offre gratuite. Il a monté à la main un VPS équivalent (Postgres 18, PgBouncer en TLS, Let's Encrypt, pare-feu, fail2ban, sauvegardes) et veut que cette configuration devienne un produit : installable en une commande, open source, puis éventuellement proposé en version hébergée (« son propre Supabase »).

Ce qui le rend spécial :
- **Pensé pour le serverless** : pooler en mode transaction pour l'app, alias en mode session pour les migrations lancées au build Vercel, deux URL fournies (`DATABASE_URL`, `DIRECT_URL`) et le code prêt à coller pour chaque ORM.
- **Installation qui guide vraiment** : ce qu'il faut préparer avant, des vérifications réelles, un suivi étape par étape, des erreurs expliquées avec la solution.
- **Uniquement la base et le cache**, très bien faits. Pas une plateforme fourre-tout.

## 2. Public

Un développeur qui s'intéresse à l'auto-hébergement, en a assez de payer de multiples services, et installe Basalith lui-même sur un VPS (Hetzner, OVH, Scaleway…). Il est à l'aise avec SSH, mais ne veut pas passer une journée à configurer PgBouncer, TLS et le pare-feu.

## 3. Objectifs, non-objectifs, anti-objectifs

**Objectifs**
- D'un VPS vierge à une base branchée sur Vercel en **moins de 5 minutes**, propagation DNS mise à part.
- Une console aussi agréable que celle de Supabase pour la partie base de données.
- Des réglages sûrs par défaut : rien d'exposé qui ne doive l'être, TLS partout côté Internet, privilèges minimaux.
- Un projet open source sérieux : stable, testé, documenté, versions publiées et signées.

**Non-objectifs (pas maintenant)**
- Authentification des utilisateurs finaux, stockage de fichiers, fonctions serverless, temps réel : jamais dans le périmètre.
- Plusieurs serveurs pilotés depuis une seule console : plus tard (plateforme hébergée), mais l'architecture ne doit pas l'empêcher (§ 9).
- Suivi des migrations dans la console : le porteur l'a explicitement retiré.
- Réplication, haute disponibilité, restauration à un instant précis : hors version 1.

**Anti-objectifs (ce qui serait un échec même si « ça marche »)**
- Un installeur opaque : il plante ou bloque sans dire pourquoi, ou découvre un prérequis (port 80 fermé, DNS absent) au milieu de l'installation au lieu de le signaler avant.
- Une console exposée à Internet par défaut, ou un superuser joignable depuis Internet.
- Une copie de l'identité visuelle de Supabase (logo, nom, composants reconnaissables). L'ambiance (sombre, sobre, un accent de couleur) est voulue ; l'identité doit être propre à Basalith.

## 4. Feuille de route

L'ordre a été choisi par le porteur : d'abord créer une base et la brancher sur Vercel, l'explorateur ensuite. La place du cache en dernier est une proposition qu'il n'a pas contestée.

| Version | Contenu | Critère de réussite |
|---|---|---|
| **v1** | Installeur complet ; console : connexion, liste des projets, création de base, écran « Connect », régénérer le mot de passe, supprimer une base | Un inconnu installe Basalith sur un VPS neuf et déploie une app Prisma sur Vercel avec migrations au build, sans lire autre chose que l'installeur et la console |
| **v2** | Explorateur de tables : grille, filtres, tri, modification de cellules, insertion, structure, éditeur SQL | On consulte et corrige ses données sans autre outil |
| **v3** | État du serveur : CPU, RAM, disque, connexions, requêtes/s, requêtes lentes, erreurs récentes, taux d'erreur | On voit en un coup d'œil si tout va bien, et pourquoi sinon |
| **v4** | Cache compatible Upstash : un cache par projet, URL et token, explorateur de clés, mémoire, compteurs de rate limiting | Un projet qui utilise `@upstash/redis` et `@upstash/ratelimit` bascule sur Basalith en changeant seulement deux variables d'environnement |

## 5. Expérience : l'installation (v1)

Une commande (`curl -fsSL https://… | sh`) télécharge le binaire `basalith`, vérifie sa signature, puis lance `basalith install`, une interface dans le terminal (Go + Bubble Tea).

**Étape 1 — Préparation.** Avant toute action, l'installeur :
1. Demande le nom de domaine du serveur de base (ex. `db.exemple.com`) et un e-mail pour Let's Encrypt.
2. Affiche ce que l'utilisateur doit faire, avec le pourquoi de chaque point :
   - l'enregistrement DNS `A` (et `AAAA` si IPv6) vers l'IP publique détectée, avec l'avertissement Cloudflare (proxy désactivé, « DNS only ») ;
   - les ports à ouvrir **dans le pare-feu de l'hébergeur** : 80 (création et renouvellement du certificat, à laisser ouvert), le port du pooler (6432 par défaut) et, en v4, celui du cache ;
   - garder un accès de secours (console de l'hébergeur).
3. Vérifie, et affiche chaque résultat (✓ / ✗ / en attente) :
   - système pris en charge, ressources (cœurs, RAM, disque), architecture ;
   - Docker présent ou installable ;
   - ports locaux libres (5432, 6432, et selon les modules 7400 et 80), et détection d'un Postgres déjà installé ;
   - le DNS pointe bien vers ce serveur ;
   - **le port 80 est joignable depuis Internet** (module certificat actif ; sinon, le certificat fourni est vérifié), par un vrai test : une validation dans l'environnement de test (staging) de Let's Encrypt. Un test lancé depuis le serveur ne voit pas le pare-feu de l'hébergeur. C'est la leçon tirée d'un vrai VPS, dont l'hébergeur filtrait les ports en amont.
   - le port du pooler joignable depuis Internet : voir § 12, question ouverte.
4. Pour chaque échec : la cause, l'action à faire, puis « Entrée pour revérifier ». Rien n'est modifié tant que les vérifications bloquantes ne passent pas.

**Cohabitation avec d'autres services.** Depuis le plan 5, Basalith n'exige plus un serveur pour lui seul : chaque brique est un module qu'on peut désactiver, et seuls les ports que Basalith utilise doivent être libres. Un Postgres déjà installé sur la machine bloque toujours. La règle complète est dans `2026-11-13-modules-alertes-design.md` (§ 3 à § 5), qui amende ce paragraphe.

**Étape 2 — Installation.** Liste d'étapes avec leur état (fait, en cours avec animation, à venir), la durée de chaque étape, une ligne de détail sur ce qu'elle fait réellement (ex. « shared_buffers = 2GB »), une barre de progression, et une touche pour afficher le journal détaillé. Étapes :
1. Docker
2. Pare-feu (module)
3. Certificat TLS (module ; le certificat fourni par l'utilisateur sinon)
4. Postgres (réglé selon la RAM)
5. Pooler, et recopie de son journal
6. Protection contre les essais de mots de passe (module)
7. Sauvegardes (module) et surveillance
8. Console (module) et compte administrateur

**Étape 3 — Fin.** Un récapitulatif : comment ouvrir la console (tunnel SSH avec la commande exacte, ou l'adresse Tailscale), où sont les journaux, comment mettre à jour.

**En cas d'échec :** l'étape affiche la cause en clair, ce qu'il faut faire (avec la commande quand c'est possible) et le chemin du journal complet (`/var/log/basalith/install.log`). Relancer `basalith install` reprend là où l'installation s'était arrêtée : chaque étape est idempotente et son état est mémorisé.

**Autres commandes :** `basalith upgrade` (mise à jour avec retour arrière si la nouvelle version ne démarre pas), `basalith status`, `basalith uninstall` (qui demande confirmation et propose de garder les données), `basalith doctor` (relance les vérifications).

## 6. Expérience : la console (v1)

La maquette de référence est `docs/design/maquettes/maquettes-v1.html`, à ouvrir dans un navigateur. Elle réunit tous les écrans de la v1 avec l'ambiance retenue : connexion, projets, projet, nouvelle base, Connect, et les quatre états de l'installeur. Les autres fichiers du dossier sont les étapes intermédiaires ; leurs migrations ont été retirées depuis. En cas de différence, le texte ci-dessous fait foi.

**Ambiance visuelle** : fond gris très sombre, bordures fines, texte clair, un seul accent de couleur pour les états positifs et les actions principales, petits libellés en majuscules en police à chasse fixe, une barre d'icônes fine à gauche, une barre du haut avec fil d'Ariane, recherche (⌘K) et bouton « Connect ». Le thème clair est souhaitable mais secondaire.

**Connexion** : un compte administrateur créé à l'installation. Écran de connexion simple.

**Tous les projets** (page d'accueil) : en tête, une ligne sur la santé du serveur (version de Postgres, CPU, RAM, disque). Ensuite, une carte par base : nom, état (sain ou en alerte), taille, connexions actives, dernière sauvegarde, et un petit graphique d'activité (le graphique peut attendre la v3 ; en v1, la carte sans graphique suffit). Bouton « + Nouvelle base ».

**Créer une base** : un champ nom (minuscules, chiffres, `_`, 1 à 41 caractères, commençant par une lettre), puis un bouton. Ce que fait la création, d'après le comportement de `pg-new-project` déjà éprouvé sur le VPS du porteur :
- un rôle dédié avec un mot de passe aléatoire de 32 caractères ;
- une base créée depuis `template0`, en UTF8 avec la locale ICU choisie à l'installation, appartenant à ce rôle ;
- `REVOKE ALL ... FROM PUBLIC` sur la base ;
- `pg_stat_statements` activé dans la base ;
- un alias `<nom>_migrate` dans le pooler, en mode session, avec un petit pool ;
- un échec à n'importe quelle étape annule tout ce qui a été fait (aucun état à moitié créé).

**Connect** (affiché juste après la création, et ensuite via le bouton « Connect » d'un projet) :
- `DATABASE_URL` : pooler, mode transaction, `sslmode=verify-full`.
- `DIRECT_URL` : pooler, alias `_migrate`, mode session, pour les migrations.
- Les deux sont masquées par défaut, avec un bouton pour les afficher et un pour les copier.
- Onglets avec le code prêt à coller : Prisma 7 (`prisma.config.ts`), Prisma 6 (`schema.prisma` + `directUrl`), Drizzle (`drizzle.config.ts` + client), node-postgres (`Pool` + `attachDatabasePool` de `@vercel/functions`), `.env`.
- Le conseil sur la région Vercel la plus proche du serveur.
- Le mot de passe n'est affiché qu'à ce moment-là. Ensuite, la console ne peut plus le relire : il faut le régénérer.

**Régénérer le mot de passe** : un nouveau mot de passe, puis réaffichage des URL. Refusé pour les superusers.

**Supprimer une base** : il faut retaper son nom. La suppression retire la base, le rôle et l'alias du pooler, et propose de garder la dernière sauvegarde.

## 7. Sécurité (exigences)

- **Console jamais exposée à Internet en v1** (décision du porteur) : elle écoute sur 127.0.0.1, et l'installeur propose deux façons d'y accéder. Le tunnel SSH est proposé par défaut, avec la commande exacte affichée. Si Tailscale est détecté, la console peut aussi écouter sur l'adresse Tailscale du serveur. L'accès par un domaine public en HTTPS (port 443, second certificat, double authentification obligatoire) viendra dans une version ultérieure. Le port 443 reste donc fermé en v1.
- **Authentification de la console** : mot de passe haché (argon2id) ; cookie de session `HttpOnly`, `Secure` (sauf en local), `SameSite=Strict` ; protection CSRF ; limitation des essais de connexion ; expiration des sessions. La double authentification (TOTP) est souhaitable : v1 si le coût est faible, sinon v1.x.
- **Postgres n'est jamais exposé directement à Internet.** Seul le pooler l'est, et uniquement en TLS (TLS 1.2 minimum). Les superusers sont refusés par le pooler : l'`auth_query` exclut les rôles superuser, comme sur le VPS actuel.
- **Les rôles de projet** ne peuvent se connecter qu'à leur base : CONNECT retiré à PUBLIC sur `postgres`, `template1` et chaque base.
- **Protection contre les essais de mots de passe** sur le pooler (et sur la passerelle de cache en v4) : bannissement temporaire de l'IP après N échecs, progressif en cas de récidive. Équivalent de la règle fail2ban actuelle (5 échecs en 10 min, 1 h, progressif).
- **Pare-feu** (module `pare-feu`, qui peut être désactivé : l'utilisateur prend alors le pare-feu en charge) : seuls 80 (si le module certificat est actif), le pooler, (v4) le cache et les ports que l'utilisateur ajoute dans `BASALITH_FIREWALL_EXTRA_PORTS` sont ouverts au public, et SSH reste tel que l'utilisateur l'a configuré. **Postgres reste sur 127.0.0.1 quoi qu'il arrive** : désactiver le pare-feu ne l'expose pas. Docker contourne UFW par défaut : la conception doit l'éviter (ports publiés de façon explicite, chaîne `DOCKER-USER` ou équivalent) et un test doit le vérifier.
- **Secrets** : fichiers en 600, jamais dans les journaux, jamais dans les URL de la console. Les mots de passe des projets ne sont pas stockés en clair par Basalith.
- **La console a les droits d'un superuser Postgres**, mais pas ceux de root. Les actions système (pare-feu, certificat, Docker) relèvent d'un composant séparé aux droits limités, ou de l'installeur. Le découpage exact est laissé au constructeur, avec cette contrainte : un défaut dans l'interface web ne doit pas donner root.
- **Chaîne de distribution** : binaires et images signés (cosign), sommes de contrôle, SBOM. Le script d'installation vérifie la signature avant d'exécuter quoi que ce soit.

## 8. Technique (choix déjà faits)

Choix faits par l'assistant à la demande du porteur, qui a dit « ne te base pas sur mes préférences » et a validé le résultat :
- **Go** pour tout ce qui tourne côté serveur : installeur (Bubble Tea), console (serveur HTTP), passerelle de cache (v4). Un binaire unique `basalith` avec des sous-commandes, pour Linux amd64 et arm64.
- **React + Vite** pour l'interface de la console, compilée puis intégrée au binaire (`embed`). Composants pressentis : TanStack Table (grille, v2), CodeMirror (SQL, v2). Le reste est au choix du constructeur.
- **`pgx`** pour Postgres, le client officiel Valkey pour le cache.
- **Docker** pour Postgres, le pooler et Valkey. Images officielles quand elles existent (`postgres:18`, `valkey/valkey`).
- **PgBouncer** comme pooler, avec la configuration éprouvée : `auth_query` via une fonction `SECURITY DEFINER` qui exclut les superusers, mode transaction, `max_prepared_statements` réglé à 200, alias `_migrate` en mode session, TLS avec le certificat Let's Encrypt.
- **Postgres réglé selon la RAM** à l'installation : `shared_buffers` ≈ 25 %, `effective_cache_size` ≈ 75 %, etc. `pg_stat_statements` est préchargé et `track_io_timing` activé.
- **Certificat** : géré par Basalith lui-même (client ACME en Go, défi HTTP-01 sur le port 80), avec renouvellement automatique et rechargement du pooler.
- **Sauvegardes** : chaque nuit, un dump par base, 14 jours de conservation par défaut, et envoi optionnel vers un stockage compatible S3.
- **Restauration en v1** (choix de l'assistant, pour que les sauvegardes soient vérifiables) : une commande `basalith restore <base> [sauvegarde]`. Elle restaure dans une nouvelle base `<base>_restore_<date>` par défaut. Remplacer la base d'origine n'est possible qu'avec `--replace` et une confirmation tapée. Le rôle et l'alias du pooler sont recréés si besoin. Un bouton dans la console viendra plus tard.
- **Version majeure de Postgres** (choix de l'assistant) : figée sur 18 en v1. Les versions mineures arrivent par `basalith upgrade`, avec une image épinglée sur une version précise, jamais `latest`. Le passage à une version majeure (`pg_upgrade`) sort du périmètre de la v1, mais les données vivent dans un dossier propre à la version majeure (`/var/lib/basalith/postgres/18`) pour le rendre possible plus tard. Le retour arrière de `basalith upgrade` ne concerne que les versions mineures.

Systèmes pris en charge en v1 (choix de l'assistant) : Ubuntu 24.04 et 26.04, Debian 12 et 13.

## 9. Préparer la plateforme hébergée sans la construire

- La console passe par une **API interne versionnée** (`/api/v1/...`) pour toutes ses actions. L'interface n'appelle jamais directement la base.
- Le code est séparé en un **moteur** (qui agit sur un serveur : bases, pooler, sauvegardes, métriques) et une **interface**. Plus tard, une console centrale pourra parler au moteur de plusieurs serveurs (un agent sur chaque serveur).
- Rien de tout cela n'est exposé ni documenté publiquement en v1.

## 10. Open source

- **Licence : AGPL-3.0**. C'est une proposition de l'assistant, que le porteur n'a pas encore confirmée. Elle protège contre un hébergeur qui revendrait le projet en service sans rien partager, et laisse la porte ouverte à une offre hébergée.
- **Accord de contribution (CLA)** pour les contributeurs externes, afin de garder la possibilité d'une offre commerciale (proposition, même statut).
- Contenu du dépôt :
  - README avec démarrage rapide ;
  - documentation d'installation et de dépannage ;
  - `CONTRIBUTING.md`, `SECURITY.md` (signalement privé des failles), code de conduite ;
  - modèles d'issues ;
  - `CHANGELOG`.
- **Qualité** :
  - intégration continue avec lint, tests unitaires et tests d'intégration contre de vrais Postgres, PgBouncer et Valkey en conteneurs (testcontainers) ;
  - test de bout en bout de l'installeur sur une VM neuve de chaque système pris en charge, au moins avant chaque version. En v1 (choix de l'assistant), c'est une **liste de vérification manuelle** à dérouler sur une VM jetable avec un sous-domaine de test (le VPS du porteur peut servir pour Ubuntu 26.04). L'automatisation sur des VM cloud viendra plus tard, quand un compte et un budget seront décidés.
- Avant la première version publique, le porteur doit réserver le compte GitHub, le domaine du script d'installation et le registre d'images. En attendant, le développement se fait dans le dépôt local.
- **Versions** : numérotation sémantique, publiées par GoReleaser, signées.
- **Identité** : nom Basalith, choisi par le porteur. Aucun compte GitHub, Docker Hub ni domaine `.dev` ou `.sh` à ce nom n'a été trouvé le 2026-11-10. Il faut les réserver et faire une recherche de marque avant l'annonce publique.
- **Logo (choisi par le porteur)** : un bloc de basalte noir à facettes, sans couleur d'accent, dans `docs/design/logo/`. Il existe en deux versions :
  - `caillou-noir.svg` pour les fonds clairs : README, site ;
  - `caillou-noir-fond-sombre.svg`, aux facettes éclaircies, pour les fonds sombres : console, onglet en thème sombre.

  Il reste à faire une version simplifiée pour le favicon, avec moins de facettes, parce que les détails disparaissent en 16 px. Les essais écartés sont dans `docs/design/_old/`. La couleur d'accent de la console n'est pas encore choisie. Les états (sain, alerte, erreur) restent en vert, orange et rouge, quelle que soit cette couleur.

## 11. Versions suivantes : points de conception déjà connus

**v2 — Explorateur** (d'après la capture de Supabase fournie par le porteur, à adapter) :
- à gauche, liste des tables avec recherche et choix du schéma ;
- onglets pour ouvrir plusieurs tables ;
- en-têtes de colonnes avec le type ;
- filtres, tri, pagination ou défilement virtualisé ;
- modification au double-clic, insertion, suppression avec confirmation ;
- onglets Structure et Index, éditeur SQL avec autocomplétion et historique.

**v3 — État du serveur** :
- métriques système et Postgres relevées régulièrement par le moteur et conservées sur une période glissante (24 h à 7 j) ;
- requêtes lentes via `pg_stat_statements` ;
- **erreurs et taux d'erreur** : Postgres ne garde pas d'historique des erreurs. Il faut lire et agréger ses journaux (et ceux du pooler), et la conception doit le prévoir.

**v4 — Cache compatible Upstash** :
- Valkey, avec une passerelle HTTP en Go qui implémente l'API REST d'Upstash : commandes, pipeline, transactions, et `EVAL`/`EVALSHA` dont `@upstash/ratelimit` a besoin ;
- la passerelle est publique, en TLS, avec un token par projet ;
- elle tourne comme un processus séparé de la console, pour que la surface exposée reste minimale ;
- isolation entre projets : une instance Valkey par projet, ou une instance partagée avec des ACL et des préfixes de clés. C'est au constructeur de trancher. Les scripts Lua de rate limiting rendent les préfixes transparents délicats ;
- dans la console : créer le cache, Connect (URL et token), explorateur de clés (recherche, valeur, durée de vie restante, suppression), mémoire utilisée, requêtes par seconde.

## 12. Laissé au constructeur

- L'organisation du code, le découpage précis entre moteur, installeur et composant privilégié, à condition de respecter la contrainte de sécurité du § 7.
- Où Basalith garde son propre état : base `basalith` dans Postgres ou fichier SQLite.
- L'image PgBouncer : il n'existe pas d'image officielle. Il faut en construire une à partir des sources et la publier, ou en choisir une maintenue, et justifier ce choix.
- Le mécanisme de bannissement (nftables, ou fail2ban installé et configuré) et la gestion du pare-feu selon le système.
- **Question ouverte** : tester depuis Internet que le port du pooler est ouvert. Sans service extérieur, ce n'est pas possible. Options : demander à l'utilisateur de lancer une commande de test depuis son ordinateur (affichée par l'installeur), ou plus tard un service de test public de Basalith. Il faut alors traiter la question de la vie privée (seule l'IP du serveur doit être transmise).
