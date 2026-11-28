# ADR-0001: Modular monolith in Go, single binary

- Status: accepted
- Date: 2026-11-28

## Context

Obelix must be a terminal tool an individual developer can install and run
anywhere, while still organizing work like an agency. A microservice setup or a
client/server split would violate the local-first constraint.

## Decision

Build Obelix as a **modular monolith**: one Go binary, strict package
boundaries under `internal/`, dependency direction always downward
(`cmd → cli → app → services → storage/core`). There is no `pkg/` in v0.1
because nothing is intended for external import yet; introducing one later is
cheap, removing accidental public API is not.

## Consequences

- Easy distribution (single binary) and simple onboarding.
- Refactoring across modules stays possible, but package boundaries are
  enforced through import rules and code review.
- The `app` package is the only place allowed to wire services together.
