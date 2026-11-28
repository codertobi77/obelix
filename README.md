# ΦBelix

`golang` `go` `cli` `tui` `ai-agents` `agent-orchestration` `gstack` `saas-builder` `developer-tools` `open-source` `automation` `software-engineering`

**Your AI-powered SaaS development agency. From idea to production, right from your terminal.**

ΦBelix is a terminal-driven agency for building SaaS products. It organizes the work
like a real software agency would, drives external coding agents as managed processes,
and keeps a traceable memory of everything that happens. Its goal — taking a project
from the first idea to production through an explicit workflow, with human validation
at the strategic moments — rests on the foundation shipped in v0.1; the scope section
at the bottom states exactly what is operational today.

ΦBelix is **not** a wrapper around a coding agent. It is the organization layer on top:

- six specialized departments (Executive, Product, Design, Engineering, Quality & Security, Operations),
- an explicit product lifecycle — discovery, specification, design, architecture,
  development, quality assurance, security review, delivery, retrospective — as a
  state machine with approval and evidence gates,
- dynamic discovery of gstack skills: real SKILL.md metadata, never a hardcoded catalog,
- a provider-agnostic agent abstraction, driving external executables as bounded one-shot processes,
- a centralized, SQLite-backed operational memory with versioned migrations and an append-only event log,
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
       ┌───────────┬───────────┼───────────┬───────────────┐
       ▼           ▼           ▼           ▼               ▼
  workflow     approval     project    artifact        doctor
  (FSM)        (gates)      service    service         checks
       │           │           │           │
       └───────────┴─────┬─────┴───────────┘
                         ▼
                  internal/storage  (SQLite, migrations, entities)
                         ▲
       ┌─────────────────┴─────────────────┐
       ▼                                   ▼
  internal/gstack                    internal/agent
  dynamic skill discovery            provider-agnostic adapters
  (SKILL.md parsing)                 (external processes only)
```

Key principles:

- **No AI models inside ΦBelix.** Agents run as external processes.
- **gstack is a dependency, not a fork.** Its files are read, never modified.
- **Local-first.** No server, no Docker, no daemon required.
- **Explicit autonomy.** Ordinary analysis runs alone; strategy and destructive
  actions require a human decision, always traceable.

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
| `obelix ui` | Optional TUI dashboard (`q` to quit) |

Commands producing structured data accept `--json`.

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

v0.1 ships one provider: `generic`. It launches any executable once per request,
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

**Available in v0.1** (nothing here is simulated):

- modular Go architecture, compiling binary, full CLI,
- workspace + project initialization, idempotent,
- `version`, `init`, `doctor`, `status`, `config`, `skills`, `team`, `workflows`, `ui`,
- layered YAML configuration with validation and clear errors,
- SQLite persistence with versioned migrations (projects, workflows, runs, tasks,
  agents, approvals, artifacts, events),
- dynamic gstack discovery and SKILL.md metadata parsing,
- provider-agnostic agent abstraction with a hardened generic adapter,
- the six departments, the workflow state machine (definitions, transitions,
  approval and evidence gates — engine only, nothing executes it yet),
- the approval service (request/decide with a full event trail) and artifact
  recording (service and storage) — both unit-tested, neither has a CLI or TUI
  surface yet,
- the optional TUI dashboard.

**Not yet implemented (do not expect it):**

- running a workflow end-to-end (the engine has structures and transitions;
  orchestration of agent runs per step arrives in v0.2),
- executing skills through an agent (selection and transmission are designed,
  execution lands with the v0.2 orchestration loop),
- real exit-criteria verification (evidence recording exists; verification gates arrive later),
- CLI and TUI surfaces for workflow runs, approvals and artifacts: the services
  are implemented and unit-tested, but no command drives them yet,
- interactive approvals inside the TUI,
- additional agent providers beyond `generic`.

## Development

```sh
make build   # compile
make test    # run all tests
make lint    # go vet + gofmt check
make fmt     # format
```

See [docs/architecture.md](docs/architecture.md) and [docs/development.md](docs/development.md).
Architectural decisions are recorded as ADRs in [docs/decisions/](docs/decisions/).

## License

[Apache-2.0](LICENSE)
