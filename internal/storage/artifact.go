package storage

import "fmt"

// CreateArtifact records artifact metadata. The file itself lives on disk
// inside the project directory.
func (s *Store) CreateArtifact(a Artifact) error {
	_, err := s.db.Exec(`INSERT INTO artifacts (id, project_id, run_id, task_id, kind, path, sha256, size_bytes, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.ProjectID, a.RunID, a.TaskID, a.Kind, a.Path, a.SHA256, a.SizeBytes, a.CreatedAt)
	if err != nil {
		return fmt.Errorf("create artifact: %w", err)
	}
	return nil
}

// ListArtifacts returns the artifacts of a project (all artifacts when
// projectID is empty), oldest first.
func (s *Store) ListArtifacts(projectID string) ([]Artifact, error) {
	q := `SELECT id, project_id, run_id, task_id, kind, path, sha256, size_bytes, created_at FROM artifacts`
	args := []any{}
	if projectID != "" {
		q += ` WHERE project_id = ?`
		args = append(args, projectID)
	}
	q += ` ORDER BY created_at`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("list artifacts: %w", err)
	}
	defer rows.Close()
	var out []Artifact
	for rows.Next() {
		var a Artifact
		if err := rows.Scan(&a.ID, &a.ProjectID, &a.RunID, &a.TaskID, &a.Kind, &a.Path, &a.SHA256, &a.SizeBytes, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan artifact: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
