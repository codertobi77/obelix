# ΦBelix

**A local-first orchestration layer for AI coding agents.**

ΦBelix turns a coding-agent CLI into a traceable delivery workflow. It organizes work into specialized departments, hands each agent a bounded mission, verifies the resulting artifacts, and records the evidence and human approvals in SQLite.

Workflows can follow the built-in Discovery → Specification → Design → Architecture path or be declared in YAML and composed from reusable blocks.

> ΦBelix orchestrates external agents; it does not run an AI model itself. It currently stops at validated design and architecture documents—it does not generate or deploy application code.

## Features

- **Declarative workflows** — validate, compose, version, and run `fbelix.dev/v1` YAML definitions.
- **Department-based missions** — bounded context, explicit deliverables, exit criteria, and revision feedback.
- **Evidence-backed progress** — steps advance only after deterministic checks and required approvals pass.
- **Protected action gates** — deployment, publishing, and destructive-operation categories are approved before execution.
- **Context continuity** — earlier deliverables are passed as hash-verified reference data, not instructions.
- **Persistent operational memory** — projects, runs, tasks, artifacts, evidence, approvals, and events in SQLite.
- **Recoverable execution** — per-run locks, interruption detection, and explicit resume.
- **External-agent abstraction** — a hardened, one-shot adapter for compatible coding-agent CLIs.
- **CLI and optional TUI** — structured JSON output for automation and a terminal dashboard for inspection.

## How it works

Each run executes one step at a time:

```text
Workflow definition
       ↓
Bounded mission context
       ↓
External coding agent
       ↓
Recorded artifact + deterministic evidence
       ↓
Human approval, when required
       ↓
Next step
```

A declared workflow compiles to the same definition model as the built-in lifecycle. Definitions are data: they cannot execute commands, change engine policy, run steps in parallel, or remove an approval imposed by the engine.

Every run stores an immutable snapshot of its resolved definition. Editing a workflow file does not change a run that is already in progress.

## Requirements

- Go **1.26+** when building from source.
- An external coding-agent executable compatible with the generic adapter.
- Optional: a [gstack](https://github.com/garrytan/gstack) installation for skill discovery.

No model API key, server, Docker container, or background daemon is required.

## Build and install

```sh
# Bootstrap Go into ~/.local/go if needed (no sudo required).
sh scripts/install-go.sh

# Build the CLI.
make build

# The binary is written to bin/obelix.
./bin/obelix version
```

Alternatively, build directly with Go:

```sh
go build -o bin/obelix ./cmd/obelix
```

Add `bin/` to your `PATH`, or invoke the binary using its full path.

## Quick start

```sh
cd /path/to/your/project
obelix init

# Run the first step of the built-in workflow.
obelix run start discovery --goal "Validate the market opportunity"

# Review the evidence and approve the deliverable.
obelix approvals list
obelix approvals show <approval-id>
obelix approvals approve <approval-id> --by <your-name>

# Execute the next step.
obelix run resume <run-id>

# Inspect the complete run at any point.
obelix run show <run-id>
```

Each `run start` or `run resume` command executes exactly one step. Multi-step runs therefore require one command per remaining step, plus human approval where a gate applies.

## Declare a workflow

Place workflow definitions in one of three libraries:

| Library | Location |
|---|---|
| Built-in | Embedded in the binary |
| User | `~/.obelix/workflows/` |
| Project | `<project>/.obelix/workflows/` |

A minimal definition:

```yaml
apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: quick-review
  name: Quick Review
  version: 1.0.0
spec:
  inputs:
    - name: goal
      type: string
      required: true
  steps:
    - id: review
      name: Review
      department: product
      skill:
        name: spec
        required: false
      deliverable:
        kind: brief
        format: markdown
      approval:
        required: true
      exitCriteria:
        - opportunity brief captured
      checks:
        - type: markdown_sections
          criterion: opportunity brief captured
          required:
            - Opportunity brief
```

Validate and run it:

```sh
obelix workflow validate ./quick-review.yaml
obelix workflow list

# Review the definition before trusting its agent-facing content.
obelix workflow show quick-review --raw
obelix run start --workflow quick-review --trust-workflow --goal "Review onboarding"
```

Workflows may also compose other definitions using `spec.compose`, with optional namespaces for reusable blocks.

### Trust and safety boundaries

User and project definitions require `--trust-workflow` because their text reaches the external agent as reference data. This applies even when a built-in workflow composes a user or project definition.

The flag records an operator acknowledgement; it is **not** a sandbox:

- Declared action categories are metadata. A trusted definition can mislabel a step, so review definitions before running them.
- Evidence checks are structural, not semantic. They verify artifacts and required headings, not the correctness of the prose.
- The agent itself is a separate process with its own permissions. Agent containment is outside ΦBelix's definition-validation boundary.

See [Declarative workflows](docs/workflows.md) for the complete schema, limits, approval semantics, and guarantees.

## Configuration

### External agent

The `generic` provider launches an executable once per request. It sends the instruction on standard input—or as an argument when `{instruction}` appears in the argument list—captures bounded output, applies a timeout, and inherits only an allowlisted environment.

```yaml
agent:
  provider: generic
  executable: claude
  arguments: ["--print"]
  timeout: 1800
```

Any compatible coding-agent CLI can be used. ΦBelix selects skills and supplies their instructions; it does not execute skill files itself.

### gstack skills

Skill discovery checks locations in this order:

1. `gstack.path` in configuration;
2. `$GSTACK_HOME`;
3. common local defaults, including `~/.claude/skills/gstack` and `~/.config/gstack`.

```yaml
gstack:
  enabled: true
  path: ""
  auto_discover: true
```

Skills are discovered from their actual `SKILL.md` files. Unreadable skill files are reported rather than silently ignored.

## Command overview

| Command | Purpose |
|---|---|
| `obelix init` | Initialize the workspace and register the current project |
| `obelix doctor` | Diagnose configuration, storage, skills, and agent availability |
| `obelix status` | Show system and active-project status |
| `obelix config` | Show effective configuration and its sources |
| `obelix skills` / `obelix team` | Inspect skills and departments |
| `obelix workflow list` | List available workflow definitions |
| `obelix workflow show <ref>` | Inspect a resolved workflow |
| `obelix workflow inspect <ref>` | Show origin, validity, and resolved steps |
| `obelix workflow validate <path>` | Validate schema, composition, and upstream references |
| `obelix workflow compose <ref>` | Resolve a composed workflow |
| `obelix run start` | Start a run and execute its first step |
| `obelix run resume <run-id>` | Execute the next step or recover an interrupted run |
| `obelix run list` / `obelix run show <run-id>` | Inspect runs |
| `obelix approvals list` / `show <id>` | Inspect pending approvals and evidence |
| `obelix approvals approve\|reject <id>` | Record a human decision |
| `obelix ui` | Open the optional terminal dashboard |

Commands that produce structured data generally accept `--json`. Use `obelix <command> --help` for command-specific flags.

## Current scope

**Implemented**

- Declarative workflow loading, validation, composition, version selection, and execution.
- The built-in Discovery → Specification → Design → Architecture workflow.
- Deterministic `artifact_exists` and `markdown_sections` checks.
- Human approvals, pre-execution action gates, evidence, and revision feedback.
- SQLite persistence, transactional state transitions, and an append-only event log.
- Crash recovery, dynamic skill discovery, external-agent execution, and the optional TUI.

**Not implemented**

- Automatic code generation, deployment, or publishing.
- Arbitrary scripts, command hooks, or workflow marketplaces.
- Parallel or multi-agent execution.
- Semantic verification, visual prototypes, or design-tool integrations.
- Run execution locks on Windows.
- Graceful in-process Ctrl-C shutdown during a step; interruption recovery is supported instead.

The full nine-step lifecycle is modeled, but the default run executes its first four steps. Custom workflows can define other sequences within the documented limits.

## Development

```sh
make build   # Compile bin/obelix
make test    # Run all tests
make lint    # Run go vet and check formatting
make fmt     # Format Go sources
```

Before contributing, run:

```sh
gofmt -l .
go vet ./...
go test -count=1 ./...
```

## Useful Links

| Resource | Description |
|---|---|
| [Architecture](docs/architecture.md) | Module boundaries, startup flow, persistence, and runtime guarantees |
| [Declarative workflows](docs/workflows.md) | Workflow schema, composition, approvals, safety boundaries, and limits |
| [Development guide](docs/development.md) | Setup, build commands, testing conventions, and migrations |
| [Architecture decision records](docs/decisions/) | Design decisions and their trade-offs |
| [Changelog](CHANGELOG.md) | Release history and compatibility notes |
| [License](LICENSE) | Apache License 2.0 |

## License

ΦBelix is licensed under the [Apache License 2.0](LICENSE).
