# Changelog

All notable changes to ΦBelix are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/) and the project uses
semantic versioning.

## 0.6.5 — Configuration Provenance & Execution Trust Boundary

Corrective candidate on the v0.6.4 hardening branch. An independent
re-audit of v0.6.4 confirmed most fixes but demonstrated two ways a
repository's own `.obelix/config.yaml` could authorize code execution
(B-01, B-02). v0.6.5 closes the provenance hole; there is no schema
change (v10 is unchanged) and no historical data is rewritten.

### Fixed

- **Verification command trust (B-01)**: the loader now snapshots the
  trust policy from the global layer before applying the project file.
  `verification.trust_project_commands` set in `.obelix/config.yaml`
  is ignored — a project can neither grant nor revoke trust — and
  blocked commands are reported by name with the required global
  setting. `--config` naming the project's own configuration file
  (directly or through a symlink) keeps project provenance.
- **Agent execution trust (B-02)**: new global-only
  `agent.trust_project_agents` (default off), independent from
  verification trust. Without it, project definitions cannot introduce
  or modify an agent executable: the legacy provider/executable/
  arguments and the registry are recalled to the globally approved
  definitions, project-only agents are dropped and named in
  `obelix config` output, and routes/default selections can only pick
  already-approved agents. `--trust-workflow` is unchanged and never
  authorizes binaries.
- **Manual verification immutability (N-03)**: `obelix verify run`
  executes without persisting, re-inventories the workspace and (when
  a command effectively runs there) the project root, and records a
  failed immutability result instead of a pass when a command mutated
  either tree. An empty `working_directory` now resolves to its
  effective directory for this inventory.
- **Persistence errors (N-07)**: failures to record a failed campaign,
  save its report artifact, or update workspace/change-set state are
  surfaced with the primary error instead of being discarded.
- **Change-set export (N-05)**: exports now carry `patch_truncated`,
  `after_hash`, the baseline inventory hash and findings, so the
  manifest faithfully represents the stored change set.
- **Provenance by opened descriptor (SUBQ-01/06/07)**: the loader no
  longer recognizes project files by name. It opens a config once,
  classifies the descriptor (lexical containment, the project discovered
  from the descriptor real path, inode identity for hard links and
  ambiguous cases) and decodes that same descriptor. Any file under the
  project tree keeps project provenance when discovered, named with
  `--config`, reached through `..`, a subdirectory, a copy, a symlink or
  a hard link, including an external symlink selected from outside the
  repository; a global file physically shared with the project is
  refused. The residual rename-out-of-tree race is documented honestly:
  the descriptor real path (`/proc/self/fd` on Linux) closes path
  substitution, not a concurrent rename after open. A hard link created
  outside every project cannot be attributed to a project without a
  filesystem-wide scan; that scope limit and the write access it
  requires outside the repository are documented.
- **Layered `--config` semantics (SUBQ-02)**: selecting a project file
  with `--config` replaces the discovered project layer and keeps the
  default global layer loaded. An external `--config` still replaces
  the default global layer. No file is applied twice, and a project
  override of a globally approved command is discarded unless
  verification trust is global.
- **Delivery fails closed on findings (SUBQ-04)**: `changes verify`
  now surfaces a failure to record the failed status instead of
  discarding it. Delivery and change-set reconstruction treat
  unreadable findings JSON as blocking evidence, never as "no
  finding".
- **Change-set export round trip (SUBQ-05)**: export tests now cover
  SQLite→manifest→value fidelity, truncated patches, findings,
  tampered workspaces and resurrection of deleted files, and the CLI
  export test verifies the manifest hashes and change metadata.
- **Control-path integrity (SUBQ-08)**: the `.obelix` directory identity,
  `.obelix/config.yaml`, the worktree `.git` pointer, Git
  `HEAD`/`config`/`config.worktree` and the common directory's hooks
  (content and executable bits) are fingerprinted when the workspace is
  prepared. Replacing `.obelix` with a symlink is a change, and a
  modified control path fails the attempt (`ErrControlPathChanged`)
  instead of disappearing with the excluded `.obelix/` and `.git/`
  directories; runtime state such as the SQLite database and Git objects
  is not fingerprinted.
- **Explicit persistence semantics (N-08)**: `verify.Engine.Persist`
  (and `Run`, which persists) now fail explicitly with
  `ErrPersistenceNotConfigured` when the store or project is absent,
  instead of silently reporting success for evidence that was never
  recorded. Ephemeral execution remains available through `Execute`,
  whose name states that nothing is persisted.
- **Evidence-store authority (NEW-01)**: `storage.path` and
  `storage.driver` are now recalled from the trusted user layer like the
  trust flags — a project file can no longer redirect the SQLite
  evidence store to a repository-controlled database (for example one
  preloaded with triggers that forge passing campaigns). As defense in
  depth, opening a database that contains triggers or views beyond the
  schema's own maintained-counter trigger is refused
  (`ErrUntrustedSchemaObject`). A user-created trigger or view makes the
  database unavailable with an explicit error until it is dropped.
  Limitations (A5-04/A5-05, documented, not fixed): an external agent
  runs with the user's permissions and is not sandboxed, so a hostile
  agent that already has write access to the user's home directory can
  tamper with the trusted database files directly, and a store preloaded
  with forged rows but no extra trigger or view passes the schema check;
  the guarantee is that the repository and its configuration cannot
  *select* that database.
- **Skill-library and workspace authority (NEW-02/03)**:
  `gstack.enabled/path/auto_discover`, `workspace.path` are recalled
  from the trusted layer, and `execution.require_approval_for` is the
  union of the trusted list and any categories the project adds — a
  project can widen approval policy, never narrow it. GStack discovery
  no longer considers `./gstack` inside the audited repository; name an
  installation in the global configuration instead.
- **Fail-closed finding severities (NEW-05)**: only `info` and
  `warning` are non-blocking. Empty, mis-cased, unknown or future
  severities block delivery and are normalized to `blocking` when a
  change set is rebuilt from storage.
- **Effective Git hooks (NEW-06, A5-01)**: when Git configuration
  redirects hooks via `core.hooksPath`, the target directory (content,
  permission bits, symlink target and resolved contents) is fingerprinted
  with the other control paths; a symlinked hooks directory no longer
  hides its contents. The effective path is now resolved by Git itself
  (`git rev-parse --git-path hooks`) instead of a private parser, so
  system, global, per-worktree, included and conditional configuration,
  `~`, relative and absolute values all resolve exactly as Git will run
  them, and the resolved path is fingerprinted so retargeting hooks with
  identical contents is still a change. Every Git call runs with
  repository-selection and configuration-injection variables (`GIT_DIR`,
  `GIT_WORK_TREE`, `GIT_CONFIG*`, ...) removed. A hook installed as a
  symlink is fingerprinted through its resolved file as well, and an
  unresolvable hooks path fails closed.
- **Deterministic latest artifact (A5-02)**: evidence evaluation no longer
  re-sorts a run's artifacts in Go with a different key from storage.
  `ListArtifacts` returns the exact SQL chronology (instant, then ID) and
  the last matching row is the latest one, so equal timestamps are
  resolved by the documented tie-breaker instead of an arbitrary sort.
- **Sub-millisecond ordering (N-09, A5-03)**: SQLite `julianday()` keeps
  only millisecond precision, so time-ordered queries no longer use it.
  They sort by the instant truncated to a whole UTC second
  (`strftime('%Y-%m-%dT%H:%M:%S', col)`), then by the exact fractional
  second extracted from the stored text as a REAL, then by `id` (or the
  query's natural key). Variable-width legacy fractions, offsets and a
  space separator are normalized, and the nanosecond step is exact:
  `.122999999Z` sorts before `.123Z`, `.1Z` before `.100000001Z`. No
  schema change and no data rewrite. The nanosecond guarantee is tested
  against the embedded SQLite engine (`modernc.org/sqlite` v1.63.0,
  SQLite 3.54.1) and depends on `strftime` at nine-digit boundaries;
  other SQLite builds may order some boundary values differently. See
  `internal/storage/order_driver_test.go` and `docs/architecture.md`.
- **Upstream artifact selection (AUD-A502-1)**: `collectUpstream` no
  longer compares `CreatedAt` as text. It keeps the last artifact of
  each kind in the canonical `ListArtifacts` order (instant, then ID),
  the same order used by the evidence and artifacts checkers. Equal
  instants, mixed precision and offsets are resolved identically, and an
  unreadable or hash-mismatched latest artifact still fails closed
  instead of falling back to an older one.
- **Trusted verification baseline (AUD-A506-1)**: `verification.enabled`,
  `timeout`, `presets`, `auto` and `pre_agent` are now recalled from the
  global user layer, like the other authority fields. A project cannot
  shrink, replace or disable the QA/Security checks that justify a
  delivery; it may only add checks, appended after the trusted baseline
  with duplicate names skipped so nothing is shadowed. Attempted changes
  are listed by `obelix config` as project verification overrides. Non-authoritative settings (UI, application,
  timeouts other than verification, execution mode and parallelism) stay
  project-configurable, and approval categories remain additive only.
- **Baseline hash hydration (SUBQ-05)**: `BaselineHash` semantics are
  documented on the change-set type (workspace inventory digest,
  persisted on the snapshot row), and rebuilt change sets re-attach it
  from the snapshot instead of losing it.
- **Windows build (NEW-04)**: the non-Unix process stub compiles again
  (missing `time` import); provenance on non-Unix platforms still falls
  back to symlink hints and identity scans, failing closed.
- **Documentation (SUBQ-03)**: README, architecture, workflows and
  ADR-0015 state that both trust flags are global-only and that
  provenance follows the file actually opened, regardless of the path
  used to select it.

## 0.6.4 — Security, Integrity & Reliability Hardening

Addresses the independent audit of v0.6.x (verdict BLOCKED). No new product
features: the guarantees announced in v0.6.x are made real.

### Fixed

- **Evidence freshness (F-01)**: verification campaigns now record phase
  (pre_agent / post_agent / manual), the exact change-set fingerprint and the
  development attempt. Delivery requires the latest post-agent QA and
  Security campaigns bound to the current verified change set; an
  immutability failure is recorded as a failed campaign, never passed.
- **Status semantics (F-02)**: new not_applicable status. Dependencies with
  no manifest is not_applicable, unsupported manifests are blocked, Go
  presets stay visible instead of being silently dropped, and vacuous
  checker successes became blocked results.
- **Cancellation (F-03)**: the CLI runs under a SIGINT/SIGTERM context that
  reaches the agent process group; termination force-kills the group and
  waits for it to disappear. Descendants that change session remain outside
  the guarantee (documented).
- **Exports (F-04, F-12)**: change-set and artifact exports validate every
  source (regular file, size, hash), refuse symlinks and symlinked or
  non-empty destinations, copy into a temporary directory verifying hashes
  during the copy, and publish atomically. Nothing is overwritten.
- **Workspace integrity (F-05, F-13)**: verification compares the full
  workspace tree before/after (new files included); patches carry an
  explicit truncated flag and copy-mode baselines are hash-checked.
- **Command trust (F-06)**: verification commands introduced by a project
  config require trust_project_commands in the global user configuration;
  relative executables and symlinks to shells are rejected.
- **Redaction (F-07)**: declared secret values are masked in persisted
  verification output, and the agent runtime masks secrets split across
  output chunks.
- **Secrets scan (F-08)**: streaming scan; binary or over-budget files are
  blocked instead of silently clean.
- **Delivery fail-closed (F-09, F-15)**: missing verifier, missing or stale
  evidence, blocking findings or a tampered artifact refuse delivery with
  no manifest written; manual verification binds the full change set.
- **Agent routing (F-10)**: frozen plans pin provider, executable, fallback
  and capabilities; execution revalidates the plan instead of re-routing.
- **Workspace recovery (F-11, F-16)**: attempt numbers are reserved by task
  rows, partial preparations are cleaned up, stream write failures are
  errors, and agent detection probes run in a temp directory.
- **Context bounds (F-14)**: oversized lifecycle data is summarised or
  omitted explicitly, never truncated mid-JSON.
- **Version (F-17)**: single VERSION file; Makefile, app and default config
  agree on 0.6.4 (schema v10 is additive).

## 0.6.3 — Artifact System & Complete Lifecycle

A project can now traverse the nine lifecycle steps and produce a
verifiable, exportable delivery. Artifacts gain formats, provenance,
manifests and integrity checks; Development → Retrospective gain real
engine behavior.

### Added

- **Multi-format artifacts**: `artifact.SaveWith` records format, MIME,
  run, step, task, attempt, change set, verification and JSON provenance.
  `markdown`, `json`, `text`, `diff` and `binary` are supported; the
  historical `Save` keeps its `.md` behavior.
- **Integrity and manifests**: `Verify` recomputes size and SHA-256 and
  refuses escaping paths and symlinks; a multi-file artifact is a directory
  plus a bounded `manifest.json`; `Export` is explicit, never overwrites a
  destination and writes an export manifest.
- **Persistence (schema v9)**: artifact provenance/validation columns and
  `artifact_manifests` / `artifact_manifest_files`. Historical rows default
  to Markdown and `unvalidated`.
- **Built-in `idea-to-delivery@1.0.0`**: the nine lifecycle steps with
  deliverables, exit criteria, checks, approvals and operations. The
  existing `discovery-to-architecture@1.0.0` is unchanged.
- **Lifecycle operations**: `development` (workspace, change set, optional
  path scope), `quality_assurance` and `security_review` (pre-agent build
  and tests, real change-set context), `delivery` (prior-verification gate,
  deterministic release manifest and notes, mandatory human approval, no
  automatic deployment), `retrospective` (report generated from real
  tasks, attempts, change sets, verifications and approvals).
- **`verification.pre_agent`**: checks that run before the agent call, so
  Quality Assurance is never asked to report on code that does not build.
- **`obelix artifact list|show|verify|export`**: project-scoped inspection,
  bounded content reads, recorded integrity status and explicit export.
- **Step metadata**: `operation`, `scope` and `requiredCapabilities` in
  declarations, with a closed operation set and project-confined scopes.
- End-to-end tests with a fake agent through the artifact, operation and
  delivery paths.

### Changed

- Step ids may contain underscores (`quality_assurance`,
  `security_review`) so the declarative workflow can use the canonical
  lifecycle state names. Existing hyphenated ids are unaffected.
- Version bumped to `0.6.3`.

## 0.6.2 — Verification Runtime

A workflow can no longer declare a step complete on the strength of an agent
report. The controlled verification suite runs after a successful attempt and
before the step advances; a required failure blocks the transition.

### Added

- **`internal/verify`**: a closed registry of checkers (`integrity`,
  `secrets`, `artifacts`, `files`, `git`, `command`, `dependencies`,
  `delivery`, `prior_checks`), a `Checker` contract and a persisted
  `Report`. Each result is `passed`, `failed`, `skipped`, `blocked` or
  `error`; `skipped` and `blocked` never count as a pass.
- **`verification.commands`**: the only way to spawn a process. A named
  command declares an executable plus a separate argv, a confined working
  directory (`project` or `workspace`), an environment by variable name
  only, and a bounded timeout. Shells are refused at validation time and no
  `sh -c` exists anywhere in the runner.
- **Go presets** (`go-build`, `go-test`, `go-vet`) become available only
  when the project has a `go.mod`, and run only when a check selects them.
  A declared command of the same name always wins.
- **`verification.auto`**: maps a lifecycle step to the checkers and named
  commands run automatically. Defaults: Development runs integrity, secrets
  and a build; QA runs integrity, secrets and the test suite; Security runs
  the secret scan; Delivery checks deliverability.
- **Persistence (schema v8)**: `verification_runs` and `checker_results`
  record the campaign, the required failures, durations, exit codes and a
  bounded output excerpt. Details and outputs never contain secret values.
- **Report artifact**: a Markdown `verification` artifact lists every check
  and the blocking failures; a failing attempt still records it.
- **`obelix verify list|checkers|show|run`**: project-scoped inspection and
  an explicit manual run (`--change-set` binds the isolated workspace of an
  attempt). A manual run is evidence only: it never advances a run.

### Changed

- The engine runs the configured suite after the deliverable and the change
  set are captured, and before `finishAttempt`. A required failure fails the
  attempt with the failing checks in the run error. Approvals, evidence
  checks and exit criteria cannot promote it.
- Verification is re-checked against the workspace after the commands run: a
  command that modifies the tree fails the step instead of leaving a stale
  change set behind.
- Secret scanning reports a path and a line number only, never the matched
  value; declared-but-unset environment variables are explicit errors.
- Version bumped to `0.6.2`.

## 0.6.1 — Development Workspace & Change Tracking

The Development step stops editing the user's repository in place. Every
attempt runs in an isolated working tree and produces a reviewable change
set. This is a working isolation, not a security sandbox.

### Added

- **`internal/workspace`**: prepares a detached `git worktree` for a clean
  Git project, or a bounded copy for a non-Git project, under
  `~/.obelix/worktrees/<project>/<run>/attempt-N`. A dirty repository is
  refused with an actionable diagnostic and existing uncommitted work is
  never moved, overwritten or committed. Copies refuse symlinks and special
  files, and both file count and total size are bounded.
- **Baseline snapshots**: a deterministic inventory (sha256, size, mode per
  file, aggregate hash) is recorded in `workspace_snapshots` before the
  agent runs. Symlinks are recorded by target and never followed.
- **Change sets**: created/modified/deleted/renamed files are detected,
  renames by content identity, and persisted as `change_sets` with one
  `changed_files` row each. Text changes carry a bounded unified patch;
  binary and oversized files are tracked by hash. The stored patch is capped
  at 4 MiB.
- **Policy findings**: sensitive paths (`.env`, private keys, CI workflows),
  symlinks, large change sets, many deletions and large patches are recorded
  as warnings for the human reviewer.
- **Change set verification**: captured files are re-checked against the
  workspace immediately; a file modified after capture fails the step.
- **`obelix changes list|show|verify|export`**: project-scoped inspection of
  change sets. Export is explicit (`--dir`) and writes `patch.diff`,
  `manifest.json` and the changed files; ΦBelix never merges, commits or
  pushes the result.
- **Schema v7**: additive `workspace_snapshots`, `change_sets` and
  `changed_files` tables with run/project/workspace indexes.

### Changed

- The engine prepares the workspace only for the Development step, runs the
  routed engineering agent with the workspace as its `WorkingDir`, and
  rejects the step if a change set cannot be captured or verified. The
  agent's own report is never used as proof of work.
- The mission context tells the agent it works in an isolated workspace and
  that the project root is read-only to it.
- Version bumped to `0.6.1`.

### Security

- A Git worktree is never presented as a security sandbox.
- Capturing a symlink reads its target path only; it never follows or copies
  the target.
- Change set export refuses absolute paths and any path escaping the
  destination directory.

## 0.6.0 — Agent Runtime Core

The first v0.6 milestone turns the single-agent adapter into a
provider-agnostic runtime. Agents stay external processes; ΦBelix still
embeds no model and needs no server. Legacy v0.5.1 configurations, runs and
the `Generic` adapter remain valid.

### Added

- **`internal/process`**: one safe execution primitive. Executables receive a
  separate argv (never a shell string), an allowlisted environment and
  bounded per-stream capture. On Unix the whole process group is terminated
  with SIGTERM, then SIGKILL after a grace period, on timeout or
  cancellation.
- **Multi-agent configuration**: `agent.agents[]` declares any number of
  agents with `id`, `name`, `provider`, `executable`, `arguments`, `timeout`,
  `departments`, `default`, `department_default`, `fallback`, `env` (variable
  names only) and `disabled`. `agent.default` names the global fallback and
  `agent.routes` maps departments to agents. Validation refuses duplicate
  IDs, several defaults, unknown departments/fallbacks, ambiguous departments
  and invalid environment names.
- **`internal/agent` registry and router**: adapter factories, duplicate-safe
  registration, capability projection and a deterministic route resolver
  (explicit ID → unique department agent → department default → global
  default). Ambiguity and absence are errors, never a silent substitution.
  A run freezes its complete step→agent plan at start and reuses it on every
  attempt and resume.
- **`internal/agentruntime`**: the execution lifecycle. It resolves the
  route, probes availability, uses the declared fallback only when the
  routed agent is genuinely unavailable, resolves declared environment
  variables at execution time, masks captured and streamed secret values,
  and classifies each outcome as `succeeded`, `failed`, `timeout`,
  `cancelled`, `unavailable` or `error`.
- **`execution_attempts` (schema v6)**: every execution is persisted with
  its agent, provider, route, detection, outcome, exit code, duration,
  timeout/cancellation flags and error. Captured streams are written under
  `~/.obelix/attempts/<run>/` with mode `0600`; the database keeps metadata
  and paths only. `tasks.attempt_id` links a task to its execution and
  `agents` gains the runtime columns needed by the registry.
- **`obelix agent list|show|detect|capabilities|test`**: inspect the
  configured agents, their routes and effective capabilities, detect their
  executables, or run one instruction through the runtime without a
  workflow. `--json` emits a single document; captured output is masked.

### Changed

- **Workflow execution goes through the runtime** when agents are
  configured: the engine resolves the frozen route per department, records
  the task `agent_id` and `attempt_id`, persists the attempt, and reuses the
  legacy evidence, approval and artifact paths. Without a configured runtime
  the legacy single-agent path still runs, now with context cancellation.
- **CLI cancellation propagates**: `run start`, `run resume` and `run cancel`
  pass the Cobra command context into the engine; cancelling the command
  terminates the agent process group.
- **Status reports the effective default agent** (including a multi-agent
  registry) and the number of configured agents.
- Version bumped to `0.6.0`.

### Security

- No shell interpolation: instructions and arguments are passed as an argv.
- No secret values in configuration, SQLite, events, logs or attempt files;
  declared secret values of four characters or more are masked as `***`.
- A declared-but-unset environment variable fails the execution explicitly
  instead of silently weakening the agent's environment.
- A Git worktree is never presented as a security sandbox.

## 0.5.1 — Project Isolation & Effective Gates

A focused patch release that closes the v0.5.0 audit findings. The workflow
model and snapshots are unchanged; approvals keep the same enforcement and are
now reported accurately by inspection. One policy defect is fixed: a
pre-execution authorization used to suppress a *different* configured
category's post-execution review on the same step.

### Fixed

- **Run and approval commands are project-scoped**: `run show`, `run cancel`,
  `approvals show`, `approvals approve` and `approvals reject` resolve the
  record inside the active project at the application/service boundary. An
  identifier from another project is reported exactly like a missing one —
  no existence, name, path, status or content is revealed — and a failed
  ownership check mutates nothing (no status change, no evidence promotion,
  no event). `run resume` keeps its existing ownership check.
- **Inspection displays effective approval gates**: `workflow show`,
  `workflow inspect` and `workflow compose` now show every gate the engine
  will enforce, with its timing and reason: declared post-execution review,
  fixed pre-execution authorization of `deployment`, `publishing` and
  `destructive_operations`, human review of an unchecked criterion, and
  post-execution review of a configured protected category. Composed
  workflows display post-composition (namespaced) gates.
  `workflow show --raw` remains declaration-only.

### Added

- **`internal/workflowpolicy`**: one read-only evaluation of the effective
  gates, shared by the orchestration engine and the inspection commands, so
  execution and display cannot drift into two approval policies.
- **`effective_gates` in `--json`**: `workflow show`, `inspect` and `compose`
  expose an additive per-step array (`phase`, `source`, `category`,
  `categories`, `criterion`) plus `pre_categories` and `post_categories`
  listing every applicable category, alongside the existing definition
  payload. A step claiming several configured categories gets one review and
  reports them all. Output is read-only and never creates an approval or
  mutates a run.

### Changed

- **Approval policy centralised**: `stepGateRequired`,
  `stepRequiresPostApproval`, `stepNeedsPreApproval`, `stepCategories` and the
  duplicated category normalization moved into `internal/workflowpolicy`; the
  engine now evaluates that package instead of private copies. A granted
  pre-approval still covers a category's post gate but never a declared
  approval or an unchecked criterion.
- **A pre-approval covers only its own category**: previously any step with a
  pre-execution action silently dropped the post-execution review of a
  *different* configured category it also claimed. A step such as
  `deployment-architecture` (or a `deployment` step declaring
  `approval.category: architecture`) now requires the `deployment`
  authorization *and* the `architecture` review; the run cannot reach
  `completed` until both are granted. A category that is both a fixed
  pre-execution action and configured in `require_approval_for` is still
  authorized only once, before execution. The post gate is decided when a
  step finishes, so a run started under 0.5.0 and resumed under 0.5.1 also
  gets the review it used to skip: the change tightens, and never weakens, an
  existing run. Which reviews a run needs still follows the active
  `execution.require_approval_for` when the gate is evaluated, exactly as in
  0.5.0.
- **`approvals list` requires an active project**: it fails closed like
  `run list` instead of falling back to a global listing of every project's
  approvals when no project resolves.
- **`Engine.Cancel`, `Engine.OnApprovalDecided` and `approval.Service.Decide`
  take the active project ID**; package callers and tests updated. Storage
  gains `GetRunForProject` and `GetApprovalForProject`, which map a foreign
  record to the canonical `storage.ErrNotFound`.
- **`make build` stamps 0.5.1** (`Makefile` `VERSION` was still 0.4.0, so the
  documented build path produced a binary reporting the previous release).

### Documentation

- `docs/workflows.md`: effective-gate display, category-scoped pre-approvals,
  project isolation of listings and the limits of all three (not a sandbox,
  not multi-tenant confidentiality).
- `docs/architecture.md`: the `internal/workflowpolicy` module and the
  shared approval-policy flow.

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
