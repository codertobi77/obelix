package storage

import "fmt"

// AppendEvent records a significant operation in the append-only event log.
func (s *Store) AppendEvent(e Event) (Event, error) {
	res, err := s.db.Exec(`INSERT INTO events (occurred_at, project_id, actor, kind, subject, payload)
		VALUES (?, ?, ?, ?, ?, ?)`,
		e.OccurredAt, e.ProjectID, e.Actor, e.Kind, e.Subject, e.Payload)
	if err != nil {
		return e, fmt.Errorf("append event: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return e, fmt.Errorf("append event: %w", err)
	}
	e.ID = id
	return e, nil
}

// ListEvents returns the most recent events for a project (all projects
// when projectID is empty), newest first. A limit <= 0 means 100.
func (s *Store) ListEvents(projectID string, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 100
	}
	q := `SELECT id, occurred_at, project_id, actor, kind, subject, payload FROM events`
	args := []any{}
	if projectID != "" {
		q += ` WHERE project_id = ?`
		args = append(args, projectID)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.OccurredAt, &e.ProjectID, &e.Actor, &e.Kind, &e.Subject, &e.Payload); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CountEvents returns the total number of recorded events. The count is
// maintained by migration 2 (a stats row kept in sync by a trigger), so
// reads never scan the append-only table.
func (s *Store) CountEvents() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT value FROM stats WHERE key = 'events'`).Scan(&n)
	if isNoRows(err) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("count events: %w", err)
	}
	return n, nil
}
