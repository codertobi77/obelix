# Declarative workflows (v0.5)

A ΦBelix workflow is an ordered list of steps. Until v0.4 the lifecycle was
fixed in Go; from v0.5 it can also be **declared in YAML** and loaded from
three libraries. A declared workflow compiles to the same
`workflow.Definition` the built-in slice uses, runs through the same state
machine, and is snapshotted into the database when a run starts. The FSM,
tasks, evidence, artifacts and recovery are untouched; the only engine change
is that approvals got stricter (see *Approvals*).

> A definition is untrusted data. It can select a department, name a skill,
> require a deliverable and a human approval — it can never execute code,
> change ΦBelix security policy, bypass an approval or alter the engine's
> rules. Steps that claim a protected category (see *Approvals*) always keep
> their human gate, and protected action categories are authorized **before**
> the agent runs. Because definition text still reaches the agent as
> reference data, a user or project workflow must be explicitly trusted with
> `--trust-workflow` before a run starts. Everything is validated before a
> run is created. The precise scope of these guarantees — including what they
> deliberately do not cover — is spelled out at the end of this document,
> under *What this does and does not guarantee*.

## Where definitions live

| Source | Directory | Notes |
|---|---|---|
| `builtin` | embedded in the binary | ships `discovery-to-architecture` and the nine-step `idea-to-delivery` |
| `user` | `~/.obelix/workflows/*.yaml\|*.yml` | available to every project |
| `project` | `<project>/.obelix/workflows/*.yaml\|*.yml` | found by walking up from the working directory to the nearest `.obelix`, never crossing the VCS root |

Project discovery refuses a `.obelix` marker or `workflows` directory that is
a symlink or world-writable, so a workflow library cannot be relocated to, or
planted in, an arbitrary host directory.

A definition is referenced by `id` or `id@version` (for example
`quick-review` or `quick-review@1.0.0`). An unpinned reference selects the
highest version **within one source**; when the same id and version exist in
more than one source, or when different sources offer different versions of
the same id, ΦBelix refuses to guess and reports the ambiguity. Pin a
`@version` or pass `--source builtin|user|project` to disambiguate. This keeps
a project file from silently shadowing a built-in.

## The file format

```yaml
apiVersion: fbelix.dev/v1
kind: Workflow

metadata:
  id: discovery              # ^[a-z][a-z0-9_-]{1,62}$ (underscores since v0.6.3)
  name: Product Discovery
  version: 1.0.0             # X.Y.Z
  description: One-line human description.
  author: you                # optional

spec:
  inputs:                    # optional; v0.5 binds only the goal input
    - name: goal
      type: string
      required: true

  steps:
    - id: discovery          # the FSM state; unique, not completed/suspended
      name: Discovery
      description: Optional step brief handed to the agent.
      # v0.6.3 lifecycle metadata, all optional:
      operation: development             # a closed engine operation
      scope: [src, docs]                 # confine a captured change set
      requiredCapabilities: [streaming]  # adapter capabilities required to route
      department: executive  # must be one of the six departments
      skill:
        name: office-hours
        required: false      # default true: fail fast when the skill is missing
      deliverable:
        kind: brief          # ^[a-z0-9-]+$
        format: markdown     # the only accepted format in v0.5
      approval:
        required: true       # a human gate after the checks pass
        # category: deployment  # optional protected action category
      dependsOn: [ ]         # steps that must be validated first
      upstream: [ ]          # artifact kinds received as reference data
      exitCriteria:
        - opportunity brief captured
      checks:
        - type: markdown_sections
          criterion: opportunity brief captured
          required:
            - Opportunity brief
            - Objectives
      context:               # optional plain-text reference data
        - Keep the brief under two pages.
```

### Rules the validator enforces

- `apiVersion` is exactly `fbelix.dev/v1` and `kind` is exactly `Workflow`.
- `metadata.id` matches `^[a-z][a-z0-9_-]{1,62}$`; `metadata.version` is a
  semantic `X.Y.Z`. Step ids may use `_` since v0.6.3 so the canonical
  lifecycle names (`quality_assurance`, `security_review`) round-trip; the
  reserved ids and the hyphen-only rule for other names are unchanged.
- `operation` is optional and must be one of `development`,
  `quality_assurance`, `security_review`, `delivery`, `retrospective`.
  It selects deterministic engine behavior around the agent (see
  *Lifecycle operations*); it never grants a capability.
- `scope` is an optional list of project-relative paths. A captured change
  that falls outside it fails the Development step.
- `requiredCapabilities` is an optional, bounded list of adapter
  capabilities. A routed agent that lacks one is an explicit error, never a
  silent substitution.
- A spec declares **either** `steps` or `compose`, never both, never neither.
- Every step has a unique id, a name, a known department, a deliverable
  `kind`, `format: markdown`, and at least one exit criterion.
- Step ids are not `completed` or `suspended` (reserved by the state machine).
- `dependsOn` only references steps declared earlier — execution is
  sequential, so cycles are impossible within a file.
- Every `checks.criterion` matches one of the step's `exitCriteria`; a
  criterion has at most one check.
- `approval.category` is optional; when present it must be one of the
  protected categories (`architecture`, `scope_changes`, `deployment`,
  `publishing`, `destructive_operations`). The engine also derives a category
  from the step id and considers both, so the field can add a gate but never
  remove one.
- `upstream` kinds are plain lowercase names and are produced by an earlier
  step of the assembled workflow. This is verified on the **fully assembled**
  workflow, so a composed block may consume an earlier block's deliverable.
- Unknown YAML fields are rejected: a typo never silently degrades a workflow.

### Resource limits

Definitions are bounded before they run:

| Limit | Value |
|---|---|
| file size | 256 KiB |
| steps per workflow | 32 |
| inputs | 8 |
| `dependsOn` / `upstream` entries per step | 8 |
| checks / exit criteria per step | 8 |
| compose blocks | 8 |
| composition depth | 4 |
| workflow or step name | 128 bytes |
| step / workflow description | 2048 bytes |
| `context` items (each ≤ 2048 bytes) | 8 |
| one exit criterion | 512 bytes |
| one required Markdown section | 256 bytes |
| skill name | 128 bytes |
| metadata author | 256 bytes |
| input name | 64 bytes |
| semver component | 9 digits |

Only regular files are read. The file is opened with `O_NOFOLLOW` and checked
on the open descriptor, so symlinks and a file swapped between discovery and
read are refused. Every violation is reported at once so one `validate` run
shows the whole list.

### Check kinds

A step's exit criteria are satisfied either by a deterministic check or by a
human approval. A check binds to one criterion:

- `markdown_sections` — the deliverable exists and contains each `required`
  entry as a real Markdown heading (`## Section`). The heading must be the
  **whole line**: echoing the requirements in prose cannot pass, a longer
  heading (`## Objectives and scope`) or a different level (`### Objectives`)
  does not satisfy `## Objectives`, and headings quoted inside a fenced code
  block are ignored. Trailing whitespace and an optional ATX closing sequence
  (`## Objectives ##`) are tolerated.
- `artifact_exists` — the deliverable of the declared kind exists and its file
  is readable; it takes no `required` sections.

Both compile to the engine's `artifact_exists` mechanism with the expected
sections as `Contains`; the evidence model, not the definition, decides
whether the file actually satisfies the check. The guarantee is structural:
artifact row + readable file + exact headings. It is not a semantic review of
the prose under each heading.

## Lifecycle operations (v0.6.3)

An optional `operation` binds a step to deterministic engine behavior that
runs around the agent. The same definition still passes through the FSM,
checks, approvals, evidence and verification; an operation only adds
non-negotiable engine work. The closed set is:

| Operation | Runs for | Engine behavior |
|---|---|---|
| `development` | Development | Prepares an isolated workspace, captures the change set, enforces `scope` and re-verifies the tree. |
| `quality_assurance` | Quality Assurance / Security Review | Resolves the latest change set of the run, runs `verification.pre_agent` (build and tests) **before** the agent, and gives the agent the real changed-file context. |
| `security_review` | Security Review | Same as Quality Assurance; the configured `verification.auto.security_review` suite adds secret and dependency checks. |
| `delivery` | Delivery | Refuses to proceed unless QA and Security recorded a passing verification, then writes a deterministic `release-manifest` (JSON) and `release-notes` (Markdown). A human approval is still required; nothing is deployed automatically. |
| `retrospective` | Retrospective | Builds a `retrospective-data` artifact from tasks, attempts, change sets, verifications and approvals and hands it to the agent as authoritative data, so no metric is invented. |

Verification statuses are strict: only passed satisfies a required check.
skipped, blocked, error and not_applicable are all non-passing, and the
go-build/go-test/go-vet presets stay visible as not_applicable in non-Go
projects instead of disappearing. Pre-agent campaigns never satisfy the
delivery gate, which requires post-agent QA and Security evidence bound
to the exact current change set.

The built-in `idea-to-delivery@1.0.0` wires all nine steps together:

```
discovery → specification → design → architecture → development →
quality_assurance → security_review → delivery → retrospective
```

`discovery`, `specification`, `design` and `architecture` keep the v0.5.1
deliverable/check behavior; the five later steps use the operations above.

## Composition

A workflow can be assembled from other workflows instead of declaring steps
directly:

```yaml
apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: product-lifecycle
  name: Product Lifecycle
  version: 1.0.0
spec:
  compose:
    - workflow: product-discovery
      version: 1.0.0
    - workflow: product-design
      version: 1.0.0
    - workflow: product-architecture
      source: project     # optional: pin the library
```

Blocks are resolved recursively and concatenated **in declaration order**. The
first step of each block is made to depend on the last step of the previous
block, so a composed workflow is still a single sequential chain. A duplicate
step id across blocks is refused unless the later block declares a
`namespace`; composition cycles are refused. The assembled definition is
re-validated before it can run.

### Namespaces

Two blocks that each declare the same step id cannot be concatenated as-is.
An optional `namespace` prefixes every step id of a block so both can coexist:

```yaml
spec:
  compose:
    - workflow: research-a          # step: research
    - workflow: research-b          # step: research
      namespace: second             # step: second-research
```

`DependsOn` references inside a namespaced block are rewritten to the prefixed
ids, so the block keeps its internal order; `upstream` references are artifact
kinds, not step ids, and are left untouched. The composed dependency chain then
links `research → second-research`. Namespaces must match
`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`.

## Commands

| Command | What it does |
|---|---|
| `obelix workflow list [--json] [--source S]` | List every discovered definition (id, version, source, step count, invalid files with their errors) |
| `obelix workflow show <ref> [--json] [--raw] [--source S]` | Show a definition's resolved steps and effective gates, or its raw YAML with `--raw` |
| `obelix workflow inspect <ref> [--json] [--source S]` | Show origin, validity, the resolved steps and effective gates |
| `obelix workflow validate <path> [--json]` | Validate a file on disk without running it: schema, compose resolution and upstream producers, exactly as a run would |
| `obelix workflow compose <ref> [--json] [--source S]` | Resolve a composed workflow into its final executable step list and post-composition gates |

Run a declared workflow with `--workflow`:

```sh
obelix run start --workflow quick-review --goal "review the onboarding flow"
obelix run start --workflow product-lifecycle@1.0.0 --goal "..."
```

The historical `obelix run start discovery` keeps running the default
built-in workflow; the two forms are mutually exclusive. A `user` or
`project` definition is untrusted data and is refused unless you reviewed it
and pass `--trust-workflow`:

```sh
obelix workflow show quick-review --raw   # review the exact YAML
obelix run start --workflow quick-review --trust-workflow --goal "..."
```

A built-in workflow that composes a user or project block is treated as
untrusted too: trust follows the definition, not the library that happens to
contain the top-level file.

### Progression

Each command executes **one step**: `run start` executes the first step,
`run resume <run-id>` executes the next one. A gated step stops in
`awaiting_approval` until a human decides it; a plain step stops in `pending`
after its checks pass. Multi-step workflows therefore advance with
`run start` followed by one `run resume` per remaining step (or an approval
decision, which advances the run and expects the next `run resume`). The
default built-in slice of four steps follows the same rule.

### Approvals

A step is gated when its declaration sets `approval.required: true` **or**
when its id or explicit `approval.category` names a category listed in
`execution.require_approval_for` (default: `architecture`, `scope_changes`,
`deployment`, `publishing`, `destructive_operations`). The second rule is
enforced by the engine, so a workflow cannot remove a system-imposed gate by
declaring `approval.required: false`; categories are compared with `-` and
`_` treated alike, and the id-derived category and the explicit field are
both considered.

Two kinds of gate exist:

- **post-execution** (`workflow_step`): the agent produces the deliverable,
  deterministic checks run, then a human validates the evidence. This is the
  ordinary gate for deliverables such as architecture or scope changes.
- **pre-execution** (`workflow_step_pre`): `deployment`, `publishing` and
  `destructive_operations` are authorized **before** the agent runs. While the
  approval is pending the run is `awaiting_approval`, no task exists and no
  agent process is launched. Approving queues the step; the next
  `run resume` executes it. The granted action is not asked again after the
  agent runs, so an irreversible action is never approved post hoc. A
  pre-approval authorizes the action, not its result: if the same step also
  declares a post-execution gate (`approval.required: true` or a criterion
  without a deterministic check), that gate still opens once the deliverable
  exists. Rejecting fails the run with the revision feedback, like any other
  gate.

A pre-approval covers only **its own** category. A step can claim several
categories at once — from its id (`deployment-architecture` claims
`deployment` and `architecture`) or from an explicit `approval.category` — and
each one keeps its own rule: `deployment` is authorized before the agent runs,
while the configured `architecture` category still requires a human to review
the deliverable afterwards. The run therefore passes through two decisions and
cannot reach `completed` until both are granted. A category that is both a
pre-execution action and listed in `require_approval_for` (the default
`deployment`) is authorized exactly once, before execution, and is never asked
again after the fact.

These action categories are fixed engine policy: they do not depend on
`require_approval_for` and a definition cannot opt out. The category is still
declared metadata — a trusted definition could mislabel its own step — which
is why non-built-in definitions require `--trust-workflow` and should be
reviewed first.

### Effective gates in inspection

`workflow show`, `workflow inspect` and `workflow compose` display the gates
the engine will actually enforce, not only the declaration. Presentation and
enforcement share one read-only policy package (`internal/workflowpolicy`), so
the two cannot drift into separate rule sets. Each gate is labelled with its
timing and reason:

- `pre-approval (protected action "deployment")` — authorized before the
  agent runs;
- `post-review (declared)` — `approval.required: true`;
- `post-review (unchecked criterion "...")` — a criterion only a human can
  verify;
- `post-review (protected categories "architecture", "scope_changes")` — the
  categories protected by `execution.require_approval_for` after execution.
  A step claiming several configured categories still gets **one** review, but
  every applicable category is listed, so no gate is hidden behind the first
  one.

A granted pre-approval covers the post gate of its own category and no other: a
different configured category, a declared approval or an unchecked criterion on
the same step still opens a separate post-execution review. `compose` evaluates
the final, possibly namespaced steps, so it reports post-composition gates.
`workflow show --raw` stays declaration-only. `--json` adds an additive
`effective_gates` array keyed by step with the same phase/source/category/
criterion data, plus `pre_categories` and `post_categories` listing every
applicable category. Inspection never creates an approval, mutates a run or
starts an agent.

### Project isolation of run and approval commands

Each run and approval belongs to the project that created it. `run show`,
`run cancel`, `approvals show`, `approvals approve` and `approvals reject`
resolve the record **inside the active project** before doing anything else.
An identifier from another project is reported exactly like a missing one
(`not found: run "..."` / `not found: approval "..."`), revealing neither its
existence nor its name, path, status or contents, and a failed lookup mutates
nothing — no status change, no evidence promotion, no event. `run resume`
already applied the same ownership rule and keeps its existing message. This
is application-level isolation over one local database, not a multi-tenant
security boundary: anyone with access to the database file can still read it.

Listing is scoped the same way: `run list` and `approvals list` require an
active project and fail with `workspace not initialized in this directory (or
any parent)` when run outside one. There is deliberately no global
`approvals list` view — a project-less listing would expose every project's
subject lines, ids and decisions.

### Upgrading from 0.5.0

The mixed-category rule is decided when a step finishes, not when a run starts,
so an existing run is not grandfathered into the old, looser behavior. A run a
0.5.0 binary started on such a step (`deployment-architecture`, or a
`deployment` step with `approval.category: architecture`) asks for the
post-execution review when resumed under 0.5.1 — the review 0.5.0 skipped.
That is a tightening only: a run already approved and completed under 0.5.0
stays completed, and — as long as `execution.require_approval_for` is left
alone — no run loses a gate it had. Resume it and grant the
review to finish. Definitions, snapshots, schema v5 and evidence are
unchanged.

## Snapshot semantics

When a run starts, the fully resolved definition is serialised and stored in
the `workflows` row that the run references. The engine always executes that
snapshot:

- editing or deleting a YAML file never rewrites a run already in flight;
- `run resume` reads the persisted snapshot, so a run finishes under the
  definition it started with, even after an upgrade;
- runs created by v0.3/v0.4 keep their own persisted definitions and behave
  exactly as before — no definition rewrite is needed to keep them working
  (schema v5 only adds indexes over the per-run snapshots).

The snapshot covers the definition only. Approval *policy* is not snapshotted:
`execution.require_approval_for` is read from the active configuration each
time a gate is evaluated, and the post-execution gate is decided when the step
finishes. Changing that setting while a run is unfinished therefore changes
which reviews the run needs when it resumes — adding a category can require a
new review, removing one can drop a review the run would otherwise have asked
for. The fixed pre-execution categories (`deployment`, `publishing`,
`destructive_operations`) are not affected: they are always authorized before
the agent runs. This behaviour is pre-existing — v0.5.0 evaluates gates the
same way — and is not a v0.5.1 regression.

The `run.started` event records the snapshot's id, version and source for
traceability.

## What this does and does not guarantee

The guarantees above are structural and worth stating precisely:

- **Guaranteed.** A definition cannot execute code, add a shell command, run
  steps in parallel, change `execution.*` policy, or skip an approval the
  engine imposes. It cannot leave the closed sets the schema offers. Every
  definition is validated and bounded before a run row exists, resolution is
  deterministic, files are regular and non-world-writable, and each run
  executes an immutable snapshot.
- **Guaranteed for irreversible actions.** A step claiming `deployment`,
  `publishing` or `destructive_operations` is authorized before any task or
  agent process exists. That pre-approval is not a blank cheque: a declared
  post-execution gate, an unchecked criterion or a *different* configured
  category claimed by the same step still requires a human decision on the
  result. Only the pre-authorized category itself is not reviewed twice.
- **Not guaranteed — category labelling.** The action categories are declared
  metadata. A *trusted* definition could describe a deployment as an ordinary
  step and keep only a post-execution gate. The engine mitigates this by
  deriving a category from the step id as well and by never letting a file
  *remove* a gate, but it cannot infer what an agent will actually do. This
  is the reason non-built-in definitions require review and
  `--trust-workflow`; the flag is an acknowledgement, not a sandbox.  The flag acknowledges workflow *content* only: it never authorizes
  an agent executable or a verification command, which require the
  separate global trusts (`agent.trust_project_agents`,
  `verification.trust_project_commands`) whenever they originate from
  the project configuration. Both trusts are global-only and default
  off: they are read exclusively from the user/global layer, never from
  a project-origin file, whatever path selected it (`--config`,
  `..`, a subdirectory, a copy, a symlink — including a symlink
  selected from outside the repository — or a hard link). Selecting a
  project file with `--config` keeps the global layer loaded. The same
  trusted-layer rule selects the evidence store (`storage.*`), the
  workspace location, the skill library (`gstack.*`, never discovered
  inside the audited repository) and the minimum approval policy
  (`execution.require_approval_for` is a union: projects may widen it,
  never narrow it).
- **Not guaranteed — semantic quality.** Checks verify an artifact exists and
  that required headings are real, whole-line headings outside code fences.
  They do not read the prose, verify claims, or detect a plausible but wrong
  deliverable. Human approval remains the review mechanism.
- **Not guaranteed — agent containment.** Definition text reaches the agent as
  untrusted data, delimited, sanitized and bounded. The agent is a separate
  process with its own access; the mission text cannot command it, but nothing
  here sandboxes the agent itself. Containment of the agent is a separate
  concern from containment of the definition.
- **Not guaranteed — multi-tenant isolation.** Run and approval commands are
  scoped to the active project, so identifiers from another project behave like
  missing ones. This is application-level ownership over one local SQLite
  database, not encryption or an OS security boundary: a user who can read the
  database file can read every project. It also cannot attest that a step
  labelled ordinary truly is ordinary; see *category labelling* above.

## Resolution cost and determinism

Resolution is bounded and repeatable. One `Discover()` snapshot is taken per
resolution and reused for every block, compiled blocks are memoized by
`(source, id, version)`, and a global budget (`MaxResolveCalls = 512`) stops a
pathological fan-out before it starts. Semver components are compared as
strings, so a nine-digit component can never overflow a comparison. Because
the same snapshot drives `list`, `inspect`, `show --raw`, `compose` and a run,
the definition reported by inspection is the definition that starts.
