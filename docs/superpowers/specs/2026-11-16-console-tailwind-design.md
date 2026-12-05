# Console : passage à Tailwind et composants d'interface

Statut : proposé au porteur le 2026-11-16. Ce document change la présentation de la console (`web/`). Il ne change ni l'API, ni les règles de sécurité, ni le comportement des pages.

## 1. Pourquoi

La feuille `web/src/styles.css` compte 1 377 lignes réparties en 24 sections. Les « composants » y sont des classes CSS (`.btn.primary`, `.pill.ok`, `.tile`…), recopiées à la main dans une soixantaine de fichiers `.tsx`, avec des classes propres à chaque page (`.x*`, `.cx-*`, `.acc-*`, `.alr-*`, `.upd-*`…). Le porteur trouve ce CSS **difficile à faire évoluer**.

Il veut aussi **retoucher le look** en se rapprochant de ses exemples, des captures de la console Supabase : accueil d'un projet, éditeur de tables, éditeur SQL. La direction choisie est **« A, plat et filaire »** : gris neutres, filets d'1 px, presque pas d'ombres, libellés en capitales monospace espacées, icônes dans des cases carrées, états vides en pointillés.

La référence est la planche **`docs/design/maquettes/systeme-design-v2.html`**, validée par le porteur le 2026-11-16 (« c'est validé »). Elle fait foi pour les couleurs, les tailles, les états et la disposition de chaque composant. Ses données sont inventées.

## 2. Objectifs

- **Tailwind CSS v4** (plugin `@tailwindcss/vite`), avec les jetons de la planche déclarés dans `@theme` : `bg-alt`, `bg`, `surface`, `surface-2`, `surface-3`, `overlay`, `line`, `line-2`, `line-3`, `t1`…`t4`, `brand`, `brand-solid`, `warn`, `err`, `err-solid`, leurs variantes `-soft` et `-line`, les arrondis, les ombres `pop` et `dlg`, les polices `sans` et `mono`.
- Une **bibliothèque de composants réutilisables** dans `web/src/ui/`, un fichier par famille, qui couvre tout ce que montre la planche :
  - Boutons : `Button` (rôles `primary`, `secondary`, `ghost`, `danger`, `danger-solid`, `link` ; tailles `sm`, `md`, `lg` ; `icon`, `loading`, `pressed`), `ButtonGroup` (bouton scindé), `Segmented`.
  - Champs : `Field` (libellé, aide, erreur), `Input` (préfixe, suffixe, tailles), `Textarea`, `Select` (préfixe discret, comme « schéma public »), `PasswordInput`, `ReadonlyCopy`.
  - Choix : `Checkbox` (avec l'état partiel), `Radio`, `ChoiceCard`, `Switch`.
  - Badges : `Tag`, `Pill`, `Dot`, `Count`, `Kbd`.
  - Surfaces : `Card` (avec `CardHeader` et `CardFooter`), `Fact` (tuile d'icône et libellé), `IconTile`, `Empty`, `Callout`, `Toast`, `DangerZone`.
  - Superpositions : `Menu`, `MenuItem`, `Tooltip`, `Dialog`, `Sheet` (panneau latéral), et la présentation de la palette ⌘K.
  - Navigation : `Tabs`, `FileTabs` (onglets de l'éditeur, avec l'aperçu en italique), `Steps`, `Pagination`.
  - Données : `Table`, `KeyValue`, `CodeBlock`, `ProgressBar`, `Skeleton`, `Spinner`, `Label` (capitales monospace).
- **Toutes les pages réécrites** avec ces composants et des classes Tailwind. Rien ne doit manquer : connexion, projets, nouvelle base, page d'un projet, accueil d'une base, explorateur (grille, filtres, structure, index, panneau de ligne), éditeur SQL, santé, sauvegardes, comptes, réglages, Connect, palette, serveur (santé, modules, services, mises à jour, alertes, configuration), état du serveur, suppression.
- **Nouvelle coque**, comme sur la planche : en-tête de 44 px avec un fil d'Ariane (serveur / base) dont chaque morceau est un sélecteur, Connect, recherche ⌘K. Barre latérale avec des groupes séparés par des filets et sans titres, qui se replie en icônes seules. Explorateur avec un panneau secondaire (schéma, nouvelle table, recherche, liste des tables) et des onglets d'éditeur.
- **`styles.css` supprimé.** Il reste une feuille d'entrée (`src/index.css`) qui contient seulement `@import "tailwindcss"`, `@theme`, les règles de base (`body`, focus, `prefers-reduced-motion`) et ce que Tailwind ne peut pas exprimer : le thème CodeMirror et la coloration `--syn-*`.

## 3. Non-objectifs

- Aucune fonction ajoutée ni retirée. Les éléments de la planche qui n'existent pas encore dans la console n'ont pas à être câblés : filtre en langage naturel, « Corriger » dans l'erreur SQL, notification « Annuler », groupes repliables de l'éditeur SQL.
- Aucun changement côté Go, sauf ce qu'exige le contenu de `internal/console/dist` (noms de fichiers, en-tête CSP si une valeur change).
- Pas de thème clair.
- Pas de galerie de composants livrée dans la console : la planche HTML suffit comme référence.

## 4. Anti-objectifs

- **Un trait de couleur sur un élément actif**, où que ce soit (règle du porteur, 2026-11-15) : barre latérale, liste des tables, onglets, menus, cartes de choix, radios. L'actif se lit à son fond (`surface-3`) et à son texte (`t1`). Seuls l'anneau `:focus-visible` et la confirmation « Copié » portent du vert.
- **Une couleur écrite en dur** dans un composant ou une page (`bg-[#123456]`, `style={{ color: … }}`). Toutes les couleurs passent par les jetons. Exception : la coloration syntaxique, comme aujourd'hui.
- **Un test de comportement affaibli pour passer au vert.** On peut changer la façon dont un test trouve un élément (rôle, libellé plutôt que classe). On ne change pas ce qu'il vérifie.
- **Une régression d'accessibilité** : contraste du texte d'au moins 4,5:1 (`t3` = #8f8f8f sur `bg-alt` = 5,3:1), rôles ARIA conservés, navigation au clavier conservée (menus, palette, grille, onglets).
- **Une console plus lourde ou plus bavarde** : pas de chargement depuis un CDN (la CSP l'interdit), pas de nouvelle requête régulière.

## 5. Contraintes

- Le build écrit dans `internal/console/dist`, embarqué par `//go:embed`. `dist/.gitkeep` doit survivre (greffon `keepGitkeep` de `vite.config.ts`).
- La CI lance `npm ci`, `npm run lint`, `npm test` et `npm run build` dans `web/`. Les quatre doivent passer à chaque étape fusionnable.
- Icônes : `lucide-react`, déjà installé (16 px, trait 1,5).
- Sous 720 px de large, l'en-tête garde le comportement testé aujourd'hui : Connect et Recherche en icônes seules, nom du sélecteur caché à l'œil mais lu par les lecteurs d'écran.
- Dépendances ajoutées : `tailwindcss` et `@tailwindcss/vite`, plus `clsx` et `tailwind-merge` pour une fonction `cn()` qui fusionne les classes passées à un composant. Rien d'autre, notamment ni Radix ni shadcn.

## 6. Approches envisagées

1. **Migration progressive sur une branche (retenue).** Tailwind est installé à côté de `styles.css`. On écrit d'abord les jetons et `ui/`, puis on migre zone par zone : coque, projets et création, accueil d'une base, explorateur, SQL, santé, comptes et réglages, Connect, serveur. Chaque zone migrée retire sa section de `styles.css`, et la feuille disparaît à la fin. Tests et build restent verts à chaque étape, et les zones indépendantes peuvent avancer en parallèle une fois `ui/` en place.
2. **Tout réécrire d'un coup.** On supprime `styles.css` dès le départ et on reconstruit tout. C'est plus simple sur le papier, mais rien ne fonctionne avant la toute fin et une régression devient difficile à localiser.
3. **Partir de shadcn/ui et Radix.** On gagnerait des composants prêts à l'emploi, mais il faudrait de nouvelles dépendances lourdes, un style à défaire pour revenir à la planche, et la logique d'accessibilité déjà écrite et testée (menus, palette, fenêtres) serait remplacée. Écartée.

## 7. Garde-fous de design, réécrits

`src/styles.test.tsx` lit aujourd'hui le CSS. Il est remplacé par des tests qui vérifient la même chose sur la nouvelle source :

- **Jetons** : dans `index.css`, les surfaces s'éclaircissent de `bg-alt` vers `surface-3` et les filets se renforcent de `line` vers `line-3`.
- **Aucune couleur en dur** : un test parcourt `src/**/*.tsx` et refuse les valeurs arbitraires de couleur (`-[#…]`, `rgb(`, `hsl(`), sauf la coloration syntaxique.
- **Actif sans trait de couleur** : les classes des états actifs (`aria-selected`, `aria-current`, `aria-pressed`, `aria-checked`, `data-active`, variantes `on` ou `selected`) des composants `ui/` ne contiennent ni `border-brand|warn|err`, ni `ring-*` coloré, ni `outline-*` coloré, ni `shadow-*` coloré, ni `decoration-*` coloré. Le test est vérifié sur un cas fautif fabriqué.
- **Bandeaux de mise à jour et alertes** : ni bord ni ombre. L'état se lit au fond et au texte.
- **Boutons** : chaque rôle a un survol, un appui, un focus et un état désactivé. `aria-disabled` coupe le survol et l'appui. Le danger plein désactivé reste lisible.
- **Mouvement réduit** : transitions et animations coupées.
- **En-tête étroit** : le comportement sous 720 px est vérifié sur le rendu (classes `max-[720px]:…` présentes) et non plus sur une règle CSS.
- **Page Services** : une ligne occupe toute la carte (le test de régression du 2026-11-16 est conservé).

## 8. Vérification

- `npm run lint`, `npm test`, `npm run build`, puis `go build ./...` et `go test ./internal/console/...`.
- **Contrôle visuel** : captures en Chromium headless de chaque page, sur la console de développement (`npm run dev` qui passe par le proxy vers `127.0.0.1:7400`) ou sur des données de test, comparées à la planche.
- `deploy/e2e/console.mjs` sur la VM de test si elle est disponible. Il compte aussi les requêtes `/api/v1` sur 20 s, ce qui vérifie qu'aucun appel régulier n'a été ajouté.

## 9. Précisions (choix faits pendant la relecture)

- **Fil d'Ariane** : la console ne gère qu'un serveur. Le morceau « serveur » est donc un lien vers `/serveur`, sans flèches de sélecteur. Seul le morceau « base » est un sélecteur, celui d'aujourd'hui (`BaseSwitcher`).
- **Explorateur** : les onglets existent déjà (`pages/explorer/tabs.ts`, avec aperçu et épinglage) et ne prennent que la nouvelle présentation. La création de table n'existe pas : le bouton « Nouvelle table » de la planche n'est pas affiché. Le sélecteur de schéma et la recherche reprennent ce qui existe.
- **Barre latérale** : les titres de groupe disparaissent à l'écran, mais chaque groupe garde un nom accessible (`aria-label`). La clé `localStorage` du repli est conservée.
- **Pages absentes de la planche** (serveur, santé, sauvegardes, comptes, réglages, nouvelle base, connexion, état du serveur) : décision du porteur le 2026-11-16, elles **gardent leur disposition actuelle** et sont habillées des nouveaux composants et jetons. La coque, l'accueil d'une base et l'explorateur suivent la disposition de la planche.
- **Pas de style en ligne** : la CSP de production (`style-src 'self'`) refuse les attributs `style`. Tout passe par des classes, y compris les largeurs de la grille, comme aujourd'hui.

## 10. Laissé à celui qui construit

- Le découpage exact des fichiers de `ui/` et les noms des props, tant qu'ils couvrent la planche.
- Garder ou non les noms de fichiers des pages : la réécriture porte sur leur rendu, pas sur leur emplacement.
- L'exposition des variantes : des objets de correspondance simples (rôle → classes) suffisent, sans bibliothèque de variantes.
