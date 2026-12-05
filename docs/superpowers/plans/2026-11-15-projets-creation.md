# Projets, barre latérale et Nouvelle base — plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ranger la liste des projets (serveur, bases à regarder, toutes les bases), réorganiser la barre latérale, réunir les deux pages du serveur sous onglets et faire de « Nouvelle base » une page en trois étapes qui finit sur le `.env` de l'ORM choisi.

**Architecture:** Presque tout est dans la console React (`web/src`) ; un seul ajout d'API en lecture (`statusCause` sur `/api/v1/projects`). Les morceaux du panneau Connexion sont extraits en composants partagés et réutilisés par l'étape 3. Le rangement de la liste est calculé dans le navigateur par des fonctions pures testées.

**Tech Stack:** Go 1.x (pgx, testify) ; React 19, react-router, lucide-react, vitest ; CSS en jetons (`web/src/styles.css`).

**Spec:** `docs/superpowers/specs/2026-11-15-projets-creation-design.md` (§ 8 « Précisions » fait foi sur la maquette). Maquette : `docs/design/maquettes/projets-creation.html`.

## Global Constraints

- Aucune nouvelle dépendance.
- **Aucun trait ni liseré de couleur sur le bord d'un élément actif** (menu, liste, option, onglet à choix) : l'élément actif se signale par son fond et son texte. Règle du porteur, sans exception.
- Jetons de couleur existants seulement (`--s0…--s4`, `--b1…--b3`, `--t1…--t3`, `--ok`, `--warn`, `--err` et leurs variantes) ; aucune couleur nouvelle.
- Le mot de passe d'une base ne va jamais dans une URL, l'état du routeur au-delà de la page, `localStorage`, `sessionStorage` ni la console du navigateur.
- Sondage de la liste des projets inchangé : une lecture de `/api/v1/server` et une de `/api/v1/projects` par sondage (`useVisiblePoll`), plus l'activité (`useActivity`) comme aujourd'hui ; onglet visible seulement. La barre latérale ne sonde jamais.
- Accessibilité : vrais titres, état jamais par la couleur seule, cibles ≥ 24 px, clavier, lisible à 360 px de large.
- Textes de l'interface en français ; pas de nom, domaine ou e-mail du porteur dans les fichiers (exemples : `monapp`, `exemple.fr`).
- Commits terminés par `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Vérification avant chaque commit côté web : dans `web/`, `npx vitest run`, `npx eslint .`, `npx tsc -b` ; côté Go : `make test-short && make lint`.

## Review Focus

1. Création qui échoue (nom déjà pris, 500) : on reste à l'étape 2, message de l'API visible, nom intact, aucune seconde base créée par un double clic → test dans la tâche 6.
2. Mot de passe après création : absent de `location.href`, de `history.state` et de tout stockage ; perdu au rechargement, qui ramène à l'étape 1 sans nouvel appel `POST` → test dans la tâche 6.
3. Recherche dans la liste avec majuscules, espaces autour, ou sans résultat : filtre insensible à la casse et aux espaces de bord, message « Aucune base ne contient « x » » → test dans la tâche 3.
4. Favoris et liens vers `/etat` et l'ancienne page de configuration : `/etat` mène à `/serveur` (remplacement d'historique), le lien Santé « server » d'une base mène à `/serveur` → test dans la tâche 5.
5. Panneau Connexion ouvert depuis la liste puis changement de page : il se ferme ; ouvert sur une base puis passage à une autre base : il se ferme et ne se rouvre pas au retour → test dans la tâche 2.

---

### Task 1: Cause de l'état sur `/api/v1/projects`

**Files:**
- Modify: `internal/status/basejudge.go` (type `BaseVerdict`, boucle `reasonOrder`)
- Modify: `internal/api/projects.go` (type de projet, ligne ~132)
- Modify: `web/src/api-types.ts` (type `Project`)
- Test: `internal/status/basejudge_test.go`, `internal/api/projects_test.go`

**Interfaces:**
- Produces: `status.BaseVerdict.ReasonCode string` — le `Code` de la cause qui a donné `Reason` (`slow|locks|connections|errors|server|backup`), `""` si `Reason` est vide. JSON de projet : `"statusCause": string` (vide si sain). TS : `Project.statusCause: string`.

- [ ] **Step 1: Tests qui échouent.** Dans `basejudge_test.go`, `TestJudgeBase_ReasonCode` : une base avec sauvegarde en retard → `ReasonCode == "backup"` et `Reason` inchangé ; connexions à 85 % → `"connections"` ; base saine → `""` (réutiliser les fabriques d'entrées des tests voisins). Dans `projects_test.go`, `TestProjects_StatusCause` : la réponse JSON d'une base en attention porte `statusCause` égal au code, une base saine `""`.
- [ ] **Step 2:** `go test ./internal/status/ ./internal/api/ -run 'ReasonCode|StatusCause'` → FAIL.
- [ ] **Step 3:** Ajouter `ReasonCode` à `BaseVerdict`, l'affecter dans la même branche que `Reason` ; ajouter `StatusCause string \`json:"statusCause"\`` au projet de l'API, rempli depuis `x.verdict.ReasonCode` ; ajouter `statusCause: string` au type TS `Project` (et aux fabriques de projets des tests web qui construisent un `Project` complet, si `tsc` l'exige).
- [ ] **Step 4:** `go test -race ./internal/status/ ./internal/api/` → PASS ; `make test-short && make lint` ; dans `web/`, `npx tsc -b`.
- [ ] **Step 5:** Commit `feat(api): cause de l'état d'une base dans la liste des projets`.

### Task 2: Panneau Connexion partagé et ouvrable depuis la liste

**Files:**
- Create: `web/src/connect/parts.tsx` (composants extraits)
- Modify: `web/src/connect/ConnectPanel.tsx`, `web/src/connect/ConnectContext.tsx`
- Test: `web/src/connect/parts.test.tsx`, `web/src/connect/ConnectContext.test.tsx`

**Interfaces:**
- Produces (`parts.tsx`), sans changement de rendu pour le panneau :
  - `ConnVariables({ connection, shown, onToggleShown }: { connection: Connection; shown: boolean; onToggleShown: () => void })` — les deux variables (`DATABASE_URL`, `DIRECT_URL`), masquées sauf si `shown`, avec bouton afficher/masquer et copie du `.env` (`envFile`).
  - `OrmGuideView({ orm, connection }: { orm: Orm; connection: Connection })` — installation épinglée, **tous** les fichiers de `ormGuide(orm)` avec onglets de fichier, et la note de migration actuelle (« Contre Basalith, lance `prisma migrate deploy` … P3014 ») pour Prisma.
  - `DirectView({ connection }: { connection: Connection })` — paramètres à plat (`connParams`) et `psql`.
  - `Step` exporté tel quel.
- Produces (`ConnectContext.tsx`): `openConnect(connection?: Connection, name?: string)` — sans `name`, comportement actuel (base de l'URL) ; avec `name`, ouvre le panneau pour cette base même hors d'une page de base.
- Consumes: `snippets.ts` (`Orm`, `ormGuide`, `envFile`), `connect/url.ts` (`connParams`, `maskUrl`).

- [ ] **Step 1: Tests qui échouent.**
  - `parts.test.tsx` : `ConnVariables` masque le mot de passe par défaut et l'affiche après le bouton ; `OrmGuideView` pour `prisma7` liste les trois fichiers de `ormGuide("prisma7")` et la commande `prisma migrate deploy` ; pour `drizzle` ses deux fichiers ; `DirectView` montre l'hôte et `psql` sans mot de passe.
  - `ConnectContext.test.tsx` : `openConnect(undefined, "monapp")` depuis `/` affiche le panneau de `monapp` ; une navigation vers `/serveur` le ferme ; ouvert sur `/projets/a`, passer à `/projets/b` le ferme et revenir à `/projets/a` ne le rouvre pas ; arriver avec `state.connect === true` l'ouvre toujours ; arriver avec `state.connection` ne l'ouvre plus (chemin retiré).
- [ ] **Step 2:** `npx vitest run src/connect` → FAIL.
- [ ] **Step 3:** Extraire les composants dans `parts.tsx` et les utiliser dans `ConnectPanel` (son JSX et ses tests existants inchangés) ; dans `ConnectProvider`, retenir le nom ouvert, rendre le panneau quand `opened.name === name` **ou** quand l'adresse n'est pas une page de base, fermer à tout changement de `location.pathname` ; retirer `connectionFrom` et la lecture de `state.connection`.
- [ ] **Step 4:** `npx vitest run && npx eslint . && npx tsc -b` → PASS (tous les tests existants du panneau aussi).
- [ ] **Step 5:** Commit `refactor(console): morceaux du panneau Connexion partagés, ouverture depuis la liste`.

### Task 3: Liste des projets rangée

**Files:**
- Create: `web/src/pages/projects/rank.ts` (fonctions pures)
- Modify: `web/src/pages/Projects.tsx`, `web/src/styles.css`
- Test: `web/src/pages/projects/rank.test.ts`, `web/src/pages/Projects.test.tsx`

**Interfaces:**
- Consumes: `Project.statusCause` (tâche 1), `openConnect(undefined, name)` (tâche 2), `useActivity`, `useVisiblePoll`, `Sparkline`, `isBackupStale`, `LEVELS`.
- Produces (`rank.ts`):
  - `watchList(projects: Project[]): Project[]` — bases `alerte` puis `attention`, chacune triée par nom ; jamais les saines.
  - `sortByActivity(projects: Project[], series: Record<string, (number | null)[]>): Project[]` — somme de la série (`null` = 0) décroissante, puis nom.
  - `filterByName(projects: Project[], query: string): Project[]` — `query.trim()` insensible à la casse, sous-chaîne du nom ; requête vide → tout.
  - `causeLabel(code: string): string` — `slow`→« Lenteur », `locks`→« Verrous », `connections`→« Connexions », `errors`→« Erreurs », `server`→« Serveur », `backup`→« Sauvegarde », autre→« Attention ».
  - `causeTarget(name: string, code: string): { to: string; label: string }` — `backup` → `/projets/<nom>/sauvegardes`, « Voir les sauvegardes » ; sinon `/projets/<nom>/sante`, « Voir la santé ».

- [ ] **Step 1: Tests qui échouent.** `rank.test.ts` pour chaque fonction, dont : `filterByName` avec `"  MonApp "` trouve `monapp` ; `sortByActivity` avec séries `[1,null,2]` et `[5]` met la seconde d'abord, égalité départagée par nom ; `watchList` met une `alerte` avant une `attention`. `Projects.test.tsx` (remplace les attentes de cartes) :
  - ligne du serveur : lien vers `/serveur`, texte « Serveur : <niveau> », CPU, RAM, disque ;
  - « À regarder » absent si toutes saines ; présent avec la raison `statusReason`, l'étiquette `causeLabel` et le lien `causeTarget` sinon ;
  - tableau : une ligne par base dans l'ordre `sortByActivity`, en-têtes Base, Activité, Taille, Connexions, Tables, Sauvegarde ; sauvegarde en retard avec la classe d'avertissement ; « ? » pour `tablesUnknown` ;
  - recherche : saisir « boU » ne garde que `boutique` ; « zzz » affiche « Aucune base ne contient « zzz » » ;
  - bouton « Connexion » d'une ligne appelle `openConnect(undefined, "<nom>")` ;
  - zéro base : « Aucune base pour l'instant » et le bouton « Nouvelle base » ; le bouton de l'en-tête est toujours présent ;
  - les messages de suppression et d'avertissement de retour restent ;
  - le nombre d'appels à `/api/v1/server` et `/api/v1/projects` par sondage reste 1 chacun.
- [ ] **Step 2:** `npx vitest run src/pages/projects src/pages/Projects.test.tsx` → FAIL.
- [ ] **Step 3:** Écrire `rank.ts` puis la page selon la spec § 5.1 et la maquette (écran 1) ; styles dans `styles.css` avec les jetons existants ; sous 720 px, colonnes Connexions et Tables masquées.
- [ ] **Step 4:** `npx vitest run && npx eslint . && npx tsc -b` → PASS.
- [ ] **Step 5:** Commit `feat(console): liste des projets rangée (serveur, à regarder, toutes les bases)`.

### Task 4: Barre latérale réorganisée

**Files:**
- Modify: `web/src/layout/Sidebar.tsx`, `web/src/layout/Shell.tsx`, `web/src/layout/BaseSwitcher.tsx`, `web/src/layout/CommandPalette.tsx`, `web/src/styles.css`
- Test: `web/src/layout/Sidebar.test.tsx`, `web/src/layout/Shell.test.tsx`, `web/src/layout/CommandPalette.test.tsx`

**Interfaces:**
- Produces: `baseGroups(name: string): { title?: string; entries: Entry[] }[]` — groupes avec titre facultatif (au lieu de `Entry[][]`) ; `outsideGroups` de même forme. Groupes dans une base, dans cet ordre : sans titre [Accueil, Tables, SQL] ; « Surveiller » [Santé, Sauvegardes] ; « Configurer » [Connexion (`action: "connect"`), Réglages] ; bas [Tous les projets, Serveur]. Hors base : [Projets, Nouvelle base] ; « Bases » (liste lue) ; bas [Serveur]. `Serveur` pointe vers `/serveur`, sans `end` (actif aussi sur `/serveur/configuration`).
- Produces: `useBaseList` relu à chaque changement de base et sur un signal de création (`refreshBases()` exporté par un petit contexte ou un événement — au choix de l'implémenteur, testé), jamais sondé.
- Consumes: tâche 5 pour l'adresse `/serveur/configuration` (seulement l'adresse ; aucun code partagé).

- [ ] **Step 1: Tests qui échouent.** `Sidebar.test.tsx` : dans `/projets/monapp`, l'ordre exact des libellés et des titres de groupe ci-dessus ; « Réglages » a pour infobulle et `aria-label` (barre repliée) « Réglages de la base » ; le sélecteur de base est en tête de la barre avec pastille de l'état lu sur `/api/v1/projects` (une lecture au montage, une au changement de base, aucune sur un minuteur avancé de 5 min) ; hors base : Projets, Nouvelle base, « Bases », Serveur ; aucune entrée « État du serveur ». `Shell.test.tsx` : l'en-tête n'affiche plus de sélecteur de base, il affiche le titre de la page ; le bouton « Connect » d'une base reste. `CommandPalette.test.tsx` : plus d'option « État du serveur » ; option « Serveur » vers `/serveur` ; options de la base courante avec les nouveaux libellés.
- [ ] **Step 2:** `npx vitest run src/layout` → FAIL.
- [ ] **Step 3:** Implémenter ; le sélecteur actuel (`BaseSwitcher`) est déplacé dans la barre (même menu, même clavier) ; barre repliée : titres de groupe remplacés par des séparateurs ; **aucun trait de couleur sur l'entrée active**.
- [ ] **Step 4:** `npx vitest run && npx eslint . && npx tsc -b` → PASS.
- [ ] **Step 5:** Commit `feat(console): barre latérale par groupes, sélecteur de base dans la barre`.

### Task 5: Page Serveur à deux onglets

**Files:**
- Create: `web/src/pages/server/ServerTabs.tsx`
- Modify: `web/src/main.tsx`, `web/src/pages/status/Status.tsx`, `web/src/pages/server/Server.tsx`, `web/src/pages/base/Health.tsx:39`, `web/src/layout/Shell.tsx` (titres de page), `web/src/styles.css`
- Test: `web/src/pages/server/ServerTabs.test.tsx`, tests existants de `Status` et `Server`

**Interfaces:**
- Produces: routes `/serveur` (cadre + `Status`), `/serveur/configuration` (cadre + `Server`), `/etat` → `<Navigate to="/serveur" replace />`. `ServerTabs({ children })` : `<h1>Serveur</h1>`, sous-ligne « Postgres X » (lecture unique de `/api/v1/server`), onglets `NavLink` « Santé » (`/serveur`, `end`) et « Configuration » (`/serveur/configuration`), `aria-current="page"` sur l'onglet ouvert.
- Consumes: rien des tâches 3-4.

- [ ] **Step 1: Tests qui échouent.** `ServerTabs.test.tsx` : `/serveur` montre l'onglet Santé ouvert et le contenu de `Status` ; `/serveur/configuration` l'onglet Configuration et le contenu de `Server` ; `/etat` aboutit sur `/serveur` sans entrée d'historique en plus ; un seul `h1` (« Serveur ») sur chaque onglet ; seul le sondage de l'onglet affiché tourne (aucun appel à `/api/v1/server/inventaire` sur l'onglet Santé). `Health` : la cause `server` mène à `/serveur`.
- [ ] **Step 2:** `npx vitest run src/pages/server src/pages/status src/pages/base` → FAIL.
- [ ] **Step 3:** Implémenter ; retirer les `<h1>` de `Status` et `Server` (leurs sous-titres restent) ; titres d'en-tête du Shell : « Serveur » pour `/serveur` et `/serveur/configuration` ; l'onglet ouvert est souligné par sa couleur de texte et son fond, **sans trait de couleur**.
- [ ] **Step 4:** `npx vitest run && npx eslint . && npx tsc -b` → PASS.
- [ ] **Step 5:** Commit `feat(console): page Serveur réunie (Santé, Configuration)`.

### Task 6: Nouvelle base en trois étapes

**Files:**
- Modify: `web/src/pages/NewDatabase.tsx` (devient une page), `web/src/main.tsx` (route `/nouvelle-base` = la page seule), `web/src/styles.css`
- Test: `web/src/pages/NewDatabase.test.tsx`

**Interfaces:**
- Consumes: `ConnVariables`, `OrmGuideView`, `DirectView`, `Step` (tâche 2) ; `refreshBases()` (tâche 4) ; `NAME_RE` ; `ServerInfo.backupTime`, `ServerInfo.backupsEnabled` ; `POST /api/v1/projects` → `CreatedProject` (`connection`).
- Produces: clé `localStorage` `basalith.nouvelle-base.orm` (valeurs `prisma7|prisma6|drizzle|autre`), lue et écrite dans un `try/catch`.

- [ ] **Step 1: Tests qui échouent.**
  - Étape 1 : titre « Nouvelle base », étapes « Nom », « Ton projet », « Connexion » avec l'étape courante annoncée (`aria-current="step"`) ; « Continuer » désactivé pour `1abc`, activé pour `monapp` ; Entrée passe à l'étape 2 ; « Sera créé » montre `monapp`, `monapp_migrate`, « chaque nuit vers <backupTime> », ou « non sauvegardée : module Sauvegardes désactivé » si `backupsEnabled` est faux ; Annuler mène à `/`.
  - Étape 2 : quatre radios (Prisma 7, Prisma 6, Drizzle, Autre), défaut Prisma 7 sans stockage, défaut = valeur stockée sinon ; stockage qui lève une exception → Prisma 7, aucune erreur ; Retour garde le nom ; **aucun `POST` avant « Créer la base »**.
  - Création : un seul `POST` même après deux clics rapides ; erreur 409 → reste à l'étape 2, message de l'API, nom intact.
  - Étape 3 : titre « monapp est prête », bandeau de création, `ConnVariables` avec le vrai mot de passe masqué, guide de l'ORM choisi (Prisma 7 : trois fichiers et `prisma migrate deploy`) ; « Autre » : variables puis `DirectView` ; rappel « En quittant cette page, le mot de passe n'est plus affiché. Tu pourras en générer un nouveau dans Réglages. » ; « Ouvrir la base » mène à `/projets/monapp` ; `refreshBases()` appelé une fois.
  - Secret : après création, le mot de passe n'apparaît ni dans `window.location.href`, ni dans `JSON.stringify(window.history.state)`, ni dans `localStorage`/`sessionStorage` ; un remontage de la page (rechargement simulé) revient à l'étape 1 sans `POST`.
- [ ] **Step 2:** `npx vitest run src/pages/NewDatabase.test.tsx` → FAIL.
- [ ] **Step 3:** Implémenter selon la spec § 5.4 et § 8 (étapes en état interne, sans historique) et la maquette (écran 4) ; la liste des projets n'est plus rendue derrière la page.
- [ ] **Step 4:** `npx vitest run && npx eslint . && npx tsc -b` → PASS.
- [ ] **Step 5:** Commit `feat(console): Nouvelle base en trois étapes, jusqu'au .env de l'ORM choisi`.

### Task 7: Documentation et vérification de bout en bout

**Files:**
- Modify: `CHANGELOG.md` (section « Ajouté » ou « Modifié » de la version non publiée), `docs/installation.md` (section « S'y repérer » : barre latérale et page Serveur)

- [ ] **Step 1:** CHANGELOG : une entrée « **Projets et création repensés** : la liste range les bases (à regarder d'abord, puis toutes, avec recherche et accès direct à la connexion) ; la barre latérale groupe les pages d'une base ; « État du serveur » et « Serveur » ne font plus qu'une page à deux onglets ; une nouvelle base se crée en trois étapes jusqu'au `.env` prêt pour Prisma ou Drizzle. » ; mettre à jour « S'y repérer ».
- [ ] **Step 2:** Suite complète : `make test && make lint`, puis dans `web/` `npx vitest run && npx eslint . && npx tsc -b`, puis `make build` → tout vert.
- [ ] **Step 3:** Commit `docs: projets, barre latérale et création au CHANGELOG`.

La vérification dans un navigateur (captures, comptage des requêtes de la liste sur 20 s) est faite par le contrôleur après la revue finale, sur la console de développement ou sur le serveur après mise à jour, selon le compte disponible.
