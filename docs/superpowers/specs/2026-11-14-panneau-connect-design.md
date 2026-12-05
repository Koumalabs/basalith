# Panneau « Connect » : brancher une base sans quitter la page

Statut : maquette validée par le porteur le 2026-11-14 (« c'est bien comme ça »). Remplace la page `/projets/:nom/connect`. Aucune règle de sécurité ne change.

## 1. Pourquoi

Le porteur compare avec la console Supabase : leur bouton Connect ouvre un panneau latéral « beaucoup plus explicite et beaucoup plus sympa », avec les variables à copier bien détaillées et du texte coloré. Chez nous, le bouton mène à une autre page, en texte brut, avec du code applicatif dont il « se fiche un petit peu ». Ce qu'il lui faut : **quelle valeur mettre dans les variables d'environnement, et quoi mettre dans le fichier de schéma ou de configuration de l'ORM.**

Maquette de référence : `docs/design/maquettes/connect-panneau.html`. Elle fait foi pour la disposition, les textes et les couleurs ; ses valeurs (hôte, mot de passe) sont inventées.

## 2. Objectifs

- Le bouton Connect ouvre un panneau latéral par-dessus la page courante.
- Trois cartes : **Variables** (par défaut), **ORM**, **Direct**.
- Chaque valeur utile se copie en un clic ; les URL et les fichiers sont colorés.
- Le moment où le mot de passe est affiché une seule fois (création, régénération) passe par ce même panneau.

## 3. Non-objectifs

- Choix du compte à brancher : il arrivera avec la page Comptes (spec `2026-11-14-comptes-base-design.md`). D'ici là, le panneau affiche « Compte : `<base>` · propriétaire » sans menu.
- Cartes « Framework », « Server », « MCP » et bouton « Copy prompt » de Supabase : Basalith n'a ni bibliothèque cliente ni API.
- Code applicatif au-delà du strict nécessaire (voir § 5.2).

## 4. Approches considérées

- **Panneau latéral sur la page courante (retenu).** Le porteur ne perd pas sa place ; c'est le modèle Supabase qu'il cite, et la console a déjà un panneau latéral (éditeur de tables).
- **Garder une page, la redessiner.** Écarté : le porteur demande explicitement le panneau.
- **Fenêtre modale centrée.** Écarté : trop étroite pour les URL et les fichiers.

## 5. Ce qui est décidé

### 5.1 Ouverture, fermeture, adresse

- Ouvrent le panneau : le bouton Connect de l'en-tête, le bouton Connect de l'accueil d'une base, l'entrée « Connexion » de la barre latérale (qui devient un bouton) et la palette ⌘K.
- L'ancienne adresse `/projets/:nom/connect` redirige vers l'accueil de la base, panneau ouvert, pour les favoris existants.
- Fermeture : ✕, Échap, clic sur le voile, bouton « J'ai copié, c'est bon ». Le focus revient sur ce qui a ouvert le panneau. Rôle `dialog`, focus gardé dans le panneau tant qu'il est ouvert.
- Sous 720 px, le panneau prend toute la largeur.

### 5.2 Les trois cartes

**Variables** (par défaut)
- `DATABASE_URL` (« ton app · mode transaction ») et `DIRECT_URL` (« migrations · mode session »), chacune avec « Copier le nom » et « Copier la valeur ».
- URL colorées par morceau : utilisateur, mot de passe, hôte, port, base, paramètres.
- « Copier les deux au format .env ».
- Notes : `MOT_DE_PASSE` à remplacer, et où le régénérer ; même port, c'est le nom de base qui choisit le mode ; pas besoin de `pgbouncer=true`. La région Vercel conseillée (affichée aujourd'hui) reste, en note.

**ORM** : Prisma 7, Prisma 6, Drizzle, puis trois étapes numérotées :
1. Installer : les commandes `npm`, chacune copiable.
2. Variables d'environnement : le bloc `.env` des deux URL.
3. Configurer : un onglet par fichier.
   - Prisma 7 : `prisma.config.ts` (migrations par `DIRECT_URL`), `prisma/schema.prisma`, `lib/db.ts` (l'adaptateur pg qui reçoit `DATABASE_URL`, indispensable en Prisma 7).
   - Prisma 6 : `prisma/schema.prisma` avec `url` et `directUrl`.
   - Drizzle : `drizzle.config.ts` (migrations par `DIRECT_URL`), `db/index.ts` (deux lignes).

L'onglet « node-postgres » disparaît : la carte Direct le couvre.

**Direct** : hôte, port, base de l'app, base des migrations, utilisateur, mot de passe, TLS (`sslmode=verify-full`), chacun copiable sauf mot de passe et TLS ; puis la commande `psql` **sans** mot de passe dans l'URL (il est demandé au lancement, il ne reste pas dans l'historique du terminal).

### 5.3 Le mot de passe

- Hors création et régénération : `MOT_DE_PASSE` à sa place, surligné.
- Juste après la création (`NouvelleBase`) ou une régénération (Réglages) : le panneau s'ouvre avec le vrai mot de passe et un bandeau « affiché une seule fois : copie les deux variables maintenant ». Le mot de passe passe par l'état du routeur, comme aujourd'hui, jamais par l'URL ni le stockage du navigateur. Il reste masqué à l'écran avec un bouton pour l'afficher, comme aujourd'hui *(choix de l'assistant : la maquette le montre en clair, mais le masque actuel protège d'un regard par-dessus l'épaule)* ; la copie donne toujours la vraie valeur.
- Fermer le panneau dans cet état demande une confirmation dans le panneau : « Le mot de passe ne sera plus affiché. Tu l'as copié ? ».
- Le message d'avertissement éventuel de l'API (`warning`) s'affiche en tête du panneau.

## 6. Laissé au constructeur

- La coloration : un petit découpage maison pour les quatre formats affichés (`.env`, TypeScript, Prisma, shell) suffit ; une bibliothèque seulement si elle reste légère et en version exacte.
- Vérifier les extraits Prisma 7 et Drizzle contre la documentation actuelle de chaque outil (noms de paquets, chemins de `generated`), et les tester sur un vrai projet branché à une base Basalith.
- Le découpage des composants, en réutilisant `useCopy`, le panneau latéral existant et `snippets.ts`.
- Les tests : ouverture depuis chaque point d'entrée, redirection de l'ancienne adresse, focus, Échap, confirmation de fermeture avec mot de passe, absence du mot de passe dans l'URL et le stockage, copie des valeurs.
