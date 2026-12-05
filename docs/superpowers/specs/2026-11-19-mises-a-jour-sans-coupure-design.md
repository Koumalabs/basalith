# Mises à jour sans coupure

## Intention

Les applications branchées sur la base passent toutes par PgBouncer (port
6432) : Postgres n'écoute que sur 127.0.0.1. Aujourd'hui, chaque mise à jour
de Basalith recrée PgBouncer, et ses clients ont quelques secondes de
connexions refusées. Une mise à jour doit passer inaperçue pour elles. Quand
Postgres doit vraiment redémarrer, quelques secondes d'attente sans erreur
sont acceptées (choix du propriétaire).

## Objectifs

- Une mise à jour de Basalith qui ne change pas PgBouncer ne le recrée pas
  et ne le redémarre pas : un `RELOAD` seulement, comme aujourd'hui quand
  rien ne change.
- Quand Postgres doit être recréé (nouvelle image) ou redémarré (réglage
  qui l'exige), PgBouncer est mis en pause avant et reprend après : les
  requêtes des applications attendent, aucune n'échoue.

## Hors champ

- Relais à chaud de PgBouncer quand son image change vraiment (option 2,
  remise à plus tard). Ce cas garde sa coupure de quelques secondes.
- Deuxième copie de Postgres et bascule (option 3, écartée).
- Les connexions directes à Postgres sur 127.0.0.1 (console, moteur,
  sauvegardes) : elles peuvent échouer pendant le redémarrage, comme
  aujourd'hui. Ce ne sont pas les applications.

## À éviter absolument

- Couper Postgres pendant qu'une transaction travaille.
- Laisser PgBouncer en pause après une erreur ou une interruption (Ctrl-C,
  échec du redémarrage de Postgres) : les applications attendraient sans fin.
- Annoncer « pas de coupure » quand il y en a eu une : le résumé de la mise
  à jour dit ce qui s'est vraiment passé.

## Approches considérées

1. **Recréer PgBouncer seulement s'il change, et pause pendant le
   redémarrage de Postgres.** Choisie : supprime la coupure de presque
   toutes les mises à jour, pour un coût modéré.
2. La même chose plus un relais à chaud de PgBouncer (`so_reuseport`, deux
   conteneurs, `SHUTDOWN WAIT_FOR_CLIENTS`). Remise à plus tard : les
   réserves de connexions des applications ne partent jamais d'elles-mêmes,
   il faut une heure limite qui coupe quand même, et la reprise après
   interruption est lourde.
3. Une réplique de Postgres et une bascule. Écartée : beaucoup de mémoire et
   de complexité, alors que quelques secondes d'attente suffisent.

## Décisions

- **Étiquette de l'image PgBouncer** : dérivée du contenu de
  `deploy/pgbouncer` (empreinte des fichiers embarqués), et non plus de la
  version de Basalith. Le conteneur est recréé seulement si cette étiquette
  diffère de celle de son image.
- **Passage à la nouvelle étiquette** : la première mise à jour qui l'apporte
  ne doit pas recréer PgBouncer si l'image construite est identique à celle
  du conteneur (même identifiant d'image Docker). Sinon, une recréation, une
  seule fois.
- **Pause** : par la console d'administration de PgBouncer (`pgbouncer_admin`,
  déjà utilisée pour `RELOAD`), `PAUSE` avant d'arrêter Postgres, `RESUME`
  quand Postgres répond de nouveau. Les connexions vers Postgres sont
  renouvelées avant `RESUME`, pour qu'aucune requête ne parte sur une
  connexion morte.
- **Délai de la pause : 30 secondes.** Si les transactions en cours ne sont
  pas finies (ou une session de migration reste ouverte), Basalith annule la
  pause (`RESUME`), ne touche pas à Postgres, arrête la mise à jour et dit
  quelle connexion bloque (base, utilisateur, depuis quand) et quoi faire.
- **Toujours reprendre** : `RESUME` est garanti sur tous les chemins de
  sortie après un `PAUSE` réussi, interruption comprise.
- **Pas de PgBouncer, pas de pause** : à la première installation, ou si
  PgBouncer ne tourne pas, Postgres redémarre comme aujourd'hui.
- **Résumé** : la ligne « Postgres was recreated… a few seconds of
  downtime » devient, quand la pause a servi, une ligne qui dit que les
  requêtes ont attendu N secondes sans connexion refusée. La ligne « the
  pooler was restarted » n'apparaît plus que si PgBouncer a vraiment été
  recréé ou redémarré.

## Laissé au constructeur

- Le calcul exact de l'empreinte (fichiers et ordre), tant qu'il est stable
  et change dès qu'un fichier de `deploy/pgbouncer` change.
- Où placer l'appel de pause : l'étape Postgres passe avant l'étape PgBouncer
  dans l'installation ; la pause vise le PgBouncer déjà en marche.
- La façon de renouveler les connexions serveur (`RECONNECT`, ou autre
  commande de PgBouncer 1.24) ; à prouver par un test d'intégration.

## Preuves attendues

- Test d'intégration : un client connecté par PgBouncer envoie des requêtes
  en continu pendant un redémarrage de Postgres ; aucune n'échoue, la plus
  lente attend quelques secondes.
- Test d'intégration : une transaction laissée ouverte fait échouer la
  pause au bout du délai ; Postgres n'est pas redémarré ; PgBouncer n'est
  plus en pause.
- Test : deux versions de Basalith au même `deploy/pgbouncer` donnent la
  même étiquette, et une mise à jour ne recrée pas le conteneur.
- Sur le VPS, au prochain déploiement : PgBouncer garde le même
  identifiant de conteneur et la même heure de démarrage.
