# Audit technique ΦBelix — chantier v0.6.x

Date : 2026-12-07
Branche de travail : `feat/v0.6-agent-runtime-development-lifecycle`
Référence auditée : `66c2deb0b195bd1a465268085cc22b0aa4b5295f` (`origin/main`, fusion de la v0.5.1)
Version applicative à l'audit : 0.5.1
Go : 1.27.4 linux/amd64
État Git initial : arbre de travail propre, aucune modification locale à préserver.

## 1. Méthode

L'audit a porté sur les paquets `agent`, `app`, `config`, `orchestration`,
`workflow`, `workflowdef`, `workflowpolicy`, `evidence`, `artifact`,
`storage`, `department`, `skill`, `gstack`, `cli`, `tui`, `configs`, `docs`
et `.github/workflows`, ainsi que sur les appels entre ces composants, les
migrations SQLite, les tests et les chemins d'erreur.

Les tests existants ont servi de référence : `go test ./...` passe sur les
17 paquets testés avant toute modification.

## 2. Cartographie de l'architecture actuelle (v0.5.1)

```
cmd/obelix
  └─ internal/cli (Cobra, sorties JSON, codes de sortie)
       └─ internal/app (racine de composition : config, logger, DB, gstack, agent)
            ├─ internal/config      defaults ← global ← projet, validation, redaction
            ├─ internal/storage     SQLite sans CGo, migrations v1..v5
            ├─ internal/project     marqueur .obelix, enregistrement projet
            ├─ internal/agent       contrat Agent + adaptateur Generic
            ├─ internal/gstack      découverte de gstack et des skills
            ├─ internal/skill       modèle de skill
            ├─ internal/orchestration moteur de run
            │    ├─ internal/workflow      FSM explicite, Definition/Step/Check
            │    ├─ internal/workflowdef   YAML déclaratif, registre, composition
            │    ├─ internal/workflowpolicy gates d'approbation partagés
            │    ├─ internal/evidence      évaluation des critères de sortie
            │    ├─ internal/approval      demandes/décisions humaines
            │    └─ internal/artifact      fichiers sur disque + métadonnées SQLite
            ├─ internal/department  6 départements
            └─ internal/doctor      diagnostics
```

La direction des dépendances est globalement descendante. Le moteur
d'orchestration est le seul composant qui connaît à la fois les workflows,
les agents, les artefacts, les preuves et les approbations.

### 2.1 Exécution d'un run aujourd'hui

```
run start --workflow X
  → résolution de la définition (registre builtin/user/projet)
  → snapshot JSON dans workflows (immuable pour ce run)
  → création workflow_runs (pending)
  → executeStep
       verrou global + verrou de run
       politique : pré-approbation éventuelle (deployment/publishing/destructive)
       création tasks (in_progress), run running (owner, pid)
       collecte des artefacts upstream (sha256 vérifié)
       BuildContext (mission bornée : skill, upstream, progrès, feedback)
       agent.Execute(context.Background(), WorkingDir = racine du projet)
       artifact.Save(stdout) si l'étape déclare un livrable
       evidence.Evaluate (artifact_exists + sections Markdown)
       transition : awaiting_approval | failed | step suivant | completed
       events, evidence, tasks dans une transaction
  → approvals approve
       promotion des preuves humaines, transition atomique
```

Points structurants confirmés :

- `agent.Agent` : `Name`, `Capabilities`, `Detect`, `Execute`.
- `agent.Request` : `Instruction`, `WorkingDir`, `Env`, `Timeout`.
- `agent.Result` : `ExitCode`, `Stdout`, `Stderr`, `Truncated`, `Duration`,
  `Timeout`.
- `Generic` : un seul processus one-shot, instruction sur stdin ou via le
  placeholder `{instruction}`, arguments séparés (aucun shell), timeout,
  `WaitDelay`, sorties plafonnées à 1 Mio par flux.
- `sanitizedEnv` : allowlist fixe (PATH, HOME, LANG, TERM, TMPDIR, TZ, USER,
  SHELL, PWD, XDG_*), les variables supplémentaires ne peuvent pas écraser
  l'allowlist ; les noms invalides sont ignorés.
- Détection : `exec.LookPath` + `--version` avec timeout de 3 s.
- `app.ActiveAgent()` : un seul agent construit depuis `agent.provider`,
  `agent.executable`, `agent.arguments`, `agent.timeout`.
- `tasks` : run/étape/département/skill/agent/statut, mais aucune notion de
  tentative.
- `workflow_runs` : état, statut, owner, pid, erreur, feedback, options.
- `evidence` : une ligne par critère, mécanisme `artifact_exists` ou humain.
- `artifacts` : kind, chemin relatif, sha256, taille, run, task ; le contenu
  est toujours écrit en `.md` dans `.obelix/artifacts/`.
- `workflow.Standard()` : les neuf étapes existent comme données, mais les
  étapes Development → Retrospective n'ont ni livrable, ni check, ni
  exécution réelle.
- `workflowdef` : YAML `fbelix.dev/v1`, validation stricte, composition,
  registre à trois bibliothèques, snapshot par run.
- `workflowpolicy` : gates pré/post, catégories protégées, critères non
  vérifiés mécaniquement = revue humaine.
- `evidence` : vérifie l'existence d'un artefact et des titres Markdown ;
  un agent ne peut pas déclarer un check réussi.
- `approval` : une approbation décidée ne peut plus être rejouée ; une
  approbation ne peut pas promouvoir une preuve `failed`.
- Reprise : verrou de run, réconciliation des tâches `in_progress` en
  `interrupted`, reprise explicite.

### 2.2 Ce qui est solide et doit être conservé

| Mécanisme | Évaluation |
|---|---|
| Aucun shell dans l'adaptateur Generic | À conserver ; les nouveaux runners doivent suivre |
| Allowlist d'environnement | Bonne base ; à étendre par agent et par run |
| Plafonnement mémoire des sorties | À conserver et à réutiliser |
| Snapshot immuable de la définition par run | À conserver et à étendre aux agents/vérificateurs |
| FSM explicite + preuves persistées | À conserver |
| Approbations non rejouables | À conserver |
| Un échec de check ne peut être promu par approbation | À conserver |
| Vérification sha256 des upstream | À conserver |
| Transactions et CAS de statut | À conserver |
| Registre de workflows et validation stricte | À conserver et à étendre |
| Projet isolé par `project_id` | À conserver |
| Artifacts métadonnées SQLite + contenu disque | À conserver et à généraliser |

### 2.3 Limites et manques confirmés

1. **Un seul agent** : pas de registre, pas d'identifiant stable, pas de
   routage par département, pas de fallback explicite.
2. **Pas de runtime indépendant** : l'exécution est directement dans
   `executeStep`, avec `context.Background()` ; une annulation CLI ne peut
   pas arrêter un agent en cours.
3. **Contrôle de processus partiel** : `exec.CommandContext` tue le
   processus direct ; les descendants ne sont pas garantis, pas de SIGTERM
   gracieux, pas de streaming.
4. **Environnement** : `Request.Env` existe mais n'est jamais alimenté par
   l'orchestration ; aucune référence de variable par agent, aucun masquage
   des secrets dans les sorties.
5. **Pas de tentatives** : les tâches sont écrasées/recréées, l'historique
   d'une tentative échouée n'est pas une entité.
6. **Pas de workspace** : l'agent écrit directement dans le dépôt utilisateur.
7. **Pas de capture de changements** : aucun Change Set, aucun diff, aucune
   détection de fichiers hors périmètre.
8. **Checks limités** : `artifact_exists` + sections Markdown ; pas de
   compilation, tests, lint, dépendances, sécurité, intégrité.
9. **Artefacts Markdown uniquement** : chemin `.md` forcé, pas de format,
   MIME, provenance, manifeste multi-fichiers.
10. **Development/QA/Security/Delivery/Retrospective fictifs** : données
    présentes dans `Standard()` mais aucun comportement réel.
11. **Versions incohérentes** : `configs/default.yaml` et `config.Default()`
    annoncent `0.1.0` alors que l'application est en `0.5.1`.
12. **`max_parallel_tasks > 1` refusé** : comportement conservé ; aucun
    parallélisme multi-agents dans ce chantier.

## 3. Matrice fonctionnelle

Légende : ✅ existe et testé ; 🟡 partiel ; ❌ absent.

| Domaine | Fonction | État v0.5.1 | Cible v0.6.x |
|---|---|---|---|
| Agent | Contrat one-shot | ✅ | Conservé |
| Agent | Détection exécutable + version | ✅ | Conservé |
| Agent | Registre multi-agents | ❌ | v0.6.0 |
| Agent | Capacités explicites | 🟡 (3 champs) | v0.6.0 |
| Agent | Routage par département | ❌ | v0.6.0 |
| Agent | Fallback explicite | ❌ | v0.6.0 |
| Agent | Runtime central indépendant | ❌ | v0.6.0 |
| Agent | Annulation / signaux / descendants | 🟡 | v0.6.0 |
| Agent | Streaming / progression | ❌ | v0.6.0 |
| Agent | Env par agent + références | 🟡 | v0.6.0 |
| Agent | Masquage des secrets | ❌ | v0.6.0 |
| Agent | Tentatives persistées | ❌ | v0.6.0 |
| Config | Multi-agents rétrocompatible | ❌ | v0.6.0 |
| Config | Commandes de vérification nommées | ❌ | v0.6.2 |
| Workspace | Worktree Git | ❌ | v0.6.1 |
| Workspace | Copie bornée hors Git | ❌ | v0.6.1 |
| Workspace | Refus dépôt sale | ❌ | v0.6.1 |
| Workspace | Inventaire initial/final | ❌ | v0.6.1 |
| Workspace | Détection renommages/binaires | ❌ | v0.6.1 |
| Workspace | Change Set persistant | ❌ | v0.6.1 |
| Workspace | Export patch/fichiers | ❌ | v0.6.1 |
| Workspace | Périmètre et sensibilité | ❌ | v0.6.1 |
| Verify | Interface Checker + registre | ❌ | v0.6.2 |
| Verify | Structure / Git | 🟡 | v0.6.2 |
| Verify | Compilation / tests | ❌ | v0.6.2 |
| Verify | Analyse statique | ❌ | v0.6.2 |
| Verify | Dépendances / vulnérabilités | ❌ | v0.6.2 |
| Verify | Secrets / permissions | ❌ | v0.6.2 |
| Verify | Résultats persistés + blocage | 🟡 | v0.6.2 |
| Artifacts | Multi-formats | ❌ | v0.6.3 |
| Artifacts | Multi-fichiers + manifeste | ❌ | v0.6.3 |
| Artifacts | Provenance / intégrité | 🟡 (sha256) | v0.6.3 |
| Lifecycle | Discovery → Architecture | ✅ | Conservé |
| Lifecycle | Development réel | ❌ | v0.6.3 |
| Lifecycle | QA réelle | ❌ | v0.6.3 |
| Lifecycle | Security Review réelle | ❌ | v0.6.3 |
| Lifecycle | Delivery réelle | ❌ | v0.6.3 |
| Lifecycle | Retrospective réelle | ❌ | v0.6.3 |
| Lifecycle | Workflow `idea-to-delivery` | ❌ | v0.6.3 |
| CLI | `agent *` | ❌ | v0.6.0 |
| CLI | `changes *` | ❌ | v0.6.1 |
| CLI | `verify *` | ❌ | v0.6.2 |
| CLI | `artifact *` | ❌ | v0.6.3 |
| Stockage | Migrations v6..v9 | ❌ | v0.6.x |
| Docs | Audit, ADR, guides | 🟡 | v0.6.x |

## 4. Architecture cible — Agent Runtime

```
internal/agent
  ├─ Agent (contrat existant, conservé)
  ├─ Capabilities étendues (streaming, sessions, structured output)
  ├─ Generic (one-shot, réécrit sur internal/process)
  └─ Spec / Registry / Router
        Spec : id, nom, provider, exécutable, arguments, timeout,
               départements, env autorisé, capacités, fallback
        Registry : enregistrement de fabriques d'adaptateurs par provider,
                   résolution par id, validation, détection, capacités
        Router : plan déterministe étape → agent au démarrage du run,
                 fallback déclaré, aucune substitution silencieuse

internal/agentruntime
  ├─ Runtime indépendant du workflow
  ├─ RunRequest / RunResult / StreamEvent
  ├─ cycle : résolution → disponibilité → validation → env →
  │          démarrage → sorties/progression → timeout → annulation →
  │          arrêt → collecte → classification → métadonnées
  └─ Sink de progression optionnel (backpressure par écriture synchrone)

internal/process
  └─ exécution argv (jamais de shell), groupe de processus Unix,
     SIGTERM puis SIGKILL après délai, fermeture des flux, timeout,
     annulation, plafond de sortie, codes de sortie

internal/storage
  └─ execution_attempts (run, step, task, tentative, agent, résultat,
     durée, timeout, annulation, chemins de sortie, feedback)
```

Le runtime ne connaît ni `workflow`, ni `storage`. Le moteur lui fournit un
`agent.Agent` déjà résolu (ou un id + routeur) et persiste lui-même la
tentative. Les commandes `agent test` utilisent le runtime sans workflow.

## 5. Architecture cible — Développement, vérification, artefacts

```
internal/workspace
  ├─ Manager.Prepare : worktree Git propre, sinon copie bornée, sinon refus
  ├─ Snapshot initial : HEAD, branche, statut, inventaire (sha256)
  ├─ Capture : créés/modifiés/supprimés/renommés, diff unifié, binaires
  ├─ ChangeSet + ChangedFile
  ├─ Policy : allowed/sensitive/forbidden, suppressions, volume
  ├─ Export : patch + fichiers + manifeste
  └─ Verify : intégrité du Change Set contre le workspace

internal/verify
  ├─ Checker (id, type, description, Check)
  ├─ Input : projet, workspace, run, step, attempt, change set, config
  ├─ Result : statut, résumé, détails, durée, exit code, artefacts, erreur
  ├─ Engine : registre contrôlé, exécution bornée, persistance
  └─ Checkers : artifacts, files, git, command (argv), secrets,
                dependencies, integrity, delivery, prior_checks

internal/artifact
  ├─ Save (compat Markdown v0.5)
  ├─ SaveSpec : format, MIME, step, task, attempt, change set, provenance
  ├─ SaveSet : répertoire + manifeste, chemins confinés, refus symlinks
  ├─ Verify : hashes, fichiers manquants/modifiés, orphelins
  └─ Export : copie contrôlée

internal/workflow
  └─ Step étendu : operation, scope, required capabilities,
     checks typés (phase, params, commande nommée, optionnel)
```

Sécurité des vérificateurs :

- Le YAML ne contient jamais d'exécutable ni d'argv libre.
- Un check `command` référence un nom déclaré dans la configuration
  (`verification.commands`) ou un preset interne contrôlé (`go-build`,
  `go-test`, `go-vet` uniquement si `go.mod` est présent).
- Aucun `sh -c`, aucun shell, working directory confiné, env filtré,
  timeout, sorties bornées, annulation.
- Un check non exécuté est `skipped`/`blocked`, jamais `passed`.
- Un check obligatoire en échec bloque la transition ; une approbation
  humaine ne peut pas le convertir en succès.

## 6. Cycle d'exécution cible

```
run start --workflow idea-to-delivery --goal "..."
  ├─ snapshot workflow + plan d'agents + configuration de vérification
  ├─ discovery      → agent Executive → brief → check sections → approbation
  ├─ specification  → agent Product → spec → check → approbation
  ├─ design         → agent Design → design → checks → approbation
  ├─ architecture   → agent Engineering → architecture → checks → approbation
  ├─ development
  │    ├─ Prepare workspace (worktree/copie)
  │    ├─ agent Engineering (WorkingDir = workspace)
  │    ├─ capture inventaire + diff → ChangeSet → artefacts
  │    ├─ policy de périmètre → findings → gate si sensible
  │    └─ checks de change set
  ├─ quality_assurance
  │    ├─ checks pré : build, tests (argv contrôlé)
  │    ├─ agent Quality rédige le rapport avec les résultats réels
  │    └─ checks post : rapport + tous les checks requis
  ├─ security_review
  │    ├─ checks pré : secrets, dépendances, vulnérabilités si outil
  │    ├─ agent Quality rédige le rapport avec limites explicites
  │    └─ checks post : rapport + secrets/dépendances requis
  ├─ delivery
  │    ├─ manifeste de livraison (artefacts + hashes + changes)
  │    ├─ notes de version et instructions de build déterministes
  │    ├─ prior_checks_passed (QA + sécurité)
  │    └─ approbation humaine
  ├─ retrospective
  │    └─ rapport généré depuis tasks, attempts, change sets,
  │       verification_runs, approvals et events
  └─ completed
```

L'étape Development ne valide jamais sur la seule déclaration de l'agent :
le Change Set, les checks et le périmètre sont vérifiés par ΦBelix.

## 7. Découpage des releases v0.6.x

Le découpage de référence est conservé ; l'audit confirme les dépendances.

### v0.6.0 — Agent Runtime Core

- `internal/process` (Unix + autres plateformes).
- `internal/agent` : capacités, Spec, Registry, Router, Generic réécrit.
- `internal/agentruntime` : runtime central, streaming, annulation,
  classification, métadonnées.
- `internal/config` : multi-agents, env par agent, routage, rétrocompatibilité.
- `internal/storage` : migration v6 `execution_attempts`, colonnes agents.
- `internal/app` : composition du registre/routeur/runtime.
- CLI `agent list|show|detect|test|capabilities`.
- Tests : absent, détecté, version, args, stdin, stdout/stderr, troncature,
  exit non nul, timeout, annulation, descendants, env autorisé/interdit,
  secrets masqués, fallback, agent indisponible, erreur d'adaptateur,
  deux tentatives.

Critère de sortie : un agent peut être détecté, sélectionné, exécuté,
annulé, observé et tracé sans couplage au moteur de workflow.

### v0.6.1 — Development Workspace & Change Tracking

- `internal/workspace` : worktree Git, copie bornée, snapshots, inventaire.
- ChangeSet/ChangedFile, patch, renommages, binaires.
- Policy de périmètre et de fichiers sensibles.
- migration v7 `workspace_snapshots`, `change_sets`, `changed_files`.
- Intégration Development : workspace, capture, artefacts, gate.
- CLI `changes list|show|diff|export|verify`.
- Tests : Git propre/sale, créé/modifié/supprimé/renommé, binaire,
  volumineux, ignoré, symlink, évasion, interruption, retry, deux runs,
  export, intégrité.

Critère de sortie : une tâche produit des changements inspectables et
exportables sans altérer le dépôt utilisateur.

### v0.6.2 — Verification Runtime

- `internal/verify` : interface, registre, résultats structurés.
- Checkers structurels, Git, commandes (build/tests/lint), dépendances,
  secrets, permissions, intégrité.
- Politique d'exécution : argv, preset contrôlé, timeout, annulation,
  sorties bornées, env filtré.
- migration v8 `verification_runs`, `checker_results`.
- Intégration aux preuves et au blocage des transitions.
- CLI `verify list|checkers|show|run` (selon les besoins réels).
- Tests : succès, échec, absent, bloqué, timeout, annulation, sortie
  volumineuse, commande invalide, workspace incorrect, persistance,
  reprise, impossibilité de promouvoir un échec.

Critère de sortie : un échec de compilation ou de tests empêche la
validation de Development/QA.

### v0.6.3 — Artifact System & Complete Lifecycle

- `internal/artifact` : formats, MIME, manifestes, provenance, intégrité.
- migration v9 : colonnes artefacts + manifestes.
- Workflow builtin `idea-to-delivery@1.0.0` (neuf étapes).
- Operations Development, QA, Security, Delivery, Retrospective.
- CLI `artifact list|show|verify|export`.
- Test end-to-end avec faux agent.
- Docs finales, version 0.6.3.
- Tests : tous formats, ensembles de fichiers, manifestes, hashes,
  fichiers absents/modifiés, permissions, chemins malveillants,
  références orphelines, export, compatibilité Markdown.

Critère de sortie : un projet parcourt les neuf étapes et produit une
livraison exploitable avec preuves et traçabilité.

### v0.6.4 — Stabilisation

Non planifiée a priori. Elle ne sera créée que si les tests de bout en bout
ou l'audit final révèlent des défauts de compatibilité, de durcissement ou
de reprise qui justifient une release dédiée.

## 8. Migrations SQLite

Toutes les migrations sont append-only ; aucune migration publiée n'est
réécrite. La base d'une version plus récente reste refusée.

| Version | Contenu |
|---|---|
| v6 | `execution_attempts` ; colonnes `agents.config/departments/capabilities/enabled/last_detected_at` ; `tasks.attempt_id` |
| v7 | `workspace_snapshots`, `change_sets`, `changed_files` + index |
| v8 | `verification_runs`, `checker_results` + index |
| v9 | colonnes artefacts (step, attempt, change set, format, MIME, provenance, validation), `artifact_manifests`, `artifact_manifest_files` |

Compatibilité testée : v1 → v9, v3 → v9, v5 → v9, migration répétée,
préservation projets/workflows/runs/artefacts, refus d'une base plus
récente.

## 9. ADR nécessaires

- ADR-0010 — Agent Runtime indépendant et routage déterministe.
- ADR-0011 — Workspace d'exécution et Change Sets.
- ADR-0012 — Moteur de vérification et commandes contrôlées.
- ADR-0013 — Artefacts multi-formats et manifestes.
- ADR-0014 — Cycle logiciel complet `idea-to-delivery`.

## 10. Risques techniques et de sécurité

| Risque | Impact | Mitigation |
|---|---|---|
| Worktree confondu avec sandbox | Fausse sécurité | Documentation explicite ; permissions système conservées |
| Dépôt utilisateur sale | Perte de modifications | Refus explicite avant Development |
| Copie de gros dépôt | Disque/mémoire | Limites fichiers/octets, refus au-delà, pas de chargement intégral |
| Symlinks hors workspace | Évasion | Résolution `ResolveWithin`, refus des liens dangereux |
| Commande arbitraire via YAML | RCE | Registre de checkers + commandes nommées en config |
| Tests exécutant du code projet | Effets de bord | Documenté, working directory contrôlé, timeout, pas de réseau garanti |
| Secrets dans sorties/logs | Fuite | Env allowlist, masquage, sorties en fichiers 0600, pas de valeurs en SQLite |
| Processus orphelins | Ressources | Groupe de processus, SIGTERM/SIGKILL, WaitDelay |
| Approbation qui masque un échec | Faux positif | Preuves `failed` non promouvables ; checks requis bloquants |
| Boucle de correction infinie | Coût | Aucune boucle automatique ; reprise explicite bornée |
| Migration destructive | Perte d'historique | Append-only, tests de migration |
| Agent indisponible en cours de run | Substitution silencieuse | Plan figé au démarrage, échec explicite, fallback déclaré |
| Sorties énormes | Mémoire | Plafonds par flux, streaming avec backpressure, troncature signalée |

## 11. Conclusion de l'audit

La v0.5.1 fournit des fondations solides : FSM explicite, preuves,
approbations, snapshots, transactions, validation stricte des workflows et
adaptateur Generic sans shell. Le chantier v0.6.x doit étendre ces
fondations, pas les remplacer.

Les deux ensembles sont indissociables : le cycle logiciel complet exige un
runtime fiable (v0.6.0), un workspace et des Change Sets (v0.6.1), des
vérifications réelles (v0.6.2), puis les artefacts et l'intégration des neuf
étapes (v0.6.3). L'ordre d'implémentation suit ces dépendances.

## Addendum v0.6.4

Un audit indépendant de l'implémentation v0.6.0–v0.6.3 a conclu BLOCKED
(quatre blockers). Les corrections correspondantes sont livrées sur la
branche fix/v0.6.4-security-integrity-reliability et tracées dans
docs/audit-v0.6.4-remediation.md (F-01 à F-17 corrigés, F-18 reporté).
