package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/obelix-agency/obelix/internal/core"
)

// migration is a single schema version, expressed as an ordered list of
// SQL statements applied inside one transaction.
type migration struct {
	Version int
	Stmts   []string
}

// migrations lists all schema versions in order. Never edit an applied
// migration; append a new one instead.
var migrations = []migration{
	{
		Version: 1,
		Stmts: []string{
			`CREATE TABLE projects (
				id          TEXT PRIMARY KEY,
				name        TEXT NOT NULL,
				root_path   TEXT NOT NULL UNIQUE,
				description TEXT NOT NULL DEFAULT '',
				created_at  TEXT NOT NULL,
				updated_at  TEXT NOT NULL
			)`,
			`CREATE TABLE agents (
				id               TEXT PRIMARY KEY,
				name             TEXT NOT NULL UNIQUE,
				provider         TEXT NOT NULL,
				executable       TEXT NOT NULL,
				arguments         TEXT NOT NULL DEFAULT '[]',
				detected_version TEXT NOT NULL DEFAULT '',
				status           TEXT NOT NULL DEFAULT 'unknown',
				created_at       TEXT NOT NULL,
				updated_at       TEXT NOT NULL
			)`,
			`CREATE TABLE workflows (
				id         TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id),
				name       TEXT NOT NULL,
				definition TEXT NOT NULL DEFAULT '{}',
				created_at TEXT NOT NULL
			)`,
			`CREATE TABLE workflow_runs (
				id           TEXT PRIMARY KEY,
				workflow_id  TEXT NOT NULL REFERENCES workflows(id),
				project_id   TEXT NOT NULL REFERENCES projects(id),
				current_state TEXT NOT NULL,
				status       TEXT NOT NULL,
				started_at   TEXT NOT NULL,
				updated_at   TEXT NOT NULL
			)`,
			`CREATE TABLE tasks (
				id            TEXT PRIMARY KEY,
				run_id        TEXT NOT NULL REFERENCES workflow_runs(id),
				step          TEXT NOT NULL,
				department_id TEXT NOT NULL DEFAULT '',
				skill_ref     TEXT NOT NULL DEFAULT '',
				agent_id      TEXT NOT NULL DEFAULT '',
				title         TEXT NOT NULL,
				status        TEXT NOT NULL,
				output_ref    TEXT NOT NULL DEFAULT '',
				created_at    TEXT NOT NULL,
				updated_at    TEXT NOT NULL
			)`,
			`CREATE TABLE approvals (
				id         TEXT PRIMARY KEY,
				project_id TEXT NOT NULL DEFAULT '',
				run_id     TEXT NOT NULL DEFAULT '',
				kind       TEXT NOT NULL,
				subject    TEXT NOT NULL,
				reason     TEXT NOT NULL DEFAULT '',
				status     TEXT NOT NULL,
				decided_by TEXT NOT NULL DEFAULT '',
				decided_at TEXT NOT NULL DEFAULT '',
				note       TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL
			)`,
			`CREATE TABLE artifacts (
				id         TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id),
				run_id     TEXT NOT NULL DEFAULT '',
				task_id    TEXT NOT NULL DEFAULT '',
				kind       TEXT NOT NULL,
				path       TEXT NOT NULL,
				sha256     TEXT NOT NULL,
				size_bytes INTEGER NOT NULL,
				created_at TEXT NOT NULL
			)`,
			`CREATE TABLE events (
				id          INTEGER PRIMARY KEY AUTOINCREMENT,
				occurred_at TEXT NOT NULL,
				project_id TEXT NOT NULL DEFAULT '',
				actor      TEXT NOT NULL,
				kind       TEXT NOT NULL,
				subject    TEXT NOT NULL,
				payload    TEXT NOT NULL DEFAULT '{}'
			)`,
			`CREATE INDEX idx_workflows_project ON workflows(project_id)`,
			`CREATE INDEX idx_runs_project ON workflow_runs(project_id)`,
			`CREATE INDEX idx_tasks_run ON tasks(run_id)`,
			`CREATE INDEX idx_approvals_project ON approvals(project_id)`,
			`CREATE INDEX idx_artifacts_project ON artifacts(project_id)`,
			`CREATE INDEX idx_events_project ON events(project_id)`,
		},
	},
	{
		// Version 2 adds a maintained counter for the append-only event
		// log so status reads never scan the whole table.
		Version: 2,
		Stmts: []string{
			`CREATE TABLE stats (
				key   TEXT PRIMARY KEY,
				value INTEGER NOT NULL DEFAULT 0
			)`,
			`INSERT INTO stats (key, value) SELECT 'events', COUNT(*) FROM events`,
			`CREATE TRIGGER events_count_insert AFTER INSERT ON events
			 BEGIN
				 UPDATE stats SET value = value + 1 WHERE key = 'events';
			 END`,
		},
	},
	{
		// Version 3 supports the orchestration engine: run execution
		// tracking (owner token, pid, error, revision feedback, finish
		// time, run options) and persisted evidence for exit criteria.
		Version: 3,
		Stmts: []string{
			`ALTER TABLE workflow_runs ADD COLUMN owner_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE workflow_runs ADD COLUMN pid INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE workflow_runs ADD COLUMN error TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE workflow_runs ADD COLUMN feedback TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE workflow_runs ADD COLUMN finished_at TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE workflow_runs ADD COLUMN options TEXT NOT NULL DEFAULT '{}'`,
			`CREATE TABLE evidence (
				id         TEXT PRIMARY KEY,
				run_id     TEXT NOT NULL REFERENCES workflow_runs(id),
				state      TEXT NOT NULL,
				criterion  TEXT NOT NULL,
				mechanism  TEXT NOT NULL,
				status     TEXT NOT NULL,
				detail     TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL DEFAULT ''
			)`,
			`CREATE INDEX idx_evidence_run ON evidence(run_id)`,
		},
	},
	{
		// Version 4 attaches each workflow-step approval to the step it
		// validates, so approvals keep displaying the right evidence even
		// after the workflow has moved on.
		Version: 4,
		Stmts: []string{
			`ALTER TABLE approvals ADD COLUMN step TEXT NOT NULL DEFAULT ''`,
		},
	},
	{
		// Version 5 indexes the per-run workflow snapshots: retention and
		// project/name lookups no longer scan the table. The (project_id,
		// name) index is deliberately non-unique: every run owns its own
		// immutable snapshot row, so names repeat by design.
		Version: 5,
		Stmts: []string{
			`CREATE INDEX idx_workflows_created ON workflows(created_at)`,
			`CREATE INDEX idx_workflows_project_name ON workflows(project_id, name)`,
		},
	},
	{
		// Version 6 introduces the agent runtime: persisted execution
		// attempts, the declarative agent specification (non-secret
		// projection only) and the attempt attached to a task.
		Version: 6,
		Stmts: []string{
			`ALTER TABLE agents ADD COLUMN config TEXT NOT NULL DEFAULT '{}'`,
			`ALTER TABLE agents ADD COLUMN departments TEXT NOT NULL DEFAULT '[]'`,
			`ALTER TABLE agents ADD COLUMN capabilities TEXT NOT NULL DEFAULT '{}'`,
			`ALTER TABLE agents ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1`,
			`ALTER TABLE agents ADD COLUMN last_detected_at TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE tasks ADD COLUMN attempt_id TEXT NOT NULL DEFAULT ''`,
			`CREATE TABLE execution_attempts (
				id          TEXT PRIMARY KEY,
				project_id  TEXT NOT NULL DEFAULT '',
				run_id      TEXT NOT NULL DEFAULT '',
				task_id     TEXT NOT NULL DEFAULT '',
				step        TEXT NOT NULL DEFAULT '',
				attempt     INTEGER NOT NULL DEFAULT 1,
				agent_id    TEXT NOT NULL DEFAULT '',
				provider    TEXT NOT NULL DEFAULT '',
				status      TEXT NOT NULL,
				exit_code   INTEGER NOT NULL DEFAULT 0,
				timed_out   INTEGER NOT NULL DEFAULT 0,
				cancelled   INTEGER NOT NULL DEFAULT 0,
				duration_ms INTEGER NOT NULL DEFAULT 0,
				stdout_path TEXT NOT NULL DEFAULT '',
				stderr_path TEXT NOT NULL DEFAULT '',
				error       TEXT NOT NULL DEFAULT '',
				route       TEXT NOT NULL DEFAULT '{}',
				detection   TEXT NOT NULL DEFAULT '{}',
				started_at  TEXT NOT NULL DEFAULT '',
				finished_at TEXT NOT NULL DEFAULT '',
				created_at  TEXT NOT NULL
			)`,
			`CREATE INDEX idx_attempts_run ON execution_attempts(run_id)`,
			`CREATE INDEX idx_attempts_task ON execution_attempts(task_id)`,
			`CREATE INDEX idx_attempts_agent ON execution_attempts(agent_id)`,
		},
	},
	{
		// Version 7 introduces development workspaces and change tracking:
		// the isolated working tree snapshot, the captured change set and
		// its per-file rows. Patches are stored as bounded text; content
		// itself never leaves the workspace except on an explicit export.
		Version: 7,
		Stmts: []string{
			`CREATE TABLE workspace_snapshots (
				id             TEXT PRIMARY KEY,
				project_id     TEXT NOT NULL,
				run_id         TEXT NOT NULL DEFAULT '',
				task_id        TEXT NOT NULL DEFAULT '',
				attempt_id     TEXT NOT NULL DEFAULT '',
				step           TEXT NOT NULL DEFAULT '',
				mode           TEXT NOT NULL,
				path           TEXT NOT NULL DEFAULT '',
				base_ref       TEXT NOT NULL DEFAULT '',
				branch         TEXT NOT NULL DEFAULT '',
				status         TEXT NOT NULL DEFAULT '',
				files          INTEGER NOT NULL DEFAULT 0,
				bytes          INTEGER NOT NULL DEFAULT 0,
				inventory_hash TEXT NOT NULL DEFAULT '',
				created_at     TEXT NOT NULL
			)`,
			`CREATE INDEX idx_workspaces_run ON workspace_snapshots(run_id)`,
			`CREATE INDEX idx_workspaces_project ON workspace_snapshots(project_id)`,
			`CREATE TABLE change_sets (
				id             TEXT PRIMARY KEY,
				project_id     TEXT NOT NULL,
				run_id         TEXT NOT NULL DEFAULT '',
				task_id        TEXT NOT NULL DEFAULT '',
				attempt_id     TEXT NOT NULL DEFAULT '',
				step           TEXT NOT NULL DEFAULT '',
				workspace_id   TEXT NOT NULL DEFAULT '',
				agent_id       TEXT NOT NULL DEFAULT '',
				status         TEXT NOT NULL,
				files_added    INTEGER NOT NULL DEFAULT 0,
				files_modified INTEGER NOT NULL DEFAULT 0,
				files_deleted  INTEGER NOT NULL DEFAULT 0,
				files_renamed  INTEGER NOT NULL DEFAULT 0,
				patch_sha256   TEXT NOT NULL DEFAULT '',
				patch          TEXT NOT NULL DEFAULT '',
				findings       TEXT NOT NULL DEFAULT '[]',
				created_at     TEXT NOT NULL
			)`,
			`CREATE INDEX idx_changesets_run ON change_sets(run_id)`,
			`CREATE INDEX idx_changesets_task ON change_sets(task_id)`,
			`CREATE INDEX idx_changesets_workspace ON change_sets(workspace_id)`,
			`CREATE TABLE changed_files (
				id              TEXT PRIMARY KEY,
				change_set_id   TEXT NOT NULL,
				path            TEXT NOT NULL,
				previous_path   TEXT NOT NULL DEFAULT '',
				status          TEXT NOT NULL,
				binary          INTEGER NOT NULL DEFAULT 0,
				mode            TEXT NOT NULL DEFAULT '',
				size            INTEGER NOT NULL DEFAULT 0,
				sha256          TEXT NOT NULL DEFAULT '',
				previous_sha256 TEXT NOT NULL DEFAULT '',
				patch           TEXT NOT NULL DEFAULT '',
				note            TEXT NOT NULL DEFAULT '',
				created_at      TEXT NOT NULL
			)`,
			`CREATE INDEX idx_changedfiles_set ON changed_files(change_set_id)`,
		},
	},
	{
		// Version 8 introduces the verification runtime: one row per
		// verification campaign and one row per checker result. Bounded
		// details and output are stored as text; no secret is persisted.
		Version: 8,
		Stmts: []string{
			`CREATE TABLE verification_runs (
				id              TEXT PRIMARY KEY,
				project_id      TEXT NOT NULL,
				run_id          TEXT NOT NULL DEFAULT '',
				task_id         TEXT NOT NULL DEFAULT '',
				attempt_id      TEXT NOT NULL DEFAULT '',
				change_set_id   TEXT NOT NULL DEFAULT '',
				step            TEXT NOT NULL DEFAULT '',
				status          TEXT NOT NULL,
				required_failed INTEGER NOT NULL DEFAULT 0,
				checks          INTEGER NOT NULL DEFAULT 0,
				started_at      TEXT NOT NULL DEFAULT '',
				finished_at     TEXT NOT NULL DEFAULT '',
				created_at      TEXT NOT NULL
			)`,
			`CREATE INDEX idx_verifications_run ON verification_runs(run_id)`,
			`CREATE INDEX idx_verifications_project ON verification_runs(project_id)`,
			`CREATE INDEX idx_verifications_changeset ON verification_runs(change_set_id)`,
			`CREATE TABLE checker_results (
				id              TEXT PRIMARY KEY,
				verification_id TEXT NOT NULL,
				check_id        TEXT NOT NULL DEFAULT '',
				type            TEXT NOT NULL,
				description     TEXT NOT NULL DEFAULT '',
				required        INTEGER NOT NULL DEFAULT 0,
				status          TEXT NOT NULL,
				summary         TEXT NOT NULL DEFAULT '',
				details         TEXT NOT NULL DEFAULT '[]',
				duration_ms     INTEGER NOT NULL DEFAULT 0,
				exit_code       INTEGER NOT NULL DEFAULT 0,
				command         TEXT NOT NULL DEFAULT '',
				output          TEXT NOT NULL DEFAULT '',
				error           TEXT NOT NULL DEFAULT '',
				created_at      TEXT NOT NULL
			)`,
			`CREATE INDEX idx_checkerresults_verification ON checker_results(verification_id)`,
		},
	},
	{
		// Version 9 generalizes artifacts: provenanced, multi-format,
		// integrity-checkable, with a manifest for multi-file artifacts.
		// Historical rows keep their defaults (markdown, unvalidated).
		Version: 9,
		Stmts: []string{
			`ALTER TABLE artifacts ADD COLUMN step TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE artifacts ADD COLUMN attempt_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE artifacts ADD COLUMN change_set_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE artifacts ADD COLUMN format TEXT NOT NULL DEFAULT 'markdown'`,
			`ALTER TABLE artifacts ADD COLUMN mime TEXT NOT NULL DEFAULT 'text/markdown'`,
			`ALTER TABLE artifacts ADD COLUMN provenance TEXT NOT NULL DEFAULT '{}'`,
			`ALTER TABLE artifacts ADD COLUMN validation TEXT NOT NULL DEFAULT 'unvalidated'`,
			`CREATE INDEX idx_artifacts_run ON artifacts(run_id)`,
			`CREATE INDEX idx_artifacts_kind ON artifacts(project_id, kind)`,
			`CREATE TABLE artifact_manifests (
				id         TEXT PRIMARY KEY,
				project_id TEXT NOT NULL,
				run_id     TEXT NOT NULL DEFAULT '',
				name       TEXT NOT NULL,
				path       TEXT NOT NULL,
				sha256     TEXT NOT NULL,
				file_count INTEGER NOT NULL DEFAULT 0,
				size_bytes INTEGER NOT NULL DEFAULT 0,
				created_at TEXT NOT NULL
			)`,
			`CREATE INDEX idx_manifests_project ON artifact_manifests(project_id)`,
			`CREATE INDEX idx_manifests_run ON artifact_manifests(run_id)`,
			`CREATE TABLE artifact_manifest_files (
				id          TEXT PRIMARY KEY,
				manifest_id TEXT NOT NULL REFERENCES artifact_manifests(id) ON DELETE CASCADE,
				path        TEXT NOT NULL,
				sha256      TEXT NOT NULL,
				size_bytes  INTEGER NOT NULL DEFAULT 0,
				format      TEXT NOT NULL DEFAULT '',
				mime        TEXT NOT NULL DEFAULT ''
			)`,
			`CREATE INDEX idx_manifestfiles_manifest ON artifact_manifest_files(manifest_id)`,
		},
	},
	{
		// Version 10 binds verification evidence to the exact change set
		// it inspected (phase, fingerprint, development attempt) and
		// records change-set/workspace integrity metadata. Historical
		// campaigns default to phase 'manual' with an empty fingerprint
		// so they remain consultable but never satisfy the strict
		// delivery gate.
		Version: 10,
		Stmts: []string{
			`ALTER TABLE verification_runs ADD COLUMN phase TEXT NOT NULL DEFAULT 'manual'`,
			`ALTER TABLE verification_runs ADD COLUMN change_set_hash TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE verification_runs ADD COLUMN development_attempt_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE change_sets ADD COLUMN patch_truncated INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE change_sets ADD COLUMN after_hash TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE workspace_snapshots ADD COLUMN state TEXT NOT NULL DEFAULT 'prepared'`,
			`CREATE INDEX idx_verifications_phase ON verification_runs(run_id, step, phase)`,
		},
	},
}

// Migrate applies all pending migrations in order, each inside a
// transaction. It is idempotent: already-applied versions are skipped. A
// database written by a newer binary is rejected with a clear error
// instead of failing later with opaque schema mismatches.
func (s *Store) Migrate() error {
	if s.base != nil {
		if err := checkSchemaObjects(s.base); err != nil {
			return err
		}
	}
	return s.migrateUpTo(len(migrations))
}

// migrateUpTo applies migrations up to and including the target version.
func (s *Store) migrateUpTo(target int) error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version    INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	var current sql.NullInt64
	if err := s.db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&current); err == nil && current.Valid && current.Int64 > int64(len(migrations)) {
		return fmt.Errorf("database schema v%d was written by a newer obelix (this binary supports up to v%d); upgrade obelix to continue", current.Int64, len(migrations))
	}
	for _, m := range migrations {
		if m.Version > target {
			break
		}
		applied, err := s.versionApplied(m.Version)
		if err != nil {
			return err
		}
		if applied {
			continue
		}
		if err := s.applyMigration(m); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) versionApplied(version int) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, version).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("read schema_migrations: %w", err)
	}
	return n > 0, nil
}

func (s *Store) applyMigration(m migration) error {
	if s.base == nil {
		return errors.New("cannot migrate inside a transaction")
	}
	tx, err := s.base.Begin()
	if err != nil {
		return err
	}
	for _, stmt := range m.Stmts {
		if _, err := tx.Exec(stmt); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", m.Version, err)
		}
	}
	now := core.FormatTime(time.Now())
	if _, err := tx.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, m.Version, now); err != nil {
		tx.Rollback()
		return fmt.Errorf("migration %d: %w", m.Version, err)
	}
	return tx.Commit()
}

// CurrentVersion returns the highest applied schema version, or 0 when no
// migration has run yet.
func (s *Store) CurrentVersion() (int, error) {
	var v sql.NullInt64
	err := s.db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&v)
	if err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return int(v.Int64), nil
}
