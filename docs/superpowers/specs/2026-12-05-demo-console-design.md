# Démo de la console sur le site

## Intention

Le propriétaire veut qu'un visiteur de basalith.dev puisse voir **toute la
console** (toutes les pages, tous les menus) avant de s'engager, sans VPS et
sans rien installer. Il a choisi l'option A : tout fonctionne, en mémoire.
On crée une base, on lance du SQL, on ajoute un compte, on change un
réglage, et le résultat s'affiche comme sur un vrai serveur ; tout revient à
zéro au rechargement.

**Pour qui :** le développeur qui hésite entre Basalith et Neon ou Supabase
(voir la conception du site vitrine). La démo répond à « à quoi ça ressemble
au quotidien ? ».

## Objectifs

- `basalith.dev/demo/` ouvre la vraie console, déjà connectée, sur un
  serveur fictif réaliste (plusieurs bases, des données, de l'activité, des
  sauvegardes, des alertes, des mises à jour).
- Toutes les routes de `web/src/routes.tsx` s'affichent avec des données
  plausibles, et chaque action qui modifie quelque chose réussit (ou échoue
  comme sur un vrai serveur quand l'entrée est invalide).
- L'éditeur SQL, les tables et les pages Structure travaillent sur un vrai
  Postgres qui tourne dans le navigateur (PGlite) : ce que le visiteur tape
  s'exécute vraiment.
- Un bandeau discret dit que c'est une démo, que les données sont fictives et
  remises à zéro au rechargement, avec un lien vers le démarrage rapide.

## Non-objectifs

- Pas de compte, pas de sauvegarde côté serveur, rien qui quitte le
  navigateur. La démo n'a aucun serveur.
- Pas de copie de la console : c'est le même code, construit une seconde fois.
- Pas de persistance entre deux chargements.

## Anti-objectifs

- Une démo qui montre une interface que le produit n'a pas, ou des
  comportements que le vrai serveur n'a pas (messages, refus, limites).
- Le moindre code de démo ou PGlite dans la console livrée avec Basalith.
- Un trafic réseau continu : le polling de la console reste dans le
  navigateur ; mesurer sur 10 à 20 s après la mise en ligne.
- Un chargement lourd pour qui ne fait que regarder : PGlite n'est chargé
  qu'à la première page qui en a besoin.

## Approches

1. **Vraie console + fausse API dans le navigateur** (choisie). Une seconde
   entrée Vite (`web/demo.html`, `web/src/demo/`) installe un intercepteur de
   `fetch` pour `/api/v1/...`, puis démarre l'application normale avec un
   `basename` `/demo`. Les réponses ont exactement les formes de
   `web/src/api-types.ts` (celles du Go).
2. Captures d'écran ou vidéo : ne montre pas « tous les menus » de façon
   interactive. Écartée (c'est l'option B refusée).
3. Un vrai serveur Basalith de démonstration : coût, surface d'attaque, état
   partagé entre visiteurs. Écartée.

## Décisions

- **Construction :** `web/vite.demo.config.ts`, script `npm run build:demo`,
  sortie dans `site/public/demo/` (ignorée par git), base `/demo/`. Le build
  du site (`site/package.json`) lance d'abord celui de la démo, pour que
  Vercel la publie avec le site. La console de production
  (`vite.config.ts`, `internal/console/dist`) ne change pas ; un test vérifie
  que son bundle ne contient ni PGlite ni le code de démo.
- **Routage :** `BrowserRouter basename="/demo"` dans l'entrée de démo ;
  réécriture Vercel `/demo/(.*)` vers `/demo/index.html` (application à page
  unique, pas de route dynamique Next.js en jeu). Compter les requêtes après
  la mise en ligne.
- **Fausse API :** un routeur de requêtes en TypeScript, un module par
  domaine (session, serveur et statut, projets, connexion, sauvegardes,
  comptes, pool, alertes, domaine, mises à jour, inventaire, explorateur).
  État en mémoire, données de départ déterministes. Les messages d'erreur et
  les refus reprennent les textes du Go (`internal/api`).
- **Données SQL :** PGlite (`@electric-sql/pglite`, Apache-2.0) avec une base
  PGlite par projet, remplie par un script de départ (schéma, tables liées,
  index, une vue, une fonction, un trigger, un type, quelques milliers de
  lignes générées). Les endpoints de l'explorateur sont réécrits en
  TypeScript à partir de `internal/explorer` (mêmes requêtes sur le
  catalogue, mêmes formes de réponse, mêmes limites).
- **Séries temporelles :** courbes de l'accueil et de la santé générées de
  façon déterministe (cycle jour/nuit, bruit léger), étiquetées par rapport à
  l'heure du visiteur.
- **Bandeau :** dans l'entrée de démo uniquement, au-dessus de la console,
  sans couleur criarde ; lien vers `/docs/getting-started/quickstart/`.
- **Site :** lien « Demo » dans l'en-tête et un appel dans la page d'accueil
  (à côté de la commande d'installation).

## Laissé au constructeur

- Le contenu exact des données fictives (noms de bases et de tables en
  anglais, valeurs réalistes).
- Le découpage des modules de la fausse API.
