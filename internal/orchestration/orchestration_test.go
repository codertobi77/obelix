package orchestration

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/obelix-agency/obelix/internal/agent"
	"github.com/obelix-agency/obelix/internal/artifact"
	"github.com/obelix-agency/obelix/internal/config"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/department"
	"github.com/obelix-agency/obelix/internal/gstack"
	"github.com/obelix-agency/obelix/internal/project"
	"github.com/obelix-agency/obelix/internal/skill"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/workflow"
)

// successScript reads the mission from stdin, stores it in $1 and emits a
// deliverable containing every section the deterministic checks require.
const successScript = `cat > "$1" || exit 9
printf '## Opportunity brief\n\nThe opportunity is real and worth building.\n\n## Objectives\n\n- objective one\n\n## Specification\n\nThe specification body.\n\n## Acceptance criteria\n\n- criterion one\n'
`

const failScript = `cat > /dev/null
echo "agent exploded" >&2
exit 3
`

const sleepScript = `sleep 10
`

const incompleteScript = `cat > "$1" || exit 9
printf 'just some text without any required section\n'
`

// harness wires a fully isolated engine: temp HOME, temp project, fixture
// gstack installation, fake agent script. No network, no real gstack, no
// real AI agent.
type harness struct {
	t          *testing.T
	home       string
	projDir    string
	proj       *storage.Project
	store      *storage.Store
	cfg        *config.Config
	engine     *Engine
	captureDir string
}

func newHarness(t *testing.T, scriptBody string, mutate func(cfg *config.Config)) *harness {
	t.Helper()
	home := t.TempDir()
	projDir := t.TempDir()
	captureDir := t.TempDir()

	// gstack fixture: the two skills the standard lifecycle suggests.
	gstackRoot := filepath.Join(home, "gstack-fixture")
	writeSkill(t, filepath.Join(gstackRoot, "office-hours", "SKILL.md"),
		"office-hours", "1.0.0", "Challenge the idea and structure the opportunity.")
	writeSkill(t, filepath.Join(gstackRoot, "spec", "SKILL.md"),
		"spec", "1.0.0", "Turn vague intent into a precise spec.")

	script := writeScript(t, home, "fake-agent.sh", scriptBody)
	capturePath := filepath.Join(captureDir, "captured.md")

	cfg := config.Default()
	cfg.Agent.Executable = script
	cfg.Agent.Arguments = []string{capturePath}
	cfg.Agent.Timeout = 60
	cfg.Gstack.Path = gstackRoot
	cfg.Gstack.AutoDiscover = false
	if mutate != nil {
		mutate(cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("harness config: %v", err)
	}
	cfg.ExpandHome(home)

	dataDir := filepath.Join(home, ".obelix", "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(filepath.Join(dataDir, "obelix.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}

	projects := project.New(store, core.SystemClock())
	proj, err := projects.Init(projDir)
	if err != nil {
		t.Fatal(err)
	}

	ag := agent.NewGeneric(cfg.Agent.Provider, cfg.Agent.Executable, cfg.Agent.Arguments, time.Duration(cfg.Agent.Timeout)*time.Second)
	engine := New(Deps{
		Store: store,
		Cfg:   cfg,
		Agent: func() (agent.Agent, bool) {
			if cfg.Agent.Executable == "" {
				return nil, false
			}
			return ag, true
		},
		Skills: func() ([]skill.Skill, []skill.Issue, error) {
			inst, err := gstack.Find(cfg.Gstack.Path, cfg.Gstack.AutoDiscover, home, projDir)
			if err != nil {
				return nil, nil, err
			}
			return gstack.NewProvider(inst).Discover(t.Context())
		},
		Projects:  projects,
		Artifacts: artifact.New(store, core.SystemClock()),
		Clock:     core.SystemClock(),
	})
	return &harness{t: t, home: home, projDir: projDir, proj: proj, store: store, cfg: cfg, engine: engine, captureDir: captureDir}
}

func writeSkill(t *testing.T, path, name, version, description string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	md := fmt.Sprintf("---\nname: %s\nversion: %s\ndescription: %s\n---\n\n# Method\n\n%s\n", name, version, description, description)
	if err := os.WriteFile(path, []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func (h *harness) depsProjects() *project.Service {
	return project.New(h.store, core.SystemClock())
}

func mustStart(h *harness, noSkill bool) *storage.WorkflowRun {
	h.t.Helper()
	run, err := h.engine.Start(h.proj, "validate the opportunity", noSkill)
	if err != nil {
		h.t.Fatalf("Start: %v", err)
	}
	return run
}

func mustGetRun(h *harness, id string) *storage.WorkflowRun {
	h.t.Helper()
	run, err := h.store.GetRun(id)
	if err != nil {
		h.t.Fatalf("GetRun: %v", err)
	}
	return run
}

func runEvents(h *harness, runID string) []storage.Event {
	h.t.Helper()
	events, err := h.store.ListEvents(h.proj.ID, 200)
	if err != nil {
		h.t.Fatalf("ListEvents: %v", err)
	}
	var out []storage.Event
	for _, e := range events {
		if strings.Contains(e.Payload, runID) {
			out = append(out, e)
		}
	}
	return out
}

func hasEventKind(events []storage.Event, kind string) bool {
	for _, e := range events {
		if e.Kind == kind {
			return true
		}
	}
	return false
}

func pendingApprovalID(h *harness, runID string) string {
	h.t.Helper()
	all, err := h.store.ListApprovals(h.proj.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, a := range all {
		if a.RunID == runID && a.Status == "pending" {
			return a.ID
		}
	}
	h.t.Fatal("no pending approval for run")
	return ""
}

func mustDepartment(id string) department.Department {
	d, _ := department.Get(id)
	return d
}

func TestStartRequiresAgent(t *testing.T) {
	h := newHarness(t, successScript, func(cfg *config.Config) { cfg.Agent.Executable = "" })
	_, err := h.engine.Start(h.proj, "goal", false)
	if !errors.Is(err, ErrNoAgent) {
		t.Fatalf("Start = %v, want ErrNoAgent", err)
	}
	if runs, _ := h.store.ListRuns(h.proj.ID); len(runs) != 0 {
		t.Errorf("no run must be created when no agent is configured")
	}
}

func TestStartRefusesParallelPolicy(t *testing.T) {
	h := newHarness(t, successScript, func(cfg *config.Config) { cfg.Execution.MaxParallelTasks = 2 })
	_, err := h.engine.Start(h.proj, "goal", false)
	if !errors.Is(err, ErrParallelUnsupported) {
		t.Fatalf("Start = %v, want ErrParallelUnsupported", err)
	}
}

func TestStartWithoutSkillFails(t *testing.T) {
	h := newHarness(t, successScript, func(cfg *config.Config) {
		cfg.Gstack.Path = filepath.Join(t.TempDir(), "empty")
		cfg.Gstack.AutoDiscover = false
	})
	_, err := h.engine.Start(h.proj, "goal", false)
	var unavailable *SkillUnavailableError
	if !errors.As(err, &unavailable) || unavailable.Skill != "office-hours" {
		t.Fatalf("Start = %v, want SkillUnavailableError", err)
	}
	if runs, _ := h.store.ListRuns(h.proj.ID); len(runs) != 0 {
		t.Errorf("no run must be created when the skill is unavailable")
	}
}

func TestStartWithoutSkillFlagRecordsOption(t *testing.T) {
	h := newHarness(t, successScript, func(cfg *config.Config) {
		cfg.Gstack.Path = filepath.Join(t.TempDir(), "empty")
	})
	run := mustStart(h, true)
	if run.Status != storage.RunAwaitingApproval {
		t.Fatalf("status = %s, want awaiting_approval", run.Status)
	}
	if !strings.Contains(run.Options, `"no_skill":true`) {
		t.Errorf("options must record --no-skill: %s", run.Options)
	}
	tasks, _ := h.store.ListTasks(run.ID)
	if len(tasks) != 1 || tasks[0].SkillRef != "" {
		t.Fatalf("tasks = %+v", tasks)
	}
	captured, err := os.ReadFile(filepath.Join(h.captureDir, "captured.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(captured), "Skill: none (--no-skill)") {
		t.Errorf("mission must announce the missing skill:\n%s", captured)
	}
}

func TestStartSuccessReachesAwaitingApproval(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)

	if run.Status != storage.RunAwaitingApproval || run.CurrentState != "discovery" {
		t.Fatalf("run = %s/%s, want awaiting_approval/discovery", run.Status, run.CurrentState)
	}
	if run.OwnerID != "" || run.PID != 0 {
		t.Errorf("run must not keep execution ownership after the step: %+v", run)
	}
	tasks, _ := h.store.ListTasks(run.ID)
	if len(tasks) != 1 || tasks[0].Status != storage.TaskDone || tasks[0].SkillRef != "office-hours" || tasks[0].DepartmentID != "executive" {
		t.Fatalf("tasks = %+v", tasks)
	}
	arts, _ := h.store.ListArtifacts(h.proj.ID)
	if len(arts) != 1 || arts[0].Kind != "brief" || arts[0].RunID != run.ID {
		t.Fatalf("artifacts = %+v", arts)
	}
	if _, err := os.Stat(filepath.Join(h.projDir, arts[0].Path)); err != nil {
		t.Fatalf("artifact file missing: %v", err)
	}
	evidence, _ := h.store.ListEvidence(run.ID, "discovery")
	if len(evidence) != 2 ||
		evidence[0].Status != storage.EvidencePassed || evidence[0].Mechanism != "artifact_exists" ||
		evidence[1].Status != storage.EvidencePendingHumanReview || evidence[1].Mechanism != "human" {
		t.Fatalf("evidence = %+v", evidence)
	}
	approvals, _ := h.store.ListApprovals(h.proj.ID)
	if len(approvals) != 1 || approvals[0].Status != "pending" || approvals[0].Kind != "workflow_step" || approvals[0].RunID != run.ID {
		t.Fatalf("approvals = %+v", approvals)
	}
	events := runEvents(h, run.ID)
	for _, kind := range []string{"run.started", "run.step_started", "agent.executed", "evidence.recorded", "run.awaiting_approval"} {
		if !hasEventKind(events, kind) {
			t.Errorf("missing event %q in %+v", kind, events)
		}
	}
}

func TestStartAgentFailure(t *testing.T) {
	h := newHarness(t, failScript, nil)
	run := mustStart(h, false)
	if run.Status != storage.RunFailed {
		t.Fatalf("status = %s, want failed", run.Status)
	}
	if !strings.Contains(run.Error, "agent exploded") || !strings.Contains(run.Error, "code 3") {
		t.Errorf("error = %q, want stderr excerpt and exit code", run.Error)
	}
	approvals, _ := h.store.ListApprovals(h.proj.ID)
	if len(approvals) != 0 {
		t.Errorf("a failed step must not request approval")
	}
}

func TestStartAgentTimeout(t *testing.T) {
	h := newHarness(t, sleepScript, func(cfg *config.Config) { cfg.Agent.Timeout = 1 })
	run := mustStart(h, false)
	if run.Status != storage.RunFailed {
		t.Fatalf("status = %s, want failed", run.Status)
	}
	if !strings.Contains(run.Error, "timed out") {
		t.Errorf("error = %q, want timeout", run.Error)
	}
}

func TestStartIncompleteOutputNeverReachesApproval(t *testing.T) {
	h := newHarness(t, incompleteScript, nil)
	run := mustStart(h, false)
	if run.Status != storage.RunFailed {
		t.Fatalf("status = %s, want failed", run.Status)
	}
	if !strings.Contains(run.Error, "exit criteria not satisfied") {
		t.Errorf("error = %q", run.Error)
	}
	evidence, _ := h.store.ListEvidence(run.ID, "discovery")
	if len(evidence) != 2 || evidence[0].Status != storage.EvidenceFailed {
		t.Fatalf("evidence = %+v", evidence)
	}
	approvals, _ := h.store.ListApprovals(h.proj.ID)
	if len(approvals) != 0 {
		t.Errorf("a failed check must never reach human approval")
	}
}

func TestApproveAdvancesToSpecification(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	approvalID := pendingApprovalID(h, run.ID)

	updated, err := h.engine.OnApprovalDecided(approvalID, true, "tobi", "")
	if err != nil {
		t.Fatalf("OnApprovalDecided: %v", err)
	}
	if updated.Status != storage.RunPending || updated.CurrentState != "specification" {
		t.Fatalf("run = %s/%s, want pending/specification", updated.Status, updated.CurrentState)
	}
	evidence, _ := h.store.ListEvidence(run.ID, "discovery")
	for _, e := range evidence {
		if e.Status != storage.EvidencePassed {
			t.Errorf("all evidence must be passed after approval: %+v", e)
		}
	}
	a, _ := h.store.GetApproval(approvalID)
	if a.Status != "approved" || a.DecidedBy != "tobi" {
		t.Errorf("approval = %+v", a)
	}
}

func TestDoubleApproveIsRefused(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	approvalID := pendingApprovalID(h, run.ID)
	if _, err := h.engine.OnApprovalDecided(approvalID, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}
	before := mustGetRun(h, run.ID)
	if _, err := h.engine.OnApprovalDecided(approvalID, true, "tobi", ""); err == nil {
		t.Fatal("second approval decision must be refused")
	}
	after := mustGetRun(h, run.ID)
	if after.Status != before.Status || after.CurrentState != before.CurrentState {
		t.Errorf("run must be unchanged after the refused decision: %s/%s", after.Status, after.CurrentState)
	}
}

func TestRejectRequestsRevisionAndResumeAppliesIt(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	approvalID := pendingApprovalID(h, run.ID)

	updated, err := h.engine.OnApprovalDecided(approvalID, false, "tobi", "add market numbers")
	if err != nil {
		t.Fatalf("OnApprovalDecided: %v", err)
	}
	if updated.Status != storage.RunFailed || updated.Feedback != "add market numbers" {
		t.Fatalf("run = %s, feedback = %q", updated.Status, updated.Feedback)
	}

	resumed, err := h.engine.Resume(h.proj, run.ID, false)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if resumed.Status != storage.RunAwaitingApproval {
		t.Fatalf("status = %s, want awaiting_approval after the retry", resumed.Status)
	}
	captured, err := os.ReadFile(filepath.Join(h.captureDir, "captured.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(captured), "## Revision feedback") || !strings.Contains(string(captured), "add market numbers") {
		t.Errorf("the retry mission must carry the revision feedback:\n%s", captured)
	}
	// The feedback is consumed once: it must not leak into the next state.
	if resumed.Feedback != "" {
		t.Errorf("feedback must be cleared after consumption, got %q", resumed.Feedback)
	}
}

func TestResumeAfterCrashRecovers(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)

	// Simulate a process that died mid-step: the discovery task is still
	// in_progress, the run is running with an owner token, and no lock is
	// held on disk (the process is gone).
	tasks, _ := h.store.ListTasks(run.ID)
	tasks[0].Status = storage.TaskInProgress
	if err := h.store.UpdateTask(tasks[0]); err != nil {
		t.Fatal(err)
	}
	crashed := *run
	crashed.Status = storage.RunRunning
	crashed.OwnerID = "own_dead"
	crashed.PID = 999999
	crashed.Error = ""
	if err := h.store.UpdateRunRuntime(crashed, storage.RunAwaitingApproval); err != nil {
		t.Fatal(err)
	}

	resumed, err := h.engine.Resume(h.proj, run.ID, false)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if resumed.Status != storage.RunAwaitingApproval {
		t.Fatalf("status = %s, want awaiting_approval after recovery", resumed.Status)
	}
	after, _ := h.store.ListTasks(run.ID)
	var interruptedFound, newDoneFound bool
	for _, tsk := range after {
		switch tsk.Status {
		case storage.TaskInterrupted:
			interruptedFound = true
		case storage.TaskDone:
			newDoneFound = true
		}
	}
	if !interruptedFound || !newDoneFound {
		t.Errorf("the interrupted attempt must be recorded and the retry must succeed: %+v", after)
	}
	events := runEvents(h, run.ID)
	if !hasEventKind(events, "run.recovered") {
		t.Errorf("recovery must be traceable via a run.recovered event: %+v", events)
	}
}

func TestResumeRefusedWhileLockHeld(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	approvalID := pendingApprovalID(h, run.ID)
	if _, err := h.engine.OnApprovalDecided(approvalID, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}
	pending := mustGetRun(h, run.ID)
	running := *pending
	running.Status = storage.RunRunning
	running.OwnerID = "own_live"
	running.PID = os.Getpid()
	if err := h.store.UpdateRunRuntime(running, storage.RunPending); err != nil {
		t.Fatal(err)
	}

	// Another live process holds the run lock.
	release, err := h.engine.acquireRunLock(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	_, resumeErr := h.engine.Resume(h.proj, run.ID, false)
	if !errors.Is(resumeErr, ErrLockHeld) {
		t.Fatalf("Resume = %v, want ErrLockHeld", resumeErr)
	}
}

func TestResumeAwaitingApprovalRefused(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	if _, err := h.engine.Resume(h.proj, run.ID, false); err == nil {
		t.Fatal("resume while awaiting approval must be refused")
	}
}

func TestCancelTransitions(t *testing.T) {
	h := newHarness(t, failScript, nil)
	run := mustStart(h, false)
	if err := h.engine.Cancel(run.ID, "tobi"); err != nil {
		t.Fatalf("Cancel from failed: %v", err)
	}
	got := mustGetRun(h, run.ID)
	if got.Status != storage.RunCancelled {
		t.Fatalf("status = %s, want cancelled", got.Status)
	}
	if err := h.engine.Cancel(run.ID, "tobi"); err == nil {
		t.Error("cancelling a cancelled run must be refused")
	}

	h2 := newHarness(t, successScript, nil)
	run2 := mustStart(h2, false)
	if err := h2.engine.Cancel(run2.ID, "tobi"); err == nil {
		t.Error("cancelling an awaiting_approval run must be refused")
	}
}

func TestStartCreatesNewRunEachTime(t *testing.T) {
	h := newHarness(t, successScript, nil)
	first := mustStart(h, false)
	approvalID := pendingApprovalID(h, first.ID)
	if _, err := h.engine.OnApprovalDecided(approvalID, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}
	second, err := h.engine.Start(h.proj, "another goal", false)
	if err != nil {
		t.Fatalf("second Start: %v", err)
	}
	if second.ID == first.ID {
		t.Error("each Start must create a distinct run")
	}
}

func TestCancelRefusedWhileRunning(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	pending := mustGetRun(h, run.ID)

	// Simulate a live execution: status running with the run lock held.
	running := *pending
	running.Status = storage.RunRunning
	running.OwnerID = "own_live"
	running.PID = os.Getpid()
	if err := h.store.UpdateRunRuntime(running, storage.RunAwaitingApproval); err != nil {
		t.Fatal(err)
	}
	release, err := h.engine.acquireRunLock(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	cancelErr := h.engine.Cancel(run.ID, "tobi")
	if cancelErr == nil || !strings.Contains(cancelErr.Error(), "executing") {
		t.Fatalf("Cancel while running = %v, want an execution refusal", cancelErr)
	}
	got := mustGetRun(h, run.ID)
	if got.Status != storage.RunRunning {
		t.Errorf("status = %s, want unchanged running", got.Status)
	}
}

func TestRejectWithoutNoteResumesPlainly(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	approvalID := pendingApprovalID(h, run.ID)

	// Reject without feedback: the run records the refusal but no
	// revision instructions.
	updated, err := h.engine.OnApprovalDecided(approvalID, false, "tobi", "")
	if err != nil {
		t.Fatalf("OnApprovalDecided: %v", err)
	}
	if updated.Status != storage.RunFailed || updated.Feedback != "" {
		t.Fatalf("run = %s, feedback = %q", updated.Status, updated.Feedback)
	}
	if !strings.Contains(updated.Error, "rejected") {
		t.Errorf("error = %q, want a rejection trace", updated.Error)
	}

	// The retry runs the same step again, without a revision feedback
	// section in the mission.
	resumed, err := h.engine.Resume(h.proj, run.ID, false)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if resumed.Status != storage.RunAwaitingApproval {
		t.Fatalf("status = %s, want awaiting_approval after the retry", resumed.Status)
	}
	captured, err := os.ReadFile(filepath.Join(h.captureDir, "captured.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(captured), "## Revision feedback") {
		t.Errorf("no feedback was recorded: the retry mission must not contain a revision section:\n%s", captured)
	}
}

func TestResumeRefusesRunFromAnotherProject(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	before := mustGetRun(h, run.ID)

	// A second, distinct project tries to resume the first project's run.
	otherDir := t.TempDir()
	other, err := h.depsProjects().Init(otherDir)
	if err != nil {
		t.Fatalf("Init other project: %v", err)
	}

	resumed, resumeErr := h.engine.Resume(other, run.ID, false)
	if resumeErr == nil {
		t.Fatal("resuming a run from another project must be refused")
	}
	if !strings.Contains(resumeErr.Error(), "project") {
		t.Errorf("error must explain the project mismatch: %v", resumeErr)
	}
	_ = resumed
	after := mustGetRun(h, run.ID)
	if after.Status != before.Status || after.CurrentState != before.CurrentState || after.OwnerID != before.OwnerID {
		t.Errorf("the run must be untouched: before %+v after %+v", before, after)
	}
	tasks, _ := h.store.ListTasks(run.ID)
	for _, tsk := range tasks {
		if tsk.Status == storage.TaskInProgress {
			t.Errorf("no task must have started for a refused resume: %+v", tsk)
		}
	}
}

func TestOnApprovalRefusesForeignStep(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)

	// A step approval claiming Specification while the run waits on
	// Discovery: the decision must be refused, evidence untouched.
	foreign := storage.Approval{
		ID: core.NewID("apr"), ProjectID: run.ProjectID, RunID: run.ID,
		Step: "specification", Kind: "workflow_step",
		Subject: "forged specification approval", Status: "pending", CreatedAt: "t",
	}
	if err := h.store.CreateApproval(foreign); err != nil {
		t.Fatal(err)
	}

	if _, err := h.engine.OnApprovalDecided(foreign.ID, true, "tobi", ""); err == nil {
		t.Fatal("an approval for another step must be refused")
	}
	evidence, _ := h.store.ListEvidence(run.ID, "discovery")
	for _, e := range evidence {
		if e.Status == storage.EvidencePassed && e.Mechanism == "human" {
			t.Errorf("discovery human evidence must not be promoted by a foreign approval: %+v", e)
		}
	}
	a, _ := h.store.GetApproval(foreign.ID)
	if a.Status != "pending" {
		t.Errorf("the forged approval must stay pending, got %s", a.Status)
	}
}

func TestContextDeterministicAndBounded(t *testing.T) {
	def := workflow.DiscoverySpecification()
	long := strings.Repeat("x", 40<<10)
	in := ContextInput{
		Project:    &storage.Project{ID: "prj", Name: "alpha", RootPath: "/p"},
		RunID:      "run_1",
		Goal:       "validate",
		Step:       def.Steps[0],
		StepIndex:  0,
		StepCount:  2,
		Department: mustDepartment("executive"),
		Skill:      &skill.Skill{Name: "office-hours", Version: "1.0.0", Provider: "gstack"},
		SkillBody:  long,
		Progress:   make([]string, 40),
	}
	for i := range in.Progress {
		in.Progress[i] = fmt.Sprintf("task discovery: done %d", i)
	}
	first := BuildContext(in)
	second := BuildContext(in)
	if first != second {
		t.Error("context must be deterministic")
	}
	if !strings.Contains(first, "... (truncated") {
		t.Error("oversized skill body must be truncated with a notice")
	}
	if strings.Count(first, "task discovery: done") > 15 {
		t.Error("progress lines must be bounded")
	}
	if !strings.Contains(first, "verified by human approval") {
		t.Error("human-verified criteria must be announced")
	}
	if !strings.Contains(first, "verified automatically") {
		t.Error("checked criteria must be announced")
	}
	if !strings.Contains(first, "never touch files outside it") {
		t.Error("constraints must be stated")
	}
}
