// Package storage provides ΦBelix persistence: a SQLite-backed store
// (modernc.org/sqlite, no CGo required), versioned migrations and
// repositories for the core entities. Large content (specifications,
// reports, documents) stays on disk; the store keeps metadata and
// references only.
package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"

	_ "modernc.org/sqlite"
)

// ErrNotFound is returned by lookups when the requested row does not exist.
var ErrNotFound = errors.New("not found")

// ErrUntrustedSchemaObject is returned when a database used as the
// evidence store contains triggers or views beyond the one trigger the
// ΦBelix schema itself creates. A preloaded copy of the database —
// including one planted at the trusted path by copying a
// repository-controlled file — must never be able to fabricate evidence
// rows through triggers, so such a database is refused outright.
var ErrUntrustedSchemaObject = errors.New("database contains untrusted schema objects and cannot be used as the evidence store")

// expectedTriggerSQL is the whitespace-normalized definition of the only
// trigger the ΦBelix schema creates (migration v2, the maintained event
// counter). Any other trigger, or a same-named trigger with a different
// body, means the database was not produced solely by ΦBelix.
const expectedTriggerSQL = "CREATE TRIGGER events_count_insert AFTER INSERT ON events BEGIN UPDATE stats SET value = value + 1 WHERE key = 'events'; END"

func normalizeSQL(sql string) string {
	return strings.TrimSuffix(strings.Join(strings.Fields(sql), " "), ";")
}

// Store wraps the SQLite database holding ΦBelix state.
type Store struct {
	db   dbtx    // current execution surface: the pool, or the active transaction
	base *sql.DB // nil for transaction-bound stores
	path string
	inTx bool
}

// Open opens (or creates) the SQLite database at path. The parent directory
// must already exist: Open deliberately does not create directories, so
// commands can distinguish "not initialized" from other failures.
func Open(path string) (*Store, error) {
	if parent := dirOf(path); parent != "" {
		if st, err := os.Stat(parent); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("storage directory %q does not exist (run `obelix init`)", parent)
		}
	}
	dsn := "file:" + dsnPath(path) + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	pool, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", path, err)
	}
	// SQLite handles one writer at a time; ΦBelix is sequential by default.
	pool.SetMaxOpenConns(1)
	if err := pool.Ping(); err != nil {
		pool.Close()
		return nil, fmt.Errorf("open sqlite %q: %w", path, err)
	}
	if err := checkSchemaObjects(pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{db: pool, base: pool, path: path}, nil
}

// checkSchemaObjects refuses a database carrying triggers or views other
// than the schema's own maintained-counter trigger. It runs at Open —
// before any migration or evidence write — so a preloaded database is
// rejected even if it sits at the trusted storage path.
func checkSchemaObjects(db *sql.DB) error {
	rows, err := db.Query(`SELECT type, name, tbl_name, COALESCE(sql, '') FROM sqlite_master WHERE type IN ('trigger', 'view')`)
	if err != nil {
		return fmt.Errorf("inspect database schema objects: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var typ, name, tbl, sqlText string
		if err := rows.Scan(&typ, &name, &tbl, &sqlText); err != nil {
			return fmt.Errorf("inspect database schema objects: %w", err)
		}
		if typ == "trigger" && name == "events_count_insert" && tbl == "events" && normalizeSQL(sqlText) == expectedTriggerSQL {
			continue
		}
		return fmt.Errorf("%w: %s %q on %q", ErrUntrustedSchemaObject, typ, name, tbl)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("inspect database schema objects: %w", err)
	}
	return nil
}

// Close closes the underlying database. Transaction-bound stores inherit
// their lifetime from the enclosing Tx and are never closed directly.
func (s *Store) Close() error {
	if s.base == nil {
		return nil
	}
	return s.base.Close()
}

// Path returns the database file path.
func (s *Store) Path() string { return s.path }

// InTx reports whether this store view is bound to an open transaction.
func (s *Store) InTx() bool { return s.inTx }

func dirOf(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			return path[:i]
		}
	}
	return ""
}

// dsnPath percent-escapes the characters SQLite URI parsing treats as
// delimiters so a database path containing ?, # or % keeps its literal
// meaning instead of truncating the path or injecting DSN parameters.
func dsnPath(path string) string {
	return strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(path)
}

func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }
