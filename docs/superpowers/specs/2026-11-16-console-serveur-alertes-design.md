# Pages du serveur dans la barre latérale, et alertes configurées depuis la console

Date : 2026-11-16. Statut : conception approuvée dans la conversation
(« C'est parfait, écris la spec »).

## 1. Intention

Le porteur veut être prévenu sur Discord quand son serveur a un problème, et
le configurer depuis la console, sans terminal. En chemin, il veut que les
pages du serveur soient rangées comme ce qu'elles sont : les modules, les
services et les mises à jour « n'ont rien à faire dans la configuration en
général ». Chacun devient une page de la barre latérale, comme la nouvelle
page Alertes.

Succès :

- depuis la console, coller l'URL du webhook Discord, envoyer un essai, voir
  le message arriver sur le salon, et savoir que la surveillance tourne ;
- trouver Modules, Services, Mises à jour, Alertes et Configuration
  directement dans la barre latérale.

## 2. Ce qui existe

- **Alertes** : moteur complet (`internal/alertes`), canaux Telegram et
  Discord dans `/etc/basalith/alertes.conf` (0600 root:root, écrit par
  `alertes.SaveChannels`, lu par `LoadChannels`), validation
  `ValidateDiscordURL`. Ligne de commande root seulement :
  `basalith alertes configurer|retirer|test`, sous le verrou commun ; les
  valeurs ne passent jamais en argument. Le module `alertes` est désactivé par
  défaut ; `sudo basalith module enable alertes` rejoue l'étape 7 et démarre
  `basalith-alertes.timer` (toutes les 5 minutes).
- **Console** : tourne sous `basalith`, `ProtectSystem=strict`, sans root ;
  n'écrit que dans `/etc/basalith/pgbouncer/aliases`,
  `/var/lib/basalith/backups` et `/var/lib/basalith/logs`. Elle ne peut ni lire
  `alertes.conf` ni basculer un module, et c'est voulu.
- **Pages du serveur** : `/serveur` (Santé, `Status`) et
  `/serveur/configuration` (`Server.tsx`), reliées par deux onglets
  (`ServerTabs`). `Server.tsx` empile les cartes Modules (`srv-mods`), Services
  (`srv-svcs`), Configuration (`srv-cfg`) et Mises à jour (`UpdatesCard`,
  `srv-maj`). Données : relevé `GET /api/v1/server/inventaire` (rafraîchi
  chaque minute par `basalith-inventaire.timer`) et
  `GET /api/v1/server/mises-a-jour`. La carte Modules affiche déjà, pour
  `alertes`, la liste des canaux configurés (nom seulement).
- **Barre latérale** (`web/src/layout/Sidebar.tsx`) : hors d'une base, une
  entrée « Serveur » ; dans une base, « Tous les projets » et « Serveur » en
  bas. Palette de commandes (`CommandPalette.tsx`) : « Serveur » et
  « Configuration du serveur ».

## 3. Objectifs, non-objectifs, anti-objectifs

Objectifs :

1. Groupe « Serveur » dans la barre latérale : Santé, Modules, Services, Mises
   à jour, Alertes, Configuration, chacun une page.
2. Page Alertes : configurer, retirer et essayer Discord et Telegram ; activer
   ou couper la surveillance ; voir le résultat de chaque action.
3. La console n'acquiert aucun droit root ni aucun accès en lecture aux
   secrets.

Non-objectifs (pour l'instant, décision du porteur) :

- aucun tri des alertes par type ou par canal : toutes partent sur tous les
  canaux configurés ;
- basculer les autres modules depuis la console (les cartes Modules gardent
  leur commande à copier) ;
- tout autre canal (e-mail, Slack…).

Anti-objectifs (ce qui ferait échouer le chantier même s'il « marche ») :

- un secret (URL de webhook, jeton Telegram) réaffiché par la console, renvoyé
  par l'API, écrit dans un journal, dans l'URL, ou laissé sur le disque
  persistant ;
- une console qui gagne le droit d'écrire `/etc/basalith` ou d'exécuter quoi
  que ce soit comme root à sa guise ;
- un trait, liseré, soulignement, bordure ou halo de couleur sur un élément
  actif, choisi ou en alerte, où que ce soit (règle absolue du porteur ; seul
  l'anneau `:focus-visible` est permis). L'entrée active de la barre se
  reconnaît à son fond et à son texte.

## 4. Approches envisagées

- **A (retenue par le porteur) : tout depuis la console**, par une demande
  déposée par la console et appliquée par un service root qui la valide. Coût :
  un passage nouveau console → root, à garder étroit.
- **B : voir et suivre seulement** (état, dernier envoi, commandes à copier).
  Simple, aucun droit nouveau, mais la saisie reste dans le terminal : ce que
  le porteur a déjà.
- Écartée : donner à la console l'écriture d'`alertes.conf` (elle pourrait
  alors aussi en lire les secrets et un défaut de la console suffirait à les
  fuir), ou un démon root à l'écoute permanente (plus de surface pour le même
  service qu'une unité déclenchée).

## 5. Partie 1 — Navigation

### 5.1 Barre latérale

Hors d'une base, l'entrée unique « Serveur » devient un groupe titré
« Serveur » (dernier groupe, en bas, comme aujourd'hui) :

| Entrée | Adresse | Contenu |
|---|---|---|
| Santé | `/serveur` | la page actuelle `Status` (verdict, problèmes à regarder) |
| Modules | `/serveur/modules` | les cartes de modules (`ModuleCard`), telles quelles |
| Services | `/serveur/services` | la liste groupée des services (`ServiceRow`), clic pour le journal |
| Mises à jour | `/serveur/mises-a-jour` | `UpdatesCard` en page entière |
| Alertes | `/serveur/alertes` | la nouvelle page (§ 6) |
| Configuration | `/serveur/configuration` | seulement les groupes de configuration (`ConfigGroup`) |

- Dans une base, on garde une seule entrée « Serveur » (vers `/serveur`) ;
  sur une page du serveur on est hors d'une base, donc le groupe complet
  s'affiche.
- Chaque entrée est `end` (active seulement sur sa page) ; l'actif se signale
  par fond et texte, jamais par un trait.
- Barre repliée : chaque entrée a son icône (lucide) et son infobulle ; les
  icônes sont au choix du constructeur, distinctes entre elles.
- Les onglets Santé / Configuration (`ServerTabs`) disparaissent ; l'en-tête
  « Serveur » + version de Postgres reste en haut de chaque page du serveur,
  avec le titre de la page.

### 5.2 Pages

- Les pages Modules, Services et Configuration relisent le relevé
  (`/api/v1/server/inventaire`) comme `Server.tsx` aujourd'hui, avec le même
  sondage (une lecture par minute tant que l'onglet est visible, jamais en
  boucle) ; le bandeau « Relevé arrêté » s'affiche sur chacune.
- Mises à jour relit `/api/v1/server/mises-a-jour` comme `UpdatesCard`.
- Aucune route d'API nouvelle pour cette partie.

### 5.3 Liens et anciennes adresses

- Le lien « Détails » du bandeau des mises à jour (`UpdateBanner`) mène à
  `/serveur/mises-a-jour`.
- `/serveur/configuration#srv-maj`, `#srv-mods`, `#srv-svcs` redirigent vers
  la page dédiée (la console peut avoir été mise en favori) ; `/etat` continue
  de mener à `/serveur`.
- Tout autre lien interne vers ces ancres est mis à jour.
- La palette de commandes trouve chaque page par son nom (« Modules »,
  « Services », « Mises à jour », « Alertes », « Configuration du serveur »),
  et par les anciens mots (« état », « configuration »).

## 6. Partie 2 — Page Alertes

### 6.1 Ce que voit l'utilisateur

```
Alertes                                   Surveillance : active
Discord   configuré      [Envoyer un test] [Retirer]
          Nouvelle URL du webhook : [______________] [Enregistrer]
Telegram  non configuré
          Jeton du bot : [________]  Discussion : [______] [Enregistrer]
Dernier essai : Discord ✓ il y a 2 min
```

(Croquis de contenu ; aucun trait de couleur dans la vraie page.)

- Pour chaque canal : état (configuré / non configuré), champ(s) de saisie,
  « Enregistrer » ; s'il est configuré : « Envoyer un test », « Retirer ».
- Les secrets ne sont jamais réaffichés : un canal configuré montre
  « configuré », et l'on change sa valeur en en collant une nouvelle. Champs
  de saisie de type mot de passe, sans saisie automatique.
- Surveillance : un interrupteur « Surveillance (toutes les 5 minutes) »,
  actif / coupé. Au premier canal enregistré, une case cochée par défaut
  « Activer la surveillance » accompagne « Enregistrer ». Couper le dernier
  canal coupe la surveillance après confirmation (le module sans canal ne sert
  à rien ; la ligne de commande dit déjà `ErrNoChannelLeft`).
- Chaque action affiche son résultat en clair, en français, au tutoiement :
  « Message d'essai envoyé sur Discord », ou la raison (« Discord répond 404 :
  le webhook a été supprimé », « URL refusée : elle doit commencer par
  https://discord.com/api/webhooks/ »). Le texte de raison réutilise
  `sendReason` et les messages de validation existants.
- « Dernier essai » : canal, succès ou raison, il y a combien.
- « Envoyer un test » d'une ligne n'essaie que ce canal (choix du
  rédacteur) ; le dernier essai de chaque canal est gardé à part et reste
  affiché quand d'autres actions suivent.
- Une action en cours désactive les boutons et dit « en cours… » ; si le
  service root n'a pas répondu en 60 s : « Pas de réponse du serveur, rien n'a
  été fait : regarde « sudo journalctl -u basalith-alertes-demande » ». Cette
  phrase est vraie par construction (§ 6.2, âge maximal d'une demande).
- Pas de tri des alertes (§ 3).

### 6.2 Le passage console → root

Principe : la console **dépose une demande**, un service root la **valide,
l'applique comme la ligne de commande, et écrit un résultat sans secret**. La
console ne lit jamais `alertes.conf` et n'exécute rien comme root.

- **Dépôt** : un dossier sur tmpfs (sous `/run`, jamais sur le disque
  persistant), propriétaire root, groupe `basalith`, où la console peut créer
  des fichiers et seul root peut les lire une fois déposés (fichier 0600
  `basalith`, ou toute disposition équivalente que le constructeur justifie).
  La console y écrit une demande à la fois, de façon atomique (fichier
  temporaire puis renommage), et l'unité de la console gagne ce seul chemin en
  écriture (`ReadWritePaths`).
- **Déclenchement** : une unité `.path` systemd surveille le dossier et lance
  un service oneshot root (`basalith-alertes-demande.service`, nom au choix du
  constructeur) qui exécute une commande cachée de la CLI
  (`basalith alertes demande`, idem).
- **Demande** : JSON strict, champs inconnus refusés, taille plafonnée (4 Kio).
  Actions : `configurer` (canal + valeurs + `surveillance` facultatif, vrai
  pour activer le module dans la même demande), `retirer` (canal +
  `surveillance` facultatif, faux pour couper le module quand c'est le dernier
  canal), `tester` (canal), `surveillance` (active/coupée). Un identifiant
  aléatoire de demande, aucune autre donnée libre. Choix du rédacteur : une
  seule demande pour « enregistrer et activer » et « retirer le dernier et
  couper », pour qu'un onglet fermé entre deux demandes ne laisse pas un état
  à moitié fait. Échec partiel (canal enregistré, module refusé, par exemple
  par une modification de `basalith.conf` non appliquée) : le résultat dit les
  deux, « Discord enregistré ; surveillance non activée : <raison> ».
- **Validation root** : canal parmi `telegram`/`discord` ; valeurs par les
  validations existantes (`ValidateDiscordURL`, format du jeton et de la
  discussion Telegram) ; demande plus vieille que 45 s ignorée (et supprimée),
  pour que le « pas de réponse » de la page à 60 s veuille dire « rien n'a été
  fait » (choix du rédacteur) ; fichier
  qui n'est pas un fichier ordinaire, lien, ou mauvais propriétaire : ignoré et
  journalisé sans contenu.
- **Application** : exactement les chemins de la CLI — `Configure`, `Remove`,
  `Test` du service d'alertes (restreint au canal demandé), sous le verrou
  commun : attente bornée à 10 s, puis « occupé : une mise à jour ou une
  installation est en cours, réessaie dans quelques minutes » ; `surveillance` passe par le même code que
  `basalith module enable|disable alertes` (rejeu de l'étape 7). Aucune autre
  action n'est possible par ce passage.
- **Après lecture**, la demande est supprimée tout de suite, réussie ou non.
- **Résultat** : un fichier 0640 root:basalith (sous `/var/lib/basalith`),
  atomique, plafonné : le résultat de la dernière demande (identifiant,
  action, canal, réussite, raison masquée par `system.Redact` avec les
  secrets connus, date) et le dernier essai de chaque canal. Jamais de valeur
  saisie.
- **État des canaux et de la surveillance** (choix du rédacteur) : lu dans la
  vue des modules (`/etc/basalith/modules.json`, déjà lisible par la console
  et tenue à jour par la ligne de commande), pas dans le fichier de résultat :
  ainsi un `sudo basalith alertes configurer` ou `module disable alertes` fait
  au terminal se voit aussitôt dans la page. Cette vue porte les noms des
  canaux configurés même quand le module est désactivé (jamais leurs
  valeurs) ; chaque chemin qui change les canaux ou le module la réécrit.
- **API** : `GET /api/v1/server/alertes` (état + dernier résultat) et
  `POST /api/v1/server/alertes/demandes` (dépose une demande, renvoie son
  identifiant). Même session, même protection CSRF et mêmes en-têtes que les
  autres routes ; le corps de la requête n'est jamais journalisé ; réponse
  d'erreur sans chemin ni contenu. Une demande à la fois : une deuxième
  pendant qu'une première n'a pas de résultat est refusée (409).
- La page sonde `GET …/alertes` pendant une demande en cours (une lecture par
  seconde au plus, arrêtée au résultat ou après 60 s), puis une fois par
  minute comme les autres pages.

### 6.3 Désinstallation, mise à jour, retour arrière

- Les nouvelles unités suivent les règles des précédentes : listées dans
  `units.Names()` (retirées par `uninstall`), écrites par `WriteUnits`, dans
  `ForgottenUnits` / `StoppedOnRollback` pour qu'un retour vers un binaire qui
  ne connaît pas `alertes demande` ne laisse pas une unité qui échoue ; une
  unité absente n'empêche pas l'`upgrade` qui l'ajoute.
- Elles sont du cœur (présentes que le module `alertes` soit actif ou non :
  c'est par elles qu'on l'active).
- `doctor` vérifie l'unité `.path` comme les autres minuteurs du cœur.

## 7. Contraintes

- Console jamais exposée à Internet ; elle reste derrière la connexion
  administrateur.
- Aucune donnée privée du porteur dans le dépôt (exemples : monapp,
  exemple.fr, 203.0.113.10).
- Textes de la console et des messages : français, tutoiement.
  `docs/installation.md` : vouvoiement.
- Après tout ajout de route ou de page : compter les requêtes réseau par page
  sur 20 s (pas de rechargement en boucle) et le dire.
- Tests d'abord (Go et vitest) ; le garde-fou `styles.test.tsx` couvre les
  nouvelles classes.

## 8. Laissé au constructeur

- Noms exacts des unités, de la commande cachée, du dossier de dépôt et du
  fichier de résultat ; icônes de la barre ; découpage des composants.
- Disposition exacte des droits du dossier de dépôt, tant que : la console
  peut déposer, ne peut pas relire une demande d'un autre, et seul root lit.
- Mise en page de la page Alertes dans le style existant (cartes, `pill`,
  `CommandBlock`).

## 9. Documentation

- `docs/installation.md`, « Les alertes » : on peut aussi les configurer
  depuis la console (Serveur → Alertes) ; le chemin des secrets ne change pas.
- CHANGELOG : les pages du serveur dans la barre latérale ; la page Alertes.
