package storage

import (
	"database/sql"
	"fmt"
)

// CreateExecutionAttempt inserts one persisted agent execution.
func (s *Store) CreateExecutionAttempt(a ExecutionAttempt) error {
	timedOut, cancelled := 0, 0
	if a.TimedOut {
		timedOut = 1
	}
	if a.Cancelled {
		cancelled = 1
	}
	_, err := s.db.Exec(`INSERT INTO execution_attempts
			(id, project_id, run_id, task_id, step, attempt, agent_id, provider, status,
			 exit_code, timed_out, cancelled, duration_ms, stdout_path, stderr_path,
			 error, route, detection, started_at, finished_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.ProjectID, a.RunID, a.TaskID, a.Step, a.Attempt, a.AgentID, a.Provider, a.Status,
		a.ExitCode, timedOut, cancelled, a.DurationMS, a.StdoutPath, a.StderrPath,
		a.Error, a.Route, a.Detection, a.StartedAt, a.FinishedAt, a.CreatedAt)
	if err != nil {
		return fmt.Errorf("create execution attempt: %w", err)
	}
	return nil
}

// ListExecutionAttempts returns the attempts of a run, oldest first.
func (s *Store) ListExecutionAttempts(runID string) ([]ExecutionAttempt, error) {
	rows, err := s.db.Query(`SELECT id, project_id, run_id, task_id, step, attempt, agent_id, provider, status,
			exit_code, timed_out, cancelled, duration_ms, stdout_path, stderr_path,
			error, route, detection, started_at, finished_at, created_at
		FROM execution_attempts WHERE run_id = ? ORDER BY `+timeOrder("created_at", false, "attempt", "id"), runID)
	if err != nil {
		return nil, fmt.Errorf("list execution attempts: %w", err)
	}
	defer rows.Close()
	return scanAttempts(rows)
}

// ListTaskAttempts returns the attempts of one task, oldest first.
func (s *Store) ListTaskAttempts(taskID string) ([]ExecutionAttempt, error) {
	rows, err := s.db.Query(`SELECT id, project_id, run_id, task_id, step, attempt, agent_id, provider, status,
			exit_code, timed_out, cancelled, duration_ms, stdout_path, stderr_path,
			error, route, detection, started_at, finished_at, created_at
		FROM execution_attempts WHERE task_id = ? ORDER BY attempt, `+timeOrder("created_at", false, "id"), taskID)
	if err != nil {
		return nil, fmt.Errorf("list task attempts: %w", err)
	}
	defer rows.Close()
	return scanAttempts(rows)
}

// GetExecutionAttempt returns one attempt.
func (s *Store) GetExecutionAttempt(id string) (ExecutionAttempt, error) {
	var a ExecutionAttempt
	var timedOut, cancelled int
	err := s.db.QueryRow(`SELECT id, project_id, run_id, task_id, step, attempt, agent_id, provider, status,
			exit_code, timed_out, cancelled, duration_ms, stdout_path, stderr_path,
			error, route, detection, started_at, finished_at, created_at
		FROM execution_attempts WHERE id = ?`, id).
		Scan(&a.ID, &a.ProjectID, &a.RunID, &a.TaskID, &a.Step, &a.Attempt, &a.AgentID, &a.Provider, &a.Status,
			&a.ExitCode, &timedOut, &cancelled, &a.DurationMS, &a.StdoutPath, &a.StderrPath,
			&a.Error, &a.Route, &a.Detection, &a.StartedAt, &a.FinishedAt, &a.CreatedAt)
	if isNoRows(err) {
		return ExecutionAttempt{}, fmt.Errorf("%w: execution attempt %q", ErrNotFound, id)
	}
	if err != nil {
		return ExecutionAttempt{}, fmt.Errorf("get execution attempt: %w", err)
	}
	a.TimedOut = timedOut != 0
	a.Cancelled = cancelled != 0
	return a, nil
}

func scanAttempts(rows *sql.Rows) ([]ExecutionAttempt, error) {
	var out []ExecutionAttempt
	for rows.Next() {
		var a ExecutionAttempt
		var timedOut, cancelled int
		if err := rows.Scan(&a.ID, &a.ProjectID, &a.RunID, &a.TaskID, &a.Step, &a.Attempt, &a.AgentID, &a.Provider, &a.Status,
			&a.ExitCode, &timedOut, &cancelled, &a.DurationMS, &a.StdoutPath, &a.StderrPath,
			&a.Error, &a.Route, &a.Detection, &a.StartedAt, &a.FinishedAt, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan execution attempt: %w", err)
		}
		a.TimedOut = timedOut != 0
		a.Cancelled = cancelled != 0
		out = append(out, a)
	}
	return out, rows.Err()
}
