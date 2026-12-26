# Installer une mise à jour depuis la console

Date : 2026-12-25. Complète `2026-11-15-mises-a-jour-securite-design.md` et
`2026-11-19-mises-a-jour-sans-coupure-design.md`. Lève le non-objectif
« installer une mise à jour depuis la console (bouton) » de la première, à la
demande du propriétaire.

## 1. Intention

Postgres et Valkey tournent sur des images épinglées dans le binaire de
Basalith : ils ne changent qu'avec une version de Basalith. Aujourd'hui, la
console montre qu'une version existe et donne une commande à taper en SSH. Le
propriétaire veut mettre à jour Postgres et Valkey **depuis la console**, sans
redémarrage du serveur, en gardant les connexions de ses applications.

## 2. Objectifs, non-objectifs, anti-objectifs

**Objectifs**
- Un bouton, sur la page Updates, installe la dernière version publiée.
- La page dit avant d'agir ce qui change (Basalith, Postgres, PgBouncer,
  Valkey) et ce que les applications verront ; après, ce qui s'est passé.
- Un changement de Valkey garde les clés.

**Non-objectifs**
- Installer Postgres ou Valkey séparément d'une version de Basalith.
- Choisir une version, revenir en arrière, installer un binaire local ou
  passer `--allow-unhealthy` depuis la console : cela reste en SSH.
- Version majeure de Postgres ; paquets Ubuntu ; mise à jour planifiée.
- Changer le réglage du redémarrage automatique depuis la console.
- Publier la version 0.3.0 : décision séparée du propriétaire.

**Anti-objectifs (échec même si « ça marche »)**
- Redémarrer le serveur. Ce chemin ne le fait jamais, même si Ubuntu le demande
  et même si `auto-reboot` est sur `on`.
- Une console piratée qui installe autre chose que la dernière version signée.
- Casser la vérification des serveurs déjà installés (§ 5).
- Promettre « sans coupure » quand il y en aura une.
- Un cache qui ne démarre plus à cause de la copie de ses clés.

## 3. Contraintes

- La console n'est pas root. Elle dépose une demande qu'une unité systemd root
  applique, comme pour le pool, les alertes et le domaine.
- `upgrade` garde seul la vérification de signature, la sauvegarde, les
  contrôles et le retour arrière : rien n'est réécrit à côté.
- L'interface suit les composants et les règles de la console : pas d'emoji,
  pas de trait ni de liseré de couleur, un seul point fort par écran.

## 4. Approches

| Approche | Pour | Contre |
|---|---|---|
| **A. Le bouton installe la dernière version de Basalith (choisie par le propriétaire)** | versions testées ensemble, signature, sauvegarde et retour arrière existants | une version à publier à chaque correctif |
| B. Postgres et Valkey séparément, par une liste signée | un correctif sans version de Basalith | deuxième chaîne de signature ; combinaisons jamais testées |
| C. Dernière image de Docker Hub | immédiat | ni testé ni signé par le projet ; écarté |

## 5. Savoir ce qu'une version apporte

`release.json` donne déjà les versions de Postgres et de PgBouncer, mais pas
celle de Valkey. **Il ne peut pas recevoir de nouveau champ** : la v0.2.0 le
lit strictement et refuserait tout le fichier. Ses serveurs ne verraient plus
aucune version, même de sécurité.

- Un fichier signé de plus, `components.json`, couvert par `checksums.txt`
  comme les autres. Pour `postgres`, `pgbouncer` et `valkey` : la version
  lisible et l'identité exacte de l'image (empreinte épinglée, ou étiquette de
  contenu pour PgBouncer).
- L'identité dit si l'image change, même reconstruite sans changer de numéro :
  dans ce cas, le service redémarre.
- **Image identique ne veut pas dire « ne redémarre pas ».** Postgres redémarre
  aussi quand sa configuration générée change (nouveau réglage dans la version,
  ou mémoire mesurée différente). La console ne peut pas le savoir d'avance :
  elle dit « no new version », jamais « unchanged », et la fenêtre l'annonce.
- **Lecture tolérante**, à l'inverse de `release.json` : champs et composants
  inconnus ignorés, pour pouvoir en ajouter plus tard.
- Fichier absent (versions 0.2.0 et avant), invalide ou de mauvaise empreinte :
  les composants sont « inconnus » et la page dit « may restart ». La version
  elle-même, lue dans `release.json`, reste proposée : une mise à jour de
  sécurité ne doit jamais être cachée par ce fichier.
- Le constructeur vérifie qu'un ancien binaire, remis en place par un retour
  arrière, lit encore les fichiers d'état et d'historique enrichis ici.

## 6. La page Updates

Textes en anglais, comme le reste de la console. Quand une version est
disponible :

```text
Updates                                              checked today, 05:35

  Basalith v0.3.1 is available                         [ Install v0.3.1 ]
  Postgres 18.8 fixes two security issues.

  Basalith    v0.3.0  ->  v0.3.1
  Postgres    18.7    ->  18.8        restarts, requests wait a few seconds
  PgBouncer   1.24.0                  no new version
  Valkey      9.2.1   ->  9.2.2       restarts, keys are kept

  Restart         none requested
  Ubuntu fixes    installed on their own by unattended-upgrades
```

- **Un seul bouton**, pour la version entière : un bouton par ligne ferait
  croire qu'on peut installer Postgres seul. C'est le point fort de l'écran ;
  la commande SSH reste en texte secondaire.
- Le croquis ne montre que ce qui change. Tout le reste de la page demeure :
  avertissements sur Postgres (retard, fin de support), redémarrage automatique,
  créneau, dernières tentatives. Une version de sécurité passe par le même
  bouton, avec son texte d'alerte.
- Sans version disponible : les quatre versions installées, sans bouton.
- Valkey n'apparaît que si le module `cache` est actif.
- **Fenêtre de confirmation** : ce que les applications verront, selon les
  services qui changent et le mode du pool ; une sauvegarde de toutes les bases
  est faite avant ; le serveur ne redémarre pas. Boutons `Cancel` et
  `Install v0.3.1`. Pas de texte à retaper (choix du rédacteur : rien n'est
  perdu et le retour arrière est automatique).
- **Pendant** : étape en cours (sauvegarde, installation, vérification) et
  durée. La console redémarre au passage : la page continue d'attendre sans
  afficher d'erreur, puis se recharge pour prendre la nouvelle interface.
- **Après** : le résultat, qui survit au rechargement, et une ligne dans
  « Latest attempts ». Succès, avec l'attente mesurée ; refus, « nothing was
  changed » et la raison ; échec, « the previous version was put back » et la
  raison.
- **Pas de bouton**, mais l'explication et la commande : binaire non publié,
  vérifications réseau coupées, mise à jour déjà en cours ou interrompue. Ce
  dernier état est réservé à root aujourd'hui : l'inventaire, relevé chaque
  minute en root, le publie pour la console.

Ce que la fenêtre annonce :

| Ce qui change | Pool en `transaction` | Pool en `session` |
|---|---|---|
| Postgres | connexions gardées ; les requêtes, lectures comprises, attendent quelques secondes ; annulé si une transaction dure plus de 30 s ou si une connexion de migration reste ouverte | quelques secondes de coupure |
| PgBouncer | quelques secondes de connexions refusées | idem |
| Valkey | écritures en attente pendant la copie, puis environ 1 s de coupure ; clés gardées | idem |
| Basalith seul | la console redémarre ; si la version change les réglages de Postgres, les requêtes attendent quelques secondes | la console redémarre ; si la version change les réglages de Postgres, quelques secondes de coupure |

## 7. De la console à root

1. La console vérifie que la version affichée est toujours la dernière connue
   et qu'aucune demande n'attend, puis dépose `{identifiant, date, version}`.
   Réservé à un administrateur connecté.
2. Une unité `.path` lance `basalith updates request`, en root.
3. Cette commande lit la demande strictement (taille, âge de 2 minutes au plus,
   champs inconnus refusés). La version doit être la dernière de l'état vérifié
   et plus récente que celle en place. Refus aussi si une mise à jour est en
   cours ou interrompue (l'inventaire de la console peut avoir une minute de
   retard), ou si le binaire en place ne sait pas revenir en arrière.
4. Elle écrit un résultat « en cours » **avant** d'agir, puis lance la même
   mise à jour que la nuit : `upgrade --version <numéro signé>`, sans
   `--allow-unhealthy` ni `--allow-downgrade`. `upgrade` télécharge et vérifie
   de nouveau la signature.
5. Elle écrit le résultat final et l'ajoute à l'historique, marqué « console ».

Une console piratée peut donc, au pire, installer la dernière version signée.

- L'unité a les droits de `basalith-updates-auto.service` : `upgrade` réécrit
  le binaire, les unités et les conteneurs. Une protection plus stricte la
  ferait échouer.
- Pas de délai maximal : la sauvegarde d'une grosse base peut être longue.
  « Interrompu » se déduit de l'unité arrêtée sans résultat final.
- Elle ne doit jamais être arrêtée par la mise à jour qu'elle exécute, retour
  arrière compris (même cas que `UpdatesAutoService` dans `RemoveUnits`).
- Un retour en arrière fait par un binaire qui connaît cette unité désactive le
  `.path`. La v0.2.0 ne la connaît pas : l'unité reste active mais inutile,
  puisque sa console ne dépose aucune demande. Sans danger, dit dans le guide.
- Le module `updates` ne règle que l'automatique : coupé, le bouton marche.
- Une tentative depuis la console est inscrite dans l'historique mais n'use pas
  celle de la nuit : un clic pendant une longue transaction ne doit pas priver
  le serveur d'une version de sécurité. La nuit garde sa règle, une seule
  tentative par version.

## 8. Garder les clés du cache

Aujourd'hui, changer l'image ou un réglage de Valkey vide le cache. Le
2026-12-25, une simple variation de la mémoire mesurée après un changement de
noyau a suffi à le redémarrer.

**Réglages.** `maxmemory` et `maxclients` sont appliqués à chaud, sans
redémarrage.

**Nouvelle image, ou réglage qui exige un redémarrage :**
1. Écritures en pause ; les lectures continuent.
2. Copie des clés par `valkey-cli --rdb` depuis le conteneur en marche. Aucun
   changement préalable de ce conteneur n'est nécessaire.
3. Remplacement du conteneur, qui charge la copie au démarrage.
4. Copie effacée dans tous les cas, y compris une copie oubliée par un passage
   interrompu.

Prouvé le 2026-12-25 sur 9.2.1, avec le même genre de conteneur (compte sans
privilège, `save ""`, pas de volume) : 500 000 clés, durées de vie gardées,
0,8 s de coupure. La copie a pris 5 s, probablement à cause du délai par défaut
de 5 s avant une copie (`repl-diskless-sync-delay`) : à mettre à 0 et à
mesurer.

**Le cache ne bloque jamais une mise à jour.** Place insuffisante, copie de plus
de 30 s ou en erreur : les écritures reprennent, Valkey repart vide et le
résultat le dit. Même chose si la copie n'est pas chargée 15 s après le
démarrage (choix du rédacteur : un cache vide vaut mieux qu'un cache absent) ;
le délai normal de démarrage ne commence qu'ensuite. Une copie refusée par la version qui démarre (cas du retour
arrière vers un Valkey plus ancien) empêche Valkey de démarrer, essai fait :
elle est effacée et Valkey relancé vide.

**Données sur disque.** La copie contient les valeurs des applications, en
clair, quelques secondes : fichier 0600, dans un dossier 0700 de
`basalith-valkey`. Le mot de passe d'administration n'apparaît ni dans les
arguments ni dans les journaux. Le guide, qui dit « nothing is written to
disk », est corrigé.

Le redémarrage d'urgence quand un script bloque Valkey reste sans copie : le
cache repart vide, comme aujourd'hui.

## 9. Preuves attendues

- Un client PgBouncer envoie des lectures en continu pendant une mise à jour qui
  change Postgres : aucune n'échoue ; l'attente la plus longue est mesurée.
- Un client Valkey lit pendant la copie ; toutes les clés et leurs durées de vie
  sont là après ; chaque cas d'échec du § 8 finit avec un Valkey qui répond.
- `components.json` : absent, invalide, avec un champ inconnu, présent ; dans
  tous les cas une version de sécurité reste proposée. La v0.2.0 lit toujours
  une nouvelle version publiée (test avec son vrai code de lecture).
- Demandes refusées : trop vieille, champ inconnu, autre version, version plus
  ancienne, mise à jour déjà en cours ou interrompue.
- Une version qui ne change que la configuration de Postgres : la page n'a pas
  promis l'absence de redémarrage.
- La mise à jour lancée par l'unité se termine alors qu'elle réécrit et recharge
  cette unité, et de même pour un retour arrière.
- Sur une VM, de bout en bout depuis la console, avec une fausse source de
  versions signée ; aucun redémarrage du serveur alors que
  `/var/run/reboot-required` est présent et `auto-reboot` sur `on`.
- Page Updates : requêtes comptées pendant 20 s au repos et pendant une mise à
  jour, aucune boucle.
- La démo montre le bouton et la fenêtre sans rien installer.

## 10. Mise en service

- Le bouton n'apparaît que sur un binaire publié. Un serveur qui tourne sur un
  build de `main` ne l'aura qu'après avoir installé une première fois, en SSH,
  une version publiée contenant ce travail.
- Docs à mettre à jour : guides `updates`, `valkey-cache`, `console`,
  `docs/release.md`, CHANGELOG, skills d'agent.

## Laissé au constructeur

Noms de fichiers et de champs, découpage du code, ordre des tâches, textes
exacts, méthode pour connaître l'étape en cours.
