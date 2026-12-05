# Refonte de la console : navigation, accueil d'une base, éditeur de tables

Statut : proposé au porteur le 2026-11-14. Amende la spec principale (`2026-11-10-basalith-design.md`, § console) sur la présentation ; ne change aucune règle de sécurité.

## 1. Pourquoi

Le porteur trouve la console « peu intuitive » et « pénible à utiliser ». Deux causes, dans cet ordre d'importance pour lui :

1. **Il ne voit pas ce qui se passe sur une base.** La page d'un projet montre quatre cases, une ligne CPU/RAM et un texte de développement resté à l'écran (« Graphiques d'activité… : vers en 3 »). Les mesures par base existent pourtant (connexions, requêtes par seconde, taille dans le temps, erreurs, requêtes lentes) mais ne sont visibles que sur la page « État du serveur », mélangées pour tout le serveur.
2. **Il ne sait pas où aller.** La barre de gauche n'a que des icônes, sans nom ni regroupement ; Tables, SQL et Connect ne s'atteignent que par des boutons sur la page du projet.

L'outil qu'il ouvrait le plus sur sa console précédente (Supabase) était l'éditeur de tables, « pour jeter un coup d'œil aux bases ». Sa référence visuelle est cette console : barre latérale avec noms et icônes groupées, page d'accueil de projet détaillée, éditeur de tables fluide (colonnes avec leur type, lignes numérotées, icônes et cases à cocher soignées, largeur des colonnes adaptée au contenu, actions rapides).

Maquettes validées par le porteur, versionnées dans `docs/design/maquettes/` : `refonte-accueil-base.html` (« c'est bien comme ça ») et `refonte-editeur-tables.html`. Elles font foi pour la disposition, les espacements et les icônes ; leurs données sont inventées.

## 2. Objectifs

- Une **barre latérale nommée et groupée**, avec des icônes au trait de la même famille.
- Une **page d'accueil par base** qui montre d'un coup d'œil son état et son activité.
- Un **éditeur de tables** lisible et rapide, au niveau de soin de la maquette v2.
- Une page **Réglages de la base** où vont les actions sensibles.
- Une page **Sauvegardes** par base (lecture seule).
- Des pages **Activité, Erreurs, Requêtes lentes** limitées à la base courante.

## 3. Non-objectifs

- **Comptes de base de données** (plusieurs comptes par base, lecture seule ou lecture-écriture) : chantier 2, avec sa propre spec et sa propre relecture de sécurité. L'entrée « Comptes » n'apparaît pas dans la barre avant ce chantier.
- Schéma visuel, fonctions, triggers, extensions, migrations : pas dans ce chantier.
- Requêtes SQL enregistrées dans l'éditeur SQL : pas dans ce chantier (l'éditeur SQL prend seulement la nouvelle présentation).
- Ce que Supabase propose et que Basalith ne fait pas (Auth, Storage, Edge Functions, Realtime, RLS, clés d'API) : jamais d'entrée vide pour ces produits.
- Restauration depuis la console : reste en ligne de commande (`basalith restore`).
- Import de CSV : pas dans ce chantier (il demanderait une route d'insertion en lot, avec transaction).

## 4. Anti-objectifs (ce qui ferait échouer la refonte même si elle « marche »)

- Perdre une fonction qui existe : tri multiple, filtres, édition sur place, insertion, suppression multiple, pagination, onglets de tables, structure, index, éditeur SQL, Connect, palette de commandes (⌘K), régénération du mot de passe, suppression d'une base.
- Affaiblir une règle de la spec § 7 : console jamais exposée à Internet, aucun secret dans une URL ou un journal, le mot de passe d'une base affiché seulement là où il l'est aujourd'hui.
- Une copie de Supabase : on reprend des principes (groupes nommés, densité, soin des détails), pas leur marque, leurs textes ni leur logo.
- Une interface plus lente : la page d'accueil d'une base ne doit pas multiplier les appels réguliers. La cadence d'interrogation reste celle d'aujourd'hui (`useVisiblePoll`, arrêt quand l'onglet est caché).

## 5. Contraintes

- Pile actuelle : React 19, react-router 7, CSS maison (`web/src/styles.css`), TanStack Table/Virtual, CodeMirror. Pas de bibliothèque de composants.
- Nouvelle dépendance autorisée : **lucide-react** (icônes, licence ISC), version exacte épinglée comme les autres.
- Textes en français, comme toute la console. Accessibilité au moins au niveau d'aujourd'hui (les tests s'appuient sur les `aria-label` et les rôles).
- Le binaire embarque `web/dist` : surveiller la taille du paquet (n'importer que les icônes utilisées).
- Les 304 tests web existants restent verts ; ceux qui vérifient une présentation qui change sont mis à jour, pas supprimés, et chaque changement de test dit pourquoi.

## 6. Approches considérées

- **A. Refaire la présentation sur la base actuelle (choisie par le porteur).** On garde React et le CSS maison, on ajoute lucide-react, on réécrit la structure (barre latérale, en-tête), l'accueil d'une base et la présentation de la grille. La logique (tri, filtres, édition, pagination) et ses tests restent. Le moins risqué, binaire léger.
- **B. Passer à Tailwind + shadcn/Radix.** Composants cohérents d'office, mais réécriture de presque toutes les pages, deux grosses dépendances, tests à refaire. Écartée : coût élevé pour un résultat que A atteint.
- **C. Reprendre Supabase Studio (open source).** Écartée : énorme, bâti pour leurs produits et leur infrastructure.

## 7. Ce qui est décidé

### 7.1 Structure de page

- **En-tête** (48 px) : logo Basalith ; sélecteur de base courante (liste des bases, lien « Tous les projets ») ; bouton **Connect** ; à droite, recherche ⌘K et Compte.
- **Barre latérale** (≈ 210 px, nom + icône ; repliable en icônes seules, choix mémorisé dans le navigateur). Dans une base, quatre groupes séparés par un trait :
  1. Accueil · Tables · SQL
  2. Connexion · Sauvegardes
  3. Activité · Erreurs · Requêtes lentes
  4. (en bas) Réglages de la base · Tous les projets · État du serveur
- Hors d'une base (liste des projets, état du serveur) : Projets · Nouvelle base · État du serveur.
- Raccourcis clavier affichés au survol (ex. « G puis T » pour Tables) : souhaitable, laissé au constructeur.

### 7.2 Accueil d'une base (`/projets/:nom`)

D'après `accueil-base.html` :
- Nom de la base, adresse de connexion (hôte:port/base, sans mot de passe) avec **Copier**, bouton **Connect**.
- Quatre cases : **État** (sain / attention / alerte, avec la raison), **Taille** (et nombre de tables), **Connexions** (actives / maximum), **Dernière sauvegarde** (date, taille, nombre conservé).
- Une ligne **services** : Postgres (version), pooler (TLS ou non), certificat (jours restants, ou « fourni par toi » / module désactivé), sauvegardes (actives, heure). Sources : `/api/v1/server` et les raisons de `/api/v1/status`.
- **Activité de la base** sur 1 h / 24 h / 7 j : requêtes/s, connexions, taille (séries de `/api/v1/status/projects`, filtrées sur la base).
- **Dernières erreurs** (les 5 plus récentes de la base) et **requêtes les plus lentes** (les 5 premières), chacune avec un lien vers sa page.
- Disparaissent de cette page : « Régénérer le mot de passe » et « Supprimer la base » (→ Réglages), et le texte « vers en 3 ».

### 7.3 Éditeur de tables (`/projets/:nom/tables…`)

D'après `editeur-tables-v2.html` :
- Liste des tables à gauche, toujours visible : sélecteur de schéma, recherche, icône de table, ligne active marquée.
- Onglets de tables ouvertes (comme aujourd'hui), avec icône.
- Barre d'outils : filtre, Trier, Exporter CSV (la page affichée, côté navigateur), Actualiser, **Insérer ▾** (Nouvelle ligne ⌘I, Dupliquer la ligne choisie : ouvre le panneau pré-rempli, sans la clé primaire ni les colonnes à valeur automatique).
- Grille : en-tête = nom en gras + type en grisé + icône (clé ambre pour la clé primaire, maillon pour une clé étrangère) + menu de colonne ; cases à cocher dessinées ; lignes de 40 px environ ; **largeur des colonnes selon le type et le contenu** (entiers étroits, dates et textes larges, redimensionnables) ; nombres alignés à droite ; NULL en grisé ; bouton → sur une clé étrangère qui ouvre la ligne liée ; icône « ouvrir la ligne » au survol.
- Sélection : barre « N lignes choisies » avec Dupliquer, Copier en JSON, Supprimer.
- Nouvelle ligne / ligne ouverte : **panneau latéral** (remplace la fenêtre actuelle) ; chaque champ dit son type, s'il est obligatoire, sa valeur par défaut ; boutons Annuler, Enregistrer et nouvelle, Enregistrer.
- Pied : nombre de lignes, pagination, lignes par page.

### 7.4 Autres pages

- **Connexion** : l'actuel Connect, avec la nouvelle présentation.
- **Sauvegardes** : liste des sauvegardes de la base (date, taille), politique (heure, durée de conservation), et la commande `basalith restore` à copier. Lecture seule. Nouvelle route d'API en lecture, sur le modèle de `lastBackupAt` (la console lit déjà ce dossier).
- **Activité / Erreurs / Requêtes lentes** : les blocs de « État du serveur » restreints à la base. Le serveur accepte un paramètre `database` sur `/api/v1/status/errors` et `/api/v1/status/slow-queries` (filtrage côté serveur, pour que la limite porte sur la base et non sur tout le serveur).
- **Réglages de la base** : Régénérer le mot de passe ; zone dangereuse avec Supprimer la base (confirmation par le nom, inchangée).
- **État du serveur** et **liste des projets** : même présentation (cartes, typographie), contenu inchangé.

### 7.5 Typographie et style

- Texte courant en police sans empattement du système ; monospace réservé aux adresses, au SQL, aux valeurs de cellules techniques si besoin.
- Thème sombre actuel conservé, accent vert ; tailles et espacements alignés sur les maquettes (corps 14 px, titres de page 28 px).

## 8. Données et API (choix de l'assistant, après relecture)

Le chantier n'est pas « front seul » : il ajoute des lectures à l'API, sans nouvelle collecte ni nouvelle table.

- **Historique par base** : la table `metrics_project` stocke déjà, à chaque relevé, `connections`, `queries_per_sec` et `size_bytes` par base, avec la même rétention que `metrics`. Seule la requête `/api/v1/status/projects` (qui ne renvoie que les requêtes/s) est élargie pour rendre aussi connexions et taille. Ajouter `?project=<nom>` pour ne renvoyer qu'une base.
- **État d'une base, trois niveaux** (calculés côté serveur, raison en clair) :
  - *alerte* : connexions ≥ 80 % du maximum (règle actuelle) ;
  - *attention* : sauvegardes actives et dernière sauvegarde de plus de 26 h (ou aucune alors que la base a plus de 26 h) ; ou au moins une erreur Postgres de cette base dans la dernière heure ;
  - *sain* sinon. Les problèmes du serveur entier (certificat, collecteur arrêté…) restent sur « État du serveur » et dans le bandeau d'en-tête, pas répétés dans chaque base.
- **Ligne services** : `/api/v1/server` donne déjà la version de Postgres et le TLS du pooler. On y ajoute, sans secret : état du module certificat (Let's Encrypt / fourni / désactivé) et jours restants du certificat servi, heure des sauvegardes (`03:00`, celle du minuteur `basalith-backup.timer`).
- **Sauvegardes** : nouvelle route `GET /api/v1/projects/{name}/backups` → liste (fichier, date, taille), à partir du paquet `backup` déjà utilisé par `lastBackupAt`. Commande affichée : `sudo basalith restore <base> <fichier>`.
- **Filtre par base** sur `/api/v1/status/errors` et `/api/v1/status/slow-queries` : paramètre `database`. Base inconnue : 404, comme les autres routes de projet. Erreurs du pooler sans base renseignée : exclues de la vue d'une base. Limites : 5 sur l'accueil, 50 sur la page dédiée.
- **Cadence** : l'accueil d'une base fait au plus deux appels réguliers (état/série de la base, et serveur), avec `useVisiblePoll`.

## 9. Laissé au constructeur

- Découpage des composants, noms des routes nouvelles (`/projets/:nom/sauvegardes`, `/activite`, `/erreurs`, `/requetes-lentes`, `/reglages` proposés).
- Règle exacte de largeur des colonnes et redimensionnement.
- Ordre des tâches, à condition que chaque étape laisse la console utilisable.
