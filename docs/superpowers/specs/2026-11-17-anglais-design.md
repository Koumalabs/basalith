# Basalith en anglais : conception

## Pourquoi

Basalith va être publié en open source pour un public international. Tout ce
qu'un utilisateur ou un contributeur lit doit être en anglais : la console, la
ligne de commande, les messages du serveur, la documentation, et le code lui
même (noms, commentaires). Aujourd'hui presque tout est en français.

Le porteur a choisi : **anglais seul**, sans système de langues (approche A),
et **tout renommer maintenant**, noms internes compris, avec une migration
pour les serveurs déjà installés (aujourd'hui un seul, le VPS du porteur).
C'est le seul moment où ce renommage ne coûte qu'une migration : après la
publication, chaque nom français resterait à vie.

## Buts

- La console, la CLI, les messages de `doctor`, de l'API et du service root,
  le README, CONTRIBUTING, SECURITY, CHANGELOG, les guides de `docs/` et les
  modèles `.github` sont en anglais.
- Les identifiants sont en anglais : commandes et flags, clés de
  `basalith.conf`, unités systemd, fichiers et dossiers du serveur, routes de
  l'API et de la console, champs et valeurs JSON, clés du stockage du
  navigateur, paquets, fichiers et types Go et TypeScript.
- Les commentaires du code sont en anglais.
- Le VPS déjà installé passe à l'anglais par `basalith upgrade`, sans perdre
  un réglage, un compte, une sauvegarde ni une programmation.
- À la fin, plus aucune compatibilité avec les anciens noms ne reste dans le
  code, et une garde empêche le français de revenir.

## Non-buts

- Un système de langues ou une version française.
- Réécrire l'historique git (les anciens messages de commit restent).
- Traduire les archives de travail : `docs/superpowers/` (specs, plans) et
  `docs/design/maquettes/` restent en français, datées, comme notes de
  conception. `docs/design/assets/README.md` est traduit.
- Changer la collation ou la locale ICU des bases (`BASALITH_ICU_LOCALE`) :
  c'est un réglage des données, pas la langue de l'interface.
- Des redirections depuis les anciennes URL françaises de la console : un
  seul utilisateur les a, il retrouvera ses pages par la barre latérale.

## Anti-buts (ce qui serait un échec)

- Après la migration, un réglage du VPS revenu à sa valeur par défaut (taille
  du pool, maximum de Postgres, heure des mises à jour, module coupé), un
  compte de base devenu « inconnu », une sauvegarde ou une alerte qui ne part
  plus.
- Deux unités qui font le même travail (ancienne et nouvelle) actives en même
  temps.
- Une phrase de la console qui mélange les langues une fois les quatre étapes
  livrées, ou un message traduit qui affirme plus que l'original (la règle
  « la console dit toujours ce qui s'est réellement passé » vaut en anglais).
- Un test modifié pour faire passer une traduction au lieu de vérifier le
  nouveau texte.

## Approches considérées

1. **Tout d'un coup**, une branche, une livraison. Écartée : la migration,
   seule partie qui peut casser un serveur, serait noyée dans des milliers de
   lignes de traduction, et la branche durerait des jours.
2. **Par étapes, chacune fusionnée et déployée** (choisie). Une spec, un plan,
   quatre livraisons ; la migration est relue seule. Coût : entre deux étapes,
   la console mêle les langues (seul le porteur la voit).
3. **Par zones fonctionnelles.** Écartée : les renommages traversent toutes les
   zones, la migration serait éclatée.

## Ton et forme de l'anglais

- Anglais américain, direct, à la deuxième personne (« you »), phrases
  courtes, verbes simples. Le tutoiement devient « you ».
- Casse de phrase pour les titres, boutons et étiquettes (« Apply changes »,
  pas « Apply Changes »).
- Règles de la console inchangées : pas de tiret cadratin, pas d'emoji ni de
  pictogramme Unicode, pas de capitales espacées, pas de `style=`, pas de bord
  coloré pour un état.
- Formats : `en-US` pour les nombres (1,000 ; 1.4 s), les dates (Nov 17, 2026 ;
  24 h ou AM/PM : 24 h, comme aujourd'hui) et les tailles (MB, GB).
- `<html lang="en">`.
- Messages de commit et entrées du CHANGELOG en anglais à partir de la
  première étape. Les entrées passées du CHANGELOG sont traduites à l'étape 4.

## Migration du serveur existant

Un seul serveur est installé : le VPS du porteur. Le porteur a écarté toute
compatibilité de retour arrière (double écriture, règles de priorité,
procédure de restauration) : trop lourde pour un seul serveur, et un défaut
se corrige vite. D'où une bascule unique, à l'étape 1 :

- Au passage à l'étape 1 (`install` et `upgrade`), le binaire lit chaque nom
  anglais ; s'il manque, il relit l'ancien nom français et le réécrit sous le
  nom anglais, puis retire l'ancien :
  - clés de `basalith.conf` ; `alertes.conf` devient `alerts.conf` ;
  - fichiers d'état et de résultat renommés (déplacés, avec leurs droits) ;
  - valeurs des fichiers d'état (`updates.json`, `updates-attempts.json`,
    `inventory.json`, `tls/source`) converties ;
  - marqueurs des comptes réécrits de `v1` en `v2` ;
  - anciennes unités et ancien fichier tmpfiles arrêtés, désactivés et
    supprimés, nouvelles unités activées (un retrait des unités obsolètes est à
    écrire : le mécanisme actuel des unités oubliées ne sert qu'au passage vers
    un binaire sans modules). Exception gardée : l'unité de mise à jour
    automatique n'est jamais arrêtée par le processus qu'elle porte ;
    `uninstall` connaît les deux jeux de noms jusqu'à l'étape 4.
- Les noms d'unités que l'ancien binaire passe au nouveau pendant la mise à
  jour (`BASALITH_UPGRADE_KNOWN_FAILURES`) sont traduits par le nouveau
  binaire, pour qu'une panne déjà connue ne soit pas prise pour une nouvelle.
- L'empreinte des réglages (`SettingsDigest`) dépend des noms des clés : elle
  change une fois, à l'étape 1. Ce changement ne doit recréer ni redémarrer
  Postgres (le contenu de ses fichiers ne change pas) ; PgBouncer redémarre
  comme à chaque version (son image porte le numéro de version).
- Limite acceptée : si le retour arrière automatique se déclenche pendant le
  passage à l'étape 1, l'ancienne version ne trouve plus ses noms ; on
  corrige à la main. Aucune archive particulière n'est faite pour ce passage. Les mises à jour automatiques ne
  peuvent pas déclencher ce passage : aucune source de versions n'est
  configurée.
- Une demande déposée par la console pendant la mise à jour reste sans réponse
  et la console affiche son message existant au bout du délai (pool : « no
  answer from the server » à 2 min 15 s) ; un onglet ouvert avant la mise à
  jour reçoit des 404 sur les anciennes routes : il suffit de recharger.
- Le code de conversion (lecture des anciens noms) est retiré à l'étape 4.
- Les sécurités de la mise à jour ordinaire ne changent pas et restent
  exigées : vérification avant mise à jour, sauvegardes, contrôle de santé,
  retour arrière automatique, unités arrêtées au retour arrière. Elles sont
  mises à jour avec les noms anglais (par exemple `StoppedOnRollback`) et
  doivent fonctionner pour toute mise à jour à partir de l'étape 1, entre
  étapes comprises, puisque ces versions connaissent toutes les noms anglais.
  Les tests existants de la mise à jour (retour arrière compris) restent
  verts, avec les nouveaux noms.

## Table des renommages (fait foi)

### Ligne de commande

| Avant | Après |
|---|---|
| `alertes` | `alerts` |
| `alertes configurer` / `retirer` / `verifier` / `demande` / `test` | `alerts configure` / `remove` / `check` / `request` / `test` |
| `maj`, `maj verifier`, `maj appliquer` | `updates`, `updates check`, `updates apply` |
| `inventaire` | `inventory` |
| `pool demande` | `pool request` |
| `--maintenant` | `--now` |
| `--sans` | `--without` |
| `--certificat`, `--cle` | `--cert`, `--key` |
| `--ports-ouverts` | `--open-ports` |
| `--taille`, `--max-connexions` | `--size`, `--max-connections` (`--reserve` inchangé) |
| noms de modules `certificat`, `pare-feu`, `sauvegardes`, `alertes`, `mises-a-jour` | acceptés jusqu'à l'étape 4, puis seuls `certificate`, `firewall`, `backups`, `alerts`, `updates` |

### Clés de configuration et variables

| Avant | Après |
|---|---|
| `BASALITH_MAJ_HEURE` | `BASALITH_UPDATES_TIME` |
| `BASALITH_MAJ_RESEAU` | `BASALITH_UPDATES_NETWORK` |
| `BASALITH_POOL_TAILLE` | `BASALITH_POOL_SIZE` |
| `BASALITH_PG_MAX_CONNEXIONS` | `BASALITH_PG_MAX_CONNECTIONS` |
| `BASALITH_MODULE_CERTIFICAT` / `PARE_FEU` / `SAUVEGARDES` / `ALERTES` / `MISES_A_JOUR` | `BASALITH_MODULE_CERTIFICATE` / `FIREWALL` / `BACKUPS` / `ALERTS` / `UPDATES` |
| `BASALITH_ALERTES_API_URL` (dans `alertes.conf`) | `BASALITH_ALERTS_API_URL` (dans `alerts.conf`) |
| `BASALITH_INVENTAIRE_PATH` | `BASALITH_INVENTORY_PATH` |

### Unités systemd

| Avant | Après |
|---|---|
| `basalith-alertes.{service,timer}` | `basalith-alerts.{service,timer}` |
| `basalith-alertes-demande.{path,service}` | `basalith-alerts-request.{path,service}` |
| `basalith-inventaire.{service,timer}` | `basalith-inventory.{service,timer}` |
| `basalith-maj-verif.{service,timer}` | `basalith-updates-check.{service,timer}` |
| `basalith-maj-auto.{service,timer}` | `basalith-updates-auto.{service,timer}` |
| `basalith-pool-demande.{path,service}` | `basalith-pool-request.{path,service}` |
| `/etc/tmpfiles.d/basalith-alertes.conf` | `/etc/tmpfiles.d/basalith-requests.conf` |

L'étape 1 arrête, désactive et supprime les anciennes unités et l'ancien
fichier tmpfiles, puis active les nouvelles, dans la même passe que les autres
unités (mécanisme des unités oubliées existant). Les programmations gardent
leur heure (`BASALITH_UPDATES_TIME`).

### Fichiers et dossiers du serveur

| Avant | Après |
|---|---|
| `/etc/basalith/alertes.conf` | `/etc/basalith/alerts.conf` |
| `/var/lib/basalith/alertes-etat.json`, `.lock` | `alerts-state.json`, `alerts-state.lock` |
| `/var/lib/basalith/alertes-resultat.json` | `alerts-result.json` |
| `/var/lib/basalith/pool-resultat.json` | `pool-result.json` |
| `/var/lib/basalith/inventaire.json` | `inventory.json` |
| `/var/lib/basalith/mises-a-jour.json` | `updates.json` |
| `/var/lib/basalith/mises-a-jour-tentatives.json` | `updates-attempts.json` |
| copie abîmée `mises-a-jour-tentatives.json.corrompu` | `updates-attempts.json.corrupt` |
| `/var/lib/basalith/maj-annonce` | `updates-notice` |
| `/run/basalith/alertes`, `/run/basalith/alertes/demandes` | `/run/basalith/alerts`, `/run/basalith/alerts/requests` |
| `/run/basalith/pool/demandes` | `/run/basalith/pool/requests` |

Droits et propriétaires inchangés (mêmes modes que les anciens).

### Données gardées sur le serveur

| Avant | Après |
|---|---|
| `basalith-compte:v1:<base>:lecture\|ecriture\|personnalise` | `basalith-account:v2:<base>:read\|write\|custom` |
| `basalith-compte-suppression:v1:` | `basalith-account-deletion:v2:` |
| `basalith-compte-retire:v1` | `basalith-account-removed:v2` |
| `tls/source` : `fourni`, `fourni-a-recharger`, `acme-a-recharger` | `provided`, `provided-reload`, `acme-reload` |
| `updates.json` status : `attention`, `impossible`, `non-configure`, `coupe` | `warning`, `error`, `not-configured`, `disabled` |
| `updates-attempts.json` result : `installee`, `echouee`, `bloquee`, `redemarre`, `annoncee` | `installed`, `failed`, `blocked`, `restarted`, `announced` |
| `inventory.json` groupes `serveur`, `sauvegardes`, `certificat`, `pare-feu` ; contrôle `maj-auto` | `server`, `backups`, `certificate`, `firewall` ; `updates-auto` |
| `inventory.json` sous la forme française (régénéré chaque minute) | pas converti : une forme française se lit comme absente (« relevé pas encore fait ») |
| identifiant de contrôle `maj` (`status`, `inventory.json`, clés de `BASALITH_UPGRADE_KNOWN_FAILURES`) | `updates` |
| `alerts-state.json` clés `maj:securite`, `maj:postgres`, `maj:redemarrage`, `maj:ubuntu`, `maj:verification`, `maj:bloquee` | `updates:security`, `updates:postgres`, `updates:reboot`, `updates:ubuntu`, `updates:check`, `updates:blocked` |
| `alerts-state.json` clés `maj:echec:<v>`, `maj:installee:<v>` ; préfixe Keep `maj:` | `updates:failed:<v>`, `updates:installed:<v>` ; `updates:` |
| `alerts-state.json` étapes du certificat `14j`, `3j`, `expiré`, `illisible` | `14d`, `3d`, `expired`, `unreadable` |
| `/etc/basalith/modules.json` champ `majHour` (créneau du module updates, lu par la console, `module list` et les alertes) | `updatesTime` ; pas de conversion à part : la vue est réécrite à chaque install (`WriteView`) ; les lecteurs lisent `majHour` en repli jusqu'à l'étape 4 (l'anglais gagne si les deux sont présents) |

### API et échanges console / root

| Avant | Après |
|---|---|
| `/api/v1/server/alertes`, `/alertes/demandes` | `/api/v1/server/alerts`, `/alerts/requests` |
| `/api/v1/server/inventaire`, `/inventaire/journaux/{id}` | `/api/v1/server/inventory`, `/inventory/logs/{id}` |
| `/api/v1/server/mises-a-jour` | `/api/v1/server/updates` |
| codes `demande_invalide`, `demande_en_cours`, `reglages_refuses` | `invalid_request`, `request_pending`, `settings_refused` |
| champs `taille`, `maxConnexions`, `valeurs`, `empreintes` | `size`, `maxConnections`, `values`, `digests` |
| champs `avant`, `apres`, `coupureSecondes`, `debut` | `before`, `after`, `downtimeSeconds`, `startedAt` |
| états `applique`, `refuse`, `echoue`, `en-cours`, `interrompu` ; source `commande` | `applied`, `refused`, `failed`, `running`, `interrupted` ; `command` |
| actions d'alertes `configurer`, `retirer`, `tester`, `surveillance` ; champ `surveillance` | `configure`, `remove`, `test`, `watch` ; `watch` |
| statut de projet `sain`, `attention`, `alerte` | `healthy`, `warning`, `alert` |
| niveau d'état (`/api/v1/status*`) `attention`, `alerte` | `warning`, `alert` (`ok` ne change pas) |
| codes d'erreur du relevé (`inventory.json`) `absente`, `docker_injoignable`, `systemd_illisible`, `journal_illisible`, `postgres_injoignable`, `modules_illisibles`, `certificat_illisible` | `missing`, `docker_unreachable`, `systemd_unreadable`, `journal_unreadable`, `postgres_unreachable`, `modules_unreadable`, `certificate_unreadable` |
| genre de connexion du pool (`/api/v1/projects/{name}/pool`) `compte` | `account` |
| mode de certificat `fourni`, `aucun` | `provided`, `none` |
| preset de compte `lecture`, `ecriture`, `personnalise` | `read`, `write`, `custom` |

Les champs déjà neutres (`reserve`, `mode`, `clients`) ne changent pas.

### Console

| Avant | Après |
|---|---|
| `/connexion`, `/nouvelle-base` | `/login`, `/new-database` |
| `/serveur`, `/serveur/mises-a-jour`, `/serveur/alertes` | `/server`, `/server/updates`, `/server/alerts` |
| `/projets/:name` | `/projects/:name` |
| `/structure/index` | `/structure/indexes` |
| `/server/modules`, `/server/services`, `/server/configuration` | inchangées |
| `/structure/fonctions`, `/structure/declencheurs` | `/structure/functions`, `/structure/triggers` |
| `/sauvegardes`, `/sante`, `/comptes`, `/reglages` | `/backups`, `/health`, `/accounts`, `/settings` |
| redirections `/etat`, `/activite`, `/erreurs`, `/requetes-lentes` | supprimées |
| `?suite=`, `?periode=` | `?next=`, `?period=` |
| ancres `#erreurs`, `#requetes`, `#mot-de-passe`, `srv-maj` et ids de sections | `#errors`, `#queries`, `#password`, `srv-updates`, ids anglais |
| clés `basalith.maj.info.*`, `basalith.maj.securite.masquee`, `basalith.nouvelle-base.orm`, `basalith.accueil.vue` (`liste`/`cartes`), `basalith.sql.partage`, `basalith.deconnexion`, valeurs `replie`/`deplie` | `basalith.updates.info.*`, `basalith.updates.security.hidden`, `basalith.new-database.orm`, `basalith.home.view` (`list`/`cards`), `basalith.sql.share`, `basalith.logout`, `collapsed`/`expanded` |
| types `NoticeKind` `securite`, `redemarrage`, `sauvegardes`, `installee` | `security`, `restart`, `backups`, `installed` |

Clés du navigateur : au premier chargement, une valeur sous l'ancienne clé est
déplacée sous la nouvelle (si la nouvelle manque), pour garder les onglets SQL
et les préférences. Ce code part à l'étape 4.

Les clés `basalith.sql.onglets.*` et `basalith.sql.gardees.*` (onglets SQL et requêtes gardées, par compte et projet) existent bien : elles deviennent `basalith.sql.tabs.*` et `basalith.sql.kept.*`, déplacées une fois (même suffixe). Les onglets de l'explorateur de tables vivent à part, sous `basalith:explorer-tabs:<projet>` (déjà en anglais). `basalith.deconnexion` devient `basalith.logout` sans déplacement (elle ne porte qu'un horodatage de signal).

### Code

- Paquets Go : `internal/alertes` en `internal/alerts`, `internal/inventaire`
  en `internal/inventory`, `internal/maj` en `internal/updates` ; fichiers
  `alertes*.go`, `inventaire*.go`, `maj*.go` renommés en conséquence, dans
  `cmd/`, `internal/cli`, `internal/api`, `internal/install`, `internal/units`
  (testdata compris).
- Identifiants français (`Certificat`, `PareFeu`, `Sauvegardes`,
  `MisesAJour`, `Deps.Alertes`, `PoolDemandes`, `MajVerify`,
  `KeyPoolTaille`, `LevelAlerte`, `frenchList`, types TS `Inventaire*`,
  `Alertes*`, `Releve.tsx`, `useInventaire.ts`…) renommés en anglais.
- Scripts et fichiers hors code : `deploy/e2e/*`, `deploy/release/*`,
  `.github/workflows/*`, `.github/ISSUE_TEMPLATE/*`, guides `docs/*.md`
  (`depannage.md` en `troubleshooting.md`, `verification-*.md` en
  `verification-*.md` anglais).
- Identifiants renommés hors de la liste ci-dessus (étape 2, tâche 1) :
  `Maj*`/`maj*` en `Updates*`/`updates*` (`MajHour` en `UpdatesHour`,
  `ErrMajAttempts` en `ErrUpdatesAttempts`…), `Alertes*` en `Alerts*`,
  `Alerte` en `Alert`, `Demande(s)*` en `Request(s)*`, `Inventaire*` en
  `Inventory*`, `frenchDate` en `englishDate`, `Absente` en `Absent`,
  `Illisible(s)` en `Unreadable`, `Injoignable` en `Unreachable`,
  `tranche`/`Tranche` en `bucket`/`Bucket`, `Nom` en `Name`, `lecteur` en
  `reader`, `lente` en `slow`, `vide` en `empty`, `serveur` en `server`,
  `choisi` en `chosen`, `superAutre` en `superOther`, et les mots français
  des noms de tests (`Maintenant` en `Now`, `Annule` en `Canceled`,
  `ParAutorite` en `ByAuthority`, `PortsOuverts` en `OpenPorts`,
  `Tutoiement` en `SecondPerson`). Valeurs de `Message.Kind` (en mémoire
  seulement) : `problem`, `reminder`, `resolved`.

La table est la référence ; un nom français trouvé hors de la table suit la
même logique (mot anglais simple, même forme) et est ajouté à la table dans
le même commit.

## Les quatre étapes

Chaque étape est une branche, relue, fusionnée dans `main`, déployée sur le
VPS et vérifiée avant la suivante.

### Étape 1 : renommages et migration

Tout ce qui est dans les tables ci-dessus et gardé sur le serveur ou échangé
entre processus : CLI (commandes, flags, sous-commandes appelées par les
unités), clés, unités, fichiers, dossiers, marqueurs, valeurs d'état, API et
champs JSON (avec `api-types.ts` et les appels de la console, qui doivent
continuer à marcher), avec la conversion décrite plus haut. Les textes affichés ne
changent pas encore, sauf ceux qui citent un nom renommé (commande, chemin,
unité) : ils citent le nouveau nom.

Vérifications :
- Tests de conversion sur un faux serveur : `basalith.conf` avec les clés
  françaises (pool à 12, maximum à 120, heure à 05:00, module sauvegardes
  coupé), anciens fichiers d'état, marqueurs `v1` ; après la mise à jour,
  chaque valeur est relue identique sous son nom anglais, les anciens noms ont
  disparu, Postgres n'est ni recréé ni redémarré.
- Unités : aucune ancienne présente après la mise à jour ; chaque nouvelle
  active avec la même programmation.
- Sur le VPS : `doctor` en ordre, réglages du pool identiques (`pool show`),
  comptes de base toujours reconnus dans la console, alertes et sauvegardes
  programmées, une demande de réglage et une demande d'alerte traitées par les
  nouvelles unités, 0 démarrage au repos sur 15 min.

### Étape 2 : textes du binaire Go

Tous les textes de Go : CLI, `install`, `upgrade`, `doctor`, `status`, messages
d'erreur, messages de l'API et des services root, journaux ; commentaires Go ;
identifiants Go restants. Les tests Go vérifient les nouvelles phrases.

### Étape 3 : textes de la console

Tous les textes de `web/src` (y compris ceux construits côté console à partir
de données), formats `en-US`, routes et clés du navigateur de la table,
`lang="en"`, commentaires TS. Les tests vérifient les nouvelles phrases ; les
gardes existantes restent vertes. Captures avant et après des écrans
principaux à 1440 et 390 px : aucun texte coupé ou débordant (l'anglais a des
longueurs différentes).

### Étape 4 : documentation et nettoyage

- README, CONTRIBUTING, SECURITY, CODE_OF_CONDUCT, CLA, CHANGELOG (entrées
  passées traduites), `docs/*.md`, `docs/design/assets/README.md`, modèles
  `.github`, commentaires et scripts restants.
- Retrait de la conversion (lecture des anciens noms, déplacement des clés du
  navigateur, noms de modules français acceptés, anciens noms connus de
  `uninstall`, débuts de raison français des tentatives de mise à jour lus
  dans `updates-attempts.json` : `frenchReasonPrefixes` de
  `internal/updates/apply.go`).
- Restes français connus après l'étape 2 : le chemin serveur
  `.../dernier/fullchain.pem` et `.../dernier/privkey.pem` (dossier
  `dernier`, oublié à l'étape 1 ; le renommer demande une étape de migration
  du dossier, donc un choix à part), et les réponses `o` et `oui` encore
  acceptées par la CLI (invites `[Y/n]` et `[y/N]`).
- Garde contre le français : un test Go et un test web échouent si un fichier
  source hors tests et hors archives contient une lettre accentuée française
  (`é è ê à ù ç î ô û ë ï`) ou un mot d'une courte liste (`les`, `des`, `une`,
  `pour`, `avec`, `est`, `dans`, `sur`, `pas`) entre délimiteurs de chaîne ou
  de commentaire. Les exceptions (noms propres, données de test qui doivent
  être françaises, comme une collation) sont listées dans la garde.
- Sur le VPS : `doctor` en ordre, comptes reconnus.

## Ce qui reste au constructeur

- La forme exacte des phrases anglaises, dans le ton ci-dessus, en gardant le
  sens exact et la prudence des phrases d'origine.
- Le découpage de chaque étape en tâches.
- La forme de la garde contre le français (une ou plusieurs listes, où elle
  vit), tant qu'elle couvre Go et web et qu'elle échoue sur un texte français
  réintroduit.
- Les noms des identifiants de code hors table, selon la même logique.
