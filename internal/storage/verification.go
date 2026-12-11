package storage

import (
	"database/sql"
	"errors"
	"fmt"
)

// Verification statuses.
const (
	VerificationPassed  = "passed"
	VerificationFailed  = "failed"
	VerificationBlocked = "blocked"
	VerificationError   = "error"
)

// Verification phases. Only a post_agent campaign can satisfy the
// delivery gate; pre_agent and manual campaigns are evidence of a
// different kind and are never promoted.
const (
	VerificationPhasePreAgent  = "pre_agent"
	VerificationPhasePostAgent = "post_agent"
	VerificationPhaseManual    = "manual"
)

// VerificationRun is one verification campaign of a step.
type VerificationRun struct {
	ID                   string `json:"id"`
	ProjectID            string `json:"project_id"`
	RunID                string `json:"run_id"`
	TaskID               string `json:"task_id"`
	AttemptID            string `json:"attempt_id"`
	ChangeSetID          string `json:"change_set_id"`
	ChangeSetHash        string `json:"change_set_hash"`
	DevelopmentAttemptID string `json:"development_attempt_id"`
	Phase                string `json:"phase"`
	Step                 string `json:"step"`
	Status               string `json:"status"`
	RequiredFailed       int    `json:"required_failed"`
	Checks               int    `json:"checks"`
	StartedAt            string `json:"started_at"`
	FinishedAt           string `json:"finished_at"`
	CreatedAt            string `json:"created_at"`
}

// CheckerResult is the persisted result of one checker.
type CheckerResult struct {
	ID             string `json:"id"`
	VerificationID string `json:"verification_id"`
	CheckID        string `json:"check_id"`
	Type           string `json:"type"`
	Description    string `json:"description"`
	Required       bool   `json:"required"`
	Status         string `json:"status"`
	Summary        string `json:"summary"`
	Details        string `json:"details"` // JSON array
	DurationMS     int64  `json:"duration_ms"`
	ExitCode       int    `json:"exit_code"`
	Command        string `json:"command"`
	Output         string `json:"output"`
	Error          string `json:"error"`
	CreatedAt      string `json:"created_at"`
}

// CreateVerificationRun persists one campaign and its checker results
// atomically.
func (s *Store) CreateVerificationRun(v VerificationRun, results []CheckerResult) error {
	insert := func(tx *Store) error {
		if _, err := tx.db.Exec(`INSERT INTO verification_runs
				(id, project_id, run_id, task_id, attempt_id, change_set_id, change_set_hash, development_attempt_id, phase, step,
				 status, required_failed, checks, started_at, finished_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			v.ID, v.ProjectID, v.RunID, v.TaskID, v.AttemptID, v.ChangeSetID, v.ChangeSetHash, v.DevelopmentAttemptID, v.Phase, v.Step,
			v.Status, v.RequiredFailed, v.Checks, v.StartedAt, v.FinishedAt, v.CreatedAt); err != nil {
			return fmt.Errorf("create verification run: %w", err)
		}
		for _, r := range results {
			required := 0
			if r.Required {
				required = 1
			}
			if _, err := tx.db.Exec(`INSERT INTO checker_results
					(id, verification_id, check_id, type, description, required, status,
					 summary, details, duration_ms, exit_code, command, output, error, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				r.ID, r.VerificationID, r.CheckID, r.Type, r.Description, required, r.Status,
				r.Summary, r.Details, r.DurationMS, r.ExitCode, r.Command, r.Output, r.Error, r.CreatedAt); err != nil {
				return fmt.Errorf("create checker result %q: %w", r.CheckID, err)
			}
		}
		return nil
	}
	if s.inTx {
		return insert(s)
	}
	return s.Tx(insert)
}

// GetVerificationRun returns one verification campaign.
func (s *Store) GetVerificationRun(id string) (VerificationRun, error) {
	var v VerificationRun
	err := s.db.QueryRow(`SELECT id, project_id, run_id, task_id, attempt_id, change_set_id, change_set_hash, development_attempt_id, phase, step,
			status, required_failed, checks, started_at, finished_at, created_at
		FROM verification_runs WHERE id = ?`, id).
		Scan(&v.ID, &v.ProjectID, &v.RunID, &v.TaskID, &v.AttemptID, &v.ChangeSetID, &v.ChangeSetHash, &v.DevelopmentAttemptID, &v.Phase, &v.Step,
			&v.Status, &v.RequiredFailed, &v.Checks, &v.StartedAt, &v.FinishedAt, &v.CreatedAt)
	if isNoRows(err) {
		return VerificationRun{}, fmt.Errorf("%w: verification %q", ErrNotFound, id)
	}
	if err != nil {
		return VerificationRun{}, fmt.Errorf("get verification run: %w", err)
	}
	return v, nil
}

// ListRunVerifications returns the campaigns of a run, oldest first.
func (s *Store) ListRunVerifications(runID string) ([]VerificationRun, error) {
	rows, err := s.db.Query(`SELECT id, project_id, run_id, task_id, attempt_id, change_set_id, change_set_hash, development_attempt_id, phase, step,
			status, required_failed, checks, started_at, finished_at, created_at
		FROM verification_runs WHERE run_id = ? ORDER BY `+timeOrder("created_at", false, "id"), runID)
	if err != nil {
		return nil, fmt.Errorf("list verifications: %w", err)
	}
	defer rows.Close()
	return scanVerificationRuns(rows)
}

// ListProjectVerifications returns the campaigns of a project, newest first.
func (s *Store) ListProjectVerifications(projectID string) ([]VerificationRun, error) {
	rows, err := s.db.Query(`SELECT id, project_id, run_id, task_id, attempt_id, change_set_id, change_set_hash, development_attempt_id, phase, step,
			status, required_failed, checks, started_at, finished_at, created_at
		FROM verification_runs WHERE project_id = ? ORDER BY `+timeOrder("created_at", true, "id"), projectID)
	if err != nil {
		return nil, fmt.Errorf("list project verifications: %w", err)
	}
	defer rows.Close()
	return scanVerificationRuns(rows)
}

func scanVerificationRuns(rows *sql.Rows) ([]VerificationRun, error) {
	var out []VerificationRun
	for rows.Next() {
		var v VerificationRun
		if err := rows.Scan(&v.ID, &v.ProjectID, &v.RunID, &v.TaskID, &v.AttemptID, &v.ChangeSetID, &v.ChangeSetHash, &v.DevelopmentAttemptID, &v.Phase, &v.Step,
			&v.Status, &v.RequiredFailed, &v.Checks, &v.StartedAt, &v.FinishedAt, &v.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan verification run: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ListCheckerResults returns the checker results of a campaign in order.
func (s *Store) ListCheckerResults(verificationID string) ([]CheckerResult, error) {
	rows, err := s.db.Query(`SELECT id, verification_id, check_id, type, description, required, status,
			summary, details, duration_ms, exit_code, command, output, error, created_at
		FROM checker_results WHERE verification_id = ? ORDER BY `+timeOrder("created_at", false, "check_id"), verificationID)
	if err != nil {
		return nil, fmt.Errorf("list checker results: %w", err)
	}
	defer rows.Close()
	var out []CheckerResult
	for rows.Next() {
		var r CheckerResult
		var required int
		if err := rows.Scan(&r.ID, &r.VerificationID, &r.CheckID, &r.Type, &r.Description, &required, &r.Status,
			&r.Summary, &r.Details, &r.DurationMS, &r.ExitCode, &r.Command, &r.Output, &r.Error, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan checker result: %w", err)
		}
		r.Required = required != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetVerificationStatus updates the aggregate status of a campaign.
func (s *Store) SetVerificationStatus(id, status string, requiredFailed int) error {
	res, err := s.db.Exec(`UPDATE verification_runs SET status = ?, required_failed = ? WHERE id = ?`,
		status, requiredFailed, id)
	if err != nil {
		return fmt.Errorf("update verification: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: verification %q", ErrNotFound, id)
	}
	return nil
}

// ErrNoVerification is returned by the convenience lookup when a step has
// never been verified in a run.
var ErrNoVerification = errors.New("no verification recorded")
