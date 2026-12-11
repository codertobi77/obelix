package storage

import (
	"database/sql"
	"fmt"
)

// Artifact validation states. An artifact starts unvalidated; verification
// sets it explicitly and never infers a pass from the row alone.
const (
	ArtifactUnvalidated = "unvalidated"
	ArtifactValid       = "valid"
	ArtifactInvalid     = "invalid"
)

// CreateArtifact records artifact metadata. The file itself lives on disk
// inside the project directory.
func (s *Store) CreateArtifact(a Artifact) error {
	_, err := s.db.Exec(`INSERT INTO artifacts
			(id, project_id, run_id, task_id, step, attempt_id, change_set_id,
			 kind, path, sha256, size_bytes, format, mime, provenance, validation, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.ProjectID, a.RunID, a.TaskID, a.Step, a.AttemptID, a.ChangeSetID,
		a.Kind, a.Path, a.SHA256, a.SizeBytes, a.Format, a.MIME, a.Provenance, a.Validation, a.CreatedAt)
	if err != nil {
		return fmt.Errorf("create artifact: %w", err)
	}
	return nil
}

// DeleteArtifact removes an artifact row. Evidence is database-driven, so
// a deleted row makes the deliverable genuinely missing for upstream
// collection.
func (s *Store) DeleteArtifact(id string) error {
	res, err := s.db.Exec(`DELETE FROM artifacts WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete artifact: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: artifact %q", ErrNotFound, id)
	}
	return nil
}

// GetArtifact returns one artifact by ID.
func (s *Store) GetArtifact(id string) (Artifact, error) {
	row := s.db.QueryRow(artifactColumns+` FROM artifacts WHERE id = ?`, id)
	a, err := scanArtifact(row)
	if isNoRows(err) {
		return Artifact{}, fmt.Errorf("%w: artifact %q", ErrNotFound, id)
	}
	if err != nil {
		return Artifact{}, fmt.Errorf("get artifact: %w", err)
	}
	return a, nil
}

// ListArtifacts returns the artifacts of a project (all artifacts when
// projectID is empty), oldest first.
func (s *Store) ListArtifacts(projectID string) ([]Artifact, error) {
	q := artifactColumns + ` FROM artifacts`
	args := []any{}
	if projectID != "" {
		q += ` WHERE project_id = ?`
		args = append(args, projectID)
	}
	q += ` ORDER BY ` + timeOrder("created_at", false, "id")
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("list artifacts: %w", err)
	}
	defer rows.Close()
	var out []Artifact
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, fmt.Errorf("scan artifact: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListRunArtifacts returns the artifacts produced by one run, oldest first.
func (s *Store) ListRunArtifacts(runID string) ([]Artifact, error) {
	rows, err := s.db.Query(artifactColumns+` FROM artifacts WHERE run_id = ? ORDER BY `+timeOrder("created_at", false, "id"), runID)
	if err != nil {
		return nil, fmt.Errorf("list run artifacts: %w", err)
	}
	defer rows.Close()
	var out []Artifact
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, fmt.Errorf("scan artifact: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SetArtifactValidation records the outcome of an integrity check.
func (s *Store) SetArtifactValidation(id, status string) error {
	res, err := s.db.Exec(`UPDATE artifacts SET validation = ? WHERE id = ?`, status, id)
	if err != nil {
		return fmt.Errorf("update artifact validation: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: artifact %q", ErrNotFound, id)
	}
	return nil
}

const artifactColumns = `SELECT id, project_id, run_id, task_id, step, attempt_id, change_set_id,
	kind, path, sha256, size_bytes, format, mime, provenance, validation, created_at`

type artifactScanner interface {
	Scan(dest ...any) error
}

func scanArtifact(row artifactScanner) (Artifact, error) {
	var a Artifact
	if err := row.Scan(&a.ID, &a.ProjectID, &a.RunID, &a.TaskID, &a.Step, &a.AttemptID, &a.ChangeSetID,
		&a.Kind, &a.Path, &a.SHA256, &a.SizeBytes, &a.Format, &a.MIME, &a.Provenance, &a.Validation, &a.CreatedAt); err != nil {
		return Artifact{}, err
	}
	return a, nil
}

// ---------- manifests ----------

// CreateArtifactManifest persists a multi-file artifact manifest and its
// file rows atomically.
func (s *Store) CreateArtifactManifest(m ArtifactManifest, files []ArtifactManifestFile) error {
	insert := func(tx *Store) error {
		if _, err := tx.db.Exec(`INSERT INTO artifact_manifests
				(id, project_id, run_id, name, path, sha256, file_count, size_bytes, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			m.ID, m.ProjectID, m.RunID, m.Name, m.Path, m.SHA256, m.FileCount, m.SizeBytes, m.CreatedAt); err != nil {
			return fmt.Errorf("create artifact manifest: %w", err)
		}
		for _, f := range files {
			if _, err := tx.db.Exec(`INSERT INTO artifact_manifest_files
					(id, manifest_id, path, sha256, size_bytes, format, mime)
				VALUES (?, ?, ?, ?, ?, ?, ?)`,
				f.ID, f.ManifestID, f.Path, f.SHA256, f.SizeBytes, f.Format, f.MIME); err != nil {
				return fmt.Errorf("create manifest file %q: %w", f.Path, err)
			}
		}
		return nil
	}
	if s.inTx {
		return insert(s)
	}
	return s.Tx(insert)
}

// GetArtifactManifest returns one manifest by ID.
func (s *Store) GetArtifactManifest(id string) (ArtifactManifest, error) {
	row := s.db.QueryRow(`SELECT id, project_id, run_id, name, path, sha256, file_count, size_bytes, created_at
		FROM artifact_manifests WHERE id = ?`, id)
	var m ArtifactManifest
	err := row.Scan(&m.ID, &m.ProjectID, &m.RunID, &m.Name, &m.Path, &m.SHA256, &m.FileCount, &m.SizeBytes, &m.CreatedAt)
	if isNoRows(err) {
		return ArtifactManifest{}, fmt.Errorf("%w: artifact manifest %q", ErrNotFound, id)
	}
	if err != nil {
		return ArtifactManifest{}, fmt.Errorf("get artifact manifest: %w", err)
	}
	return m, nil
}

// ListProjectManifests returns the manifests of a project, newest first.
func (s *Store) ListProjectManifests(projectID string) ([]ArtifactManifest, error) {
	rows, err := s.db.Query(`SELECT id, project_id, run_id, name, path, sha256, file_count, size_bytes, created_at
		FROM artifact_manifests WHERE project_id = ? ORDER BY `+timeOrder("created_at", true, "id"), projectID)
	if err != nil {
		return nil, fmt.Errorf("list artifact manifests: %w", err)
	}
	defer rows.Close()
	return scanManifests(rows)
}

// ListRunManifests returns the manifests of one run, oldest first.
func (s *Store) ListRunManifests(runID string) ([]ArtifactManifest, error) {
	rows, err := s.db.Query(`SELECT id, project_id, run_id, name, path, sha256, file_count, size_bytes, created_at
		FROM artifact_manifests WHERE run_id = ? ORDER BY `+timeOrder("created_at", false, "id"), runID)
	if err != nil {
		return nil, fmt.Errorf("list run manifests: %w", err)
	}
	defer rows.Close()
	return scanManifests(rows)
}

func scanManifests(rows *sql.Rows) ([]ArtifactManifest, error) {
	var out []ArtifactManifest
	for rows.Next() {
		var m ArtifactManifest
		if err := rows.Scan(&m.ID, &m.ProjectID, &m.RunID, &m.Name, &m.Path, &m.SHA256, &m.FileCount, &m.SizeBytes, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan artifact manifest: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListManifestFiles returns the file rows of a manifest, path ordered.
func (s *Store) ListManifestFiles(manifestID string) ([]ArtifactManifestFile, error) {
	rows, err := s.db.Query(`SELECT id, manifest_id, path, sha256, size_bytes, format, mime
		FROM artifact_manifest_files WHERE manifest_id = ? ORDER BY path`, manifestID)
	if err != nil {
		return nil, fmt.Errorf("list manifest files: %w", err)
	}
	defer rows.Close()
	var out []ArtifactManifestFile
	for rows.Next() {
		var f ArtifactManifestFile
		if err := rows.Scan(&f.ID, &f.ManifestID, &f.Path, &f.SHA256, &f.SizeBytes, &f.Format, &f.MIME); err != nil {
			return nil, fmt.Errorf("scan manifest file: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
