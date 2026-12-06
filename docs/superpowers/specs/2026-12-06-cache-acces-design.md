# Rubrique Cache : des accès Valkey indépendants des bases

Date : 2026-12-06. Remplace le modèle « un utilisateur Valkey par base Postgres »
de `2026-12-06-cache-valkey-design.md` (fusionné dans `main`, non poussé,
déployé sur le VPS de test). Tout le reste de cette conception (conteneur
partagé, TLS, règle ACL, pare-feu, chien de garde Lua, alertes, installation,
désinstallation) reste valable et n'est pas répété ici.

Maquette validée par le propriétaire : une copie jetable de la démo de la
console, page `/cache` (fichier `web/src/pages/cache/CachePage.tsx` du worktree
`.worktrees/cache-proto`, jamais commité). Elle sert de référence visuelle et de
point de départ du code de la page.

## Intention

Le propriétaire veut gérer le cache Valkey comme une ressource à part entière :
une rubrique **Cache** dans la console, où il crée des accès pour ses
applications Vercel, sans passer par une base Postgres. Dans la version
actuelle, le cache est caché dans les réglages de chaque base, et le
propriétaire ne l'a pas trouvé (« je ne vois rien dans le panel
d'administration »).

Usage : du cache et du rate limiting depuis des applications Next.js sur
Vercel.

## Objectifs

- Une entrée **Cache** dans le menu principal de la console, juste sous Home,
  avec le nombre d'accès.
- Un **accès** = un utilisateur Valkey avec son nom, son mot de passe et ses
  propres clés. Une application Vercel a un accès **par environnement**
  (`shop-production`, `shop-preview`, `shop-dev`), chacun avec ses clés à part
  (choix du propriétaire).
- Sur la page Cache : l'état de Valkey, la liste des accès, la création, le
  nouveau mot de passe, la suppression et les informations de connexion.
- Les mêmes opérations en ligne de commande et par l'API.

## Non-objectifs

- Regrouper les accès par application : la liste est à plat, triée par nom ;
  la convention `app-environnement` suffit.
- Renommer ou mettre en pause un accès.
- Limiter la mémoire par accès : Valkey ne sait pas le faire ; la mémoire reste
  partagée.
- Compter les clés ou la mémoire d'un accès : il faudrait parcourir tout le
  cache.
- Changer quoi que ce soit au conteneur, au TLS, au pare-feu, au chien de garde
  Lua, aux alertes ou au relevé des mesures.

## Anti-objectifs

- Un accès qui pourrait lire ou écrire les clés d'un autre.
- Un mot de passe qui réapparaît après sa création (Basalith ne garde que son
  empreinte SHA-256, dans le fichier ACL de Valkey).
- Deux listes d'accès à réconcilier.
- Un trafic de fond : la page n'interroge pas Valkey en boucle.

## Approches étudiées

1. **Valkey fait foi, la date de création dans la base interne de Basalith
   (retenue par le propriétaire).** La liste vient des utilisateurs ACL de
   Valkey ; une petite table de la base `basalith` ajoute la date de création.
   Un accès sans date (créé à la main, ou dont l'écriture de la date a échoué)
   s'affiche avec « — ». Aucune migration : les utilisateurs déjà présents
   apparaissent comme des accès.
2. **Valkey seul, sans date.** Plus simple, mais perd la colonne « Created »,
   utile pour faire le ménage.
3. **La base Basalith fait foi, Valkey recopié depuis elle.** Permettrait plus
   de métadonnées, mais demande une réconciliation après chaque panne ou
   restauration : trop de travail pour le besoin.

## Conception

### Le modèle

- Un accès est un utilisateur ACL de Valkey. Son nom est son identifiant, et
  le préfixe de ses clés est `<nom>:`.
- La règle ACL est celle d'aujourd'hui (`cache.ProjectRule`, à renommer
  `AccessRule`), sans changement : `~<nom>:*`, refus de `KEYS`, `SCAN`,
  `FLUSH*`, `INFO`, pub/sub, `CLIENT TRACKING`, `SCRIPT SHOW`, etc.
- Les bases Postgres et les accès cache n'ont plus aucun lien : créer,
  supprimer ou restaurer une base ne touche jamais Valkey.

### Les noms

- Format : 1 à 48 caractères, lettres minuscules, chiffres, `-` et `_`,
  commençant par une lettre (`^[a-z][a-z0-9_-]{0,47}$`).
- Réservés : `default` et tout nom commençant par `basalith` (comme
  aujourd'hui).
- Pourquoi l'isolation tient : un nom ne contient ni `:` ni caractère de motif
  (`* ? [ ] \`), donc les motifs `a:*` et `b:*` de deux accès différents ne se
  recouvrent jamais (`shop:*` ne couvre pas `shop-dev:x`). Le constructeur
  ajoute un test qui le prouve sur un vrai Valkey (`shop` ne lit pas
  `shop-dev:x`, et l'inverse).

### Le stockage de la date

- Nouvelle table dans `internal/store/schema.sql` :
  `cache_accesses (name text PRIMARY KEY, created_at timestamptz NOT NULL DEFAULT now())`.
- Création : la ligne est écrite **après** la réussite côté Valkey. Si
  l'écriture échoue, l'accès fonctionne quand même ; la date s'affichera « — »
  et l'erreur est journalisée (une ligne).
- Suppression : la ligne est supprimée après la réussite côté Valkey.
- Liste : utilisateurs ACL (sans `default` ni `basalith-admin`), joints à la
  table par le nom. Une ligne de la table sans utilisateur Valkey est ignorée
  et supprimée au passage (sinon un utilisateur recréé à la main sous ce nom
  hériterait d'une date fausse).

### Le moteur (`internal/engine`)

`internal/engine/cache.go` est réécrit autour des accès :

- `CacheAccesses(ctx) ([]CacheAccess, error)` : nom, clients connectés,
  date de création (ou zéro). Les clients se comptent avec un seul
  `CLIENT LIST` par appel (champ `user=`), jamais un appel par accès.
- `CreateCacheAccess(ctx, name) (CacheCredentials, error)` :
  1. valide le nom ; refuse un nom déjà présent dans Valkey, y compris un
     accès en cours de suppression (`ErrCacheExists`, 409, avec « supprimez-le
     d'abord » dans ce cas) ;
  2. crée l'utilisateur et fait `ACL SAVE` ;
  3. écrit la date dans la table.
  La création ne parcourt jamais les clés : grâce à l'ordre de la suppression
  ci-dessous, aucune clé `<nom>:*` ne peut rester sans son utilisateur.
- `ResetCacheAccessPassword(ctx, name)` : nouveau mot de passe, `ACL SAVE`,
  coupe les clients de l'accès (comme aujourd'hui).
- `DeleteCacheAccess(ctx, name)` (choix du rédacteur, pour qu'une suppression
  interrompue se reprenne toujours depuis la liste) :
  1. désactive l'utilisateur (`ACL SETUSER <nom> off resetpass`), `ACL SAVE`,
     coupe ses clients : plus personne ne peut se connecter avec cet accès ;
  2. efface les clés `<nom>:*` (`SCAN MATCH` + `UNLINK`), dans le délai d'un
     appel ;
  3. seulement ensuite `ACL DELUSER` et `ACL SAVE`, puis supprime la ligne de
     la table.
  Si l'étape 2 ou 3 n'aboutit pas, l'accès reste dans la liste, désactivé,
  marqué « Deletion not finished » (pastille), avec Delete comme seule action ;
  relancer Delete reprend à l'étape 1. L'API répond alors une erreur qui le
  dit (503 si Valkey ne répond plus, 504 si le délai est dépassé), jamais un
  succès partiel.
- Un utilisateur désactivé (`off`) est reconnu comme une suppression
  interrompue : Basalith ne désactive un accès que pour le supprimer.
- Valkey injoignable : chaque opération échoue franchement (503, « Valkey ne
  répond pas »). Il n'y a plus de suppression différée : une suppression
  d'accès est demandée par l'utilisateur, qui la relance depuis la liste.
- Verrou (choix du rédacteur) : les opérations qui changent un accès (create,
  password, delete) passent par un verrou de fichier (`flock`) commun à la
  console (utilisateur `basalith`) et à la ligne de commande (root), placé
  sous `/var/lib/basalith` et accessible au groupe `basalith`. Pas le verrou
  Postgres des bases : le cache doit rester gérable quand Postgres est
  arrêté. Sans verrou, deux créations simultanées du même nom passeraient
  toutes les deux le test d'existence, et la seconde changerait le mot de
  passe déjà montré à la première.
- Utilisateurs Valkey non standard (créés à la main, règle différente de
  `AccessRule`, ou nom hors du nouveau format) — choix du rédacteur : ils
  apparaissent dans la liste avec une pastille « Custom rules », sans
  « keys <nom>:* » (on ne sait pas ce qu'ils peuvent lire), et Delete comme
  seule action ; « New password » est refusé (409 `cache_access_custom`), car
  la règle standard commence par `reset` et remplacerait leurs droits. La
  règle d'un utilisateur se compare à `AccessRule` à partir d'`ACL GETUSER`
  (clés, catégories, commandes). `default` et `basalith-admin` restent
  toujours cachés.
- Les avertissements de changement partiel (`ErrCacheUserSet` : mot de passe
  posé mais `ACL SAVE` ou la coupure des clients en échec) sont gardés : les
  identifiants sont rendus avec l'avertissement.
- Ce qui disparaît : `CreateOptions.Cache`, `AddCache`, `RemoveCache`,
  `ResetCachePassword` par base, `createCache`, `deleteCache` à la suppression
  d'une base, les marqueurs `cache-pending-delete` et leur relance,
  `cacheFlags` dans la liste des bases, `Project.Cache`/`CacheUnknown`.
- Ce qui reste : `CacheAdmin`, la connexion paresseuse (`internal/cache/lazy.go`),
  le journal des pannes, `cacheCall` et le nettoyage des mots de passe dans
  les erreurs, `ValidateCacheName` (adapté au nouveau format).

### L'API (`internal/api`)

| Méthode | Chemin | Rôle |
|---|---|---|
| GET | `/api/v1/cache` | module actif ou non, hôte, port, mode du certificat (domaine ou auto-signé, et `ca` en mode auto-signé), dernier relevé de Valkey (mémoire, limite, clients, clés évincées, connexions refusées sur 10 min, démarrage de Valkey), liste des accès |
| POST | `/api/v1/cache/accesses` | `{ "name" }` → identifiants (mot de passe en clair, une seule fois) ; 409 si l'accès existe, 422 nom réservé, 400 nom invalide |
| POST | `/api/v1/cache/accesses/{name}/password` | nouveau mot de passe → identifiants |
| DELETE | `/api/v1/cache/accesses/{name}` | `{ "confirm": "<nom>" }` → 204 ; 404 si le nom n'existe pas dans Valkey ; 503/504 si la suppression s'arrête en route (l'accès reste, désactivé) |

- Module coupé : `GET` répond `{ "enabled": false }` ; les autres routes 409
  `cache_off` (comme aujourd'hui).
- Les routes `/api/v1/projects/{name}/cache…` sont supprimées, ainsi que le
  champ `cache` des réponses de bases.
- `GET /api/v1/server` garde son champ `cache` (utilisé par la page Domaine
  pour son avertissement).
- Les identifiants : `REDIS_URL` (`rediss://<nom>:<mot de passe>@<hôte>:6380`),
  `REDIS_KEY_PREFIX` (`<nom>:`), et `REDIS_CA` en mode auto-signé.

### La ligne de commande (`internal/cli`)

```
sudo basalith cache list
sudo basalith cache create <nom>
sudo basalith cache password <nom>
sudo basalith cache delete <nom> [--confirm <nom>]
```

- `create` et `password` affichent `REDIS_URL=` et `REDIS_KEY_PREFIX=` sur la
  sortie standard, le rappel « mot de passe montré une seule fois » sur la
  sortie d'erreur, et, sans domaine, la consigne `REDIS_CA` (le correctif déjà
  écrit sur la branche `fix/cache-checklist`, commit 79a9e11, est à reprendre
  ici).
- `list` : nom, clients, date de création.
- Supprimés : `project create --cache`, `project cache add|remove|reset-password`
  et la colonne CACHE de `project list`.

### La console (`web/`)

D'après la maquette validée :

- **Menu** : entrée « Cache » (icône `DatabaseZap`) juste sous Home, avec le
  nombre d'accès. Le nombre est lu une fois au chargement de la coque et mis à
  jour après chaque action sur la page Cache, sans interrogation régulière.
  Module coupé : l'entrée reste, sans nombre.
- **Page `/cache`** :
  - en-tête « Cache », sous-titre (version de Valkey, `hôte:6380`, TLS), bouton
    principal « New access » ;
  - carte « Valkey » : mémoire sur la limite (barre), clients connectés, clés
    évincées depuis le démarrage, connexions refusées sur 10 minutes ;
  - tableau « Accesses » : nom et `keys <nom>:*`, clients connectés (point vert
    et nombre, ou « none »), date de création ; par ligne, un bouton
    « Connect » et un menu ⋯ (Connect, New password, Delete) ; un accès dont
    la suppression s'est arrêtée porte la pastille « Deletion not finished »
    et n'offre que Delete ; un utilisateur non standard porte « Custom rules »
    et n'offre que Delete ;
  - phrase sous le tableau : isolation par préfixe et mémoire partagée.
  - lue à l'ouverture et après chaque action, jamais en boucle.
- **New access** : panneau latéral avec le champ Name, l'aperçu du préfixe,
  les erreurs au fil de la frappe (format, réservé, déjà pris).
- **Identifiants montrés une fois** (après création ou nouveau mot de passe) :
  panneau large, qu'un clic à côté ne ferme pas, avec le bloc de connexion
  existant (`CacheSection` de `connect/parts.tsx` : `REDIS_URL`, `REDIS_CA` en
  mode auto-signé, préfixe, code ioredis et rate-limiter-flexible) et le bouton
  « I've copied it ».
- **Connect** : même bloc, mot de passe remplacé par `PASSWORD`, avec un lien
  vers « nouveau mot de passe ».
- **New password** : confirmation (les applications sur l'ancien mot de passe
  sont coupées), puis les identifiants montrés une fois.
- **Delete** : confirmation en retapant le nom (`TypedNameConfirm`).
- **Module coupé** : la page explique et donne `sudo basalith module enable cache`.
  **Aucun accès** : état vide avec « New access ».
- Retirés : la case « Add a Valkey cache » de New database, le bloc Cache des
  réglages d'une base (`CacheSettings.tsx`), la section cache du panneau
  Connect d'une base, l'icône de cache des cartes de base, la carte Valkey de
  Server → Services (elle passe sur la page Cache).
- La page Domaine garde son avertissement, avec « copy the new REDIS_URL from
  the Cache page ».

### La démo (`web/src/demo`)

Les routes cache de la démo suivent la nouvelle API (quatre accès d'exemple,
comme la maquette). Celles par base sont retirées.

### Documentation

Le guide « Add a Valkey cache », les entrées de dépannage, le README, le
CHANGELOG (entrée « Valkey cache » sous Unreleased) et la liste de vérification
de `docs/verify-modules.md` sont réécrits pour les accès. L'item 21 de la
liste devient : remplir le cache **et continuer d'écrire** pendant 30 minutes
(l'alerte exige des évictions continues).

### Les défauts relevés sur le VPS, repris ici

- Après `install --without cache`, le message ne doit plus demander de
  « remettre » `BASALITH_MODULE_CACHE="on"` quand la configuration n'a pas
  changé.
- `cert renew` dit aussi que Valkey a rechargé le certificat.
- `module disable cache` supprime aussi `/etc/basalith/valkey/valkey.conf`, le
  socket orphelin et `BASALITH_VALKEY_ADMIN_PASSWORD` de `basalith.conf`.
- Le client Go de Valkey (`valkey-go`) n'envoie plus son PING de maintien
  (une fois par seconde par connexion) : `Dialer.KeepAlive` négatif dans
  `internal/cache/admin.go`. Le chien de garde garde son propre PING toutes
  les 2 s.

## Migration

- Rien n'est publié. Sur le VPS de test, il ne reste aucun utilisateur de
  cache (les deux bases d'essai ont été supprimées).
- Un serveur où des utilisateurs existent déjà les verra apparaître comme des
  accès, sans date.
- Le dossier `/var/lib/basalith/cache-pending-delete` n'est plus créé ;
  l'installation et la désinstallation le suppriment s'il existe.

## Laissé au constructeur

- Le découpage du moteur, des types Go et TypeScript, et des tests.
- L'ordre exact des appels Valkey, tant qu'il respecte les étapes ci-dessus.
- Les textes exacts de la console et de la ligne de commande, dans le ton de
  l'existant, en anglais.
- Les noms des tests et des fichiers.
