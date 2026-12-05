# Santé d'une base, façon observabilité : design

Date : 2026-11-17. Maquette validée par le porteur :
`.superpowers/brainstorm/25374-1794870242/content/sante-v1.html` (copiée dans
`docs/design/maquettes/sante-v1.html`).

## Intention

La page Santé est jugée « grossière » : un grand bandeau ambre, des cartes
hautes et peu d'information par écran. Le porteur veut une page dense dans
l'esprit de l'observabilité de Supabase : des tuiles de mesures, des courbes
lisibles et un tableau des requêtes complet.

## Objectifs

1. Le verdict tient sur une ligne (point de couleur, niveau, cause probable),
   avec un lien vers la section de la cause principale.
2. Cinq tuiles compactes remplacent « Causes possibles » : temps de réponse,
   requêtes par seconde, connexions, erreurs, serveur. Chaque tuile montre sa
   valeur, une ligne de contexte et une mini-courbe (le serveur n'en a pas). Un
   point ambre ou rouge signale la tuile de la cause. Un clic fait défiler vers
   sa section.
3. « En ce moment » tient sur une ligne sous les tuiles, quand rien ne tourne
   ni n'attend. Quand une requête longue tourne ou qu'un verrou bloque, la
   carte détaillée actuelle reparaît.
4. Quatre courbes, deux par rangée, avec un axe des valeurs (3 graduations) et
   un axe des heures (4 repères) : temps de réponse, requêtes par seconde,
   connexions, erreurs (barres par heure sur 24 h, la donnée existante).
5. Un tableau des requêtes avec trois onglets (plus de temps, plus fréquentes,
   plus lentes), un filtre sur le SQL et des colonnes triables : requête,
   appels, temps total, moyen, max, min, lignes, cache, part du temps. Un clic
   sur une ligne garde le comportement actuel (SQL complet).
6. Les erreurs deviennent un tableau : message, code, nombre, dernière, barres
   sur 24 h.

## Ce qui manquait côté serveur

- **Taux de cache par requête, sur la période.** Exact : la collecte lit déjà
  pg_stat_statements chaque minute en écarts. On ajoute `shared_blks_hit` et
  `shared_blks_read` aux écarts, aux tranches gardées (`base_queries`) et aux
  sommes de la période. Taux = hit / (hit + read), null si aucun bloc lu.
- **Temps max et min par requête.** pg_stat_statements ne les donne que depuis
  sa dernière remise à zéro (ce n'est pas un compteur, il n'a pas d'écart).
  Supabase affiche ces mêmes valeurs. On les lit en direct à la demande, pour
  les requêtes affichées seulement (max des max, min des min sur les rôles),
  avec la date de départ (`stats_reset`, ou démarrage de Postgres). L'en-tête
  dit « depuis le … ». Requête sortie de pg_stat_statements : valeurs nulles.
  Lecture en échec : valeurs nulles, la page s'affiche quand même.

## Non-objectifs

- Pas de nouvelle mesure système (mémoire et CPU par base, etc.).
- Pas de tri côté serveur : les onglets et les colonnes trient les requêtes
  déjà renvoyées (les 20 plus coûteuses de la période). La ligne de pied dit
  combien d'autres requêtes existent, comme aujourd'hui.
- Pas de changement de la page Santé du serveur (`/sante`), ni des alertes.

## Contraintes

- Système de design existant (`web/src/ui`), Tailwind, aucun attribut `style`
  (CSP), aucun trait coloré sur un élément actif (onglet actif = fond, pas de
  liseré).
- Les garde-fous existants (`ui/source.test.ts`, classes héritées) passent.
- Le schéma évolue par `ADD COLUMN IF NOT EXISTS` dans `internal/store/schema.sql`,
  comme les colonnes précédentes. Les anciennes tranches ont 0 bloc : taux nul.
- Textes en français, sans tiret long.

## Approches envisagées

1. **Refaire la page avec les composants actuels, données étendues (retenue).**
   On garde useHealth, NowCard, QueryList et ErrorList pour leur logique, on
   change la mise en page. Le serveur ajoute deux champs.
2. Page nouvelle avec un appel d'API par tuile, comme Supabase. Plus de
   requêtes par rafraîchissement pour aucun gain : écartée.
3. Faire seulement le front. Le porteur a demandé d'ajouter ce qui manquait :
   écartée.

## Laissé au constructeur

- Le découpage en composants de `pages/base/Health.tsx` et `pages/health/`.
- Le libellé exact des lignes de contexte des tuiles, à partir des causes
  renvoyées par le serveur (`causes[].evidence`).
- Les valeurs CPU, mémoire et disque de la tuile serveur viennent des données
  du serveur déjà chargées par la console.
