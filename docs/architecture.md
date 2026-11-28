# Architecture

This document describes the architecture actually implemented in v0.1.

## Goals and constraints

- Local-first CLI tool; no server, no daemon, no Docker.
- No AI model runs inside ΦBelix; agents are external processes.
- Modular monolith: one binary, clear package boundaries.
- Must run on modest hardware: sequential by default, bounded memory, bounded time.

## Module map

| Package | Responsibility | Depends on |
|---|---|---|
| `cmd/obelix` | process entry point | `internal/cli` |
| `internal/cli` | Cobra command tree, JSON output, process exit codes | `app`, all services |
| `internal/app` | composition root: config, logger, lazy DB, services wiring | `config`, `storage`, `agent`, `gstack` |
| `internal/config` | config structs, defaults, layered loading, validation, redaction | `configs` (embedded YAML) |
| `internal/core` | IDs, clock — shared primitives | — |
| `internal/storage` | SQLite (no CGo), versioned migrations, repositories for the eight entities | `modernc.org/sqlite` |
| `internal/gstack` | gstack installation discovery, SKILL.md parsing, skill provider | `config`, `skill` |
| `internal/skill` | generic skill model and `Provider` interface | — |
| `internal/agent` | `Agent` interface, hardened `Generic` adapter, env allowlist | — |
| `internal/workflow` | explicit state machine over the product lifecycle | — |
| `internal/department` | the six departments (data + registry) | — |
| `internal/approval` | approval request/decision service with event trace | `storage`, `core` |
| `internal/project` | workspace markers, project registration and resolution | `storage`, `core` |
| `internal/artifact` | artifact files on disk + metadata in the database | `storage`, `project`, `core` |
| `internal/doctor` | composite environment checks | `config`-agnostic inputs |
| `internal/tui` | optional Bubble Tea dashboard | — |
| `configs` | embedded default YAML configuration | — |

Dependency direction is strictly downward: `cmd → cli → app → services → storage/core`.
There is no `pkg/` yet: nothing is meant to be imported by third parties (ADR-0001).

## Startup flow

```
obelix [global flags] command
  1. cli.Run builds app.New(home, cwd)
  2. cobra root PersistentPreRunE → app.Load(configPath)
       defaults ← global YAML (~/.obelix/config.yaml or --config)
                 ← project YAML (nearest .obelix/config.yaml upward)
       validation; "~" expansion; errors reported field by field
  3. the command lazily opens what it needs (DB, gstack, agent)
  4. exit code: 0 ok, 1 error, warnings never fail
```

The database is opened lazily and migrated on first use. Commands that do not need
persistence (e.g. `skills`) never touch the filesystem beyond reads.

## Persistence

Single SQLite database at `~/.obelix/data/obelix.db` (configurable). Schema is
versioned (`schema_migrations`); v1 creates: `projects`, `agents`, `workflows`,
`workflow_runs`, `tasks`, `approvals`, `artifacts`, `events`. Timestamps are
RFC 3339 UTC strings; IDs are prefixed, time-sortable, random-suffixed strings.

The `events` table is append-only and records every significant operation
(project initialization, approval request/decision, artifact creation) so the
history of a project can be reconstructed. Large content never enters the
database: artifacts are files under `<project>/.obelix/artifacts/`, the database
stores path, SHA-256 and size.

## gstack integration

gstack is discovered, never assumed: configured path → `$GSTACK_HOME` → well-known
defaults. An installation is valid when it holds SKILL.md files (shallow probe).
Skill discovery walks the tree to depth 4 (skipping `node_modules`, `.git`, build
directories), parses YAML frontmatter (name, description, version, allowed-tools,
triggers), deduplicates by name keeping the shallowest copy and recording variants,
and reports unreadable files as issues. ΦBelix reads gstack files only.

## Agent abstraction

`agent.Agent` is the provider-agnostic contract: `Name`, `Capabilities`,
`Detect`, `Execute`. The `Generic` adapter:

- resolves the executable via `exec.LookPath` (no shell, ever),
- passes the instruction on stdin, or as the final argument when the configured
  argument list contains `{instruction}`,
- runs with a bounded timeout (`context.WithTimeout` + `WaitDelay`),
- caps stdout/stderr at 1 MiB each and reports truncation,
- inherits only an allowlisted environment (PATH, HOME, LANG, …),
- validates and normalizes the working directory,
- returns non-zero exits as data (`Result.ExitCode`), launch failures and
  timeouts as errors (`ErrTimeout`).

This is deliberately **not** a sandbox: ΦBelix applies limits and hygiene, it does
not claim to isolate external processes.

## Workflow engine

`workflow.Definition` lists ordered steps; `workflow.Standard()` encodes the
lifecycle Discovery → Specification → Design → Architecture → Development →
Quality Assurance → Security Review → Delivery → Retrospective. Each step carries
a department, an optional skill suggestion, optional human approval and exit
criteria. `workflow.Run` enforces:

- advancing requires: not suspended, approval recorded when required, and one
  evidence entry per exit criterion,
- evidence recorded by an agent is never sufficient by itself — verification
  gates are a later, dedicated mechanism (v0.2+),
- suspension/resume preserves the active step,
- every transition is recorded in the run history.

## Security model

- No secrets in configuration files or logs (`config.Redacted()` masks keys
  matching secret fragments by contract).
- Child processes get an allowlisted environment only.
- No shell interpolation anywhere; arguments are passed positionally.
- Output buffers and process runtimes are bounded.
- Approval-gated categories come from `execution.require_approval_for`; the
  approval service has no bypass path: auto-approval is recorded with actor
  `policy` and remains fully traceable.
- Repository and agent outputs are treated as untrusted data.

## Testing strategy

Standard library tests only. Each module carries focused tests; CLI behavior is
exercised end-to-end through `cli.Run` with isolated `HOME` and working
directory. The agent adapter is tested against real system executables
(`cat`, `false`, `sleep`, `env`, a temp shell script) — no real AI agent is
required to run the suite.
