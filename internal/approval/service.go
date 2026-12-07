// Package approval implements the human validation layer of ΦBelix.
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

// atomic runs fn inside a transaction when the store is not already in
// one, so services stay coherent whether or not their caller composed
// them into a larger transaction.
func (s *Service) atomic(fn func(tx *storage.Store) error) error {
	if s.store.InTx() {
		return fn(s.store)
	}
	return s.store.Tx(fn)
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
	if err := s.atomic(func(tx *storage.Store) error {
		if err := tx.CreateApproval(*a); err != nil {
			return err
		}
		_, err := tx.AppendEvent(storage.Event{
			OccurredAt: now,
			ProjectID:  projectID,
			Actor:      "obelix",
			Kind:       "approval.requested",
			Subject:    kind + ": " + subject,
			Payload:    fmt.Sprintf(`{"approval_id":%q,"status":%q}`, a.ID, a.Status),
		})
		return err
	}); err != nil {
		return nil, err
	}
	return a, nil
}

// RequestStep opens the approval of a workflow step gate. Unlike policy
// approvals, step gates are definition-driven: the decision always
// belongs to a human, whatever execution.require_approval_for contains.
// The approval is attached to the run so the orchestration engine can
// apply the decision atomically.
func (s *Service) RequestStep(projectID, runID, step, subject, reason string) (*storage.Approval, error) {
	return s.requestStep("workflow_step", projectID, runID, step, subject, reason)
}

// RequestStepPre opens the gate that authorizes a protected action category
// before the step executes. A post-execution approval cannot undo a
// deployment or a destructive action, so the engine asks first and only
// launches the agent once a human granted the action.
func (s *Service) RequestStepPre(projectID, runID, step, subject, reason string) (*storage.Approval, error) {
	return s.requestStep("workflow_step_pre", projectID, runID, step, subject, reason)
}

func (s *Service) requestStep(kind, projectID, runID, step, subject, reason string) (*storage.Approval, error) {
	if subject == "" {
		return nil, fmt.Errorf("approval subject must not be empty")
	}
	now := core.FormatTime(s.clock())
	a := &storage.Approval{
		ID:        core.NewID("apr"),
		ProjectID: projectID,
		RunID:     runID,
		Step:      step,
		Kind:      kind,
		Subject:   subject,
		Reason:    reason,
		Status:    StatusPending,
		CreatedAt: now,
	}
	if err := s.atomic(func(tx *storage.Store) error {
		if err := tx.CreateApproval(*a); err != nil {
			return err
		}
		_, err := tx.AppendEvent(storage.Event{
			OccurredAt: now,
			ProjectID:  projectID,
			Actor:      "obelix",
			Kind:       "approval.requested",
			Subject:    a.Kind + ": " + subject,
			Payload:    fmt.Sprintf(`{"approval_id":%q,"status":%q,"run_id":%q,"step":%q}`, a.ID, a.Status, runID, step),
		})
		return err
	}); err != nil {
		return nil, err
	}
	return a, nil
}

// Decide records the human decision for a pending approval. The approval
// must belong to projectID; a foreign approval is reported as missing and is
// never mutated. A decided approval can never be decided again.
func (s *Service) Decide(projectID, id string, approved bool, by, note string) (*storage.Approval, error) {
	if by == "" {
		return nil, fmt.Errorf("decision must record who approved or rejected")
	}
	a, err := s.store.GetApprovalForProject(projectID, id)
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
	if err := s.atomic(func(tx *storage.Store) error {
		if err := tx.UpdateApprovalDecision(id, status, by, now, note); err != nil {
			return err
		}
		_, err := tx.AppendEvent(storage.Event{
			OccurredAt: now,
			ProjectID:  a.ProjectID,
			Actor:      "human:" + by,
			Kind:       "approval.decided",
			Subject:    a.Kind + ": " + a.Subject,
			Payload:    fmt.Sprintf(`{"approval_id":%q,"status":%q}`, a.ID, status),
		})
		return err
	}); err != nil {
		return nil, err
	}
	a.Status, a.DecidedBy, a.DecidedAt, a.Note = status, by, now, note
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
