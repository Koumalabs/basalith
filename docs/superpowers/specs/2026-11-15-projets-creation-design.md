# Projets, barre latérale et Nouvelle base — conception

Chantier 3 de la refonte de la console. Maquette : `docs/design/maquettes/projets-creation.html`.

## 1. Intention

Le porteur trouve que la liste des projets « manque d'intention » : mal rangée, des
chiffres qui ne servent à rien ; que la barre latérale est « mal faite » ; et que la
création d'une base n'a pas bougé depuis le début.

Interrogé, il a gardé **toutes** les données et **tous** les usages : voir si une base
va mal, ouvrir une base vite, copier une URL de connexion, voir l'état du serveur ;
taille, activité, dernière sauvegarde, connexions et tables. Le défaut n'est donc pas
ce qui est montré mais **la hiérarchie** : tout a le même poids. Ce chantier range,
il ne retire presque rien.

Pour la création, il a aimé chez Supabase : « je crée la base, je récupère l'URL, je
la mets dans mes projets ; il me propose les frameworks, les ORM ». Il veut choisir
son ORM, une vraie page plutôt qu'une fenêtre, et que ce soit plus soigné.

## 2. Objectifs, non-objectifs, anti-objectifs

Objectifs :
- Liste des projets : le serveur en une ligne, les bases en souci en tête avec la
  raison en mots, puis toutes les bases en lignes alignées, cherchables, avec un
  accès direct à la connexion.
- Barre latérale : ce qui concerne la base courante en haut, en groupes nommés ; le
  global en bas ; une seule entrée « Serveur ».
- Une page Serveur à deux onglets (Santé, Configuration) qui remplace « État du
  serveur » et « Serveur ».
- Nouvelle base : une page en trois étapes (nom, ORM, connexion) qui finit sur le
  `.env` et les premières commandes pour l'ORM choisi.

Non-objectifs (chantiers à part) :
- Options avancées à la création (extensions comme pgvector, limite de connexions,
  réglage des sauvegardes par base) : elles exécutent du SQL avec des droits élevés,
  donc elles relèvent de la sécurité, comme les comptes de base. Spec à part.
- Nouvelle collecte ou nouvelles mesures côté serveur.
- D'autres ORM ou frameworks que ceux que la console connaît déjà (Prisma 7,
  Prisma 6, Drizzle).

Anti-objectifs :
- Un mot de passe dans une URL, l'historique du navigateur, `localStorage` ou la
  console du navigateur.
- Une liste qui sonde plus souvent ou plus lourdement qu'aujourd'hui (une lecture de
  `/api/v1/server` et de `/api/v1/projects` par sondage, onglet visible seulement).
- Une base créée deux fois, ou créée sans que l'utilisateur ait cliqué « Créer la
  base ».
- Un favori ou un lien vers `/etat` ou `/serveur` qui casse.

## 3. Contraintes

- Pile actuelle : React 19, CSS en jetons (`web/src/styles.css`), lucide-react ;
  aucune nouvelle dépendance.
- API existantes, sans changement sauf mention : `GET /api/v1/server`,
  `GET /api/v1/projects` (nom, taille, connexions, tables, `tablesUnknown`, état
  `sain|attention|alerte`, `statusReason`, `lastBackupAt`), `POST /api/v1/projects`
  (renvoie la connexion avec le mot de passe, **une seule fois**),
  `POST /api/v1/projects/{name}/reset-password`, l'activité par base (`useActivity`).
- Basalith ne garde pas le mot de passe d'une base (`engine.ConnectionURLs` renvoie
  `MOT_DE_PASSE`). Le mot de passe n'existe dans la console qu'au retour de la
  création ou d'une réinitialisation.
- URL d'une base : `DATABASE_URL` = rôle `<nom>`, base `<nom>` sur le pooler ;
  `DIRECT_URL` = même rôle, alias `<nom>_migrate` (mode session) sur le pooler
  (`internal/engine/credentials.go`).
- Extraits d'ORM : `web/src/snippets.ts` (type `Orm`) et le panneau Connexion
  (`web/src/connect/`) ; ils sont réutilisés, jamais recopiés.
- Accessibilité : vrais titres, état jamais par la couleur seule, cibles d'au moins
  24 px, navigation au clavier, mise en page lisible à 360 px de large.

## 4. Approches envisagées

- **A. Réorganiser les écrans existants sur la pile actuelle (choisie).** Mêmes API,
  mêmes composants (panneau Connexion, extraits, `useVisiblePoll`), nouvelle
  disposition. Le moins risqué, rien côté serveur.
- **B. Ajouter une API « vue d'ensemble » qui calcule le rangement côté serveur**
  (bases à regarder, tri). Inutile : `/api/v1/projects` porte déjà l'état et sa
  raison ; le tri et le filtre sur quelques dizaines de bases se font dans le
  navigateur.
- **C. Garder la fenêtre de création et l'enrichir.** Écartée : le porteur demande
  une vraie page, et trois étapes avec des blocs de code ne tiennent pas dans une
  fenêtre sur un petit écran.

## 5. Conception

### 5.1 Liste des projets (`/`)

De haut en bas :

1. **En-tête** : « Projets », sous-titre « N bases · Postgres X », bouton principal
   « Nouvelle base » (toujours visible, même avec zéro base).
2. **Ligne du serveur**, un lien vers `/serveur` : pastille et niveau (« Serveur :
   tout va bien », repris de `LEVELS` et du verdict de `useActivity`), CPU, RAM,
   disque, « Voir le serveur → ». « Pas encore de relevé » quand il n'y en a pas.
3. **« À regarder »**, seulement s'il existe au moins une base `attention` ou
   `alerte` : une ligne par base, triée `alerte` d'abord puis par nom ; nom, étiquette
   (Connexions, Sauvegarde, Erreurs… dérivée de la raison), la raison en clair
   (`statusReason`), et un bouton vers la page utile (Sauvegardes si la raison porte
   sur la sauvegarde, sinon Santé).
4. **« Toutes les bases »** : compteur, recherche par nom (filtre en direct, sans
   appel au serveur, insensible à la casse), puis un tableau, une base par ligne :
   - Base : pastille d'état + nom, lien vers l'accueil de la base ;
   - Activité, 24 h : la courbe actuelle (`Sparkline`), ou « au repos » ;
   - Taille, Connexions, Tables : alignées à droite, chiffres tabulaires ;
     « ? » pour `tablesUnknown` ; « 6 / 100 » pour les connexions seulement en
     alerte, comme aujourd'hui ;
   - Sauvegarde : « il y a 2 h » en couleur normale, en ambre si en retard
     (`isBackupStale`), « aucune » ou « désactivées » comme aujourd'hui ;
   - un bouton « Connexion » qui ouvre le panneau Connexion de cette base sans
     quitter la liste.
   Tri par défaut : activité des dernières 24 h décroissante, puis nom. Sous 720 px :
   les colonnes Connexions et Tables disparaissent.
5. **Vide** : « Aucune base pour l'instant » avec le bouton « Nouvelle base ».
   **Recherche sans résultat** : « Aucune base ne contient « x » ».

Le message de suppression (« x supprimé ») et l'avertissement de retour restent.

Le panneau Connexion s'ouvre aujourd'hui seulement depuis une page de base
(`ConnectProvider` lit le nom dans l'URL). Il doit pouvoir s'ouvrir pour une base
nommée depuis la liste : `openConnect` accepte un nom ; sans nom, il garde son
comportement actuel. Le panneau montre les URL avec `MOT_DE_PASSE`, comme
aujourd'hui depuis une base.

### 5.2 Barre latérale

**Dans une base** (`/projets/:name/*`) :
- en tête, le sélecteur de base (pastille d'état + nom), qui **remplace** celui de
  l'en-tête : un seul sélecteur. L'en-tête garde le titre de la page.
- groupe sans titre : Accueil, Tables, SQL ;
- groupe « Surveiller » : Santé, Sauvegardes ;
- groupe « Configurer » : Connexion (ouvre le panneau, comme aujourd'hui),
  Réglages (libellé court ; l'infobulle et la palette disent « Réglages de la base ») ;
- en bas, séparé : Tous les projets, Serveur.

**Hors d'une base** :
- Projets, Nouvelle base ;
- groupe « Bases » : la liste actuelle (pastille + nom), lue une fois comme
  aujourd'hui, jamais sondée ;
- en bas : Serveur.

Barre repliée : mêmes groupes, icônes seules avec leur libellé en infobulle et en
`aria-label` ; les titres de groupe deviennent des séparateurs. La palette de
commandes suit les nouveaux libellés.

### 5.3 Page Serveur réunie

- `/serveur` : onglet **Santé**, contenu actuel de `/etat` (page `Status`).
- `/serveur/configuration` : onglet **Configuration**, contenu actuel de `/serveur`
  (page `Server` du chantier 2).
- Les onglets sont des liens (`NavLink`), donc l'onglet ouvert se partage et se
  garde au rechargement.
- `/etat` redirige vers `/serveur` (remplacement dans l'historique, comme les
  anciennes adresses Activité/Erreurs vers Santé). Tout lien interne vers `/etat`
  pointe désormais vers `/serveur` ; tout lien vers l'ancienne page de configuration
  pointe vers `/serveur/configuration`.
- Chaque onglet garde son propre sondage ; seul l'onglet affiché sonde.

### 5.4 Nouvelle base (`/nouvelle-base`)

Une page (plus une fenêtre au-dessus de la liste), en trois étapes affichées en tête
(Nom, Ton projet, Connexion) ; l'étape courante est annoncée aux lecteurs d'écran.

1. **Nom** : le champ actuel (`NAME_RE`, même aide), et « Sera créé » : base, rôle de
   l'application, accès pour les migrations `<nom>_migrate` (session), sauvegardée
   « chaque nuit vers 3 h » si le module Sauvegardes est actif (sinon « non
   sauvegardée : module Sauvegardes désactivé »). Boutons Annuler (retour à `/`) et
   Continuer (désactivé tant que le nom est invalide). Entrée valide l'étape.
2. **Ton projet** : quatre choix — Prisma 7, Prisma 6, Drizzle, Autre — en boutons
   radio (`role="radiogroup"`). Le dernier choix est proposé par défaut (retenu dans
   `localStorage`, clé dédiée, lecture et écriture protégées ; sans stockage, Prisma 7
   par défaut). Boutons Retour (garde le nom) et **Créer la base**. Rien n'est créé
   avant ce clic.
3. **Connexion** : après le `POST /api/v1/projects` réussi :
   - bandeau « Base, rôle et accès pour les migrations créés. Le mot de passe n'est
     affiché qu'ici : copie le `.env` maintenant. » ;
   - les blocs numérotés de l'ORM choisi, tirés de `snippets.ts` : `.env`
     (`DATABASE_URL`, `DIRECT_URL`, avec le vrai mot de passe, masqué à l'écran avec
     un bouton pour l'afficher, copiable), installation, fichier de configuration,
     première migration ; « Autre » montre seulement les deux adresses et les
     paramètres à plat (`connParams`) ;
   - rappel : « En quittant cette page, le mot de passe n'est plus affiché. Tu pourras
     en générer un nouveau dans Réglages. » ;
   - bouton « Ouvrir la base » vers l'accueil de la base.
   Le titre devient « <nom> est prête ».

Règles :
- Un seul envoi : le bouton est désactivé pendant l'appel et un second clic est
  ignoré (comme aujourd'hui avec `sending`).
- En cas d'erreur (nom déjà pris, serveur), on reste à l'étape 2 avec le message de
  l'API et le nom intact ; Retour permet de corriger le nom.
- Le mot de passe ne vit que dans l'état de la page. Il ne va ni dans l'URL, ni dans
  l'état du routeur au-delà de la page, ni dans `localStorage`. Quitter l'étape 3 (un
  lien, Ouvrir la base, le bouton précédent du navigateur) le perd ; un rechargement
  de l'étape 3 ramène à l'étape 1 sans recréer la base.
- Quitter l'étape 3 ne demande pas de confirmation (le rappel suffit, et
  Réglages permet de réinitialiser).
- La barre latérale hors base se relit après la création (la nouvelle base y
  apparaît), comme aujourd'hui au retour hors d'une base.

### 5.5 Ce qui ne change pas

Les pages d'une base (Accueil, Tables, SQL, Santé, Sauvegardes, Réglages), le contenu
des pages Santé du serveur et Configuration, le panneau Connexion lui-même, les API.

## 6. Ce qui est laissé au constructeur

- Les libellés exacts des étiquettes de « À regarder », dérivées de `statusReason` (il
  peut exposer une petite fonction de correspondance testée ; raison inconnue →
  étiquette « Attention »).
- La structure des composants et des fichiers, dans le style de `web/src/pages/`.
- Les détails visuels dans les limites des jetons existants et de la maquette.

## 7. Vérifications attendues

- Tests vitest : rangement de la liste (à regarder, tri, recherche, vide, sans
  résultat), barre dans et hors d'une base (groupes, libellés, repliée), onglets et
  redirections du Serveur, les trois étapes (pas de création avant le clic, erreur,
  retour, un seul envoi, mot de passe absent de l'URL et du stockage).
- Dans un navigateur, sur la console de développement : capture des écrans, et
  comptage des requêtes de la liste des projets sur 20 s (pas plus qu'aujourd'hui :
  une lecture de `/server` et de `/projects` par sondage).

## 8. Précisions (relecture du constructeur)

Les points suivants ont été tranchés après une relecture du document contre le code.

1. **Étape 3 = exactement le guide du panneau Connexion pour l'ORM choisi.** Les
   commandes d'installation épinglées et **tous** les fichiers de `ormGuide()`
   (Prisma 7 : `prisma.config.ts`, `schema.prisma`, `lib/db.ts` ; Drizzle : ses deux
   fichiers), et la même note de migration que le panneau : contre Basalith,
   `prisma migrate deploy` ; `migrate dev` sur un Postgres local (P3014 contre
   Basalith). Aucune commande nouvelle n'est ajoutée à `snippets.ts`. La maquette
   simplifie ; le code fait foi.
2. **Réutiliser, pas recopier :** les morceaux de `ConnectPanel.tsx` dont l'étape 3 a
   besoin (variables avec masquage et bouton afficher, étapes, vue « Direct » pour
   « Autre », blocs de code) sont extraits en composants exportés et utilisés par
   les deux. Le panneau garde son comportement et ses tests. L'étape 3 montre les
   variables puis le guide de l'ORM choisi (« Autre » : variables puis vue Direct).
3. **Panneau Connexion depuis la liste :** `openConnect(name)` retient le nom ouvert.
   Le panneau s'affiche pour ce nom quand la page n'est pas une page de base, ou
   quand c'est la page de cette base ; il se ferme à tout changement de page, comme
   aujourd'hui. Le bouton « Connect » de l'en-tête d'une base reste. La création ne
   passe plus la connexion par l'état du routeur : le chemin `state.connection` de
   `ConnectProvider` est retiré ; `state.connect` (ancienne adresse `/connect`)
   reste.
4. **Pastille du sélecteur de base dans la barre :** une lecture de
   `/api/v1/projects` au montage et à chaque changement de base, jamais sondée.
   Une pastille un peu ancienne sur une longue session est acceptée ; la page Santé
   fait foi.
5. **« À regarder » :** une seule phrase, `statusReason`. L'étiquette vient d'un
   nouveau champ en lecture seule de `/api/v1/projects`, `statusCause` : le `Code` de
   la cause dominante (`slow`, `locks`, `connections`, `errors`, `server`, `backup`),
   vide si la base est saine. Étiquettes : Lenteur, Verrous, Connexions, Erreurs,
   Serveur, Sauvegarde ; code inconnu → Attention. Le bouton mène à Sauvegardes pour
   `backup`, à Santé sinon. C'est le seul changement d'API du chantier.
6. **Les étapes sont un état interne de la page**, sans entrée d'historique ni
   adresse propre. Le bouton précédent du navigateur quitte donc l'assistant (le nom
   est perdu) ; seul le bouton Retour revient à l'étape 1 en gardant le nom.
7. **Détails :**
   - « Sauvegardée chaque nuit vers <heure> » vient de `ServerInfo.backupTime` ;
     module désactivé (`backupsEnabled` faux) → « non sauvegardée : module Sauvegardes
     désactivé ».
   - Page Serveur : un seul `<h1>Serveur</h1>` porté par le cadre à onglets, sous-ligne
     « Postgres X » (depuis `/api/v1/server`) ; les titres de niveau 1 des deux pages
     deviennent inutiles et sont retirés, leurs sous-titres restent.
   - Tri « par activité » : somme des points de la série des 24 h (`null` compté 0),
     décroissante, puis nom.
   - La barre hors base se relit quand une base vient d'être créée (déclencheur
     explicite, la page restant hors base).
