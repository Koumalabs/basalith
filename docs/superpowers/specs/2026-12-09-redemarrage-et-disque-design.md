# Ne plus redémarrer sans accord, protéger le disque (design court)

Date : 2026-12-09. Validé par le propriétaire le même jour.

## Pourquoi

Le dépôt est public depuis le 2026-12-09. Un audit du code a montré deux
façons dont Basalith peut nuire à une machine qui fait aussi tourner autre
chose :

- le module `updates`, actif par défaut, redémarre **tout le serveur** vers
  04:00 dès qu'Ubuntu crée `/var/run/reboot-required` (noyau, libc installés
  par unattended-upgrades), même sans mise à jour de Basalith ce soir-là
  (`internal/updates/apply.go`, `reboot()`). Ubuntu, lui, ne redémarre jamais
  seul par défaut ;
- les sauvegardes écrivent `pg_dump` sans regarder l'espace libre et ne
  suppriment les anciennes qu'**après** (`internal/backup/job.go`) : elles
  peuvent remplir un disque partagé avec les autres applications.

Règle du propriétaire : installer, mettre à jour ou laisser tourner Basalith
ne doit jamais casser ni dégrader la machine. Mieux vaut prévenir que faire.

## Objectifs

- Aucun redémarrage de la machine sans accord explicite de l'utilisateur.
- Les sauvegardes ne remplissent jamais le disque ; quand la place manque,
  l'utilisateur est prévenu.
- L'utilisateur apprend que le disque se remplit assez tôt pour agir, même
  sans Telegram ni Discord.

Hors sujet : le pare-feu (design à part), les autres constats de l'audit.

## Approches considérées

- Redémarrage : (a) garder le redémarrage automatique en le documentant mieux ;
  (b) le rendre optionnel, désactivé par défaut, et prévenir à la place ;
  (c) le supprimer complètement. Choix : (b). (a) laisse la surprise ; (c)
  retire un service utile à qui veut une machine sans entretien.
- Disque : (a) seulement alerter plus tôt ; (b) contrôler la place avant
  chaque sauvegarde, supprimer les anciennes avant, et alerter à deux niveaux.
  Choix : (b). Une alerte seule n'empêche pas Basalith de remplir lui-même
  le disque la nuit.

## Chantier 1 : redémarrage

- Les mises à jour de sécurité de Basalith restent automatiques la nuit (elles
  ne redémarrent que ses conteneurs, jamais la machine).
- Le redémarrage de la machine demandé par Ubuntu devient une option
  **désactivée par défaut** (« redémarrage automatique »). Toute la logique
  actuelle de `reboot()` (heure de fonctionnement minimale, une fois par jour,
  pas de boucle) reste, mais ne s'exécute que si l'option est active.
- Option désactivée et redémarrage demandé : Basalith prévient sans rien
  faire, dans la cloche de la console (notice `restart`, qui existe déjà), la
  carte Mises à jour, `doctor` et une alerte si un canal est configuré. Le
  message dit pourquoi (paquets), depuis quand, et donne `sudo reboot`.
- Activer ou désactiver : une question dans l'installeur (réponse par défaut :
  non), un drapeau `--auto-reboot` à `install`, et une commande après
  l'installation. La console affiche le réglage et la commande, sans pouvoir le
  changer.
- Serveur déjà installé : l'upgrade passe l'option à « désactivé » (le seul
  serveur existant est celui du propriétaire, qui la réactive d'une commande).
- La description du module `updates` ne dit plus « reboots if Ubuntu asks for
  it » quand l'option est désactivée.

## Chantier 2 : disque

- Avant chaque passe de sauvegarde : supprimer d'abord les sauvegardes plus
  vieilles que la rétention, en gardant toujours la plus récente de chaque base.
- Pour chaque base : estimer la place nécessaire (taille de la dernière
  sauvegarde de cette base plus une marge). Si l'écrire ferait passer le disque
  sous 10 % libres, sauter cette base : échec de sauvegarde avec un message
  clair (place manquante, combien, que faire). Une base sans sauvegarde
  précédente est tentée si le disque a plus de 10 % libres.
- Les sauvegardes tournent avec une priorité basse (processeur et disque).
- Deux niveaux, alignés sur la page Santé (80 % et 90 % occupés) :
  avertissement à 80 % (console, alerte une fois), problème à 90 % (alerte et
  rappel chaque jour, `doctor` en échec).
- L'alerte disque apparaît aussi dans la cloche de la console.
- À la fin de l'installation, proposer en une ligne de configurer un canal
  d'alerte (Telegram ou Discord), qu'on peut passer.

## Laissé au constructeur

La marge exacte de l'estimation, le nom de l'option et de la commande, la
façon de baisser la priorité (unité systemd ou `ionice`/`nice` sur
`pg_dump`), le texte exact des messages (en anglais, comme le reste de
l'interface).
