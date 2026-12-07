# ADR-0009: Declarative workflows — untrusted YAML compiled to the existing engine

- Status: accepted
- Date: 2026-12-03

## Context

Through v0.4 the executed lifecycle was fixed in Go: `workflow.Standard()`
held nine steps, `workflow.DiscoveryToArchitecture()` derived the four-step
slice the engine ran, and adding or changing a step meant changing code and
rebuilding. Users asked to describe their own multi-step processes without
forking ΦBelix, and to run them with the guarantees already in place:
sequential execution, deterministic checks, human approvals, evidence,
artifacts, recovery.

Two pressures pull against each other. On one hand a workflow file must be
able to express real structure (departments, skills, deliverables, checks,
dependencies, references to earlier work). On the other it is a file on
disk — potentially hostile — and must never become an execution surface that
bypasses the engine's rules.

## Decision

1. **Declarations are data, compiled to the existing model.** A YAML file is
   parsed, validated and compiled into the same `workflow.Definition` the
   Go adapter produces (`internal/workflowdef`). The engine, the FSM, tasks,
   evidence, approvals, artifacts, locks and recovery are untouched and
   never learn where a definition came from.
2. **Strict schema, no execution affordances.** The schema is closed (unknown
   fields are rejected), `apiVersion`/`kind` are fixed, departments and
   check kinds are a closed set, and there is no field for commands,
   scripts, shell, parallelism, retries or policy. A definition cannot name
   an executable, change security policy or bypass an approval.
3. **Three libraries, explicit resolution.** `builtin` (embedded), `user`
   (`~/.obelix/workflows/`) and `project` (`<project>/.obelix/workflows/`),
   reading both `*.yaml` and `*.yml`. Project discovery stops at the VCS root
   (and refuses a symlinked or world-writable `.obelix`), so a workflow from
   another checkout is never picked up. References are `id` or `id@version`;
   unpinned references take the latest version within one source, while the
   same id/version in several sources or different versions across sources is
   an ambiguity and is refused — a project file can never silently shadow a
   built-in. Files are re-read on each resolution so edits are picked up by
   new runs; one resolution captures a single discovery snapshot, memoizes the
   compiled blocks and runs under a bounded resolution budget, so composed
   fan-out cannot explode the work.
4. **Validation is total and reported at once.** Schema, identity, step
   uniqueness, dependency ordering, upstream producers, department and check
   consistency, namespace syntax, and explicit resource limits (file size,
   step/check/dep/compose counts, composition depth, name/criterion/section/
   context lengths, semver component width) are checked together. Only
   regular files are read: the loader opens with `O_NOFOLLOW` and re-checks
   the descriptor, so a symlink or a path swapped after discovery is refused.
   `workflow validate` runs the same compilation as a start, expanding compose
   blocks and verifying upstream producers, so a file it accepts can run.
5. **Composition is deterministic concatenation.** `compose` blocks are
   resolved recursively (cycle- and depth-guarded via the resolver) and the
   resulting steps are concatenated in declaration order, with each block's
   first step linked to the previous block's last step. Duplicate step ids
   across blocks are refused unless a block declares a `namespace`, which
   prefixes its step ids and rewrites its internal `dependsOn` references.
   Upstream producers are verified on the fully assembled workflow, so a block
   may consume an earlier block's deliverable.
6. **Every run owns an immutable snapshot.** On start, the resolved
   definition is serialised into the `workflows` row the run references.
   `run resume` and approval decisions always read that snapshot: editing a
   YAML file never rewrites a run in flight, and runs keep working across
   upgrades. No definition rewrite was required — v0.3/v0.4 runs already
   stored their definition as JSON and are read unchanged. Schema v5 only
   adds indexes over the per-run `workflows` snapshots (by `created_at` and
   by `project_id, name`); because one row is written per run, that second
   index is deliberately non-unique.
7. **Optional skills degrade safely.** A step may mark a skill
   `required: false`; when the skill cannot be resolved the step runs on its
   department role instead of failing fast. Required skills keep the v0.3
   behaviour (fail with a hint, `--no-skill` to override).
8. **Protected categories keep their gate.** The engine gates a step when the
   declaration asks for it *or* when the step id or its explicit
   `approval.category` names a category in `execution.require_approval_for`
   (hyphens and underscores are normalized; both signals are considered, so
   the explicit field can add a gate but never remove the id-derived one). A
   definition cannot remove a system-imposed approval with
   `approval.required: false`; the gate is applied by the engine, not trusted
   from the file. Action categories (`deployment`, `publishing`,
   `destructive_operations`) are authorized **before** the agent runs with a
   distinct `workflow_step_pre` approval: no task, process or deliverable
   exists while it is pending. The pre-approval authorizes the action, not its
   result: a step that also declares a post-execution gate or an unchecked
   criterion still opens that gate after execution. This is fixed engine
   policy, not configuration.
9. **Checks are structural, not rhetorical.** `markdown_sections` compiles to
   required headings that must occupy the whole line: prose echoing the
   requirements, a longer heading, or a different heading level does not
   satisfy the check, and headings quoted inside a fenced code block are
   ignored. The guarantee remains artifact + readable file + exact headings,
   never a semantic review of the prose.
10. **Definition text crosses a trust boundary.** Step names, descriptions,
   context and exit criteria are rendered inside a nonce-like untrusted-data
   block, sanitized (control characters and the block delimiters are
   neutralized) and bounded. Because that text still reaches the agent as
   data, a `user` or `project` definition — or a built-in composed from one —
   is refused at run start unless the operator reviewed it and passed
   `--trust-workflow`. Trust is a per-run acknowledgement, not a property
   stored in the file.

## Consequences

- Users can define, version, compose and run their own workflows without
  changing Go code, while every existing guarantee still applies.
- The built-in lifecycle becomes dogfood: it is shipped as a declarative
  YAML definition and compiles to the exact steps the Go adapter produced.
- The blast radius of a definition is bounded by construction: it selects
  from closed sets and cannot express an operation the engine does not
  already perform. Its free text can still influence the agent as untrusted
  reference data, which is why non-builtin definitions require an explicit
  per-run trust acknowledgement.
- A malformed or ambiguous definition fails before any run row is created,
  with every violation listed, rather than mid-execution.
- The declaration language will grow by adding check kinds and fields, never
  by adding execution hooks — richer validators are new mechanisms in
  `internal/evidence`, not new powers in the file.

## Limits we accept

Being explicit about what this decision does *not* buy:

- **Declared categories are metadata, not detection.** A trusted definition
  can label a deployment as an ordinary step; the engine derives a second
  category from the step id and refuses to let a file remove a gate, but it
  cannot know what the agent will actually run. `--trust-workflow` is an
  acknowledgement of that residual risk, not a sandbox.
- **Checks are structural.** Evidence proves an artifact exists and that
  required headings are whole-line headings outside code fences. It does not
  read the prose or judge correctness; human approval stays the review step.
- **The agent is not contained here.** Definition text is delimited, sanitized
  and bounded so it cannot command the agent through the mission, but the
  agent is a separate process with its own access. Sandboxing the agent is out
  of scope for this ADR.
- **Discovery reads the filesystem.** A project library is bounded to the VCS
  root and refuses symlinked or world-writable markers and files, but a
  trusted local user can still place a definition in their own user library;
  that is why the trust flag is per run rather than stored.
