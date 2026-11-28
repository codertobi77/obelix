# Changelog

All notable changes to ΦBelix are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/) and the project uses
semantic versioning.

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
