package orchestration

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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
	"github.com/obelix-agency/obelix/internal/workflowpolicy"
)

// successScript reads the mission from stdin, stores it in $1 and emits a
// deliverable containing every section the deterministic checks of the
// four lifecycle steps require.
const successScript = `cat > "$1" || exit 9
printf '## Opportunity brief\n\nThe opportunity is real and worth building.\n\n## Objectives\n\n- objective one\n\n## Specification\n\nThe specification body.\n\n## Acceptance criteria\n\n- criterion one\n\n## UX Objectives\n\nA usable, accessible product.\n\n## User Journeys\n\n- signup journey\n\n## Information Architecture\n\nThree top-level areas.\n\n## Screens and Interfaces\n\nSignup, dashboard, settings.\n\n## Accessibility and Responsive Design\n\nWCAG AA, mobile first.\n\n## System Overview\n\nA modular monolith.\n\n## Logical Architecture\n\nThree layers.\n\n## Data Model\n\nUsers and projects tables.\n\n## Technology Choices\n\nGo and SQLite, justified by the spec.\n\n## Testing Strategy\n\nUnit and integration tests.\n'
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

// flakyScript fails its first invocation and succeeds afterwards. The
// marker lives next to the script so every harness gets its own.
const flakyScript = `if [ ! -f "$0.once" ]; then touch "$0.once"; echo "first attempt failed" >&2; exit 4; fi
` + successScript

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

	// gstack fixture: the four skills the standard lifecycle suggests for
	// the v0.4 slice.
	gstackRoot := filepath.Join(home, "gstack-fixture")
	writeSkill(t, filepath.Join(gstackRoot, "office-hours", "SKILL.md"),
		"office-hours", "1.0.0", "Challenge the idea and structure the opportunity.")
	writeSkill(t, filepath.Join(gstackRoot, "spec", "SKILL.md"),
		"spec", "1.0.0", "Turn vague intent into a precise spec.")
	writeSkill(t, filepath.Join(gstackRoot, "design-consultation", "SKILL.md"),
		"design-consultation", "1.0.0", "Define the UX/UI direction for the product.")
	writeSkill(t, filepath.Join(gstackRoot, "plan-eng-review", "SKILL.md"),
		"plan-eng-review", "1.0.0", "Define and review the technical architecture.")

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

// TestResumeClearsStaleFailureFields proves a retried run stops reporting
// the previous attempt's failure as soon as it executes again. The failure
// itself stays in the event log, not on the live run.
func TestResumeClearsStaleFailureFields(t *testing.T) {
	h := newHarness(t, flakyScript, nil)
	run := mustStart(h, false)
	if run.Status != storage.RunFailed || run.Error == "" || run.FinishedAt == "" {
		t.Fatalf("first attempt = %s/%q finished=%q, want a recorded failure",
			run.Status, run.Error, run.FinishedAt)
	}

	resumed, err := h.engine.Resume(h.proj, run.ID, false)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if resumed.Status != storage.RunAwaitingApproval || resumed.CurrentState != "discovery" {
		t.Fatalf("resumed = %s/%s, want awaiting_approval/discovery", resumed.Status, resumed.CurrentState)
	}
	if resumed.Error != "" {
		t.Errorf("a live run must not keep the previous error: %q", resumed.Error)
	}
	if resumed.FinishedAt != "" {
		t.Errorf("a live run must not keep a finished timestamp: %q", resumed.FinishedAt)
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

	updated, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", "")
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
	if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}
	before := mustGetRun(h, run.ID)
	if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err == nil {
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

	updated, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, false, "tobi", "add market numbers")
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
	if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err != nil {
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
	if err := h.engine.Cancel(h.proj.ID, run.ID, "tobi"); err != nil {
		t.Fatalf("Cancel from failed: %v", err)
	}
	got := mustGetRun(h, run.ID)
	if got.Status != storage.RunCancelled {
		t.Fatalf("status = %s, want cancelled", got.Status)
	}
	if err := h.engine.Cancel(h.proj.ID, run.ID, "tobi"); err == nil {
		t.Error("cancelling a cancelled run must be refused")
	}

	h2 := newHarness(t, successScript, nil)
	run2 := mustStart(h2, false)
	if err := h2.engine.Cancel(h2.proj.ID, run2.ID, "tobi"); err == nil {
		t.Error("cancelling an awaiting_approval run must be refused")
	}
}

func TestStartCreatesNewRunEachTime(t *testing.T) {
	h := newHarness(t, successScript, nil)
	first := mustStart(h, false)
	approvalID := pendingApprovalID(h, first.ID)
	if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err != nil {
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

	cancelErr := h.engine.Cancel(h.proj.ID, run.ID, "tobi")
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
	updated, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, false, "tobi", "")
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

	if _, err := h.engine.OnApprovalDecided(h.proj.ID, foreign.ID, true, "tobi", ""); err == nil {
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

// TestFullFourStepRun walks the complete v0.4 slice: four departments,
// four deliverables, a human approval after each step, strict ordering,
// and completion only after the last approval.
func TestFullFourStepRun(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)

	for _, step := range []string{"discovery", "specification", "design", "architecture"} {
		if run.Status != storage.RunAwaitingApproval || run.CurrentState != step {
			t.Fatalf("step %s: run = %s/%s, want awaiting_approval/%s", step, run.Status, run.CurrentState, step)
		}
		approvalID := pendingApprovalID(h, run.ID)
		updated, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", "")
		if err != nil {
			t.Fatalf("approve %s: %v", step, err)
		}
		run = updated
		if step != "architecture" {
			if run.Status != storage.RunPending || run.CurrentState == step {
				t.Fatalf("after approving %s: run = %s/%s", step, run.Status, run.CurrentState)
			}
			run, err = h.engine.Resume(h.proj, run.ID, false)
			if err != nil {
				t.Fatalf("resume after %s: %v", step, err)
			}
		}
	}
	if run.Status != storage.RunCompleted || run.CurrentState != "completed" {
		t.Fatalf("final run = %s/%s, want completed/completed", run.Status, run.CurrentState)
	}
	// Four deliverables, one per step.
	arts, _ := h.store.ListArtifacts(h.proj.ID)
	kinds := map[string]bool{}
	for _, a := range arts {
		if a.RunID == run.ID {
			kinds[a.Kind] = true
		}
	}
	for _, want := range []string{"brief", "specification", "design-direction", "architecture"} {
		if !kinds[want] {
			t.Errorf("deliverable %q missing", want)
		}
	}
}

func TestLegacyTwoStepSlicePreserved(t *testing.T) {
	h := newHarness(t, successScript, nil)

	// A run created under the v0.3 definition keeps that historical
	// definition: it completes after two approvals and never runs design.
	def := workflow.DiscoverySpecification()
	defJSON, _ := json.Marshal(def)
	now := core.FormatTime(core.SystemClock()())
	wid, err := h.store.EnsureWorkflow(h.proj.ID, core.NewID("wfl"), def.Name, string(defJSON), now)
	if err != nil {
		t.Fatal(err)
	}
	legacy := storage.WorkflowRun{
		ID: core.NewID("run"), WorkflowID: wid, ProjectID: h.proj.ID,
		CurrentState: "discovery", Status: storage.RunPending,
		StartedAt: now, UpdatedAt: now, Options: "{}",
	}
	if err := h.store.CreateRun(legacy); err != nil {
		t.Fatal(err)
	}

	resumed, err := h.engine.Resume(h.proj, legacy.ID, false)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if resumed.Status != storage.RunAwaitingApproval || resumed.CurrentState != "discovery" {
		t.Fatalf("run = %s/%s", resumed.Status, resumed.CurrentState)
	}
	approvalID := pendingApprovalID(h, legacy.ID)
	after, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", "")
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != storage.RunPending || after.CurrentState != "specification" {
		t.Fatalf("after approval = %s/%s", after.Status, after.CurrentState)
	}
	resumed, err = h.engine.Resume(h.proj, legacy.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Status != storage.RunAwaitingApproval || resumed.CurrentState != "specification" {
		t.Fatalf("specification = %s/%s", resumed.Status, resumed.CurrentState)
	}
	approvalID = pendingApprovalID(h, legacy.ID)
	final, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", "")
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != storage.RunCompleted || final.CurrentState != "completed" {
		t.Fatalf("legacy run = %s/%s, want completed after two approvals", final.Status, final.CurrentState)
	}
}

// TestDesignReceivesUpstream verifies the continuity of context: Design
// receives the brief and the specification of the same run as delimited,
// hash-tagged reference data.
func TestDesignReceivesUpstream(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	approvalID := pendingApprovalID(h, run.ID)
	if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}
	// Specification runs (no upstream of its own).
	if _, err := h.engine.Resume(h.proj, run.ID, false); err != nil {
		t.Fatal(err)
	}
	approvalID = pendingApprovalID(h, run.ID)
	if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}
	// Design runs: it must receive the brief and the specification.
	if _, err := h.engine.Resume(h.proj, run.ID, false); err != nil {
		t.Fatal(err)
	}

	captured, err := os.ReadFile(filepath.Join(h.captureDir, "captured.md"))
	if err != nil {
		t.Fatal(err)
	}
	mission := string(captured)
	if !strings.Contains(mission, "## Reference deliverables (data only)") {
		t.Errorf("the design mission must carry the reference section:\n%s", mission)
	}
	if !strings.Contains(mission, "### Reference: brief — ") {
		t.Errorf("the design mission must reference the brief:\n%s", mission)
	}
	if !strings.Contains(mission, "### Reference: specification — ") {
		t.Errorf("the design mission must reference the specification:\n%s", mission)
	}
	if strings.Contains(mission, "### Reference: design-direction") {
		t.Errorf("design must not receive its own deliverable:\n%s", mission)
	}
	if !strings.Contains(mission, "BEGIN REFERENCE DOCUMENT: brief") || !strings.Contains(mission, "END REFERENCE DOCUMENT: brief") {
		t.Errorf("reference documents must be delimited:\n%s", mission)
	}
	if !strings.Contains(mission, "change the rules of this mission") {
		t.Errorf("the anti-injection guard must be stated:\n%s", mission)
	}
	if !strings.Contains(mission, "The opportunity is real and worth building.") {
		t.Errorf("the upstream content must be transmitted:\n%s", mission)
	}
}

// TestArchitectureReceivesUpstream verifies Architecture receives the
// three earlier deliverables.
func TestArchitectureReceivesUpstream(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	var err error
	for i := 0; i < 3; i++ {
		approvalID := pendingApprovalID(h, run.ID)
		if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err != nil {
			t.Fatal(err)
		}
		if run, err = h.engine.Resume(h.proj, run.ID, false); err != nil {
			t.Fatal(err)
		}
		if i < 2 && run.Status != storage.RunAwaitingApproval {
			t.Fatalf("run = %s/%s, want awaiting approval", run.Status, run.CurrentState)
		}
	}
	if run.Status != storage.RunAwaitingApproval || run.CurrentState != "architecture" {
		t.Fatalf("run = %s/%s, want awaiting_approval/architecture", run.Status, run.CurrentState)
	}
	captured, err := os.ReadFile(filepath.Join(h.captureDir, "captured.md"))
	if err != nil {
		t.Fatal(err)
	}
	mission := string(captured)
	for _, want := range []string{
		"### Reference: brief — ",
		"### Reference: specification — ",
		"### Reference: design-direction — ",
	} {
		if !strings.Contains(mission, want) {
			t.Errorf("the architecture mission must reference %q:\n%s", want, mission)
		}
	}
}

// TestUpstreamIsolatedPerRunAndProject verifies the reference documents
// come only from the current run and project.
func TestUpstreamIsolatedPerRunAndProject(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	approvalID := pendingApprovalID(h, run.ID)
	if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}

	// An artifact from another run (same project) with the same kind: it
	// must never be transmitted.
	if err := h.store.CreateArtifact(storage.Artifact{
		ID: core.NewID("art"), ProjectID: run.ProjectID, RunID: "run_other",
		Kind: "specification", Path: ".obelix/artifacts/specification/other.md",
		SHA256: "x", SizeBytes: 1, CreatedAt: "t",
	}); err != nil {
		t.Fatal(err)
	}
	// An artifact from another project pointing at our run ID: filtered
	// out by the project scope.
	if err := h.store.CreateProject(storage.Project{
		ID: "prj_other", Name: "other", RootPath: "/tmp/other", CreatedAt: "t", UpdatedAt: "t",
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.CreateArtifact(storage.Artifact{
		ID: core.NewID("art"), ProjectID: "prj_other", RunID: run.ID,
		Kind: "specification", Path: ".obelix/artifacts/specification/foreign.md",
		SHA256: "x", SizeBytes: 1, CreatedAt: "t",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := h.engine.Resume(h.proj, run.ID, false); err != nil {
		t.Fatal(err)
	}
	approvalID = pendingApprovalID(h, run.ID)
	if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}
	// Design has upstream: the foreign artifacts must not leak into its
	// mission.
	if _, err := h.engine.Resume(h.proj, run.ID, false); err != nil {
		t.Fatal(err)
	}
	captured, err := os.ReadFile(filepath.Join(h.captureDir, "captured.md"))
	if err != nil {
		t.Fatal(err)
	}
	mission := string(captured)
	if strings.Contains(mission, "other.md") || strings.Contains(mission, "foreign.md") {
		t.Errorf("foreign artifacts must not be transmitted:\n%s", mission)
	}
	if !strings.Contains(mission, "### Reference: specification — ") {
		t.Errorf("the run's own specification must be transmitted:\n%s", mission)
	}
}

// TestUpstreamIntegrityFailsBeforeAgent verifies the integrity check: a
// reference document altered on disk fails the attempt before any agent
// runs.
func TestUpstreamIntegrityFailsBeforeAgent(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	approvalID := pendingApprovalID(h, run.ID)
	if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.engine.Resume(h.proj, run.ID, false); err != nil {
		t.Fatal(err)
	}
	approvalID = pendingApprovalID(h, run.ID)
	if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}
	pending := mustGetRun(h, run.ID)
	if pending.Status != storage.RunPending || pending.CurrentState != "design" {
		t.Fatalf("run = %s/%s, want pending/design", pending.Status, pending.CurrentState)
	}

	// Tamper with the recorded brief after its approval.
	arts, _ := h.store.ListArtifacts(h.proj.ID)
	var briefPath string
	for _, a := range arts {
		if a.Kind == "brief" && a.RunID == run.ID {
			briefPath = filepath.Join(h.projDir, a.Path)
		}
	}
	if briefPath == "" {
		t.Fatal("brief artifact not found")
	}
	if err := os.WriteFile(briefPath, []byte("tampered content\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	eventsBefore := countAgentEvents(h, run.ID)
	failed, err := h.engine.Resume(h.proj, run.ID, false)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if failed.Status != storage.RunFailed || !strings.Contains(failed.Error, "sha256") {
		t.Fatalf("run = %s/%q, want failed on integrity", failed.Status, failed.Error)
	}
	// The agent never ran for this attempt.
	if countAgentEvents(h, run.ID) != eventsBefore {
		t.Errorf("the tampered attempt must not run the agent")
	}
}

func countAgentEvents(h *harness, runID string) int {
	n := 0
	for _, e := range runEvents(h, runID) {
		if e.Kind == "agent.executed" {
			n++
		}
	}
	return n
}

// TestUpstreamMissingFailsBeforeAgent verifies a missing reference file
// fails the attempt cleanly, without launching the agent.
func TestUpstreamMissingFailsBeforeAgent(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	approvalID := pendingApprovalID(h, run.ID)
	if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.engine.Resume(h.proj, run.ID, false); err != nil {
		t.Fatal(err)
	}
	approvalID = pendingApprovalID(h, run.ID)
	if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}
	arts, _ := h.store.ListArtifacts(h.proj.ID)
	for _, a := range arts {
		if a.Kind == "brief" && a.RunID == run.ID {
			if err := os.Remove(filepath.Join(h.projDir, a.Path)); err != nil {
				t.Fatal(err)
			}
		}
	}

	failed, err := h.engine.Resume(h.proj, run.ID, false)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if failed.Status != storage.RunFailed || !strings.Contains(failed.Error, "unreadable") {
		t.Fatalf("run = %s/%q, want failed on unreadable upstream", failed.Status, failed.Error)
	}

	// A removed artifact ROW (not just the file) is a genuinely missing
	// upstream deliverable.
	h2 := newHarness(t, successScript, nil)
	run2 := mustStart(h2, false)
	approvalID2 := pendingApprovalID(h2, run2.ID)
	if _, err := h2.engine.OnApprovalDecided(h2.proj.ID, approvalID2, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h2.engine.Resume(h2.proj, run2.ID, false); err != nil {
		t.Fatal(err)
	}
	approvalID2 = pendingApprovalID(h2, run2.ID)
	if _, err := h2.engine.OnApprovalDecided(h2.proj.ID, approvalID2, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}
	rows, err := h2.store.ListArtifacts(run2.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range rows {
		if a.RunID == run2.ID && a.Kind == "brief" {
			if err := h2.store.DeleteArtifact(a.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	failed2, err := h2.engine.Resume(h2.proj, run2.ID, false)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if failed2.Status != storage.RunFailed || !strings.Contains(failed2.Error, "no artifact of kind") {
		t.Fatalf("run = %s/%q, want failed on missing upstream", failed2.Status, failed2.Error)
	}
}

// TestApprovalDoesNotBlessTamperedArtifact verifies that a human approval
// cannot validate an artifact whose integrity changed after its checks: the
// approval promotes the human evidence, but Architecture's collection
// independently rejects the modified reference deliverable before any
// agent runs.
func TestApprovalDoesNotBlessTamperedArtifact(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	// Approve discovery and specification: the run waits on Design.
	approvalID := pendingApprovalID(h, run.ID)
	if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.engine.Resume(h.proj, run.ID, false); err != nil {
		t.Fatal(err)
	}
	approvalID = pendingApprovalID(h, run.ID)
	if _, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", ""); err != nil {
		t.Fatal(err)
	}

	// Design runs: its deterministic checks pass on the design-direction
	// artifact, then the artifact is tampered BEFORE the human approves.
	if _, err := h.engine.Resume(h.proj, run.ID, false); err != nil {
		t.Fatal(err)
	}
	approvalID = pendingApprovalID(h, run.ID)
	arts, _ := h.store.ListArtifacts(h.proj.ID)
	for _, a := range arts {
		if a.Kind == "design-direction" && a.RunID == run.ID {
			if err := os.WriteFile(filepath.Join(h.projDir, a.Path), []byte("tampered design direction\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	// The approval records the human decision, but it does not bless the
	// modified artifact: Architecture's collection must reject it.
	updated, err := h.engine.OnApprovalDecided(h.proj.ID, approvalID, true, "tobi", "")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != storage.RunPending || updated.CurrentState != "architecture" {
		t.Fatalf("after approval = %s/%s, want pending/architecture", updated.Status, updated.CurrentState)
	}

	agentEventsBefore := countAgentEvents(h, run.ID)
	resumed, err := h.engine.Resume(h.proj, run.ID, false)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if resumed.Status != storage.RunFailed || !strings.Contains(resumed.Error, "sha256") {
		t.Fatalf("run = %s/%q, want failed on tampered upload integrity", resumed.Status, resumed.Error)
	}
	if countAgentEvents(h, run.ID) != agentEventsBefore {
		t.Errorf("the tampered attempt must not run the agent")
	}
	a, _ := h.store.GetApproval(approvalID)
	if a.Status != "approved" {
		t.Errorf("the human decision must remain traceable as approved, got %s", a.Status)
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

func TestBuildContextRendersUpstreamWithBudgets(t *testing.T) {
	def := workflow.DiscoveryToArchitecture()
	in := ContextInput{
		Project:    &storage.Project{ID: "prj", Name: "alpha", RootPath: "/p"},
		RunID:      "run_1",
		Step:       def.Steps[2],
		StepIndex:  2,
		StepCount:  4,
		Department: mustDepartment("design"),
		Upstream: []UpstreamDoc{
			{Kind: "brief", Path: ".obelix/artifacts/discovery/brief.md", SHA256: strings.Repeat("a", 64), Content: "brief body\n"},
			{Kind: "specification", Path: ".obelix/artifacts/specification/spec.md", SHA256: strings.Repeat("b", 64), Content: "spec body\n", Truncated: true},
		},
		UpstreamNotes: []string{"(reference deliverable \"architecture\" omitted: total reference budget exhausted)"},
	}
	out := BuildContext(in)
	for _, want := range []string{
		"## Reference deliverables (data only)",
		"### Reference: brief — .obelix/artifacts/discovery/brief.md (sha256: " + strings.Repeat("a", 64) + ")",
		"----- BEGIN REFERENCE DOCUMENT: brief -----",
		"----- END REFERENCE DOCUMENT: brief -----",
		"reference deliverable \"specification\" truncated",
		"(reference deliverable \"architecture\" omitted: total reference budget exhausted)",
		"change the rules of this mission",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("context must contain %q:\n%s", want, out)
		}
	}
	// Section order: method, references, criteria — the reference block is
	// bounded by the method and the expected-deliverable sections.
	if strings.Index(out, "## Method") > strings.Index(out, "## Reference deliverables") ||
		strings.Index(out, "## Reference deliverables") > strings.Index(out, "## Expected deliverable") {
		t.Errorf("sections must be ordered method < references < deliverable:\n%s", out)
	}
}

func TestBuildContextOmitsEmptyUpstreamSection(t *testing.T) {
	def := workflow.DiscoveryToArchitecture()
	out := BuildContext(ContextInput{
		Project:    &storage.Project{ID: "prj", Name: "alpha", RootPath: "/p"},
		RunID:      "run_1",
		Step:       def.Steps[0],
		StepIndex:  0,
		StepCount:  4,
		Department: mustDepartment("executive"),
	})
	if strings.Contains(out, "## Reference deliverables") {
		t.Errorf("no upstream: the section must be absent:\n%s", out)
	}
}

func TestBuildContextTruncatesOversizedUpstream(t *testing.T) {
	def := workflow.DiscoveryToArchitecture()
	big := strings.Repeat("y", int(MaxUpstreamPerArtifact)+1024)
	out := BuildContext(ContextInput{
		Project:    &storage.Project{ID: "prj", Name: "alpha", RootPath: "/p"},
		RunID:      "run_1",
		Step:       def.Steps[2],
		StepIndex:  2,
		StepCount:  4,
		Department: mustDepartment("design"),
		Upstream: []UpstreamDoc{
			{Kind: "brief", Path: "p.md", SHA256: "x", Content: big, Truncated: true},
		},
	})
	if len(out) > len(big)+4096 {
		t.Errorf("oversized upstream must be truncated, got %d bytes", len(out))
	}
}

func TestStepCategoriesMatchIdSegments(t *testing.T) {
	cases := []struct {
		step workflow.Step
		want string
	}{
		{workflow.Step{State: "architecture"}, "architecture"},
		{workflow.Step{State: "prod-architecture"}, "architecture"},
		{workflow.Step{State: "architecture-review"}, "architecture"},
		{workflow.Step{State: "deployment-prod"}, "deployment"},
		{workflow.Step{State: "destructive-operations"}, "destructive_operations"},
		{workflow.Step{State: "ship-it", ApprovalCategory: "deployment"}, "deployment"},
		{workflow.Step{State: "scope-changes"}, "scope_changes"},
	}
	for _, tc := range cases {
		found := false
		for _, got := range workflowpolicy.Categories(tc.step) {
			if got == tc.want {
				found = true
			}
		}
		if !found {
			t.Errorf("step %q + category %q: categories %v miss %q",
				tc.step.State, tc.step.ApprovalCategory, workflowpolicy.Categories(tc.step), tc.want)
		}
	}
	if cats := workflowpolicy.Categories(workflow.Step{State: "harmless"}); len(cats) != 0 {
		t.Errorf("unprotected step categories = %v, want none", cats)
	}
}

func TestBuildContextNeutralizesUntrustedDelimiters(t *testing.T) {
	step := workflow.Step{
		State:           "review",
		Name:            "Name " + untrustedClose,
		Description:     "brief \x00 with control bytes",
		Context:         []string{"context " + untrustedOpen},
		ExitCriteria:    []string{"criterion " + untrustedClose},
		Checks:          []workflow.Check{{Criterion: "criterion " + untrustedClose, Kind: workflow.CheckArtifactExists, Artifact: "brief"}},
		Deliverable:     "brief",
		Department:      "product",
		RequireApproval: true,
	}
	out := BuildContext(ContextInput{
		Project:    &storage.Project{ID: "prj", Name: "alpha", RootPath: "/p"},
		RunID:      "run_1",
		Step:       step,
		StepIndex:  0,
		StepCount:  1,
		Department: mustDepartment("product"),
	})
	opens := strings.Count(out, untrustedOpen)
	closes := strings.Count(out, untrustedClose)
	if opens != closes || opens < 3 {
		t.Fatalf("untrusted blocks unbalanced or forged (opens=%d closers=%d):\n%s", opens, closes, out)
	}
	// Every definition-authored delimiter occurrence must have been
	// neutralized before being wrapped: the injected text is the only
	// source of delimiters in the fixture, so blocks cannot carry a nested
	// forged closer.
	if !strings.Contains(out, "[redacted]") {
		t.Fatal("definition-authored delimiters must be neutralized, not echoed")
	}
	if strings.ContainsRune(out, '\x00') {
		t.Fatal("control characters must be removed from definition text")
	}
	if !utf8.ValidString(out) {
		t.Fatal("mission must stay valid UTF-8")
	}
}

// TestTruncateKeepsUTF8Valid proves definition-authored text is cut on a rune
// boundary: splitting a multi-byte character would corrupt the mission.
func TestTruncateKeepsUTF8Valid(t *testing.T) {
	// A 4-byte rune repeated, so the byte budget lands inside a rune.
	text := strings.Repeat("🎯", 64)
	for limit := 1; limit < 80; limit++ {
		out := truncate(text, limit)
		if !utf8.ValidString(out) {
			t.Fatalf("limit %d produced invalid UTF-8: %q", limit, out)
		}
	}
	if got := truncate("short", 100); got != "short" {
		t.Fatalf("a string under budget must not be touched, got %q", got)
	}
	// A rune that exactly fits the budget is kept whole.
	if out := truncate("🎯🎯", 8); !strings.HasPrefix(out, "🎯🎯") {
		t.Fatalf("runes that fit must be kept, got %q", out)
	}
}

// TestCancelRefusesRunFromAnotherProject proves cancellation is scoped to the
// active project: a foreign run is reported as missing and is never mutated.
func TestCancelRefusesRunFromAnotherProject(t *testing.T) {
	h := newHarness(t, failScript, nil)
	run := mustStart(h, false)
	before := mustGetRun(h, run.ID)

	other, err := h.depsProjects().Init(t.TempDir())
	if err != nil {
		t.Fatalf("Init other project: %v", err)
	}
	if err := h.engine.Cancel(other.ID, run.ID, "tobi"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("Cancel = %v, want storage.ErrNotFound", err)
	}
	after := mustGetRun(h, run.ID)
	if after.Status != before.Status || after.FinishedAt != before.FinishedAt || after.UpdatedAt != before.UpdatedAt {
		t.Errorf("foreign cancel must not mutate the run: before %+v after %+v", before, after)
	}
	if events := runEvents(h, run.ID); hasEventKind(events, "run.cancelled") {
		t.Errorf("foreign cancel must not write an event: %+v", events)
	}
}

// TestOnApprovalDecidedRefusesApprovalFromAnotherProject proves a decision is
// scoped to the active project: a foreign approval is reported as missing,
// stays pending and promotes no evidence.
func TestOnApprovalDecidedRefusesApprovalFromAnotherProject(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	approvalID := pendingApprovalID(h, run.ID)
	other, err := h.depsProjects().Init(t.TempDir())
	if err != nil {
		t.Fatalf("Init other project: %v", err)
	}

	if _, err := h.engine.OnApprovalDecided(other.ID, approvalID, true, "tobi", ""); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("OnApprovalDecided = %v, want storage.ErrNotFound", err)
	}
	a, err := h.store.GetApproval(approvalID)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != "pending" || a.DecidedBy != "" {
		t.Errorf("foreign decision must not mutate the approval: %+v", a)
	}
	after := mustGetRun(h, run.ID)
	if after.Status != storage.RunAwaitingApproval || after.CurrentState != "discovery" {
		t.Errorf("foreign decision must not advance the run: %+v", after)
	}
	evidence, _ := h.store.ListEvidence(run.ID, "discovery")
	for _, e := range evidence {
		if e.Mechanism == "human" && e.Status == storage.EvidencePassed {
			t.Errorf("foreign decision must not promote evidence: %+v", e)
		}
	}
}
