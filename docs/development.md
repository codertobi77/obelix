# Development

## Setup

1. Install Go 1.26+ (no sudo needed):

   ```sh
   sh scripts/install-go.sh
   ```

   or use your own toolchain. Then make sure `go` is on PATH
   (`export PATH="$HOME/.local/go/bin:$PATH"`).

2. Fetch module dependencies:

   ```sh
   go mod tidy
   ```

## Build, test, lint

```sh
make build   # bin/obelix (version stamped via -ldflags)
make test    # go test ./...
make lint    # go vet ./... + gofmt check
make fmt     # gofmt -w .
make run     # build then run
make clean   # remove bin/
```

## Layout conventions

- `cmd/obelix` stays minimal: `main` only calls `cli.Run`.
- `internal/` holds all business code; nothing is exported publicly yet, hence
  no `pkg/`.
- New cross-cutting primitives (IDs, time) go to `internal/core`.
- New persisted entities: add the struct in `internal/storage/entities.go`, the
  repository in a dedicated file, and — for schema changes — a **new** migration
  entry in `migrations` (never edit an applied migration).
- CLI commands live in `internal/cli`; anything reusable by `doctor`/`status`
  goes through `internal/cli/diagnostics.go` collectors.

## Testing guidelines

- Tests use the standard library (`testing`) only.
- Tests must not require network, a real gstack installation, or a real agent:
  use `t.TempDir()` fixtures for gstack trees and fake agent shell scripts
  (success, failure, timeout, echo-only) for the orchestration path.
- CLI tests isolate the environment with `t.Setenv("HOME", …)` and `t.Chdir`.
- The orchestration vertical slice (`internal/cli/run_test.go`,
  `TestVerticalSlice`) runs the whole Discovery→Specification path with two
  human approvals against a fixture gstack and a fake agent.
- Run everything before pushing: `go vet ./... && gofmt -l . && go test ./...`.

## Migrations

Each entry of `internal/storage/migrations.migrations` is a `Version` plus an
ordered list of SQL statements executed in one transaction. To evolve the schema:

1. append a new `migration` with the next version number,
2. write plain SQLite DDL (no `IF NOT EXISTS` needed inside a version),
3. extend `storage_test.go` with a test covering the new tables or columns.

## Releasing (outline)

`make build` stamps `Version`, `Commit` and `BuildDate` through `-ldflags` on
`internal/app`. Tags drive releases; CI (`.github/workflows/ci.yml`) builds,
vets and tests on every push and pull request.

The single source of truth is the `VERSION` file at the repository root.
The `Makefile` stamps that value, `internal/app.Version` carries the same
default for a plain `go build`, and a test keeps them (and
`configs/default.yaml`) in agreement. Bump `VERSION` when preparing a
release, then confirm `make build && ./bin/obelix version` reports the new
version. An explicit `make build VERSION=x.y.z` still overrides it.
