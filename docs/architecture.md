# Architecture

This document describes the architecture actually implemented in v0.5.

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
| `internal/workflowdef` | declarative YAML workflow loader, validator, registry, composer and compiler | `workflow`, `department` |
| `internal/workflowpolicy` | shared read-only evaluation of the effective approval gates of a step | `workflow`, `core` |
| `internal/orchestration` | run engine: mission context, agent delegation, evidence gates, approvals, recovery | `workflow`, `workflowdef`, `workflowpolicy`, `agent`, `evidence`, `approval`, `gstack`, `storage` |
| `internal/evidence` | deterministic exit-criteria evaluation against run artifacts | `storage`, `workflow` |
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
versioned (`schema_migrations`): v1 creates `projects`, `agents`, `workflows`,
`workflow_runs`, `tasks`, `approvals`, `artifacts`, `events`; v2 adds a
maintained event counter; v3 adds run execution fields (`owner_id`, `pid`,
`error`, `feedback`, `finished_at`, `options`) and the `evidence` table; v4
attaches approvals to their step; v5 indexes the per-run `workflows`
snapshots (by creation time and by project/name, deliberately non-unique).
Every run already stores its definition as JSON in its `workflows` row,
which is exactly the immutable snapshot a declarative run needs, so no
definition rewrite is required.
Timestamps are RFC 3339 UTC strings with a fixed nine-digit fractional
second (`core.FormatTime`), so their lexicographic order is their
chronological order. SQLite's `julianday()` keeps only millisecond
precision, so time-ordered queries never use it. They sort by the instant
truncated to a whole UTC second (`strftime('%Y-%m-%dT%H:%M:%S', ...)`,
which also parses legacy variable-width and offset rows and normalizes
them to UTC), then by the exact fractional second extracted from the
stored text as a REAL (every digit preserved, including legacy values
shorter than nine digits and the nanosecond step), then by ID for a
deterministic total order. The guaranteed precision is nanoseconds for
rows written by `core.FormatTime` and the precision actually present in
legacy rows; no schema or data migration is involved. This guarantee is
tested against the SQLite engine embedded by the pinned
`modernc.org/sqlite` driver (SQLite 3.54.1): other SQLite builds may
round `strftime` differently at nine-digit second/year boundaries, so a
driver upgrade must re-run `internal/storage/order_driver_test.go`
before repeating the nanosecond claim. IDs are prefixed,
time-sortable, random-suffixed strings.
Every multi-write transition (state changes, tasks, approvals, evidence,
events) commits inside one transaction, guarded by compare-and-swap status
updates.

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
a department, an optional skill suggestion, a deliverable (artifact kind),
optional human approval, exit criteria, deterministic checks
(`workflow.Check`) and `Upstream` — the artifact kinds from earlier validated
steps the mission must receive. `workflow.DiscoveryToArchitecture()` derives
the four-step slice the engine executes by default from the same source of
truth; `workflow.DiscoverySpecification()` remains for runs created before
v0.4 (runs always execute their own persisted definition).

## Declarative workflows

From v0.5 a definition can also come from YAML (`internal/workflowdef`).
The package is a strict front-end to the model above:

- **load**: one file, regular only (symlinks refused), size-bounded, strict
  YAML (unknown fields are errors);
- **validate**: envelope, identity, departments, deliverables, checks,
  dependencies, upstream kinds, namespace syntax and resource limits, with
  every violation reported at once; `workflow validate` additionally expands
  compose blocks and verifies upstream producers, so a file it accepts can
  start;
- **registry**: three libraries — embedded `builtin`, `user`
  (`~/.obelix/workflows/`) and `project` (`<project>/.obelix/workflows/`),
  both `*.yaml` and `*.yml` — resolved by `id` or `id@version`, latest version
  within one source, and refusal when sources disagree on the version or
  define the same id/version;
- **compose**: `spec.compose` blocks resolved recursively (cycle- and
  depth-guarded) and concatenated in declaration order, then re-validated;
  an optional `namespace` per block prefixes its step ids so blocks that share
  a step id can coexist;
- **compile**: the resolved declaration becomes an ordinary
  `workflow.Definition`.

The engine consumes the compiled definition and never reads YAML. A
definition cannot execute code, change policy or bypass an approval: the
schema only selects from closed sets the engine already understands, and the
engine itself keeps a gate on step ids or explicit `approval.category` values
that name a protected `execution.require_approval_for` category even when the
file sets `approval.required: false`. The irreversible action categories
(`deployment`, `publishing`, `destructive_operations`) are authorized before
the agent runs, with no task or process while the gate is pending. Because
definition text still reaches the agent as reference data, a `user` or
`project` definition (or a built-in composing one) requires an explicit
`--trust-workflow` acknowledgement. When a run starts, the resolved
definition is serialised into the run's `workflows` snapshot; `run resume`
and approvals always read that snapshot, so editing a file never rewrites a
run in flight and v0.3/v0.4 runs keep working without a definition
migration. See `docs/workflows.md` and ADR-0009.

### Approval policy and effective gates

The gate rules live in one read-only package, `internal/workflowpolicy`,
consumed both by the engine (which enforces them) and by
`workflow show|inspect|compose` (which display them). A step's *effective
gates* are derived from its declaration and the configured categories, never
from CLI output filtering:

- a declared `approval.required: true` opens a post-execution review;
- an exit criterion with no deterministic check opens a post-execution review
  (human verification is its mechanism);
- a step id or explicit `approval.category` naming `deployment`, `publishing`
  or `destructive_operations` opens a fixed pre-execution authorization;
  that authorization covers the category's own post gate only — never a
  different configured category, a declared gate or an unchecked criterion;
- a category listed in `execution.require_approval_for` that is not a fixed
  pre-execution action opens a post-execution review. A step claiming several
  such categories gets one review, reported with every applicable category.

Inspection is read-only: it evaluates the same function on the resolved
steps, so a composed workflow displays the gates of its post-composition
(possibly namespaced) steps. The human output labels each gate with its
timing (`pre-approval`, `post-review`) and reason — a gate covering several
categories names them all — and the JSON payload adds an `effective_gates`
array keyed by step with `pre_categories`/`post_categories` alongside the gate
list; `workflow show --raw` remains the declaration only.

## Agent runtime and routing (v0.6)

Agents remain external processes; v0.6 turns the single adapter into a
provider-agnostic runtime. See ADR-0010 for the decision and the trade-offs.

- **Registry**: configuration declares any number of agents (`agent.agents[]`)
  with a provider, executable, fixed arguments, timeout, departments,
  fallback and environment-variable *names*. The legacy
  `agent.provider/executable/arguments` block stays valid and becomes an
  implicit agent named `default`, so v0.5 configurations and outputs are
  unchanged.
- **Deterministic routing**: an explicit agent ID wins, then the unique
  enabled agent serving the step's department, then the designated
  department default, then the global default. Several candidates without a
  designated default is an error; ΦBelix never silently substitutes one
  agent for another.
- **Frozen plan**: the full step→agent decision is computed once when the run
  starts and persisted in the run options. Every attempt — including after a
  resume — validates and reuses that plan; a plan naming a removed or
  disabled agent fails explicitly instead of re-routing.
- **Execution**: `internal/process` runs the executable with a separate argv
  (no shell), an allowlisted environment, bounded output buffers, and a Unix
  process group terminated with SIGTERM then SIGKILL on timeout or
  cancellation. CLI cancellation reaches the agent through the engine's
  execution context.
- **Secrets**: configuration stores environment variable names only. Values
  are resolved from the ΦBelix process at execution time; a declared but
  unset variable is an explicit error, and values of four characters or more
  are replaced by `***` in both captured and streamed output. Secret values
  never enter SQLite, events, logs or attempt files.
- **Attempts**: every execution is recorded in `execution_attempts` (agent,
  provider, route, detection, outcome, exit code, duration, timeout and
  cancellation flags). Captured streams are written to
  `~/.obelix/attempts/<run>/<step>-attemptN.{stdout,stderr}` with mode 0600;
  the database keeps only paths and metadata. Tasks reference their attempt
  through `tasks.attempt_id`.
- **Backward compatibility**: schema v6 is additive (agent columns, attempt
  table, task attempt reference); existing runs, configs and the Generic
  adapter keep working.

## Development workspaces and change sets (v0.6.1)

The Development step no longer edits the user's repository in place. Before
the engineering agent starts, the engine prepares an isolated working tree
under `~/.obelix/worktrees/<project>/<run>/attempt-N`. See ADR-0011.

- **Git projects**: a clean repository is checked out in a detached
  `git worktree` pinned to HEAD. A dirty repository is refused with an
  explicit diagnostic; existing changes are never moved, overwritten or
  committed. The source repository keeps its committed content and stays
  clean after the attempt.
- **Non-Git projects**: the tree is copied with bounds (20k files, 512 MiB)
  and any symlink or special file is refused, so a copy can never traverse a
  path that escapes the project.
- **Baseline snapshot**: before the agent runs, the engine records a
  deterministic inventory (path, sha256, size, mode) with an aggregate hash
  in `workspace_snapshots`. Symlinks are recorded by target and never
  followed.
- **Change set**: after a successful attempt the engine compares baseline and
  final inventories, detects renames by content identity, and persists
  `change_sets` plus one `changed_files` row per created, modified, deleted
  or renamed file. Text files carry a bounded unified patch; binary and
  oversized files are recorded by hash only. The total patch is capped at
  4 MiB.
- **Verification**: the change set is immediately re-verified against the
  workspace (a file modified after capture fails the step). Sensitive paths
  (`.env`, private keys, `.github/workflows`) and symlinks are warnings for
  the human reviewer, not silent rejections.
- **Control paths (v0.6.5)**: `.obelix/` and `.git/` are excluded from the
  workspace inventory and copy. Their security-relevant control paths are
  fingerprinted separately when the workspace is prepared: the `.obelix`
  directory identity (so replacing it with a symlink is a change), the
  project `.obelix/config.yaml`, a linked worktree's `.git` pointer, the
  Git `HEAD`, `config` and `config.worktree` files it names (including the
  shared common directory), the common directory's hooks (content and
  executable bits: a Git hook is code the user's Git will run), and the
  directory named by the effective `core.hooksPath`. The effective hooks
  path is obtained from Git itself (`git rev-parse --git-path hooks`), not
  re-parsed by ΦBelix, so system, global, per-worktree, included and
  conditional configuration, `~` expansion, relative and absolute values
  all resolve exactly as they will when Git runs a hook; the resolved path
  is fingerprinted as well, so retargeting hooks to another directory is a
  change even with identical content. A symlinked hooks directory is
  recorded by target and its resolved contents are fingerprinted too, and
  a hook installed as a symlink is tracked through the resolved file's
  content and mode. Every Git invocation uses an environment scrubbed of
  repository-selection and configuration-injection variables (`GIT_DIR`,
  `GIT_WORK_TREE`, `GIT_CONFIG_*`, ...), so an ambient shell cannot change
  what is fingerprinted or which repository is inspected. If Git cannot
  resolve the hooks path (missing executable, not a repository, unusable
  configuration), preparation or capture fails closed. Any change at
  capture time fails the attempt with `ErrControlPathChanged`, as does a
  control policy that can no longer be read, so an agent cannot rewrite
  the project's trust configuration or Git identity and hide it behind an
  excluded directory. Runtime state inside those directories (the SQLite
  database, logs, Git objects, refs written by legitimate Git commands and
  the index) is deliberately not fingerprinted, so normal operation never
  trips the guard.
  Window before the first fingerprint (AUD-A501-1): `Prepare` performs its
  initial Git operations (`git rev-parse --show-toplevel`, `git status`,
  the HEAD/branch queries and `git worktree add`) while building the
  isolated tree; the control snapshot is taken only afterwards, together
  with the baseline inventory. A `core.fsmonitor` hook configured in the
  source repository can therefore run during those initial operations,
  before any fingerprint exists. The guarantee is detection of control
  changes made during the agent's attempt (`ErrControlPathChanged` at
  `Capture`), not general prevention of hooks from the source repository.
- **Importance**: a worktree is a working isolation, not a security sandbox.
  The agent keeps the operating-system permissions of its process.
- **Commands**: `obelix changes list|show|verify|export` inspects the change
  sets of the active project. Export is explicit and writes
  `patch.diff`, `manifest.json` and the changed files under `--dir`; ΦBelix
  never merges, commits or pushes a change set.
- **Backward compatibility**: schema v7 is additive. Steps other than
  Development, runs without a workspace manager and the legacy single-agent
  path keep working unchanged.

## Verification runtime (v0.6.2)

The evidence checks of v0.5.1 prove that a document exists; they cannot
prove that the code compiles or that its tests pass. `internal/verify` adds a
controlled, deterministic verification step between a successful agent
attempt and the transition it would authorize. See ADR-0012.

- **Closed registry**: `integrity`, `secrets`, `artifacts`, `files`, `git`,
  `command`, `dependencies`, `delivery` and `prior_checks`. A workflow or the
  configuration references a checker type and parameters, never an
  executable.
- **Named commands**: a process is spawned only through a command declared in
  `verification.commands`, with an executable plus a separate argv, a
  working directory confined to `project` or `workspace`, an environment
  resolved by variable name only, a bounded timeout and bounded output. A
  shell is refused at validation time; there is no `sh -c` path.
- **Presets**: `go-build`, `go-test` and `go-vet` are added only when the
  project has a `go.mod`, and they run only when a check selects them. A
  declared command with the same name always wins, so a project can replace
  a preset without editing code.
- **Automatic suite**: `verification.auto` maps a step to its checks. The
  defaults run integrity, secret scanning and a build for Development, the
  test suite for QA, the secret scan for Security and the delivery check for
  Delivery. Every automatic check is required.
- **Outcomes**: `passed`, `failed`, `skipped`, `blocked`, `error`. A skipped
  or blocked check is an explicit limitation and never a pass. An unknown
  checker is blocked, never ignored.
- **Blocking**: the suite runs after the deliverable and the change set are
  captured and before `finishAttempt`. A required failure fails the attempt
  and is recorded in the run error; no approval can promote it. A command
  that modifies the workspace fails the step: verification must be
  read-only, or the recorded change set would be stale.
- **Persistence**: schema v8 adds `verification_runs` and `checker_results`
  with the required-failure count, per-check status, duration, exit code and
  a bounded output excerpt. A Markdown `verification` artifact is always
  written, including on failure.
- **Secrets**: the secret checker records a path and a line number, never the
  matched value. Declared environment variables are resolved at execution
  time; a declared-but-unset variable is an explicit error.
- **Commands**: `obelix verify list|checkers|show|run`. A manual run is
  evidence only, binds an isolated workspace with `--change-set`, and never
  advances a run.
- **Limits**: a test or build command executes project code. It is not
  treated as intrinsically safe; it inherits the operating-system
  permissions of the ΦBelix process.

## Artifact system and complete lifecycle (v0.6.3)

v0.6.3 turns the artifacts into a first-class delivery surface and makes the
nine-step lifecycle executable end to end. See ADR-0013 and ADR-0014.

- **Formats and provenance**: `artifact.SaveWith` records a format
  (`markdown`, `json`, `text`, `diff`, `binary`), its MIME type, the
  producing run, step, task and attempt, the bound change set, the
  verification id and a JSON provenance object. The historical
  `artifact.Save` keeps writing `.md` with the exact v0.5.1 behavior.
- **Integrity**: `Verify` recomputes size and SHA-256, refuses a path
  escaping the project, a symlink and a modified file. The outcome is
  recorded as `unvalidated`, `valid` or `invalid`; verification never
  silently promotes an artifact.
- **Manifests**: a multi-file artifact is a directory plus a `manifest.json`
  (relative paths, sizes, formats, MIME, SHA-256). Symlinks and special
  files are refused; file count and total size are bounded; files are
  hashed by streaming, never loaded whole.
- **Export**: explicit only. `artifact export --to <dir>` integrity-checks
  every source, copies it under `files/`, never overwrites an existing
  destination and writes an `export` manifest. The project is only read.
- **Persistence (schema v9)**: artifact columns for step, attempt, change
  set, format, MIME, provenance and validation; `artifact_manifests` and
  `artifact_manifest_files`. Historical rows default to Markdown and
  `unvalidated`.
- **Nine-step workflow**: the built-in `idea-to-delivery@1.0.0` runs
  discovery, specification, design, architecture, development, quality
  assurance, security review, delivery and retrospective. The historical
  `discovery-to-architecture@1.0.0` remains available and unchanged.
- **Operations** (`operation`): a closed set the engine executes around the
  agent. `development` prepares the workspace, captures the change set and
  enforces the optional path `scope` (an out-of-scope change fails the
  step). `quality_assurance` and `security_review` resolve the latest
  change set of the run, run the `verification.pre_agent` suite (build and
  tests) before the agent is asked for a report, and give the agent the
  real changed-file data. `delivery` refuses to proceed unless QA and
  Security have a passing verification, then writes a deterministic
  `release-manifest` (JSON) and `release-notes` (Markdown); deployment is
  never automatic. `retrospective` writes a deterministic
  `retrospective-data` JSON artifact from tasks, attempts, change sets,
  verifications and approvals, and gives it to the agent as authoritative
  data so no metric is invented.
- **Required capabilities**: a step can declare adapter capabilities; a
  routed agent that lacks one is an explicit error, never a substitution.
- **Commands**: `obelix artifact list|show|verify|export`, all
  project-scoped. `show --content` reads at most 1 MiB and refuses a
  symlink or non-regular file.
- **Backward compatibility**: schema v9 is additive, old artifacts keep
  working, and runs without a workspace manager, verifier or the new
  operations follow the v0.5.1 path unchanged.

## Hardening (v0.6.4)

An independent audit of v0.6.3 found that several announced guarantees were
not actually enforced. v0.6.4 closes those gaps without new features:

- **Evidence binding**: every lifecycle verification campaign records its
  phase (pre_agent, post_agent, manual), the fingerprint of the exact
  change set it inspected and the development attempt. Delivery requires
  the latest post-agent QA and Security campaigns bound to the current
  verified change set, re-verifies the workspace and every artifact hash,
  and checks blocking findings. A campaign is persisted as passed only
  after the workspace immutability check and the report write succeed.
- **Statuses**: passed means really executed and successful. skipped,
  blocked, error and not_applicable never satisfy a required check.
  Go presets stay visible as not_applicable in non-Go projects;
  unsupported dependency manifests block; the secrets checker streams
  files and blocks unscannable ones.
- **Cancellation**: the CLI executes under a SIGINT/SIGTERM context
  threaded to the process runner. On Unix the runner terminates the
  whole process group (SIGTERM, grace, SIGKILL) and waits for the group
  to disappear. Descendants that create their own session escape this
  guarantee; non-Unix fallbacks only kill the direct child.
- **Exports**: change-set and artifact exports validate sources
  (regular file, size, SHA-256), refuse symlinks and symlinked or
  non-empty destinations, stage into a temporary sibling directory
  verifying hashes while copying, and publish with a rename.
- **Command trust**: verification commands are code execution by
  definition. Commands introduced by a project config run only when the
  global user config sets verification.trust_project_commands; relative
  executables and shell symlinks are rejected at validation.
- **Configuration provenance (v0.6.5)**: both trust flags
  (`verification.trust_project_commands`, `agent.trust_project_agents`)
  are **global-only**, default off, and read exclusively from the user
  layer. The loader snapshots that policy and the approved agent
  definitions before decoding the project file, then recalls them
  afterwards. A project file therefore cannot set either flag, cannot
  replace the legacy agent provider/executable/arguments, and cannot
  introduce or modify registry agents, fallbacks, or the default
  selection: without `agent.trust_project_agents` the effective registry
  is exactly the globally approved one, and imports of project-only
  agents/commands are reported as blocked by `obelix config`. A project
  may still *select* an already-approved agent (routes, default), and
  selecting approved commands in its verification suites is likewise
  allowed. Provenance is decided by the file actually opened, never by
  its name: a file inside the project tree keeps project provenance
  when discovered, selected with `--config`, reached via `..` or a
  subdirectory, copied, symlinked or hard-linked. Classification uses
  the opened descriptor (lexical containment, the project discovered
  from the descriptor's real path where the platform exposes it, and an
  inode identity scan for ambiguous cases), so the file that is read is
  the file that was classified. Discovering the project from the
  descriptor path catches an external symlink into a repository even
  when the selected path and the cwd are outside it; on platforms
  without a descriptor path, the pre-open symlink target is used as a
  conservative hint that can only classify a file as project-owned. An
  explicit project file replaces the discovered project layer and keeps
  the default global layer loaded, with no file applied twice; an
  explicit external file replaces the default global layer.
  A default global file that is physically shared with a project is
  refused rather than silently stripped of trust. On Linux the
  descriptor's real path comes from `/proc/self/fd` (other platforms
  rely on the inode identity scan), which closes the
  classify-then-reopen substitution: the bytes decoded always belong to
  the descriptor classified. A process that renames an already-open
  project file out of the tree before classification can still make it
  look user-owned, on any platform whose descriptor path reports the
  current name; that residual rename race is documented, not claimed
  impossible. A hard link created outside every relevant project (an
  external directory that is not itself a project) cannot be attributed
  to a project without a filesystem-wide scan; it stays a user-selected
  external config, and creating that alias requires write access outside
  the repository.
- **Authority fields are global-only (NEW-01/02/03)**: besides the two
  trust flags, the trusted layer exclusively selects `storage.driver`
  and `storage.path` (the evidence store), `workspace.path`, the whole
  `gstack` block (skill library location and enablement; discovery never
  considers `./gstack` inside the audited repository), and the minimum
  of `execution.require_approval_for` (a project may add categories,
  never remove the trusted ones). Opening a database that contains
  triggers or views beyond the schema's maintained-counter trigger is
  refused, so a preloaded copy cannot fabricate evidence through an
  active schema object. Residual limits (A5-04/A5-05): external agents
  run with the user's permissions and are not sandboxed, so an agent
  that already has write access to the user's home can tamper with the
  trusted database files directly; and a store preloaded with forged
  rows but no extra trigger or view still passes the schema check. A
  user-created trigger or view in the evidence database makes it
  unusable — commands report `untrusted schema objects` until the object
  is dropped. The guarantee is that neither the repository nor its
  configuration can *select* the evidence store.
- **Trusted verification baseline (AUD-A506-1)**: the trusted layer also
  owns `verification.enabled`, `verification.timeout`,
  `verification.presets`, `verification.auto` and `verification.pre_agent`,
  because they determine which checks can justify a delivery. A project
  cannot remove, replace or disable them: the trusted names are kept
  first and verbatim, project-only names are appended once (duplicates
  cannot shadow a trusted check), and every attempt is reported by
  `obelix config` as a verification override. The project layer
  keeps its flexibility on non-authoritative settings (`app.*`, `ui.*`,
  `agent.timeout`, `execution.mode`, `execution.max_parallel_tasks`) and
  may only *widen* `execution.require_approval_for`. Command and agent
  trust remain global-only, as does the named commands/agents they gate.
- **Fail-closed severities (NEW-05)**: finding severities are a closed
  set (`info`, `warning`, `blocking`). Any other value — empty,
  mis-cased, unknown, or from a future version — is treated as blocking
  at every gate and normalized to `blocking` on rebuild from storage.
- **Redaction**: declared secret values are masked in persisted
  verification output and in streamed agent progress, including values
  split across chunks.
- **Routing**: frozen agent plans pin provider, executable, fallback and
  capabilities and are revalidated at execution; the runner never
  re-routes around a plan. Pre-plan historical runs route on demand and
  are documented as such.
- **Recovery**: attempt numbers are consumed by reserved task rows,
  partial workspace preparations are discarded before the agent runs,
  and workspace snapshots carry a lifecycle state.
- **Persistence (schema v10)**: verification phase/fingerprint/attempt
  columns, change-set after-hash and patch-truncated flag, workspace
  state. Historical campaigns default to phase manual with an empty
  fingerprint and remain consultable without satisfying the delivery gate.

## Orchestration engine

`internal/orchestration` turns a terminal command into a persisted execution:

```
run start discovery | run start --workflow <ref>
  ├─ fail fast: agent configured? parallelism supported? skill available?
  │             workflow reference valid? required goal provided?
  ├─ resolve the definition (declarative registry; the default references
  │             the built-in definition explicitly, with no silent fallback)
  ├─ tx: workflow snapshot + run (pending) + run.started event
  ├─ locks: ~/.obelix/execution.lock + ~/.obelix/runs/<id>.lock (flock)
  ├─ tx: task in_progress + run running (owner token, pid) + event
  ├─ mission context (bounded, deterministic) → external agent (one-shot)
  ├─ artifact: agent output stored verbatim, linked to the run
  ├─ evidence: deterministic checks evaluated, evidence rows built
  └─ tx: evidence + task + approval (if gated) + run + events
approvals approve|reject <id>
  └─ tx: approval decision + evidence promotion + FSM advance
        + run update + events        (compare-and-swap on statuses)
```

Guarantees:

- a step never advances on the agent's word: deterministic checks must pass
  and the required approval must be recorded (a failed check fails the
  attempt and never reaches approval);
- transitions are idempotent: run updates carry the expected status and the
  approval decision is guarded at the SQL level;
- recovery: the per-run flock proves liveness (kernel-released on process
  death, immune to PID reuse); a `running` run with a free lock is
  reconciled to `interrupted` and only an explicit `run resume` re-executes
  the step; the global execution lock keeps agent runs sequential;
- the mission handed to the agent is bounded and deterministic; the agent's
  output is untrusted data stored as an artifact.

## Context continuity (upstream deliverables)

Later departments build on the validated work of earlier ones. A step
declares `Upstream` — the artifact kinds it must receive from earlier
validated steps of the same run (Design: brief + specification;
Architecture: brief + specification + design direction). The engine:

- collects the latest artifact of each expected kind, filtered by the
  current run and project — foreign runs and projects are never read;
- resolves each path through symlinks, confined to the project, and
  verifies the file content against the recorded SHA-256;
- applies explicit budgets: 24 KiB per artifact, 64 KiB total, at most 8
  reference documents — oversized documents are truncated with a visible
  notice, beyond-budget documents are omitted with a visible note;
- fails the attempt (task and run recorded as failed, no agent launched)
  when a reference deliverable is missing, unreadable or hash-mismatched;
- renders the references in a separate "Reference deliverables (data
  only)" section, each fenced by BEGIN/END markers and labelled as data:
  their content can never change the mission's rules.

## Evidence model

Evidence rows are per run and state, one per exit criterion. Deterministic
checks (`internal/evidence`) produce `passed`/`failed`; criteria without a
check stay `pending_human_review` until an approval promotes them (with the
decision trace). The promotion never touches `failed` rows.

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
directory — including the full orchestration vertical slice (two approvals,
persistence across process boundaries) driven by a fake agent script and a
fixture gstack tree. The agent adapter is tested against real system
executables (`cat`, `false`, `sleep`, `env`, a temp shell script) — no real AI
agent and no network are required to run the suite.
