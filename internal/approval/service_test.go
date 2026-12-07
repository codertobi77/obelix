package approval

import (
	"errors"
	"testing"
	"time"

	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
)

func newTestService(t *testing.T, required []string) (*Service, *storage.Store) {
	t.Helper()
	path := t.TempDir() + "/obelix.db"
	s, err := storage.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(); err != nil {
		t.Fatal(err)
	}
	clock := core.Clock(func() time.Time { return time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC) })
	return New(s, required, clock), s
}

func TestRequestProtectedCategoryStaysPending(t *testing.T) {
	svc, _ := newTestService(t, []string{"deployment"})
	if !svc.Required("deployment") {
		t.Error("deployment must be required")
	}
	a, err := svc.Request("prj_1", "deployment", "push to production", "release v1")
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	if a.Status != StatusPending {
		t.Errorf("status = %q, want pending", a.Status)
	}
	pending, err := svc.Pending("prj_1")
	if err != nil || len(pending) != 1 {
		t.Fatalf("Pending = %v, %v", pending, err)
	}
}

func TestRequestUnprotectedCategoryAutoApproved(t *testing.T) {
	svc, _ := newTestService(t, []string{"deployment"})
	a, err := svc.Request("prj_1", "architecture", "read source files", "analysis")
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	if a.Status != StatusAuto || a.DecidedBy != "policy" {
		t.Errorf("unprotected category must be auto-approved, got %+v", a)
	}
	if pending, _ := svc.Pending("prj_1"); len(pending) != 0 {
		t.Errorf("auto approval must not be pending")
	}
}

func TestDecideLifecycle(t *testing.T) {
	svc, store := newTestService(t, []string{"deployment"})
	a, err := svc.Request("prj_1", "deployment", "push to production", "release v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Decide("prj_1", a.ID, true, "", ""); err == nil {
		t.Error("decision without actor must fail")
	}
	decided, err := svc.Decide("prj_1", a.ID, true, "tobi", "ship it")
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if decided.Status != StatusApproved || decided.DecidedBy != "tobi" {
		t.Errorf("decided = %+v", decided)
	}
	if _, err := svc.Decide("prj_1", a.ID, false, "tobi", ""); err == nil {
		t.Error("deciding twice must fail")
	}
	events, err := store.ListEvents("prj_1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2 (requested + decided)", len(events))
	}
	if events[0].Kind != "approval.decided" || events[1].Kind != "approval.requested" {
		t.Errorf("event kinds = %s, %s", events[0].Kind, events[1].Kind)
	}
}

func TestRequestValidation(t *testing.T) {
	svc, _ := newTestService(t, nil)
	if _, err := svc.Request("prj_1", "", "subject", ""); err == nil {
		t.Error("empty kind must fail")
	}
	if _, err := svc.Request("prj_1", "deployment", "", ""); err == nil {
		t.Error("empty subject must fail")
	}
}

// TestDecideRefusesForeignProject proves a decision on another project's
// approval is reported as missing and writes nothing: no status change and
// no event.
func TestDecideRefusesForeignProject(t *testing.T) {
	svc, store := newTestService(t, []string{"deployment"})
	a, err := svc.Request("prj_1", "deployment", "push to production", "release v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Decide("prj_2", a.ID, true, "tobi", ""); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("foreign decision = %v, want storage.ErrNotFound", err)
	}
	stored, err := store.GetApproval(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != StatusPending || stored.DecidedBy != "" {
		t.Errorf("foreign decision must not mutate the approval: %+v", stored)
	}
	events, err := store.ListEvents("prj_1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Kind != "approval.requested" {
		t.Errorf("foreign decision must not write an event: %+v", events)
	}
}
