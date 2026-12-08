package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/obelix-agency/obelix/internal/agent"
)

// TestRuntimeHelper is the simulated external agent used by the tests.
func TestRuntimeHelper(t *testing.T) {
	args := helperArgs()
	if args == nil {
		t.Skip("helper process only")
	}
	switch args[0] {
	case "echo":
		fmt.Fprint(os.Stdout, args[1])
	case "secret":
		fmt.Fprint(os.Stdout, os.Getenv("OBELIX_TEST_SECRET"))
		fmt.Fprint(os.Stderr, "token="+os.Getenv("OBELIX_TEST_SECRET"))
	case "env":
		fmt.Fprint(os.Stdout, os.Getenv(args[1]))
	case "meta":
		for _, name := range []string{"OBELIX_RUN_ID", "OBELIX_TASK_ID", "OBELIX_STEP", "OBELIX_AGENT_ID", "OBELIX_ATTEMPT"} {
			fmt.Fprintf(os.Stdout, "%s=%s\n", name, os.Getenv(name))
		}
	case "exit":
		code, _ := strconv.Atoi(args[1])
		os.Exit(code)
	case "sleep":
		time.Sleep(30 * time.Second)
	case "chunks":
		for i := 0; i < 3; i++ {
			fmt.Fprintf(os.Stdout, "chunk-%d\n", i)
			time.Sleep(20 * time.Millisecond)
		}
	default:
		os.Exit(2)
	}
	os.Exit(0)
}

func helperArgs() []string {
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			return os.Args[i+1:]
		}
	}
	return nil
}

func runtimeSpec(id string, helperArgs ...string) agent.Spec {
	args := append([]string{"-test.run=TestRuntimeHelper", "--"}, helperArgs...)
	return agent.Spec{
		ID:         id,
		Name:       id,
		Provider:   "generic",
		Executable: os.Args[0],
		Arguments:  args,
		Timeout:    10 * time.Second,
		Default:    true,
	}
}

func runtimeRegistry(t *testing.T, specs ...agent.Spec) (*agent.Registry, *agent.Router) {
	t.Helper()
	reg := agent.NewRegistry()
	for _, spec := range specs {
		if err := reg.Add(spec); err != nil {
			t.Fatalf("Add %q: %v", spec.ID, err)
		}
	}
	if err := reg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	return reg, agent.NewRouter(reg)
}

func TestRunSucceedsAndCapturesOutput(t *testing.T) {
	spec := runtimeSpec("fake", "echo", "{instruction}")
	runner := New(runtimeRegistry(t, spec))
	res, err := runner.Run(context.Background(), Request{Step: "development", Instruction: "hello runtime"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Succeeded() || res.Outcome != OutcomeSucceeded {
		t.Fatalf("result = %+v", res)
	}
	if res.Stdout != "hello runtime" {
		t.Fatalf("stdout = %q", res.Stdout)
	}
	if res.AgentID != "fake" || res.Provider != "generic" {
		t.Fatalf("agent identity = %+v", res)
	}
	if res.Duration <= 0 {
		t.Fatalf("duration = %s", res.Duration)
	}
}

func TestRunMasksSecretsEverywhere(t *testing.T) {
	t.Setenv("OBELIX_TEST_SECRET", "super-secret-value")
	spec := runtimeSpec("fake", "secret")
	spec.Env = []string{"OBELIX_TEST_SECRET"}
	runner := New(runtimeRegistry(t, spec))
	var mu sync.Mutex
	var streamed []string
	runner.SetSink(func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		streamed = append(streamed, e.Text)
	})
	res, err := runner.Run(context.Background(), Request{Step: "security_review", Instruction: "x"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Contains(res.Stdout, "super-secret-value") || strings.Contains(res.Stderr, "super-secret-value") {
		t.Fatalf("secret leaked: stdout=%q stderr=%q", res.Stdout, res.Stderr)
	}
	if !strings.Contains(res.Stdout, "***") {
		t.Fatalf("masked stdout = %q", res.Stdout)
	}
	mu.Lock()
	defer mu.Unlock()
	joined := strings.Join(streamed, "")
	if strings.Contains(joined, "super-secret-value") || !strings.Contains(joined, "***") {
		t.Fatalf("streamed output = %q", joined)
	}
}

func TestRunReportsMissingEnvironmentVariable(t *testing.T) {
	os.Unsetenv("OBELIX_TEST_MISSING")
	spec := runtimeSpec("fake", "echo", "x")
	spec.Env = []string{"OBELIX_TEST_MISSING"}
	runner := New(runtimeRegistry(t, spec))
	res, err := runner.Run(context.Background(), Request{Step: "development"})
	if err == nil || !strings.Contains(err.Error(), "not set") {
		t.Fatalf("error = %v", err)
	}
	if res == nil || res.Outcome != OutcomeError {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunNonZeroExitIsFailed(t *testing.T) {
	spec := runtimeSpec("fake", "exit", "3")
	runner := New(runtimeRegistry(t, spec))
	res, err := runner.Run(context.Background(), Request{Step: "development"})
	if !errors.Is(err, ErrFailed) {
		t.Fatalf("error = %v, want ErrFailed", err)
	}
	if res.Outcome != OutcomeFailed || res.ExitCode != 3 {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunTimeout(t *testing.T) {
	spec := runtimeSpec("fake", "sleep")
	runner := New(runtimeRegistry(t, spec))
	start := time.Now()
	res, err := runner.Run(context.Background(), Request{Step: "development", Timeout: 150 * time.Millisecond})
	if !errors.Is(err, agent.ErrTimeout) {
		t.Fatalf("error = %v", err)
	}
	if res.Outcome != OutcomeTimeout || !res.TimedOut {
		t.Fatalf("result = %+v", res)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
}

func TestRunCancellation(t *testing.T) {
	spec := runtimeSpec("fake", "sleep")
	runner := New(runtimeRegistry(t, spec))
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()
	res, err := runner.Run(ctx, Request{Step: "development"})
	if !errors.Is(err, agent.ErrCancelled) {
		t.Fatalf("error = %v", err)
	}
	if res.Outcome != OutcomeCancelled || !res.Cancelled {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunUsesDeclaredFallback(t *testing.T) {
	primary := runtimeSpec("primary", "echo", "x")
	primary.Executable = "obelix-agent-definitely-missing"
	primary.FallbackID = "fallback"
	fallback := runtimeSpec("fallback", "echo", "{instruction}")
	fallback.Default = false
	runner := New(runtimeRegistry(t, primary, fallback))
	res, err := runner.Run(context.Background(), Request{Step: "development", Instruction: "from fallback"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.FallbackUsed || res.AgentID != "fallback" {
		t.Fatalf("result = %+v", res)
	}
	if res.Stdout != "from fallback" {
		t.Fatalf("stdout = %q", res.Stdout)
	}
}

func TestRunnerRejectsPlanWithChangedFallback(t *testing.T) {
	primary := runtimeSpec("primary", "echo", "x")
	primary.Executable = "obelix-agent-definitely-missing"
	primary.FallbackID = "fallback"
	fallback := runtimeSpec("fallback", "echo", "{instruction}")
	fallback.Default = false
	other := runtimeSpec("other", "echo", "{instruction}")
	other.Default = false
	_, router := runtimeRegistry(t, primary, fallback, other)
	route, err := router.Route(agent.RouteRequest{Step: "development", AgentID: "primary"})
	if err != nil {
		t.Fatal(err)
	}
	changedPrimary := primary
	changedPrimary.FallbackID = "other"
	runner := New(runtimeRegistry(t, changedPrimary, fallback, other))
	if _, err := runner.Run(context.Background(), Request{
		Step: "development", AgentID: "primary", Route: &route, Instruction: "x",
	}); err == nil || !strings.Contains(err.Error(), "fallback changed") {
		t.Fatalf("a fallback introduced after the plan must be refused, got %v", err)
	}
}

func TestRunnerRefusesMissingRequiredCapability(t *testing.T) {
	spec := runtimeSpec("fake", "echo", "{instruction}")
	runner := New(runtimeRegistry(t, spec))
	res, err := runner.Run(context.Background(), Request{
		Step: "development", Instruction: "hi", RequiredCapabilities: []string{"no-such-capability"},
	})
	if err == nil || !strings.Contains(err.Error(), "does not provide required capabilities") {
		t.Fatalf("missing capability must be an explicit error, got res=%+v err=%v", res, err)
	}
}

func TestRunRefusesUnavailableWithoutFallback(t *testing.T) {
	spec := runtimeSpec("fake", "echo", "x")
	spec.Executable = "obelix-agent-definitely-missing"
	runner := New(runtimeRegistry(t, spec))
	res, err := runner.Run(context.Background(), Request{Step: "development"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("error = %v", err)
	}
	if res == nil || res.Outcome != OutcomeUnavailable {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(res.Error, "not found") {
		t.Fatalf("error detail = %q", res.Error)
	}
}

func TestRunInjectsRunMetadata(t *testing.T) {
	spec := runtimeSpec("fake", "meta")
	runner := New(runtimeRegistry(t, spec))
	res, err := runner.Run(context.Background(), Request{
		RunID: "run-1", TaskID: "task-1", Step: "development", Attempt: 2,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, want := range []string{
		"OBELIX_RUN_ID=run-1",
		"OBELIX_TASK_ID=task-1",
		"OBELIX_STEP=development",
		"OBELIX_AGENT_ID=fake",
		"OBELIX_ATTEMPT=2",
	} {
		if !strings.Contains(res.Stdout, want) {
			t.Fatalf("stdout %q does not contain %q", res.Stdout, want)
		}
	}
}

func TestRunRefusesReservedExecutionEnv(t *testing.T) {
	spec := runtimeSpec("fake", "echo", "x")
	runner := New(runtimeRegistry(t, spec))
	_, err := runner.Run(context.Background(), Request{
		Step: "development",
		Env:  map[string]string{"PATH": "/tmp/evil"},
	})
	if err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("error = %v", err)
	}
}

func TestRunStreamsChunks(t *testing.T) {
	spec := runtimeSpec("fake", "chunks")
	runner := New(runtimeRegistry(t, spec))
	var mu sync.Mutex
	var events []Event
	runner.SetSink(func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
	})
	if _, err := runner.Run(context.Background(), Request{Step: "development"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) == 0 {
		t.Fatal("no progress events")
	}
	var text strings.Builder
	for _, e := range events {
		if e.Stream != "stdout" {
			t.Fatalf("stream = %q", e.Stream)
		}
		text.WriteString(e.Text)
	}
	if !strings.Contains(text.String(), "chunk-0") || !strings.Contains(text.String(), "chunk-2") {
		t.Fatalf("streamed = %q", text.String())
	}
}
