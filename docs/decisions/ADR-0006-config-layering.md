# ADR-0006: Layered YAML configuration without plaintext secrets

- Status: accepted
- Date: 2026-11-28

## Context

Configuration must be simple to read and edit by hand, overridable per project,
and safe to display and log.

## Decision

- YAML configuration layered by increasing precedence: built-in defaults ←
  global file (`~/.obelix/config.yaml`, overridable with `--config`) ← project
  file (nearest `.obelix/config.yaml` walking up from the current directory).
- Files are decoded with known-fields checking: typos fail loudly with the
  file path and line.
- Validation reports **all** violations at once, with field-level messages.
- `~` expansion happens after validation; validation never rejects home-relative
  paths.
- No secret-bearing fields exist in v0.1; redaction is enforced **by contract**
  (`Redacted()` masks any string field whose YAML key matches a secret
  fragment) so future fields are covered automatically. Secrets never go into
  configuration files or logs.

## Consequences

- `obelix config` can always be printed safely.
- Empty or comment-only configuration files are valid (no configuration to apply).
