package storage

import "fmt"

// UpsertAgent inserts or updates an agent record keyed by name.
func (s *Store) UpsertAgent(a AgentRecord) error {
	enabled := 0
	if a.Enabled {
		enabled = 1
	}
	_, err := s.db.Exec(`INSERT INTO agents
			(id, name, provider, executable, arguments, detected_version, status,
			 config, departments, capabilities, enabled, last_detected_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			provider = excluded.provider,
			executable = excluded.executable,
			arguments = excluded.arguments,
			detected_version = excluded.detected_version,
			status = excluded.status,
			config = excluded.config,
			departments = excluded.departments,
			capabilities = excluded.capabilities,
			enabled = excluded.enabled,
			last_detected_at = excluded.last_detected_at,
			updated_at = excluded.updated_at`,
		a.ID, a.Name, a.Provider, a.Executable, a.Arguments, a.DetectedVersion, a.Status,
		a.Config, a.Departments, a.Capabilities, enabled, a.LastDetectedAt, a.CreatedAt, a.UpdatedAt)
	if err != nil {
		return fmt.Errorf("upsert agent: %w", err)
	}
	return nil
}

// ListAgents returns all known agents, oldest first.
func (s *Store) ListAgents() ([]AgentRecord, error) {
	rows, err := s.db.Query(`SELECT id, name, provider, executable, arguments, detected_version, status,
			config, departments, capabilities, enabled, last_detected_at, created_at, updated_at
		FROM agents ORDER BY ` + timeOrder("created_at", false, "id"))
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	defer rows.Close()
	var out []AgentRecord
	for rows.Next() {
		var a AgentRecord
		var enabled int
		if err := rows.Scan(&a.ID, &a.Name, &a.Provider, &a.Executable, &a.Arguments, &a.DetectedVersion, &a.Status,
			&a.Config, &a.Departments, &a.Capabilities, &enabled, &a.LastDetectedAt, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan agent: %w", err)
		}
		a.Enabled = enabled != 0
		out = append(out, a)
	}
	return out, rows.Err()
}
