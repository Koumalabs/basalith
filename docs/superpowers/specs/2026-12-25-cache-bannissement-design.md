# Bannissement des essais de mot de passe sur le cache

Date : 2026-12-25. Remplace le choix « pas de bannissement par IP pour le
cache » de `2026-12-06-cache-valkey-design.md` (§ 5.6), à la demande du
propriétaire.

## Intention

Le pooler bannit une adresse après cinq mots de passe refusés. Le cache, lui,
ne fait qu'alerter. Le propriétaire veut la même protection sur le port du
cache.

## Ce qui a changé depuis le premier choix

Valkey n'écrit toujours pas les échecs dans son journal. `ACL LOG` les garde
en mémoire (vérifié sur 9.2.1) avec le nom essayé et l'adresse du client, mais
fusionne pendant 60 s ceux d'un même nom et ne garde que la dernière adresse.
Lu **puis vidé** toutes les 2 secondes, il ne fusionne plus que sur 2 secondes,
et la dernière adresse a elle-même échoué : elle n'est jamais innocente.

## Approches

| Approche | Pour | Contre |
|---|---|---|
| **A. Le collecteur lit `ACL LOG`, écrit une ligne au journal, fail2ban bannit (choisie)** | même outil, mêmes réglages et mêmes commandes que le pooler | un relevé toutes les 2 s |
| B. Basalith bannit lui-même par nftables | pas de fail2ban | deuxième mécanisme de bannissement à maintenir ; il faudrait root |
| C. Limiter les connexions par IP seulement | simple | ne bannit personne ; absent avec UFW |

## Conception

- **Relevé.** Le gardien du cache (`internal/status/watchdog.go`, toutes les
  2 s, compte `basalith-admin`) lit et vide `ACL LOG` d'un seul tenant
  (`MULTI`/`EXEC`). Seules les entrées `reason=auth` comptent, et chacune vaut
  **un** échec, quel que soit son compteur : les autres essais fusionnés
  peuvent venir d'une autre adresse.
- **Journal ancien.** À chaque nouvelle connexion du gardien (première mise en
  service, redémarrage du collecteur à chaque mise à jour), `ACL LOG` est vidé
  sans rien transmettre : il contient des échecs vieux de plusieurs jours,
  fusionnés sur 60 s.
- **Qui est banni.** Un échec sur un nom qui n'est pas un accès : `default`
  (donc `AUTH <mot de passe>` sans nom), `basalith-admin`, tout nom inconnu.
- **Qui ne l'est pas** (proposé, accepté par le propriétaire avec l'approche) :
  un mauvais mot de passe sur un accès **existant**. C'est presque toujours une
  application restée sur un ancien mot de passe ; la bannir couperait une
  adresse de Vercel partagée avec d'autres. L'alerte `cache-auth` la signale,
  comme aujourd'hui.
- **Accès disparus** (choix du rédacteur) : un nom vu parmi les accès dans les
  30 derniers jours compte comme existant, pour la même raison. Le collecteur
  note les noms présents à chaque passage, à part de `cache_accesses`, qui est
  élaguée. Une suppression, `module disable cache` ou un fichier d'accès perdu
  sont ainsi couverts de la même façon.
- **Accès supprimés avant la mise à jour** (choix du rédacteur, après
  relecture) : Basalith ne les connaît pas. Pendant les 30 premiers jours sur
  un serveur déjà en service, un nom inconnu qui pourrait être celui d'un accès
  ne compte donc pas ; `default`, `basalith*` et les noms impossibles comptent
  dès le départ.
- **Doute = pas de bannissement.** La liste des accès est lue au moment de
  l'échec. Si elle ou celle des noms récents est illisible (Postgres
  arrêté…), rien n'est transmis à fail2ban pour ce relevé.
- **Ligne de journal.** Texte fixe, avec l'adresse pour seule partie variable,
  validée comme adresse IP. Le nom essayé, choisi par le client, n'y figure
  jamais : il pourrait fabriquer une fausse ligne. Le socket local et la boucle
  locale sont ignorés. Cinq lignes au plus par adresse et par relevé.
- **Prison `basalith-valkey`.** Port du cache seulement ; mêmes réglages que le
  pooler : 5 échecs en 10 minutes, 1 h, doublée à chaque récidive, 1 semaine au
  plus. Elle lit le journal de `basalith-collector.service`.
- **Changement de port** (choix du rédacteur, après relecture) : fail2ban garde
  l'ancien port tant que la prison n'est pas relancée. L'installateur la relance
  donc, bannissements conservés ; le pooler avait le même défaut.
- **Portée.** Un bannissement ferme le port du cache, pas celui du pooler : la
  même adresse garde l'accès à Postgres.
- **Quand.** Seulement si les modules `cache` **et** `protection` sont actifs.
  Activer ou couper l'un des deux ajoute ou retire la prison.
  `uninstall` retire ses fichiers.
- **Visible.** `doctor` et l'inventaire vérifient la prison comme celle du
  pooler. Les textes du module, de l'alerte, du guide Valkey et du CHANGELOG
  disent la nouvelle règle, exceptions comprises.

## Limites acceptées

- Deux adresses qui échouent sur le même nom dans les mêmes 2 secondes : seule
  la dernière est comptée. Une rafale sur un seul nom compte donc un échec par
  relevé : le bannissement tombe en une dizaine de secondes.
- Une application configurée **sans** nom d'utilisateur se présente comme
  `default` et sera bannie. Le guide le dit ; les URL données par la console
  portent toujours le nom.
- fail2ban ne freine pas une inondation de connexions. Avec UFW, la limite par
  adresse reste absente : hors champ.

## Preuves attendues

- Test d'intégration avec un vrai Valkey : cinq échecs sur `default`, dans cinq
  relevés, donnent cinq lignes lues par le filtre ; dix échecs sur un accès
  existant, ou disparu depuis peu, n'en donnent aucune.
- Des échecs antérieurs au démarrage du collecteur ne donnent aucune ligne.
- Test du filtre avec la vraie commande `fail2ban-regex`, et un nom essayé
  piégé (retour à la ligne, fausse ligne) qui ne produit rien.
- Les échecs restent comptés par `acl_access_denied_auth` : l'alerte et la page
  Cache donnent les mêmes chiffres qu'avant.
- Sur un serveur : cinq essais font bannir l'adresse sur le port du cache, qui
  garde l'accès au pooler.

## Laissé au constructeur

Forme exacte de la ligne, stockage des noms récents, découpage du code.
