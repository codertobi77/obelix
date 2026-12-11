# ADR-0015 — v0.6.4 hardening: bound evidence, strict statuses, real cancellation

- Statut : accepté (v0.6.4)
- Date : 2026-12-08

## Contexte

L'audit indépendant de v0.6.3 a conclu BLOCKED : les preuves QA/Security
n'étaient pas liées au Change Set exact, des contrôles non exécutés
pouvaient réussir, Ctrl-C n'atteignait pas l'agent, et les exports
suivaient les symlinks.

## Décision

- Les campagnes portent une phase (pre_agent, post_agent, manual), un
  fingerprint du Change Set et la tentative Development ; le gate de
  Delivery exige les campagnes post_agent liées au dernier Change Set
  vérifié et revérifie artefacts et findings.
- Les statuts sont stricts : seul passed satisfait un contrôle requis ;
  not_applicable rend explicite la non-applicabilité.
- Le CLI s'exécute sous un contexte SIGINT/SIGTERM transmis au runner
  de processus, qui termine le groupe entier sur Unix.
- Les exports sont atomiques, vérifiés et refusent symlinks et
  destinations non vides.
- Les commandes issues de la configuration projet exigent
  verification.trust_project_commands dans la configuration globale.
- Les plans d'agents pinent provider, exécutable, fallback et capacités.

## Conséquences

Schéma v10 additif ; les anciennes campagnes (phase manual, fingerprint
vide) restent consultables mais ne satisfont jamais le gate strict.
Aucune sandbox n'est introduite : agents et commandes approuvées
conservent les permissions du processus ΦBelix.

## Addendum v0.6.5 — provenance de la configuration

Le second audit indépendant a démontré que la couche projet, décodée
dans la même structure que la couche globale, pouvait poser elle-même
`verification.trust_project_commands: true` et imposer un exécutable
d'agent. Décision v0.6.5 : la politique de confiance est capturée
après la seule couche globale/utilisateur puis restaurée après le
décodage projet ; les définitions d'agents approuvées sont celles du
snapshot global. Deux autorisations globales distinctes existent
désormais : `verification.trust_project_commands` (checks) et
`agent.trust_project_agents` (exécutables d'agents), désactivées par
défaut. Un fichier projet désigné via `--config` (ou par symlink)
conserve sa provenance projet. Aucune migration n'est ajoutée.

## Addendum v0.6.5 — provenance par descripteur (correctif post-audit)

Le troisième audit indépendant a montré que la provenance reposait encore
sur le nom du fichier : seul `.obelix/config.yaml` (ou son symlink) était
reconnu comme projet, si bien qu'un fichier arbitraire du dépôt chargé
via `--config`, ou un hard link, redevenait une couche « globale » et
pouvait s'auto-autoriser (SUBQ-01). Nommer le fichier projet avec
`--config` supprimait aussi la couche globale (SUBQ-02).

Décision corrective :

- La provenance est décidée par le fichier réellement ouvert, jamais par
  son nom. Le chargeur ouvre le descripteur une seule fois, le classe
  (containment lexical, chemin réel du descripteur sur Linux, identité
  d'inode pour les cas ambigus, y compris les hard links), puis décode
  ce même descripteur : il n'y a pas de fenêtre entre classification et
  lecture. Le projet est aussi découvert depuis le chemin réel du
  descripteur : un symlink externe qui désigne un fichier du dépôt,
  sélectionné depuis un répertoire hors projet, garde la provenance
  projet. Sur les plateformes sans chemin de descripteur, la cible du
  symlink résolue avant l'ouverture sert d'indice conservateur : il ne
  peut que classer « projet », jamais « utilisateur ».
- Tout fichier sous l'arbre projet garde la provenance projet, qu'il
  soit découvert, désigné par `--config`, atteint par `..`, un
  sous-répertoire, une copie, un symlink ou un hard link. Un fichier
  global qui partage physiquement un inode avec le projet est refusé,
  pas silencieusement dégradé. Limite de portée assumée : un hard link
  créé hors de tout projet vers un fichier du dépôt ne peut être
  rattaché à un projet sans parcourir tout le système de fichiers ; la
  garantie couvre les projets pertinents (répertoire courant et ancêtre
  du fichier sélectionné) et la fabrication de cet alias exige un accès
  en écriture hors du dépôt.
- Un `--config` projet remplace la couche projet découverte et conserve
  la couche globale par défaut ; un `--config` externe remplace la
  couche globale (comportement antérieur). Aucun fichier n'est appliqué
  deux fois.
- Les deux autorisations (`verification.trust_project_commands`,
  `agent.trust_project_agents`) sont globales, désactivées par défaut,
  et lues uniquement depuis la couche utilisateur.
- Les chemins de contrôle sont fingerprintés à la préparation du
  workspace : l'identité du répertoire `.obelix` (un remplacement par un
  symlink est un changement), `.obelix/config.yaml`, le pointeur `.git`
  du worktree, les fichiers Git `HEAD`/`config` et les hooks du
  répertoire commun (contenu et bit exécutable : un hook est du code que
  le Git de l'utilisateur exécutera). Toute modification fait échouer la
  capture (`ErrControlPathChanged`) au lieu d'être ignorée avec les
  répertoires exclus.

Limite résiduelle documentée : la lecture du chemin réel du descripteur
(`/proc/self/fd` sous Linux) ferme la substitution entre classification
et lecture, mais un processus qui renomme hors de l'arbre un fichier
projet déjà ouvert avant la classification peut encore le faire passer
pour un fichier utilisateur. La course de renommage reste possible sur
toute plateforme dont le chemin du descripteur reflète le nom courant ;
elle est documentée, pas niée. Aucune migration n'est ajoutée (schéma
v10 inchangé).

## Addendum v0.6.5 — autorité du stockage et champs globaux (correctif post-quatrième audit)

Le quatrième audit a confirmé SUBQ-01…08 mais a démontré un contournement
critique : `storage.path` était modifiable par la configuration projet,
si bien qu'un dépôt pouvait imposer sa propre base SQLite (préchargée
d'un trigger forgeant des campagnes `passed`) comme source de preuves.

Décisions correctives :

- Les champs qui sélectionnent l'autorité sont rappelés depuis la couche
  de confiance, comme les deux flags de trust : `storage.driver` /
  `storage.path`, `workspace.path`, tout le bloc `gstack`, et le minimum
  de `execution.require_approval_for` (union : le projet peut élargir,
  jamais réduire). Un `--config` externe reste la couche utilisateur et
  peut donc les définir.
- Défense en profondeur : l'ouverture d'une base contenant des triggers
  ou vues autres que le compteur d'événements du schéma est refusée
  (`ErrUntrustedSchemaObject`), y compris au chemin de confiance.
- La découverte GStack ne considère plus `./gstack` dans le dépôt
  audité : un skill du dépôt ne devient jamais une instruction de
  confiance implicite.
- Les sévérités de findings sont fail-closed : seules `info` et
  `warning` sont non bloquantes ; toute autre valeur bloque Delivery et
  est normalisée à `blocking` lors de la reconstruction.
- `verify.Engine.Persist`/`Run` échouent explicitement
  (`ErrPersistenceNotConfigured`) sans store ou sans projet ; l'exécution
  éphémère passe par `Execute`, nommée comme telle.
- Décision initiale v0.6.4 (historique, remplacée) : l'ordre temporel SQL
  était `julianday(col), col, id` ; `julianday` ne garde que la
  milliseconde et la colonne brute (forme UTC à largeur fixe) devait
  restaurer l'ordre nanoseconde des lignes actuelles, sans migration.
  Amendement v0.6.5 (A5-03) : cette approche est **abrogée** et
  `julianday` est remplacé par
  `strftime('%Y-%m-%dT%H:%M:%S', col)` puis par la fraction exacte
  extraite du texte et convertie en REAL, puis par la clé naturelle.
  L'ordre inter-format (fractions de largeur variable, offsets,
  séparateur espace) et la nanoseconde sont exacts sans migration ; la
  limite (plus de neuf chiffres fractionnaires, timestamps illisibles)
  est documentée dans `docs/audit-v0.6.4-remediation.md`.
- Le hooks effectif (`core.hooksPath`) est fingerprinté avec les autres
  chemins de contrôle, cible symlink comprise. Amendement v0.6.5
  (A5-01) : le chemin effectif est résolu par Git lui-même
  (`git rev-parse --git-path hooks`), le chemin résolu est fingerprinté,
  et toutes les invocations Git ignorent les variables ambiantes de
  sélection de dépôt ou d'injection de configuration.

Limite résiduelle assumée : les agents externes s'exécutent avec les
permissions de l'utilisateur, sans sandbox système. Un agent disposant
déjà d'un accès en écriture au répertoire personnel peut altérer les
fichiers de la base de confiance directement ; la garantie établie est
que ni le dépôt ni sa configuration ne peuvent *sélectionner* cette
base. Aucune migration n'est ajoutée (schéma v10 inchangé).
