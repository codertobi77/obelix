package storage

import "fmt"

// CreateProject inserts a new project row.
func (s *Store) CreateProject(p Project) error {
	_, err := s.db.Exec(`INSERT INTO projects (id, name, root_path, description, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.RootPath, p.Description, p.CreatedAt, p.UpdatedAt)
	if err != nil {
		return fmt.Errorf("create project: %w", err)
	}
	return nil
}

// GetProjectByPath returns the project rooted at rootPath.
func (s *Store) GetProjectByPath(rootPath string) (*Project, error) {
	row := s.db.QueryRow(`SELECT id, name, root_path, description, created_at, updated_at
		FROM projects WHERE root_path = ?`, rootPath)
	return scanProject(row)
}

// GetProject returns the project with the given ID.
func (s *Store) GetProject(id string) (*Project, error) {
	row := s.db.QueryRow(`SELECT id, name, root_path, description, created_at, updated_at
		FROM projects WHERE id = ?`, id)
	return scanProject(row)
}

// TouchProject updates the project's updated_at timestamp.
func (s *Store) TouchProject(id, now string) error {
	res, err := s.db.Exec(`UPDATE projects SET updated_at = ? WHERE id = ?`, now, id)
	if err != nil {
		return fmt.Errorf("touch project: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: project %q", ErrNotFound, id)
	}
	return nil
}

// ListProjects returns all registered projects, oldest first.
func (s *Store) ListProjects() ([]Project, error) {
	rows, err := s.db.Query(`SELECT id, name, root_path, description, created_at, updated_at
		FROM projects ORDER BY ` + timeOrder("created_at", false, "id"))
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// CountProjects returns the number of registered projects.
func (s *Store) CountProjects() (int, error) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM projects`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count projects: %w", err)
	}
	return n, nil
}

type rowScanner interface{ Scan(dest ...any) error }

func scanProject(r rowScanner) (*Project, error) {
	var p Project
	err := r.Scan(&p.ID, &p.Name, &p.RootPath, &p.Description, &p.CreatedAt, &p.UpdatedAt)
	if isNoRows(err) {
		return nil, fmt.Errorf("%w: project", ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("scan project: %w", err)
	}
	return &p, nil
}
