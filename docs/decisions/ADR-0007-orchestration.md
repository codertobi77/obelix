# ADR-0007: Orchestration engine, step approvals and evidence

- Status: accepted
- Date: 2026-11-28

## Context

v0.1 delivered the structures (workflow FSM, approval service, artifacts,
events) but nothing executed a mission. v0.3 must run the first real
vertical path — Discovery → Specification — with verifiable deliverables,
human validation and crash-safe persistence.

## Decision

1. **Run granularity.** One run covers the Discovery→Specification slice
   (derived from the standard lifecycle, single source of truth). Steps
   execute one at a time: `run start discovery` executes the first step;
   after its approval the run advances and waits in `pending`;
   `run resume` executes the next step. Completing the slice completes
   the run.
2. **Step gates are definition-driven.** A step flagged
   `RequireApproval` always gets a human approval (`workflow_step` kind),
   independently of `execution.require_approval_for`, which stays the
   policy for non-step approvals. v0.3 gates discovery and specification
   ("validation of the brief" and "validation of the scope").
3. **Evidence is separated from claims.** Each exit criterion is either
   checked deterministically (`artifact_exists` with required sections,
   evaluated against the artifacts of the run) or validated by a human.
   Statuses: `passed`, `failed`, `pending_human_review`. A failed check
   fails the attempt and **never reaches approval**: a human decision can
   only promote `pending_human_review` criteria, never a failed check.
4. **Atomicity and idempotence.** Every state transition commits in one
   transaction (run, task, evidence, approval, events). Run updates carry
   the expected status (compare-and-swap) and the approval decision is
   guarded by `status='pending'` in SQL: a decision can never advance a
   workflow twice.
5. **Recovery.** Each execution attempt takes a per-run flock and a
   global execution flock (sequential machine-wide), plus a persisted
   owner token and PID. The kernel releases flocks on process death, so
   PID reuse cannot fool recovery. A run found `running` with a free lock
   is reconciled to `interrupted` (uncertainty recorded) and only an
   explicit `run resume` re-executes the step; a new attempt supersedes
   the previous artifacts and evidence. Agent side effects on the project
   filesystem are not rollbackable — ΦBelix is not a sandbox.
6. **Mission context is bounded.** The agent receives a deterministic
   markdown mission (project identity, goal, step, department role, skill
   instructions capped at 16 KiB, expected deliverable, criteria with
   their verification mechanism, revision feedback, ≤15 progress facts).
   The agent's output is untrusted data: it is stored as an artifact and
   verified, never executed.

## Consequences

- The vertical path is fully real: no simulated transitions.
- Additional steps and check kinds are additive changes.
- Parallel execution is explicitly refused in v0.3
  (`execution.max_parallel_tasks > 1`).
- Non-unix platforms cannot lock: the engine refuses to execute rather
  than running unguarded.
