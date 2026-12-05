# Installer sans nom de domaine, puis l'ajouter depuis la console

Remplace la conception « adresse IP » du même jour (certificat Let's Encrypt
de 6 jours sur l'IP), abandonnée avant toute construction : elle reste dans
l'historique git (commit 297d126).

## Intention

Aujourd'hui, installer Basalith exige un nom de domaine avec un
enregistrement DNS `A` vers le serveur. C'est l'obstacle le plus probable
pour quelqu'un qui découvre le projet : il a un VPS et son adresse IP, rien
de plus.

Le propriétaire veut que l'utilisateur installe comme il peut : avec un
domaine, ou avec la seule IP. Sans domaine, le serveur fabrique son propre
certificat (auto-signé) et chiffre quand même toutes les connexions. La
console avertit tant qu'il n'y a pas de domaine, et permet de le configurer
plus tard (enregistrement DNS à créer, vérification, certificat Let's
Encrypt) sans repasser par la ligne de commande.

## Objectifs

- L'installation n'exige plus de domaine. Sans domaine, elle utilise l'IP
  publique du serveur (détectée, modifiable).
- Sans domaine, les connexions restent chiffrées par un certificat
  auto-signé que Basalith génère. Le serveur n'est pas vérifié par les
  clients, et la console le dit.
- La console donne, pour chaque outil, une URL qui se connecte du premier
  coup en mode IP (Prisma 7, Prisma 6, Drizzle, node-postgres, postgres.js,
  psql et pgAdmin, pg_dump).
- Tant qu'il n'y a pas de domaine, la console affiche un avertissement qui
  mène à la configuration du domaine.
- Une page de la console configure le domaine : elle affiche
  l'enregistrement DNS à créer, vérifie qu'il est en place, puis obtient le
  certificat Let's Encrypt. Les applications qui utilisent encore l'URL par
  IP continuent de se connecter.
- Les installations existantes (avec domaine) ne changent pas.

## Hors champ

- Créer l'enregistrement DNS chez le registrar par son API (Cloudflare,
  OVH…) : choix du propriétaire, Basalith affiche et vérifie seulement.
- Un certificat Let's Encrypt sur l'IP (ancienne conception, écartée).
- Des connexions en clair : le mode IP chiffre toujours.
- Revenir d'un domaine à l'IP depuis la console.
- Configurer un certificat fourni à la main depuis la console (cela reste
  `sudo basalith module disable certificate --cert … --key …`).
- Changer un domaine déjà configuré pour un autre (console ou ligne de
  commande) : la page ne sert qu'à **ajouter** un domaine à un serveur en
  mode IP. Choix de conception : c'est le besoin exprimé, et ça ne touche
  pas aux installations qui ont déjà un domaine.

## À éviter absolument

- Une URL donnée par la console qui échoue dans l'outil pour lequel elle
  est donnée.
- Une connexion qui passe en clair sans que l'utilisateur l'ait voulu.
- Présenter le mode IP comme aussi sûr qu'un domaine : il protège contre
  l'écoute, pas contre quelqu'un qui se fait passer pour le serveur.
- Couper les applications existantes quand on ajoute un domaine.
- Un changement de comportement pour une installation qui a déjà un
  domaine.

## Approches

| | Approche | Ce qu'elle coûte | Choix |
|---|---|---|---|
| 1 | Certificat auto-signé sur l'IP (`sslmode=require`), puis domaine et Let's Encrypt depuis la console | URL différente par outil ; serveur non vérifié en mode IP | **Retenue** par le propriétaire |
| 2 | Certificat Let's Encrypt de 6 jours sur l'IP, plus la même page de console | Port 80 nécessaire même sans domaine, renouvellement tous les ~3 jours, transition IP vers domaine compliquée (deux adresses dans un certificat) | Écartée : coût qui ne se justifie plus, l'avertissement pousse vers un domaine |
| 3 | Mode IP, avertissement, mais domaine en ligne de commande seulement | Ne répond pas à la demande | Écartée |

Le propriétaire a aussi écarté le mode en clair et la création automatique
de l'enregistrement DNS.

## Ce que chaque client fait d'un certificat auto-signé

Vérifié le 2026-12-04 (sauf Prisma 6, à tester) :

| Client | Avec `sslmode=require` seul | URL à donner en mode IP |
|---|---|---|
| libpq : psql, pg_dump, pgAdmin, et les clients qui suivent ses règles (psycopg, pgx, JDBC) | Chiffré, serveur non vérifié | `sslmode=require` |
| node-postgres 8 (`pg`), donc le `DATABASE_URL` de Prisma 7 (adaptateur `pg`) et Drizzle avec `pg` | **Refusé** : `require` y vaut `verify-full` (testé avec pg-connection-string 2.14.1) | `sslmode=require&uselibpqcompat=true` |
| postgres.js (Drizzle avec `postgres`) | Chiffré, non vérifié | `sslmode=require` |
| Prisma 6 (moteur Rust), et le moteur de migration de Prisma 7 (`DIRECT_URL` dans `prisma.config.ts`) | Probablement refusé | `sslmode=require&sslaccept=accept_invalid_certs` (à confirmer) |
| drizzle-kit (migrations, `DIRECT_URL`) | Dépend du pilote qu'il charge | à établir par le test réel |

Les paramètres dépendent donc de l'outil **et** de l'URL : pour Prisma 7,
`DATABASE_URL` (lu par `pg`) et `DIRECT_URL` (lu par le moteur Rust de
migration) n'ont pas les mêmes. Le tableau ci-dessus est une hypothèse de
départ ; le test réel par outil (section « Tests et vérification ») fixe
les valeurs définitives, URL par URL.

Deux autres pièges :

- libpq refuse une URL qui contient un paramètre qu'il ne connaît pas
  (`uselibpqcompat`, `sslaccept`). Il n'existe donc pas d'URL unique qui
  marche partout : la console en donne une par outil.
- Si l'utilisateur a un fichier `~/.postgresql/root.crt` sur son poste,
  libpq vérifie le serveur même en `require`, et la connexion échoue. Rare ;
  documenté dans le dépannage.

## Conception

### 1. L'installation

- Le champ « Domain name » de l'interface devient facultatif. Vide :
  installation sans domaine. Un champ « Public IP address » apparaît alors,
  pré-rempli avec l'IP détectée (`hostcheck.PublicIPs`, IPv4 d'abord, comme
  `firstPublic`), modifiable pour un serveur derrière un NAT (AWS, GCP, IP
  flottantes). L'aide dit qu'un domaine est conseillé et qu'on pourra
  l'ajouter plus tard depuis la console.
- En ligne de commande : `--domain` devient facultatif ; nouvelle option
  `--ip <adresse>`. Sans `--domain`, Basalith prend `--ip`, sinon l'IP
  détectée. Avec `--yes`, sans domaine et sans IP détectable : erreur qui
  demande `--ip`.
- L'IP doit être publique (règles de `PublicIPs` : ni privée, ni CGNAT, ni
  bouclage, ni lien local). IPv6 acceptée, stockée sous forme canonique
  sans crochets.
- L'adresse reste stockée dans `BASALITH_PUBLIC_HOST`. Le mode (domaine ou
  IP) se déduit de la valeur.
- L'adresse email reste demandée : elle sert au compte administrateur, et
  plus tard à Let's Encrypt.

### 2. Les vérifications avant installation, sans domaine

- Pas de vérification DNS ni de test du port 80. À la place, une
  vérification « Address » :
  - l'IP figure dans les adresses publiques des interfaces : ✓ ;
  - elle n'y figure pas : ✓ avec une ligne d'explication (« normal behind
    NAT »), sans bloquer. Rien ne prouve alors que l'IP joint le serveur :
    le résumé de fin le dit et propose de tester une connexion.

### 3. Le certificat auto-signé

- Généré par Basalith à l'étape du certificat : clé ECDSA P-256, une seule
  adresse dans les SAN (l'IP choisie), validité de 10 ans. Écrit au même
  endroit que les autres certificats (`poolersetup.TLSDir`), avec un
  nouveau marqueur de source `selfsigned`.
- `cert renew` ne le renouvelle pas (« self-signed certificate: nothing to
  renew ») ; le minuteur reste en place pour le jour où un domaine est
  configuré.
- `CertMode()` (`internal/config`, calculé sans lire de fichier) renvoie un
  nouveau mode `selfsigned` quand `BASALITH_PUBLIC_HOST` est une IP et que
  le module `certificate` est actif. Le marqueur de source sert aux étapes
  d'installation, pas à ce calcul. L'API transmet le mode à la console.
- Installation sans domaine **et** sans le module `certificate` : permise.
  Le certificat fourni doit couvrir l'IP (`certfile.Check` le vérifie déjà
  par `VerifyHostname`, qui accepte une IP) ; pas de certificat auto-signé,
  `BASALITH_SSLMODE` reste `verify-full`, pas d'avertissement.
- L'empreinte SHA-256 du certificat est affichée à la fin de
  l'installation, par `basalith status` et dans la console : un utilisateur
  prudent peut la comparer.
- Le pare-feu garde le port 80 ouvert, comme avec un domaine (module
  `certificate` actif) : rien n'y écoute en mode IP, et la configuration
  d'un domaine n'a pas à toucher au pare-feu.

### 4. Les URL de connexion

- En mode IP, `BASALITH_SSLMODE` vaut `require`.
- Les URL suivent le tableau « Ce que chaque client fait » : une URL de
  base (libpq) et les paramètres ajoutés selon l'outil choisi dans la
  console (`web/src/snippets.ts`, `ConnectPanel`, création d'une base).
  « Other » donne l'URL libpq, avec une ligne pour node-postgres.
- La commande `pg_dump` des comptes restreints garde l'URL libpq.
- `Reconcile` écrit aujourd'hui `BASALITH_SSLMODE=verify-full` sans
  condition (`install.go`, ~1243) : il écrit `require` en mode IP.
- Option, pour vérifier le serveur sans domaine : la page « Connect »
  propose de télécharger le certificat (`basalith-server.pem`) et montre
  l'URL `sslmode=verify-full&sslrootcert=<fichier>` (le SAN couvre l'IP,
  donc `verify-full` passe). Pas proposé dans les réglages par outil
  serverless : le fichier y est difficile à fournir.

### 5. L'avertissement

- Tant que le serveur n'a pas de domaine :
  - l'accueil et la page « Connect » montrent un avertissement : «
    Connections are encrypted, but your applications cannot verify this
    server. Add a domain to fix it. » avec un bouton « Add a domain » vers
    la page de la section 6 ;
  - `doctor` et `basalith status` montrent une note (⚠), jamais un échec ;
  - aucune alerte Telegram ou Discord : c'est un choix, pas une panne.

### 5 bis. Doctor et les mises à jour en mode IP

Deux vérifications bloquantes de `doctor` échoueraient aujourd'hui en mode
IP, et `upgrade apply` attend qu'elles passent :

- la vérification DNS (`health.go`, ~1595) : en mode IP, elle est remplacée
  par la vérification « Address » de la section 2 ;
- la vérification TLS (`checkTLS`, `ServerName` = domaine, racines du
  système) : en mode IP, elle vérifie que PgBouncer sert **exactement** le
  certificat auto-signé enregistré (comparaison d'empreinte SHA-256 avec
  `poolersetup.CertFile`). Choix de conception : plus fort que « TLS est
  proposé », et ça détecte un certificat remplacé.

Les dates d'expiration (10 ans) passent par les seuils existants, sans
changement.

### 6. La page « Domain and certificate » de la console

Dans le groupe « Server » de la barre latérale (`/server/domain`).

1. **Domaine** : un champ, validé comme `--domain`.
2. **Enregistrement DNS** : la page affiche l'enregistrement `A` à créer
   (et `AAAA` si le serveur a une IPv6 publique), prêt à copier, et le
   conseil Cloudflare (nuage gris). Bouton « Check DNS » : la console fait
   la résolution elle-même (pas besoin de root), avec la logique de
   `hostcheck.DNS`, mais elle compare l'enregistrement `A` à l'IP
   enregistrée (`BASALITH_PUBLIC_HOST`), pas seulement aux interfaces :
   derrière un NAT, l'IP publique n'est sur aucune interface. Ses textes
   sont propres à la console (ceux de `hostcheck.DNS` disent « press
   Enter », écrits pour l'installateur).
3. **Certificat** : bouton « Get the certificate », actif quand le DNS est
   bon. La console dépose une demande que traite un service root (nouveau
   couple `basalith-cert-request.path` / `.service`, sur le modèle de
   `basalith-pool-request`). Le service :
   - prend le verrou commun ;
   - refait la vérification DNS, puis le vrai test du port 80 (Let's
     Encrypt de test), puis demande le certificat de production ;
   - l'installe, fait recharger PgBouncer (`RELOAD`, sans coupure) ;
   - écrit `BASALITH_PUBLIC_HOST=<domaine>`, `BASALITH_SSLMODE=verify-full`,
     la source `acme` ;
   - met à jour l'empreinte des réglages appliqués (`SettingsDigest`) et
     `StateInputs.Domain`, comme le fait `pool set` (`internal/cli/pool.go`,
     ~291) : sinon la page du pool et les commandes `module` refuseraient
     ensuite de tourner (empreinte différente) ;
   - redémarre la console pour qu'elle lise la nouvelle adresse ;
   - écrit un résultat (succès, ou cause et action venues de
     `acme.Explain`) que la page affiche.
4. **Après** : l'avertissement disparaît ; la page « Connect » donne les
   nouvelles URL (`verify-full`, sans paramètre par outil). Une ligne dit :
   « Applications still using the IP address keep working (encrypted, not
   verified). Update their URLs to verify the server. »

Les mêmes étapes existent en ligne de commande : `sudo basalith domain set
<domaine>` (même code que le service de demande). Elle sert aux scripts et
aux tests de bout en bout.

Sur un serveur qui a déjà un domaine, ou un certificat fourni, la page
affiche seulement l'adresse et l'état du certificat, en lecture : changer de
domaine est hors champ. `basalith domain set` refuse de même, avec un
message qui le dit.

### 7. Textes et documentation

- `README.md`, « Before you start » : le domaine devient facultatif et
  conseillé ; sans domaine, les connexions sont chiffrées mais le serveur
  n'est pas vérifié, et on peut l'ajouter plus tard depuis la console.
- `docs/installation.md` : « What you need », « Prepare before you start »,
  « Step 1: the checks », « Without the interface » (`--ip`), nouvelle
  section « Add a domain later ». Elle dit franchement ce que le mode IP
  protège et ne protège pas.
- `docs/troubleshooting.md` : chaque nouveau message, l'erreur de
  certificat de node-postgres quand on colle l'URL libpq dans une
  application Node, le cas `~/.postgresql/root.crt`.
- `CHANGELOG.md`, section « Unreleased ».

### 8. Compatibilité

- Une installation avec domaine garde tout : même certificat, mêmes URL,
  même `BASALITH_SSLMODE`.
- Aucune nouvelle clé dans `basalith.conf` : le mode se déduit de
  `BASALITH_PUBLIC_HOST`, et le marqueur de source est un fichier à part.
- **Retour arrière.** Une mise à jour revient toujours au binaire
  installé avant elle. Un serveur ne peut être en mode IP que s'il a été
  installé par une version qui connaît ce mode : ce retour arrière-là
  fonctionne. Le seul cas cassé est un retour **manuel** (`upgrade --file`)
  vers une version antérieure au mode IP : son `Reconcile` demanderait un
  certificat Let's Encrypt pour l'IP, réécrirait `verify-full`, et son
  `doctor` échouerait. Choix de conception : `upgrade` refuse ce cas en
  mode IP, avant tout changement, avec le message « This server has no
  domain: Basalith <version> cannot run it. Add a domain first (console,
  Server > Domain and certificate). » La version qui introduit le mode IP
  porte la limite (manifeste de version ou constante, au choix du
  constructeur).

## Tests et vérification

- Tests unitaires : saisie (domaine vide, IP publique, IP privée refusée,
  IPv6), génération du certificat (SAN, durée, clé), `cert renew` sur une
  source `selfsigned`, URL par outil, note de `doctor` et `status`,
  service de demande (succès, échec DNS, échec du port 80).
- **Test de connexion réel par outil**, contre un PgBouncer qui sert un
  certificat auto-signé : psql, node-postgres, Prisma 7, Prisma 6,
  postgres.js. Chaque URL donnée par la console doit se connecter. C'est ce
  test qui confirme la ligne Prisma 6 du tableau.
- Le test réel couvre aussi les migrations : `prisma migrate deploy`
  (Prisma 6 et 7) et `drizzle-kit migrate`, chacun avec l'URL que la
  console lui donne.
- Machine jetable (`docs/verify-installer.md`) : installation sans domaine,
  connexion depuis une autre machine, puis ajout d'un domaine depuis la
  console (Pebble), l'ancienne URL par IP continue de marcher, la nouvelle
  vérifie le serveur.
- Sur un serveur en mode IP : une mise à jour qui échoue revient à la
  version précédente (qui connaît le mode IP) et sert toujours le
  certificat ; `upgrade --file` vers une version antérieure au mode IP est
  refusé avant tout changement.
- Après l'ajout d'un domaine depuis la console, la page du pool et
  `basalith module` fonctionnent toujours (empreinte des réglages à jour).

## Laissé au constructeur

- Les noms exacts des fonctions, fichiers et textes, dans le style du
  projet.
- La forme exacte de l'avertissement et de la page, en suivant les règles
  de design du projet (pas de liseré coloré, pas d'emoji).
- Le format des fichiers de demande et de résultat, sur le modèle du pool.
- Le découpage en commits et en étapes.
