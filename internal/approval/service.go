// Package approval implements the human validation layer of Obelix.
// Ordinary work runs autonomously; strategic and irreversible actions
// always go through an explicit, traceable approval. There is no bypass.
package approval

import (
	"errors"
	"fmt"

	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
)

// Status values for approvals.
const (
	StatusPending  = "pending"
	StatusApproved = "approved"
	StatusRejected = "rejected"
	StatusAuto     = "auto"
)

var errAlreadyDecided = errors.New("approval has already been decided")

// Service records and decides human validations, backed by the event log
// so decisions stay traceable.
type Service struct {
	store    *storage.Store
	clock    core.Clock
	required map[string]bool
}

// New builds an approval service. required lists the categories that must
// always be validated by a human (from execution.require_approval_for);
// requests for other categories are auto-approved by policy and still
// traced.
func New(store *storage.Store, required []string, clock core.Clock) *Service {
	m := map[string]bool{}
	for _, c := range required {
		m[c] = true
	}
	return &Service{store: store, clock: clock, required: m}
}

// Required reports whether a category needs human validation.
func (s *Service) Required(category string) bool { return s.required[category] }

// Request opens an approval. Protected categories stay pending until a
// human decides; others are auto-approved by policy with a full trace.
func (s *Service) Request(projectID, kind, subject, reason string) (*storage.Approval, error) {
	if kind == "" {
		return nil, fmt.Errorf("approval kind must not be empty")
	}
	if subject == "" {
		return nil, fmt.Errorf("approval subject must not be empty")
	}
	now := core.FormatTime(s.clock())
	a := &storage.Approval{
		ID:        core.NewID("apr"),
		ProjectID: projectID,
		Kind:      kind,
		Subject:   subject,
		Reason:    reason,
		Status:    StatusPending,
		CreatedAt: now,
	}
	if !s.required[kind] {
		a.Status = StatusAuto
		a.DecidedBy = "policy"
		a.DecidedAt = now
	}
	if err := s.store.CreateApproval(*a); err != nil {
		return nil, err
	}
	if _, err := s.store.AppendEvent(storage.Event{
		OccurredAt: now,
		ProjectID:  projectID,
		Actor:      "obelix",
		Kind:       "approval.requested",
		Subject:    kind + ": " + subject,
		Payload:    fmt.Sprintf(`{"approval_id":%q,"status":%q}`, a.ID, a.Status),
	}); err != nil {
		return nil, err
	}
	return a, nil
}

// Decide records the human decision for a pending approval. A decided
// approval can never be decided again.
func (s *Service) Decide(id string, approved bool, by, note string) (*storage.Approval, error) {
	if by == "" {
		return nil, fmt.Errorf("decision must record who approved or rejected")
	}
	a, err := s.store.GetApproval(id)
	if err != nil {
		return nil, err
	}
	if a.Status != StatusPending {
		return nil, fmt.Errorf("%w: %s is %s", errAlreadyDecided, id, a.Status)
	}
	status := StatusRejected
	if approved {
		status = StatusApproved
	}
	now := core.FormatTime(s.clock())
	if err := s.store.UpdateApprovalDecision(id, status, by, now, note); err != nil {
		return nil, err
	}
	a.Status, a.DecidedBy, a.DecidedAt, a.Note = status, by, now, note
	if _, err := s.store.AppendEvent(storage.Event{
		OccurredAt: now,
		ProjectID:  a.ProjectID,
		Actor:      "human:" + by,
		Kind:       "approval.decided",
		Subject:    a.Kind + ": " + a.Subject,
		Payload:    fmt.Sprintf(`{"approval_id":%q,"status":%q}`, a.ID, status),
	}); err != nil {
		return nil, err
	}
	return a, nil
}

// Pending lists the approvals still awaiting a human decision.
func (s *Service) Pending(projectID string) ([]storage.Approval, error) {
	all, err := s.store.ListApprovals(projectID)
	if err != nil {
		return nil, err
	}
	var pending []storage.Approval
	for _, a := range all {
		if a.Status == StatusPending {
			pending = append(pending, a)
		}
	}
	return pending, nil
}
