// Package orchestration drives the ΦBelix agency engine: it turns a
// terminal command into a real, persisted workflow execution — resolving
// the department, skill and agent, building a bounded mission context,
// running the external agent, recording artifacts and evidence, requesting
// human approvals and recovering from interrupted executions. The engine
// contains no provider-specific logic: agents are external processes.
package orchestration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/obelix-agency/obelix/internal/agent"
	"github.com/obelix-agency/obelix/internal/agentruntime"
	"github.com/obelix-agency/obelix/internal/approval"
	"github.com/obelix-agency/obelix/internal/artifact"
	"github.com/obelix-agency/obelix/internal/config"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/department"
	"github.com/obelix-agency/obelix/internal/evidence"
	"github.com/obelix-agency/obelix/internal/gstack"
	"github.com/obelix-agency/obelix/internal/project"
	"github.com/obelix-agency/obelix/internal/skill"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/verify"
	"github.com/obelix-agency/obelix/internal/workflow"
	"github.com/obelix-agency/obelix/internal/workflowdef"
	"github.com/obelix-agency/obelix/internal/workflowpolicy"
	"github.com/obelix-agency/obelix/internal/workspace"
)

// Deps wires the engine to the existing services. The agent and skill
// accessors are lazy: they are only resolved when a step actually runs.
type Deps struct {
	Store     *storage.Store
	Cfg       *config.Config
	Agent     func() (agent.Agent, bool)
	Skills    func() ([]skill.Skill, []skill.Issue, error)
	Projects  *project.Service
	Artifacts *artifact.Service
	Clock     core.Clock
	// Registry resolves declarative workflows (built-in, user, project).
	// When nil, only the built-in compatibility slice is available.
	Registry *workflowdef.Registry
	// Runtime is the multi-agent execution runtime. When nil, the legacy
	// Agent accessor is used (single agent, no routing plan).
	Runtime func() (*agentruntime.Runner, error)
	// AttemptsDir is where captured agent output is written. Empty disables
	// output files; the attempt metadata row is always recorded.
	AttemptsDir string
	// Workspaces isolates the Development step in a Git worktree or a
	// bounded copy. When nil the agent keeps working in the project root.
	Workspaces *workspace.Manager
	// Verifier runs the controlled verification suite. When nil, checks
	// configured for a step are not executed.
	Verifier *verify.Engine
}

// Engine coordinates the Discovery→Specification vertical slice and the
// recovery of interrupted runs.
type Engine struct {
	deps Deps
	ctx  context.Context
}

// Approval kinds used by workflow step gates. Post-execution gates validate
// a deliverable; pre-execution gates authorize an action category before the
// agent runs.
const (
	approvalKindStep    = "workflow_step"
	approvalKindStepPre = "workflow_step_pre"
)

// DefaultWorkflowRef is the declarative workflow executed by
// `obelix run start discovery` and by runs without an explicit --workflow.
const DefaultWorkflowRef = "discovery-to-architecture"

// maxErrorExcerpt bounds the agent stderr kept in run errors.
const maxErrorExcerpt = 2 << 10 // 2 KiB

// New builds the engine. The execution context defaults to
// context.Background and can be replaced with SetContext so a CLI
// cancellation reaches the agent process.
func New(deps Deps) *Engine { return &Engine{deps: deps, ctx: context.Background()} }

// SetContext sets the context used for agent executions. A nil context is
// ignored: the engine always has a usable context.
func (e *Engine) SetContext(ctx context.Context) {
	if ctx != nil {
		e.ctx = ctx
	}
}

func (e *Engine) executionContext() context.Context {
	if e.ctx == nil {
		return context.Background()
	}
	return e.ctx
}

// runOptions are the persisted per-run options; they make --no-skill and
// the original objective visible in every later inspection of the run.
type runOptions struct {
	NoSkill   bool        `json:"no_skill,omitempty"`
	Goal      string      `json:"goal,omitempty"`
	AgentPlan *agent.Plan `json:"agent_plan,omitempty"`
}

func runOptionsJSON(noSkill bool, goal string, plan *agent.Plan) string {
	b, _ := json.Marshal(runOptions{NoSkill: noSkill, Goal: goal, AgentPlan: plan})
	return string(b)
}

func parseRunOptions(raw string) runOptions {
	var o runOptions
	_ = json.Unmarshal([]byte(raw), &o)
	return o
}

func jsonPayload(fields map[string]string) string {
	b, _ := json.Marshal(fields)
	return string(b)
}

// Start creates a brand-new run of the default workflow and executes its
// first step. Failures happen before anything is persisted when they can be
// detected early (no agent, parallelism unsupported, skill unavailable
// without --no-skill, invalid workflow reference).
func (e *Engine) Start(proj *storage.Project, goal string, noSkill bool) (*storage.WorkflowRun, error) {
	return e.StartWorkflow(proj, StartOptions{Goal: goal, NoSkill: noSkill})
}

// StartOptions carries the per-run choices of `run start`.
type StartOptions struct {
	// Ref selects a declarative workflow (id or id@version). Empty selects
	// the built-in default.
	Ref string
	// Goal is the mission objective handed to the agent.
	Goal string
	// NoSkill runs on the department role alone.
	NoSkill bool
	// TrustNonBuiltin acknowledges that a user/project definition may
	// contain text that influences the agent. It is required for every
	// non-builtin workflow, including a builtin that composes one.
	TrustNonBuiltin bool
}

// StartWorkflow creates a new run of the workflow referenced by opts.Ref
// and executes its first step. An empty reference selects the default
// workflow.
func (e *Engine) StartWorkflow(proj *storage.Project, opts StartOptions) (*storage.WorkflowRun, error) {
	if err := e.checkPolicy(); err != nil {
		return nil, err
	}
	if _, ok := e.deps.Agent(); !ok {
		return nil, ErrNoAgent
	}
	def, err := e.resolveDefinition(opts.Ref, opts.TrustNonBuiltin)
	if err != nil {
		return nil, err
	}
	if def.RequiresGoal && strings.TrimSpace(opts.Goal) == "" {
		return nil, fmt.Errorf("workflow %q requires a goal: pass --goal \"...\"", def.Name)
	}
	if _, _, err := e.resolveSkill(def.Steps[0], opts.NoSkill); err != nil {
		return nil, err
	}
	plan, err := e.buildAgentPlan(def)
	if err != nil {
		return nil, err
	}

	now := core.FormatTime(e.deps.Clock())
	defJSON, _ := json.Marshal(def)
	var run *storage.WorkflowRun
	err = e.deps.Store.Tx(func(tx *storage.Store) error {
		// Every run owns an immutable snapshot of the exact definition it
		// executes: editing a YAML file later never rewrites this row, and
		// resuming the run always reads this snapshot.
		wid := core.NewID("wfl")
		if err := tx.CreateWorkflow(storage.Workflow{
			ID: wid, ProjectID: proj.ID, Name: workflowKey(def),
			Definition: string(defJSON), CreatedAt: now,
		}); err != nil {
			return err
		}
		run = &storage.WorkflowRun{
			ID:           core.NewID("run"),
			WorkflowID:   wid,
			ProjectID:    proj.ID,
			CurrentState: string(def.Steps[0].State),
			Status:       storage.RunPending,
			StartedAt:    now,
			UpdatedAt:    now,
			Options:      runOptionsJSON(opts.NoSkill, opts.Goal, plan),
		}
		if err := tx.CreateRun(*run); err != nil {
			return err
		}
		_, err = tx.AppendEvent(storage.Event{
			OccurredAt: now, ProjectID: proj.ID, Actor: "obelix",
			Kind: "run.started", Subject: def.Name,
			Payload: jsonPayload(map[string]string{
				"run_id": run.ID, "workflow": def.Name,
				"workflow_id": def.ID, "version": def.Version, "source": def.Source,
			}),
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return e.executeStep(proj, run, *def, opts.NoSkill, "")
}

// buildAgentPlan freezes the step→agent routing decision at run start when
// a runtime is configured. A missing route fails the start instead of
// silently picking another agent later.
func (e *Engine) buildAgentPlan(def *workflow.Definition) (*agent.Plan, error) {
	if e.deps.Runtime == nil {
		return nil, nil
	}
	runner, err := e.deps.Runtime()
	if err != nil {
		return nil, err
	}
	requests := make([]agent.RouteRequest, 0, len(def.Steps))
	for _, step := range def.Steps {
		requests = append(requests, agent.RouteRequest{
			Step:       string(step.State),
			Department: step.Department,
		})
	}
	plan, err := runner.Plan(requests)
	if err != nil {
		return nil, fmt.Errorf("agent routing: %w", err)
	}
	return &plan, nil
}

// resolveDefinition resolves a workflow reference through the declarative
// registry. An empty reference selects the default workflow: the built-in
// declarative definition (pinned to the builtin library so a project or
// user definition can never silently replace `run start discovery`). A
// non-builtin definition is refused unless the operator explicitly trusts
// it: workflow files are untrusted data that can influence the agent.
func (e *Engine) resolveDefinition(ref string, trustNonBuiltin bool) (*workflow.Definition, error) {
	var def *workflow.Definition
	if strings.TrimSpace(ref) == "" {
		if e.deps.Registry == nil {
			fallback := workflow.DiscoveryToArchitecture()
			def = &fallback
		} else {
			resolved, err := e.deps.Registry.ResolveFrom(DefaultWorkflowRef, workflowdef.SourceBuiltin)
			if err != nil {
				// Never silently fall back to the Go slice: the run would
				// execute a different definition than the one inspected.
				return nil, fmt.Errorf("default workflow %q is unavailable: %w", DefaultWorkflowRef, err)
			}
			def = resolved
		}
	} else {
		if e.deps.Registry == nil {
			return nil, fmt.Errorf("workflow %q requested but no workflow registry is configured", ref)
		}
		resolved, err := e.deps.Registry.Resolve(ref)
		if err != nil {
			return nil, err
		}
		def = resolved
	}
	if !trustNonBuiltin && (def.Untrusted || (def.Source != "" && def.Source != workflowdef.SourceBuiltin)) {
		source := def.Source
		if source == "" {
			source = "file"
		}
		shown := ref
		if strings.TrimSpace(shown) == "" {
			shown = DefaultWorkflowRef
		}
		return nil, fmt.Errorf("workflow %q comes from the %s library and may influence the agent; review it and pass --trust-workflow to run it", shown, source)
	}
	return def, nil
}

// workflowKey is the stable snapshot label stored in the workflows table:
// identity and version when the definition carries them, the display name
// otherwise (historical persisted definitions).
func workflowKey(def *workflow.Definition) string {
	switch {
	case def.ID != "" && def.Version != "":
		return def.ID + "@" + def.Version
	case def.ID != "":
		return def.ID
	default:
		return def.Name
	}
}

// Resume executes the current step of an existing run. It covers three
// situations: the normal progression to the next step, a retry after a
// failure (with the rejection feedback when present), and the recovery of
// a run whose executing process died.
func (e *Engine) Resume(proj *storage.Project, runID string, noSkill bool) (*storage.WorkflowRun, error) {
	if err := e.checkPolicy(); err != nil {
		return nil, err
	}
	if _, ok := e.deps.Agent(); !ok {
		return nil, ErrNoAgent
	}
	run, err := e.deps.Store.GetRun(runID)
	if err != nil {
		return nil, err
	}
	// Project isolation first: a run belongs to the project that started
	// it and may only be resumed from there, before any other check or
	// state change.
	if run.ProjectID != proj.ID {
		return nil, fmt.Errorf("run %s belongs to project %q, not to %q", run.ID, run.ProjectID, proj.ID)
	}
	switch run.Status {
	case storage.RunRunning:
		// A previous execution may have died. The per-run lock is the
		// liveness proof: acquiring it means the owner is gone.
		release, lockErr := e.acquireRunLock(run.ID)
		if lockErr != nil {
			return nil, fmt.Errorf("run %s is executing (owner %s, pid %d): %w", run.ID, run.OwnerID, run.PID, ErrLockHeld)
		}
		if err := e.reconcileInterrupted(run); err != nil {
			release()
			return nil, err
		}
		// Release before re-executing: executeStep re-acquires the lock.
		// Should another process grab it in between, that attempt fails
		// with ErrLockHeld — never a double execution.
		release()
	case storage.RunAwaitingApproval:
		return nil, fmt.Errorf("run %s is awaiting approval: run `obelix approvals list`", run.ID)
	case storage.RunCompleted, storage.RunCancelled:
		return nil, fmt.Errorf("run %s is %s", run.ID, run.Status)
	}
	def, err := e.runDefinition(run)
	if err != nil {
		return nil, err
	}
	feedback := run.Feedback
	return e.executeStep(proj, run, def, noSkill, feedback)
}

// Cancel stops a run that is not executing and not waiting for a decision.
// The run must belong to projectID; a foreign run is reported as missing and
// is never mutated.
func (e *Engine) Cancel(projectID, runID, by string) error {
	run, err := e.deps.Store.GetRunForProject(projectID, runID)
	if err != nil {
		return err
	}
	switch run.Status {
	case storage.RunRunning:
		return fmt.Errorf("run %s is executing (owner %s, pid %d)", run.ID, run.OwnerID, run.PID)
	case storage.RunAwaitingApproval:
		return fmt.Errorf("run %s is awaiting approval: decide it first with `obelix approvals approve|reject`", run.ID)
	case storage.RunCompleted:
		return fmt.Errorf("run %s is already completed", run.ID)
	case storage.RunCancelled:
		return fmt.Errorf("run %s is already cancelled", run.ID)
	}
	now := core.FormatTime(e.deps.Clock())
	prevStatus := run.Status
	err = e.deps.Store.Tx(func(tx *storage.Store) error {
		run.Status = storage.RunCancelled
		run.FinishedAt = now
		run.UpdatedAt = now
		run.OwnerID, run.PID = "", 0
		if err := tx.UpdateRunRuntime(*run, prevStatus); err != nil {
			return err
		}
		_, err := tx.AppendEvent(storage.Event{
			OccurredAt: now, ProjectID: run.ProjectID, Actor: "human:" + by,
			Kind: "run.cancelled", Subject: run.ID,
			Payload: jsonPayload(map[string]string{"run_id": run.ID}),
		})
		return err
	})
	if err != nil {
		return err
	}
	return nil
}

// OnApprovalDecided applies a human decision to the workflow-step approval
// it belongs to, atomically: approval update, evidence promotion, workflow
// transition, run update and events commit together or not at all. The
// approval and its run must belong to projectID; foreign records are
// reported as missing and are never mutated.
func (e *Engine) OnApprovalDecided(projectID, approvalID string, approved bool, by, note string) (*storage.WorkflowRun, error) {
	a, err := e.deps.Store.GetApprovalForProject(projectID, approvalID)
	if err != nil {
		return nil, err
	}
	if a.Kind != approvalKindStep && a.Kind != approvalKindStepPre {
		return nil, fmt.Errorf("approval %s is not a workflow step approval", approvalID)
	}
	if a.RunID == "" {
		return nil, fmt.Errorf("approval %s is not attached to a run", approvalID)
	}
	run, err := e.deps.Store.GetRunForProject(projectID, a.RunID)
	if err != nil {
		return nil, err
	}
	// A step approval belongs to the step it validates: the engine must
	// never apply it to another step's evidence.
	if a.Step != "" && a.Step != run.CurrentState {
		return nil, fmt.Errorf("%w: approval %s belongs to step %q but run %s is at %q",
			storage.ErrStatusConflict, approvalID, a.Step, run.ID, run.CurrentState)
	}
	if run.Status != storage.RunAwaitingApproval {
		return nil, fmt.Errorf("%w: run %s is %q, not awaiting approval", storage.ErrStatusConflict, run.ID, run.Status)
	}
	wf, err := e.deps.Store.GetWorkflow(run.WorkflowID)
	if err != nil {
		return nil, err
	}
	var def workflow.Definition
	if err := json.Unmarshal([]byte(wf.Definition), &def); err != nil {
		return nil, fmt.Errorf("workflow definition %s is unreadable: %w", wf.ID, err)
	}
	if a.Kind == approvalKindStepPre {
		return e.decidePreApproval(projectID, run, a, approved, by, note)
	}

	now := core.FormatTime(e.deps.Clock())
	err = e.deps.Store.Tx(func(tx *storage.Store) error {
		svc := approval.New(tx, e.deps.Cfg.Execution.RequireApprovalFor, e.deps.Clock)
		if _, err := svc.Decide(projectID, approvalID, approved, by, note); err != nil {
			return err
		}
		if !approved {
			run.Status = storage.RunFailed
			run.Error = "step rejected — revision requested"
			run.Feedback = note
			run.FinishedAt = now
			run.UpdatedAt = now
			run.OwnerID, run.PID = "", 0
			if err := tx.UpdateRunRuntime(*run, storage.RunAwaitingApproval); err != nil {
				return err
			}
			_, err = tx.AppendEvent(storage.Event{
				OccurredAt: now, ProjectID: run.ProjectID, Actor: "human:" + by,
				Kind: "run.failed", Subject: run.ID,
				Payload: jsonPayload(map[string]string{"run_id": run.ID, "reason": "rejected", "approval_id": approvalID}),
			})
			return err
		}

		// The approval is anchored to its own step: promote that step's
		// evidence only (fall back to the current state for approvals
		// created before the step column existed).
		promotedStep := run.CurrentState
		if a.Step != "" {
			promotedStep = a.Step
		}
		if _, err := tx.BumpEvidenceToPassed(run.ID, promotedStep, by, approvalID, now); err != nil {
			return err
		}
		fsm, err := runAt(def, run.ID, workflow.State(run.CurrentState))
		if err != nil {
			return err
		}
		rows, err := tx.ListEvidence(run.ID, run.CurrentState)
		if err != nil {
			return err
		}
		contents := make([]string, 0, len(rows))
		for _, row := range rows {
			contents = append(contents, row.Criterion+": "+row.Status)
		}
		if err := fsm.RecordEvidence(workflow.State(run.CurrentState), contents); err != nil {
			return fmt.Errorf("record persisted evidence: %w", err)
		}
		if err := fsm.MarkApproved(); err != nil {
			return err
		}
		transition, err := fsm.Advance(e.deps.Clock())
		if err != nil {
			return err
		}
		run.CurrentState = string(transition.To)
		run.Status = storage.RunPending
		if fsm.Status == workflow.StatusCompleted {
			run.Status = storage.RunCompleted
			run.FinishedAt = now
		}
		run.UpdatedAt = now
		run.OwnerID, run.PID = "", 0
		if err := tx.UpdateRunRuntime(*run, storage.RunAwaitingApproval); err != nil {
			return err
		}
		kind := "run.step_advanced"
		if run.Status == storage.RunCompleted {
			kind = "run.completed"
		}
		_, err = tx.AppendEvent(storage.Event{
			OccurredAt: now, ProjectID: run.ProjectID, Actor: "human:" + by,
			Kind: kind, Subject: run.ID,
			Payload: jsonPayload(map[string]string{"run_id": run.ID, "from": string(transition.From), "to": string(transition.To), "approval_id": approvalID}),
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return e.deps.Store.GetRun(run.ID)
}

// decidePreApproval applies a decision to a pre-execution gate. Approval
// authorizes the action and queues the step: the next `run resume` executes
// it. Rejection fails the run and records the revision feedback, exactly
// like a post-execution gate.
func (e *Engine) decidePreApproval(projectID string, run *storage.WorkflowRun, a *storage.Approval, approved bool, by, note string) (*storage.WorkflowRun, error) {
	now := core.FormatTime(e.deps.Clock())
	err := e.deps.Store.Tx(func(tx *storage.Store) error {
		svc := approval.New(tx, e.deps.Cfg.Execution.RequireApprovalFor, e.deps.Clock)
		if _, err := svc.Decide(projectID, a.ID, approved, by, note); err != nil {
			return err
		}
		if !approved {
			run.Status = storage.RunFailed
			run.Error = "step rejected before execution — revision requested"
			run.Feedback = note
			run.FinishedAt = now
			run.UpdatedAt = now
			run.OwnerID, run.PID = "", 0
			if err := tx.UpdateRunRuntime(*run, storage.RunAwaitingApproval); err != nil {
				return err
			}
			_, err := tx.AppendEvent(storage.Event{
				OccurredAt: now, ProjectID: run.ProjectID, Actor: "human:" + by,
				Kind: "run.failed", Subject: run.ID,
				Payload: jsonPayload(map[string]string{"run_id": run.ID, "reason": "rejected_before_execution", "approval_id": a.ID}),
			})
			return err
		}
		run.Status = storage.RunPending
		run.Error = ""
		run.FinishedAt = ""
		run.UpdatedAt = now
		run.OwnerID, run.PID = "", 0
		if err := tx.UpdateRunRuntime(*run, storage.RunAwaitingApproval); err != nil {
			return err
		}
		_, err := tx.AppendEvent(storage.Event{
			OccurredAt: now, ProjectID: run.ProjectID, Actor: "human:" + by,
			Kind: "run.pre_approval_granted", Subject: run.ID,
			Payload: jsonPayload(map[string]string{"run_id": run.ID, "step": a.Step, "approval_id": a.ID}),
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return e.deps.Store.GetRun(run.ID)
}

// executeStep runs one full step: begin (task + owner + lock), mission
// context, external agent, artifact, deterministic evidence checks, then
// the atomic transition to awaiting_approval, next step, completion or
// failure.
func (e *Engine) executeStep(proj *storage.Project, run *storage.WorkflowRun, def workflow.Definition, noSkill bool, feedback string) (*storage.WorkflowRun, error) {
	releaseExec, err := e.acquireExecutionLock()
	if err != nil {
		return nil, err
	}
	defer releaseExec()
	releaseRun, err := e.acquireRunLock(run.ID)
	if err != nil {
		return nil, err
	}
	defer releaseRun()

	opts := parseRunOptions(run.Options)
	step, idx, err := stepAt(def, workflow.State(run.CurrentState))
	if err != nil {
		return nil, err
	}
	dep, _ := department.Get(step.Department)
	if opts.AgentPlan != nil && e.deps.Runtime != nil {
		runner, err := e.deps.Runtime()
		if err != nil {
			return nil, err
		}
		if err := runner.ValidatePlan(*opts.AgentPlan); err != nil {
			return nil, fmt.Errorf("agent plan is no longer valid: %w", err)
		}
	}
	route, err := e.routeForStep(step, opts)
	if err != nil {
		return nil, err
	}
	taskAgentID := ""
	if route != nil {
		if err := checkCapabilities(step, &agentRoute{AgentID: route.AgentID, Capabilities: route.Capabilities}); err != nil {
			return nil, err
		}
		taskAgentID = route.AgentID
	} else if ag, ok := e.deps.Agent(); ok {
		taskAgentID = ag.Name()
	}
	sk, body, err := e.resolveSkill(step, noSkill || opts.NoSkill)
	if err != nil {
		return nil, err
	}
	attemptNumber, err := e.nextAttemptNumber(run.ID, string(step.State))
	if err != nil {
		return nil, err
	}
	attemptID := core.NewID("att")

	prevStatus := run.Status
	// Protected action categories are authorized before the agent runs.
	// The approval is attached to this run and step; once granted, a retry
	// of the same step does not ask again. This gate is engine policy: a
	// workflow file cannot disable it.
	if e.stepGates(step).PreApproval && !e.preApprovalGranted(run.ProjectID, run.ID, step) {
		return e.requestPreApproval(proj, run, step, prevStatus)
	}
	owner := core.NewID("own")
	now := e.deps.Clock()
	nowStr := core.FormatTime(now)
	task := storage.Task{
		ID: core.NewID("tsk"), RunID: run.ID, Step: string(step.State),
		DepartmentID: step.Department, SkillRef: skillName(sk), AgentID: taskAgentID,
		AttemptID: attemptID,
		Title:     fmt.Sprintf("%s — %s", step.State, dep.Name),
		Status:    storage.TaskInProgress, CreatedAt: nowStr, UpdatedAt: nowStr,
	}

	err = e.deps.Store.Tx(func(tx *storage.Store) error {
		if err := tx.CreateTask(task); err != nil {
			return err
		}
		run.Status = storage.RunRunning
		run.OwnerID = owner
		run.PID = os.Getpid()
		run.Feedback = "" // revision feedback is consumed by this attempt
		// A retry starts a new attempt: the previous attempt's failure is
		// already preserved in the event log, so the live run must not keep
		// reporting it as current.
		run.Error = ""
		run.FinishedAt = ""
		run.UpdatedAt = nowStr
		if err := tx.UpdateRunRuntime(*run, prevStatus); err != nil {
			return err
		}
		_, err := tx.AppendEvent(storage.Event{
			OccurredAt: nowStr, ProjectID: proj.ID, Actor: "obelix",
			Kind: "run.step_started", Subject: string(step.State),
			Payload: jsonPayload(map[string]string{
				"run_id": run.ID, "step": string(step.State),
				"skill": skillName(sk), "no_skill": fmt.Sprintf("%v", sk == nil),
				"owner": owner,
			}),
		})
		return err
	})
	if err != nil {
		return nil, err
	}

	// Reference deliverables from earlier validated steps are collected
	// and verified before the agent runs: a missing or corrupted upstream
	// document fails the attempt cleanly, with the task recorded as
	// failed and no agent process ever launched.
	upstream, upstreamNotes, err := e.collectUpstream(proj, run, step)
	if err != nil {
		return e.failAttemptReason(proj, run, task, err.Error(), nil)
	}

	// Pre-agent checks run before the agent call: a broken build or a
	// failing test suite prevents Quality Assurance from writing a report
	// about code that does not work. They are recorded as their own
	// verification campaign.
	if err := e.runPreAgentChecks(proj, run, task, step); err != nil {
		return e.failAttemptReason(proj, run, task, err.Error(), nil)
	}

	// The Development step runs in an isolated working tree: a clean Git
	// project in a detached worktree, a non-Git project in a bounded copy.
	// The user's repository is never modified by the agent and the
	// baseline is recorded before a single file is touched. A worktree is
	// a working isolation, not a security sandbox.
	workingDir := proj.RootPath
	var ws *workspace.Workspace
	if e.deps.Workspaces != nil && step.State == workflow.StateDevelopment {
		ws, err = e.deps.Workspaces.Prepare(e.executionContext(), proj, run.ID, attemptNumber)
		if err != nil {
			return e.failAttemptReason(proj, run, task, "development workspace: "+err.Error(), nil)
		}
		if err := e.saveWorkspace(ws, proj, run, task, step, attemptID); err != nil {
			reason := "recording workspace: " + err.Error()
			if derr := e.deps.Workspaces.DiscardPrepared(ws); derr != nil {
				reason += "; workspace left in place: " + derr.Error()
			}
			return e.failAttemptReason(proj, run, task, reason, nil)
		}
		workingDir = ws.Path
	}

	// Lifecycle operations that need deterministic engine data (the real
	// retrospective records, the change set inspected by QA/Security) render
	// it before the agent is asked for its report.
	operationData, err := e.operationContext(proj, run, task, step)
	if err != nil {
		return e.failAttemptReason(proj, run, task, err.Error(), nil)
	}

	mission := BuildContext(ContextInput{
		Project:       proj,
		RunID:         run.ID,
		Goal:          opts.Goal,
		Step:          step,
		StepIndex:     idx,
		StepCount:     len(def.Steps),
		Department:    dep,
		Skill:         sk,
		SkillBody:     body,
		Feedback:      feedback,
		Upstream:      upstream,
		UpstreamNotes: upstreamNotes,
		Progress:      e.progressLines(proj, run.ID),
		Workspace:     workspaceNote(ws),
		OperationData: operationData,
	})

	res, execErr := e.runAgent(agentRunInput{
		project:    proj,
		run:        run,
		task:       task,
		step:       step,
		attempt:    attemptNumber,
		agentID:    taskAgentID,
		route:      route,
		mission:    mission,
		workingDir: workingDir,
		workspace:  ws,
	})
	if execErr != nil || res == nil || res.ExitCode != 0 {
		if ws != nil {
			if serr := e.deps.Store.SetWorkspaceState(ws.ID, storage.WorkspaceStateFailed); serr != nil {
				// The attempt has already failed; the state error is
				// preserved in the failure reason, never swallowed.
				return e.failAttemptReason(proj, run, task, fmt.Sprintf("%s; recording workspace state: %v", describeAgentFailure(res, execErr), serr), res)
			}
		}
		return e.failAttempt(proj, run, task, res, execErr)
	}

	// Capture what the attempt actually changed before the step is allowed
	// to advance. The change set is the authoritative record: the agent's
	// own report is untrusted data and is never used as proof of work.
	var change *capturedChange
	if ws != nil {
		var err error
		change, err = e.captureChangeSet(proj, run, task, step, attemptNumber, taskAgentID, ws)
		if err != nil {
			return e.failAttempt(proj, run, task, res, err)
		}
	}

	// A declared scope makes the change set a policy decision: a change
	// outside it fails the step before any evidence is recorded.
	if err := e.checkScope(step, change); err != nil {
		return e.failAttempt(proj, run, task, res, err)
	}

	// The agent's output is untrusted data: it is stored verbatim as the
	// step artifact and later verified by checks and humans — never
	// executed, never trusted as a completion statement.
	if step.Deliverable != "" {
		opts := artifact.Options{
			Kind: step.Deliverable, SubDir: string(step.State), Content: res.Stdout, RunID: run.ID,
			Format: artifact.Markdown,
			Provenance: artifact.Provenance{
				Producer: "agent:" + taskAgentID, AgentID: taskAgentID,
				Step: string(step.State), TaskID: task.ID, AttemptID: attemptID,
				Source: "agent-stdout",
			},
		}
		if change != nil {
			opts.Provenance.ChangeSetID = change.ID
		}
		if _, err := e.deps.Artifacts.SaveWith(proj, opts); err != nil {
			return e.failAttempt(proj, run, task, res, err)
		}
	}
	// Delivery builds its deterministic manifest and notes, and refuses to
	// proceed unless Quality Assurance and Security Review passed. No
	// deployment is ever automatic.
	if step.Operation == workflow.OperationDelivery {
		if err := e.prepareDelivery(proj, run, task, step); err != nil {
			return e.failAttempt(proj, run, task, res, err)
		}
	}
	// The controlled verification suite runs after the attempt produced its
	// evidence and before the step may advance. A required failure blocks
	// the transition; human approval can never promote it.
	if err := e.runVerification(proj, run, task, step, ws, change); err != nil {
		return e.failAttempt(proj, run, task, res, err)
	}
	return e.finishAttempt(proj, run, def, step, task, res, now)
}

// agentRunInput describes one step execution to place on an agent.
type agentRunInput struct {
	project    *storage.Project
	run        *storage.WorkflowRun
	task       storage.Task
	step       workflow.Step
	attempt    int
	agentID    string
	route      *agent.Route
	mission    string
	workingDir string
	workspace  *workspace.Workspace
}

// dir is the directory the agent process runs in. A legacy or
// non-development step uses the project root.
func (in agentRunInput) dir() string {
	if in.workingDir != "" {
		return in.workingDir
	}
	return in.project.RootPath
}

// routeForStep returns the frozen route of a step. A run started before
// agent plans existed is routed on demand from the same registry, so an
// upgrade never strands an in-flight run.
func (e *Engine) routeForStep(step workflow.Step, opts runOptions) (*agent.Route, error) {
	if e.deps.Runtime == nil {
		return nil, nil
	}
	if opts.AgentPlan != nil {
		route, ok := opts.AgentPlan.For(string(step.State))
		if !ok {
			return nil, fmt.Errorf("agent plan has no route for step %q", step.State)
		}
		return &route, nil
	}
	runner, err := e.deps.Runtime()
	if err != nil {
		return nil, err
	}
	route, err := runner.Route(agentruntime.Request{
		Step:       string(step.State),
		Department: step.Department,
	})
	if err != nil {
		return nil, fmt.Errorf("agent routing: %w", err)
	}
	return &route, nil
}

// nextAttemptNumber counts the persisted executions of a step in this run.
// Attempts only grow; a resumed or retried step never reuses a number.
func (e *Engine) nextAttemptNumber(runID, step string) (int, error) {
	attempts, err := e.deps.Store.ListExecutionAttempts(runID)
	if err != nil {
		return 0, err
	}
	max := 0
	for _, a := range attempts {
		if a.Step == step && a.Attempt > max {
			max = a.Attempt
		}
	}
	// A task row is reserved before any side effect of the attempt
	// (workspace preparation included), so tasks count too: an attempt
	// that died before its execution row was written must never have
	// its number (and workspace path) reused by the retry.
	tasks, err := e.deps.Store.ListTasks(runID)
	if err != nil {
		return 0, err
	}
	taskCount := 0
	for _, t := range tasks {
		if t.Step == step {
			taskCount++
		}
	}
	if taskCount > max {
		max = taskCount
	}
	return max + 1, nil
}

// runAgent executes one step: through the multi-agent runtime when one is
// configured, through the legacy single-agent accessor otherwise. The
// execution context carries CLI cancellation. Every execution whose output
// exists is persisted before its outcome is interpreted.
func (e *Engine) runAgent(in agentRunInput) (*agent.Result, error) {
	ctx := e.executionContext()
	if e.deps.Runtime == nil {
		ag, ok := e.deps.Agent()
		if !ok {
			return nil, ErrNoAgent
		}
		res, err := ag.Execute(ctx, agent.Request{
			Instruction: in.mission,
			WorkingDir:  in.dir(),
		})
		if res != nil {
			if saveErr := e.saveLegacyAttempt(in, res); saveErr != nil && err == nil {
				err = fmt.Errorf("recording execution attempt: %w", saveErr)
			}
		}
		if res == nil && err == nil {
			err = errors.New("agent produced no result")
		}
		return res, err
	}
	runner, err := e.deps.Runtime()
	if err != nil {
		return nil, err
	}
	res, execErr := runner.Run(ctx, agentruntime.Request{
		RunID:                in.run.ID,
		TaskID:               in.task.ID,
		Step:                 string(in.step.State),
		Department:           in.step.Department,
		AgentID:              in.agentID,
		Attempt:              in.attempt,
		Instruction:          in.mission,
		WorkingDir:           in.dir(),
		Route:                in.route,
		RequiredCapabilities: in.step.RequiredCapabilities,
	})
	if res == nil {
		if execErr == nil {
			execErr = errors.New("agent produced no result")
		}
		return nil, execErr
	}
	if saveErr := e.saveAttempt(in, res); saveErr != nil {
		mapped := runtimeToAgentResult(res)
		if execErr != nil {
			return mapped, fmt.Errorf("%v; recording execution attempt: %w", execErr, saveErr)
		}
		return mapped, fmt.Errorf("recording execution attempt: %w", saveErr)
	}
	return runtimeToAgentResult(res), execErr
}

// runtimeToAgentResult maps the runtime outcome onto the engine's legacy
// result contract so the existing evidence and failure paths stay shared.
func runtimeToAgentResult(res *agentruntime.Result) *agent.Result {
	if res == nil {
		return nil
	}
	return &agent.Result{
		ExitCode:  res.ExitCode,
		Stdout:    res.Stdout,
		Stderr:    res.Stderr,
		Truncated: res.Truncated,
		Duration:  res.Duration,
		Timeout:   res.TimedOut,
		Cancelled: res.Cancelled,
	}
}

// saveAttempt persists one runtime execution: metadata in SQLite, captured
// streams in 0600 files. Secrets were already masked by the runtime.
func (e *Engine) saveAttempt(in agentRunInput, res *agentruntime.Result) error {
	routeJSON := "{}"
	if b, err := json.Marshal(res.Route); err == nil {
		routeJSON = string(b)
	}
	detectionJSON := "{}"
	if b, err := json.Marshal(res.Detection); err == nil {
		detectionJSON = string(b)
	}
	stdoutPath, err := e.writeAttemptStream(in, "stdout", res.Stdout)
	if err != nil {
		return err
	}
	stderrPath, err := e.writeAttemptStream(in, "stderr", res.Stderr)
	if err != nil {
		return err
	}
	return e.createAttempt(storage.ExecutionAttempt{
		ID:         attemptID(in.task),
		ProjectID:  in.project.ID,
		RunID:      in.run.ID,
		TaskID:     in.task.ID,
		Step:       string(in.step.State),
		Attempt:    in.attempt,
		AgentID:    res.AgentID,
		Provider:   res.Provider,
		Status:     res.Outcome,
		ExitCode:   res.ExitCode,
		TimedOut:   res.TimedOut,
		Cancelled:  res.Cancelled,
		DurationMS: res.Duration.Milliseconds(),
		StdoutPath: stdoutPath,
		StderrPath: stderrPath,
		Error:      res.Error,
		Route:      routeJSON,
		Detection:  detectionJSON,
		StartedAt:  core.FormatTime(res.StartedAt),
		FinishedAt: core.FormatTime(res.FinishedAt),
		CreatedAt:  core.FormatTime(e.deps.Clock()),
	})
}

// saveLegacyAttempt records an execution that did not go through a
// configured runtime: routing and detection are unknown, the outcome is
// derived from the exit code.
func (e *Engine) saveLegacyAttempt(in agentRunInput, res *agent.Result) error {
	status := "succeeded"
	switch {
	case res.Timeout:
		status = agentruntime.OutcomeTimeout
	case res.Cancelled:
		status = agentruntime.OutcomeCancelled
	case res.ExitCode != 0:
		status = agentruntime.OutcomeFailed
	}
	finished := e.deps.Clock()
	stdoutPath, err := e.writeAttemptStream(in, "stdout", res.Stdout)
	if err != nil {
		return err
	}
	stderrPath, err := e.writeAttemptStream(in, "stderr", res.Stderr)
	if err != nil {
		return err
	}
	return e.createAttempt(storage.ExecutionAttempt{
		ID:         attemptID(in.task),
		ProjectID:  in.project.ID,
		RunID:      in.run.ID,
		TaskID:     in.task.ID,
		Step:       string(in.step.State),
		Attempt:    in.attempt,
		AgentID:    in.task.AgentID,
		Status:     status,
		ExitCode:   res.ExitCode,
		TimedOut:   res.Timeout,
		Cancelled:  res.Cancelled,
		DurationMS: res.Duration.Milliseconds(),
		StdoutPath: stdoutPath,
		StderrPath: stderrPath,
		Route:      "{}",
		Detection:  "{}",
		StartedAt:  core.FormatTime(finished.Add(-res.Duration)),
		FinishedAt: core.FormatTime(finished),
		CreatedAt:  core.FormatTime(finished),
	})
}

func (e *Engine) createAttempt(a storage.ExecutionAttempt) error {
	return e.deps.Store.CreateExecutionAttempt(a)
}

// writeAttemptStream stores one captured stream outside the project and
// outside SQLite. An empty content or an unconfigured directory leaves the
// path empty rather than writing an empty file.
func (e *Engine) writeAttemptStream(in agentRunInput, stream, content string) (string, error) {
	if e.deps.AttemptsDir == "" || content == "" {
		return "", nil
	}
	dir := filepath.Join(e.deps.AttemptsDir, safeComponent(in.run.ID))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create attempts directory: %w", err)
	}
	name := fmt.Sprintf("%s-attempt%d.%s", safeComponent(string(in.step.State)), in.attempt, stream)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", fmt.Errorf("write %s stream: %w", stream, err)
	}
	return path, nil
}

// safeComponent keeps a path segment free of separators and traversal
// components. IDs and workflow states are already safe; this is defense in
// depth for values reaching the filesystem.
func safeComponent(value string) string {
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, value)
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "unknown"
	}
	return cleaned
}

func attemptID(task storage.Task) string {
	if task.AttemptID != "" {
		return task.AttemptID
	}
	return core.NewID("att")
}

// requestPreApproval pauses a run before its protected action executes and
// opens the human approval. No task is created and no agent is launched
// until the approval is granted and the run is resumed.
func (e *Engine) requestPreApproval(proj *storage.Project, run *storage.WorkflowRun, step workflow.Step, prevStatus string) (*storage.WorkflowRun, error) {
	now := core.FormatTime(e.deps.Clock())
	err := e.deps.Store.Tx(func(tx *storage.Store) error {
		run.Status = storage.RunAwaitingApproval
		run.Error = ""
		run.UpdatedAt = now
		run.OwnerID, run.PID = "", 0
		if err := tx.UpdateRunRuntime(*run, prevStatus); err != nil {
			return err
		}
		svc := approval.New(tx, e.deps.Cfg.Execution.RequireApprovalFor, e.deps.Clock)
		if _, err := svc.RequestStepPre(proj.ID, run.ID, string(step.State),
			fmt.Sprintf("%s — action %q requires approval before execution", step.State, step.Deliverable),
			"protected action category: a human must authorize this step before the agent runs"); err != nil {
			return err
		}
		_, err := tx.AppendEvent(storage.Event{
			OccurredAt: now, ProjectID: proj.ID, Actor: "obelix",
			Kind: "run.awaiting_pre_approval", Subject: run.ID,
			Payload: jsonPayload(map[string]string{"run_id": run.ID, "step": string(step.State)}),
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return e.deps.Store.GetRun(run.ID)
}

// preApprovalGranted reports whether a human already authorized this exact
// step of this run. Only an approved pre-execution gate counts.
func (e *Engine) preApprovalGranted(projectID, runID string, step workflow.Step) bool {
	approvals, err := e.deps.Store.ListApprovals(projectID)
	if err != nil {
		return false
	}
	for _, a := range approvals {
		if a.RunID == runID && a.Step == string(step.State) &&
			a.Kind == approvalKindStepPre && a.Status == approval.StatusApproved {
			return true
		}
	}
	return false
}

// resolveSkill connects the step to the dynamically discovered gstack
// skill: provenance comes from discovery, the instruction body from the
// SKILL.md file. A missing or unreadable skill is a typed error; gstack
// files are only read, never modified.
func (e *Engine) resolveSkill(step workflow.Step, noSkill bool) (*skill.Skill, string, error) {
	if noSkill || step.Skill == "" {
		return nil, "", nil
	}
	skills, _, err := e.deps.Skills()
	if err != nil {
		if step.SkillOptional {
			return nil, "", nil
		}
		return nil, "", &SkillUnavailableError{Skill: step.Skill, Reason: err.Error()}
	}
	for _, s := range skills {
		if s.Name != step.Skill {
			continue
		}
		loaded, body, err := gstack.LoadSkill(s.Path)
		if err != nil {
			if step.SkillOptional {
				return nil, "", nil
			}
			return nil, "", &SkillUnavailableError{Skill: step.Skill, Reason: err.Error()}
		}
		loaded.Provider = s.Provider
		return loaded, body, nil
	}
	if step.SkillOptional {
		return nil, "", nil
	}
	return nil, "", &SkillUnavailableError{Skill: step.Skill, Reason: "not found in the discovered gstack installation"}
}

// collectUpstream gathers the reference deliverables an earlier validated
// step of this run produced, in the order declared by the step. Artifacts
// from other runs or other projects are never considered. Each document is
// read once (the SHA-256 is computed on the read bytes and the same
// content is rendered), verified against its recorded hash, and bounded by
// the upstream budgets deterministically. A missing, unreadable or
// corrupted deliverable is an error: the step fails before any agent runs.
func (e *Engine) collectUpstream(proj *storage.Project, run *storage.WorkflowRun, step workflow.Step) ([]UpstreamDoc, []string, error) {
	if len(step.Upstream) == 0 {
		return nil, nil, nil
	}
	arts, err := e.deps.Store.ListArtifacts(proj.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("list artifacts for upstream: %w", err)
	}
	latest := map[string]storage.Artifact{}
	for _, a := range arts {
		if a.RunID != run.ID {
			continue
		}
		for _, kind := range step.Upstream {
			if a.Kind != kind {
				continue
			}
			// ListArtifacts returns the project's artifacts oldest first in
			// the canonical storage order (instant, then id). Overwriting the
			// slot keeps the last candidate — the same "latest" the evidence
			// checker and the artifacts checker select. Comparing CreatedAt as
			// text here would invert equal instants and mixed-precision
			// legacy timestamps.
			latest[kind] = a
		}
	}
	docs := make([]UpstreamDoc, 0, len(step.Upstream))
	var notes []string
	total := 0
	for _, kind := range step.Upstream {
		if len(docs) >= MaxUpstreamCount {
			notes = append(notes, fmt.Sprintf("(reference deliverable %q omitted: reference count budget exhausted)", kind))
			continue
		}
		a, ok := latest[kind]
		if !ok {
			return nil, nil, fmt.Errorf("%w: no artifact of kind %q was produced by run %s", ErrUpstreamMissing, kind, run.ID)
		}
		full, err := core.ResolveWithin(proj.RootPath, a.Path)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: reference deliverable %q unreadable: %v", ErrUpstreamIntegrity, a.Path, err)
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: reference deliverable %q unreadable: %v", ErrUpstreamIntegrity, a.Path, err)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != a.SHA256 {
			return nil, nil, fmt.Errorf("%w: reference deliverable %q does not match its recorded sha256", ErrUpstreamIntegrity, a.Path)
		}
		content := string(data)
		truncated := false
		if int64(len(content)) > MaxUpstreamPerArtifact {
			content = cutUTF8(content, MaxUpstreamPerArtifact)
			truncated = true
		}
		if total+len(content) > MaxUpstreamTotal {
			notes = append(notes, fmt.Sprintf("(reference deliverable %q omitted: total reference budget exhausted)", kind))
			continue
		}
		total += len(content)
		docs = append(docs, UpstreamDoc{Kind: kind, Path: a.Path, SHA256: a.SHA256, Content: content, Truncated: truncated})
	}
	return docs, notes, nil
}

// failAttempt records an unsuccessful attempt atomically: task failed,
// run failed with the reason, events. Uncertainty is never masked as
// success.
func (e *Engine) failAttempt(proj *storage.Project, run *storage.WorkflowRun, task storage.Task, res *agent.Result, execErr error) (*storage.WorkflowRun, error) {
	return e.failAttemptReason(proj, run, task, describeAgentFailure(res, execErr), res)
}

// failAttemptReason records an unsuccessful attempt with an explicit
// reason (agent failure, missing or corrupted upstream deliverable). A
// non-nil res records the agent execution event; a nil res (the agent
// never ran) does not.
func (e *Engine) failAttemptReason(proj *storage.Project, run *storage.WorkflowRun, task storage.Task, reason string, res *agent.Result) (*storage.WorkflowRun, error) {
	now := e.deps.Clock()
	nowStr := core.FormatTime(now)
	err := e.deps.Store.Tx(func(tx *storage.Store) error {
		task.Status = storage.TaskFailed
		task.UpdatedAt = nowStr
		if err := tx.UpdateTask(task); err != nil {
			return err
		}
		run.Status = storage.RunFailed
		run.Error = reason
		run.FinishedAt = nowStr
		run.UpdatedAt = nowStr
		run.OwnerID, run.PID = "", 0
		if err := tx.UpdateRunRuntime(*run, storage.RunRunning); err != nil {
			return err
		}
		if res != nil {
			if _, err := tx.AppendEvent(storage.Event{
				OccurredAt: nowStr, ProjectID: proj.ID, Actor: "agent:" + task.AgentID,
				Kind: "agent.executed", Subject: run.ID,
				Payload: jsonPayload(map[string]string{
					"run_id": run.ID, "task_id": task.ID, "exit_code": fmt.Sprintf("%d", res.ExitCode),
					"duration": res.Duration.String(), "truncated": fmt.Sprintf("%v", res.Truncated),
				}),
			}); err != nil {
				return err
			}
		}
		_, err := tx.AppendEvent(storage.Event{
			OccurredAt: nowStr, ProjectID: proj.ID, Actor: "obelix",
			Kind: "run.failed", Subject: run.ID,
			Payload: jsonPayload(map[string]string{"run_id": run.ID, "reason": reason}),
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return e.deps.Store.GetRun(run.ID)
}

// finishAttempt validates the deliverable, persists the evidence and
// transitions the run: awaiting_approval when the step carries a human
// gate (checks all passed — a failed check never reaches approval), the
// next step or completion otherwise.
func (e *Engine) finishAttempt(proj *storage.Project, run *storage.WorkflowRun, def workflow.Definition, step workflow.Step, task storage.Task, res *agent.Result, started time.Time) (*storage.WorkflowRun, error) {
	results, err := evidence.Evaluate(proj, run.ID, step.Checks, e.deps.Store)
	if err != nil {
		return e.failAttempt(proj, run, task, res, err)
	}

	now := e.deps.Clock()
	nowStr := core.FormatTime(now)
	rows := make([]storage.Evidence, 0, len(step.ExitCriteria))
	contents := make([]string, 0, len(step.ExitCriteria))
	resultByCriterion := map[string]evidence.Result{}
	for _, r := range results {
		resultByCriterion[r.Criterion] = r
	}
	var failed []string
	for _, criterion := range step.ExitCriteria {
		row := storage.Evidence{
			ID: core.NewID("evd"), RunID: run.ID, State: string(step.State),
			Criterion: criterion, Mechanism: "human",
			Status:    storage.EvidencePendingHumanReview,
			CreatedAt: nowStr, UpdatedAt: nowStr,
		}
		if r, ok := resultByCriterion[criterion]; ok {
			row.Mechanism = r.Mechanism
			row.Status = r.Status
			row.Detail = r.Detail
			if r.Status != storage.EvidencePassed {
				failed = append(failed, criterion)
			}
		}
		rows = append(rows, row)
		contents = append(contents, criterion+": "+row.Status)
	}

	agentEvent := storage.Event{
		OccurredAt: nowStr, ProjectID: proj.ID, Actor: "agent:" + task.AgentID,
		Kind: "agent.executed", Subject: run.ID,
		Payload: jsonPayload(map[string]string{
			"run_id": run.ID, "task_id": task.ID, "exit_code": fmt.Sprintf("%d", res.ExitCode),
			"duration": res.Duration.String(), "truncated": fmt.Sprintf("%v", res.Truncated),
		}),
	}

	run.Status = storage.RunFailed
	run.Error = "exit criteria not satisfied: " + joinCriteria(failed)
	if len(failed) == 0 {
		run.Status = storage.RunPending
		run.Error = ""
		// The shared policy already accounts for a granted pre-approval:
		// authorizing a protected action covers its category's post gate,
		// but never a declared approval or an unchecked criterion.
		if e.stepGates(step).PostApproval {
			run.Status = storage.RunAwaitingApproval
		}
	}
	run.UpdatedAt = nowStr
	run.OwnerID, run.PID = "", 0

	err = e.deps.Store.Tx(func(tx *storage.Store) error {
		if err := tx.ReplaceEvidence(run.ID, string(step.State), rows); err != nil {
			return err
		}
		task.Status = storage.TaskDone
		if run.Status == storage.RunFailed {
			task.Status = storage.TaskFailed
		}
		task.UpdatedAt = nowStr
		if err := tx.UpdateTask(task); err != nil {
			return err
		}
		if _, err := tx.AppendEvent(agentEvent); err != nil {
			return err
		}
		if _, err := tx.AppendEvent(storage.Event{
			OccurredAt: nowStr, ProjectID: proj.ID, Actor: "obelix",
			Kind: "evidence.recorded", Subject: string(step.State),
			Payload: jsonPayload(map[string]string{
				"run_id": run.ID, "state": string(step.State),
				"status": evidenceSummary(rows),
			}),
		}); err != nil {
			return err
		}
		switch {
		case run.Status == storage.RunFailed:
			if err := tx.UpdateRunRuntime(*run, storage.RunRunning); err != nil {
				return err
			}
			_, err := tx.AppendEvent(storage.Event{
				OccurredAt: nowStr, ProjectID: proj.ID, Actor: "obelix",
				Kind: "run.failed", Subject: run.ID,
				Payload: jsonPayload(map[string]string{"run_id": run.ID, "reason": run.Error}),
			})
			return err
		case run.Status == storage.RunAwaitingApproval:
			svc := approval.New(tx, e.deps.Cfg.Execution.RequireApprovalFor, e.deps.Clock)
			if _, err := svc.RequestStep(proj.ID, run.ID, string(step.State),
				fmt.Sprintf("%s — deliverable %q", step.State, step.Deliverable),
				"workflow step gate: a human must validate this deliverable"); err != nil {
				return err
			}
			if err := tx.UpdateRunRuntime(*run, storage.RunRunning); err != nil {
				return err
			}
			_, err := tx.AppendEvent(storage.Event{
				OccurredAt: nowStr, ProjectID: proj.ID, Actor: "obelix",
				Kind: "run.awaiting_approval", Subject: run.ID,
				Payload: jsonPayload(map[string]string{"run_id": run.ID, "step": string(step.State)}),
			})
			return err
		default:
			// No approval gate on this step: the FSM advances now.
			fsm, err := runAt(def, run.ID, workflow.State(run.CurrentState))
			if err != nil {
				return err
			}
			if err := fsm.RecordEvidence(workflow.State(run.CurrentState), contents); err != nil {
				return err
			}
			if err := fsm.MarkApproved(); err != nil {
				return err
			}
			transition, err := fsm.Advance(now)
			if err != nil {
				return err
			}
			run.CurrentState = string(transition.To)
			run.Status = storage.RunPending
			if fsm.Status == workflow.StatusCompleted {
				run.Status = storage.RunCompleted
				run.FinishedAt = nowStr
			}
			run.UpdatedAt = nowStr
			run.OwnerID, run.PID = "", 0
			if err := tx.UpdateRunRuntime(*run, storage.RunRunning); err != nil {
				return err
			}
			kind := "run.step_advanced"
			if run.Status == storage.RunCompleted {
				kind = "run.completed"
			}
			_, err = tx.AppendEvent(storage.Event{
				OccurredAt: nowStr, ProjectID: proj.ID, Actor: "obelix",
				Kind: kind, Subject: run.ID,
				Payload: jsonPayload(map[string]string{"run_id": run.ID, "from": string(transition.From), "to": string(transition.To)}),
			})
			return err
		}
	})
	if err != nil {
		return nil, err
	}
	return e.deps.Store.GetRun(run.ID)
}

// reconcileInterrupted marks a crashed execution as interrupted: tasks in
// progress become interrupted, the run records the uncertainty. Nothing
// is relaunches automatically — the explicit resume continues right after.
func (e *Engine) reconcileInterrupted(run *storage.WorkflowRun) error {
	now := e.deps.Clock()
	nowStr := core.FormatTime(now)
	return e.deps.Store.Tx(func(tx *storage.Store) error {
		tasks, err := tx.ListTasks(run.ID)
		if err != nil {
			return err
		}
		for _, t := range tasks {
			if t.Status != storage.TaskInProgress {
				continue
			}
			t.Status = storage.TaskInterrupted
			t.UpdatedAt = nowStr
			if err := tx.UpdateTask(t); err != nil {
				return err
			}
		}
		run.Status = storage.RunInterrupted
		run.Error = fmt.Sprintf("recovered: execution died (owner %s, pid %d) before recording its result", run.OwnerID, run.PID)
		run.FinishedAt = nowStr
		run.UpdatedAt = nowStr
		run.OwnerID, run.PID = "", 0
		if err := tx.UpdateRunRuntime(*run, storage.RunRunning); err != nil {
			return err
		}
		_, err = tx.AppendEvent(storage.Event{
			OccurredAt: nowStr, ProjectID: run.ProjectID, Actor: "obelix",
			Kind: "run.recovered", Subject: run.ID,
			Payload: jsonPayload(map[string]string{"run_id": run.ID}),
		})
		return err
	})
}

// progressLines summarizes what the run already produced, bounded.
func (e *Engine) progressLines(proj *storage.Project, runID string) []string {
	lines := []string{}
	tasks, err := e.deps.Store.ListTasks(runID)
	if err == nil {
		for _, t := range tasks {
			lines = append(lines, fmt.Sprintf("task %s: %s", t.Step, t.Status))
		}
	}
	arts, err := e.deps.Store.ListArtifacts(proj.ID)
	if err == nil {
		for _, a := range arts {
			if a.RunID == runID {
				lines = append(lines, fmt.Sprintf("artifact %s: %s", a.Kind, a.Path))
			}
		}
	}
	aprs, err := e.deps.Store.ListApprovals(proj.ID)
	if err == nil {
		for _, a := range aprs {
			if a.RunID == runID {
				lines = append(lines, fmt.Sprintf("approval %s: %s", a.Kind, a.Status))
			}
		}
	}
	if len(lines) > MaxProgressLines {
		lines = lines[len(lines)-MaxProgressLines:]
	}
	return lines
}

func (e *Engine) checkPolicy() error {
	if e.deps.Cfg == nil {
		return fmt.Errorf("configuration not loaded")
	}
	if e.deps.Cfg.Execution.MaxParallelTasks > 1 {
		return ErrParallelUnsupported
	}
	return nil
}

// stepGates evaluates the effective approval policy of a step with the same
// shared function the inspection commands use. A nil configuration keeps
// only the definition-declared and unchecked-criterion gates.
func (e *Engine) stepGates(step workflow.Step) workflowpolicy.StepGates {
	var required []string
	if e.deps.Cfg != nil {
		required = e.deps.Cfg.Execution.RequireApprovalFor
	}
	return workflowpolicy.Evaluate(step, required)
}

func (e *Engine) workspaceDir() string { return e.deps.Cfg.Workspace.Path }

func (e *Engine) acquireExecutionLock() (func() error, error) {
	dir := filepath.Join(e.workspaceDir(), "runs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("prepare lock directory: %w", err)
	}
	return acquireFlock(filepath.Join(e.workspaceDir(), "execution.lock"))
}

func (e *Engine) acquireRunLock(runID string) (func() error, error) {
	dir := filepath.Join(e.workspaceDir(), "runs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("prepare lock directory: %w", err)
	}
	return acquireFlock(filepath.Join(dir, runID+".lock"))
}

// runDefinition loads the persisted workflow definition of a run.
func (e *Engine) runDefinition(run *storage.WorkflowRun) (workflow.Definition, error) {
	wf, err := e.deps.Store.GetWorkflow(run.WorkflowID)
	if err != nil {
		return workflow.Definition{}, err
	}
	var def workflow.Definition
	if err := json.Unmarshal([]byte(wf.Definition), &def); err != nil {
		return workflow.Definition{}, fmt.Errorf("workflow definition %s is unreadable: %w", wf.ID, err)
	}
	if len(def.Steps) == 0 {
		return workflow.Definition{}, fmt.Errorf("workflow definition %s has no steps", wf.ID)
	}
	return def, nil
}

func runAt(def workflow.Definition, runID string, state workflow.State) (*workflow.Run, error) {
	r, err := workflow.NewRun(runID, def, time.Time{})
	if err != nil {
		return nil, err
	}
	r.Current = state
	r.Status = workflow.StatusRunning
	return r, nil
}

func stepAt(def workflow.Definition, state workflow.State) (workflow.Step, int, error) {
	for i, s := range def.Steps {
		if s.State == state {
			return s, i, nil
		}
	}
	return workflow.Step{}, -1, fmt.Errorf("state %q is not part of workflow %q", state, def.Name)
}

func skillName(sk *skill.Skill) string {
	if sk == nil {
		return ""
	}
	return sk.Name
}

func describeAgentFailure(res *agent.Result, execErr error) string {
	switch {
	case execErr != nil && errors.Is(execErr, agent.ErrTimeout):
		reason := "agent timed out"
		if res != nil {
			reason = fmt.Sprintf("agent timed out after %s", res.Duration)
		}
		return reason
	case execErr != nil && errors.Is(execErr, agent.ErrCancelled):
		return "agent execution was cancelled"
	case execErr != nil && errors.Is(execErr, agentruntime.ErrUnavailable):
		return fmt.Sprintf("agent unavailable: %v", execErr)
	case execErr != nil:
		return fmt.Sprintf("agent failed to run: %v", execErr)
	case res == nil:
		return "agent produced no result"
	default:
		reason := fmt.Sprintf("agent exited with code %d", res.ExitCode)
		if excerpt := excerpt(res.Stderr, maxErrorExcerpt); excerpt != "" {
			reason += "; stderr: " + excerpt
		}
		return reason
	}
}

func excerpt(s string, limit int) string {
	s = strings.TrimSpace(s)
	if len(s) <= limit {
		return s
	}
	return cutUTF8(s, limit) + "… (truncated)"
}

// cutUTF8 cuts s to at most limit bytes without splitting a multi-byte
// rune, so a truncated mission or error excerpt stays valid UTF-8.
func cutUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func joinCriteria(list []string) string {
	if len(list) == 0 {
		return "unknown"
	}
	out := make([]string, 0, len(list))
	for _, c := range list {
		out = append(out, fmt.Sprintf("%q", c))
	}
	return joinStrings(out, ", ")
}

func joinStrings(list []string, sep string) string {
	out := ""
	for i, s := range list {
		if i > 0 {
			out += sep
		}
		out += s
	}
	return out
}

func evidenceSummary(rows []storage.Evidence) string {
	passed, failed, pending := 0, 0, 0
	for _, r := range rows {
		switch r.Status {
		case storage.EvidencePassed:
			passed++
		case storage.EvidenceFailed:
			failed++
		case storage.EvidencePendingHumanReview:
			pending++
		}
	}
	return fmt.Sprintf("passed=%d failed=%d pending_human_review=%d", passed, failed, pending)
}
