# ΦBelix

**Local-first workflow orchestration for external coding agents.**

ΦBelix turns a coding-agent CLI into a structured, resumable delivery process. Each step receives a bounded mission and a declared deliverable, deterministic checks verify the artifact, and human approvals protect the decisions that matter. Runs, evidence, approvals, and events are persisted locally in SQLite. Artifact files live under `.obelix/artifacts/` inside the project directory, while SQLite stores their metadata and references, so work can be inspected and resumed instead of living in a single chat transcript.

[![CI](https://github.com/codertobi77/obelix/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/codertobi77/obelix/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/codertobi77/obelix)](https://github.com/codertobi77/obelix/releases)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![Go](https://img.shields.io/badge/go-1.26%2B-00ADD8)](go.mod)

> **ΦBelix does not include or call an AI model itself.** It orchestrates external agent processes and does not sandbox them. See [Security and trust model](#security-and-trust-model).

## Why ΦBelix

Agent sessions are powerful, but they are poor units of delivery. Context drifts over a long conversation, decisions end up buried in transcripts, and an interrupted session is difficult to resume. Process knowledge usually lives in prompts and documents rather than in versioned, reusable definitions, and approval boundaries are improvised as the work unfolds.

ΦBelix makes the workflow the unit of work. A workflow is a YAML definition with ordered steps, each naming a department, a deliverable, exit criteria, and optional approval requirements. The engine resolves the definition once, stores an immutable snapshot with the run, and executes one step at a time through your external agent. The result is a process you can review before it runs, audit while it runs, and resume after it stops.

ΦBelix does not replace developers or coding agents. It provides the structure around them: bounded missions, recorded evidence, and explicit human decisions.

## How it works

```text
CLI / TUI
   │
   ▼
Workflow registry (builtin / user / project)
   │
   ▼
Orchestration engine ◀──────────────▶ SQLite
   │                                  (runs / snapshots / events)
   ▼
External coding agent (one-shot process)
   │
   ▼
Artifact on disk
   │
   ▼
Deterministic evidence
   │
   ▼
Approval gate?
   │
   ├── yes ──▶ Human decision ──┐
   └── no ──────────────────────┴──▶ Next step ──▶ Orchestration engine (repeat)
```

Pre-execution authorization for `deployment`, `publishing`, and `destructive_operations` is decided before the agent process starts; the gate shown here is the post-execution review.

1. The workflow is resolved from the builtin, user, or project library and validated before a run exists.
2. The engine builds a bounded mission from the step, the goal, and any upstream deliverables, then invokes the configured agent once.
3. The agent output is stored as an artifact and checked against the step's deterministic checks.
4. A gated step waits in `awaiting_approval` until a human approves or rejects it; a plain step stops in `pending` after its checks pass.
5. `obelix run resume` executes the next step. The persisted run state and workflow definition snapshot allow runs to be resumed across process restarts; the event log preserves their execution history.

## Features

**Declarative workflows**

- `fbelix.dev/v1` YAML definitions with validation, version selection, and composition.
- Three libraries: builtin, user (`~/.obelix/workflows/`), and project (`<project>/.obelix/workflows/`).
- Steps declare a department, deliverable, exit criteria, checks, dependencies, and upstream artifacts.
- Unknown fields, invalid ids, cycles, and unbounded resources are rejected before a run starts.

**Execution and persistence**

- One binary, no server, daemon, Docker container, or embedded model.
- Sequential execution with a bounded mission context and a hardened one-shot agent adapter.
- SQLite persistence for projects, runs, tasks, artifact metadata, evidence, approvals, and events.
- Immutable per-run definition snapshots, transactional state transitions, and crash recovery.
- Per-run file locks on Unix platforms, with interruption detection and explicit resume.

**Human control and evidence**

- Post-execution reviews for declared approvals, unchecked criteria, and configured protected categories.
- Pre-execution authorization for `deployment`, `publishing`, and `destructive_operations` — before any agent process exists.
- Deterministic `artifact_exists` and `markdown_sections` checks; structural evidence, not prose review.
- Effective gates are visible in `workflow show`, `workflow inspect`, and `workflow compose`, using the same policy package the engine enforces.

**Interfaces and inspection**

- A complete CLI with human-readable and `--json` output for automation.
- An optional Bubble Tea TUI dashboard (`obelix ui`); everything is available from the CLI.
- Project-scoped run and approval commands: foreign records are not accessible; `run resume` reports an ownership error that may reveal the foreign project ID.
- `doctor`, `status`, and `config` commands for diagnosing the local environment.

## Requirements

- **Go 1.26+** to build from source.
- A **Unix-like operating system** to execute runs. Where crash-safe file locks are unavailable (for example Windows), the engine refuses to execute rather than run without mutual exclusion.
- An **external coding-agent executable** compatible with the generic adapter. No model API key is read by ΦBelix itself.
- Optional: a [gstack](https://github.com/garrytan/gstack) installation for skill discovery. gstack is read-only and discovered dynamically.

No server, background daemon, Docker container, or database service is required.

## Install

ΦBelix is distributed as source. Prebuilt binaries and package-manager packages are not published, so build it locally:

```sh
git clone https://github.com/codertobi77/obelix.git
cd obelix
make build
./bin/obelix version
```

`make build` writes `bin/obelix` and stamps the version, commit, and build date. Alternatively:

```sh
go build -o bin/obelix ./cmd/obelix
```

If Go is not installed, the repository includes a user-local bootstrap that requires no `sudo`:

```sh
sh scripts/install-go.sh
export PATH="$HOME/.local/go/bin:$PATH"
```

Add `bin/` to your `PATH`, or invoke the binary by its full path.

## Quick start

```sh
cd /path/to/your/project
obelix init
```

`obelix init` creates the local workspace and database, registers the project, and writes a project configuration file at `.obelix/config.yaml`.

Configure an agent before starting a run. Edit `~/.obelix/config.yaml`:

```yaml
agent:
  provider: generic
  executable: /path/to/your-coding-agent
  arguments: []
  timeout: 1800
```

The generic adapter writes the instruction to the agent's standard input. If your agent expects the prompt as an argument, include `{instruction}` in `arguments`:

```yaml
agent:
  provider: generic
  executable: /path/to/your-coding-agent
  arguments: ["--prompt", "{instruction}"]
```

Then start the built-in workflow:

```sh
# Start the first step. Omit --no-skill when gstack is installed.
obelix run start discovery --goal "Validate the onboarding idea" --no-skill

# Inspect and decide the pending human validation.
obelix approvals list
obelix approvals show <approval-id>
obelix approvals approve <approval-id> --by "Your Name"

# Execute the next step, then inspect the whole run.
obelix run resume <run-id>
obelix run show <run-id>
```

Each `run start` or `run resume` executes exactly one step. Multi-step runs advance with one command per step, plus an approval decision where a gate applies. `--no-skill` runs on the department role alone; when gstack is available, omit it so ΦBelix can use the workflow's suggested skill.

## Declare a workflow

Definitions live in three libraries:

| Library | Location |
|---|---|
| Builtin | Embedded in the binary (`discovery-to-architecture`) |
| User | `~/.obelix/workflows/` |
| Project | `<project>/.obelix/workflows/` |

A minimal two-step workflow:

```yaml
apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: onboarding-review
  name: Onboarding Review
  version: 1.0.0
spec:
  inputs:
    - name: goal
      type: string
      required: true
  steps:
    - id: brief
      name: Product brief
      department: product
      deliverable:
        kind: brief
        format: markdown
      approval:
        required: true
      exitCriteria:
        - problem statement captured
      checks:
        - type: markdown_sections
          criterion: problem statement captured
          required:
            - Problem
            - Goals
    - id: architecture
      name: Architecture note
      department: engineering
      dependsOn: [brief]
      upstream: [brief]
      deliverable:
        kind: architecture
        format: markdown
      exitCriteria:
        - architecture documented
      checks:
        - type: artifact_exists
          criterion: architecture documented
```

Save it as `.obelix/workflows/onboarding-review.yaml` in your project (or under `~/.obelix/workflows/` to make it available to every project; adjust the path below accordingly). Validate it, review the exact YAML, then run it:

```sh
obelix workflow validate .obelix/workflows/onboarding-review.yaml
obelix workflow show onboarding-review --raw
obelix run start --workflow onboarding-review --trust-workflow --goal "Review onboarding"
```

`brief` opens a declared post-execution review. `architecture` is also in the default protected categories, so the engine adds a post-execution gate even though the step does not declare one. `dependsOn` orders the steps, and `upstream` passes the earlier artifact to the later mission as hash-verified reference data.

Workflows can also be assembled with `spec.compose` and optional namespaces. See [Declarative workflows](docs/workflows.md) for the full schema, composition, resource limits, and check semantics.

## Approvals and autonomy

A step is gated when it declares `approval.required: true`, when an exit criterion has no deterministic check, or when its id or explicit `approval.category` names a category in `execution.require_approval_for`:

```yaml
execution:
  require_approval_for:
    - architecture
    - scope_changes
    - deployment
    - publishing
    - destructive_operations
```

Two kinds of gate exist:

- **Post-execution review** — the agent produces the deliverable, checks run, then a human validates the evidence.
- **Pre-execution authorization** — `deployment`, `publishing`, and `destructive_operations` are authorized before the agent runs. While the approval is pending, no task exists and no agent process is launched.

A pre-approval covers only its own category. A step such as `deployment-architecture` still requires the `architecture` review after execution, so the run cannot complete until both decisions are recorded. Fixed action categories cannot be disabled by a workflow definition.

Inspection shows the gates the engine will enforce:

```sh
obelix workflow show onboarding-review
obelix workflow inspect onboarding-review --json
obelix workflow compose discovery-to-architecture --json
```

The workflow definition is persisted in the run snapshot, but `execution.require_approval_for` is read from the active configuration when a gate is evaluated. Changing that setting while a run is unfinished can change which reviews the run requires when it resumes. This behaviour is pre-existing and is not new in v0.5.1.

## Configuration

Configuration is layered by increasing precedence:

1. built-in defaults;
2. global file, `~/.obelix/config.yaml` (or `--config <path>`);
3. project file, the nearest `.obelix/config.yaml` walking up from the working directory.

An external `--config <path>` replaces layer 2. A `--config` file that
lives under the project tree is the *project* layer (layer 3), whatever
its name; the default global file stays loaded underneath it, and no
file is applied twice. A project file discovered or selected this way
can never grant the two global-only trusts described below.

The same trusted-layer rule covers the fields that select where ΦBelix
keeps its authority: `storage.path`/`storage.driver` (the evidence
database), `workspace.path`, the `gstack` block (the skill library is
never auto-discovered inside the audited repository), and the minimum
set of `execution.require_approval_for` (a project may add approval
categories, never remove the trusted ones). Set those in the global
user configuration; a project file declaring them has no effect on
them. Note that a database carrying triggers or views beyond ΦBelix's
own schema is refused as an evidence store (a user-created view must be
dropped before ΦBelix can use the database again), while a database
preloaded with forged rows but no extra schema object is not detected:
protecting the store from someone who can already write to your home
directory is outside the repository boundary. Finding severities are
fail-closed: only `info` and `warning` are non-blocking; any other
severity blocks delivery.

Files are decoded with known-field checking, so a typo fails with the file and line. `obelix config` prints the effective configuration with secrets masked.

### External agent

```yaml
agent:
  provider: generic
  executable: /path/to/your-coding-agent
  arguments: []
  timeout: 1800
```

The generic adapter resolves the executable through `PATH` (never a shell), passes the instruction on stdin or as the final argument when `{instruction}` is present, caps output, applies the timeout, and gives the child process only an allowlisted environment.

### gstack skills

Skill discovery checks, in order: `gstack.path` in configuration, `$GSTACK_HOME`, then common local defaults. ΦBelix reads `SKILL.md` files and never modifies the installation.

```yaml
gstack:
  enabled: true
  path: ""
  auto_discover: true
```

Run `obelix skills` to see what was discovered.

## Security and trust model

ΦBelix is local-first and treats workflow files, agent output, and repository content as untrusted data. It is **not** a sandbox and **not** a multi-tenant security boundary.

- **External agents are not sandboxed.** The agent is a separate process with its own permissions and network access. ΦBelix bounds its input, output, environment, and runtime; it does not contain the process.
- **Project isolation is application-level.** Run and approval commands resolve records inside the active project, and foreign records are not accessible. `run resume` retains an ownership error that may reveal the foreign project ID. Anyone who can read the SQLite database file can read every project in it.
- **Workflow text is untrusted.** User and project definitions require `--trust-workflow` because their content reaches the agent as reference data. A trusted definition can still misclassify an action; review definitions before running them.
- **Evidence is structural.** Checks confirm that an artifact exists and that required Markdown headings are present. They do not judge whether the prose is correct.
- **Approval policy follows the active configuration.** A mid-run edit to `execution.require_approval_for` can change which reviews are required on resume, as described above.

See [Declarative workflows](docs/workflows.md#what-this-does-and-does-not-guarantee) for the precise guarantees and their limits.

## Command overview

| Command | Purpose |
|---|---|
| `obelix init` | Initialize the workspace and register the current project |
| `obelix status` | Show system and active-project status |
| `obelix doctor` | Diagnose configuration, storage, skills, and agent availability |
| `obelix config` | Show the effective configuration and its sources |
| `obelix skills` | Discover skills from gstack |
| `obelix team` | Show the six departments and their suggested skills |
| `obelix workflow list` | List definitions from builtin, user, and project sources |
| `obelix workflow show <ref>` | Show a resolved workflow, its steps, and its effective gates |
| `obelix workflow inspect <ref>` | Show origin, validity, resolved steps, and gates |
| `obelix workflow validate <path>` | Validate a definition file without running it |
| `obelix workflow compose <ref>` | Resolve a composed workflow into executable steps |
| `obelix run start` | Start a run and execute its first step |
| `obelix run resume <run-id>` | Execute the next step or recover an interrupted run |
| `obelix run show <run-id>` | Show state, tasks, artifacts, approvals, and evidence |
| `obelix run list` / `obelix run cancel <run-id>` | List or cancel runs of the active project |
| `obelix approvals list` / `show <id>` | Inspect approvals and their evidence |
| `obelix changes list` / `show <id>` | Inspect the change sets captured in the development workspace |
| `obelix changes verify <id>` / `export <id> --dir <dir>` | Re-verify or explicitly export a change set |
| `obelix verify list` / `show <id>` / `checkers` | Inspect verification campaigns and the closed checker registry |
| `obelix artifact list` / `show <id>` | Inspect artifacts with their format, provenance, and recorded integrity |
| `obelix artifact verify` / `export --to <dir>` | Re-hash artifacts or export them with a manifest |
| `obelix approvals approve\|reject <id>` | Record a human decision; rejection becomes revision feedback |
| `obelix ui` | Open the optional terminal dashboard |
| `obelix version` | Print the version, commit, and build date |

Most commands that produce structured data accept `--json`. Use `obelix <command> --help` for the exact flags.

## Project status

**v0.6.5 — Configuration Provenance & Execution Trust Boundary** is the
current candidate on this branch (v0.6.4 remains the previous candidate). v0.6.0 added the provider-agnostic agent runtime,
v0.6.1 the isolated development workspace and change tracking, v0.6.2 the
controlled verification runtime, v0.6.3 multi-format artifacts plus the
executable nine-step `idea-to-delivery` lifecycle, and v0.6.4 makes the
announced guarantees real: change-set-bound evidence, strict check
statuses, real cancellation, atomic verified exports, trusted project
commands and fail-closed delivery (schema v10). An independent re-audit
then showed a project's own config could still grant itself that trust
and impose an agent executable; v0.6.5 makes trust provenance come
exclusively from the global configuration, for verification commands
and for agents alike. There is no schema change in v0.6.5.

The built-in `idea-to-delivery@1.0.0` workflow covers Discovery →
Specification → Design → Architecture → Development → Quality Assurance →
Security Review → Delivery → Retrospective. Development runs in an isolated
Git worktree or a bounded copy; QA and Security inspect the captured change
set and run configured build/test checks before reporting; Delivery writes a
deterministic release manifest and notes behind a human approval and never
deploys automatically; the retrospective is generated from the run's real
records. The four-step `discovery-to-architecture` built-in remains the
default and is unchanged.

Known limitations, current as of v0.6.5:

- The workspace and agent are **not** a security sandbox: the agent keeps the
  operating-system permissions of the ΦBelix process.
- Verification is structural and command-based, not a semantic review of the
  prose or the design. Only declared, closed checks run.
- No parallel or multi-agent execution; steps remain strictly sequential.
- No automatic deployment, publishing, or workflow marketplace.
- Delivery writes a release manifest; it does not build or ship a release.
- Execution requires a Unix-like OS; run locking is unavailable elsewhere.
- Ctrl-C/SIGTERM cancel the running agent process group on Unix. A
  descendant that creates its own session escapes that guarantee, and
  non-Unix platforms only kill the direct child.
- Verification commands and agents are trusted code execution: what a
  project config declares runs only when the *global* config trusts it
  (`verification.trust_project_commands` for checks,
  `agent.trust_project_agents` for agent executables). Both flags are
  **global-only**: they are read exclusively from the user/global layer
  and are default-off. A repository file can never grant itself either
  trust, whatever its name or location: a config under the project tree
  keeps project provenance when discovered, when selected explicitly
  with `--config`, through `..`, a subdirectory, a copy, a symlink
  (including a symlink selected from outside the repository) or a hard
  link. Naming a project file with `--config` selects the project
  layer and keeps the default global layer loaded; selecting an
  external file replaces the global layer, as before. Approved code
  keeps the permissions of the ΦBelix process; there is no sandbox.

No roadmap or future release dates are published in this repository. Planned or experimental work is not part of the released surface until it appears in a release.

## Documentation

| Document | Contents |
|---|---|
| [Architecture](docs/architecture.md) | Module map, startup flow, persistence, engine, and security model |
| [Declarative workflows](docs/workflows.md) | YAML schema, composition, approvals, gates, and guarantees |
| [Development guide](docs/development.md) | Setup, build and test commands, layout conventions, migrations |
| [Architecture decision records](docs/decisions/) | The reasoning behind major design choices |
| [Changelog](CHANGELOG.md) | Release history and compatibility notes |

## Contributing

Contributions are welcome through GitHub issues and pull requests. There is no formal `CONTRIBUTING.md` yet; the [development guide](docs/development.md) documents the conventions this repository follows.

Requirements and checks before submitting a change:

```sh
make build   # compile bin/obelix
make test    # go test ./...
make lint    # go vet ./... and a gofmt check
make fmt     # gofmt -w .
```

The full pre-push check is:

```sh
gofmt -l .
go vet ./...
go test -count=1 ./...
```

Tests use the standard library only and do not require network access, a real gstack installation, or a real agent. Keep changes consistent with the modular monolith layout: business code lives under `internal/`, `cmd/obelix` stays minimal, and schema changes add a new migration rather than editing an applied one.

## License

ΦBelix is licensed under the [Apache License 2.0](LICENSE).

Built with [Go](https://go.dev), [Cobra](https://github.com/spf13/cobra), [Bubble Tea](https://github.com/charmbracelet/bubbletea), [Lip Gloss](https://github.com/charmbracelet/lipgloss), and [modernc.org/sqlite](https://gitlab.com/cznic/sqlite). Skill discovery integrates with [gstack](https://github.com/garrytan/gstack) as an optional, read-only external dependency.
