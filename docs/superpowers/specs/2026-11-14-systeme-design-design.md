# Système de design de la console

Statut : maquette validée par le porteur le 2026-11-14 (« c'est bien comme ça »). Aucune règle de sécurité ne change ; aucune fonction nouvelle.

## 1. Pourquoi

Le porteur trouve la console « vachement en plat » : « il n'y a pas de vraie réflexion sur l'UI ». La mesure du fichier de styles (`web/src/styles.css`, 742 lignes) le confirme. La console n'a jamais eu de système, les styles se sont ajoutés écran par écran :

- aucun état de survol, d'appui ni de focus sur `.btn` : cliquer ne produit aucun retour visuel ;
- six variantes de bouton empilées (`solid`, `pri`, `danger`, `on`, `icon`, `xbtn`, plus des classes locales) sans règle d'usage ;
- 9 arrondis différents, 10 tailles de texte, 29 couleurs écrites en dur ;
- sept gris presque identiques (`#141414` à `#2e2e2e`) : fond, cartes et fenêtres ne se distinguent pas.

Maquette de référence : `docs/design/maquettes/systeme-design.html`. Elle fait foi pour le rendu et les états ; ses données (base `verif10`, tailles) sont inventées. Là où ses valeurs s'écartent des échelles du § 5.1 (12,5 px, 13,5 px…), l'échelle gagne *(choix de l'assistant : l'écart est invisible, l'échelle est ce qui met fin au désordre)*.

## 2. Objectifs

- Une seule grammaire visuelle pour toute la console : surfaces, ombres, texte, arrondis, tailles.
- Des boutons qui ont un sens (un rôle = une apparence) et qui réagissent (survol, appui, focus, désactivé).
- On voit ce qui est posé sur quoi : fond, carte, fenêtre.
- Chaque écran existant passe au nouveau système, sans changer ce qu'il fait.

## 3. Non-objectifs

- Mode clair.
- Nouvelle navigation, nouvelles pages, nouvelles fonctions. La disposition des écrans ne change pas, sauf la fenêtre de suppression (§ 5.5).
- Changer les textes, hors fenêtre de suppression.
- Bibliothèque de composants ou framework CSS.

**Anti-objectifs** (échec même si « ça marche ») : effets gadget (dégradés partout, flou, animations décoratives) ; une console plus lente ; une page qui charge une ressource externe (police, script) — la console reste autonome et privée.

## 4. Approches considérées

- **Jetons et composants dans le fichier de styles existant, écran par écran (retenu).** On pose d'abord les jetons et les composants communs ; toute la console change d'un coup. Puis on passe chaque écran pour retirer les valeurs en dur et les variantes locales. Pas de dépendance, chaque étape se livre et se teste seule.
- **Adopter une bibliothèque (Tailwind, shadcn, Radix).** Écarté : nouvelles dépendances, réécriture de chaque composant, et un look générique que le porteur reproche déjà.
- **CSS par composant (modules).** Écarté : gros déplacement de code sans gain visible pour le porteur ; peut venir plus tard.

## 5. Ce qui est décidé

### 5.1 Jetons

Valeurs exactes : celles de `:root` dans la maquette.

- **Surfaces**, du fond vers l'avant : `s0` fond de page, `s1` cartes et barre latérale, `s2` fenêtres, panneaux et menus (toujours avec une ombre), `s3` contrôles, `s4` contrôle survolé.
- **Bords** en blanc transparent (`b1` séparateurs, `b2` contrôles et fenêtres, `b3` survol) : ils s'adaptent à la surface.
- **Texte** : `t1` principal, `t2` secondaire, `t3` discret. Les trois tiennent au moins 4,5:1 sur `s0` à `s3` *(choix de l'assistant : `t3` de la maquette, `#85858d`, ne fait que 4,2:1 sur `s3` ; il est éclairci juste assez)*.
- **Couleurs de sens** : vert (`ok`, l'accent Basalith, inchangé), rouge (`err`), orange (`warn`). Chacune avec repos, survol, appui, une version douce (fond teinté) et une ligne (contour).
- **Ombres** : trois niveaux (`e1` contrôles et cartes, `e2` menus, `e3` fenêtres), plus le reflet haut des contrôles.
- **Arrondis** : 6 px contrôles, 10 px cartes, 14 px fenêtres et panneaux. Seule exception : les pastilles, entièrement arrondies.
- **Tailles de texte** : 22 titre de page et grands chiffres des tuiles, 16 titre de carte ou de fenêtre, 14 texte, 13 contrôles, 12 légendes, 11 pour les étiquettes en capitales espacées (seule taille sous 12 px, comme dans la maquette). La maquette elle-même (page de documentation) a ses propres titres de 28 et 20 px, hors console.
- **Mouvement** : 120 ms pour les couleurs, 80 ms pour l'appui ; rien quand `prefers-reduced-motion` est actif.
- Polices : celles du système, comme aujourd'hui (aucun téléchargement).

Règle : hors du bloc de jetons, plus aucune couleur, ombre ou arrondi en dur dans les styles. Une recherche dans le fichier le vérifie à la fin de chaque écran. Les teintes de la maquette encore en dur (blanc sur rouge, survol de ligne, pied de fenêtre, contour d'une tuile en alerte, dégradé du logo) deviennent des jetons. Exemptés de la recherche : les palettes de la coloration syntaxique (`--syn-*`, déjà des jetons) et des graphiques, qui gardent leurs couleurs actuelles mais passent par des jetons quand c'est direct.

La tuile en alerte est teintée à plat (fond doux de sa couleur, contour de sa couleur), sans dégradé *(choix de l'assistant : l'anti-objectif « pas de dégradés » l'emporte sur la maquette)*. Le seul dégradé de la console reste celui du logo.

### 5.2 Boutons

Trois tailles : petit 28 px, moyen 32 px (défaut), grand 40 px. Les boutons à icône seule sont carrés, avec un nom accessible. Icônes lucide en 16 px.

Cinq rôles, avec les états de la maquette (repos, survol, appui, focus clavier, désactivé) :

| Rôle | Usage | Remplace |
|---|---|---|
| Principal (vert plein) | **une seule** action par zone (Connect, Créer, J'ai copié) | `solid`, `pri` |
| Secondaire | le défaut (Copier, Ouvrir SQL, Annuler en pied de fenêtre) | `btn` seul |
| Discret (sans fond) | fermer, actions de ligne, « Tout voir » | `xbtn`, croix |
| Danger contour | ouvre une confirmation, ne détruit rien | `danger` |
| Danger plein | détruit, seulement après confirmation | `del-go` |

- Survol : le fond s'éclaircit. Appui : le bouton s'enfonce d'un pixel. Focus clavier : anneau vert de 2 px, décalé de 2 px.
- Désactivé : opacité réduite et curseur « interdit ». Exception : le danger plein désactivé garde un texte lisible (fond rouge doux, contour rouge, texte rose).
- État sélectionné (onglets, bascules, `on` aujourd'hui) : fond `s4`, bord `b3`, texte `t1`, reflet haut ; il se distingue du survol par le bord *(choix de l'assistant : la maquette n'en montre pas)*.
- Là où un écran a deux boutons verts, le moins important passe en secondaire.
- Copie réussie : le bouton passe en contour vert avec « Copié » pendant 1,5 s (comportement actuel de `useCopy`, nouveau rendu).

### 5.3 Champs

Fond `s0`, bord `b2`, légère ombre intérieure ; bord `b3` au survol ; au focus, bord vert et halo vert doux. Valeurs saisies techniques (noms, SQL, URL) en monospace.

### 5.4 Surfaces de l'application

- Barre latérale en `s1`, page en `s0`. L'entrée active est sur `s3`, avec un trait vert à gauche ; les entrées réagissent au survol.
- Cartes et tuiles en `s1`, bord `b1`, ombre `e1`.
- Fenêtres, panneau Connect, palette ⌘K, menus : `s2`, bord `b2`, ombre `e2` ou `e3`.
- Statut d'une base : une pastille colorée (point et libellé) à côté de son nom. Une tuile en alerte est teintée de sa couleur, au lieu d'un simple point.
- Lignes de tableau : léger fond au survol quand elles sont cliquables.

### 5.5 Fenêtre de suppression d'une base

Elle remplace celle de la branche `feat/connect-lien-reglages`, qui est fusionnée avant ce chantier *(choix de l'assistant : elle corrige déjà le libellé en majuscules et ajoute « Copier le nom », sur lesquels on construit)*.

- En-tête : icône poubelle sur pastille rouge douce, « Supprimer `<nom>` ? », sous-titre « C'est définitif. Rien ne pourra être restauré depuis la console. », croix discrète.
- Ce qui sera perdu, en liste : la base avec son nombre de tables et sa taille, que Réglages connaît déjà (`project.tables`, `project.sizeBytes`) et passe à la fenêtre ; si le nombre de tables est inconnu (`tablesUnknown`) ou si l'appelant ne les fournit pas, la ligne dit seulement « La base et toutes ses données », son rôle et son accès migrations, les connexions ouvertes coupées tout de suite.
- La case « Garder les sauvegardes 14 jours », avec leur dossier, quand la base a des sauvegardes (comportement actuel).
- « Pour confirmer, tape `<nom>` ci-dessous » : le nom est une pastille ; un clic le copie (même mécanisme que les autres copies, qui marche aussi en HTTP simple).
- Le champ, puis une ligne d'aide : « Le bouton s'active quand le nom est exact. », « Ce n'est pas encore le nom exact. », puis « Nom exact : la suppression est possible. ».
- Pied : « Annuler » (secondaire) et « Supprimer la base » (danger plein), à droite, Annuler à gauche du bouton dangereux.

### 5.6 Ordre de passage

1. Jetons, boutons, champs, fenêtres et pastilles : toute la console change d'apparence d'un coup.
2. La fenêtre de suppression (§ 5.5).
3. Coque : barre latérale, en-tête, palette ⌘K, sélecteur de base.
4. Accueil d'une base et page des projets.
5. Explorateur de tables et éditeur SQL.
6. Panneau Connect, Réglages, Sauvegardes, Activité, Erreurs, Requêtes lentes, État du serveur, Connexion (login), Nouvelle base.

Chaque écran : ses valeurs en dur et ses variantes locales disparaissent au profit des jetons et des composants communs.

## 6. Laissé au constructeur

- Le nom des classes et des jetons CSS, et le passage des anciens noms (alias temporaires ou remplacement direct). Renommer des classes est permis, et les tests qui les visent sont mis à jour ; ceux qui cherchent par rôle et par nom ne changent pas.
- Le découpage du fichier de styles, s'il aide.
- Les ajustements d'un écran que la maquette ne montre pas, dans l'esprit des § 5.1 à 5.4.
- Les tests : les tests existants restent verts ; les libellés qui changent (fenêtre de suppression) sont mis à jour ; ajouter un test pour la pastille qui copie le nom et pour la ligne d'aide.
- La vérification visuelle : une capture de chaque écran, avant et après, prise à la main dans le navigateur sur la console de développement et comparée à la maquette. Pas de capture automatisée *(choix de l'assistant : une journée de plus pour un chantier qui ne se répète pas)*.
