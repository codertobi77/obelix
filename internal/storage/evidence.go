package storage

import "fmt"

// ReplaceEvidence atomically replaces the evidence rows of a run state:
// the previous attempt's rows are removed and the fresh ones inserted.
// It must run inside the transaction that also updates the run, so a
// state transition and its proofs are always consistent.
func (s *Store) ReplaceEvidence(runID, state string, rows []Evidence) error {
	if _, err := s.db.Exec(`DELETE FROM evidence WHERE run_id = ? AND state = ?`, runID, state); err != nil {
		return fmt.Errorf("replace evidence: %w", err)
	}
	for _, e := range rows {
		if _, err := s.db.Exec(`INSERT INTO evidence (id, run_id, state, criterion, mechanism, status, detail, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			e.ID, e.RunID, e.State, e.Criterion, e.Mechanism, e.Status, e.Detail, e.CreatedAt, e.UpdatedAt); err != nil {
			return fmt.Errorf("replace evidence: %w", err)
		}
	}
	return nil
}

// ListEvidence returns the evidence rows of a run state, creation order.
func (s *Store) ListEvidence(runID, state string) ([]Evidence, error) {
	q := `SELECT id, run_id, state, criterion, mechanism, status, detail, created_at, updated_at FROM evidence WHERE run_id = ?`
	args := []any{runID}
	if state != "" {
		q += ` AND state = ?`
		args = append(args, state)
	}
	q += ` ORDER BY ` + timeOrder("created_at", false, "id")
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("list evidence: %w", err)
	}
	defer rows.Close()
	var out []Evidence
	for rows.Next() {
		var e Evidence
		if err := rows.Scan(&e.ID, &e.RunID, &e.State, &e.Criterion, &e.Mechanism, &e.Status, &e.Detail, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan evidence: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// BumpEvidenceToPassed promotes the pending_human_review rows of a run
// state to passed after a human approval. Deterministic rows (passed or
// failed) are never touched: an approval cannot turn a failed check into
// a valid proof. Returns the number of promoted rows.
func (s *Store) BumpEvidenceToPassed(runID, state, by, approvalID, now string) (int, error) {
	res, err := s.db.Exec(`UPDATE evidence
		SET status = ?, detail = ?, updated_at = ?
		WHERE run_id = ? AND state = ? AND status = ?`,
		EvidencePassed, fmt.Sprintf("approved by %s via %s", by, approvalID), now,
		runID, state, EvidencePendingHumanReview)
	if err != nil {
		return 0, fmt.Errorf("promote evidence: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("promote evidence: %w", err)
	}
	return int(n), nil
}
