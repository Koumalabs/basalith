# Site vitrine de Basalith

## Intention

Le dépôt est branché sur Vercel, mais ce qui s'y construit est la console
(`web/`) : elle sort dans `internal/console/dist` et n'a de sens que devant
l'API d'un serveur Basalith. Le build échoue (« No Output Directory named
"dist" »), et même réparé il ne montrerait qu'une page de connexion inutile.

Le propriétaire veut à la place un **site vitrine** pour le projet, déployé
par Vercel depuis le dépôt.

**Pour qui :** un développeur qui hésite entre Basalith et un Postgres
hébergé, Neon ou Supabase. Il connaît le serverless (Vercel, Prisma,
Drizzle) et se demande pourquoi gérer son propre serveur. Le site lui répond
honnêtement, en moins d'une minute, et lui donne envie d'essayer sur un VPS.

**Quand :** le site est construit **prêt pour le lancement**. Il est mis en
ligne tout de suite sur l'adresse Vercel, caché des moteurs de recherche, et
devient public le jour de la première publication (dépôt public, release
signée, domaine choisi).

## Objectifs

- Une page en anglais qui présente Basalith au développeur décrit ci-dessus,
  dans l'identité de la console.
- Une comparaison avec Neon et Supabase **interactive et honnête** : le
  visiteur coche ce qui compte pour lui, les trois produits se réordonnent,
  et Basalith ne gagne que quand il le mérite.
- L'open source mis en avant comme argument à part entière.
- `/install.sh` sur le domaine du site sert toujours le script de la
  dernière publication, sans copie à tenir à jour.
- Une page légère : aucun pisteur, aucun cookie, polices servies par le site.

## Hors champ

- La documentation sur le site : les liens « Docs » pointent vers les
  fichiers du dépôt sur GitHub (`docs/installation.md`…).
- Un blog, une liste d'attente, un formulaire, une version française.
- Les statistiques de visite (même sans cookie) : pas pour cette version.
- La console de démonstration en ligne.

## Ce qui ferait de ce site un échec, même s'il marche

- Une comparaison flatteuse ou fausse : un développeur la vérifie en deux
  minutes et ne revient pas. Chaque verdict sur Neon et Supabase doit être
  vérifiable sur leurs pages publiques, à la date indiquée sur le site.
- Un site lourd (gros JavaScript, polices chargées depuis Google) : il
  contredirait « léger, à toi, sans pisteur ».
- Une promesse que le produit ne tient pas (télémétrie, sauvegardes hors du
  serveur, retour à un instant précis…).

## Contraintes

- **Langue** : anglais, comme tout le projet depuis le passage en anglais
  (le garde `internal/frenchguard` lit tout le dépôt).
- **Identité** : celle de la console (`web/src/index.css`) : fond basalte
  `#15171a`, surfaces `#1b1e22` / `#22262b`, lignes `#252a2f` / `#30363c`,
  textes `#e8eaec` / `#a9b0b7` / `#8a929a` / `#555c63`, olivine `#a3c27a`
  comme seule couleur d'accent, jaune `#e0b64a` pour « en partie ».
  Polices Instrument Sans (texte) et JetBrains Mono (commandes et terminal
  seulement). Logo : le galet (`docs/design/logo/`, généré par
  `docs/design/assets/generate.py`). Favicon, icônes et image d'aperçu
  existent déjà dans `docs/design/assets/site/`.
- **Règles du propriétaire** : aucun emoji ni pictogramme Unicode (coches,
  ronds, flèches : des icônes SVG) ; aucun liseré de couleur sur le bord
  d'un élément ; pas de libellés en majuscules espacées ; pas de « → »
  ajouté aux liens.
- **Polices** : servies par le site (paquets `@fontsource`, comme la
  console), jamais depuis Google Fonts : ce serait une requête vers un tiers
  avec l'adresse IP du visiteur.
- **Logos de Neon et Supabase** : ceux de Simple Icons (CC0), dans leurs
  couleurs (`#00E599`, `#3FCF8E`), copiés dans le dépôt, utilisés seulement
  pour nommer les produits comparés.
- **Accessibilité** : navigable au clavier, focus visible, contrastes
  suffisants, `prefers-reduced-motion` respecté (aucune animation alors),
  la comparaison lisible par un lecteur d'écran (`aria-live`).
- **Responsive** jusqu'au mobile (375 px).

## Approches considérées

1. **HTML et CSS à la main** dans `site/` : aucune dépendance, aucun build.
   Simple, mais les parties communes se recopient si le site grandit.
2. **Astro dans `site/`** : composants, Markdown possible plus tard, et du
   HTML statique en sortie, avec du JavaScript seulement là où il sert (la
   comparaison). En échange : une chaîne npm de plus à tenir à jour.
3. **Réutiliser la pile de la console** (Vite, React, Tailwind) : partage
   des composants, mais du React envoyé pour une page qui n'en a pas besoin,
   et un site lié au build de la console. Écartée.

**Choix du propriétaire : Astro (2).** Il garde la porte ouverte à
plusieurs pages et à la doc, tout en sortant une page statique.

## Ce qui a été décidé

### Avant le lancement

Choix du propriétaire : la page montre la commande et les liens GitHub
**comme s'ils marchaient**, sans mode « pré-lancement ». Tant que le dépôt
est privé et sans release, `/install.sh` répond 404 et les liens vers
GitHub mènent à une page introuvable pour un visiteur : c'est accepté,
puisque le site n'est pas annoncé et pas indexé. Ce qui le cache d'ici là :
l'en-tête `X-Robots-Tag: noindex`, une balise
`<meta name="robots" content="noindex">`, un `robots.txt` qui interdit
tout, et pas de sitemap.

**Liste du lancement** (à écrire dans `docs/release.md`, section dédiée au
site) : retirer ces trois protections ; remplacer le domaine d'exemple par
le vrai (valeur unique, voir Hébergement) ; brancher ce domaine sur le
projet Vercel ; ajouter un sitemap ; vérifier que `/install.sh` sert bien
le script de la dernière release.

### Hébergement

- Projet Astro dans `site/`, sortie statique dans `site/dist` (sortie par
  défaut d'Astro).
- Sur Vercel, le **Root Directory du projet passe à `site`** : réglage du
  projet Vercel, à faire par le propriétaire (le dépôt ne peut pas le
  porter). Le build actuel de `web/` disparaît avec ce réglage.
- `site/vercel.json` porte :
  - la redirection `/install.sh` (302) vers
    `https://github.com/Koumalabs/basalith/releases/latest/download/install.sh`.
    Chaque publication joint déjà `install.sh` à sa release
    (`.goreleaser.yaml`, `extra_files`), avec `@MIN_VERSION@` remplacé :
    la redirection sert donc toujours la bonne copie, et `curl -fsSL`
    suit les redirections ;
  - l'en-tête `X-Robots-Tag: noindex` tant que le site n'est pas lancé.
- Le domaine du site n'est pas choisi. La commande affichée utilise une
  valeur unique, définie à un seul endroit du code du site, à remplacer au
  lancement (aujourd'hui l'exemple `get.basalith.dev`). La même valeur sert
  au `site` d'Astro (URL canoniques, image d'aperçu) une fois le site
  lancé. Avant le lancement, la page n'a pas d'URL canonique, et l'image
  d'aperçu prend l'adresse que Vercel donne au déploiement de production
  (`VERCEL_PROJECT_PRODUCTION_URL`), pour que l'aperçu des liens partagés
  pendant cette période fonctionne.

### La page, de haut en bas

Maquette validée : `docs/design/maquettes/site-vitrine-v3.html`. **Elle est
la référence pour les textes et la mise en page** (les textes complets des
six points, des trois étapes et des réponses de la FAQ y sont) ; le
contenu ci-dessous en reprend l'essentiel. La règle « la doc a raison »
s'applique à ses textes : tout écart avec `README.md` ou
`docs/installation.md` est corrigé sur le site, et signalé au propriétaire
dans le compte rendu de construction.

1. **En-tête** : galet et « basalith » ; liens Compare, Open source, FAQ,
   Docs (GitHub), GitHub.
2. **Ouverture** (le point fort de la page, la seule animation non
   déclenchée par le visiteur) :
   - titre : « Postgres for your serverless apps, on a server you own. » ;
   - sous-titre : « One command turns a blank VPS into Postgres with a
     pooler, TLS, backups and a web console. It checks everything before it
     changes anything. » ;
   - la commande `curl -fsSL https://<domaine>/install.sh | sh` avec un
     bouton « Copy » (qui devient « Copied ») ;
   - « Ubuntu or Debian, 1 GB of RAM. Free and open source (AGPL-3.0). » ;
   - à droite, un terminal `sudo basalith install` où les vérifications
     puis les étapes apparaissent une à une (System, Ports, Docker, DNS,
     Port 80, Pooler port ; puis Postgres 18, PgBouncer, Certificate,
     Backups en cours avec un curseur). Les textes suivent ceux du vrai
     installateur (`internal/install`, `internal/tui`), raccourcis.
3. **« Why not Neon or Supabase? »** : le tri (détails plus bas).
4. **« Open source, all of it. »** : AGPL-3.0, un seul dépôt public, pas de
   compte, pas de télémétrie (le serveur ne contacte l'extérieur que pour
   vérifier les mises à jour signées : vérifié dans le code le
   2026-12-05) ; bouton « Read the code on GitHub » ; trois points : « Read
   it before it runs as root », « Your server does not need us », « Change
   it, send it back ».
5. **« Everything a serverless app needs from Postgres »** : six points en
   deux colonnes (pooler, TLS, console, sauvegardes et alertes, mises à
   jour avec retour arrière, protection), chacun avec un détail réel.
6. **« From a blank VPS to a DATABASE_URL »** : trois étapes numérotées
   (c'est une vraie séquence) : la commande, les vérifications, l'URL.
7. **Questions** (`<details>`) : Vercel/Netlify/Workers ; faut-il un
   domaine ; taille du serveur ; une mise à jour qui casse ; rester hors
   d'Internet (Tailscale, WireGuard) ; « Is it really free? » (AGPL, et le
   contrat de contribution qui permet aussi au projet de proposer Basalith
   sous d'autres conditions, par exemple hébergé).
8. **Rappel final** : « Try it on a $5 VPS. » et la commande.
9. **Pied de page** : licence, GitHub, Docs, Security (`SECURITY.md`),
   Legal notice (`/legal`).

Chaque affirmation sur Basalith doit correspondre à la doc
(`README.md`, `docs/installation.md`) à la date de construction ; en cas
d'écart, la doc a raison et le texte du site change.

### Mentions légales

Choix du propriétaire : une page `/legal`, reliée depuis le pied de page
(« Legal notice »), conforme à la LCEN pour un site édité par un
professionnel français. **Aucune donnée de l'éditeur n'est écrite dans le
dépôt** : elles viennent de variables d'environnement du projet Vercel, lues
au build, que le propriétaire remplit lui-même (le dépôt deviendra public,
et `docs/release.md` prévoit d'en retirer son nom).

- Variables (toutes obligatoires au build de production ; le build échoue
  avec un message clair s'il en manque une ; en local, des valeurs
  d'exemple évidentes) : nom de l'éditeur et forme (entrepreneur
  individuel), nom commercial, SIREN, adresse, e-mail de contact, directeur
  de la publication.
- L'hébergeur (Vercel Inc., avec son adresse et son contact publics) est
  écrit en clair : ce n'est pas une donnée du propriétaire. Le constructeur
  vérifie l'adresse sur le site de Vercel.
- Un paragraphe « Personal data » : le site ne pose aucun cookie et ne
  collecte rien ; l'hébergeur garde des journaux techniques (adresse IP),
  comme tout hébergeur ; le contact pour toute question est l'e-mail de
  l'éditeur.
- La page est en anglais comme le reste. Le constructeur s'appuie sur le
  skill `mentions-legales` pour la liste exacte des mentions.
- Ajouter à la liste du lancement : vérifier que les variables sont
  remplies sur le projet Vercel et que `/legal` les affiche.

### Le tri comparatif

- À gauche, huit critères à cocher, chacun avec une ligne d'explication.
  Cochés au départ : prix fixe, données sur mon serveur, tout le code open
  source.

  | Critère | Basalith | Neon | Supabase |
  |---|---|---|---|
  | A fixed monthly price | oui : ton VPS | en partie : offres + usage | en partie : offres + usage |
  | Data on a server I control | oui | non : leur cloud | en partie : leur cloud, ou auto-hébergé |
  | All the code open source | oui : AGPL-3.0, tout | en partie : cœur open source | oui : open source, auto-hébergeable |
  | A database branch per pull request | non | oui | en partie : offres payantes |
  | Scales to zero when idle | non | oui | non |
  | Restore to any minute | non : une sauvegarde par nuit | oui | en partie : en option |
  | Auth, storage and realtime | non : Postgres seul | non | oui |
  | No server to look after | en partie : c'est toi, les mises à jour s'installent seules | oui | oui |

- **Les colonnes Neon et Supabase sont des hypothèses à vérifier** sur
  leurs pages publiques (tarifs, fonctionnalités, licences) avant la mise
  en ligne. Le constructeur note, pour chaque case, l'URL de la source et
  la date, dans le fichier de données. Si une case est fausse, elle change,
  même si Basalith y perd. Les critères cochés au départ restent ceux-là ;
  si la vérification fait perdre la première place à Basalith dans cet état
  de départ, le constructeur le signale au propriétaire avant la mise en
  ligne, sans changer les critères.
- Score : oui = 1, en partie = 0,5, non = 0, sur les critères cochés. Les
  trois cartes se classent par score (égalité : ordre Basalith, Neon,
  Supabase), avec un glissement animé (désactivé avec
  `prefers-reduced-motion`). Chaque carte montre son logo, son score
  (« 3 of 3 », « 1.5 of 3 » : un chiffre après la virgule seulement pour
  les demi-points), une barre, et le verdict de chaque critère coché
  (icônes SVG : coche olivine, trait jaune, croix grise). « Best match » va
  au premier **seulement si son score est strictement supérieur à celui du
  deuxième** ; dès que la première place est partagée, aucun badge.
  Aucun critère coché : « Tick what matters to you. »
- Sous le tri : « Based on the public pages of Neon and Supabase in
  <mois année>. Plans change: check theirs before you decide. », avec la
  date réelle de la vérification.
- **Sans JavaScript**, la section reste utile : les trois cartes
  s'affichent avec les verdicts des critères cochés par défaut.
- Les données vivent dans un seul fichier typé du site, à côté de leur
  logique de classement, testée.

## Laissé au constructeur

- `site/node_modules` et `site/dist` dans `.gitignore` : `internal/frenchguard`
  ne lit que les fichiers suivis par git. Les textes du site doivent passer
  le garde.

- L'organisation des composants Astro et des fichiers dans `site/`.
- La forme exacte de l'animation du terminal, dans l'esprit de la maquette.
- Le test du classement et de la page (outil et forme), et la vérification
  dans la CI que `site/` se construit.
- L'ajout de `site/` à Dependabot (npm).
- Les métadonnées (titre, description, image d'aperçu, favicon depuis
  `docs/design/assets/site/`).
