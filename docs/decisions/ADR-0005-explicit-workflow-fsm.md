# ADR-0005: Explicit workflow state machine — agents cannot declare completion

- Status: accepted
- Date: 2026-11-28

## Context

An agent saying "I'm done" is not completion. Workflow steps must not advance
on agent claims, and strategic steps must not pass without a human decision.

## Decision

- The lifecycle is an **explicit, linear state machine**
  (Discovery → Specification → Design → Architecture → Development →
  Quality Assurance → Security Review → Delivery → Retrospective).
- Advancing a step requires, in order: the run not suspended, the human
  approval recorded when the step requires one, and one evidence entry per
  exit criterion.
- Evidence recording is a structured input (`RecordEvidence`); its **real
  verification** is delegated to a later verification mechanism — an agent can
  provide evidence, never certify it.
- Suspension/resume preserves the active step; completed runs are frozen.

## Consequences

- The engine is small, deterministic and fully testable today.
- Verification gates (tests, linters, review artifacts) are the natural v0.2
  extension point and will plug into `CanAdvance`.
