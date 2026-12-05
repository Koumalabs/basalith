# Basalith — mises à jour de sécurité : prévenir, et appliquer seul

Date : 2026-11-15. Complète `2026-11-10-basalith-design.md` (dite « la spec principale ») et `2026-11-13-modules-alertes-design.md` (dite « la spec des modules »). Ce qui n'est pas dit ici reste régi par elles.

## 1. Intention

Aujourd'hui, rien ne se met à jour seul sur un serveur Basalith, sauf les paquets Ubuntu (`unattended-upgrades`) :

- Postgres tourne dans Docker sur une image épinglée par empreinte (`internal/pgsetup/container.go`, `postgres:18.6@sha256:…`). Ni apt ni Basalith ne la changent. Elle ne change qu'avec une nouvelle version de Basalith, installée par `basalith upgrade`.
- PgBouncer est construit sur une image Alpine épinglée (`deploy/pgbouncer/Dockerfile`) : même chose.
- Basalith ne regarde jamais s'il existe une version plus récente de lui-même.
- Quand Ubuntu a installé un correctif qui demande un redémarrage (vu le 2026-11-14 : `libc6`), personne ne le dit. Le serveur du porteur est resté 5 jours en attente.
- Rien ne prévient l'utilisateur : ni la console, ni `status`, ni `doctor`, ni les alertes.

Si une faille de Postgres est corrigée demain, un serveur Basalith reste vulnérable sans que personne le sache.

Le porteur veut que **le serveur se mette à jour de lui-même** quand il s'agit de sécurité, et sinon qu'il **prévienne clairement** l'utilisateur. Basalith sert au porteur et sera publié pour d'autres : les deux sources d'information comptent (choix du porteur, § 4).

## 2. Objectifs, non-objectifs, anti-objectifs

**Objectifs**
- Une vérification quotidienne, faite par le serveur, de quatre choses (§ 5) :
  1. une version de Basalith plus récente, et si elle est marquée « sécurité » ;
  2. une version mineure de Postgres plus récente que celle embarquée (flux officiel de postgresql.org) ;
  3. un redémarrage demandé par Ubuntu ;
  4. des correctifs de sécurité Ubuntu en attente, ou `unattended-upgrades` désactivé.
- **Mises à jour de sécurité automatiques, activées par défaut** (§ 7) : dans un créneau (par défaut 4 h, après la sauvegarde de la nuit), installer une version de Basalith marquée « sécurité » et redémarrer le serveur si Ubuntu le demande.
- Prévenir partout (§ 8) : alerte Telegram/Discord (si le module `alertes` est configuré), `status`, `doctor`, un bandeau dans la console.
- Côté publication (§ 9) : une marque « sécurité » signée dans chaque version, une tâche planifiée GitHub qui propose la montée de version de Postgres dès sa sortie, et la procédure écrite.

**Non-objectifs**
- Changer de version majeure de Postgres (18 → 19). Jamais automatique, et pas dans ce travail.
- Gérer les mises à jour des paquets Ubuntu : `unattended-upgrades` le fait déjà. Basalith ne fait que les surveiller et redémarrer.
- Mettre Postgres à jour sans nouvelle version de Basalith (changer l'image sur place) : l'image n'aurait été ni testée ni signée avec Basalith.
- Installer une mise à jour depuis la console (bouton). La console n'a pas les droits root (spec principale § 7) ; elle montre la commande.
- Choisir le compte GitHub de publication, générer la vraie clé de signature : c'est la liste de `docs/publication.md`, au porteur.

**Anti-objectifs (échec même si « ça marche »)**
- Une mise à jour automatique qui installe un binaire non signé, ou une version plus ancienne que celle en place.
- Une donnée tirée d'une source non signée (flux de postgresql.org, apt) qui déclenche une action. Elle ne peut que produire un avertissement.
- Une boucle : une mise à jour qui échoue retentée toutes les nuits, ou un serveur qui redémarre en boucle.
- Une alerte « mise à jour disponible » qui fait échouer `doctor` : `upgrade` passe par `doctor` avant d'agir, la mise à jour qui corrige le problème serait alors bloquée par lui.
- Un identifiant du serveur (nom d'hôte, domaine, IP, nombre de projets) envoyé aux sources de versions.
- Un trait, liseré, bordure ou halo de couleur sur le bandeau ou un élément actif de la console (règle absolue du porteur) : l'état se lit par le fond et le texte.
- Des alertes en rafale : la règle anti-rafale du module `alertes` s'applique.

## 3. Contraintes

- Tout ce qui touche à la machine tourne en root par des unités systemd posées par l'installeur, comme le relevé (`basalith inventaire`, `basalith-inventaire.timer`). La console ne lit qu'un fichier ; elle n'appelle jamais le réseau pour ça.
- La vérification d'une version de Basalith réutilise `internal/release` : `checksums.txt` signé par cosign, `version.txt` couvert par la signature, et le refus d'une version plus ancienne (`CompareVersions`).
- `docs/publication.md` n'est pas encore déroulée : l'adresse des versions contient `OWNER`, la clé est une clé de développement. Tout doit marcher et se tester avec une adresse de test, et dire clairement « aucune source de versions configurée » tant que `OWNER` est là.
- Aucune donnée privée du porteur dans le dépôt (exemples : `monapp`, `exemple.fr`, `203.0.113.10`).
- La sauvegarde de la nuit démarre à 3 h avec jusqu'à 30 minutes de décalage aléatoire (`internal/units/units.go`, `BackupOnCalendarTime`).
- Le pare-feu et SSH ne sont jamais touchés par ce travail.

## 4. Approches

| Approche | Pour | Contre |
|---|---|---|
| **A. Vérification quotidienne en root, branchée sur l'existant (choisie)** | un seul endroit qui vérifie ; réutilise la vérification signée de `upgrade` et le module `alertes` ; voit apt et le redémarrage ; la console reste sans réseau sortant | il faut un vrai flux de versions publiées, donc une routine de publication |
| B. La console vérifie elle-même | rien à installer en plus | la console tourne sans root : elle ne voit ni apt ni le redémarrage ; elle sortirait sur Internet ; ce qu'on n'ouvre pas ne prévient pas |
| C. Services extérieurs (suivre les versions sur GitHub, e-mails) | rien à construire | ne prévient que le mainteneur, pas les serveurs des autres ; n'applique rien |

Le porteur a choisi A, avec les deux sources : versions de Basalith **et** flux amont de Postgres.

## 5. Ce que vérifie le serveur

Une commande root, `basalith maj verifier`, nom au choix du constructeur, lancée par un minuteur une fois par jour à une heure tirée au hasard (pour ne pas faire arriver tous les serveurs en même temps sur GitHub), 15 minutes après chaque démarrage, et à la demande. Elle écrit un fichier d'état (§ 6) et ne fait rien d'autre.

### 5.1 Basalith

- Lit la dernière version publiée : `checksums.txt`, sa signature, `version.txt` et un nouveau fichier `release.json` couvert par la signature (§ 9.1). Elle ne télécharge **pas** le binaire.
- Signature invalide, fichier absent ou illisible : la vérification de Basalith est en échec (« impossible de vérifier »), jamais « à jour ».
- Compare au numéro du binaire en place. Plus récent : « disponible », avec les versions de Postgres et de PgBouncer embarquées et le résumé.
- **Sécurité cumulée.** Seule la dernière version est visible (`/latest/download/`). Pour qu'une version normale publiée après une version de sécurité ne la cache pas, `release.json` porte `securitySince` : le numéro de la dernière version qui a corrigé une faille, repris tel quel par toutes les versions suivantes (§ 9.1). Si le binaire en place est **plus ancien** que `securitySince`, la dernière version est une mise à jour de sécurité **pour ce serveur**, même si elle-même n'a rien corrigé de nouveau. Exemple : v1.4.2 corrige une faille, v1.4.3 non ; un serveur en v1.4.1 voit `securitySince: v1.4.2` dans v1.4.3 et installe v1.4.3.
- Une version plus ancienne ou égale n'est jamais proposée.

### 5.2 Postgres en amont

- Lit le flux officiel des versions de postgresql.org (`https://www.postgresql.org/versions.json` : le constructeur vérifie son format et le fige dans un test avec un exemple enregistré).
- Compare la dernière mineure de la majeure embarquée (18) à la mineure épinglée (lue dans le binaire, pas sur le serveur Postgres).
- Plus récente en amont : « Postgres 18.7 est sorti, Basalith embarque 18.6 ». Si une version de Basalith disponible l'embarque déjà, le message dit de l'installer ; sinon, « en attente d'une version de Basalith ».
- Le flux donne aussi la date de fin de support de la majeure : un avertissement à moins de 6 mois (*choix du rédacteur*).
- Ce flux n'est pas signé : il ne déclenche jamais rien (anti-objectif).
- Tant qu'aucune source de versions de Basalith n'est configurée (adresse avec `OWNER`, ou binaire de développement), ce constat n'est ni une alerte ni un bandeau : il est seulement affiché dans la page Serveur et dans `doctor` en information (*choix du rédacteur* : un avertissement permanent sur lequel on ne peut rien faire serait du bruit).

### 5.3 Redémarrage demandé

- `/var/run/reboot-required` présent : « redémarrage en attente depuis <date> », avec les paquets de `/var/run/reboot-required.pkgs`.

### 5.4 Correctifs Ubuntu

- `unattended-upgrades` désactivé (service, ou `APT::Periodic::Unattended-Upgrade "0"`) : avertissement, avec la commande pour le réactiver.
- Nombre de correctifs de **sécurité** en attente. Le constructeur choisit la méthode la plus fiable sur Ubuntu LTS (`/usr/lib/update-notifier/apt-check` si présent, sinon une simulation apt limitée aux origines `-security`). Des correctifs en attente depuis plus de 2 jours signifient que `unattended-upgrades` ne fait pas son travail : avertissement.
- Basalith n'installe aucun paquet.

### 5.5 Réseau et vie privée

- Seules destinations : l'adresse des versions de Basalith (GitHub, et ses redirections de téléchargement) et `www.postgresql.org`.
- Requêtes GET simples : pas de cookie, pas de paramètre, en-tête `User-Agent: basalith` sans version ni identifiant (*choix du rédacteur* : la version n'apporte rien à la source).
- Délais bornés (connexion et réponse), taille des réponses bornée (comme `release.maxTextSize`), lecture stricte.
- Un réglage coupe toute vérification réseau, pour un serveur sans accès Internet. Les vérifications locales (§ 5.3, § 5.4) restent actives.

## 6. Fichier d'état et unités

- Fichier `/var/lib/basalith/mises-a-jour.json` (chemin au choix du constructeur, à côté du relevé), 0640 `root:basalith`, réécrit de façon atomique. Pour chaque vérification : état (`ok`, `attention`, `impossible`), date de la dernière réussite, détail. Plus l'historique des tentatives automatiques (§ 7.4). Aucun secret, aucun texte brut venu du réseau sans passer par une lecture stricte.
- Deux minuteurs, posés par l'installeur et retirés par `uninstall` :
  - la vérification (§ 5) ;
  - l'application automatique (§ 7), à l'heure du créneau, seulement si elle est activée.
- `doctor` vérifie que ces unités sont en place, comme pour les autres minuteurs (`internal/install/health.go`).

## 7. Mises à jour de sécurité automatiques

### 7.1 Réglage

- Un nouveau module de la spec des modules, nom proposé `mises-a-jour`, **activé par défaut** (choix du porteur). Activé, il applique seul ; désactivé, Basalith prévient seulement.
- L'installeur l'explique en une ligne et permet de le désactiver, comme les autres modules ; `basalith module` le change après coup.
- **Serveurs déjà installés** : une clé de module absente prend la valeur par défaut (`internal/config/settings.go`), donc le module s'active au prochain `upgrade`. C'est voulu (*choix du rédacteur* : aucune version n'a encore été publiée, le seul serveur existant est celui du porteur, qui le demande). `upgrade` l'annonce en une ligne (« mises à jour de sécurité automatiques activées, chaque nuit à 4 h ; `basalith module` pour les couper »). Un retour à un binaire qui ne connaît pas le module doit rester possible : le constructeur vérifie que l'ancien binaire tolère la clé (ou ne l'écrit pas tant qu'elle vaut la valeur par défaut).
- Le créneau : `BASALITH_MAJ_HEURE`, par défaut `04:00` (nom au choix du constructeur, même fichier de configuration que les modules). Le constructeur refuse une heure qui tombe dans la fenêtre de la sauvegarde (3 h à 3 h 30).
- La vérification (§ 5) tourne même quand le module est désactivé : prévenir reste toujours actif, sauf coupure explicite du réseau (§ 5.5).

### 7.2 Ce qu'il applique, dans le créneau

Dans l'ordre :

1. **Basalith, quand c'est une mise à jour de sécurité pour ce serveur** (binaire en place plus ancien que `securitySince`, § 5.1) : `basalith upgrade --version <numéro signé lu en § 5.1>`, c'est-à-dire la dernière version, jamais « latest » sans numéro (une version publiée entre la vérification et l'installation n'est pas prise sans avoir été vérifiée). Le binaire est vérifié au téléchargement par `upgrade`, comme aujourd'hui.
2. **Redémarrage**, si Ubuntu le demande **et** que l'étape 1 n'a pas échoué.

Une version normale (sans marque « sécurité ») n'est jamais installée seule : elle est seulement annoncée.

### 7.3 Garde-fous

- La dernière vérification (§ 5) date de moins de 24 h ; sinon, il la relance d'abord.
- Si le module `sauvegardes` est actif : la dernière sauvegarde a réussi dans les 24 h ; sinon, il en lance une et ne continue que si elle réussit.
- Aucune mise à jour en cours ou interrompue (`upgrade.Running`, et l'état « mise à jour interrompue » de `status`).
- `upgrade` passe ses propres vérifications de `doctor` et revient à l'ancienne version en cas d'échec : c'est le filet. L'application automatique n'ajoute pas son propre retour en arrière.
- **Une seule tentative par version**, comptée seulement si `upgrade` a commencé à changer la machine (elle a échoué puis est revenue en arrière, ou s'est interrompue). Une version qui a ainsi échoué n'est plus retentée seule ; elle reste annoncée, avec l'échec, jusqu'à une version plus récente ou une installation à la main.
- Un **refus avant tout changement** (`doctor` déjà en échec, `Preflight`, modules, verrou occupé, réseau, téléchargement ou signature refusés) ne consomme pas la tentative : il est retenté la nuit suivante, avec une alerte « mise à jour automatique bloquée : <raison> » à chaque nuit bloquée (anti-rafale du module `alertes`). Le constructeur classe chaque sortie de `upgrade.Run` dans l'un ou l'autre cas, et le teste.
- L'application automatique ne passe **jamais** `--allow-unhealthy` : un serveur déjà en mauvais état attend un humain.
- Une version qui demande une confirmation tapée (cas `SupportsApply`, « sans retour arrière ») n'est jamais installée seule : elle est annoncée, comme une version normale, avec l'explication.
- **Un seul redémarrage automatique par jour**, jamais si le serveur tourne depuis moins d'une heure, et jamais deux fois de suite pour les mêmes paquets (si `reboot-required` revient juste après un redémarrage automatique, il prévient au lieu de recommencer).
- Rien de tout ça ne touche à la version majeure de Postgres.

### 7.4 Ce qui reste écrit

Chaque tentative (date, version visée, résultat, durée de coupure du pooler) est gardée dans le fichier d'état et dans le journal de `upgrade` (`/var/log/basalith/upgrade.log`). Elle alimente l'alerte et le bandeau (§ 8).

### 7.5 Coupure

- Une mise à jour de Basalith redémarre le pooler : quelques secondes de connexions refusées (dit aujourd'hui par `upgrade`).
- Si elle change l'image de Postgres (le cas de toute mise à jour de sécurité de Postgres), le conteneur Postgres est recréé (`pgsetup` : image différente de `ImageDigest`) : la coupure est plus longue, le temps d'arrêter et de relancer Postgres. Les messages, l'alerte « mise à jour appliquée » et la documentation donnent la durée mesurée (§ 7.4), pas « quelques secondes ».
- Un redémarrage du serveur coupe tout, environ une minute.
- La documentation le dit, et dit comment déplacer le créneau.

## 8. Prévenir

### 8.1 Alertes (module `alertes`)

Nouveaux problèmes détectés par `internal/alertes` (`Detect`), avec la règle anti-rafale existante :

| Problème | Quand |
|---|---|
| Mise à jour de sécurité disponible | une version marquée « sécurité » existe et ne sera pas appliquée seule (module désactivé, ou tentative échouée) |
| Mise à jour appliquée | après une mise à jour automatique réussie (une fois) |
| Mise à jour automatique échouée | après un échec, avec la version et la commande pour réessayer |
| Postgres en retard | une mineure amont plus récente depuis plus de 7 jours sans version de Basalith qui l'embarque (*choix du rédacteur* : laisser le temps de publier) |
| Redémarrage en attente | depuis plus de 24 h sans redémarrage automatique prévu |
| Correctifs Ubuntu bloqués | `unattended-upgrades` désactivé, ou correctifs de sécurité en attente depuis plus de 2 jours |
| Vérification impossible | la vérification de Basalith échoue depuis plus de 3 jours (réseau, signature) |

Les messages ne contiennent ni nom d'hôte complet au-delà de ce que le module envoie déjà, ni secret.

### 8.2 `status` et `doctor`

- `status` : une ligne « Mises à jour », par exemple « ✓ à jour (vérifié il y a 3 h) », « ⚠ sécurité : v1.4.2 disponible, installée cette nuit à 4 h », « ⚠ redémarrage en attente depuis le 14 nov. ».
- `doctor` : les mêmes constats en **attention**, jamais en échec (anti-objectif : `doctor` ne doit pas bloquer `upgrade`). Seules les unités absentes (§ 6) sont un échec, comme pour les autres minuteurs.

### 8.3 Console

- **Bandeau** en haut de toutes les pages (dans `Shell`), seulement quand il y a quelque chose à faire ou à savoir :
  - sécurité disponible et non appliquée seule, ou tentative échouée : bandeau d'avertissement ;
  - mise à jour appliquée dans les 7 derniers jours : bandeau d'information, qu'on peut fermer ;
  - redémarrage en attente, correctifs Ubuntu bloqués : bandeau d'avertissement.

  L'état se lit par le fond du bandeau, son icône et son texte. **Aucun trait, liseré, bordure ni halo de couleur.** Exemple :

  ```
   ┌──────────────────────────────────────────────────────────────┐
   │ ⚠ Mise à jour de sécurité : Basalith v1.4.2 (Postgres 18.7)  │
   │   Sera installée cette nuit à 4 h.  [Détails]                │
   └──────────────────────────────────────────────────────────────┘
  ```
- **Détails** : une section « Mises à jour » dans la page Serveur. Chaque vérification avec son état et sa date, la version en place et celle disponible, le résumé de la version, l'historique des tentatives, le créneau, et la commande à lancer (`sudo basalith upgrade`) quand il faut agir à la main.
- La console lit le fichier d'état (§ 6) par une route de l'API (session requise, `Cache-Control: no-store`). Pas de sondage plus fréquent que le reste de la console (le relevé est déjà relu à l'ouverture des pages).

## 9. Publication

### 9.1 La marque « sécurité », signée

- Chaque version publie `release.json`, listé dans `checksums.txt`, donc couvert par la signature cosign :

  ```json
  { "version": "v1.4.3", "securitySince": "v1.4.2",
    "postgres": "18.7", "pgbouncer": "1.24.1",
    "summary": "Postgres 18.7 : corrige CVE-2026-XXXX (exemple)" }
  ```
- `securitySince` est le numéro de la dernière version qui a corrigé une faille. Il est versionné dans le dépôt (un fichier, au choix du constructeur) et ne change que quand le mainteneur publie une version de sécurité : il y met alors le numéro de cette version. Les versions suivantes le reprennent sans rien faire. Il ne peut donc pas rester « vrai » par oubli : c'est un numéro du passé, pas un drapeau. Absent ou vide (avant la première version de sécurité) : aucune mise à jour n'est de sécurité.
- La construction refuse un `securitySince` plus récent que la version publiée.
- `postgres` et `pgbouncer` sont tirés du code au moment de la construction (épinglage), pas écrits à la main.
- Le résumé est un texte court, affiché tel quel après lecture stricte (longueur bornée, sans balisage).

### 9.2 Suivre Postgres automatiquement

- Une tâche planifiée GitHub (workflow `schedule`, quotidien) compare la dernière mineure de Postgres 18 à celle épinglée. Si elle est plus récente, elle ouvre une demande de modification qui met à jour `Image` et `ImageDigest` (`internal/pgsetup/container.go`), ainsi que les autres endroits qui citent l'image (`deploy/dev/compose.yaml`, `internal/testenv`). L'empreinte est relevée sur l'index multi-architecture, comme aujourd'hui.
- **PgBouncer** : aujourd'hui seule l'image Alpine est épinglée, et `apk` installe `pgbouncer~1.24` à la construction de l'image sur chaque serveur, donc la version exacte peut varier d'un serveur à l'autre. Ce travail épingle le paquet exact (`pgbouncer=<version>-r<N>`) dans `deploy/pgbouncer/Dockerfile` (*choix du rédacteur*). La tâche planifiée suit l'image Alpine et ce paquet. L'image est déjà étiquetée par la version de Basalith (`poolersetup.ImageTag(version)`) : une nouvelle version la reconstruit. `release.json` tire `pgbouncer` de cet épinglage.
- **Les tests de CI tournent sur la demande.** Une demande ouverte avec le jeton fourni par GitHub Actions ne déclenche pas les autres workflows : la tâche planifiée lance donc elle-même la CI sur sa branche (`ci.yml` rendu appelable par `workflow_call`) et indique le résultat sur la demande (*choix du rédacteur* : ni jeton personnel ni application à créer). Le réglage du dépôt « Allow GitHub Actions to create pull requests » s'ajoute à la liste de `docs/publication.md`. Le mainteneur valide, fusionne, et publie une version marquée « sécurité » si la mineure corrige une faille.
- Pas de service tiers à qui donner accès au dépôt (*choix du rédacteur*) : un script dans le dépôt, avec le jeton fourni par GitHub Actions, limité à ouvrir des demandes.

### 9.3 Procédure écrite

`docs/publication.md` gagne une section « Publier une mise à jour de sécurité » : de l'alerte « Postgres en retard » à la publication, en passant par la demande ouverte par la tâche planifiée, et comment marquer la version.

## 10. Vérification

- Tests unitaires de la comparaison des versions, de la lecture stricte de `release.json` et du flux de postgresql.org (exemples enregistrés), de chaque garde-fou du § 7.3 (une tentative par version, un redémarrage par jour, pas de redémarrage à moins d'une heure de fonctionnement, pas d'action sur source non signée).
- Tests de bout en bout avec un faux serveur de versions local : version signée « sécurité » installée dans le créneau ; version normale publiée après une version de sécurité, installée sur un serveur plus ancien que `securitySince` ; refus avant changement retenté la nuit suivante ; signature modifiée refusée ; version plus ancienne refusée ; échec puis retour en arrière, puis pas de nouvelle tentative.
- `doctor` reste en « attention », jamais en échec, pour chaque état du § 8.2.
- Console : bandeau pour chaque état, aucun trait de couleur (garde-fou `styles.test.tsx`), aucune requête réseau sortante.
- Un document de vérification sur un vrai serveur (comme `docs/verification-*.md`), à dérouler par le porteur une fois la première version publiée.

## 11. Laissé au constructeur

- Noms des commandes, des unités, du fichier d'état et des réglages.
- La méthode de comptage des correctifs de sécurité Ubuntu (§ 5.4).
- Le fichier qui porte `securitySince` et la commande qui le met à jour (§ 9.1).
- Le découpage des messages et leur texte exact, en français, tutoiement dans la console et la ligne de commande (comme le reste).
