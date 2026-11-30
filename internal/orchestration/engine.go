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

	"github.com/obelix-agency/obelix/internal/agent"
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
	"github.com/obelix-agency/obelix/internal/workflow"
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
}

// Engine coordinates the Discovery→Specification vertical slice and the
// recovery of interrupted runs.
type Engine struct {
	deps Deps
}

// approvalKindStep is the approval kind used by workflow step gates:
// step approvals are definition-driven and always require a human.
const approvalKindStep = "workflow_step"

// maxErrorExcerpt bounds the agent stderr kept in run errors.
const maxErrorExcerpt = 2 << 10 // 2 KiB

// New builds the engine.
func New(deps Deps) *Engine { return &Engine{deps: deps} }

// runOptions are the persisted per-run options; they make --no-skill and
// the original objective visible in every later inspection of the run.
type runOptions struct {
	NoSkill bool   `json:"no_skill,omitempty"`
	Goal    string `json:"goal,omitempty"`
}

func runOptionsJSON(noSkill bool, goal string) string {
	b, _ := json.Marshal(runOptions{NoSkill: noSkill, Goal: goal})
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

// Start creates a brand-new run of the Discovery→Specification workflow
// and executes its first step. Failures happen before anything is
// persisted when they can be detected early (no agent, parallelism
// unsupported, skill unavailable without --no-skill).
func (e *Engine) Start(proj *storage.Project, goal string, noSkill bool) (*storage.WorkflowRun, error) {
	if err := e.checkPolicy(); err != nil {
		return nil, err
	}
	if _, ok := e.deps.Agent(); !ok {
		return nil, ErrNoAgent
	}
	def := workflow.DiscoveryToArchitecture()
	if _, _, err := e.resolveSkill(def.Steps[0], noSkill); err != nil {
		return nil, err
	}

	now := core.FormatTime(e.deps.Clock())
	defJSON, _ := json.Marshal(def)
	var run *storage.WorkflowRun
	err := e.deps.Store.Tx(func(tx *storage.Store) error {
		wid, err := tx.EnsureWorkflow(proj.ID, core.NewID("wfl"), def.Name, string(defJSON), now)
		if err != nil {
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
			Options:      runOptionsJSON(noSkill, goal),
		}
		if err := tx.CreateRun(*run); err != nil {
			return err
		}
		_, err = tx.AppendEvent(storage.Event{
			OccurredAt: now, ProjectID: proj.ID, Actor: "obelix",
			Kind: "run.started", Subject: def.Name,
			Payload: jsonPayload(map[string]string{"run_id": run.ID, "workflow": def.Name}),
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return e.executeStep(proj, run, def, noSkill, "")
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
func (e *Engine) Cancel(runID, by string) error {
	run, err := e.deps.Store.GetRun(runID)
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
// transition, run update and events commit together or not at all.
func (e *Engine) OnApprovalDecided(approvalID string, approved bool, by, note string) (*storage.WorkflowRun, error) {
	a, err := e.deps.Store.GetApproval(approvalID)
	if err != nil {
		return nil, err
	}
	if a.Kind != approvalKindStep {
		return nil, fmt.Errorf("approval %s is not a workflow step approval", approvalID)
	}
	if a.RunID == "" {
		return nil, fmt.Errorf("approval %s is not attached to a run", approvalID)
	}
	run, err := e.deps.Store.GetRun(a.RunID)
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

	now := core.FormatTime(e.deps.Clock())
	err = e.deps.Store.Tx(func(tx *storage.Store) error {
		svc := approval.New(tx, e.deps.Cfg.Execution.RequireApprovalFor, e.deps.Clock)
		if _, err := svc.Decide(approvalID, approved, by, note); err != nil {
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
	ag, _ := e.deps.Agent()
	sk, body, err := e.resolveSkill(step, noSkill || opts.NoSkill)
	if err != nil {
		return nil, err
	}

	prevStatus := run.Status
	owner := core.NewID("own")
	now := e.deps.Clock()
	nowStr := core.FormatTime(now)
	task := storage.Task{
		ID: core.NewID("tsk"), RunID: run.ID, Step: string(step.State),
		DepartmentID: step.Department, SkillRef: skillName(sk), AgentID: ag.Name(),
		Title:  fmt.Sprintf("%s — %s", step.State, dep.Name),
		Status: storage.TaskInProgress, CreatedAt: nowStr, UpdatedAt: nowStr,
	}

	err = e.deps.Store.Tx(func(tx *storage.Store) error {
		if err := tx.CreateTask(task); err != nil {
			return err
		}
		run.Status = storage.RunRunning
		run.OwnerID = owner
		run.PID = os.Getpid()
		run.Feedback = "" // revision feedback is consumed by this attempt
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
	})

	res, execErr := ag.Execute(context.Background(), agent.Request{
		Instruction: mission,
		WorkingDir:  proj.RootPath,
	})
	if execErr != nil || res.ExitCode != 0 {
		return e.failAttempt(proj, run, task, res, execErr)
	}

	// The agent's output is untrusted data: it is stored verbatim as the
	// step artifact and later verified by checks and humans — never
	// executed, never trusted as a completion statement.
	if step.Deliverable != "" {
		if _, err := e.deps.Artifacts.Save(proj, step.Deliverable, string(step.State), res.Stdout, run.ID); err != nil {
			return e.failAttempt(proj, run, task, res, err)
		}
	}
	return e.finishAttempt(proj, run, def, step, task, res, now)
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
		return nil, "", &SkillUnavailableError{Skill: step.Skill, Reason: err.Error()}
	}
	for _, s := range skills {
		if s.Name != step.Skill {
			continue
		}
		loaded, body, err := gstack.LoadSkill(s.Path)
		if err != nil {
			return nil, "", &SkillUnavailableError{Skill: step.Skill, Reason: err.Error()}
		}
		loaded.Provider = s.Provider
		return loaded, body, nil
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
			if cur, ok := latest[kind]; !ok || a.CreatedAt > cur.CreatedAt {
				latest[kind] = a
			}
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
			content = content[:MaxUpstreamPerArtifact]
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
		if step.RequireApproval {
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
	case execErr != nil:
		return fmt.Sprintf("agent failed to run: %v", execErr)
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
	return s[:limit] + "… (truncated)"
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
