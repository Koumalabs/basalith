# Comptes d'une base : rôles restreints, gérés depuis la console

Statut : proposé au porteur le 2026-11-14. Complète la spec principale (`2026-11-10-basalith-design.md`) ; ses règles de sécurité (§ 7) s'appliquent toutes, celles-ci s'y ajoutent.

## 1. Pourquoi

Aujourd'hui, une base Basalith n'a qu'un compte : le rôle Postgres qui porte son nom et en est propriétaire. Il a tous les droits, structure comprise. Pour brancher un outil externe, il faut lui donner cette clé complète.

Le besoin du porteur, dans ses mots : un **service de sauvegarde externe** qui lance `pg_dump` à intervalle régulier et doit lire toute la base, mais **ne doit pas pouvoir écrire**. « Si la clé est corrompue ou si l'utilisateur est compromis, il ne faudrait pas qu'il puisse carrément effacer toute la base. Le minimum de privilèges, c'est normal. »

Au-delà de ce cas, il veut pouvoir créer un rôle sur mesure : choisir les tables, et pour chacune les droits. Les droits par table lui suffisent (pas de droits par colonne ni par ligne).

Les comptes se connectent depuis l'extérieur, par le pooler, comme l'application.

## 2. Objectifs

- Une page « Comptes » par base dans la console : lister, créer, modifier, régénérer le mot de passe, supprimer.
- Deux rôles tout faits qui couvrent **toutes les tables, y compris celles créées plus tard** : « Lecture seule » et « Lecture-écriture des données ».
- Un rôle « Personnalisé » : tables choisies, quatre droits par table (lire, ajouter, modifier, supprimer).
- Un compte « Lecture seule » permet un `pg_dump` complet et restaurable de la base, par le pooler.
- Un compte compromis ne peut ni écrire hors de ses droits, ni toucher à la structure, ni lire une autre base, ni saturer la base au point de bloquer l'application.

## 3. Non-objectifs

- Droits par colonne, sécurité par ligne (RLS).
- Gestion des comptes en ligne de commande (`basalith comptes …`) : console seulement dans cette version.
- Comptes qui modifient la structure (DDL). Pour ça, l'URL du compte propriétaire existe déjà.
- Comptes partagés entre plusieurs bases.
- Expiration automatique des mots de passe, rotation planifiée.
- Journal d'audit dédié (qui a créé quel compte) : le journal de la console suffit.

## 4. Anti-objectifs (ce qui ferait échouer le chantier même si tout « marche »)

- Un compte « Lecture seule » qui peut écrire par un chemin détourné (fonction `SECURITY DEFINER`, table temporaire, droit hérité).
- Une sauvegarde qui oublie silencieusement les tables créées après le compte.
- Un compte qui voit les données d'une autre base du serveur.
- Un compte qui casse l'application (droits du propriétaire modifiés, connexions épuisées).
- Un mot de passe de compte dans un journal, une URL de la console ou le stockage de Basalith.

## 5. Contraintes

- Postgres 18, PgBouncer 1.24, authentification du pooler par `pgbouncer.get_auth` (`internal/engine/bootstrap.go`), qui refuse les superusers et les rôles préfixés `basalith_` ou `pgbouncer_` qui ne sont pas propriétaires d'une base Basalith.
- Le pooler écoute en `pool_mode = transaction`. `pg_dump` exige une session : il passe par l'alias `<base>_migrate`, en `pool_mode=session`, déjà créé pour chaque base.
- La console agit en superuser Postgres ; le tenant est hostile (spec principale § 7).
- Les noms de rôle Postgres sont communs à tout le serveur ; 63 octets au plus.

## 6. Approches considérées

- **A. Postgres est la seule référence (retenue par le porteur).** Basalith crée de vrais rôles Postgres et pose les droits dans la base ; les tables futures passent par les privilèges par défaut (`ALTER DEFAULT PRIVILEGES FOR ROLE <propriétaire>`). La console relit les droits dans le catalogue : ce qu'elle affiche est ce qui s'applique. Rien à stocker ni à synchroniser.
- **B. Basalith garde sa liste des droits et la réapplique.** Écartée : deux vérités qui divergent, une tâche permanente, des règles de conflit à inventer, sans gain pour le besoin.
- **C. Rôle prédéfini `pg_read_all_data`.** Écartée : il donne la lecture de toutes les bases du serveur, l'inverse du moindre privilège.

## 7. Ce qui est décidé

### 7.1 Nom et marque d'un compte

- Nom affiché et nom du rôle : `<base>.<nom>`, par exemple `monapp.sauvegarde`. `<nom>` suit `^[a-z][a-z0-9_]{0,20}$` (41 + 1 + 21 = 63 octets). Un nom de base ne contient jamais de point : aucun conflit possible avec une base, présente ou future.
- Le rôle porte une marque Basalith (`COMMENT ON ROLE`) qui nomme sa base et son rôle tout fait (`lecture`, `ecriture`, `personnalise`). Basalith ne gère que les rôles qui ont à la fois le préfixe `<base>.` et cette marque ; un rôle créé à la main reste invisible et intouché.
- `pgbouncer.get_auth` accepte ces rôles (ni superuser, ni préfixe réservé) ; aucune modification du pooler n'est requise pour l'authentification. Le constructeur le vérifie par un test de connexion réelle via le pooler, en TLS.

### 7.2 Attributs du rôle

`LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS NOINHERIT CONNECTION LIMIT <n>`, mot de passe SCRAM généré par Basalith. Le compte n'est membre d'aucun rôle. `CONNECT` sur sa base seulement (les autres bases ont déjà `CONNECT` retiré à `PUBLIC`). Jamais `TEMP` ni `CREATE`, sur la base comme sur un schéma.

`<n>` : plafond de connexions choisi à la création, 2 par défaut, entre 1 et 20.

### 7.3 Droits

| Rôle | Tables (et vues) | Séquences | Schémas | Tables futures |
|---|---|---|---|---|
| Lecture seule | `SELECT` sur toutes | `SELECT` sur toutes | `USAGE` sur tous les schémas de l'utilisateur | oui, par privilèges par défaut du propriétaire (tables, séquences, schémas ; grands objets si Postgres 18 le permet) |
| Lecture-écriture des données | `SELECT, INSERT, UPDATE, DELETE` sur toutes | `USAGE, SELECT` sur toutes | `USAGE` sur tous | oui, idem |
| Personnalisé | par table : lire = `SELECT`, ajouter = `INSERT`, modifier = `UPDATE`, supprimer = `DELETE` | `USAGE, SELECT` sur les séquences attachées (colonnes `serial` et `identity`) des tables avec « ajouter » | `USAGE` sur les schémas qui contiennent une table choisie | non : une nouvelle table reste fermée jusqu'à ce qu'on l'ajoute |

Jamais `TRUNCATE`, `REFERENCES`, `TRIGGER`, ni aucun droit de structure. « Tous les schémas de l'utilisateur » exclut `pg_catalog`, `information_schema`, `pg_toast` et les schémas temporaires.

Modifier un compte remplace l'ensemble de ses droits (révocation complète puis nouvelle attribution) dans une seule transaction. Passer d'un rôle tout fait à « Personnalisé » retire aussi ses privilèges par défaut.

### 7.4 Fonctions `SECURITY DEFINER`

Postgres donne par défaut `EXECUTE` à `PUBLIC` sur toute fonction. Une fonction `SECURITY DEFINER` du propriétaire s'exécute avec ses droits : un compte « lecture seule » pourrait écrire à travers elle.

- À la création d'un compte, et quand on le modifie, Basalith retire `EXECUTE` à `PUBLIC` sur les fonctions `SECURITY DEFINER` de la base dont le propriétaire n'est pas superuser. Le propriétaire garde son droit (il est propriétaire) ; l'application n'est pas touchée.
- Une fonction `SECURITY DEFINER` créée plus tard reste appelable par `PUBLIC` (Postgres ne sait pas cibler ces fonctions seules par défaut). La page Comptes signale alors : « La fonction X peut écrire avec les droits du propriétaire, quel que soit le compte », avec un bouton « Restreindre » qui applique la règle ci-dessus.
- Les fonctions ordinaires (`SECURITY INVOKER`) ne sont pas touchées : elles s'exécutent avec les droits du compte.

### 7.4 bis Autres chemins détournés, signalés *(choix de l'assistant, après relecture)*

Le propriétaire (l'application, ses migrations) peut avoir donné des droits à `PUBLIC`, donc à tout compte : `GRANT INSERT ON t TO PUBLIC`, `GRANT CREATE ON SCHEMA s TO PUBLIC`, directement ou par privilèges par défaut. Même traitement que les fonctions : la page Comptes liste ces droits (« Tout compte peut ajouter des lignes dans t »), avec un bouton « Restreindre » qui les retire à `PUBLIC`. Basalith ne les retire jamais sans ce clic, car l'application peut en dépendre.

Sécurité par ligne (RLS) : les comptes restent `NOBYPASSRLS` (moindre privilège). `pg_dump` s'arrête en erreur sur une table où la RLS est active, ce qui est bruyant, pas silencieux. La page le signale sur un compte « Lecture seule » : « pg_dump échouera : la table t a la sécurité par ligne activée ».

### 7.5 Connexion

- La page affiche, à la création et à la régénération seulement, le mot de passe et deux URL :
  - **Application** : `postgres://<compte>:<mdp>@<hôte>:<port du pooler>/<base>?sslmode=require` ;
  - **pg_dump (session)** : même chose avec `<base>_migrate`, et la commande `pg_dump` prête à copier.
- Après fermeture, le mot de passe n'est plus visible. « Régénérer le mot de passe » coupe les connexions ouvertes **du compte seul**, dans PgBouncer puis dans Postgres. Ne pas reprendre `killSessions` tel quel : son `KILL <base>` coupe toute la base, application comprise. Couper seulement les clients PgBouncer de ce compte (`SHOW CLIENTS` puis `KILL_CLIENT`, si PgBouncer 1.24 l'offre ; le constructeur le vérifie), puis ses sessions Postgres (`pg_terminate_backend`). Se contenter du côté Postgres ne suffit pas : PgBouncer ne réauthentifie pas un client déjà connecté. Si aucune coupure par client n'est possible, le plan le dit et revient vers le porteur avant d'aller plus loin. *(Choix de l'assistant, après relecture.)*
- Le bannissement d'IP après échecs de mot de passe (spec principale § 7) s'applique à ces comptes comme aux autres.

### 7.6 Cycle de vie

- **Supprimer un compte** : coupe ses connexions (du compte seul, comme au § 7.5), retire ses droits et privilèges par défaut (`DROP OWNED`, puis `DROP ROLE`). Confirmation par saisie du nom, comme la suppression d'une base.
- **Supprimer une base** : supprime aussi tous ses comptes, avant le rôle propriétaire. Une suppression interrompue se reprend sans laisser de rôle orphelin capable de se connecter.
- **`basalith restore` vers une nouvelle base** : aucun compte n'est copié. La sortie de la commande le dit.
- **`basalith restore --replace`** : les comptes de la base existent toujours (rôles communs au serveur), mais leurs droits pointaient vers les anciennes tables. Après l'échange, Basalith réapplique les droits : rôles tout faits en entier ; rôles personnalisés pour les tables qui existent encore sous le même nom (schéma et table). Les tables disparues sont citées dans la sortie de la commande.
- Le compte propriétaire est listé (« propriétaire, tous les droits ») mais ne se modifie pas ici : son mot de passe reste dans Réglages.

### 7.7 Console

- Page `/projets/:nom/comptes`, entrée « Comptes » dans le groupe Connexion de la barre latérale, icône ligne cohérente avec les autres (lucide). Palette ⌘K : idem.
- Liste : nom, rôle, portée (« toutes les tables » ou « N tables »), plafond de connexions, connexions ouvertes ; menu ⋯ : modifier, régénérer le mot de passe, supprimer.
- Création et modification dans le panneau latéral déjà utilisé par l'éditeur de tables : nom, rôle (trois choix), et pour « Personnalisé » la liste des tables groupées par schéma, quatre cases par table, et une case « tout » par schéma et par colonne de droits.
- Le rôle est relu depuis Postgres à chaque affichage. Si les droits réels d'un compte ne correspondent plus à son rôle tout fait (modifiés à la main en SQL), la liste affiche « Modifié hors de la console » et l'édition repart des droits réels, en « Personnalisé ».
- Pas de sondage de cette page ; une lecture à l'ouverture et après chaque action.

### 7.8 API (sous `/api/v1/projects/{name}/accounts`)

Mêmes règles que l'API existante : session, CSRF, `Cache-Control: no-store`, erreurs typées, journal sans secret. Le mot de passe ne figure que dans la réponse de création et de régénération ; il n'est jamais stocké ni journalisé par Basalith.

## 8. Laissé au constructeur

- Le découpage du code (moteur, API, pages) et les noms internes, en suivant les motifs existants (`internal/engine/projects.go`, `ResetPassword`, `killSessions`, verrou par base).
- La forme exacte de la marque `COMMENT ON ROLE`.
- Le privilège par défaut sur les grands objets : à appliquer si Postgres 18 le permet, sinon `SELECT` sur les grands objets existants à chaque modification du compte, et une note dans la page.
- Si PgBouncer 1.24 permet de plafonner les connexions **clientes** par compte sans toucher à l'application, l'activer ; sinon, le plafond Postgres (`CONNECTION LIMIT`) suffit pour protéger la base, et la limite globale du pooler reste partagée. Mesurer et écrire le résultat dans le plan.
- Les tests de sécurité attendus, au minimum, sur un vrai Postgres et à travers le pooler : un compte « lecture seule » ne peut ni `INSERT`, ni `UPDATE`, ni `DELETE`, ni `TRUNCATE`, ni `CREATE TABLE`, ni `CREATE TEMP TABLE`, ni appeler une fonction `SECURITY DEFINER` du propriétaire, ni se connecter à une autre base ; `pg_dump` par l'alias de session produit une sauvegarde qui se restaure et contient une table créée après le compte ; le plafond de connexions est respecté ; un compte supprimé ne se connecte plus.
