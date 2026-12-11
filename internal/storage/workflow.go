package storage

import (
	"errors"
	"fmt"
)

// CreateWorkflow inserts a workflow definition attached to a project.
func (s *Store) CreateWorkflow(w Workflow) error {
	_, err := s.db.Exec(`INSERT INTO workflows (id, project_id, name, definition, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		w.ID, w.ProjectID, w.Name, w.Definition, w.CreatedAt)
	if err != nil {
		return fmt.Errorf("create workflow: %w", err)
	}
	return nil
}

// ListWorkflows returns the workflows of a project (all workflows when
// projectID is empty), oldest first.
func (s *Store) ListWorkflows(projectID string) ([]Workflow, error) {
	q := `SELECT id, project_id, name, definition, created_at FROM workflows`
	args := []any{}
	if projectID != "" {
		q += ` WHERE project_id = ?`
		args = append(args, projectID)
	}
	q += ` ORDER BY ` + timeOrder("created_at", false, "id")
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("list workflows: %w", err)
	}
	defer rows.Close()
	var out []Workflow
	for rows.Next() {
		var w Workflow
		if err := rows.Scan(&w.ID, &w.ProjectID, &w.Name, &w.Definition, &w.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan workflow: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// ErrStatusConflict is returned when a conditional state update matches no
// row because the run moved to a different status than expected. It makes
// run transitions idempotent under concurrency.
var ErrStatusConflict = errors.New("status conflict")

// CreateRun inserts a new workflow run.
func (s *Store) CreateRun(r WorkflowRun) error {
	_, err := s.db.Exec(`INSERT INTO workflow_runs (id, workflow_id, project_id, current_state, status, started_at, updated_at, owner_id, pid, error, feedback, finished_at, options)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.WorkflowID, r.ProjectID, r.CurrentState, r.Status, r.StartedAt, r.UpdatedAt,
		r.OwnerID, r.PID, r.Error, r.Feedback, r.FinishedAt, r.Options)
	if err != nil {
		return fmt.Errorf("create run: %w", err)
	}
	return nil
}

// GetRun returns the run with the given ID.
func (s *Store) GetRun(id string) (*WorkflowRun, error) {
	var r WorkflowRun
	err := s.db.QueryRow(`SELECT id, workflow_id, project_id, current_state, status, started_at, updated_at, owner_id, pid, error, feedback, finished_at, options
		FROM workflow_runs WHERE id = ?`, id).
		Scan(&r.ID, &r.WorkflowID, &r.ProjectID, &r.CurrentState, &r.Status, &r.StartedAt, &r.UpdatedAt,
			&r.OwnerID, &r.PID, &r.Error, &r.Feedback, &r.FinishedAt, &r.Options)
	if isNoRows(err) {
		return nil, fmt.Errorf("%w: run %q", ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get run: %w", err)
	}
	return &r, nil
}

// GetRunForProject returns a run only when it belongs to projectID. A run
// from another project is reported exactly like a missing run: callers must
// not be able to distinguish foreign records from absent ones.
func (s *Store) GetRunForProject(projectID, id string) (*WorkflowRun, error) {
	r, err := s.GetRun(id)
	if err != nil {
		return nil, err
	}
	if r.ProjectID != projectID {
		return nil, fmt.Errorf("%w: run %q", ErrNotFound, id)
	}
	return r, nil
}

// UpdateRun persists the current state and status of a run.
func (s *Store) UpdateRun(id, currentState, status, now string) error {
	res, err := s.db.Exec(`UPDATE workflow_runs SET current_state = ?, status = ?, updated_at = ? WHERE id = ?`,
		currentState, status, now, id)
	if err != nil {
		return fmt.Errorf("update run: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: run %q", ErrNotFound, id)
	}
	return nil
}

// UpdateRunRuntime persists every execution field of a run, guarded by the
// status the caller observed. When the stored status differs (a concurrent
// transition already happened), ErrStatusConflict is returned and nothing
// is written.
func (s *Store) UpdateRunRuntime(r WorkflowRun, expectedStatus string) error {
	res, err := s.db.Exec(`UPDATE workflow_runs
		SET current_state = ?, status = ?, owner_id = ?, pid = ?, error = ?, feedback = ?, finished_at = ?, options = ?, updated_at = ?
		WHERE id = ? AND status = ?`,
		r.CurrentState, r.Status, r.OwnerID, r.PID, r.Error, r.Feedback, r.FinishedAt, r.Options, r.UpdatedAt,
		r.ID, expectedStatus)
	if err != nil {
		return fmt.Errorf("update run runtime: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		stored, getErr := s.GetRun(r.ID)
		if getErr != nil {
			return fmt.Errorf("%w: run %q no longer exists", ErrNotFound, r.ID)
		}
		return fmt.Errorf("%w: run %q is %q, expected %q", ErrStatusConflict, r.ID, stored.Status, expectedStatus)
	}
	return nil
}

// ListRuns returns the runs of a project (all runs when projectID is
// empty), newest first.
func (s *Store) ListRuns(projectID string) ([]WorkflowRun, error) {
	q := `SELECT id, workflow_id, project_id, current_state, status, started_at, updated_at, owner_id, pid, error, feedback, finished_at, options FROM workflow_runs`
	args := []any{}
	if projectID != "" {
		q += ` WHERE project_id = ?`
		args = append(args, projectID)
	}
	q += ` ORDER BY ` + timeOrder("started_at", true, "id")
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	defer rows.Close()
	var out []WorkflowRun
	for rows.Next() {
		var r WorkflowRun
		if err := rows.Scan(&r.ID, &r.WorkflowID, &r.ProjectID, &r.CurrentState, &r.Status, &r.StartedAt, &r.UpdatedAt,
			&r.OwnerID, &r.PID, &r.Error, &r.Feedback, &r.FinishedAt, &r.Options); err != nil {
			return nil, fmt.Errorf("scan run: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetWorkflow returns the workflow definition with the given ID.
func (s *Store) GetWorkflow(id string) (*Workflow, error) {
	var w Workflow
	err := s.db.QueryRow(`SELECT id, project_id, name, definition, created_at FROM workflows WHERE id = ?`, id).
		Scan(&w.ID, &w.ProjectID, &w.Name, &w.Definition, &w.CreatedAt)
	if isNoRows(err) {
		return nil, fmt.Errorf("%w: workflow %q", ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get workflow: %w", err)
	}
	return &w, nil
}

// EnsureWorkflow inserts the workflow definition for a project when its id
// is absent and returns the stored workflow ID. Names are not unique per
// project: every run owns its own snapshot row, so the lookup returns the
// oldest matching row only for legacy callers that still use this helper.
// Safe against races: a conflicting id is ignored.
func (s *Store) EnsureWorkflow(projectID, id, name, definitionJSON, now string) (string, error) {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO workflows (id, project_id, name, definition, created_at)
		VALUES (?, ?, ?, ?, ?)`, id, projectID, name, definitionJSON, now)
	if err != nil {
		return "", fmt.Errorf("ensure workflow: %w", err)
	}
	var stored string
	if err := s.db.QueryRow(`SELECT id FROM workflows WHERE project_id = ? AND name = ? ORDER BY `+timeOrder("created_at", false, "id")+` LIMIT 1`, projectID, name).Scan(&stored); err != nil {
		return "", fmt.Errorf("ensure workflow: %w", err)
	}
	return stored, nil
}

// CountRuns returns the total number of runs.
func (s *Store) CountRuns() (int, error) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM workflow_runs`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count runs: %w", err)
	}
	return n, nil
}
