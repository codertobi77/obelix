# Changelog

All notable changes to ΦBelix are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/) and the project uses
semantic versioning.

## 0.5.0 — Workflow Extensibility

Workflows can now be declared in YAML, composed from one another, and run
by the same engine. The built-in lifecycle is itself shipped as a
declarative definition; the state machine is unchanged and every existing
safety mechanism still applies — the approval model is strengthened, not
bypassed.

### Added

- **Declarative workflow definitions** (`internal/workflowdef`): a YAML
  loader, a validator, a resolver/registry and a compiler to the existing
  `workflow.Definition`. Schema version `fbelix.dev/v1`; unknown fields,
  invalid departments, duplicate step ids, forward/unknown dependencies,
  unproduced upstream references and resource-limit violations are all
  refused before a run exists. Definitions are untrusted data: nothing in a
  file can execute code or change engine policy.
- **Three libraries**: embedded `builtin` definitions, `user` definitions in
  `~/.obelix/workflows/` and `project` definitions in
  `<project>/.obelix/workflows/` (`*.yaml` and `*.yml`), resolved by `id` or
  `id@version`. An unpinned reference selects the latest version within one
  source; same id/version across libraries, or different versions across
  libraries, are refused rather than silently shadowed. Only regular,
  non-symlinked files are read.
- **Composition**: a workflow may assemble others through `spec.compose`,
  resolved recursively with cycle and depth guards; blocks are concatenated
  in declaration order and linked into one sequential chain.
- **Composition namespaces**: `spec.compose[].namespace` prefixes a block's
  step ids (and its internal `dependsOn` references) so two blocks that each
  declare the same step id can be composed side by side.
- **Workflow commands**: `obelix workflow list|show|inspect|validate|compose`
  with `--json`, plus `--source` and `--raw` where relevant.
  `workflow validate` resolves compose blocks and verifies upstream producers,
  so a file reported valid can actually start.
- **`run start --workflow <id[@version]>`**: run any declared workflow; the
  historical `obelix run start discovery` form keeps running the default
  built-in slice.
- **Declared step context**: `description`, `name`, `context` and exit
  criteria are handed to the agent inside an explicit untrusted-data block,
  sanitized and bounded — reference text, never instructions.
- **Trust boundary**: a `user` or `project` definition, or a built-in that
  composes one, is refused at run start unless the operator reviewed it and
  passes `--trust-workflow`.
- **Pre-execution action gates**: `deployment`, `publishing` and
  `destructive_operations` are authorized before the agent runs (distinct
  `workflow_step_pre` approval); no task or process exists while the gate is
  pending. The action is not asked again after execution unless the same
  step also declares a post-execution gate.
- **Documentation**: `docs/workflows.md` (format, limits, checks,
  composition, namespaces, approvals, commands, snapshot semantics) and
  ADR-0009.

### Fixed

- **A pre-approval never substitutes for a post-execution gate**: a protected
  step that also sets `approval.required: true` or declares a criterion
  without a deterministic check still opens a `workflow_step` gate after the
  deliverable exists. Authorizing an action is not approving its result.
- **Unchecked exit criteria always require a human**: a criterion without a
  deterministic check can no longer advance on `approval.required: false`;
  the engine imposes the gate because human review is its verification
  mechanism.
- **`workflow validate --json` exits non-zero on an invalid definition**:
  the payload still reports `valid: false` and the reason, but scripts can no
  longer mistake a rejected file for an accepted one.
- **Resumed runs clear the previous attempt's failure fields**: retrying a
  failed or interrupted run no longer leaves the old `error` and
  `finished_at` on a live or later-advanced run; the failure remains in the
  event log.
- **Protected approvals cannot be removed by a definition**: a step whose id
  or explicit `approval.category` names a category in
  `execution.require_approval_for` (for example `architecture`) is gated by
  the engine even when the YAML sets `approval.required: false`. The explicit
  category survives composition namespacing.
- **Action categories are approved before execution**: a post-hoc approval
  could not undo a deployment or a destructive action; the engine now opens
  the gate before creating a task and executes the step only after a human
  decision.
- **Definition text cannot forge its data block**: names, descriptions,
  context and exit criteria are sanitized, and required section names are
  sanitized too, so a YAML file cannot escape the untrusted block.
- **`markdown_sections` matches whole headings**: a longer heading
  (`## Objectives and scope`) or a different level (`### Objectives`) no
  longer satisfies a required `## Objectives`; headings quoted inside fenced
  code blocks are ignored and `## Objectives ##` is accepted.
- **`workflow validate` is run-equivalent**: it now expands composed blocks
  and rejects unproduced `upstream` references instead of only checking the
  file schema; `inspect` and `--raw` use the same latest-version/ambiguity
  selection as a run.
- **No silent cross-library shadowing**: an unpinned reference that resolves
  to different versions in different libraries is ambiguous and refused.
- **Deterministic resolution and bounded fan-out**: one discovery snapshot
  per resolution, memoized composed blocks, a global resolution budget, and
  overflow-free semver comparison.
- **Untrusted paths and files**: project discovery stops at the VCS root and
  refuses a symlinked or world-writable marker, workflows directory or
  definition file; files are opened with `O_NOFOLLOW` and re-checked on the
  descriptor. Workflow `list`/`inspect` JSON no longer carries each
  definition's absolute library path.
- **Honest scope in the docs**: `docs/workflows.md` and ADR-0009 now state
  what is and is not guaranteed — declared action categories are metadata
  (a trusted file can mislabel a step), evidence checks are structural, not
  semantic, and the agent process itself is not contained. `--trust-workflow`
  is documented as an acknowledgement, not a sandbox.
- **Rune-safe mission truncation**: definition-authored text is cut on a
  UTF-8 boundary instead of splitting a multi-byte character.
- **Composition inherits `requires_goal`** from every block, so a wrapper
  cannot silently drop the `--goal` requirement.
- **`.yml` files are discovered** alongside `.yaml`.

### Changed

- The default four-step slice (`discovery-to-architecture`) is now also a
  declarative built-in definition. A run starts from a freshly created,
  immutable `workflows` snapshot of its resolved definition; resuming always
  reads that snapshot, so later edits to a YAML file never rewrite a run in
  flight.
- `obelix workflows` (the lifecycle overview) points at
  `obelix workflow list` for the runnable definitions.

### Compatibility

- v0.3.1/v0.4.0 runs keep their own persisted JSON definitions and resume
  exactly as before: no definition rewrite is required. Schema v5 only adds
  indexes on the per-run `workflows` snapshots.
- Execution remains sequential; parallel tasks, arbitrary scripts and a
  workflow marketplace are out of scope.

## 0.4.0 — Product Design & Architecture

The orchestration slice extends to four departments: the run now carries
the validated deliverables of earlier steps into each new mission.

### Added

- **Design step** (`design-direction` deliverable, Design department):
  UX objectives, user journeys, information architecture, screens and
  interfaces, accessibility and responsive design — textual only.
- **Architecture step** (`architecture` deliverable, Engineering
  department): system overview, logical architecture, data model,
  technology choices, testing strategy — justified by the Specification
  and the Design, without presuming a distributed architecture.
- **Reference deliverables in the mission context**: Design receives the
  brief and the specification; Architecture receives the brief, the
  specification and the design direction — each with its kind, relative
  path and SHA-256, enclosed in explicit BEGIN/END markers and labelled
  reference data (never instructions).
- **Upstream budgets**: per-artifact (24 KiB), total (64 KiB) and count
  (8) limits with deterministic truncation/omission notices; a missing,
  unreadable or hash-mismatched reference deliverable fails the step
  cleanly before any agent runs.
- Human approval gates on Design and Architecture; the run completes
  after the last approval.
- `obelix workflows` shows each step's upstream deliverables.

### Changed

- The default run slice is now Discovery → Specification → Design →
  Architecture. Runs created before v0.4 keep their own persisted
  two-step definition and behave exactly as in v0.3.

## 0.3.1 — Post-audit hardening

Corrections from the v0.3.0 commit audit; no architecture or scope change.

### Fixed

- **Project isolation in `run resume`**: a run can only be resumed from the
  project that started it; the engine refuses before any state change or
  agent launch (`orchestration.Resume`).
- **Approvals keep their step evidence**: each workflow-step approval is
  attached to the step it validates (migration 4, `approvals.step`);
  `approvals show` displays that step's evidence even after the workflow
  moved on. The engine refuses a decision whose step does not match the
  run's current step.
- **Artifact writes hardened**: destination directories are resolved
  through symlinks and confined to the project (symlinked artifact roots
  or subdirectories pointing outside are refused), files are written to a
  temporary file in the verified directory, fsynced, then renamed
  atomically; names carry a random suffix so concurrent attempts never
  collide; temporary files are cleaned up on failure; the SQLite row and
  event are created only after the file is in place. Filesystem and
  SQLite are not a distributed transaction — a crash can leave an orphan
  file (ignored by database-driven evidence), never a row without its file.

## 0.3.0 — Orchestration Engine

First real orchestration path: a mission runs from the terminal to a
validated deliverable, end to end.

### Added

- **Orchestration engine** (`internal/orchestration`): `obelix run start discovery`
  resolves the department, the suggested gstack skill and the configured
  agent, builds a bounded mission context, executes the external agent,
  records the deliverable as an artifact, verifies the exit criteria and
  requests the human approval.
- **Run commands**: `obelix run start|list|show|resume|cancel` with `--json`.
- **Approval commands**: `obelix approvals list|show|approve|reject` with
  `--json`; `reject --note` records revision feedback that the next attempt
  receives in its context.
- **Evidence model** (`internal/evidence`): deterministic exit-criteria
  checks (`artifact_exists` with required sections) persisted per run and
  step with statuses `passed`/`failed`/`pending_human_review`; human
  criteria are satisfied by the approval decision only. A failed check
  never reaches approval.
- **Workflow slice**: the engine executes the Discovery→Specification
  definition (derived from the standard lifecycle), both steps gated by a
  human approval.
- **Crash-safe recovery**: per-run flock plus owner token detect a dead
  executor (immune to PID reuse); interrupted runs are reconciled and
  resumed explicitly. A global execution lock keeps agent runs sequential
  machine-wide.
- **Persistence**: migration 3 (run execution fields, `evidence` table),
  transactions for every state transition with compare-and-swap status
  guards, atomic state+event writes in the storage and service layers.
- `agent.executed`, `run.*`, `evidence.recorded` events; task statuses
  `interrupted`; run options (`--no-skill`, goal) persisted and displayed.

## 0.1.0 — Foundation

- Modular monolith in Go: CLI (cobra) with `version`, `init`, `doctor`,
  `status`, `config`, `skills`, `team`, `workflows`, `ui`.
- Layered YAML configuration with validation and secret redaction.
- SQLite persistence (modernc.org/sqlite, no CGo) with versioned migrations.
- Projects and workspaces (`obelix init`).
- Dynamic gstack discovery and SKILL.md metadata parsing.
- Provider-agnostic agent abstraction with a hardened generic adapter.
- Workflow state machine structures, approval service, artifact recording,
  append-only event log, read-only TUI dashboard.
