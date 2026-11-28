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

// Store wraps the SQLite database holding ΦBelix state.
type Store struct {
	db   *sql.DB
	path string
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
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", path, err)
	}
	// SQLite handles one writer at a time; ΦBelix is sequential by default.
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open sqlite %q: %w", path, err)
	}
	return &Store{db: db, path: path}, nil
}

// Close closes the underlying database.
func (s *Store) Close() error { return s.db.Close() }

// Path returns the database file path.
func (s *Store) Path() string { return s.path }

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
