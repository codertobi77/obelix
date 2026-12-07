package orchestration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/obelix-agency/obelix/internal/agent"
	"github.com/obelix-agency/obelix/internal/agentruntime"
	"github.com/obelix-agency/obelix/internal/storage"
)

// withRuntime replaces the harness' legacy single-agent accessor with a
// multi-agent runtime built from explicit specifications. The default
// agent must exist because every unrouted step falls back to it.
func (h *harness) withRuntime(specs ...agent.Spec) *agentruntime.Runner {
	h.t.Helper()
	registry := agent.NewRegistry()
	registry.Register("generic", func(s agent.Spec) (agent.Agent, error) {
		return agent.NewGeneric(s.Name, s.Executable, s.Arguments, s.EffectiveTimeout()), nil
	})
	for _, spec := range specs {
		if err := registry.Add(spec); err != nil {
			h.t.Fatalf("add agent %s: %v", spec.ID, err)
		}
	}
	if err := registry.Validate(); err != nil {
		h.t.Fatalf("validate registry: %v", err)
	}
	runner := agentruntime.New(registry, nil)
	h.engine.deps.Runtime = func() (*agentruntime.Runner, error) { return runner, nil }
	h.engine.deps.AttemptsDir = filepath.Join(h.home, "attempts")
	return runner
}

func (h *harness) agentSpec(id string, opts ...func(*agent.Spec)) agent.Spec {
	spec := agent.Spec{
		ID:         id,
		Name:       id,
		Provider:   "generic",
		Executable: h.cfg.Agent.Executable,
		Arguments:  append([]string(nil), h.cfg.Agent.Arguments...),
		Timeout:    60 * time.Second,
	}
	for _, opt := range opts {
		opt(&spec)
	}
	return spec
}

// withVersionProbe answers the adapter's "--version" probe without running
// the script body, so detection never consumes single-use test markers or
// waits for a sleeping agent.
func withVersionProbe(body string) string {
	return "case \"$1\" in --version) echo fake-agent 1.0; exit 0;; esac\n" + body
}

func TestEngineRoutesStepsAndPersistsAttempt(t *testing.T) {
	h := newHarness(t, withVersionProbe(successScript), nil)
	h.withRuntime(
		h.agentSpec("default", func(s *agent.Spec) { s.Default = true }),
		h.agentSpec("exec-agent", func(s *agent.Spec) {
			s.Departments = []string{"executive"}
			s.DepartmentDefault = true
		}),
	)

	run := mustStart(h, true)
	if run.Status != storage.RunAwaitingApproval {
		t.Fatalf("run status = %q, want awaiting_approval (error: %s)", run.Status, run.Error)
	}

	tasks, err := h.store.ListTasks(run.ID)
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("tasks = %+v", tasks)
	}
	if tasks[0].AgentID != "exec-agent" {
		t.Errorf("task agent = %q, want exec-agent", tasks[0].AgentID)
	}
	if tasks[0].AttemptID == "" {
		t.Error("task must reference its execution attempt")
	}

	// The frozen plan is persisted with the run and names the routed agent.
	if !strings.Contains(run.Options, `"agent_plan"`) || !strings.Contains(run.Options, `"exec-agent"`) {
		t.Errorf("run options must freeze the agent plan: %s", run.Options)
	}

	attempts, err := h.store.ListExecutionAttempts(run.ID)
	if err != nil {
		t.Fatalf("ListExecutionAttempts: %v", err)
	}
	if len(attempts) != 1 {
		t.Fatalf("attempts = %+v", attempts)
	}
	attempt := attempts[0]
	if attempt.ID != tasks[0].AttemptID {
		t.Errorf("attempt id %q != task attempt id %q", attempt.ID, tasks[0].AttemptID)
	}
	if attempt.AgentID != "exec-agent" || attempt.Step != "discovery" || attempt.Attempt != 1 {
		t.Errorf("unexpected attempt: %+v", attempt)
	}
	if attempt.Status != agentruntime.OutcomeSucceeded || attempt.ExitCode != 0 {
		t.Errorf("attempt outcome = %+v", attempt)
	}
	if attempt.StdoutPath == "" {
		t.Fatal("captured stdout must be written to an attempt file")
	}
	info, err := os.Stat(attempt.StdoutPath)
	if err != nil {
		t.Fatalf("stat stdout: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("attempt output mode = %v, want 0600", info.Mode().Perm())
	}
	data, err := os.ReadFile(attempt.StdoutPath)
	if err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	if !strings.Contains(string(data), "## Opportunity brief") {
		t.Errorf("attempt stdout does not hold the captured deliverable:\n%s", data)
	}
}

func TestEngineRetryKeepsPlanAndGrowsAttemptNumbers(t *testing.T) {
	h := newHarness(t, withVersionProbe(flakyScript), nil)
	h.withRuntime(
		h.agentSpec("default", func(s *agent.Spec) { s.Default = true }),
		h.agentSpec("exec-agent", func(s *agent.Spec) {
			s.Departments = []string{"executive"}
			s.DepartmentDefault = true
		}),
	)

	run := mustStart(h, true)
	if run.Status != storage.RunFailed {
		t.Fatalf("first attempt status = %q, want failed", run.Status)
	}

	resumed, err := h.engine.Resume(h.proj, run.ID, true)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if resumed.Status != storage.RunAwaitingApproval {
		t.Fatalf("resumed status = %q (error: %s)", resumed.Status, resumed.Error)
	}

	attempts, err := h.store.ListExecutionAttempts(run.ID)
	if err != nil {
		t.Fatalf("ListExecutionAttempts: %v", err)
	}
	if len(attempts) != 2 {
		t.Fatalf("attempts = %+v", attempts)
	}
	if attempts[0].Attempt != 1 || attempts[0].Status != agentruntime.OutcomeFailed {
		t.Errorf("first attempt = %+v", attempts[0])
	}
	if attempts[1].Attempt != 2 || attempts[1].Status != agentruntime.OutcomeSucceeded {
		t.Errorf("second attempt = %+v", attempts[1])
	}
	for _, attempt := range attempts {
		if attempt.AgentID != "exec-agent" {
			t.Errorf("attempt %d routed to %q, want the frozen exec-agent", attempt.Attempt, attempt.AgentID)
		}
	}
}

func TestEngineCancellationReachesTheAgent(t *testing.T) {
	h := newHarness(t, withVersionProbe(sleepScript), nil)
	h.withRuntime(h.agentSpec("default", func(s *agent.Spec) { s.Default = true }))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.engine.SetContext(ctx)

	run := mustStart(h, true)
	if run.Status != storage.RunFailed {
		t.Fatalf("cancelled run status = %q, want failed", run.Status)
	}
	if !strings.Contains(run.Error, "cancelled") {
		t.Errorf("run error must explain the cancellation: %q", run.Error)
	}

	attempts, err := h.store.ListExecutionAttempts(run.ID)
	if err != nil {
		t.Fatalf("ListExecutionAttempts: %v", err)
	}
	if len(attempts) != 1 {
		t.Fatalf("attempts = %+v", attempts)
	}
	if attempts[0].Status != agentruntime.OutcomeCancelled || !attempts[0].Cancelled {
		t.Errorf("attempt = %+v, want cancelled", attempts[0])
	}
}
