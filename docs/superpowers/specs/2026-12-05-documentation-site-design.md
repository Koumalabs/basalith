# Documentation sur le site

## Intention

Le lien « Docs » du site (en-tête et pied de page) ouvre aujourd'hui
`docs/installation.md` sur GitHub, et le README renvoie vers les mêmes
fichiers. Le propriétaire trouve ça gênant : la documentation doit se lire
directement sur basalith.dev, comme celle d'un vrai produit.

Il a choisi une **réécriture** (option B), pas une simple mise en page de
l'existant : un parcours de démarrage rapide, des guides par tâche, une
référence et un dépannage, au niveau de la documentation de Neon ou de
Supabase.

**Pour qui :** le même lecteur que le site, un développeur qui connaît le
serverless et installe Basalith sur un VPS ; puis le même développeur trois
mois plus tard, qui cherche comment ajouter un domaine ou pourquoi une mise à
jour a échoué.

## Objectifs

- Toute la documentation utilisateur se lit sur `basalith.dev/docs/`, avec
  navigation latérale, sommaire de page, recherche, pages précédente et
  suivante, adresses stables.
- Un nouveau venu passe de « VPS vierge » à « app Vercel connectée » en
  suivant une seule page.
- Chaque tâche courante a sa page, qui se suffit à elle-même.
- La référence des commandes ne peut pas mentir : elle est générée depuis la
  CLI, et un test échoue si elle est en retard.
- Une seule source : le Markdown de la documentation vit dans `site/`, plus
  de copie dans `docs/`.

## Non-objectifs

- Pas de traduction : la documentation est en anglais, comme le reste du
  projet public.
- Pas de documentation de contribution sur le site (`CONTRIBUTING.md`,
  `CLA.md` restent sur GitHub), ni des fichiers internes (`docs/verify-*.md`,
  `docs/release.md`, `docs/superpowers/`).
- Pas de versions multiples de la documentation.
- `SECURITY.md` reste sur GitHub (politique de signalement) ; le lien
  « Security » du pied de page ne change pas.

## Anti-objectifs

- Une documentation qui affirme une commande, une option, un message ou un
  comportement que le code n'a pas. Tout ce qui est écrit est vérifié dans
  le code ou dans les documents actuels, eux-mêmes vérifiés sur des serveurs
  réels.
- Perdre une information des documents actuels : chaque section de
  `installation.md` et `troubleshooting.md` doit retrouver une place.
- Un thème générique qui ne ressemble pas au site : mêmes polices, mêmes
  couleurs, même logo.
- Du trafic continu ou des scripts tiers (règle des projets : mesurer le
  trafic après la mise en ligne).

## Approches

1. **Starlight** (thème de documentation officiel d'Astro) intégré au site
   existant. Recherche (Pagefind, statique), navigation, sommaire, mobile et
   accessibilité fournis. Habillage par variables CSS. Choisi : le site est
   déjà en Astro 7, Starlight 0.43 le prend en charge.
2. Mise en page maison avec les collections de contenu d'Astro : contrôle
   total du rendu, mais recherche, navigation mobile et sommaire à écrire et
   à tester. Écarté : beaucoup de travail pour le même résultat.
3. Outil séparé (Docusaurus, Mintlify) sur un sous-domaine : deux sites à
   maintenir, un service tiers pour Mintlify. Écarté.

## Structure

Adresses sous `/docs/` (fichiers dans `site/src/content/docs/docs/`) :

- `/docs/` : présentation (ce que fait Basalith, comment c'est construit :
  Postgres, PgBouncer, TLS, console locale, sauvegardes ; ce que ça ne fait
  pas) et liens vers la suite.
- **Get started**
  - `getting-started/requirements` : serveur, domaine ou non, ports chez
    l'hébergeur, accès de secours.
  - `getting-started/quickstart` : de l'installation à une app Vercel
    connectée, en une page.
- **Guides**
  - `guides/connect-an-app` : adresses de connexion, mode transaction et ce
    qu'il ne garde pas, TLS, exemples (variables d'environnement Vercel,
    Prisma, Drizzle, node-postgres).
  - `guides/restricted-accounts`
  - `guides/console` : tunnel SSH, se repérer, comptes administrateurs.
  - `guides/without-a-domain`
  - `guides/private-network` (Tailscale, WireGuard…)
  - `guides/add-a-domain`
  - `guides/backups-and-restore`
  - `guides/updates` : `basalith upgrade` et mises à jour de sécurité.
  - `guides/pool-settings`
  - `guides/alerts`
  - `guides/alongside-other-services` : modules, Nginx, rechargement du
    certificat, pare-feu, changer d'état après installation.
  - `guides/uninstall`
- **Reference**
  - `reference/cli` : générée depuis l'arbre des commandes cobra.
- **Troubleshooting** : le contenu de `troubleshooting.md`, découpé par
  moment (avant l'installation et vérifications ; étapes de l'installation ;
  après l'installation). Les titres restent les messages ou situations,
  pour qu'une recherche du message tombe dessus.

Le découpage exact des guides peut bouger si une page devient trop courte ou
trop longue ; la règle est une page par tâche.

## Décisions techniques

- `@astrojs/starlight` et `starlight-links-validator` (le build échoue sur
  un lien interne cassé), versions épinglées.
- Habillage : polices Instrument Sans et JetBrains Mono, couleurs de
  `tokens.css`, accent olivine, logo galet. Thème sombre seul, comme le
  site (le sélecteur de thème est retiré).
- Tant que `LAUNCHED` est faux, les pages portent `noindex` comme le reste
  (l'en-tête Vercel le fait déjà pour tout le site).
- La page 404 de Starlight devient celle du site.
- Référence CLI : un petit programme Go sans dépendance nouvelle
  (`internal/clidoc`) parcourt `cli.NewRootCommand` et écrit
  `reference/cli.md` ; un test Go compare le fichier commité à la sortie.
- Garde : un test Go vérifie que chaque `basalith <commande>` cité dans un
  bloc de code de la documentation existe dans l'arbre cobra.
- Liens : « Docs » de l'en-tête et du pied de page vers `/docs/` ; README,
  `CONTRIBUTING.md`, modèle de pull request, `CHANGELOG.md`,
  `deploy/e2e/README.md`, `docs/release.md` pointent vers
  `https://basalith.dev/docs/...`. `docs/installation.md` et
  `docs/troubleshooting.md` sont supprimés.

## Laissé au constructeur

- Le texte de chaque page, à partir des documents actuels et du code.
- L'ordre exact dans la barre latérale à l'intérieur de chaque groupe.
