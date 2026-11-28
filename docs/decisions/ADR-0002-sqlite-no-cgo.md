# ADR-0002: SQLite without CGo via modernc.org/sqlite

- Status: accepted
- Date: 2026-11-28

## Context

ΦBelix needs durable local state (projects, runs, tasks, approvals, artifacts,
events) and must compile without toolchain prerequisites: requiring CGo would
force a C compiler on every contributor and every build machine, and would
complicate cross-compilation.

## Decision

Use **modernc.org/sqlite**, a pure-Go SQLite implementation, as the only
storage driver. The database keeps metadata and references; large content stays
on disk inside the project directory. Schema evolution uses versioned migrations
applied transactionally (`schema_migrations`).

## Consequences

- `go build` works with a plain Go toolchain, no C compiler.
- The dependency tree is larger than mattn/go-sqlite3, but the build stays
  portable.
- SQLite runs with `foreign_keys=ON`, `busy_timeout` and WAL; one connection at
  a time matches the sequential-by-default execution model.
