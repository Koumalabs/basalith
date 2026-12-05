# Les réglages du pool, modifiables depuis la console

## Pourquoi

La page Pool de connexions montre cinq réglages en lecture seule : taille du
pool, réserve, mode, clients au plus et maximum de Postgres. Aujourd'hui, ils
sont figés dans le code (`poolersetup.DefaultConfig` : 10, 5, transaction, 1000 ;
`pgsetup.maxConnections` : 100) et réécrits à chaque `sudo basalith install`.
Le porteur veut les changer depuis la console, redémarrage de Postgres compris,
et que ses valeurs survivent aux installations et aux mises à jour.

## Objectifs

- Changer les cinq réglages depuis la console, et par une commande
  `sudo basalith pool set` qui fait exactement le même travail.
- Les valeurs choisies font foi : `basalith install`, `basalith upgrade` et la
  réconciliation les relisent au lieu des valeurs par défaut.
- Les quatre réglages de PgBouncer s'appliquent sans couper personne (RELOAD).
- Le maximum de Postgres s'applique par un redémarrage annoncé, confirmé, et
  défait si Postgres ne revient pas.
- La console dit toujours ce qui s'est réellement passé : appliqué, refusé
  (avec la raison), ou échoué (avec la cause et ce qui a été remis en place).

## Hors sujet

- Les réglages par base ou par compte (un pool différent pour une base) :
  les deux réglages « pour chaque base » restent communs à toutes les bases.
- `reserve_pool_timeout`, `server_idle_timeout`, `max_prepared_statements`,
  la taille du pool des accès migrations : inchangés.
- Les autres réglages de Postgres (`shared_buffers`, etc.), sauf `work_mem`
  qui se recalcule avec le maximum.
- Planifier un redémarrage à une heure donnée.

## Ce qui serait un échec, même si ça marche

- Une installation ou une mise à jour qui remet silencieusement 10, 5, 1000
  ou 100.
- Un redémarrage de Postgres lancé sans que le porteur ait vu qu'il coupe
  toutes les bases, ou lancé deux fois.
- Postgres laissé arrêté, ou avec une configuration qui l'empêche de démarrer.
- Une console qui affiche « appliqué » alors que PgBouncer ou Postgres tourne
  encore avec l'ancienne valeur.
- Un nouveau chemin par lequel la console (utilisateur `basalith`) ferait
  écrire à root autre chose que ces cinq valeurs vérifiées.

## Approches considérées

- **A, retenue : la console dépose une demande, un service root l'applique.**
  Même modèle que les alertes. Tout se fait depuis la console, durablement.
  Coût : une unité systemd de plus, un retour en arrière, des tests sur un vrai
  Postgres.
- **B : la console prépare une commande à copier.** Moitié moins de travail,
  aucun chemin root nouveau, mais un terminal pour chaque changement. Gardée
  comme sous-ensemble de A : la commande existe.
- **C : changer à chaud** (SET dans la console d'administration de PgBouncer,
  `ALTER SYSTEM`). Écartée : perdu au redémarrage de PgBouncer, écrasé par
  `install`, et le redémarrage demande root de toute façon.

Le porteur a choisi A.

## Ce qui change

### 1. Les valeurs font foi dans basalith.conf

Cinq nouvelles clés dans `internal/config/settings.go`, écrites seulement hors
valeur par défaut (comme `KeyMajHeure`, par `Put`) :

| Clé | Réglage PgBouncer / Postgres | Défaut |
|---|---|---|
| `BASALITH_POOL_TAILLE` | `default_pool_size` | 10 |
| `BASALITH_POOL_RESERVE` | `reserve_pool_size` | 5 |
| `BASALITH_POOL_MODE` | `pool_mode` (`transaction` ou `session`) | transaction |
| `BASALITH_POOL_CLIENTS` | `max_client_conn` | 1000 |
| `BASALITH_PG_MAX_CONNEXIONS` | `max_connections` | 100 |

- `poolersetup.Config` gagne `Mode` ; `Ini()` l'écrit au lieu de
  `"transaction"` en dur. `DefaultConfig` garde les défauts ; l'étape 5 de
  l'installation (`stepPooler`) les remplace par ceux de `Settings`.
- `pgsetup.Tune` prend le maximum en paramètre ; `work_mem` se calcule avec
  lui (même formule, `maxConnections` remplacé). L'étape 4 (`stepPostgres`) le
  lit dans `Settings`.
- Une valeur illisible ou hors bornes dans basalith.conf : l'installation
  s'arrête avec la clé, la valeur lue et les bornes, sans revenir au défaut en
  silence.
- Ces clés entrent dans `Settings.Digest()` comme les autres. Le service met
  donc à jour `SettingsDigest` de l'état d'installation, sous le verrou, en
  même temps qu'il écrit basalith.conf. Sans cela, `basalith module
  enable|disable` refuserait (`errPendingEdit`) et le `install` suivant
  referait toutes les étapes. (Décision prise pour le porteur.)
- Retour à une version précédente de Basalith : un ancien binaire ignore ces
  clés et sa réconciliation remettrait les défauts. Limite acceptée et écrite
  dans la note de version ; `basalith doctor` de la version courante signale
  l'écart une fois revenu. (Décision prise pour le porteur.)

### 2. Les bornes, vérifiées au même endroit pour la console et la commande

Une seule fonction de validation (paquet nouveau, par exemple
`internal/poolsettings`), appelée par la console avant de déposer, par la
commande, et par le service root avant d'appliquer :

- taille du pool : 1 à 500 ;
- réserve : 0 à 100 ;
- mode : `transaction` ou `session` ;
- clients au plus : 10 à 3 000. Le conteneur PgBouncer a `nofile=4096` ; il
  faut un descripteur par client et par connexion serveur. La borne garde de
  la marge ; la validation refuse aussi `clients + connexions que les pools
  peuvent ouvrir + 100 > 4096`.
- maximum de Postgres : 20 à 1 000, et `work_mem` recalculé jamais sous 4 MB
  (déjà le plancher de la formule).
- **Budget** : avec les nouvelles valeurs, ce que les pools peuvent ouvrir
  (même calcul que `engine.budgetOf` : pool et réserve par base, accès
  migrations, comptes, rôles de l'explorateur de la console) ne doit pas dépasser
  `max_connections - superuser_reserved_connections - reserved_connections`.
  Un changement qui crée un dépassement est refusé, avec le chiffre (« les
  pools pourraient ouvrir 132 connexions, Postgres en accepte 97 »). Si le
  budget dépasse déjà, un changement qui réduit le dépassement est accepté.
- Aucune valeur ne change : refus « rien à changer », rien n'est appliqué.

### 3. La demande

Même mécanique que les alertes (`internal/cli/alertes_demande.go`,
`internal/units/spool.go`), dans un dossier à elle :

- La console (utilisateur `basalith`) écrit un fichier temporaire puis le
  renomme dans `/run/basalith/pool/demandes/<id>.json`. Mêmes droits que les
  alertes (0755 root, 1730 root:basalith), même règle tmpfiles, même
  vérification par descripteur.
- Contenu : `id`, `at`, les cinq valeurs voulues, et l'empreinte (SHA-256)
  de `pgbouncer.ini` et de `basalith.conf` de Postgres que la console a lus.
  Le service refuse si les fichiers ont changé entre-temps (« les réglages
  ont changé depuis l'ouverture de la page, recharge-la »).
- Une demande qui change `max_connections` porte aussi `restart: true` ; le
  service refuse une demande qui change le maximum sans ce champ.
- Une demande de plus de 2 minutes est écartée sans rien faire (les alertes,
  elles, attendent 45 s : un redémarrage se prépare plus lentement). L'âge
  est revérifié juste avant d'écrire « en cours », après l'attente du verrou
  et la lecture de l'usage (bornée à 15 s) : une demande devenue trop
  ancienne est refusée (« demande trop ancienne, rien n'a été fait :
  renvoie-la »), pour que le « rien n'a été fait » que la console affiche à
  2 min 15 s reste vrai. `pool set` n'a pas de date et n'est pas concerné.
- Une seule demande à la fois : la console refuse d'en déposer une si une
  autre attend ou s'applique (résultat « en cours »).
- `basalith-pool-demande.path` (DirectoryNotEmpty) lance
  `basalith-pool-demande.service`, qui exécute `basalith pool demande` en
  root. Unité séparée de celle des alertes : elle appelle Docker, redémarre
  Postgres et peut durer plusieurs minutes, ce que l'unité des alertes n'a ni
  à faire ni le droit de faire (son `ReadWritePaths` couvre déjà
  `/etc/basalith`). `TimeoutStartSec=6min`. Durcissement : `ProtectSystem=strict` avec
  `ReadWritePaths` limité à `/etc/basalith`, `/var/lib/basalith`, le dossier
  des demandes ; accès au socket Docker.
- Le service prend le verrou commun (`upgrade.LockPath`) avec la même attente
  bornée que les alertes ; occupé (installation, mise à jour) : refus
  « occupé », rien n'est appliqué.

### 4. L'application, sous le verrou

`basalith pool demande` et `sudo basalith pool set` appellent la même
fonction :

1. Valider (section 2) contre l'état réel relu sous le verrou.
2. Écrire le résultat `en-cours`.
3. Si un réglage de PgBouncer change : réécrire `pgbouncer.ini` (par
   `poolersetup.Ensure` ou une fonction plus étroite qui n'écrit que ce
   fichier), envoyer RELOAD, puis relire `SHOW CONFIG` et vérifier que les
   quatre valeurs sont celles voulues. Échec : remettre l'ancien fichier,
   RELOAD, résultat « échoué » avec la cause.
4. Si le maximum change : dans le `basalith.conf` de Postgres existant, ne
   changer que `max_connections` et `work_mem`, redémarrer le conteneur,
   attendre qu'il accepte les connexions (60 s au plus pour ce chemin, au lieu
   des 120 s de `readyTimeout`), puis relire `SHOW max_connections`.
   - Pas `pgsetup.Ensure` tel quel : il régénère tout le fichier depuis la RAM
     et recrée le conteneur si l'image ou le port diffèrent. Une fonction plus
     étroite de `pgsetup` le fait, et refuse sans rien toucher si l'image ou
     le port du conteneur ne sont pas ceux attendus (« lance d'abord sudo
     basalith install »). (Décision prise pour le porteur.)
   - Postgres ne revient pas dans les temps, ou revient avec une autre valeur :
     remettre l'ancien fichier, redémarrer à nouveau, attendre ; remettre
     l'ancienne valeur dans basalith.conf. Résultat « échoué », avec la fin
     du journal de Postgres (`diagnose` existe) et l'état final (« Postgres
     tourne avec l'ancienne valeur » ou « Postgres ne redémarre pas : »
     suivi de la marche à suivre). Pire cas avec retour en arrière : environ
     2 min 30.
   - `pgsetup.Ensure` remet aujourd'hui l'ancien fichier seulement si
     `docker restart` échoue, pas si Postgres ne répond pas ensuite : ce cas
     est à ajouter.
   - Ordre quand les deux changent : Postgres d'abord quand le maximum monte
     (le budget doit tenir avant que les pools grossissent), PgBouncer
     d'abord quand il baisse.
5. Seulement une fois tout vérifié : écrire les nouvelles valeurs dans
   basalith.conf et mettre à jour `SettingsDigest`. Une interruption en
   chemin laisse donc basalith.conf sur les anciennes valeurs : le pire est
   un service qui tourne avec la nouvelle valeur jusqu'au prochain `install`,
   qui remet l'ancienne, jamais un redémarrage non confirmé.
6. Écrire le résultat dans `/var/lib/basalith/pool-resultat.json` (0640
   root:basalith) : `id`, état (`applique`, `refuse`, `echoue`, `en-cours`),
   message, valeurs avant et après, durée de la coupure de Postgres s'il y en
   a eu une.
7. Une ligne dans le journal système pour chaque demande : qui (« console »
   ou « commande »), valeurs avant et après, résultat.

Le résultat `en-cours` est écrit à l'étape 2, pour que la console affiche
« Postgres redémarre » pendant la coupure. Un `en-cours` de plus de 7 minutes
(au-delà de `TimeoutStartSec`), ou alors que `basalith-pool-demande.service`
n'est plus actif, compte comme « interrompu » : la console l'affiche ainsi,
avec `sudo basalith pool show` et `basalith doctor` pour voir l'état réel, et
accepte une nouvelle demande. (Décision prise pour le porteur.)

### 5. La console

API (Go, `internal/api` et `internal/console`, à côté de `pool.go`) :

- `GET /api/v1/pool/settings` : les cinq valeurs actuelles (lues dans les
  fichiers), leurs bornes, les empreintes, et le dernier résultat.
- `POST /api/v1/pool/settings` : valide puis dépose la demande, répond `202`
  avec l'`id`. `400` avec la raison si la validation refuse, `409` si une
  demande est déjà en cours.
- Ce sont des réglages du serveur, pas d'une base : les routes ne sont pas
  sous `/projects/{name}`. Toute session de la console peut les changer,
  comme les alertes.

Page (le bloc Réglages de `web/src/pages/pool/PoolSettings.tsx`) :

- Le bloc reste une liste en lecture, avec un bouton « Modifier » qui passe
  les quatre réglages de PgBouncer en champs, et un bouton à part « Changer
  le maximum » pour Postgres. Les deux ne sont jamais dans le même formulaire :
  un changement sans coupure ne doit pas pouvoir emporter un redémarrage.
- Pendant la saisie : le budget est recalculé sous les champs avec les
  nouvelles valeurs (« les pools pourraient ouvrir 83 connexions sur 97 »),
  et un dépassement désactive « Appliquer » avec le chiffre.
- Le mode `session` affiche ce qu'il coûte : chaque client garde sa
  connexion, le pool se remplit plus vite.
- Changer le maximum : un panneau qui dit que toutes les bases seront
  coupées quelques secondes et lesquelles (noms des bases), et un champ où
  taper le nom d'hôte public du serveur pour confirmer. « Redémarrer
  Postgres » n'est actif qu'avec le nom exact.
- Après envoi : la console relit le résultat (toutes les 2 s, 7 minutes au
  plus, arrêt dès un état final ; au-delà, elle affiche « interrompu » comme
  ci-dessus) et affiche « Appliqué », le refus ou
  l'échec avec son message. Pendant la coupure, les erreurs des autres
  lectures de la page sont normales : la page dit « Postgres redémarre »
  plutôt qu'une erreur.
- Le texte de bas de bloc (« Lecture seule… ») est remplacé par ce que fait
  chaque changement (relu sans coupure, ou redémarrage).
- Une maquette du bloc en édition et du panneau de redémarrage est montrée au
  porteur et approuvée avant le code de la page (règle du projet).

### 6. La commande

`sudo basalith pool set [--taille N] [--reserve N] [--mode transaction|session]
[--clients N] [--max-connexions N]` :

- Affiche avant et après, puis demande confirmation ; `--yes` la saute. Avec
  `--max-connexions`, la confirmation dit que Postgres redémarre et coupe les
  bases.
- `sudo basalith pool show` affiche les valeurs actuelles et d'où elles
  viennent (défaut ou basalith.conf).
- `basalith doctor` signale un écart entre basalith.conf et ce que
  PgBouncer ou Postgres appliquent réellement (`SHOW CONFIG`,
  `SHOW max_connections`).

## Contraintes du projet

- Aucun emoji ni pictogramme Unicode ; pas de cadratin dans les textes ;
  aucun `style=` dans le JSX ; aucun bord coloré pour marquer un état.
- Les textes en français, tutoiement, comme le reste de la console.
- Aucun alias, domaine ou détail privé du VPS dans le dépôt
  (`vps-prod.exemple.fr` dans les exemples).
- Tests d'intégration Go sur un vrai Postgres et un vrai PgBouncer
  (`internal/testenv`), dont : le redémarrage réussi, le redémarrage qui
  échoue puis le retour en arrière, le refus pour budget, l'empreinte
  périmée, la reprise des valeurs par `install`.

## Laissé au constructeur

- Le nom du paquet de validation et le découpage entre `poolersetup`,
  `pgsetup` et lui.
- Le partage du code du dossier de demandes avec les alertes (fonctions
  communes paramétrées par le dossier, plutôt qu'une copie).
- Le format exact des messages, dans le ton de la console.
