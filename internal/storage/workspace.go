package storage

import (
	"database/sql"
	"fmt"
)

// CreateWorkspaceSnapshot persists the baseline of an isolated attempt.
func (s *Store) CreateWorkspaceSnapshot(w WorkspaceSnapshot) error {
	if w.State == "" {
		w.State = WorkspaceStatePrepared
	}
	_, err := s.db.Exec(`INSERT INTO workspace_snapshots
			(id, project_id, run_id, task_id, attempt_id, step, mode, path,
			 base_ref, branch, status, files, bytes, inventory_hash, state, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		w.ID, w.ProjectID, w.RunID, w.TaskID, w.AttemptID, w.Step, w.Mode, w.Path,
		w.BaseRef, w.Branch, w.Status, w.Files, w.Bytes, w.InventoryHash, w.State, w.CreatedAt)
	if err != nil {
		return fmt.Errorf("create workspace snapshot: %w", err)
	}
	return nil
}

// GetWorkspaceSnapshot returns one snapshot by ID.
func (s *Store) GetWorkspaceSnapshot(id string) (WorkspaceSnapshot, error) {
	var w WorkspaceSnapshot
	err := s.db.QueryRow(`SELECT id, project_id, run_id, task_id, attempt_id, step, mode, path,
			base_ref, branch, status, files, bytes, inventory_hash, state, created_at
		FROM workspace_snapshots WHERE id = ?`, id).
		Scan(&w.ID, &w.ProjectID, &w.RunID, &w.TaskID, &w.AttemptID, &w.Step, &w.Mode, &w.Path,
			&w.BaseRef, &w.Branch, &w.Status, &w.Files, &w.Bytes, &w.InventoryHash, &w.State, &w.CreatedAt)
	if isNoRows(err) {
		return WorkspaceSnapshot{}, fmt.Errorf("%w: workspace %q", ErrNotFound, id)
	}
	if err != nil {
		return WorkspaceSnapshot{}, fmt.Errorf("get workspace snapshot: %w", err)
	}
	return w, nil
}

// SetWorkspaceState updates the lifecycle state of a workspace snapshot.
func (s *Store) SetWorkspaceState(id, state string) error {
	res, err := s.db.Exec(`UPDATE workspace_snapshots SET state = ? WHERE id = ?`, state, id)
	if err != nil {
		return fmt.Errorf("update workspace state: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: workspace %q", ErrNotFound, id)
	}
	return nil
}

// ListRunWorkspaces returns the workspaces of a run, oldest first.
func (s *Store) ListRunWorkspaces(runID string) ([]WorkspaceSnapshot, error) {
	rows, err := s.db.Query(`SELECT id, project_id, run_id, task_id, attempt_id, step, mode, path,
			base_ref, branch, status, files, bytes, inventory_hash, state, created_at
		FROM workspace_snapshots WHERE run_id = ? ORDER BY `+timeOrder("created_at", false, "id"), runID)
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	defer rows.Close()
	var out []WorkspaceSnapshot
	for rows.Next() {
		var w WorkspaceSnapshot
		if err := rows.Scan(&w.ID, &w.ProjectID, &w.RunID, &w.TaskID, &w.AttemptID, &w.Step, &w.Mode, &w.Path,
			&w.BaseRef, &w.Branch, &w.Status, &w.Files, &w.Bytes, &w.InventoryHash, &w.State, &w.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan workspace: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// CreateChangeSet persists a change set and its changed files atomically.
func (s *Store) CreateChangeSet(c ChangeSet, files []ChangedFile) error {
	insert := func(tx *Store) error {
		patchTruncated := 0
		if c.PatchTruncated {
			patchTruncated = 1
		}
		if _, err := tx.db.Exec(`INSERT INTO change_sets
				(id, project_id, run_id, task_id, attempt_id, step, workspace_id, agent_id,
				 status, files_added, files_modified, files_deleted, files_renamed,
				 patch_sha256, patch_truncated, after_hash, patch, findings, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			c.ID, c.ProjectID, c.RunID, c.TaskID, c.AttemptID, c.Step, c.WorkspaceID, c.AgentID,
			c.Status, c.FilesAdded, c.FilesModified, c.FilesDeleted, c.FilesRenamed,
			c.PatchSHA256, patchTruncated, c.AfterHash, c.Patch, c.Findings, c.CreatedAt); err != nil {
			return fmt.Errorf("create change set: %w", err)
		}
		for _, f := range files {
			binary := 0
			if f.Binary {
				binary = 1
			}
			if _, err := tx.db.Exec(`INSERT INTO changed_files
					(id, change_set_id, path, previous_path, status, binary, mode, size,
					 sha256, previous_sha256, patch, note, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				f.ID, f.ChangeSetID, f.Path, f.PreviousPath, f.Status, binary, f.Mode, f.Size,
				f.SHA256, f.PreviousSHA256, f.Patch, f.Note, f.CreatedAt); err != nil {
				return fmt.Errorf("create changed file %q: %w", f.Path, err)
			}
		}
		return nil
	}
	if s.inTx {
		return insert(s)
	}
	return s.Tx(insert)
}

// GetChangeSet returns one change set by ID.
func (s *Store) GetChangeSet(id string) (ChangeSet, error) {
	var c ChangeSet
	var patchTruncated int
	err := s.db.QueryRow(`SELECT id, project_id, run_id, task_id, attempt_id, step, workspace_id, agent_id,
			status, files_added, files_modified, files_deleted, files_renamed,
			patch_sha256, patch_truncated, after_hash, patch, findings, created_at
		FROM change_sets WHERE id = ?`, id).
		Scan(&c.ID, &c.ProjectID, &c.RunID, &c.TaskID, &c.AttemptID, &c.Step, &c.WorkspaceID, &c.AgentID,
			&c.Status, &c.FilesAdded, &c.FilesModified, &c.FilesDeleted, &c.FilesRenamed,
			&c.PatchSHA256, &patchTruncated, &c.AfterHash, &c.Patch, &c.Findings, &c.CreatedAt)
	c.PatchTruncated = patchTruncated != 0
	if isNoRows(err) {
		return ChangeSet{}, fmt.Errorf("%w: change set %q", ErrNotFound, id)
	}
	if err != nil {
		return ChangeSet{}, fmt.Errorf("get change set: %w", err)
	}
	return c, nil
}

// SetChangeSetStatus updates the verification status of a change set.
func (s *Store) SetChangeSetStatus(id, status string) error {
	res, err := s.db.Exec(`UPDATE change_sets SET status = ? WHERE id = ?`, status, id)
	if err != nil {
		return fmt.Errorf("update change set: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: change set %q", ErrNotFound, id)
	}
	return nil
}

// ListRunChangeSets returns the change sets of a run, oldest first.
func (s *Store) ListRunChangeSets(runID string) ([]ChangeSet, error) {
	rows, err := s.db.Query(`SELECT id, project_id, run_id, task_id, attempt_id, step, workspace_id, agent_id,
			status, files_added, files_modified, files_deleted, files_renamed,
			patch_sha256, patch_truncated, after_hash, patch, findings, created_at
		FROM change_sets WHERE run_id = ? ORDER BY `+timeOrder("created_at", false, "id"), runID)
	if err != nil {
		return nil, fmt.Errorf("list change sets: %w", err)
	}
	defer rows.Close()
	return scanChangeSets(rows)
}

// ListProjectChangeSets returns the change sets of a project, newest first.
func (s *Store) ListProjectChangeSets(projectID string) ([]ChangeSet, error) {
	rows, err := s.db.Query(`SELECT id, project_id, run_id, task_id, attempt_id, step, workspace_id, agent_id,
			status, files_added, files_modified, files_deleted, files_renamed,
			patch_sha256, patch_truncated, after_hash, patch, findings, created_at
		FROM change_sets WHERE project_id = ? ORDER BY `+timeOrder("created_at", true, "id"), projectID)
	if err != nil {
		return nil, fmt.Errorf("list project change sets: %w", err)
	}
	defer rows.Close()
	return scanChangeSets(rows)
}

func scanChangeSets(rows *sql.Rows) ([]ChangeSet, error) {
	var out []ChangeSet
	for rows.Next() {
		var c ChangeSet
		var patchTruncated int
		if err := rows.Scan(&c.ID, &c.ProjectID, &c.RunID, &c.TaskID, &c.AttemptID, &c.Step, &c.WorkspaceID, &c.AgentID,
			&c.Status, &c.FilesAdded, &c.FilesModified, &c.FilesDeleted, &c.FilesRenamed,
			&c.PatchSHA256, &patchTruncated, &c.AfterHash, &c.Patch, &c.Findings, &c.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan change set: %w", err)
		}
		c.PatchTruncated = patchTruncated != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListChangedFiles returns the files of a change set in path order.
func (s *Store) ListChangedFiles(changeSetID string) ([]ChangedFile, error) {
	rows, err := s.db.Query(`SELECT id, change_set_id, path, previous_path, status, binary, mode, size,
			sha256, previous_sha256, patch, note, created_at
		FROM changed_files WHERE change_set_id = ? ORDER BY path`, changeSetID)
	if err != nil {
		return nil, fmt.Errorf("list changed files: %w", err)
	}
	defer rows.Close()
	var out []ChangedFile
	for rows.Next() {
		var f ChangedFile
		var binary int
		if err := rows.Scan(&f.ID, &f.ChangeSetID, &f.Path, &f.PreviousPath, &f.Status, &binary, &f.Mode, &f.Size,
			&f.SHA256, &f.PreviousSHA256, &f.Patch, &f.Note, &f.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan changed file: %w", err)
		}
		f.Binary = binary != 0
		out = append(out, f)
	}
	return out, rows.Err()
}
