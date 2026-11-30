# ΦBelix

`golang` `go` `cli` `tui` `ai-agents` `agent-orchestration` `gstack` `saas-builder` `developer-tools` `open-source` `automation` `software-engineering`

**Your AI-powered SaaS development agency. From idea to production, right from your terminal.**

ΦBelix is a terminal-driven agency for building SaaS products. It organizes the work
like a real software agency would, drives external coding agents as managed
processes, and keeps a traceable memory of everything that happens. Its v0.4
orchestration engine runs the first real chain — Discovery → Specification →
Design → Architecture — where each department builds on the validated
deliverables of the previous ones, from a terminal command to human-validated
design and architecture; the scope section at the bottom states exactly what is
operational today.

ΦBelix is **not** a wrapper around a coding agent. It is the organization layer on top:

- six specialized departments (Executive, Product, Design, Engineering, Quality & Security, Operations),
- an orchestration engine executing the Discovery → Specification → Design →
  Architecture path: bounded mission context, reference deliverables from earlier
  steps, external agent, artifacts, deterministic evidence checks, four human approvals,
- an explicit product lifecycle — discovery, specification, design, architecture,
  development, quality assurance, security review, delivery, retrospective — modeled
  as a state machine with approval and evidence gates,
- dynamic discovery of gstack skills: real SKILL.md metadata, never a hardcoded catalog,
- a provider-agnostic agent abstraction, driving external executables as bounded one-shot processes,
- a centralized, SQLite-backed operational memory with versioned migrations, transactions
  and an append-only event log,
- artifact recording: files live inside the project, the database keeps path, SHA-256 and size,
- a CLI-first experience with an optional TUI dashboard.

## What it solves

Coding agents are powerful but unorganized: they forget context, blur responsibilities,
declare victory without evidence, and take irreversible actions without asking.
ΦBelix adds the missing agency layer:

| Without ΦBelix | With ΦBelix |
|---|---|
| One giant chat with an agent | Work split across departments and steps |
| Context lost between sessions | Projects, events and artifacts in SQLite |
| "Done" is whatever the agent says | Steps advance only with recorded evidence |
| Risky actions run directly | Protected categories require human approval |
| Skills scattered in ad-hoc files | Skills discovered dynamically from gstack |

## Architecture overview

```
┌──────────────────────────  terminal  ──────────────────────────┐
│   CLI (Cobra)                         TUI (Bubble Tea, opt.)   │
└──────────────────────────────┬────────────────────────────────-┘
                               │
                    ┌──────────▼──────────┐
                    │     internal/app    │  composition root
                    └──────────┬──────────┘
          ┌────────────────────▼─────────────────────┐
          │        internal/orchestration            │  run engine
          │  context · agent · evidence · recovery   │
          └───────┬──────────┬──────────┬────────────┘
                  ▼          ▼          ▼
        ┌─────────────┐ ┌──────────┐ ┌───────────┐
        │  workflow   │ │ approval │ │ artifact  │
        │  (FSM)      │ │ service  │ │ service   │
        └──────┬──────┘ └────┬─────┘ └─────┬─────┘
               └─────────────┼─────────────┘
                             ▼
                  internal/storage  (SQLite, migrations, entities)
                             ▲
       ┌─────────────────────┴─────────────────────┐
       ▼                                           ▼
  internal/gstack                            internal/agent
  dynamic skill discovery                    provider-agnostic adapters
  (SKILL.md parsing)                         (external processes only)
```

Key principles:

- **No AI models inside ΦBelix.** Agents run as external processes.
- **gstack is a dependency, not a fork.** Its files are read, never modified.
- **Local-first.** No server, no Docker, no daemon required.
- **Explicit autonomy.** Ordinary analysis runs alone; strategy and destructive
  actions require a human decision, always traceable.
- **Claims are not proof.** A step advances only when deterministic checks
  pass and the required human approvals are recorded — atomically.

## Requirements

- Go **1.26+** (or newer) to build from source — see below for a no-sudo install.
- Optional: a gstack installation for skill discovery
  (auto-discovered at `~/.claude/skills/gstack`, `$GSTACK_HOME`, or set `gstack.path`).
- Optional: any coding agent executable you want to drive (e.g. Claude Code, Kilo,
  or any CLI). Nothing is hardwired: ΦBelix talks to executables, one request at a time.

## Install and build

```sh
# one-time toolchain bootstrap (installs to ~/.local/go, no sudo needed)
sh scripts/install-go.sh

# build
make build          # produces bin/obelix

# or manually
go build -o bin/obelix ./cmd/obelix
```

## Initialize a workspace

```sh
cd path/to/your-saas-project
obelix init
```

`init` creates:

- the global workspace `~/.obelix/` (configuration + `data/obelix.db`),
- `.obelix/config.yaml` inside the current directory (project overrides),
- the project registration and the SQLite schema,
- a first event in the log.

Re-running `init` is safe: existing files are never overwritten (it reports
`created` for new paths and `using` for existing ones). Running `init` inside
your home directory itself is refused: the global workspace is not a project.

## First commands

| Command | What it does |
|---|---|
| `obelix` | Welcome screen and command list |
| `obelix version [--json]` | Version, commit, build date |
| `obelix init` | Initialize the workspace and register the project |
| `obelix doctor [--json]` | Diagnose environment: go, workspace, database, project, gstack, agent |
| `obelix status [--json]` | Live state of the system and the active project |
| `obelix config [--json]` | Show the effective configuration (secrets masked) and its sources |
| `obelix skills [--json]` | Discover gstack skills (name, version, path) |
| `obelix team [--json]` | Show the six departments and their skills |
| `obelix workflows [--json]` | Show the lifecycle workflow and its gates |
| `obelix run start discovery [--goal "..."] [--json]` | Start a run and execute the Discovery step |
| `obelix run list [--json]` | List the runs of the active project |
| `obelix run show <run-id> [--json]` | Inspect a run: tasks, evidence, artifacts, approvals |
| `obelix run resume <run-id> [--json]` | Execute the next step, or recover an interrupted run |
| `obelix run cancel <run-id>` | Cancel a run that is not executing |
| `obelix approvals list|show <id>|approve|reject [--json]` | Review and decide human validations |
| `obelix ui` | Optional TUI dashboard (`q` to quit) |

Commands producing structured data accept `--json`.

## Run your first mission

```sh
cd path/to/your-saas-project
obelix init

# start the workflow: ΦBelix resolves the department, the skill and your
# agent, builds a bounded mission, runs it, records the artifact and
# verifies the exit criteria
obelix run start discovery --goal "validate the opportunity"

# the brief now waits for a human decision
obelix approvals list
obelix approvals show <approval-id>     # criteria, checks, evidence
obelix approvals approve <approval-id> --by me

# the run advanced to Specification; execute it the same way
obelix run resume <run-id>
obelix approvals approve <approval-id> --by me

# Design, then Architecture — each mission carries the validated
# deliverables of the earlier steps as reference data
obelix run resume <run-id>
obelix approvals approve <approval-id> --by me
obelix run resume <run-id>
obelix approvals approve <approval-id> --by me

# inspect everything, at any time, even after closing the terminal
obelix run show <run-id>
```

What the engine guarantees:

- the agent receives a **bounded, deterministic mission** (project, goal,
  step, department role, skill instructions, expected deliverable, exit
  criteria, revision feedback) — never a database dump;
- later departments receive the **validated deliverables of earlier steps**
  as fenced reference data (kind, relative path, SHA-256, content within
  explicit budgets) — data, not instructions; a missing, unreadable or
  hash-mismatched reference fails the step before any agent runs;
- the agent's output is stored verbatim as an artifact and **verified**:
  stating "done" proves nothing, and echoing the requirements proves nothing
  either — required section headers must appear as real headings;
- a step only advances when its deterministic checks pass **and** its human
  approvals are recorded — in one transaction, idempotent;
- if the terminal closes or the process dies mid-step, the run is detected
  as interrupted (per-run lock + owner token) and `obelix run resume`
  recovers it explicitly;
- a rejected approval records revision feedback that the next attempt
  receives in its context;
- if the suggested gstack skill is missing, the run fails fast with a hint —
  pass `--no-skill` to run on the department role alone (the choice is
  recorded in the run and visible in `run show`).

## Configure gstack

ΦBelix discovers gstack automatically in the common locations and never assumes a
single install path. Precedence:

1. `gstack.path` in the configuration,
2. `$GSTACK_HOME`,
3. well-known defaults (`~/.claude/skills/gstack`, `~/.config/gstack`, `./gstack`, `~/gstack`).

```yaml
# ~/.obelix/config.yaml
gstack:
  enabled: true
  path: ""            # e.g. /home/me/.claude/skills/gstack
  auto_discover: true
```

Skills are discovered dynamically by scanning for `SKILL.md` files: names,
descriptions and versions come from the real installation, never from a hardcoded
list. Unreadable skill files are reported as issues, not silently skipped.

## Configure an external agent

v0.3 ships one provider: `generic`. It launches any executable once per request,
passes the instruction on **stdin** (or as an argument when the argument list
contains `{instruction}`), captures stdout/stderr with bounded buffers, applies a
timeout, and inherits only an allowlisted environment.

```yaml
agent:
  provider: generic
  executable: claude        # any coding agent CLI
  arguments: ["--print"]    # fixed arguments; "{instruction}" receives the prompt
  timeout: 1800             # seconds
```

The agent is detected with `obelix doctor` / `obelix init` and registered in the
database for traceability. Skills are instructions for a compatible agent; ΦBelix
selects a skill and hands its instructions to the agent — it does not execute
skill files itself.

## What works today, what comes next

**Available in v0.4** (nothing here is simulated):

- modular Go architecture, compiling binary, full CLI,
- workspace + project initialization, idempotent,
- `version`, `init`, `doctor`, `status`, `config`, `skills`, `team`, `workflows`, `ui`,
- layered YAML configuration with validation and clear errors,
- SQLite persistence with versioned migrations (projects, workflows, runs, tasks,
  agents, approvals, artifacts, evidence, events) and transactional state changes,
- **the orchestration engine**: `run start discovery` → mission context → external
  agent → artifact → deterministic evidence → human approval, repeated through
  Specification, Design and Architecture, ending the run as `completed`,
- **context continuity**: Design receives the brief and the specification,
  Architecture receives the brief, the specification and the design direction —
  as hash-verified, budget-bounded reference data fenced off from instructions,
- **approval CLI**: list, inspect (criteria, checks, evidence), approve, reject
  with revision feedback applied on the next attempt,
- **crash-safe recovery**: per-run lock plus owner token, interrupted-run
  reconciliation, explicit resume; a global execution lock keeps agent runs
  sequential machine-wide,
- dynamic gstack discovery, SKILL.md metadata and instruction loading,
- provider-agnostic agent abstraction with a hardened generic adapter,
- the six departments and the full lifecycle definition (nine steps with gates,
  checks and upstream deliverables),
- the optional TUI dashboard.

**Not yet implemented (do not expect it):**

- workflow steps beyond Architecture (development → retrospective are modeled in
  the lifecycle but the engine executes the four-step slice only),
- code generation of any kind — ΦBelix stops at validated design and
  architecture documents,
- check kinds beyond `artifact_exists` — a check already requires the
  deliverable and specific sections; richer validators (structure, links,
  lint-like gates) arrive with later steps,
- parallel or multi-agent execution (`execution.max_parallel_tasks > 1` is
  refused with an explicit error),
- automatic deployment, publishing or destructive operations (always gated by
  human approvals),
- visual prototypes, HTML/CSS generation or Figma integration (the design
  deliverable is textual),
- graceful in-process shutdown on Ctrl-C during a step (the crash-safe
  recovery covers it),
- Windows support for run execution locks (unix only; the engine refuses to
  run unguarded),
- richer agent adapters beyond the generic one-shot protocol.

## Development

```sh
make build   # compile
make test    # run all tests
make lint    # go vet + gofmt check
make fmt     # format
```

See [docs/architecture.md](docs/architecture.md) and [docs/development.md](docs/development.md).
Architectural decisions are recorded as ADRs in [docs/decisions/](docs/decisions/),
and released changes in [CHANGELOG.md](CHANGELOG.md).

## License

[Apache-2.0](LICENSE)
