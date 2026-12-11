package storage

import "fmt"

// CreateTask inserts a task in a workflow run.
func (s *Store) CreateTask(t Task) error {
	_, err := s.db.Exec(`INSERT INTO tasks (id, run_id, step, department_id, skill_ref, agent_id, title, status, output_ref, attempt_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.RunID, t.Step, t.DepartmentID, t.SkillRef, t.AgentID, t.Title, t.Status, t.OutputRef, t.AttemptID, t.CreatedAt, t.UpdatedAt)
	if err != nil {
		return fmt.Errorf("create task: %w", err)
	}
	return nil
}

// UpdateTask persists the mutable fields of a task.
func (s *Store) UpdateTask(t Task) error {
	res, err := s.db.Exec(`UPDATE tasks SET status = ?, output_ref = ?, updated_at = ? WHERE id = ?`,
		t.Status, t.OutputRef, t.UpdatedAt, t.ID)
	if err != nil {
		return fmt.Errorf("update task: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: task %q", ErrNotFound, t.ID)
	}
	return nil
}

// ListTasks returns the tasks of a run, oldest first.
func (s *Store) ListTasks(runID string) ([]Task, error) {
	rows, err := s.db.Query(`SELECT id, run_id, step, department_id, skill_ref, agent_id, title, status, output_ref, attempt_id, created_at, updated_at
		FROM tasks WHERE run_id = ? ORDER BY `+timeOrder("created_at", false, "id"), runID)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		var t Task
		if err := rows.Scan(&t.ID, &t.RunID, &t.Step, &t.DepartmentID, &t.SkillRef, &t.AgentID, &t.Title, &t.Status, &t.OutputRef, &t.AttemptID, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan task: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
