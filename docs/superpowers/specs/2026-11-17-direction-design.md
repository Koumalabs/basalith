# Direction de design « basalte et olivine », et première étape : la cloche

Maquette approuvée le 2026-11-17 : `docs/design/maquettes/direction-v2.html`
(ouvrir dans un navigateur ; le bouton en haut à droite bascule entre
l'identité actuelle et l'identité proposée).

## Pourquoi

La console fonctionne mais se lit mal et ressemble à un tableau de bord
générique : trois bandeaux d'environ 190 px en tête de chaque page, des
étiquettes en capitales espacées partout, des pages vides sous le premier
tiers, des en-têtes qui répètent la version de Postgres, des cartes toutes
pareilles, et une identité (gris neutre, vert émeraude, police du système)
qui fait penser à Supabase. Le but : une console qui se lit d'un coup d'œil
et qui ne ressemble qu'à Basalith.

## Les étapes, dans cet ordre

Chaque étape se livre seule, sur sa propre branche, avec sa propre spec
détaillée quand elle n'est pas couverte ici.

1. **La cloche** (détaillée ci-dessous). Les bandeaux partent dans un centre
   de notifications ; toutes les pages gagnent la place des bandeaux.
2. **L'identité.** Jetons de `web/src/index.css` : fonds basalte (#15171a,
   #1b1e22, #22262b, #2b3036), olivine #a3c27a (sain, bouton principal,
   action #3a5424), soufre #e0b64a (attention), lave #e5604f (alerte).
   Instrument Sans pour l'interface, JetBrains Mono pour le SQL, les noms
   de bases et les commandes, polices servies par Basalith (la CSP interdit
   les polices externes). Étiquettes en minuscules dans la police du texte
   au lieu des capitales espacées.
3. **Les deux accueils.** Accueil : phrase d'état du serveur écrite en
   grand, quatre mesures avec courbe, une carte par base (état, raison,
   courbe 24 h, taille, connexions, sauvegarde, raccourcis), bascule
   Cartes / Liste. Accueil d'une base : les quatre cases gardées, trois
   raccourcis, courbes avec heures, requêtes lentes et erreurs chiffrées,
   ligne de services en bas.
4. **La structure.** Groupe Structure dans la barre de la base : Schéma
   (plan des tables et relations), Index (taille, lectures, constats :
   jamais lu, en double, clé étrangère sans index), puis Fonctions,
   Déclencheurs, Types, Extensions. Lecture seule ; toute correction passe
   par l'éditeur SQL avec la requête écrite. Pool de connexions : trajet en
   trois étapes et budget du serveur d'abord en lecture seule, réglages
   modifiables ensuite.
5. **L'éditeur SQL** en poste de travail : schéma à gauche, onglets,
   autocomplétion par le schéma, résultats dans un volet redimensionnable,
   barre d'état. Il aura sa propre maquette détaillée avant d'être codé.

## Règles valables pour toutes les étapes

- Aucun emoji ni pictogramme Unicode : icônes lucide uniquement (⌘ et ↵
  permis comme notation de touches).
- Aucun trait latéral ni bord coloré pour marquer un élément actif ;
  l'état se lit au fond et au texte.
- Pas d'attribut `style=` dans le JSX (CSP) ; les gardes de `web/src/ui`
  (`guards.test.ts`, `source.test.ts`) restent vertes.
- Pas de tiret cadratin dans les textes.
- Aucune adresse réelle de serveur dans le dépôt : `vps-prod.exemple.fr`
  dans les exemples.

## Étape 1 : la cloche

### Ce qui change

Les deux bandeaux affichés au-dessus de chaque page (`BackupsOffBanner` dans
`web/src/layout/Shell.tsx`, `UpdateBanner` dans
`web/src/layout/UpdateBanner.tsx`) disparaissent. À leur place :

1. **Un bouton cloche** dans la barre du haut, entre la recherche et le
   menu Compte. Une pastille ambre porte le nombre d'avis **à traiter**.
   Sans avis à traiter, pas de pastille.
2. **Un panneau de notifications** qui s'ouvre sous la cloche (380 px de
   large, moins sur petit écran). Un avis par ligne : une tuile d'icône,
   un titre, son explication, sa commande avec un bouton de copie quand il
   en a une, et un lien vers la page qui en dit plus. Sans aucun avis : une
   ligne « Rien à signaler. ».
3. **Une ligne de sécurité**, sous la barre du haut, une seule et fine,
   seulement quand une mise à jour de sécurité de Basalith reste à
   installer. Elle peut être masquée ; masquée, elle revient le lendemain
   (jour du navigateur) tant que la mise à jour n'est pas installée.

### Les avis

Ils viennent des mêmes lectures qu'aujourd'hui, une fois à l'ouverture de
la console : `/api/v1/server` (sauvegardes désactivées) et
`/api/v1/server/mises-a-jour` (règles de `web/src/updates.ts`, inchangées).

| Avis | Source | À traiter | Icône | Lien |
|---|---|---|---|---|
| Mise à jour de sécurité | `securityLine` | oui | ShieldAlert | Mises à jour |
| Redémarrage en attente | `bannerWarnings`, clé `redemarrage` | oui | RotateCcw | Mises à jour |
| Correctifs Ubuntu bloqués | `bannerWarnings`, clé `ubuntu` | oui | PackageX | Mises à jour |
| Sauvegardes désactivées | `backupsEnabled === false` | oui | ArchiveX | Modules |
| Mise à jour installée (7 jours) | `bannerInfo` | non | CircleCheck | Mises à jour |

Les avis à traiter ont une tuile ambre (fond `warn-soft`, icône `warn`) et
viennent en premier, dans l'ordre du tableau. L'avis « installée » a une
tuile neutre, un titre en gris, n'est pas compté, et garde son bouton
« Masquer » (même clé de stockage par version qu'aujourd'hui,
`basalith.maj.info.<version>`).

Pas de « Tout marquer comme lu » (écart volontaire avec la maquette) : un
avis à traiter reste tant que sa cause existe, le compteur dit vrai.

Texte de l'avis « sauvegardes désactivées » : titre « Sauvegardes
désactivées », explication « Basalith ne sauvegarde pas tes bases.
Réactive-les : », commande `sudo basalith module enable backups`.

### Ligne de sécurité

Fond `warn-soft`, texte `warn`, hauteur d'environ 34 px, icône ShieldAlert,
le titre de l'avis de sécurité, un lien « Voir comment l'installer » vers
`/serveur/mises-a-jour`, un bouton icône « Masquer jusqu'à demain ».
Stockage : `basalith.maj.securite.masquee` = date du jour `AAAA-MM-JJ` ;
masquée si la valeur vaut la date du jour. Stockage indisponible : la
fermeture vaut pour la page ouverte. `role="status"`.

### Accessibilité et comportement

- Le bouton : `aria-label` « Notifications » suivi de « , N à traiter »
  quand N > 0 ; `aria-haspopup="dialog"`, `aria-expanded`.
- Le panneau : `role="dialog"`, `aria-label="Notifications"`. Il se ferme
  par Échap (le focus revient sur la cloche), par un clic hors du panneau,
  et en suivant un lien.
- Lecture impossible (erreur réseau) : la cloche reste, sans pastille, et
  le panneau dit « Rien à signaler. ». Comme aujourd'hui, une forme de
  réponse inattendue n'affiche rien.
- L'explorateur des tables (`/projets/:name/tables`) n'a plus de bloc de
  bandeaux en tête.

### Au passage

`web/src/connect/Code.tsx` affiche « Copié ✓ » : la coche devient l'icône
lucide Check, le texte « Copié ».

### Hors étape

L'identité, la pastille d'état du serveur dans le fil d'Ariane et l'avatar
de la maquette viennent avec les étapes suivantes.

### Tests

- Le compteur et l'ordre des avis selon chaque combinaison de sources.
- L'avis « installée » non compté, masquable, et resté masqué au
  rechargement.
- La ligne de sécurité : affichée, masquée, revenue le lendemain,
  stockage indisponible.
- Fermeture par Échap avec retour du focus, par clic dehors.
- Plus aucun bandeau dans `main` (tests du Shell mis à jour).
- Gardes de `web/src/ui` vertes.

## Étape 2 : l'identité

### Couleurs (`web/src/index.css`, bloc `@theme`)

Les noms des jetons ne changent pas : seules leurs valeurs changent, et
toute la console suit.

| Jeton | Avant | Après |
|---|---|---|
| bg-alt | #161616 | #111316 |
| bg | #1a1a1a | #15171a |
| surface | #1f1f1f | #1b1e22 |
| surface-2 | #262626 | #22262b |
| surface-3 | #2e2e2e | #2b3036 |
| overlay | #212121 | #1e2125 |
| line | #262626 | #252a2f |
| line-2 | #313131 | #30363c |
| line-3 | #424242 | #414950 |
| t1 | #ededed | #e8eaec |
| t2 | #b4b4b4 | #a9b0b7 |
| t3 | #8f8f8f | #8a929a |
| t4 | #5e5e5e | #555c63 |
| brand | #3ecf8e | #a3c27a |
| brand-solid | #006239 | #3a5424 |
| brand-solid-h | #00744a | #44622b |
| brand-solid-press | #00552f | #314720 |
| brand-edge | #1a9a63 | #5f7f3c |
| brand-soft | rgba(62,207,142,.1) | rgba(163,194,122,.11) |
| brand-line | rgba(62,207,142,.35) | rgba(163,194,122,.34) |
| warn | #f5a524 | #e0b64a |
| warn-soft | rgba(245,165,36,.1) | rgba(224,182,74,.11) |
| warn-line | rgba(245,165,36,.35) | rgba(224,182,74,.34) |
| err | #e5484d | #e5604f |
| err-text | #ff8a8d | #f29385 |
| err-solid | #b8262b | #b23a2c |
| err-solid-h | #cc3036 | #c4452f |
| err-soft | rgba(229,72,77,.1) | rgba(229,96,79,.11) |
| err-line | rgba(229,72,77,.35) | rgba(229,96,79,.34) |

Le vert des chaînes dans la coloration de Connect (`--syn-str`, #3ecf8e)
passe à l'olivine #a3c27a : c'était le dernier vert émeraude. Les autres
couleurs de coloration syntaxique ne changent pas.

Contrastes exigés (tests) : t3 sur bg-alt au moins 4,5 ; texte blanc sur
brand-solid et sur err-solid au moins 4,5 ; surfaces et bords toujours
ordonnés du plus sombre au plus clair.

### Polices

- Interface : Instrument Sans (variable), paquet
  `@fontsource-variable/instrument-sans`.
- Code, noms de bases, commandes : JetBrains Mono (variable), paquet
  `@fontsource-variable/jetbrains-mono`.
- Importées dans `web/src/main.tsx` ; Vite place les fichiers woff2 dans
  la console embarquée, servis par Basalith (la CSP `default-src 'self'`
  les autorise, rien n'est chargé ailleurs).
- `--font-sans: "Instrument Sans Variable", -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif`
- `--font-mono: "JetBrains Mono Variable", ui-monospace, "SF Mono", Menlo, monospace`

### Étiquettes

Plus aucune capitale espacée : les 11 endroits qui combinent
`uppercase`, `tracking-[.12em]` ou `tracking-[.08em]` et une petite police
à chasse fixe passent en minuscules (le texte tel qu'écrit), sans
espacement, dans la police du texte, à 12 px (11 px pour le Badge) et dans
leur couleur actuelle. Composants : `Label`, `Badge`, `Th` (Data),
l'étiquette de `Surface`, les titres de groupe de `Menu`, les indices de
la palette, le kicker de `StateFact`, l'en-tête triable de `QueryList`,
l'étiquette de `DataGrid`, les titres de `Structure`, « Action
destructive » de l'éditeur SQL. Une garde empêche le retour de la classe
`uppercase` dans `web/src` (hors tests).

### Hors étape

Le TUI de l'installateur (`internal/tui/styles.go`) garde ses couleurs.

## Étape 3 : les deux accueils

La maquette fait foi pour la mise en page : chapitres « L'accueil dit
l'état du serveur en une phrase » et « L'accueil d'une base garde ce que tu
aimes, et va plus loin » de `docs/design/maquettes/direction-v2.html`
(identité proposée). Cette section fixe ce que la maquette ne dit pas.

### Barre du haut et barres latérales (toutes les pages)

- Fil d'Ariane : une pastille de couleur devant le nom du serveur, au
  niveau de l'état du serveur (`ok` olivine, `attention` soufre, `alerte`
  lave), lue sur la même source que l'accueil ; nom accessible « État du
  serveur : <niveau> ». Pas de pastille tant que l'état est inconnu.
- Le bouton de recherche dit « Rechercher ou agir ».
- Le bouton « Compte » devient un rond aux initiales de l'adresse de
  session (deux lettres au plus, prises avant le @ : « a.b@… » donne
  « AB », « jane@… » donne « J ») ; nom accessible « Compte, <adresse> ».
  Le menu ne change pas.
- Hors d'une base, la barre latérale met les pages du serveur en premier :
  Projets, Santé du serveur, Modules, Services, Mises à jour, Alertes,
  Configuration ; puis un groupe titré « Bases » avec la liste des bases et
  « Nouvelle base ». « Mises à jour » porte une pastille du nombre d'avis à
  traiter de la cloche quand il est non nul.
- Dans une base : les titres de groupe s'affichent en petit (`Label`, dans
  la police du texte), « Configurer » devient « Accès ». L'entrée Santé
  porte, quand la base n'est pas saine, un mot court de son état (celui de
  sa cause : « lente », « erreurs », « pleine »… repris des causes de
  `rank.ts`), dans la couleur de son niveau. L'entrée Comptes porte le
  nombre de comptes quand il est connu. Le dernier groupe ne garde que
  « Tous les projets ».
- Barre repliée ou écran étroit : pastilles et mots disparaissent, l'état
  reste dans le nom accessible.

### Accueil (`/`)

- En-tête : « Projets », dessous une ligne « N bases, <taille totale> en
  tout, sauvegardées chaque nuit à HH:MM » (sans la fin si les sauvegardes
  sont désactivées : « …, sauvegardes désactivées »), bouton Nouvelle base.
  La version de Postgres quitte l'en-tête.
- La phrase d'état, en grand (20 px), à gauche : écrite d'après le niveau
  du serveur et la base la plus mal en point (`watchList`), qu'elle nomme ;
  un lien « Voir la santé de <base> » quand une base est en cause, « Voir le
  serveur » quand le serveur seul l'est. Tout va bien : « Tout va bien : N
  bases, aucune ne demande d'attention. ».
- À droite, quatre mesures du serveur : Processeur, Mémoire, Disque,
  Connexions (n / max), chacune avec sa courbe, depuis la lecture déjà
  faite par la page Santé du serveur (aucune lecture nouvelle par seconde ;
  la même cadence de rafraîchissement que l'accueil aujourd'hui).
- Section « Bases » : sous-titre « la plus mal en point d'abord », champ
  « Chercher une base », bascule « Cartes » / « Liste » (choix retenu dans
  `localStorage`, clé `basalith.accueil.vue`, Cartes par défaut). Liste =
  le tableau actuel, inchangé. Le bloc « À regarder » disparaît : la phrase
  et l'ordre des cartes le remplacent.
- Une carte par base, triée la plus mal en point d'abord : nom (police à
  chasse fixe) et pastille d'état, la raison en une phrase (« Rien à
  signaler. » quand saine), la courbe des requêtes par seconde sur 24 h
  (venue de `useActivity`, une lecture pour toutes les bases), puis Taille,
  Connexions (n / max), Sauvegarde (« il y a 9 h », en soufre si
  ancienne). Pied : liens Tables, SQL, Connect (Connect ouvre le panneau).
  Toute la carte n'est pas un lien : le nom l'est, vers l'accueil de la
  base.
- Une dernière carte « Nouvelle base » : « Une base, son rôle, son accès
  migrations et ses sauvegardes, en une minute. ».
- Grille : 2 colonnes au-dessus de 1100 px, 1 en dessous ; à 390 px rien
  ne déborde.

### Accueil d'une base (`/projets/:name`)

- Sous l'adresse, trois raccourcis : « Ouvrir les tables », « Éditeur
  SQL », « Sauvegardes ».
- Les quatre cases restent ; la case État ajoute la durée quand elle est
  connue (« depuis 2 h 19 »), et son icône suit la cause (escargot pour la
  lenteur, comme sur Santé).
- Activité : les trois courbes (Requêtes par seconde, Temps de réponse,
  Connexions), chacune avec sa valeur en grand, son repère (max, habituel,
  limite) et des heures sous la courbe. Une courbe se dessine dès deux
  mesures. Sans aucune mesure : une seule ligne discrète « Pas encore de
  mesure : les courbes apparaissent après quelques minutes d'activité. »
  remplace les trois cadres.
- Requêtes les plus lentes et Dernières erreurs : chiffres alignés à
  droite (appels, temps moyen et part du temps ; nombre et âge).
- Les quatre petites cases Postgres, Pooler, Certificat, Sauvegardes
  deviennent une ligne de services en bas de page.

### Tests

- Phrase d'état pour chaque niveau, avec et sans base en cause.
- Initiales du compte, pastille d'état du fil d'Ariane, ordre de la barre
  hors d'une base, mots d'état et nombre de comptes dans la barre d'une
  base.
- Bascule Cartes/Liste retenue, stockage indisponible sans erreur.
- Cartes triées, contenu d'une carte, liens du pied, Connect ouvre le
  panneau.
- Accueil d'une base : raccourcis, ligne « Pas encore de mesure », courbe
  dès deux mesures, ligne de services.
- Après la mise en place : comptage des requêtes par URL sur 15 s sur
  l'accueil et l'accueil d'une base (aucune boucle, aucune lecture en
  plus de celles d'aujourd'hui sans raison écrite).

## Étape 4 : la structure et le pool de connexions

La maquette fait foi pour la mise en page : chapitres « Une rubrique
Structure pour voir ce que contient la base », « Le schéma, sur un plan »,
« Les index, avec ce qu'ils coûtent et ce qu'ils rapportent » et « Le pool
de connexions, enfin visible ». Elle se livre en deux branches :
`feat/structure` puis `feat/pool`.

### Barre de la base

Groupes, dans l'ordre : (Accueil, Tables, SQL) ; « Structure » : Schéma,
Index, Fonctions, Déclencheurs, Types, Extensions ; « Surveiller » : Santé,
Sauvegardes ; « Accès » : Connexion, Pool de connexions, Comptes,
Réglages ; puis Tous les projets. Adresses :
`/projets/:name/structure/{schema,index,fonctions,declencheurs,types,extensions}`
et `/projets/:name/pool`. La palette (⌘K) les connaît.

### Lectures côté serveur (Go, `internal/explorer` et `internal/api`)

Toutes en lecture seule, par le rôle d'exploration de la base (comme
`catalog`), sur les schémas de l'utilisateur (`userSchemas`, sans les
objets d'extensions), bornées en nombre comme le catalogue, avec des tests
d'intégration sur un vrai Postgres (`internal/testenv`) :

- `GET /api/v1/projects/{name}/db/relations` : toutes les tables (schéma,
  nom, lignes estimées, taille, colonnes avec type, nullabilité, clé
  primaire, type énuméré ou non) et toutes les clés étrangères (colonnes
  source et cible, et si la source est couverte par un index).
- `GET …/db/indexes` : chaque index (schéma, table, nom, colonnes ou
  expression, méthode, unique, primaire, contrainte, taille, `idx_scan`,
  définition) et la date de remise à zéro des statistiques
  (`pg_stat_database.stats_reset`, à défaut le démarrage du serveur).
- `GET …/db/functions` : schéma, nom, arguments, résultat, langage,
  `SECURITY DEFINER` ou non, volatilité, définition (`pg_get_functiondef`).
- `GET …/db/triggers` : table, nom, moment (BEFORE/AFTER/INSTEAD OF),
  événements, pour chaque ligne ou instruction, fonction appelée, actif ou
  non, définition (`pg_get_triggerdef`). Sans les déclencheurs internes.
- `GET …/db/types` : types énumérés (valeurs dans l'ordre) et domaines,
  avec les colonnes qui les utilisent.
- `GET …/db/extensions` : extensions installées (nom, version, schéma) et
  disponibles sur le serveur (`pg_available_extensions`), avec leur
  description.

### Pages Structure (console)

Toutes bâties pareil : titre, une ligne de chiffres, ce qui mérite
attention en tête, une liste filtrable, la définition dans un volet à
droite (au clic sur une ligne), « Copier » sur chaque définition. Lecture
seule : toute action se fait par « Ouvrir dans l'éditeur SQL », qui ouvre
l'éditeur avec la requête écrite, sans l'exécuter.

- **Schéma** : un plan des tables (fiches avec colonnes et types, clé
  primaire en `pk`, type énuméré en violet `--syn-sql-type`), traits de
  clé étrangère d'une colonne à l'autre, déplacement du plan à la souris
  et au clavier, zoom. Disposer range automatiquement (couches selon les
  dépendances) ; une fiche déplacée à la main garde sa place
  (`localStorage`, par base et schéma). Un clic sur une fiche met en avant
  ses relations, estompe le reste, et ouvre le résumé : ce qu'elle vise, ce
  qui la vise (avec « sans index » le cas échéant), liens Données (la table
  dans l'explorateur), Copier en SQL. Choix du schéma, recherche d'une
  table. Une liste lisible au lecteur d'écran double le plan (tables et
  relations en texte). Au-delà de 60 tables : la liste seule, avec une
  phrase qui le dit.
- **Index** : phrase « N index, X en tout. Lectures comptées depuis le
  <date>. » ; constats calculés en tête (jamais lu depuis plus de 7 jours de
  statistiques et non unique ; en double : mêmes colonnes et même méthode
  qu'un autre index de la table, le non unique désigné ; clé étrangère sans
  index : colonnes source sans index qui les commence) ; chaque constat a
  « Voir la requête » (DROP INDEX CONCURRENTLY ou CREATE INDEX
  CONCURRENTLY) ouverte dans l'éditeur. Filtres Tous / À revoir / Uniques,
  recherche, choix du schéma, tableau Index, Table, Colonnes, Méthode,
  Taille, Lectures, Usage.
- **Fonctions** : signature, langage, sécurité (« définisseur » signalé
  en soufre), volatilité ; définition à droite.
- **Déclencheurs** : table, moment et événements, fonction (lien vers
  Fonctions), actif ou désactivé ; définition.
- **Types** : nom, genre (énuméré, domaine), valeurs, colonnes qui
  l'utilisent.
- **Extensions** : installées en tête, puis disponibles ; pour une
  disponible, « Voir la requête » (`CREATE EXTENSION …`) dans l'éditeur.
- Lecture impossible : le message de l'erreur et « Réessayer », comme les
  autres pages de l'explorateur. Aucune lecture automatique répétée : on
  lit à l'ouverture de la page et sur « Actualiser ».

### Pool de connexions (`/projets/:name/pool`)

- Lecture côté serveur `GET /api/v1/projects/{name}/pool` : mode, port,
  TLS ; réglages lus dans la configuration écrite par Basalith (taille du
  pool, réserve, délai de réserve, clients au plus) ; état en direct par la
  console d'administration de PgBouncer (`SHOW POOLS`, `SHOW CLIENTS`,
  comme `engine.Waiting`) : clients connectés, en attente, connexions du
  pool actives et au repos ; côté Postgres : connexions ouvertes,
  `max_connections`, `superuser_reserved_connections` ; budget de toutes
  les bases (pool + réserve de chaque base, accès migrations, plafonds des
  autres comptes) ; connexions ouvertes par compte de la base et leur
  plafond. Le pooler injoignable donne une réponse partielle qui le dit,
  pas une erreur de page.
- Page : en-tête « PgBouncer en mode transaction, sur le port N, en TLS »,
  le trajet en trois étapes (clients, pool de la base, Postgres) avec les
  chiffres, la barre du budget du serveur avec la marge, les réglages en
  lecture avec leur portée (cette base, tout le serveur) et ce que leur
  changement coûterait, le tableau des connexions par compte (« atteint »
  en soufre). Rafraîchie toutes les 10 s quand l'onglet est visible
  (`useVisiblePoll`).
- Réglages modifiables : hors de cette étape. Les champs de la maquette
  s'affichent en lecture, avec la commande à lancer sur le serveur quand
  elle existe ; l'écriture de la configuration et le redémarrage de
  Postgres demandent leur propre spec (sécurité, coupure).

### Tests

- Go : chaque lecture sur une base de test avec tables, clés, index (dont
  un en double et une clé sans index), fonctions, déclencheur, enum,
  domaine, extension ; bornes ; rôle sans droits.
- Console : chaque page (constats, filtres, volet de définition, « Ouvrir
  dans l'éditeur »), le plan (fiches, traits, sélection, place gardée,
  stockage indisponible), la barre de la base, le pool (trajet, budget,
  pooler injoignable).
- Comptage des requêtes par URL sur 15 s sur chaque nouvelle page.

## Étape 5 : l'éditeur SQL en poste de travail

La maquette fait foi pour la mise en page : chapitre « L'éditeur SQL
devient un vrai poste de travail » de `direction-v2.html`. Branche
`feat/editeur-sql`. Côté serveur, rien de nouveau : l'éditeur garde
`POST …/db/query` et `GET …/db/catalog`.

### Disposition

- Page pleine hauteur (sous la barre du haut et l'éventuelle ligne de
  sécurité), sans en-tête de page : trois zones, la barre de gauche
  (260 px, repliable), l'éditeur en haut à droite, le volet du bas.
- Poignée entre l'éditeur et le volet du bas : glisser à la souris, flèches
  haut et bas au clavier (`role="separator"`, `aria-orientation`,
  `aria-valuenow` en pourcentage), double-clic pour revenir à la moitié.
  Hauteur gardée (`localStorage`, `basalith.sql.partage`), bornée entre
  20 % et 80 %.
- Sous 900 px : la barre de gauche se replie derrière un bouton
  « Schéma » ; sous 720 px, éditeur et volet du bas s'empilent sans
  poignée.

### Barre de gauche

- Onglets « Schéma » et « Gardées ».
- Schéma : « Filtrer les tables », choix du schéma s'il y en a plusieurs,
  tables avec leur nombre de lignes estimé (s'il est lu par le catalogue ;
  sinon sans chiffre), dépliables en colonnes et types, clé primaire
  repérée (icône clé, couleur `pk`). Un clic sur une table ou une colonne
  insère son nom au curseur (guillemets si nécessaire, comme
  `sqlText.ts`). « Actualiser le schéma » y migre.
- Gardées : requêtes gardées par l'utilisateur (nom, texte), dans
  `localStorage` par base (`basalith.sql.gardees.<base>`) ; ouvrir dans un
  nouvel onglet, renommer, supprimer (confirmation). « Garder » dans la
  barre de l'éditeur demande un nom.

### Onglets de requêtes

- Une rangée d'onglets au-dessus de l'éditeur, « + » pour en ouvrir un
  (« Sans titre N »), fermeture par la croix ou Ctrl/⌘+W n'est pas pris
  (le navigateur) : croix seulement, et confirmation si l'onglet a du
  texte non gardé. Un point signale un onglet modifié depuis sa dernière
  exécution. Onglets, textes et onglet actif gardés par base
  (`localStorage`, `basalith.sql.onglets.<base>`), à la place du brouillon
  unique d'aujourd'hui (repris dans le premier onglet à la première
  ouverture). Au plus 20 onglets.
- La barre de l'éditeur : « en tant que <rôle> » avec son explication
  actuelle, « Garder », « Exécuter » (⌘ ↵ / Ctrl ↵, sélection seule si
  sélection, comme aujourd'hui).
- « Ouvrir dans l'éditeur SQL » depuis les autres pages (étape 4) ouvre
  un nouvel onglet avec le texte, sans exécuter.

### Autocomplétion

- Après `FROM`/`JOIN` : les tables du schéma. Après `alias.` ou
  `table.` : les colonnes de cette table seulement. Ailleurs dans une
  requête : les colonnes des tables du FROM d'abord, puis les mots-clés.
  Chaque proposition montre son type ; une ligne d'aide sous la liste
  (« commandes.cree_le, non nulle, par défaut now() » quand le catalogue
  donne ces informations, sinon « commandes.cree_le »).

### Volet du bas

- Onglets « Résultats », « Historique » (l'historique actuel, déplacé
  ici ; un clic le remet dans l'onglet courant). L'onglet « Plan » n'est
  pas dans cette étape.
- Résultats : en-têtes avec le nom et le type dessous, numéros de ligne,
  NULL en t4 italique, nombres alignés à droite ; « Copier » (tableau en
  TSV) et « CSV » (téléchargement, `csv.ts`). Plusieurs instructions :
  le résultat de la dernière qui en rend, comme aujourd'hui. Erreur : la
  ligne fautive surlignée dans l'éditeur (comme aujourd'hui) et le message
  dans le volet.
- Barre d'état sous le volet : état (« Exécutée », « Erreur », « En
  cours… »), lignes, durée, ce que la requête a changé (« lecture seule,
  rien n'a changé », « 3 lignes modifiées », « table créée »… d'après la
  commande renvoyée), position du curseur (« ligne 5, colonne 37 »),
  version de Postgres.

### Tests

- Onglets : ouverture, fermeture avec confirmation, point de
  modification, reprise après rechargement, reprise du brouillon ancien,
  stockage indisponible.
- Poignée : souris, clavier, bornes, hauteur gardée.
- Schéma à gauche : filtre, dépliage, insertion au curseur.
- Gardées : garder, renommer, supprimer, ouvrir.
- Autocomplétion : tables après FROM, colonnes après alias, colonnes du
  FROM d'abord, ligne d'aide.
- Volet : types sous les en-têtes, NULL, Copier, CSV, Historique.
- Barre d'état : chaque cas de changement, position du curseur.
- Les tests actuels de l'éditeur (exécution, sélection, erreurs, rôle,
  annulation) restent verts ou sont portés, jamais supprimés sans
  équivalent.
