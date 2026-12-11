package storage

import "fmt"

// CreateApproval inserts a new approval request.
func (s *Store) CreateApproval(a Approval) error {
	_, err := s.db.Exec(`INSERT INTO approvals (id, project_id, run_id, step, kind, subject, reason, status, decided_by, decided_at, note, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.ProjectID, a.RunID, a.Step, a.Kind, a.Subject, a.Reason, a.Status, a.DecidedBy, a.DecidedAt, a.Note, a.CreatedAt)
	if err != nil {
		return fmt.Errorf("create approval: %w", err)
	}
	return nil
}

// GetApproval returns the approval with the given ID.
func (s *Store) GetApproval(id string) (*Approval, error) {
	var a Approval
	err := s.db.QueryRow(`SELECT id, project_id, run_id, step, kind, subject, reason, status, decided_by, decided_at, note, created_at
		FROM approvals WHERE id = ?`, id).
		Scan(&a.ID, &a.ProjectID, &a.RunID, &a.Step, &a.Kind, &a.Subject, &a.Reason, &a.Status, &a.DecidedBy, &a.DecidedAt, &a.Note, &a.CreatedAt)
	if isNoRows(err) {
		return nil, fmt.Errorf("%w: approval %q", ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get approval: %w", err)
	}
	return &a, nil
}

// GetApprovalForProject returns an approval only when it belongs to
// projectID. An approval from another project is reported exactly like a
// missing one: callers must not be able to distinguish foreign records from
// absent ones.
func (s *Store) GetApprovalForProject(projectID, id string) (*Approval, error) {
	a, err := s.GetApproval(id)
	if err != nil {
		return nil, err
	}
	if a.ProjectID != projectID {
		return nil, fmt.Errorf("%w: approval %q", ErrNotFound, id)
	}
	return a, nil
}

// UpdateApprovalDecision records the decision of an approval. The SQL
// guard makes double decisions impossible at the storage layer.
func (s *Store) UpdateApprovalDecision(id, status, decidedBy, decidedAt, note string) error {
	res, err := s.db.Exec(`UPDATE approvals SET status = ?, decided_by = ?, decided_at = ?, note = ?
		WHERE id = ? AND status = 'pending'`, status, decidedBy, decidedAt, note, id)
	if err != nil {
		return fmt.Errorf("update approval: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: approval %q is not pending", ErrNotFound, id)
	}
	return nil
}

// ListApprovals returns the approvals of a project (all approvals when
// projectID is empty), newest first.
func (s *Store) ListApprovals(projectID string) ([]Approval, error) {
	q := `SELECT id, project_id, run_id, step, kind, subject, reason, status, decided_by, decided_at, note, created_at FROM approvals`
	args := []any{}
	if projectID != "" {
		q += ` WHERE project_id = ?`
		args = append(args, projectID)
	}
	q += ` ORDER BY ` + timeOrder("created_at", true, "id")
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("list approvals: %w", err)
	}
	defer rows.Close()
	var out []Approval
	for rows.Next() {
		var a Approval
		if err := rows.Scan(&a.ID, &a.ProjectID, &a.RunID, &a.Step, &a.Kind, &a.Subject, &a.Reason, &a.Status, &a.DecidedBy, &a.DecidedAt, &a.Note, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan approval: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
