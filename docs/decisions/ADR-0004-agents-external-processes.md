# ADR-0004: Provider-agnostic agents as hardened external processes

- Status: accepted
- Date: 2026-11-28

## Context

Coding agents differ in CLI conventions and capabilities. Obelix must not be
built around one vendor, must never run models in-process, and must not hand
user data to a shell.

## Decision

- Define `agent.Agent` (Name, Capabilities, Detect, Execute) as the only
  contract; adapters declare their communication mode explicitly.
- v0.1 ships the `generic` adapter: instruction on stdin, or as the final
  argument when the configured argument list contains `{instruction}`.
- Executables are resolved with `exec.LookPath` and started with
  `os/exec` using **separate arguments — no shell**.
- Guards: bounded timeout with clean termination, stdout/stderr capped at
  1 MiB with truncation flags, environment allowlist for children,
  validated working directory, non-zero exits returned as data.
- Obelix is not a sandbox: it applies limits and hygiene without claiming
  perfect isolation.

## Consequences

- Any CLI agent can be integrated by configuration today; richer adapters
  (native session protocols) can be added without touching callers.
- Tests use real system executables; no AI installation is required.
- Some agents may need a dedicated adapter to expose their full protocol.
