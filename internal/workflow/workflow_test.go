package workflow

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

var now = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func newTestRun(t *testing.T) *Run {
	t.Helper()
	r, err := NewRun("run_1", Standard(), now)
	if err != nil {
		t.Fatalf("NewRun: %v", err)
	}
	return r
}

func TestNewRunStartsAtDiscovery(t *testing.T) {
	r := newTestRun(t)
	if r.Current != StateDiscovery || r.Status != StatusRunning {
		t.Errorf("run = %s/%s, want discovery/running", r.Current, r.Status)
	}
}

func TestNewRunRejectsEmptyAndDuplicateStates(t *testing.T) {
	if _, err := NewRun("r", Definition{Name: "empty"}, now); err == nil {
		t.Error("empty definition must be rejected")
	}
	dup := Definition{Name: "dup", Steps: []Step{
		{State: StateDiscovery}, {State: StateDiscovery},
	}}
	if _, err := NewRun("r", dup, now); err == nil {
		t.Error("duplicate states must be rejected")
	}
}

func TestAdvanceRequiresEvidenceAndApproval(t *testing.T) {
	r := newTestRun(t)
	// Discovery now carries an approval gate: it is checked first.
	if err := r.CanAdvance(); !errors.Is(err, ErrApprovalRequired) {
		t.Errorf("advance without approval must fail with ErrApprovalRequired, got: %v", err)
	}
	if err := r.RecordEvidence(StateDiscovery, []string{"only one"}); !errors.Is(err, ErrEvidenceRequired) {
		t.Errorf("partial evidence must be rejected, got: %v", err)
	}
	if err := r.RecordEvidence(StateDiscovery, []string{"brief captured", "idea validated"}); err != nil {
		t.Fatalf("RecordEvidence: %v", err)
	}
	if err := r.MarkApproved(); err != nil {
		t.Fatalf("MarkApproved: %v", err)
	}
	tr, err := r.Advance(now)
	if err != nil {
		t.Fatalf("Advance after evidence and approval: %v", err)
	}
	if tr.From != StateDiscovery || tr.To != StateSpecification {
		t.Errorf("transition = %s -> %s", tr.From, tr.To)
	}
}

func TestAdvanceThroughLifecycle(t *testing.T) {
	r := newTestRun(t)
	for i := 0; i < len(r.Steps()); i++ {
		step, _ := r.StepAt(r.Current)
		if len(step.ExitCriteria) > 0 {
			ev := make([]string, len(step.ExitCriteria))
			for j := range step.ExitCriteria {
				ev[j] = "evidence " + step.ExitCriteria[j]
			}
			if err := r.RecordEvidence(r.Current, ev); err != nil {
				t.Fatalf("RecordEvidence(%s): %v", r.Current, err)
			}
		}
		if step.RequireApproval {
			if _, err := r.Advance(now); !errors.Is(err, ErrApprovalRequired) {
				t.Fatalf("advancing %s without approval must fail, got: %v", r.Current, err)
			}
			if err := r.MarkApproved(); err != nil {
				t.Fatalf("MarkApproved: %v", err)
			}
		}
		tr, err := r.Advance(now)
		if err != nil {
			t.Fatalf("Advance from %s: %v", r.Current, err)
		}
		if tr.From != step.State {
			t.Errorf("transition from = %s, want %s", tr.From, step.State)
		}
	}
	if r.Current != StateCompleted || r.Status != StatusCompleted {
		t.Errorf("final state = %s/%s, want completed/completed", r.Current, r.Status)
	}
	if len(r.History()) != len(r.Steps()) {
		t.Errorf("history has %d transitions, want %d", len(r.History()), len(r.Steps()))
	}
	// Completed runs are frozen.
	if _, err := r.Advance(now); !errors.Is(err, ErrTransition) {
		t.Errorf("advancing a completed run must fail, got: %v", err)
	}
	if err := r.RecordEvidence(StateDiscovery, []string{"x", "y"}); !errors.Is(err, ErrTransition) {
		t.Errorf("evidence on a completed run must fail, got: %v", err)
	}
}

func TestApprovalGate(t *testing.T) {
	r := newTestRun(t)
	// Jump straight to architecture by walking the definition steps.
	for r.Current != StateArchitecture {
		step, _ := r.StepAt(r.Current)
		ev := make([]string, len(step.ExitCriteria))
		for j := range step.ExitCriteria {
			ev[j] = "evidence"
		}
		if err := r.RecordEvidence(r.Current, ev); err != nil {
			t.Fatalf("RecordEvidence(%s): %v", r.Current, err)
		}
		if step.RequireApproval {
			if err := r.MarkApproved(); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.Advance(now); err != nil {
			t.Fatalf("Advance(%s): %v", r.Current, err)
		}
	}
	if _, err := r.Advance(now); !errors.Is(err, ErrApprovalRequired) {
		t.Errorf("architecture without approval must fail, got: %v", err)
	}
	if err := r.MarkApproved(); err != nil {
		t.Fatal(err)
	}
	// Approval alone is not enough: exit criteria still gate the step.
	if _, err := r.Advance(now); !errors.Is(err, ErrEvidenceRequired) {
		t.Errorf("architecture without evidence must fail, got: %v", err)
	}
	if err := r.RecordEvidence(StateArchitecture, []string{"architecture documented", "architecture validated"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Advance(now); err != nil {
		t.Fatalf("Advance after approval and evidence: %v", err)
	}
	if r.Current != StateDevelopment {
		t.Errorf("current = %s, want development", r.Current)
	}
}

func TestSuspendResume(t *testing.T) {
	r := newTestRun(t)
	if err := r.Suspend("waiting for user", now); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if r.Status != StatusSuspended {
		t.Errorf("status = %s, want suspended", r.Status)
	}
	if _, err := r.Advance(now); !errors.Is(err, ErrSuspended) {
		t.Errorf("advance while suspended must fail, got: %v", err)
	}
	if err := r.Resume(now); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if r.Status != StatusRunning || r.Current != StateDiscovery {
		t.Errorf("after resume = %s at %s, want running at discovery", r.Status, r.Current)
	}
	// Double suspend / resume of a running run must fail.
	if err := r.Resume(now); !errors.Is(err, ErrTransition) {
		t.Errorf("resume of a running run must fail, got: %v", err)
	}
}

func TestEvidenceEvidenceTruncation(t *testing.T) {
	r := newTestRun(t)
	long := make([]string, 2)
	for i := range long {
		long[i] = string(make([]byte, 500))
	}
	if err := r.RecordEvidence(StateDiscovery, long); err != nil {
		t.Fatalf("RecordEvidence: %v", err)
	}
	for _, e := range r.Evidence(StateDiscovery) {
		if len(e) > 200 {
			t.Errorf("evidence entry not truncated: %d bytes", len(e))
		}
	}
}

func TestStandardDefinitionCoversLifecycle(t *testing.T) {
	def := Standard()
	if def.Name != "standard" {
		t.Errorf("name = %q", def.Name)
	}
	want := []State{StateDiscovery, StateSpecification, StateDesign, StateArchitecture,
		StateDevelopment, StateQualityAssurance, StateSecurityReview, StateDelivery, StateRetrospective}
	if len(def.Steps) != len(want) {
		t.Fatalf("standard has %d steps, want %d", len(def.Steps), len(want))
	}
	for i, s := range want {
		if def.Steps[i].State != s {
			t.Errorf("step[%d] = %s, want %s", i, def.Steps[i].State, s)
		}
		for _, dep := range []string{def.Steps[i].Department} {
			if dep == "" {
				t.Errorf("step %s has no department", s)
			}
		}
	}
	for _, i := range []int{0, 1, 2, 3, 7} {
		if !def.Steps[i].RequireApproval {
			t.Errorf("step %s must require approval", def.Steps[i].State)
		}
	}
	for _, i := range []int{4, 5, 6, 8} {
		if def.Steps[i].RequireApproval {
			t.Errorf("step %s must not require approval", def.Steps[i].State)
		}
	}
	if def.Steps[2].Deliverable != "design-direction" || def.Steps[3].Deliverable != "architecture" {
		t.Errorf("deliverables = %q, %q", def.Steps[2].Deliverable, def.Steps[3].Deliverable)
	}
	if len(def.Steps[2].Checks) != 1 || len(def.Steps[3].Checks) != 1 {
		t.Errorf("design and architecture must carry a deterministic check")
	}
}

func TestDiscoverySpecificationSlice(t *testing.T) {
	def := DiscoverySpecification()
	if def.Name != "discovery-specification" {
		t.Errorf("name = %q", def.Name)
	}
	if len(def.Steps) != 2 || def.Steps[0].State != StateDiscovery || def.Steps[1].State != StateSpecification {
		t.Fatalf("slice steps = %+v", def.Steps)
	}
	for _, s := range def.Steps {
		if !s.RequireApproval || len(s.Checks) != 1 || s.Deliverable == "" {
			t.Errorf("slice step %s must carry approval, checks and deliverable: %+v", s.State, s)
		}
	}
	if len(def.Steps[0].Checks[0].Contains) != 2 {
		t.Errorf("discovery check must require two sections: %+v", def.Steps[0].Checks)
	}
}

func TestDiscoveryToArchitectureSlice(t *testing.T) {
	def := DiscoveryToArchitecture()
	if def.Name != "discovery-to-architecture" {
		t.Errorf("name = %q", def.Name)
	}
	want := []State{StateDiscovery, StateSpecification, StateDesign, StateArchitecture}
	if len(def.Steps) != 4 {
		t.Fatalf("slice has %d steps, want 4", len(def.Steps))
	}
	for i, s := range want {
		if def.Steps[i].State != s {
			t.Errorf("step[%d] = %s, want %s", i, def.Steps[i].State, s)
		}
		if !def.Steps[i].RequireApproval {
			t.Errorf("step %s must require approval", s)
		}
		if def.Steps[i].Deliverable == "" {
			t.Errorf("step %s must declare a deliverable", s)
		}
	}
	if got := def.Steps[2].Upstream; len(got) != 2 || got[0] != "brief" || got[1] != "specification" {
		t.Errorf("design upstream = %v, want [brief specification]", got)
	}
	if got := def.Steps[3].Upstream; len(got) != 3 || got[2] != "design-direction" {
		t.Errorf("architecture upstream = %v, want [brief specification design-direction]", got)
	}
	if def.Steps[0].Upstream != nil || def.Steps[1].Upstream != nil {
		t.Errorf("discovery and specification must have no upstream")
	}
}

func TestStepChecksJSONRoundTrip(t *testing.T) {
	def := DiscoverySpecification()
	data, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	var back Definition
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(def, back) {
		t.Errorf("definition does not survive JSON round-trip:\n got %+v\nwant %+v", back, def)
	}
}
