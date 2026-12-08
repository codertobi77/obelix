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
