# Santé d'une base et état du serveur

Statut : brouillon, à valider par le porteur. Premier des trois chantiers « intention » ; les deux autres (page de configuration du serveur ; liste des projets, barre latérale et « Nouvelle base ») viennent après, chacun avec sa spec.

Maquette : `docs/design/maquettes/sante.html` (données inventées). Elle suit le système de design (`2026-11-14-systeme-design-design.md`), qui reste la règle pour les couleurs, tailles et composants.

## 1. Pourquoi

Le porteur, après le passage au système de design : les pages Activité, Erreurs et Requêtes lentes « ne servent à rien », leurs tableaux sont « jetés au hasard », très désagréables à regarder ; l'état du serveur est « une bouillie de texte ».

Ce qu'il veut en ouvrant ces pages, dans ses mots : **« savoir si ma base va bien et pourquoi elle rame »**. Il a validé la proposition suivante : une seule page « Santé » par base, qui commence par un verdict, puis les causes possibles classées de la plus probable à la moins probable, puis les preuves.

## 2. Objectifs

- En arrivant sur la page, on lit en une ligne si la base va bien. Si elle ne va pas bien, la ligne dit depuis quand et la cause la plus probable.
- Chaque cause est appuyée par une preuve chiffrée, et mène au détail en un clic.
- Les requêtes lentes et les erreurs portent sur la période choisie (1 h, 24 h, 7 j), pas sur « depuis toujours ».
- On voit ce qui se passe en ce moment : requêtes longues en cours, requêtes bloquées par un verrou et qui les bloque.
- L'état du serveur suit la même logique : verdict, puis les bases classées de la plus mal en point à la mieux portante, puis les ressources.
- Les listes (requêtes, erreurs) se lisent : une ligne par élément, la part de temps visible, le détail au clic.

## 3. Non-objectifs

- Agir sur la base depuis cette page (arrêter une requête, couper une session, créer un index). Utile plus tard, mais ce sont des actions qui modifient la base ; elles auront leur propre spec.
- Alertes par e-mail ou notification (le module « alertes » existe à part).
- Conseils automatiques d'index ou de réglage (« ajoute un index sur… »).
- La page de configuration du serveur, la liste des projets, la barre latérale hors entrée « Santé », la page « Nouvelle base » : chantiers suivants.

**Anti-objectifs** : une page qui affole sans raison (un verdict « ça rame » sur une base au repos) ; une page qui coûte au serveur ce qu'elle mesure (relevés lourds, interrogation en boucle quand personne ne regarde) ; un mur de chiffres sans phrase.

## 4. Ce que la console sait aujourd'hui, et ce qui manque

Aujourd'hui (relevé chaque minute, gardé 7 jours) :
- par serveur : CPU, mémoire, disque, connexions et maximum, requêtes/s, transactions/s, erreurs Postgres et pooler, clients en attente au pooler, verdict avec raisons (`internal/status/verdict.go`) ;
- par base : connexions, requêtes/s, taille, statut (`projectStatus`, `internal/api/projects.go`) ;
- requêtes lentes lues dans `pg_stat_statements` : **cumulées depuis la dernière remise à zéro**, donc sans lien avec la période affichée ;
- erreurs des journaux Postgres et pooler, horodatées.

Manque, pour répondre à « pourquoi elle rame » :
1. **Le temps de réponse d'une base dans le temps** (temps moyen d'exécution par minute). Sans lui, on ne peut ni dire « elle rame » ni « depuis quand ».
2. **Les requêtes lentes sur une période** : part du temps de la base prise par chaque requête sur 1 h, 24 h ou 7 j.
3. **L'instant présent** : requêtes en cours (`pg_stat_activity`) et verrous (`pg_blocking_pids`).

## 5. Approches considérées

- **Une page Santé par base, avec un verdict calculé côté serveur à partir de relevés enrichis (retenu).** Le collecteur, qui tourne déjà chaque minute, relève en plus le temps d'exécution par base et par requête ; l'API calcule le verdict et classe les causes. La page ne fait qu'afficher.
- **Garder les trois pages et les embellir.** Écarté : c'est ce que le porteur reproche ; aucune ne répond à la question.
- **Calculer le verdict dans le navigateur à partir des séries.** Écarté : il faudrait envoyer toutes les données brutes et dupliquer les règles ; le serveur a déjà un juge (`Judge`) qu'on prolonge.

## 6. Ce qui est décidé

### 6.1 Navigation

- Dans la barre latérale d'une base, « Activité », « Erreurs » et « Requêtes lentes » laissent place à une seule entrée **« Santé »** (`/projets/<nom>/sante`).
- Les anciennes adresses mènent à Santé, à la bonne section (`#requetes`, `#erreurs`) *(choix de l'assistant : les liens déjà copiés ou en favoris continuent de marcher)*.
- L'accueil d'une base garde ses cartes « Dernières erreurs » et « Requêtes les plus lentes », dont les liens mènent à Santé.

### 6.2 Page Santé, de haut en bas

1. **Titre et période** : « Santé », sélecteur 1 h / 24 h / 7 j (1 h par défaut).
2. **Verdict** : un bandeau, couleur du niveau.
   - Bien : « Tout va bien », avec une ligne de preuve (temps moyen, erreurs, connexions).
   - Sinon : ce qui ne va pas et depuis quand (« Elle rame depuis 14 h 20 »), puis « Cause la plus probable : … ».
3. **En ce moment** (rafraîchi toutes les 5 s, seulement quand l'onglet est visible) :
   - requêtes en cours depuis plus d'1 s : durée, début de la requête, utilisateur ;
   - requêtes bloquées par un verrou : laquelle attend, laquelle bloque, depuis combien de temps ;
   - calme : « Rien en cours de plus d'une seconde. »
4. **Causes possibles**, classées de la plus probable à la moins probable ; chaque ligne : titre, preuve en une ligne, pastille de niveau, lien vers le détail. Les causes :
   - **Requêtes lentes** : la requête qui prend la plus grande part du temps de la base sur la période, avec sa part.
   - **Verrous** : requêtes bloquées en ce moment, ou attentes de verrou relevées sur la période.
   - **Connexions** : connexions de la base sur le maximum, clients en attente au pooler.
   - **Erreurs** : nombre et message le plus fréquent.
   - **Serveur** : CPU, mémoire, disque (partagés avec les autres bases) ; « rien à signaler » en discret quand tout va bien.
5. **Courbes** : temps de réponse (temps moyen par minute ou par tranche), avec le début du ralentissement marqué ; requêtes/s ; connexions.
6. **Requêtes** (`#requetes`) : liste triée par part du temps sur la période (ou par temps moyen, au choix). Chaque ligne : SQL sur une ligne en monospace, barre de part du temps, « 1,2 s en moyenne · 3 400 appels · 68 min au total » ; au clic, le SQL complet mis en forme.
7. **Erreurs** (`#erreurs`) : regroupées par message (code SQL, nombre, première et dernière fois, petite barre par heure) ; au clic, les occurrences récentes (heure, utilisateur, source).

### 6.3 Quand dit-on « elle rame » ?

Le temps de réponse d'une base est le temps total d'exécution divisé par le nombre d'appels, par tranche, tiré des écarts de `pg_stat_statements` entre deux relevés.

- **Elle rame** quand, sur les 15 dernières minutes, son temps moyen dépasse **3 fois sa médiane des 7 derniers jours** et **50 ms**, avec au moins **100 appels** sur la fenêtre *(choix de l'assistant : sans plancher, une base au repos passe de 1 à 4 ms et « rame » ; les seuils sont des constantes nommées, faciles à revoir)*.
- **Depuis quand** : début de la première tranche, en remontant sans interruption, où la règle est vraie.
- Moins de 24 h d'historique : pas de verdict « rame », seulement les autres règles, avec la mention « historique trop court pour juger la vitesse ».
- Niveaux : « rame » est une attention ; une alerte si le temps moyen dépasse 10 fois la médiane. Les autres règles reprennent celles d'aujourd'hui (connexions, erreurs, sauvegarde, serveur).
- **Classement des causes** : d'abord celles en alerte, puis en attention ; à niveau égal, l'ordre de la liste du § 6.2. Une requête qui prend plus de 50 % du temps d'une base qui rame est la « cause la plus probable ».

### 6.4 Relevés nouveaux (côté serveur)

- À chaque relevé, le collecteur lit `pg_stat_statements` pour les bases des projets (sans les rôles superuser, comme aujourd'hui) et garde en mémoire l'état précédent pour calculer les écarts.
- Il enregistre **par base et par minute** : appels et temps d'exécution total (pour le temps de réponse).
- Il enregistre **par base, par tranche de 5 min, les 20 requêtes** qui ont pris le plus de temps sur la tranche (identifiant, texte coupé comme aujourd'hui, appels, temps total, lignes) *(choix de l'assistant : environ 40 000 lignes par base et par semaine ; tout garder par minute en ferait des millions)*.
- Une remise à zéro de `pg_stat_statements` ou un redémarrage de Postgres (écart négatif) donne une tranche vide, pas une valeur fausse.
- Même durée de conservation que le reste : 7 jours.
- La cause « Verrous » ne s'appuie que sur l'instant présent (§ 6.5). Les attentes de verrou passées (`log_lock_waits`) sont hors de ce chantier *(choix de l'assistant : il faudrait changer un réglage Postgres, un nouveau lecteur de journal et un nouveau stockage ; le besoin « pendant que ça rame » est couvert par l'instant présent)*.

### 6.7 Précisions (choix de l'assistant, après relecture)

- **Requête qui disparaît de `pg_stat_statements`** (place libérée, compteur `dealloc` en hausse) : elle ne compte plus. Une requête dont les compteurs ont baissé depuis le relevé précédent a été recréée : son écart est sa valeur actuelle. Une tranche où `dealloc` a augmenté est marquée « mesure partielle » sur la page. La taille de `pg_stat_statements` reste celle d'aujourd'hui.
- **Part du temps** : temps de la requête sur la période ÷ temps total de la base sur la période (relevé par minute). Les 20 requêtes gardées ne font pas 100 % : le reste s'affiche « autres requêtes ».
- **Clé d'une requête** : (base, `queryid`), tous rôles non superuser confondus ; le SQL s'affiche une fois.
- **Référence du « elle rame »**, par base : on découpe les 7 derniers jours en fenêtres de 15 min ; dans chacune, temps moyen = temps total ÷ appels (pondéré par les appels) ; on ne garde que les fenêtres d'au moins 100 appels, en excluant les 15 dernières minutes ; la référence est la médiane de ces temps moyens. Il faut au moins 24 h depuis le premier relevé de la base dans la nouvelle table, et au moins 20 fenêtres retenues ; sinon, « historique trop court pour juger la vitesse ».
- **Verdict d'une base** : une nouvelle fonction de jugement par base (le juge du serveur reste tel quel). Ses règles : vitesse (§ 6.3) ; connexions de la base au-delà de la limite d'alerte actuelle (`alertRatio`) ; erreurs Postgres de la base (filtrées par base) ; sauvegarde en retard (règle actuelle) ; verrous en ce moment (attention dès qu'une requête est bloquée depuis plus de 10 s). Les raisons du verdict serveur (CPU, mémoire, disque) y apparaissent comme cause « Serveur », à leur niveau, et peuvent faire monter celui de la base : un disque plein gêne toutes les bases. Le statut des cartes de la liste des projets prend ce verdict.
- **Erreurs sur 7 jours** : à la lecture du journal, les erreurs sont aussi comptées par heure dans une table agrégée (base, source, code SQL, message, nombre, première et dernière fois), qui n'est pas soumise à la limite de 50 000 lignes. Les occurrences détaillées restent dans la table actuelle, avec sa limite.
- **Résolution des courbes** : 1 min pour 1 h, 5 min pour 24 h, 1 h pour 7 j. Heures affichées à l'heure du navigateur, comme ailleurs dans la console.
- **Anciennes adresses** : redirection dans le routeur React (`Navigate`), rien côté Go ; la période n'est pas reportée.
- **Instant présent** : lu par la connexion de la console (superuser, celle des relevés), filtré sur la base ; le serveur garde la réponse 2 s pour que plusieurs onglets ne multiplient pas les lectures. Si la lecture échoue, la carte affiche « Lecture impossible » en discret ; le verdict n'en dépend pas.

### 6.5 L'instant présent

- Une route de l'API lit `pg_stat_activity` pour la base : requêtes actives depuis plus d'1 s, attentes et `pg_blocking_pids`. Rien n'est enregistré.
- Le texte des requêtes est coupé comme ailleurs ; aucun paramètre de requête ni mot de passe n'apparaît (Postgres n'en montre pas, on ne journalise pas ce texte).
- Coût : une requête légère toutes les 5 s **par onglet ouvert et visible** ; rien quand l'onglet est caché ou fermé.

### 6.6 État du serveur

De haut en bas :
1. **Verdict du serveur** : celui d'aujourd'hui, mis en forme comme celui d'une base (titre, raisons en lignes).
2. **Bases** : chaque base sur une ligne, avec sa pastille de niveau et sa raison en une ligne, classées de la plus mal en point à la mieux portante ; un clic mène à sa page Santé.
3. **Ressources** : tuiles CPU, mémoire, disque, connexions, chacune avec sa petite courbe.
4. Les requêtes lentes et erreurs de tout le serveur, dans la même présentation que sur Santé, avec le nom de la base.
5. **Fiabilité des mesures** (ce que la lecture des journaux n'a pas pu relever, aujourd'hui un paragraphe) : repliée par défaut, ouverte d'office seulement si des mesures manquent.

## 7. Sécurité

Aucune règle ne change. La page ne lit que ce que la console lit déjà, avec le même rôle ; rien n'est exposé hors de la console ; le texte des requêtes n'est ni journalisé ni mis dans une URL.

## 8. Laissé au constructeur

- Le nom des routes de l'API, des tables et des colonnes ; le découpage des composants.
- Les petites courbes : reprendre celles de la console (`LineChart`, `Sparkline`).
- La mise en forme du SQL complet : reprendre la coloration de l'éditeur SQL.
- Les tests : le juge (« rame », « depuis quand », historique court, remise à zéro), le calcul des écarts, le classement des causes, l'instant présent sur une vraie base (verrou provoqué entre deux sessions), la page (verdict bien / rame, liens des anciennes adresses).
- La vérification visuelle dans le navigateur, comparée à la maquette.
