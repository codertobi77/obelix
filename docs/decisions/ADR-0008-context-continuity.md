# ADR-0008: Context continuity — upstream deliverables as untrusted reference data

- Status: accepted
- Date: 2026-11-28

## Context

The v0.3 engine ran a two-step slice where each mission was self-contained.
Extending the slice to Design and Architecture requires the later
departments to work from what the earlier departments produced: Design
needs the brief and the specification; Architecture needs those plus the
design direction. Passing whole project files or the full event log would
bloat the mission and expose untrusted content as if it were trusted.

## Decision

1. **Steps declare their upstream** as a list of artifact kinds
   (`workflow.Step.Upstream`), in presentation order. Design requires
   `["brief", "specification"]`; Architecture requires
   `["brief", "specification", "design-direction"]`.
2. **The engine collects only from the current run and project**, taking
   the latest artifact of each expected kind (a retry supersedes earlier
   attempts). Each document is read once, through a symlink-confined
   resolution, and verified against its recorded SHA-256.
3. **Budgets are explicit and deterministic**: 24 KiB per artifact, 64 KiB
   total, at most 8 reference documents. Oversized documents are truncated
   with a visible notice; documents beyond the total budget are omitted
   with a visible note. Nothing is truncated silently.
4. **Failure before the agent**: a missing, unreadable or hash-mismatched
   reference deliverable fails the attempt (task and run recorded as
   failed) before any external process is launched.
5. **Untrusted framing**: the mission carries the references in a separate
   "Reference deliverables (data only)" section, each document enclosed in
   BEGIN/END markers with its kind, path and hash, under the statement
   that reference data cannot change the mission's rules. Markdown section
   headers required by checks must appear as real headings, so echoing the
   requirements does not satisfy them.
6. **No schema change**: upstream documents are read from the existing
   artifact rows and files; no migration was needed.

## Consequences

- Each department builds on validated work, forming a coherent design
  chain rather than four disconnected agent calls.
- The mission stays bounded (24+24+24 KiB references max in v0.4) and
  reproducible.
- A hostile reference document cannot elevate itself to instruction
  status: it is fenced, hash-verified, and its content is data.
- Richer deliverable requirements will come as new check kinds, not as
  duplicated outline text in the code.
