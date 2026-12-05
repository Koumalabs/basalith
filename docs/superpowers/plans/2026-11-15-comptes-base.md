# Comptes d'une base — plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Une page « Comptes » par base qui crée et gère de vrais rôles Postgres restreints (Lecture seule, Lecture-écriture des données, Personnalisé), joignables par le pooler, sans jamais élargir les droits ni toucher à l'application.

**Architecture:** Postgres est la seule référence (spec § 6, approche A) : le moteur (`internal/engine`) crée les rôles, pose les droits et les privilèges par défaut, et relit le catalogue pour tout affichage. Le pooler gagne une coupure par client. L'API ajoute `/api/v1/projects/{name}/accounts`. La console ajoute la page `/projets/:nom/comptes`.

**Tech Stack:** Go (pgx v5, testify, testcontainers via `internal/testenv`) ; Postgres 18.6, PgBouncer 1.24 ; React 19, react-router, lucide-react, vitest.

**Spec:** `docs/superpowers/specs/2026-11-14-comptes-base-design.md`

## Global Constraints

- Nom du rôle : `<base>.<nom>`, `<nom>` ~ `^[a-z][a-z0-9_]{0,20}$` ; toujours cité par `pgx.Identifier{…}.Sanitize()` (le point impose la citation).
- Marque : `COMMENT ON ROLE "<base>.<nom>" IS 'basalith-compte:v1:<base>:<preset>'`, `<preset>` ∈ `lecture`, `ecriture`, `personnalise`. Basalith ne gère qu'un rôle qui a le préfixe `<base>.` **et** cette marque avec la même `<base>`.
- Attributs : `LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS NOINHERIT CONNECTION LIMIT <n>`, `<n>` ∈ [1, 20], défaut 2 ; mot de passe SCRAM généré (`scramLiteral`, `e.newPassword`). Membre d'aucun rôle. `CONNECT` sur sa base seulement ; jamais `TEMP`, `CREATE`, `TRUNCATE`, `REFERENCES`, `TRIGGER`.
- Schémas « de l'utilisateur » : tous sauf `pg_catalog`, `information_schema`, `pg_toast`, `pg_temp_*`, `pg_toast_temp_*`.
- Droits (spec § 7.3) : Lecture = `SELECT` tables/vues + `SELECT` séquences + `USAGE` schémas + privilèges par défaut du propriétaire ; Écriture = `SELECT, INSERT, UPDATE, DELETE` + `USAGE, SELECT` séquences + `USAGE` schémas + privilèges par défaut ; Personnalisé = droits par table, `USAGE, SELECT` sur les séquences attachées des tables avec « ajouter », `USAGE` sur leurs schémas, aucun privilège par défaut.
- Modifier = révocation complète puis nouvelle attribution, **dans une transaction**.
- À la création et à la modification : `REVOKE EXECUTE ON FUNCTION … FROM PUBLIC` pour les fonctions `SECURITY DEFINER` de la base dont le propriétaire n'est pas superuser.
- Jamais de mot de passe dans un journal, une URL de la console, le stockage de Basalith ou le navigateur au-delà de l'état de la page ; erreurs passées par `redact`.
- Couper les connexions **du compte seul** (PgBouncer par client, puis `pg_terminate_backend` sur `usename`) ; ne jamais réutiliser `killSessions` (qui coupe toute la base).
- Verrou : toute opération d'écriture passe par `e.lock(ctx)` et `opTimeout`, comme `ResetPassword`.
- Console : aucun trait ni liseré de couleur sur le bord d'un élément actif ou choisi (fond + texte seulement) ; état jamais par la couleur seule ; pas de sondage de la page Comptes.
- Textes en français ; aucun nom, domaine, IP ou fournisseur du porteur dans les fichiers (`monapp`, `exemple.fr`).
- Commits terminés par `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Vérification Go : `make test-short && make lint` ; tests d'intégration (Docker) : `go test -race ./internal/engine/ ./internal/api/` — ils peuvent demander d'être lancés hors bac à sable ; s'ils ne peuvent pas tourner, le dire dans le rapport, ne jamais les marquer `t.Skip` pour passer. Web : dans `web/`, `npx vitest run && npx eslint . && npx tsc -b`.

## Review Focus

1. Lecture seule qui écrit par un chemin détourné (fonction `SECURITY DEFINER` créée **après** le compte, droit donné à `PUBLIC` par une migration) : signalé dans la page, jamais retiré sans clic → tests tâche 4.
2. Table créée par l'application **après** le compte : visible par Lecture et Écriture, invisible par Personnalisé ; `pg_dump` par l'alias `_migrate` la contient → tests tâche 2.
3. Régénérer ou supprimer un compte pendant que l'application a des connexions ouvertes sur la même base : l'application n'est pas coupée → test tâche 3.
4. Suppression de base interrompue entre les comptes et le propriétaire : la reprise supprime les comptes restants, aucun ne peut se connecter → test tâche 3.
5. Compte modifié à la main en SQL (droit ajouté) : affiché « Modifié hors de la console », l'édition repart des droits réels en Personnalisé → test tâche 1.

---

### Task 0: Vérifications préalables (PgBouncer 1.24, Postgres 18)

**Files:**
- Create: `internal/engine/accounts_probe_test.go` (test d'intégration conservé, qui fige les résultats)
- Modify: ce plan, section « Résultats des vérifications » en bas

- [x] **Step 1:** Sur la pile `testenv`, vérifier et figer par des tests :
  - un rôle `monapp.sauvegarde` (LOGIN, SCRAM) se connecte **par le pooler en TLS** à `monapp` et à `monapp_migrate` (`pgbouncer.get_auth` l'accepte) ;
  - `SHOW CLIENTS` donne une colonne d'identifiant de client et l'utilisateur ; `KILL_CLIENT <id>` coupe ce seul client, un autre client de la même base reste connecté ;
  - PgBouncer 1.24 offre-t-il un plafond de connexions **clientes** par utilisateur (`max_user_client_connections`) réglable sans toucher aux autres utilisateurs (section `[users]`, rechargement) ? Mesurer ; ne rien activer dans cette tâche ;
  - Postgres 18 accepte-t-il `ALTER DEFAULT PRIVILEGES … GRANT SELECT ON LARGE OBJECTS` ?
- [x] **Step 2:** Écrire les résultats dans la section du bas.
- [x] **Step 3:** Si `KILL_CLIENT` n'existe pas ou coupe plus que le client visé : **arrêter le plan** et le signaler (spec § 7.5).
- [x] **Step 4:** Commit `test(engine): vérifications préalables des comptes (pooler, Postgres 18)`.

### Task 1: Modèle, noms, marque et lecture des comptes

**Files:**
- Create: `internal/engine/accounts.go`, `internal/engine/accounts_test.go`
- Modify: `internal/engine/errors.go`

**Interfaces:**
- Produces:
  - `type Preset string` ; `PresetRead = "lecture"`, `PresetWrite = "ecriture"`, `PresetCustom = "personnalise"`.
  - `type TableRef struct{ Schema, Table string }`
  - `type TableGrant struct{ TableRef; Select, Insert, Update, Delete bool }`
  - `type AccountSpec struct{ Name string; Preset Preset; Tables []TableGrant; ConnLimit int }` (`Name` = nom court).
  - `type Account struct{ Name, Role string; Preset Preset; Modified bool; AllTables bool; Tables []TableGrant; ConnLimit, OpenConnections int }`
  - `func AccountRole(base, name string) string` ; `func checkAccountName(name string) error` ; `func accountComment(base string, p Preset) string`.
  - `func (e *Engine) ListAccounts(ctx, base string) ([]Account, error)` — rôles marqués de la base, triés par nom ; preset lu dans la marque, puis comparé aux droits réels (catalogue de la base, via `connectDB` superuser) : écart → `Preset: PresetCustom, Modified: true, Tables` = droits réels.
  - `func (e *Engine) AccountTables(ctx, base string) ([]TableRef, error)` — tables et vues des schémas de l'utilisateur, triées.
  - Erreurs : `ErrInvalidAccountName`, `ErrAccountExists`, `ErrAccountNotFound`, `ErrInvalidAccountSpec` (wrappables, `errors.Is`).

- [ ] **Step 1: Tests qui échouent.** Unitaires : `AccountRole("monapp","sauvegarde") == "monapp.sauvegarde"` ; `checkAccountName` accepte `a`, `a_1`, 21 caractères, refuse `""`, `1a`, `A`, `a.b`, 22 caractères ; `accountComment("monapp", PresetRead) == "basalith-compte:v1:monapp:lecture"`. Intégration : un rôle `monapp.x` sans marque, un rôle marqué pour `autre`, et un rôle marqué pour `monapp` ⇒ `ListAccounts("monapp")` ne rend que le dernier ; un compte Lecture auquel on ajoute `GRANT INSERT ON t` à la main ⇒ `Modified: true`, `Preset: personnalise`, `Tables` contient l'INSERT ; `AccountTables` exclut `pg_catalog`/`information_schema`.
- [ ] **Step 2:** `go test ./internal/engine/ -run Account` → FAIL.
- [ ] **Step 3:** Implémenter (lecture seule ; aucune écriture dans cette tâche).
- [ ] **Step 4:** PASS + `make test-short && make lint`.
- [ ] **Step 5:** Commit `feat(engine): comptes d'une base, noms, marque et lecture`.

### Task 2: Créer et modifier un compte

**Files:**
- Modify: `internal/engine/accounts.go`, `internal/engine/accounts_test.go`, `internal/engine/credentials.go`

**Interfaces:**
- Consumes: tâche 1.
- Produces:
  - `type AccountCredentials struct{ Role, Password, AppURL, SessionURL, PgDump string }` — `AppURL` = `postgresql://<rôle>:<mdp>@<PublicHost>:<PoolerPort>/<base>?sslmode=<SSLMode>` (même construction que `BuildCredentials`, utilisateur échappé par `url.UserPassword`), `SessionURL` = même chose sur `<base>_migrate`, `PgDump` = `pg_dump --format=custom --file=<base>.dump "<SessionURL>"`.
  - `func (e *Engine) CreateAccount(ctx, base string, s AccountSpec) (AccountCredentials, error)`
  - `func (e *Engine) UpdateAccount(ctx, base string, s AccountSpec) error` (le nom et la base ne changent pas ; `ConnLimit` peut changer).

- [ ] **Step 1: Tests de sécurité qui échouent** (intégration, à travers le pooler en TLS, avec l'URL rendue) :
  - Lecture : `SELECT` OK sur une table existante **et** sur une table créée par le propriétaire après le compte ; `INSERT`, `UPDATE`, `DELETE`, `TRUNCATE`, `CREATE TABLE`, `CREATE TEMP TABLE` refusés ; appel d'une fonction `SECURITY DEFINER` du propriétaire **existant avant** le compte refusé ; connexion à une autre base refusée ; `pg_dump` par `SessionURL` réussit et la sauvegarde se restaure (`pg_restore` dans une base jetable) avec la table créée après le compte.
  - Écriture : `INSERT/UPDATE/DELETE` OK sur une table créée après, avec une colonne `identity` et une `serial` ; `TRUNCATE`, DDL refusés.
  - Personnalisé : table choisie avec lire+ajouter OK (séquence utilisable), table non choisie refusée, table créée après refusée.
  - Plafond : `ConnLimit: 1` ⇒ la 2ᵉ connexion directe à Postgres est refusée.
  - `UpdateAccount` Lecture → Personnalisé (une table) : la table créée ensuite n'est plus lisible (privilèges par défaut retirés) ; échec au milieu (crochet `beforeStep`) ⇒ droits d'avant intacts (transaction).
  - Erreurs : nom invalide, compte déjà existant, `ConnLimit` 0 ou 21, table inconnue en Personnalisé, Personnalisé sans aucune table ⇒ `ErrInvalidAccountSpec`.
  - Le mot de passe n'apparaît dans aucune erreur renvoyée (`redact`).
- [ ] **Step 2:** FAIL.
- [ ] **Step 3:** Implémenter sous `e.lock`, `checkProject`, transaction par `e.inTx`. Privilèges par défaut : `ALTER DEFAULT PRIVILEGES FOR ROLE <propriétaire> GRANT …` (tables, séquences, schémas ; grands objets selon la tâche 0, sinon `SELECT` sur les grands objets existants). Révocation complète avant toute attribution (y compris `ALTER DEFAULT PRIVILEGES … REVOKE`).
- [ ] **Step 4:** PASS + `make test-short && make lint`.
- [ ] **Step 5:** Commit `feat(engine): créer et modifier un compte restreint`.

### Task 3: Mot de passe, suppression d'un compte, suppression de la base

**Files:**
- Modify: `internal/engine/pooler.go` (+ tests), `internal/engine/accounts.go`, `internal/engine/projects.go` (`Delete`, `deleteRoles`, `deletePending`), tests.

**Interfaces:**
- Produces:
  - `Pooler.KillUserClients(ctx context.Context, user string) error` — `SHOW CLIENTS`, puis `KILL_CLIENT <id>` pour chaque client de `user` (selon la tâche 0) ; aucun client n'est pas une erreur ; tous les faux poolers des tests l'implémentent.
  - `func (e *Engine) ResetAccountPassword(ctx, base, name string) (AccountCredentials, error)` — même contrat que `ResetPassword` (identifiants renvoyés même en cas d'erreur après `ALTER ROLE`).
  - `func (e *Engine) DeleteAccount(ctx, base, name string) error` — coupe (pooler puis `pg_terminate_backend` sur `usename = <rôle>`), `DROP OWNED BY` dans la base, `DROP ROLE`.
  - `Delete(base)` supprime d'abord tous les comptes marqués de la base, avant l'explorateur et le propriétaire ; `deletePending` et la reprise traitent aussi des comptes restants.

- [ ] **Step 1: Tests qui échouent.** Application connectée (rôle propriétaire, par le pooler) + compte connecté : `ResetAccountPassword` coupe le compte, l'application continue (une requête après réussit) ; l'ancien mot de passe ne se connecte plus, le nouveau oui. `DeleteAccount` : même chose, et le rôle n'existe plus. `Delete` de la base avec deux comptes : plus aucun rôle `monapp.*` ; `Delete` interrompu après les comptes (crochet) puis relancé : terminé, aucun rôle restant capable de se connecter. `KillUserClients` sur un faux et sur le vrai PgBouncer.
- [ ] **Step 2:** FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** PASS + `make test-short && make lint`.
- [ ] **Step 5:** Commit `feat(engine): régénérer et supprimer un compte, comptes supprimés avec leur base`.

### Task 4: Chemins détournés signalés et « Restreindre »

**Files:**
- Modify: `internal/engine/accounts.go`, tests.

**Interfaces:**
- Produces:
  - `type WarningKind string` : `"security_definer"`, `"public_grant"`, `"rls"`.
  - `type AccountWarning struct{ Kind WarningKind; Object string; Privileges []string; Text string; Restrictable bool }` — `Object` = `schema.nom` (fonction : avec sa signature `schema.nom(args)`).
  - `func (e *Engine) AccountWarnings(ctx, base string) ([]AccountWarning, error)` — fonctions `SECURITY DEFINER` encore exécutables par `PUBLIC` (propriétaire non superuser) ; droits de table ou de schéma donnés à `PUBLIC` (dont `CREATE` sur un schéma) et privilèges par défaut à `PUBLIC` ; tables à RLS active **seulement s'il existe un compte Lecture** (texte : « pg_dump échouera : la table t a la sécurité par ligne activée », `Restrictable: false`).
  - `func (e *Engine) RestrictPublic(ctx, base string, kind WarningKind, object string) error` — retire à `PUBLIC` exactement ce qui est signalé pour cet objet ; refuse un objet non signalé.
  - Textes (exacts) : fonction — « La fonction X peut écrire avec les droits du propriétaire, quel que soit le compte » ; droit public — « Tout compte peut <droits en mots> dans X » (ajouter des lignes, modifier des lignes, supprimer des lignes, vider la table, créer des objets).

- [ ] **Step 1: Tests qui échouent.** Fonction `SECURITY DEFINER` créée après un compte Lecture : signalée ; le compte peut l'appeler et écrire ; `RestrictPublic` ⇒ appel refusé, l'application (propriétaire) l'appelle toujours. `GRANT INSERT ON t TO PUBLIC` : signalé, `RestrictPublic` le retire, rien d'autre ne change. `CREATE` sur `public` à `PUBLIC` : signalé. RLS : signalée seulement s'il y a un compte Lecture. `RestrictPublic` sur un objet non signalé ⇒ erreur. Aucun avertissement n'est corrigé sans appel explicite.
- [ ] **Step 2:** FAIL. - [ ] **Step 3:** Implémenter. - [ ] **Step 4:** PASS + `make test-short && make lint`.
- [ ] **Step 5:** Commit `feat(engine): chemins détournés des comptes, signalés et restreints sur demande`.

### Task 5: Restauration

**Files:**
- Modify: `internal/engine/replace.go` (ou l'appelant de `Replace` dans la commande `restore`), `cmd/basalith` (sortie de `restore`), `internal/engine/accounts.go`, tests.

**Interfaces:**
- Produces: `func (e *Engine) ReapplyAccounts(ctx, base string) (missing []TableRef, err error)` — après l'échange de `restore --replace` : rôles tout faits réappliqués en entier, Personnalisés pour les tables encore présentes (même schéma et nom) ; renvoie les tables disparues.

- [ ] **Step 1: Tests qui échouent.** `restore --replace` d'une sauvegarde sans la table `t2` : le compte Lecture lit les nouvelles tables ; le compte Personnalisé (t1, t2) lit t1, `missing == [public.t2]` et la sortie de la commande cite `public.t2`. `restore` vers une nouvelle base : sortie « Aucun compte n'est copié : recrée-les dans la page Comptes. »
- [ ] **Step 2:** FAIL. - [ ] **Step 3:** Implémenter. - [ ] **Step 4:** PASS + `make test-short && make lint`.
- [ ] **Step 5:** Commit `feat(restore): droits des comptes réappliqués après un remplacement`.

### Task 6: API des comptes

**Files:**
- Create: `internal/api/accounts.go`, `internal/api/accounts_test.go`
- Modify: `internal/api/api.go` (routes, interface du moteur si l'API en a une), `web/src/api-types.ts`

**Interfaces:**
- Consumes: tâches 1-4.
- Produces (JSON, `Cache-Control: no-store`, session + CSRF comme l'existant, erreurs typées : 400 nom/spéc invalide, 404 base ou compte, 409 déjà existant) :
  - `GET /api/v1/projects/{name}/accounts` → `{ owner: { role }, accounts: Account[], tables: TableRef[], warnings: AccountWarning[] }`
  - `POST /api/v1/projects/{name}/accounts` body `{ name, preset, tables, connLimit }` → 201 `{ account, credentials }`
  - `PUT /api/v1/projects/{name}/accounts/{account}` body `{ preset, tables, connLimit }` → 200 `{ account }`
  - `POST /api/v1/projects/{name}/accounts/{account}/reset-password` → 200 `{ credentials }`
  - `DELETE /api/v1/projects/{name}/accounts/{account}` → 204
  - `POST /api/v1/projects/{name}/accounts/restrict` body `{ kind, object }` → 200 `{ warnings }`
  - JSON en camelCase : `name, role, preset, modified, allTables, tables, connLimit, openConnections` ; `credentials: { role, password, appUrl, sessionUrl, pgDump }` ; `warning: { kind, object, privileges, text, restrictable }`.
  - Types TS correspondants dans `api-types.ts`.

- [ ] **Step 1: Tests qui échouent** (faux moteur comme les tests existants de l'API) : chaque route, codes d'erreur, `no-store`, CSRF exigé sur les écritures, le mot de passe n'apparaît que dans les réponses POST création et reset, et jamais dans le journal (capturer `slog`).
- [ ] **Step 2:** FAIL. - [ ] **Step 3:** Implémenter. - [ ] **Step 4:** PASS + `make test-short && make lint` + `npx tsc -b`.
- [ ] **Step 5:** Commit `feat(api): comptes d'une base`.

### Task 7: Page Comptes dans la console

**Files:**
- Create: `web/src/pages/base/Accounts.tsx`, `web/src/pages/base/AccountPanel.tsx`, tests
- Modify: `web/src/main.tsx` (route `/projets/:name/comptes`), `web/src/layout/Sidebar.tsx` (entrée « Comptes », icône lucide `Users`, dans le groupe « Configurer », entre Connexion et Réglages), `web/src/layout/CommandPalette.tsx` (« Comptes de <nom> »), `web/src/styles.css`

**Interfaces:**
- Consumes: routes et types de la tâche 6 ; `CopyButton` ; le panneau latéral de `pages/explorer/RowPanel.tsx` (classes `.xside`) comme modèle.

- [ ] **Step 1: Tests qui échouent.**
  - Liste : ligne propriétaire « propriétaire, tous les droits » (non modifiable, lien « Mot de passe dans Réglages ») ; une ligne par compte : nom, rôle (« Lecture seule », « Lecture-écriture des données », « Personnalisé »), portée (« toutes les tables » / « N tables »), plafond, connexions ouvertes ; « Modifié hors de la console » quand `modified` ; menu ⋯ (Modifier, Régénérer le mot de passe, Supprimer) au clavier.
  - Une lecture à l'ouverture et une après chaque action ; aucune sur un minuteur avancé de 5 min.
  - Panneau de création : nom (validation `^[a-z][a-z0-9_]{0,20}$`, aperçu `monapp.<nom>`), trois rôles en radios, plafond (1-20, défaut 2), et pour Personnalisé les tables groupées par schéma, quatre cases par table, une case « tout » par schéma et par colonne de droits ; « Créer » désactivé tant que la spéc est invalide ; un seul POST même sur double clic.
  - Après création ou régénération : mot de passe, URL Application, URL pg_dump (session) et commande `pg_dump` avec copie ; masqués par défaut ; fermeture avec confirmation « Le mot de passe ne sera plus affiché. Tu l'as copié ? » ; le mot de passe n'est ni dans l'URL, ni dans `history.state`, ni dans le stockage (test comme `NewDatabase.test.tsx`).
  - Modification d'un compte `modified` : le panneau part des droits réels, en Personnalisé.
  - Suppression : confirmation par saisie du nom complet `monapp.<nom>`.
  - Avertissements : liste en tête avec texte exact et bouton « Restreindre » quand `restrictable` ; après clic, la liste est relue.
  - Barre latérale et palette : entrée « Comptes » à la bonne place ; aucun trait de couleur sur l'entrée active.
- [ ] **Step 2:** FAIL. - [ ] **Step 3:** Implémenter. - [ ] **Step 4:** dans `web/`, `npx vitest run && npx eslint . && npx tsc -b` → PASS.
- [ ] **Step 5:** Commit `feat(console): page Comptes d'une base`.

### Task 8: Documentation et vérification complète

**Files:**
- Modify: `CHANGELOG.md` (« Ajouté »), `docs/installation.md` (section sur la connexion : comptes restreints, cas de la sauvegarde externe avec la commande `pg_dump`)

- [ ] **Step 1:** CHANGELOG : « **Comptes d'une base** : page Comptes pour créer des rôles restreints (lecture seule, lecture-écriture des données, ou tables et droits choisis), joignables par le pooler ; un compte Lecture seule permet un `pg_dump` complet par l'alias de session. » Doc : un paragraphe et la commande.
- [ ] **Step 2:** `make test` (intégration comprise, Docker), puis web, puis `make build` → tout vert ; noter tout test qui n'a pas pu tourner.
- [ ] **Step 3:** Commit `docs: comptes d'une base`.

## Résultats des vérifications (tâche 0)

Mesuré le 2026-11-15 sur PgBouncer **1.24.0** (configuration de production de `poolersetup` : TLS obligatoire, `hba.conf`, `auth_query` sur `pgbouncer.get_auth`) et Postgres **18.6**. Figé par `internal/engine/accounts_probe_test.go` (`TestProbe_*`, intégration).

**Verdict : `KILL_CLIENT` existe et coupe le seul client visé. Le plan continue.**

**(a) Connexion d'un compte.** Un rôle `"monapp.sauvegarde"` (LOGIN, SCRAM, NOINHERIT, `CONNECT` sur `monapp`) se connecte par le pooler en TLS (`sslmode=require`, `tls = TLSv1.3/…` dans `SHOW CLIENTS`) à `monapp` et à `monapp_migrate` ; `get_auth` et `hba.conf` l'acceptent sans changement. `sslmode=disable` est refusé (hba), un mauvais mot de passe aussi. Après `ALTER ROLE … PASSWORD`, l'ancien mot de passe est refusé et le nouveau accepté dès la connexion suivante (get_auth relu à chaque connexion), mais **un client déjà connecté reste utilisable** : la coupure par client est nécessaire.

**(b) `SHOW CLIENTS` / `KILL_CLIENT`.**
- Colonnes de `SHOW CLIENTS` (1.24.0) : `type user database replication state addr port local_addr local_port connect_time request_time wait wait_us close_needed ptr link remote_pid tls application_name prepared_statements id`. L'identifiant est `id` (entier, rendu en texte par le protocole simple ; croissant : observé, non vérifié par un test) ; l'utilisateur est `user`, nom du rôle tel quel (`monapp.sauvegarde`, sans guillemets).
- Syntaxe : `KILL_CLIENT <id>` (entier nu, ex. `KILL_CLIENT 8`), à la console, protocole simple.
- Effet mesuré : le client visé est coupé, et sa connexion serveur aussi (transaction ouverte : la session Postgres disparaît, elle n'est pas rendue au pool). Restent utilisables : l'autre client du même compte, son client sur l'alias, l'application en mode transaction et en mode session. Un client en mode session (`<base>_migrate`, celui de `pg_dump`) se coupe de la même façon.
- Id inconnu (client parti entre `SHOW CLIENTS` et `KILL_CLIENT`) : erreur `client not found`, SQLSTATE `08P01` ; la console reste utilisable. `KillUserClients` doit la traiter comme un succès.
- Recommandation tâche 3 : `SHOW CLIENTS`, filtrer `user = <rôle>` (comparaison exacte), `KILL_CLIENT <id>` pour chacun après validation de `id` comme entier (`strconv.Atoi`), ignorer `client not found`. Puis `pg_terminate_backend` sur `usename`. Mesuré : toute connexion ouverte après `ALTER ROLE` avec l'ancien mot de passe est refusée. Non mesuré : un client dont l'authentification a commencé juste avant `ALTER ROLE` pourrait finir ; couper donc **après** `ALTER ROLE` (et, pour `DeleteAccount`, après avoir retiré `LOGIN`), jamais avant.

**(c) Plafond de connexions clientes par utilisateur.**
- `max_user_client_connections` existe en 1.24.0 (`SHOW CONFIG` : défaut 0 = sans limite, `changeable = yes`) ; `SHOW USERS` a les colonnes `name pool_size reserve_pool_size pool_mode max_user_connections current_connections max_user_client_connections current_client_connections`.
- **Global** (`SET max_user_client_connections = N` à la console, mesuré ; même réglage dans `[pgbouncer]` : observé, non testé) : vaut pour chaque utilisateur, application comprise (le 3ᵉ client du propriétaire est refusé à 2). Inutilisable pour un compte seul.
- **Par utilisateur** : `[users]` avec `monapp.sauvegarde = max_user_client_connections=N` fonctionne, y compris pour un utilisateur servi par `auth_query` et par un fichier inclus (`[users]` puis `%include /etc/pgbouncer/aliases/users.ini`). L'application n'est pas touchée. Le plafond compte les clients de l'utilisateur sur toutes ses bases (base + alias). Refus : `FATAL: client connections exceeded (max_user_client_connections)`, SQLSTATE `08P01`, vérifié **avant** l'authentification.
- Pièges : (1) la clé s'écrit **sans guillemets** — `"monapp.sauvegarde" = …` est une erreur de syntaxe qui arrête le chargement (observé au journal, non vérifié par un test) ; (2) **retirer la ligne ne retire pas le plafond** : PgBouncer garde la dernière valeur, il faut écrire `=0` explicitement (puis on peut retirer la ligne) ; (3) abaisser le plafond ne coupe pas les clients déjà ouverts ; (4) `RELOAD` répond OK même quand la configuration ne se charge pas (fichier inclus absent, mesuré ; erreur de syntaxe, observé : `config file loading failed` au journal seulement, l'ancienne configuration reste) — toute écriture doit être confirmée par `SHOW USERS`, comme `reloadAndConfirm` pour les alias ; (5) une erreur de syntaxe dans un fichier inclus arrête le chargement du reste du fichier (observé au journal, non vérifié par un test). (2), (3) et le RELOAD sur fichier absent sont mesurés par `TestProbe_PerUserClientCap`.
- Recommandation tâches 2-3 : ne **pas** activer le plafond PgBouncer dans ce plan. Il demanderait de changer `poolersetup.Ini` (section `[users]` + `%include`, donc une réinstallation de la configuration sur les serveurs existants), un nouveau fichier écrit par la console avec verrou, l'écriture explicite de `=0` à la suppression d'un compte, et une confirmation par `SHOW USERS` ; un fichier inclus absent au démarrage serait de plus un risque pour tout le pooler (non mesuré au démarrage). Le `CONNECTION LIMIT` Postgres (spec § 7.2) protège la base ; la limite globale du pooler (`max_client_conn`) reste partagée, comme le prévoit la spec § 8. `current_client_connections` de `SHOW USERS` peut en revanche servir à compter les connexions ouvertes d'un compte côté pooler, si la tâche 1 le souhaite (sinon `pg_stat_activity`).

**(d) Grands objets.** Postgres 18.6 accepte `ALTER DEFAULT PRIVILEGES FOR ROLE <propriétaire> GRANT SELECT ON LARGE OBJECTS TO <rôle>` (posé par le superuser, connecté à la base : `pg_default_acl` est par base, ligne `defaclobjtype = 'L'`, `defaclnamespace = 0`). `IN SCHEMA` est refusé pour les grands objets. Le droit vaut pour les grands objets créés **ensuite** par le propriétaire (`lo_get` OK, `lo_put` refusé), pas pour ceux d'avant : pour eux, `GRANT SELECT ON LARGE OBJECT <oid> TO <rôle>` un par un. La révocation `ALTER DEFAULT PRIVILEGES FOR ROLE <propriétaire> REVOKE SELECT ON LARGE OBJECTS FROM <rôle>` fonctionne. `lo_compat_privileges` est off (sans droit : `permission denied`). Recommandation tâche 2 : privilège par défaut sur les grands objets pour Lecture et Écriture (`SELECT` seulement), plus `GRANT SELECT` sur les grands objets existants du propriétaire (`pg_largeobject_metadata WHERE lomowner = <propriétaire>`), et `REVOKE` des deux dans la révocation complète. `DROP OWNED BY` devrait retirer ces privilèges à la suppression (attendu d'après la doc de Postgres, non mesuré ici : à couvrir par le test de la tâche 3).

**Outillage de test.** La pile TLS se démarre par `testenv.StartStackWith(t, testenv.Options{TLSDir: …})` ; la console n'y est joignable que depuis 127.0.0.1 du conteneur : `accounts_probe_test.go` fournit `startProbe` (certificat autosigné, relais de la console, moteur branché dessus, `monapp` créée par `Engine.Create`), réutilisable par les tests des tâches 2-3 qui doivent passer par le pooler en TLS.
