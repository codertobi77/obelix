package storage

import (
	"database/sql"
	"errors"
	"fmt"
)

// dbtx is the execution surface shared by *sql.DB and *sql.Tx. Every
// repository method goes through it, so the same code runs inside or
// outside a transaction.
type dbtx interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// ErrNestedTx is returned when Tx is called from inside another Tx.
var ErrNestedTx = errors.New("storage: nested transactions are not supported")

// Tx runs fn with a transaction-bound view of the store. Every write
// performed through the view (state changes, tasks, approvals, events)
// commits atomically, or is rolled back when fn returns an error. Nested
// calls are rejected with ErrNestedTx.
func (s *Store) Tx(fn func(tx *Store) error) error {
	if s.inTx {
		return ErrNestedTx
	}
	if s.base == nil {
		return errors.New("storage: store is closed")
	}
	sqlTx, err := s.base.Begin()
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	tx := &Store{db: sqlTx, path: s.path, inTx: true}
	if err := fn(tx); err != nil {
		if rbErr := sqlTx.Rollback(); rbErr != nil {
			return fmt.Errorf("transaction rolled back (%v), rollback failed: %w", err, rbErr)
		}
		return err
	}
	if err := sqlTx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}
