# Pare-feu souple et page « Ports » (design)

Date : 2026-12-10. Choix validés par le propriétaire le même jour (option A,
trois listes, approches ci-dessous).

## Pourquoi

Le dépôt est public. Règle du propriétaire : installer Basalith ne doit jamais
casser ni dégrader la machine. L'audit du 2026-12-09 a montré que le pare-feu
nftables de Basalith (`table inet basalith`, `policy drop`, internal/firewall)
peut couper des services déjà en place :

- l'UDP n'est jamais proposé à l'installation (seul 41641 Tailscale est
  ouvert) : un VPN WireGuard est coupé au redémarrage suivant ;
- rien n'est accepté depuis `wg*`, `docker0`, `br-*` : un conteneur qui joint
  un service de la machine, ou un pair VPN, est bloqué ;
- un port SSH changé après l'installation n'est ajouté qu'au démarrage
  suivant (`firewall boot`) : changer le port puis redémarrer sshd peut couper
  l'accès tout de suite ;
- `systemctl restart nftables` charge `/etc/nftables.conf` (`flush ruleset`)
  et efface la table jusqu'au démarrage suivant ;
- `doctor` (`checkOtherPorts`, internal/install/health.go ~1319) dit que le
  pare-feu bloque des ports publiés par Docker, alors que ce trafic passe par
  FORWARD et que la table n'a qu'une chaîne d'entrée.

Le propriétaire veut aussi voir d'un coup d'œil, dans la console, ce qui est
ouvert vers l'extérieur.

## Objectifs

- Installer Basalith ne ferme aucun port déjà ouvert vers l'extérieur.
- Un serveur neuf reste protégé par défaut.
- L'utilisateur voit dans la console les ports ouverts, ceux publiés par
  Docker et ceux qui écoutent mais sont bloqués, avec la commande à copier
  pour ouvrir ou fermer.
- On ne perd jamais l'accès SSH à cause de Basalith.

## Non-objectifs

- Filtrer le trafic Docker (FORWARD) : Basalith le signale, ne le filtre pas.
- Gérer les règles UFW de l'utilisateur.
- Les autres constats de l'audit (chantier 4).

## Anti-objectifs (échec même si « ça marche »)

- La console ouvre ou ferme un port elle-même : jamais. Affichage et commande
  à copier seulement.
- Une mise à jour de Basalith ouvre ou ferme un port sans action de
  l'utilisateur.
- Le pare-feu retire un port SSH, à l'installation, à la mise à jour ou après
  un changement de configuration SSH.

## Contraintes

- Textes en anglais, sobres ; pas d'emoji ; jamais de liseré coloré sur le bord
  d'un élément ; icônes de la bibliothèque déjà utilisée.
- La console ne tourne pas en root : ses données viennent de l'inventaire
  collecté chaque minute en root (internal/inventory, `GET
  /api/v1/server/inventory`).
- Écritures de basalith.conf par `Settings.Put` sous le verrou commun ; une
  valeur par défaut n'est jamais écrite (retour à v0.2.0).
- Le chargement des règles garde le filet actuel : minuterie de retour arrière
  de 120 s, sonde SSH, suppression immédiate en cas d'échec.
- Avec UFW actif, le comportement actuel ne change pas (Basalith ajoute ses
  règles commentées `basalith`, ne ferme rien).

## Approches considérées

Comportement par défaut (choisi par le propriétaire) :

- **A (choisie)** : pare-feu actif ; tout port déjà ouvert vers l'extérieur à
  l'installation reste ouvert sans question ; la liste est affichée et on peut
  en fermer. Protège un serveur neuf, ne casse rien sur un serveur en service.
- B : question « pare-feu Basalith ? », Non par défaut. Ne casse rien, mais un
  serveur neuf finit souvent sans pare-feu.
- C : l'actuel (une question par port, Oui par défaut) avec l'UDP en plus. Un
  « non » par erreur ferme un service utile.

Construction (choix du constructeur, annoncés au propriétaire) :

- Données de la page : l'inventaire root existant (retenu) plutôt qu'une
  lecture par la console, qui n'est pas root et ne verrait ni les programmes
  ni l'état du pare-feu.
- Ports gardés : la liste existante `BASALITH_FIREWALL_EXTRA_PORTS`, étendue à
  l'UDP (`443,51820/udp`) (retenu) plutôt qu'un second fichier. Coût : un
  retour à v0.2.0 refuse le fichier s'il contient un port UDP ; documenté.
- Réseaux internes : accepter tout le trafic entrant par `wg*`, `tailscale0`,
  `docker0`, `br-*` (retenu) plutôt que port par port, qui casserait au
  premier service ajouté.
- SSH changé : surveillance de la configuration SSH qui ajoute aussitôt le
  nouveau port (retenu) plutôt que seulement `doctor`, qui préviendrait trop
  tard.

## Le design

### 1. Ports gardés à l'installation (mode nftables)

- Sont « ouverts vers l'extérieur » les sockets en écoute TCP et UDP
  (`ss -ltnupH`) sur une adresse autre que loopback : adresse publique,
  adresse joker ou adresse privée. Ouvrir le port d'un service lié à une
  adresse privée n'expose rien de plus côté public (rien n'y écoute).
- Exclus de la liste : SSH, les ports de Basalith (pooler, 80 si module
  certificat, cache), Postgres et console (jamais ouverts, comme aujourd'hui),
  le client DHCP, et les ports publiés par Docker (`docker-proxy`), affichés à
  part : « published by Docker, not filtered by Basalith ».
- Tous les autres sont gardés : ajoutés à `BASALITH_FIREWALL_EXTRA_PORTS` avec
  leur protocole.
- Mode texte : la liste est affichée (« These ports stay open: 443/tcp
  (nginx), 51820/udp (wireguard) ») puis une question permet de taper ceux à
  fermer ; Entrée garde tout. `--yes` garde tout. TUI : la même liste en cases
  cochées, toutes cochées.
- Remplace l'actuelle question « will be closed. Add it to the list? »
  (internal/cli/install.go `askExposed`, internal/tui/prepare.go
  `fetchExposed`).
- Serveur neuf : liste vide, rien à afficher.
- Quand s'applique « tout garder » (choix du constructeur) : chaque fois que
  la table `inet basalith` va filtrer alors qu'elle ne filtrait pas juste
  avant. Donc à la première installation, mais aussi à `module enable
  firewall`, à une réinstallation ou mise à jour qui passe le module de
  désactivé à activé, quand UFW a été désactivé depuis l'installation, et à la
  reprise d'une première installation interrompue. Le test est « la table
  n'est pas chargée au moment de la charger », pas « Basalith est déjà
  installé ». `module enable firewall` montre la même liste cochée.
- Quand la table filtre déjà (réinstallation, mise à jour ordinaire) : aucun
  port ajouté ni retiré automatiquement. Un port qui écoute mais est bloqué
  apparaît dans la console et `doctor`, avec la commande.

### 2. Règles

Dans `chain input` (internal/firewall/rules.go), avant le `policy drop` :

- `iifname { "wg*", "tailscale0", "docker0", "br-*" } accept` (remplace
  l'actuel `iifname "tailscale0" accept`, garde `udp dport 41641` si
  Tailscale) ;
- les ports UDP de `ExtraPorts` : `udp dport { ... } accept` ;
- le reste inchangé (loopback, établies, ICMP, DHCPv6, SSH, limite du cache,
  ports TCP).

`Validate` refuse toujours Postgres, console et 443 comme pooler ou cache, et
refuse les ports TCP de Postgres et de la console dans `ExtraPorts`. Un port
UDP n'est jamais réservé : Basalith n'écoute qu'en TCP.

### 3. Commandes

`basalith firewall` devient visible (aujourd'hui caché, seulement `boot`) :

- `sudo basalith firewall` : affiche les trois listes (même contenu que la
  page console).
- `sudo basalith firewall open <port>[/tcp|/udp]` et `close <port>[/tcp|/udp]`
  (tcp par défaut) : modifient `BASALITH_FIREWALL_EXTRA_PORTS` par
  `Settings.Put` sous le verrou commun, puis rechargent les règles avec le
  filet habituel. Refusent : un port SSH (close), les ports de Basalith
  (close : « Basalith uses this port »), Postgres et console (open), un port
  hors 1-65535.
- Avec UFW actif (choix du constructeur) : `open`/`close` modifient la même
  liste, et Basalith ajoute ou retire sa règle UFW commentée `basalith`
  (ports UDP compris), comme il le fait déjà à chaque installation. Une
  commande `ufw delete` tapée à la main serait défaite à la mise à jour
  suivante : on ne la propose donc pas. Les règles UFW propres à
  l'utilisateur ne sont jamais touchées.
- Module pare-feu désactivé : refusent (« The firewall is managed outside
  Basalith ») avec la commande pour le réactiver.
- `boot` reste caché ; une sous-commande cachée `refresh` sert à la
  surveillance SSH (§ 4).

### 4. SSH changé après l'installation

- Une unité systemd « path » surveille `/etc/ssh/sshd_config`,
  `/etc/ssh/sshd_config.d/` et le dossier de surcharge de `ssh.socket`. À
  chaque changement, elle lance `basalith firewall refresh`.
- `refresh` relit les ports SSH (`hostcheck.FindSSHPorts`, qui lit `sshd -T`
  et `ssh.socket` avant même le redémarrage de sshd) et ajoute les nouveaux
  aux ports SSH enregistrés. Il ne retire jamais un port SSH.
- Filet de `refresh` (choix du constructeur) : il ne fait qu'ajouter une
  ouverture, il ne peut donc enfermer personne. Il recharge les règles sans
  sonde ni minuterie de retour arrière, comme `boot` (une sonde échouerait :
  le fichier est souvent enregistré avant le redémarrage de sshd). Plusieurs
  enregistrements de suite donnent un seul rechargement (regroupement de
  quelques secondes). En cas d'échec, l'ancienne table reste en place et
  l'échec est journalisé ; `doctor` le signale.
- Ports SSH enregistrés (choix du constructeur) : installation et mise à jour
  fusionnent les ports SSH détectés avec ceux de `/etc/basalith/firewall.json`,
  sans en retirer. Un port SSH enregistré que sshd n'utilise plus (passage de
  22 à 2222) apparaît dans la liste « Open to the outside » avec la mention
  « SSH, no longer used by sshd » et la commande `close`. `close` refuse
  seulement les ports que sshd utilise au moment de la commande.
- Installée et retirée avec le module pare-feu ; absente en mode UFW.

### 5. `systemctl restart nftables`

`basalith-firewall.service` est relancé quand `nftables.service` démarre ou
redémarre (par exemple `PartOf=` et `After=nftables.service`, ou une surcharge
de `nftables.service`). Retiré avec le module.

### 6. Page « Ports » de la console

- Route `/server/ports`, entrée dans la barre latérale du groupe Serveur.
- Trois listes, colonnes port/protocole, programme, origine :
  1. **Open to the outside** : SSH, ports de Basalith, ports gardés ; pour
     chaque port gardé, la commande `sudo basalith firewall close <port>/<proto>`.
  2. **Published by Docker** : « Reachable from outside: Basalith's firewall
     does not filter Docker ».
  3. **Listening, blocked by the firewall** : commande
     `sudo basalith firewall open <port>/<proto>`.
- Commandes affichées par `CommandBlock` (copie seulement). Aucun bouton
  d'action.
- Mode UFW : mêmes commandes `basalith firewall open/close`. La liste
  « Listening, blocked by the firewall » est calculée depuis `ufw status
  verbose` : politique entrante par défaut `deny`/`reject` et port couvert
  par aucune règle `allow` (de Basalith ou de l'utilisateur). Si la politique
  entrante est `allow`, la liste est vide et une ligne le dit. Les ports
  ouverts par une règle propre à l'utilisateur sont listés avec l'origine
  « your UFW rule » et sans commande. À l'installation en mode UFW, il n'y a
  pas de liste à garder : Basalith ne ferme rien.
- Module désactivé : une seule liste des ports en écoute, « not filtered by
  Basalith », et la commande pour réactiver le module.
- Données : un nouveau groupe de l'inventaire (collecte root chaque minute),
  servi par l'API existante. La démo de la console a des données plausibles.

### 7. `doctor`

- `checkOtherPorts` : les ports `docker-proxy` sont dits « published by
  Docker: reachable from outside, not filtered by Basalith » ; les autres
  « blocked by the firewall » avec la commande `open` ; module désactivé :
  « not filtered by Basalith ». Reste non bloquant.
- Une vérification compare les ports SSH détectés aux ports SSH des règles :
  un port SSH absent des règles est un échec bloquant, avec la commande
  `sudo basalith firewall refresh`.

### 8. Documentation et changelog

`guides/alongside-other-services.md` (section pare-feu), une page ou section
sur la page Ports et les commandes, `troubleshooting/installation-steps.md`
(étape 2), CHANGELOG (comportement à l'installation, réseaux internes, UDP,
commandes, page Ports, limite du retour à v0.2.0 avec un port UDP).

## Laissé au constructeur

La forme exacte du lien avec `nftables.service` ; le détail de l'unité path ;
les textes exacts (anglais) ; la mise en page de la page Ports dans le style
des pages Serveur existantes ; la liste exacte des ports UDP système exclus
(client DHCP, etc.) ; le découpage de l'inventaire.
