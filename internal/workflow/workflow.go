// Package workflow implements the workflow engine foundations: an
// explicit, linear state machine over the product lifecycle. An agent
// claiming completion is never enough: a step can only advance once its
// exit criteria have recorded evidence and any required approval is in.
package workflow

import (
	"errors"
	"fmt"
	"time"
)

// State is one explicit workflow state.
type State string

const (
	StateDiscovery        State = "discovery"
	StateSpecification    State = "specification"
	StateDesign           State = "design"
	StateArchitecture     State = "architecture"
	StateDevelopment      State = "development"
	StateQualityAssurance State = "quality_assurance"
	StateSecurityReview   State = "security_review"
	StateDelivery         State = "delivery"
	StateRetrospective    State = "retrospective"
	StateCompleted        State = "completed"
)

// Run status values.
const (
	StatusRunning   = "running"
	StatusSuspended = "suspended"
	StatusCompleted = "completed"
)

var (
	// ErrTransition is returned when a transition is not allowed.
	ErrTransition = errors.New("transition not allowed")
	// ErrApprovalRequired is returned when advancing a step that requires
	// a human approval which has not been recorded yet.
	ErrApprovalRequired = errors.New("human approval required before advancing")
	// ErrEvidenceRequired is returned when a step's exit criteria have
	// not been satisfied with recorded evidence.
	ErrEvidenceRequired = errors.New("exit criteria not satisfied")
	// ErrSuspended is returned when the run is suspended.
	ErrSuspended = errors.New("workflow run is suspended")
)

// Check is one deterministic verification attached to an exit criterion.
// Kind artifact_exists looks for an artifact of the given kind produced by
// the run and optionally requires substrings in its content. A criterion
// without a check is verified by a human approval.
type Check struct {
	// Criterion is the exit criterion this check verifies (exact text
	// of the corresponding Step.ExitCriteria entry).
	Criterion string `json:"criterion"`
	// Kind is the verification mechanism. v0.3 implements "artifact_exists".
	Kind string `json:"kind"`
	// Artifact is the expected artifact kind, e.g. "brief".
	Artifact string `json:"artifact,omitempty"`
	// Contains lists substrings that must appear in the artifact content.
	Contains []string `json:"contains,omitempty"`
}

// Check mechanisms implemented by the evidence validator.
const (
	CheckArtifactExists = "artifact_exists"
)

// Step is one stage of a workflow definition.
type Step struct {
	State           State  `json:"state"`
	Name            string `json:"name,omitempty"`
	Description     string `json:"description,omitempty"`
	Department      string `json:"department"`      // department ID
	Skill           string `json:"skill,omitempty"` // suggested gstack skill name
	SkillOptional   bool   `json:"skill_optional,omitempty"`
	Deliverable     string `json:"deliverable,omitempty"` // artifact kind produced by this step
	RequireApproval bool   `json:"require_approval"`      // human approval gate
	// ApprovalCategory optionally names the protected category this step
	// belongs to. The engine also derives categories from the step id, so a
	// declaration cannot hide a protected action by renaming the field; an
	// explicit category survives composition namespacing.
	ApprovalCategory string   `json:"approval_category,omitempty"`
	DependsOn        []string `json:"depends_on,omitempty"`
	ExitCriteria     []string `json:"exit_criteria"`    // one evidence entry per criterion
	Checks           []Check  `json:"checks,omitempty"` // deterministic verifications per criterion
	// Upstream lists the artifact kinds produced by earlier validated
	// steps that this step receives as reference data in its mission
	// context, in presentation order.
	Upstream []string `json:"upstream,omitempty"`
	// Context adds workflow-authored plain text to the mission context.
	Context []string `json:"context,omitempty"`
	// Operation names the lifecycle operation the engine executes for this
	// step (development, quality_assurance, security_review, delivery,
	// retrospective). Empty means "no special operation": the engine runs
	// the agent and the configured checks only.
	Operation string `json:"operation,omitempty"`
	// Scope lists path prefixes a Development change set may touch. A
	// change outside the declared scope is a blocking finding. Empty means
	// the whole project.
	Scope []string `json:"scope,omitempty"`
	// RequiredCapabilities are the adapter features the routed agent must
	// expose. An agent that cannot satisfy them is an explicit error.
	RequiredCapabilities []string `json:"required_capabilities,omitempty"`
}

// Lifecycle operations executed by the engine in addition to the generic
// agent execution and verification.
const (
	OperationDevelopment      = "development"
	OperationQualityAssurance = "quality_assurance"
	OperationSecurityReview   = "security_review"
	OperationDelivery         = "delivery"
	OperationRetrospective    = "retrospective"
)

// Definition describes the workflow: its ordered steps.
type Definition struct {
	ID           string `json:"id,omitempty"`
	Name         string `json:"name"`
	Version      string `json:"version,omitempty"`
	Source       string `json:"source,omitempty"`
	Description  string `json:"description,omitempty"`
	RequiresGoal bool   `json:"requires_goal,omitempty"`
	// Untrusted is set when the definition or one of its composed blocks
	// comes from a user/project library. The engine refuses such a
	// definition at run start unless the operator explicitly trusts it.
	Untrusted bool   `json:"untrusted,omitempty"`
	Steps     []Step `json:"steps"`
}

// Standard returns the canonical ΦBelix lifecycle:
// Discovery → Specification → Design → Architecture → Development →
// Quality Assurance → Security Review → Delivery → Retrospective.
// Steps carry their deliverable, approval gate and deterministic checks;
// the Discovery→Specification slice executed by the v0.3 engine derives
// from this single source of truth.
func Standard() Definition {
	return Definition{
		Name: "standard",
		Steps: []Step{
			{
				State:           StateDiscovery,
				Department:      "executive",
				Skill:           "office-hours",
				Deliverable:     "brief",
				RequireApproval: true,
				ExitCriteria:    []string{"opportunity brief captured", "idea challenged and validated"},
				Checks: []Check{{
					Criterion: "opportunity brief captured",
					Kind:      CheckArtifactExists,
					Artifact:  "brief",
					Contains:  []string{"## Opportunity brief", "## Objectives"},
				}},
			},
			{
				State:           StateSpecification,
				Department:      "product",
				Skill:           "spec",
				Deliverable:     "specification",
				RequireApproval: true,
				ExitCriteria:    []string{"specification written", "acceptance criteria agreed"},
				Checks: []Check{{
					Criterion: "specification written",
					Kind:      CheckArtifactExists,
					Artifact:  "specification",
					Contains:  []string{"## Specification"},
				}},
			},
			{
				State:           StateDesign,
				Department:      "design",
				Skill:           "design-consultation",
				Deliverable:     "design-direction",
				RequireApproval: true,
				ExitCriteria:    []string{"design direction documented", "ux direction agreed"},
				Checks: []Check{{
					Criterion: "design direction documented",
					Kind:      CheckArtifactExists,
					Artifact:  "design-direction",
					Contains: []string{
						"## UX Objectives",
						"## User Journeys",
						"## Information Architecture",
						"## Screens and Interfaces",
						"## Accessibility and Responsive Design",
					},
				}},
				Upstream: []string{"brief", "specification"},
			},
			{
				State:           StateArchitecture,
				Department:      "engineering",
				Skill:           "plan-eng-review",
				Deliverable:     "architecture",
				RequireApproval: true,
				ExitCriteria:    []string{"architecture documented", "architecture validated"},
				Checks: []Check{{
					Criterion: "architecture documented",
					Kind:      CheckArtifactExists,
					Artifact:  "architecture",
					Contains: []string{
						"## System Overview",
						"## Logical Architecture",
						"## Data Model",
						"## Technology Choices",
						"## Testing Strategy",
					},
				}},
				Upstream: []string{"brief", "specification", "design-direction"},
			},
			{
				State:        StateDevelopment,
				Department:   "engineering",
				Deliverable:  "implementation",
				Operation:    OperationDevelopment,
				ExitCriteria: []string{"implementation produced", "planned work merged", "tests pass"},
				Checks: []Check{{
					Criterion: "implementation produced",
					Kind:      CheckArtifactExists,
					Artifact:  "implementation",
				}},
				Upstream: []string{"architecture", "specification", "design-direction"},
			},
			{
				State:        StateQualityAssurance,
				Department:   "quality",
				Skill:        "qa",
				Deliverable:  "qa-report",
				Operation:    OperationQualityAssurance,
				ExitCriteria: []string{"qa report produced", "known issues triaged"},
				Checks: []Check{{
					Criterion: "qa report produced",
					Kind:      CheckArtifactExists,
					Artifact:  "qa-report",
					Contains:  []string{"## QA Summary", "## Test Results", "## Known Issues"},
				}},
				Upstream: []string{"implementation", "architecture", "specification"},
			},
			{
				State:        StateSecurityReview,
				Department:   "quality",
				Skill:        "cso",
				Deliverable:  "security-review",
				Operation:    OperationSecurityReview,
				ExitCriteria: []string{"security review passed"},
				Checks: []Check{{
					Criterion: "security review passed",
					Kind:      CheckArtifactExists,
					Artifact:  "security-review",
					Contains:  []string{"## Security Summary", "## Findings", "## Mitigations"},
				}},
				Upstream: []string{"implementation", "architecture"},
			},
			{
				State:           StateDelivery,
				Department:      "operations",
				Skill:           "ship",
				Deliverable:     "release",
				Operation:       OperationDelivery,
				RequireApproval: true,
				ExitCriteria:    []string{"release prepared", "deployment approved"},
				Checks: []Check{{
					Criterion: "release prepared",
					Kind:      CheckArtifactExists,
					Artifact:  "release",
					Contains:  []string{"## Release Summary", "## Deployment Instructions", "## Rollback Plan"},
				}},
				Upstream: []string{"qa-report", "security-review", "implementation"},
			},
			{
				State:        StateRetrospective,
				Department:   "operations",
				Skill:        "retro",
				Deliverable:  "retrospective",
				Operation:    OperationRetrospective,
				ExitCriteria: []string{"retrospective recorded"},
				Checks: []Check{{
					Criterion: "retrospective recorded",
					Kind:      CheckArtifactExists,
					Artifact:  "retrospective",
					Contains:  []string{"## What Went Well", "## What Did Not", "## Actions"},
				}},
				Upstream: []string{"release", "qa-report"},
			},
		},
	}
}

// DiscoverySpecification returns the v0.3 execution slice: the first two
// steps of the standard lifecycle. Runs created by the v0.3 engine use
// this definition; completing it ends the run as completed.
func DiscoverySpecification() Definition {
	std := Standard()
	return Definition{Name: "discovery-specification", Steps: append([]Step(nil), std.Steps[:2]...)}
}

// DiscoveryToArchitecture returns the v0.4 execution slice: the first four
// steps of the standard lifecycle (Discovery, Specification, Design,
// Architecture). Runs created by the v0.4 engine use this definition;
// completing it ends the run as completed. Runs persisted by earlier
// versions keep their own historical definition.
func DiscoveryToArchitecture() Definition {
	std := Standard()
	return Definition{Name: "discovery-to-architecture", Steps: append([]Step(nil), std.Steps[:4]...)}
}

// Transition records one executed state change.
type Transition struct {
	From State     `json:"from"`
	To   State     `json:"to"`
	At   time.Time `json:"at"`
	Note string    `json:"note,omitempty"`
}

// Run is a workflow execution driven by the explicit state machine.
type Run struct {
	ID        string     `json:"id"`
	Def       Definition `json:"definition"`
	Current   State      `json:"current"`
	Status    string     `json:"status"`
	CreatedAt time.Time  `json:"created_at"`

	suspendedFrom State
	approved      map[State]bool
	evidence      map[State][]string
	history       []Transition
}

// NewRun starts a run at the first step of the definition.
func NewRun(id string, def Definition, now time.Time) (*Run, error) {
	if len(def.Steps) == 0 {
		return nil, fmt.Errorf("workflow %q has no steps", def.Name)
	}
	seen := map[State]bool{}
	for _, s := range def.Steps {
		if s.State == "" || s.State == StateCompleted {
			return nil, fmt.Errorf("workflow %q has invalid state %q", def.Name, s.State)
		}
		if seen[s.State] {
			return nil, fmt.Errorf("workflow %q repeats state %q", def.Name, s.State)
		}
		seen[s.State] = true
	}
	return &Run{
		ID:        id,
		Def:       def,
		Current:   def.Steps[0].State,
		Status:    StatusRunning,
		CreatedAt: now,
		approved:  map[State]bool{},
		evidence:  map[State][]string{},
	}, nil
}

// Steps returns the definition steps.
func (r *Run) Steps() []Step { return r.Def.Steps }

// StepAt returns the step matching a state.
func (r *Run) StepAt(s State) (Step, bool) {
	for _, st := range r.Def.Steps {
		if st.State == s {
			return st, true
		}
	}
	return Step{}, false
}

// History returns the transitions executed so far.
func (r *Run) History() []Transition { return append([]Transition(nil), r.history...) }

// Evidence returns the recorded evidence for a state.
func (r *Run) Evidence(s State) []string { return append([]string(nil), r.evidence[s]...) }

// IsApproved reports whether the human approval for a state is recorded.
func (r *Run) IsApproved(s State) bool { return r.approved[s] }

// CanAdvance validates the preconditions for advancing the current step
// and reports the first unmet one.
func (r *Run) CanAdvance() error {
	switch r.Status {
	case StatusCompleted:
		return fmt.Errorf("%w: run already completed", ErrTransition)
	case StatusSuspended:
		return ErrSuspended
	}
	step, ok := r.StepAt(r.Current)
	if !ok {
		return fmt.Errorf("%w: unknown current state %q", ErrTransition, r.Current)
	}
	if step.RequireApproval && !r.approved[r.Current] {
		return fmt.Errorf("%w: step %q requires approval", ErrApprovalRequired, r.Current)
	}
	if needed := len(step.ExitCriteria); needed > 0 && len(r.evidence[r.Current]) < needed {
		return fmt.Errorf("%w: step %q needs %d evidence entries, have %d",
			ErrEvidenceRequired, r.Current, needed, len(r.evidence[r.Current]))
	}
	return nil
}

// Advance moves the run to the next state and records the transition.
// Reaching the last step completes the run. Preconditions are enforced:
// no suspension, approvals in, exit criteria evidenced.
func (r *Run) Advance(now time.Time) (Transition, error) {
	if err := r.CanAdvance(); err != nil {
		return Transition{}, err
	}
	var to State
	if i := r.indexOf(r.Current); i+1 < len(r.Def.Steps) {
		to = r.Def.Steps[i+1].State
	} else {
		to = StateCompleted
	}
	t := Transition{From: r.Current, To: to, At: now}
	r.history = append(r.history, t)
	if to == StateCompleted {
		r.Status = StatusCompleted
	}
	r.Current = to
	r.approved[to] = false
	delete(r.evidence, r.Current)
	return t, nil
}

// RecordEvidence attaches exit-criteria evidence to a state. One entry per
// criterion is required; the actual verification of that evidence is the
// responsibility of a later quality gate, never of the claiming agent.
func (r *Run) RecordEvidence(s State, evidence []string) error {
	if r.Status == StatusCompleted {
		return fmt.Errorf("%w: run already completed", ErrTransition)
	}
	step, ok := r.StepAt(s)
	if !ok {
		return fmt.Errorf("%w: unknown step %q", ErrTransition, s)
	}
	if needed := len(step.ExitCriteria); len(evidence) < needed {
		return fmt.Errorf("%w: step %q needs %d evidence entries, got %d",
			ErrEvidenceRequired, s, needed, len(evidence))
	}
	for i, e := range evidence {
		if len(e) > 200 {
			evidence[i] = e[:200]
		}
	}
	r.evidence[s] = append([]string(nil), evidence...)
	return nil
}

// MarkApproved records the human approval for the current step.
func (r *Run) MarkApproved() error {
	step, ok := r.StepAt(r.Current)
	if !ok {
		return fmt.Errorf("%w: unknown current state %q", ErrTransition, r.Current)
	}
	if r.Status != StatusRunning {
		return fmt.Errorf("%w: cannot approve while status is %q", ErrTransition, r.Status)
	}
	r.approved[r.Current] = true
	_ = step
	return nil
}

// Suspend pauses the run, remembering the active step.
func (r *Run) Suspend(reason string, now time.Time) error {
	if r.Status != StatusRunning {
		return fmt.Errorf("%w: cannot suspend a %q run", ErrTransition, r.Status)
	}
	r.suspendedFrom = r.Current
	r.Status = StatusSuspended
	r.history = append(r.history, Transition{From: r.Current, To: State("suspended"), At: now, Note: reason})
	return nil
}

// Resume reactivates a suspended run at its remembered step.
func (r *Run) Resume(now time.Time) error {
	if r.Status != StatusSuspended {
		return fmt.Errorf("%w: cannot resume a %q run", ErrTransition, r.Status)
	}
	r.history = append(r.history, Transition{From: State("suspended"), To: r.suspendedFrom, At: now, Note: "resumed"})
	r.Status = StatusRunning
	return nil
}

func (r *Run) indexOf(s State) int {
	for i, st := range r.Def.Steps {
		if st.State == s {
			return i
		}
	}
	return -1
}
