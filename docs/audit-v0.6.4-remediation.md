# Audit v0.6.4 — matrice de remédiation

Suite à l'audit indépendant de v0.6.x (verdict BLOCKED — CRITICAL
FINDINGS), cette page trace chaque constat vers sa correction, ses
fichiers et ses tests de régression.

| Finding | Correction | Fichiers | Tests | Statut |
|---|---|---|---|---|
| F-01 | Campagnes liées au Change Set exact (phase, fingerprint, tentative) ; ordre execute → immutabilité → artefact → persistance ; gate Delivery strict | storage (v10), verify, orchestration/verify.go, lifecycle.go | orchestration/evidence_binding_test.go (stale, pre-agent, wrong attempt, failed latest, immutability) | Corrigé |
| F-02 | Statut not_applicable ; dependencies réécrit (nested, unsupported=blocked, empty lockfile) ; presets Go visibles ; checkers vaccauts bloqués | verify/checkers.go, checks.go, verify.go | verify/status_semantics_test.go | Corrigé |
| F-03 | Contexte SIGINT/SIGTERM au CLI ; terminaison du groupe complet prouvée | cli/cli.go, process/process*.go | process_test.go (descendant ignorant SIGTERM), cli/cancel_test.go, race process | Corrigé |
| F-04 | Export Change Set : sources régulières vérifiées, symlinks refusés, copie hashée, publication atomique | workspace/changes.go, cli/changes.go | workspace/export_security_test.go | Corrigé |
| F-05 | Inventaire complet avant/après suite (workspace + projet si commande project) | orchestration/verify.go, workspace/workspace.go (SnapshotTree) | evidence_binding_test.go (nouveau fichier détecté) | Corrigé |
| F-06 | Provenance global/project ; trust_project_commands global requis ; exécutables relatifs et symlinks shell refusés | config/load.go, config/verification.go, config/config.go | config/provenance_test.go | Corrigé |
| F-07 | Redaction des sorties de commandes persistées ; masqueur de flux pour secrets fragmentés | verify/checkers.go, agentruntime/runtime.go | verify/redaction_test.go, agentruntime/streammask_test.go | Corrigé |
| F-08 | Scan secrets en streaming ; binaires/hors budget = blocked | verify/checkers.go | status_semantics_test.go (gros fichier, binaire) | Corrigé |
| F-09 | Delivery fail-closed : verifier requis, artefacts revérifiés, findings bloquants, checker avec Change Set complet | orchestration/lifecycle.go, verify/verify.go | evidence_binding_test.go (artefact altéré, finding bloquant) | Corrigé |
| F-10 | Plan piné (provider, exécutable, fallback, capacités) revalidé à l'exécution ; pas de re-routage | agent/router.go, agentruntime/runtime.go, orchestration/engine.go | agent/router_test.go, agentruntime/runtime_test.go | Corrigé |
| F-11 | Numérotation réservée par les tâches ; nettoyage des préparations partielles ; états workspace persistés | orchestration/engine.go, workspace/workspace.go, storage (v10) | workspace/recovery_test.go, evidence_binding_test.go (attempt numbers) | Corrigé |
| F-12 | Exports artefacts atomiques et vérifiés, destinations contrôlées | artifact/service.go, workspace/changes.go | artifact/export_security_test.go, workspace/export_security_test.go | Corrigé |
| F-13 | Patch total borné et flag patch_truncated ; baseline copie hash-vérifiée ; répertoires vides et fichiers spéciaux visibles | workspace/workspace.go, changes.go | workspace/integrity_test.go | Corrigé |
| F-14 | Données d'opération résumées ou omises explicitement, jamais tronquées au milieu | orchestration/context.go, lifecycle.go | orchestration/context_bound_test.go | Corrigé |
| F-15 | Mode manuel : Change Set complet, fingerprint, phase manual | cli/verify.go, verify/verify.go | cli/verify_test.go (TestVerifyRunWithChangeSetBindsIntegrity) | Corrigé |
| F-16 | Échecs d'écriture des flux propagés ; sonde --version en répertoire temporaire | orchestration/engine.go, agent/generic.go | agent/detect_test.go | Corrigé |
| F-17 | Fichier VERSION unique ; Makefile/app/config alignés sur 0.6.4 | VERSION, Makefile, internal/app, internal/config, configs/default.yaml | internal/app/version_test.go | Corrigé |
| F-18 | Voir section Deferred | — | — | Reporté |

## Deferred

- F-18 (informatif) : artifact.Snapshot et les helpers de détection de
  format restent des API sans appelant de production ; aucune purge ni
  quota de worktrees n'est introduit. La croissance disque des
  workspaces et des sorties reste bornée par les limites de copie par
  tentative, mais pas dans le temps. À traiter après v0.6.4.

## Limites restantes assumées

- Un descendant qui crée sa propre session/processus-groupe échappe à
  la garantie d'annulation Unix ; les plateformes non-Unix ne tuent que
  l'enfant direct.
- Agents et commandes approuvées conservent les permissions du
  processus ΦBelix : le worktree est une isolation de travail, pas une
  sandbox.
- Le checker dependencies reste un contrôle de présence de lockfiles,
  pas un scan de vulnérabilités.
- Les campagnes historiques sans fingerprint restent consultables mais
  ne satisfont jamais le gate Delivery strict.

## Addendum v0.6.5 (second audit indépendant)

Le ré-audit de v0.6.4 a confirmé F-01…F-05 et F-07…F-17 à l'exception
ci-dessous, et a rouvert F-06 :

| Finding | Constat du ré-audit | Traitement v0.6.5 |
|---|---|---|
| F-06 / B-01 | Auto-confiance : le projet pouvait poser `trust_project_commands` | Politique capturée sur la couche globale seule, restaurée après décodage projet ; `--config` vers le fichier projet (symlinks inclus) conserve la provenance projet ; commandes bloquées nommées dans `obelix config` |
| B-02 (nouveau) | Le projet pouvait imposer `agent.executable` | `agent.trust_project_agents` global requis ; sinon registre et agent legacy rappelés aux définitions globales approuvées |
| N-03 | `verify run` manuel sans contrôle d'immutabilité | Même discipline execute → inventaire → persistance que les suites lifecycle |
| N-07 | Erreurs de persistance avalées dans la branche d'immutabilité | Erreurs combinées et propagées |
| N-04/N-05/N-06 | Ligne dupliquée, métadonnées d'export, branche de clone | Corrigés (tests de garde ajoutés) |

Tout le reste des limites assumées ci-dessus demeure, F-18 inclus.

## Addendum v0.6.5 (troisième audit indépendant)

Le troisième audit a accepté la remédiation v0.6.4 mais a listé neuf
constats résiduels sur la provenance, la persistance et l'intégrité du
workspace. Correspondance :

| Finding | Traitement correctif | Tests |
|---|---|---|
| SUBQ-01 | Provenance projet pour tout fichier du dépôt, quel que soit son nom ou son chemin de sélection (`--config`, `..`, sous-répertoire, copie, symlink, hard link) ; le projet est aussi découvert depuis le chemin réel du descripteur | `config/provenance_matrix_test.go`, `cli/provenance_e2e_test.go` |
| SUBQ-02 | Un `--config` projet remplace la couche projet et conserve la couche globale ; aucun fichier appliqué deux fois | `TestConfigFlagProjectFilePreservesGlobalLayer`, replay CLI |
| SUBQ-03 | Documentation explicite : les deux flags de confiance sont globaux et désactivés par défaut | README, architecture, workflows, ADR-0015, `obelix config` |
| SUBQ-04 | Erreur de persistance du statut échoué propagée ; findings persistés corrompus bloquent Delivery et deviennent un finding bloquant | `cli/changes.go`, `orchestration/lifecycle.go`, `verify/verify.go`, tests orchestration/verify |
| SUBQ-05 | Export Change Set testé en aller-retour (manifest, hashes, patch tronqué, findings, destructions) | `workspace/changes_export_test.go`, `cli/changes_test.go` |
| SUBQ-06 | Hard links reconnus par identité d'inode (`os.SameFile`, `nlink`) et non par nom | `TestConfigProvenanceMatrix` (hard links), replay |
| SUBQ-07 | Classification et décodage sur le même descripteur ; test déterministe de substitution ; course de renommage résiduelle documentée | `TestProjectProvenanceFollowsOpenedDescriptor`, ADR |
| SUBQ-08 | Politique d'intégrité explicite `.obelix`/`.git` (identité du répertoire, config, pointeur `.git`, HEAD/config, hooks) ; changement = échec de capture | `workspace/control_test.go`, `TestRunFailsWhenAgentRewritesProjectConfigInWorkspace` |
| SUBQ-09 | Horodatage à fraction fixe (ordre lexicographique = ordre chronologique) et tris SQL exacts (voir A5-03 : `strftime` seconde UTC + fraction REAL + tie-breaker) | `storage/ordering_test.go` |

Aucune migration : le schéma reste v10. Les limites résiduelles
(renommage hors arbre, hard link créé hors de tout projet, contenu
runtime non fingerprinté) sont documentées dans l'ADR-0015 et
l'architecture.

## Addendum v0.6.5 (quatrième audit indépendant)

Le quatrième audit a confirmé SUBQ-01 à SUBQ-08, laissé N-08 non corrigé
et N-09 partiellement corrigé, et démontré un contournement critique du
store de preuves. Correspondance :

| Finding | Traitement correctif | Tests |
|---|---|---|
| NEW-01 | `storage.driver/path` rappelés depuis la couche de confiance (le projet ne peut plus rediriger la base de preuves) ; refus à l'ouverture de toute base portant triggers/vues étrangers (`ErrUntrustedSchemaObject`) | `TestProjectCannotRedirectEvidenceStoreE2E`, `TestOpenRefusesDatabaseWithForgedEvidenceTrigger`, `TestProjectCannotRedirectAuthorityPaths` |
| NEW-02 | Bloc `gstack` rappelé depuis la couche de confiance ; découverte sans `./gstack` du dépôt audité | `TestFindNeverDiscoversRepositoryLocalGstack`, tests config |
| NEW-03 | `workspace.path` rappelé ; `require_approval_for` = union (le projet élargit, ne réduit jamais) | tests config (NEW-01/03) |
| NEW-04 | Import `time` manquant du stub non-Unix corrigé ; cross-builds Linux/Darwin/Windows verts | cross-builds |
| NEW-05 | Sévérités fail-closed : seules `info`/`warning` sont non bloquantes ; normalisation à `blocking` à la reconstruction | `workspace/severity_test.go`, `verify` unknown-severity, gate orchestration |
| NEW-06 | `core.hooksPath` effectif fingerprinté (cible, contenu, modes, symlink résolu) ; chemin résolu par Git lui-même et environnement Git assaini (voir addendum A5-01) | `TestControlPolicyProtectsHooksPathTarget`, `TestEffectiveGitHooksPathMatchesGit` |
| N-08 | `Persist`/`Run` échouent explicitement (`ErrPersistenceNotConfigured`) sans store/projet ; `Execute` = éphémère nommé | `TestEngineRunRequiresPersistence` |
| N-09 | Ordre exact par seconde UTC tronquée + fraction REAL + tie-breaker (voir addendum A5-03), sans migration | `ordering_test.go` (formats mixtes, sub-millisecond, `started_at DESC`) |
| SUBQ-05 | `BaselineHash` documenté (digest d'inventaire du snapshot) et réhydraté à la reconstruction | `TestChangeSetFromStoredHydratesBaselineHash` |

Aucune migration : le schéma reste v10. Limite résiduelle assumée : un
agent externe (non sandboxé, permissions utilisateur) ayant déjà accès
au répertoire personnel peut altérer les fichiers de la base de
confiance ; la garantie est que le dépôt et sa configuration ne peuvent
pas sélectionner cette base.

## Addendum v0.6.5 (cinquième audit ciblé)

Le cinquième audit a confirmé les protections NEW-01 à NEW-05 et
SUBQ-01 à SUBQ-08 et laissé trois constats résiduels sur la bordure :
A5-01 (résolution de `core.hooksPath`), A5-02 (tri des artefacts dans
l'évaluation de preuves) et A5-03 (précision de l'ordre temporel
inter-format). Aucune migration : le schéma reste v10 et aucune donnée
n'est réécrite.

| Finding | Traitement correctif | Tests |
|---|---|---|
| A5-01 | Le chemin de hooks effectif n'est plus déduit par un parseur privé : `git rev-parse --git-path hooks` le résout avec la configuration système/globale/worktree, les `include`/`includeIf`, `~`, les chemins relatifs et absolus, exactement comme Git lancera les hooks. Le chemin résolu est fingerprinté (`hooks-effective-path`), un hook installé en symlink est suivi via son fichier résolu (contenu + mode), et toute résolution impossible (Git absent, non-dépôt, configuration inutilisable) échoue en mode fermé. Toutes les invocations Git utilisent un environnement purgé des variables de sélection de dépôt et d'injection de configuration (`GIT_DIR`, `GIT_WORK_TREE`, `GIT_CONFIG*`, ...). | `TestEffectiveGitHooksPathMatchesGit` (défaut, local, global, include, includeIf, `~`, worktree lié, précédence), `TestEffectiveGitHooksPathIgnoresAmbientOverrides`, `TestControlPolicyDetectsGlobalHooksPathChange`, `TestControlPolicyDetectsSymlinkedHookTargetChange`, `TestControlPolicyTracksSymlinkedHooksDirectory`, `TestPrepareRefusesNonDirectoryHooksPath`, `TestControlStateFailsClosedWithoutGit` |
| A5-02 | Le tri Go redondant de l'évaluation d'artefacts est supprimé : `ListArtifacts` fournit l'ordre SQL exact (instant puis ID) et la dernière ligne correspondante est retenue. Un timestamp égal est départagé par l'ID documenté, jamais par un tri instable. | `TestEvaluateLatestArtifactUsesSQLOrderOnEqualTimestamp`, `TestEvaluateLatestArtifactMixedPrecision`, `TestEvaluateLatestArtifactVariableWidth`, `TestEvaluateLatestArtifactSingle` |
| A5-03 | Les requêtes temporelles n'utilisent plus `julianday()` (milliseconde) : tri par `strftime('%Y-%m-%dT%H:%M:%S', col)` (seconde UTC, offsets et formats historiques normalisés), puis par la fraction exacte extraite du texte et convertie en REAL (largeur variable, arrêt au terminateur), puis par la clé naturelle (`id`, `check_id`, `attempt`). `%f` est rejeté (arrondi à la milliseconde). | `TestListRunChangeSetsOrdersMixedTimestampFormats`, `TestListRunsOrdersMixedTimestampFormatsDescending`, `ordering_test.go` (sub-millisecond, `started_at DESC`) |

Limites résiduelles documentées :

- A5-03 : la précision garantie est la nanoseconde (9 chiffres
  fractionnaires). Une valeur historique portant plus de 9 chiffres est
  convertie en REAL et peut comparer égal au-delà de la précision double
  (~1e-16) ; ΦBelix n'en écrit jamais. Un timestamp illisible par SQLite
  (`strftime` renvoie NULL) est ordonné avant les instants valides au
  lieu de faire échouer la lecture ; une telle ligne ne peut provenir que
  d'une édition manuelle de la base. La garantie nanoseconde est testée
  avec le moteur réellement embarqué (`modernc.org/sqlite` v1.63.0,
  SQLite 3.54.1) via `internal/storage/order_driver_test.go` et un oracle
  Go indépendant. D'autres builds SQLite (par exemple 3.45.1) arrondissent
  certaines bornes à neuf chiffres différemment et peuvent inverser une
  frontière d'année ou d'offset : la garantie est donc conditionnée au
  moteur testé, pas universelle.
- A5-01 : la résolution dépend de l'exécutable `git` trouvé dans `PATH`.
  C'est voulu : le fingerprint doit refléter Git que l'utilisateur lance.
  Un `PATH` sans Git fait échouer la préparation/capture, jamais passer
  silencieusement. Fenêtre pré-fingerprint (AUD-A501-1) : `Prepare` lance
  ses opérations Git initiales (`rev-parse --show-toplevel`, `status`,
  requêtes HEAD/branche, `worktree add`) avant de prendre le premier
  snapshot des contrôles. Un hook `core.fsmonitor` défini dans le dépôt
  source peut donc s'exécuter pendant cette fenêtre. La protection
  annoncée est la **détection** des modifications de contrôles pendant la
  tentative (`ErrControlPathChanged` au `Capture`), pas la suppression
  générale de l'exécution des hooks du dépôt source ; l'agent ne peut pas
  contourner A5-01 après son démarrage.
- A5-04 (informatif, vérifié, non corrigé) : une base préchargée avec des
  preuves forgées mais sans trigger ni vue supplémentaire passe le
  contrôle de schéma au chemin de confiance. Seul un agent ou un
  utilisateur ayant déjà un accès en écriture au répertoire personnel
  peut la placer là (modèle sans sandbox) ; ce n'est pas un chemin
  contrôlé par le dépôt. Documenté dans README, `architecture.md` et
  l'entrée NEW-01 du CHANGELOG.
- A5-05 (informatif, vérifié, non corrigé) : une vue créée par
  l'utilisateur dans la base de preuves est refusée comme objet de schéma
  non fiable (`doctor` échoue, `status` affiche `database: unavailable`
  avec le nom de la vue) et doit être supprimée pour réutiliser la base.
  Compatibilité opérationnelle documentée ; les triggers légitimes
  restent comparés par nom, table et corps.

## Addendum — remédiation suite à l'audit indépendant SubQ (P1/P2)

Aucun BLOCKER/CRITICAL/MAJOR n'était retenu. Trois correctifs techniques
et deux consolidations de documentation ont été appliqués sans changement
de schéma (v10) ni nouvelle commande :

| Constat | Traitement |
|---|---|
| AUD-A502-1 (MINOR) | `Engine.collectUpstream` ne compare plus `CreatedAt` en chaîne : il conserve, pour chaque type, le dernier artefact de l'ordre canonique `ListArtifacts` (instant puis ID), le même que `evidence.go` et `artifactsChecker`. Le contrôle de hash et l'absence de fallback restent intactes. Tests : `internal/orchestration/upstream_order_test.go` (égalité d'instant, précision mixte, offsets, plusieurs artefacts, plusieurs types, artefact illisible ou hash invalide). |
| AUD-A506-1 (MINOR) | Socle de vérification sous autorité globale : `verification.enabled/timeout/presets/auto/pre_agent` sont restaurés depuis la couche de confiance ; les ajouts projet sont autorisés de façon additive (noms globaux d'abord, doublons ignorés), les réductions/remplacements sont écartés et toute tentative est listée par `obelix config`. Tests : `internal/config/coverage_test.go` et `internal/verify/coverage_test.go` (campagne `passed` avec le socle QA complet, absence de fallback silencieux). |
| AUD-A503-1 (MINOR) | Tests de bornes contre le driver embarqué SQLite 3.54.1 avec oracle Go indépendant (`internal/storage/order_driver_test.go`) ; dépendance au moteur documentée dans CHANGELOG et `architecture.md`. |
| AUD-A501-1 (INFO) | Fenêtre pré-fingerprint de `Prepare` documentée ci-dessus et dans `architecture.md` ; aucune prétention de prévention générale des hooks. |

Matrice des champs de configuration projet (autorité après la remédiation) :

| Champ | Surcharge projet | Raison |
|---|---|---|
| `verification.trust_project_commands`, `agent.trust_project_agents` | interdite (global-only, défaut off) | B-01/B-02 : le dépôt ne s'auto-autorise pas |
| `verification.enabled`, `timeout`, `presets`, `auto`, `pre_agent` | socle intact ; ajouts de suites autorisés, réduction/remplacement écarté, tentative listée | socle de preuves QA/Security conditionnant la livraison |
| `storage.*`, `workspace.path`, `gstack.*` | interdite (global-only) | NEW-01/02/03 : sélection de l'autorité |
| `execution.require_approval_for` | additive seulement | le projet peut élargir, jamais réduire le minimum global |
| commandes/agents nommés par le projet | bloqués sans trust global | mêmes règles que B-01/B-02 |
| `app.*`, `ui.*`, `agent.timeout`, `execution.mode`, `execution.max_parallel_tasks` | autorisée | présentation ou fonctionnement local, sans élévation de confiance |

A5-04, A5-05 et A5-07 conservent leur classification (MINOR/INFO/INFO) et
leurs limites documentées ; aucune garantie cryptographique n'est
revendiquée contre un acteur disposant déjà des permissions OS de ΦBelix.
