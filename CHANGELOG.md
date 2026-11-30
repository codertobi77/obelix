# Changelog

All notable changes to ΦBelix are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/) and the project uses
semantic versioning.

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
