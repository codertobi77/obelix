// Package agentruntime owns the lifecycle of one external agent execution.
// It is independent from the workflow engine and from storage: callers
// provide a resolved instruction, the runtime routes it, prepares the
// environment, runs the adapter, masks secrets, classifies the outcome and
// returns all metadata needed to persist an execution attempt.
package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/obelix-agency/obelix/internal/agent"
)

// Outcome classifies one execution.
const (
	OutcomeSucceeded   = "succeeded"
	OutcomeFailed      = "failed"
	OutcomeTimeout     = "timeout"
	OutcomeCancelled   = "cancelled"
	OutcomeUnavailable = "unavailable"
	OutcomeError       = "error"
)

// Errors returned in addition to an unavailable, timed out or cancelled
// result.
var (
	// ErrUnavailable reports that neither the routed agent nor its
	// declared fallback is installed on this machine.
	ErrUnavailable = errors.New("agent unavailable")
	// ErrFailed reports a non-zero exit code. The result carries the
	// exit code and captured streams.
	ErrFailed = errors.New("agent exited with a non-zero status")
)

// Request describes one execution. AgentID and Department are optional
// routing hints; a request with neither uses the global default agent.
type Request struct {
	RunID       string
	TaskID      string
	Step        string
	Department  string
	AgentID     string
	Attempt     int
	Instruction string
	WorkingDir  string
	// Env carries non-secret values for this execution (run metadata).
	// It can never override a runtime-reserved variable or a configured
	// agent variable.
	Env map[string]string
	// Timeout, when positive and shorter than the agent timeout, bounds
	// the execution.
	Timeout time.Duration
	// Route, when set, is the frozen route from the run's agent plan.
	// It is revalidated and used as-is: the runner never re-routes
	// around a frozen plan.
	Route *agent.Route
	// RequiredCapabilities must be provided by whichever agent
	// (primary or declared fallback) actually executes.
	RequiredCapabilities []string
}

// Event is one masked output chunk reported while the agent runs.
type Event struct {
	At     time.Time `json:"at"`
	Stream string    `json:"stream"`
	Text   string    `json:"text"`
}

// Sink receives progress events synchronously.
type Sink func(Event)

// Result is the complete, persistable outcome of one execution.
type Result struct {
	RunID        string          `json:"run_id,omitempty"`
	TaskID       string          `json:"task_id,omitempty"`
	Step         string          `json:"step,omitempty"`
	Attempt      int             `json:"attempt,omitempty"`
	AgentID      string          `json:"agent_id"`
	Provider     string          `json:"provider"`
	FallbackID   string          `json:"fallback_id,omitempty"`
	FallbackUsed bool            `json:"fallback_used,omitempty"`
	Outcome      string          `json:"outcome"`
	ExitCode     int             `json:"exit_code"`
	Stdout       string          `json:"stdout,omitempty"`
	Stderr       string          `json:"stderr,omitempty"`
	Truncated    bool            `json:"truncated,omitempty"`
	TimedOut     bool            `json:"timed_out,omitempty"`
	Cancelled    bool            `json:"cancelled,omitempty"`
	StartedAt    time.Time       `json:"started_at"`
	FinishedAt   time.Time       `json:"finished_at"`
	Duration     time.Duration   `json:"duration"`
	Detection    agent.Detection `json:"detection"`
	Route        agent.Route     `json:"route"`
	Error        string          `json:"error,omitempty"`
}

// Succeeded reports whether the agent exited with status zero.
func (r *Result) Succeeded() bool { return r != nil && r.Outcome == OutcomeSucceeded }

// Runner executes agents resolved through a registry and router.
type Runner struct {
	registry *agent.Registry
	router   *agent.Router
	sink     Sink
}

// New builds a runtime. The router may be nil, in which case one is built
// over the registry.
func New(registry *agent.Registry, router *agent.Router) *Runner {
	if router == nil && registry != nil {
		router = agent.NewRouter(registry)
	}
	return &Runner{registry: registry, router: router}
}

// SetSink installs the default progress sink. A request cannot override
// it; callers that need another sink build another Runner.
func (r *Runner) SetSink(sink Sink) { r.sink = sink }

// Route resolves the execution plan without running anything. It is used
// by the workflow engine to freeze a plan at run start.
func (r *Runner) Route(req Request) (agent.Route, error) {
	if r == nil || r.registry == nil {
		return agent.Route{}, agent.ErrNoAgentConfigured
	}
	step := req.Step
	if step == "" {
		step = "manual"
	}
	return r.router.Route(agent.RouteRequest{
		Step:       step,
		Department: req.Department,
		AgentID:    req.AgentID,
	})
}

// Plan resolves a frozen routing plan for a sequence of steps.
func (r *Runner) Plan(requests []agent.RouteRequest) (agent.Plan, error) {
	if r == nil || r.router == nil {
		return agent.Plan{}, agent.ErrNoAgentConfigured
	}
	return r.router.Plan(requests)
}

// ValidatePlan checks a plan reloaded from storage on resume.
func (r *Runner) ValidatePlan(plan agent.Plan) error {
	if r == nil || r.router == nil {
		return agent.ErrNoAgentConfigured
	}
	return r.router.ValidatePlan(plan)
}

// Run executes one request and classifies the outcome. A non-zero exit
// code returns ErrFailed with a complete result; launch failures,
// unavailability, timeouts and cancellation return their own error.
func (r *Runner) Run(ctx context.Context, req Request) (*Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if r == nil || r.registry == nil {
		return nil, agent.ErrNoAgentConfigured
	}
	var route agent.Route
	if req.Route != nil {
		route = *req.Route
		if err := r.router.ValidatePlan(agent.Plan{Routes: []agent.Route{route}}); err != nil {
			return nil, fmt.Errorf("agent plan: %w", err)
		}
	} else {
		var err error
		route, err = r.Route(req)
		if err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return &Result{
			RunID: req.RunID, TaskID: req.TaskID, Step: req.Step,
			AgentID: route.AgentID, FallbackID: route.FallbackID,
			Outcome: OutcomeCancelled, Cancelled: true, Route: route,
			Error: err.Error(), StartedAt: time.Now().UTC(), FinishedAt: time.Now().UTC(),
		}, fmt.Errorf("agent %q: %w", route.AgentID, agent.ErrCancelled)
	}

	adapter, spec, err := r.registry.Resolve(route.AgentID)
	if err != nil {
		return nil, err
	}
	started := time.Now().UTC()
	result := &Result{
		RunID: req.RunID, TaskID: req.TaskID, Step: req.Step, Attempt: req.Attempt,
		AgentID: spec.ID, Provider: spec.Provider, FallbackID: route.FallbackID,
		Route: route, StartedAt: started,
	}

	if spec.Disabled {
		result.Outcome = OutcomeUnavailable
		result.FinishedAt = time.Now().UTC()
		result.Duration = result.FinishedAt.Sub(started)
		result.Error = fmt.Sprintf("agent %q is disabled", spec.ID)
		return result, fmt.Errorf("%w: %s", ErrUnavailable, result.Error)
	}

	detection, detectErr := adapter.Detect(ctx)
	if detectErr != nil && ctx.Err() != nil {
		return r.finishCancelled(result, ctx.Err())
	}
	chosen, chosenSpec := adapter, spec
	if !detection.Found {
		result.Detection = detection
		if route.FallbackID == "" {
			result.Outcome = OutcomeUnavailable
			result.FinishedAt = time.Now().UTC()
			result.Duration = result.FinishedAt.Sub(started)
			result.Error = fmt.Sprintf("agent %q is unavailable: %s", spec.ID, detection.Detail)
			return result, fmt.Errorf("%w: %s", ErrUnavailable, result.Error)
		}
		fallbackAdapter, fallbackSpec, resolveErr := r.registry.Resolve(route.FallbackID)
		if resolveErr == nil && fallbackSpec.Disabled {
			resolveErr = fmt.Errorf("fallback agent %q is disabled", fallbackSpec.ID)
		}
		if resolveErr != nil {
			result.Outcome = OutcomeUnavailable
			result.Error = fmt.Sprintf("agent %q is unavailable and fallback %q cannot be built: %v", spec.ID, route.FallbackID, resolveErr)
			return result, fmt.Errorf("%w: %s", ErrUnavailable, result.Error)
		}
		fallbackDetection, fallbackErr := fallbackAdapter.Detect(ctx)
		if fallbackErr != nil && ctx.Err() != nil {
			return r.finishCancelled(result, ctx.Err())
		}
		if !fallbackDetection.Found {
			result.Outcome = OutcomeUnavailable
			result.FinishedAt = time.Now().UTC()
			result.Duration = result.FinishedAt.Sub(started)
			result.Error = fmt.Sprintf("agent %q is unavailable (%s) and fallback %q is unavailable (%s)",
				spec.ID, detection.Detail, fallbackSpec.ID, fallbackDetection.Detail)
			return result, fmt.Errorf("%w: %s", ErrUnavailable, result.Error)
		}
		chosen, chosenSpec = fallbackAdapter, fallbackSpec
		result.FallbackUsed = true
		result.Detection = fallbackDetection
		result.AgentID = fallbackSpec.ID
		result.Provider = fallbackSpec.Provider
		result.Route.AgentID = fallbackSpec.ID
	} else {
		result.Detection = detection
	}

	if len(req.RequiredCapabilities) > 0 {
		caps := agent.EffectiveCapabilities(chosen.Capabilities(), chosenSpec.Capabilities)
		var missing []string
		for _, want := range req.RequiredCapabilities {
			if !caps.Supports(want) {
				missing = append(missing, want)
			}
		}
		if len(missing) > 0 {
			result.Outcome = OutcomeError
			result.Error = fmt.Sprintf("agent %q does not provide required capabilities: %s", chosenSpec.ID, strings.Join(missing, ", "))
			result.FinishedAt = time.Now().UTC()
			result.Duration = result.FinishedAt.Sub(started)
			return result, errors.New(result.Error)
		}
	}

	env, secretValues, err := buildEnv(chosenSpec, req)
	if err != nil {
		result.Outcome = OutcomeError
		result.Error = err.Error()
		result.FinishedAt = time.Now().UTC()
		result.Duration = result.FinishedAt.Sub(started)
		return result, err
	}
	mask := newMasker(secretValues)
	sink := r.sink
	streamMask := newStreamMasker(mask)
	output := func(stream agent.Stream, chunk []byte) {
		if sink == nil || len(chunk) == 0 {
			return
		}
		if text := streamMask.Write(string(stream), chunk); text != "" {
			sink(Event{At: time.Now().UTC(), Stream: string(stream), Text: text})
		}
	}

	execResult, execErr := chosen.Execute(ctx, agent.Request{
		Instruction: req.Instruction,
		WorkingDir:  req.WorkingDir,
		Env:         env,
		Timeout:     req.Timeout,
		Output:      output,
	})
	for _, stream := range []agent.Stream{agent.StreamStdout, agent.StreamStderr} {
		if text := streamMask.Flush(string(stream)); text != "" && sink != nil {
			sink(Event{At: time.Now().UTC(), Stream: string(stream), Text: text})
		}
	}
	result.FinishedAt = time.Now().UTC()
	if execResult != nil {
		result.ExitCode = execResult.ExitCode
		result.Stdout = mask.Mask(execResult.Stdout)
		result.Stderr = mask.Mask(execResult.Stderr)
		result.Truncated = execResult.Truncated
		result.TimedOut = execResult.Timeout
		result.Cancelled = execResult.Cancelled
		if execResult.Duration > 0 {
			result.Duration = execResult.Duration
		}
	}
	if result.Duration == 0 {
		result.Duration = result.FinishedAt.Sub(started)
	}
	switch {
	case errors.Is(execErr, agent.ErrTimeout), result.TimedOut:
		result.Outcome = OutcomeTimeout
		result.Error = execErr.Error()
		return result, fmt.Errorf("agent %q: %w", result.AgentID, agent.ErrTimeout)
	case errors.Is(execErr, agent.ErrCancelled), result.Cancelled:
		result.Outcome = OutcomeCancelled
		result.Error = execErr.Error()
		return result, fmt.Errorf("agent %q: %w", result.AgentID, agent.ErrCancelled)
	case execErr != nil:
		result.Outcome = OutcomeError
		result.Error = execErr.Error()
		return result, execErr
	case result.ExitCode != 0:
		result.Outcome = OutcomeFailed
		result.Error = fmt.Sprintf("agent %q exited with status %d", result.AgentID, result.ExitCode)
		return result, fmt.Errorf("%w: %s", ErrFailed, result.Error)
	}
	result.Outcome = OutcomeSucceeded
	return result, nil
}

func (r *Runner) finishCancelled(result *Result, cause error) (*Result, error) {
	now := time.Now().UTC()
	result.Outcome = OutcomeCancelled
	result.Cancelled = true
	result.FinishedAt = now
	result.Duration = now.Sub(result.StartedAt)
	result.Error = cause.Error()
	return result, fmt.Errorf("agent %q: %w", result.AgentID, agent.ErrCancelled)
}

// buildEnv resolves the agent environment references. Only names are
// configuration: values are read from the ΦBelix process at execution time
// and never persisted. A declared variable that is absent is an explicit
// error rather than a silently reduced environment.
func buildEnv(spec agent.Spec, req Request) (map[string]string, []string, error) {
	env := make(map[string]string, len(spec.Env)+len(req.Env)+5)
	secrets := make([]string, 0, len(spec.Env))
	for _, name := range spec.Env {
		value, ok := os.LookupEnv(name)
		if !ok {
			return nil, nil, fmt.Errorf("agent %q: required environment variable %q is not set", spec.ID, name)
		}
		env[name] = value
		if len(value) >= 4 {
			secrets = append(secrets, value)
		}
	}
	keys := make([]string, 0, len(req.Env))
	for k := range req.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !agent.ValidEnvName(k) {
			return nil, nil, fmt.Errorf("execution environment variable %q is not a valid name", k)
		}
		if agent.ReservedEnvName(k) {
			return nil, nil, fmt.Errorf("execution environment variable %q is reserved by the runtime", k)
		}
		if _, exists := env[k]; exists {
			return nil, nil, fmt.Errorf("execution environment variable %q is already configured by agent %q", k, spec.ID)
		}
		env[k] = req.Env[k]
	}
	metadata := map[string]string{
		"OBELIX_RUN_ID":   req.RunID,
		"OBELIX_TASK_ID":  req.TaskID,
		"OBELIX_STEP":     req.Step,
		"OBELIX_AGENT_ID": spec.ID,
		"OBELIX_ATTEMPT":  fmt.Sprintf("%d", req.Attempt),
	}
	for k, v := range metadata {
		if v == "" || v == "0" {
			continue
		}
		env[k] = v
	}
	return env, secrets, nil
}

// masker replaces known secret values in captured output. Short values are
// ignored: masking every occurrence of a one-character value would destroy
// the report without protecting anything.
type masker struct {
	values []string
}

func newMasker(values []string) *masker {
	unique := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if len(value) < 4 || unique[value] {
			continue
		}
		unique[value] = true
		out = append(out, value)
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return &masker{values: out}
}

// streamMasker masks a chunked stream without leaking a secret split
// across chunk boundaries: it holds back a tail of (longest secret - 1)
// bytes per stream until more input (or Flush) arrives.
type streamMasker struct {
	mu       sync.Mutex
	masker   *masker
	pending  map[string]string
	holdback int
}

func newStreamMasker(m *masker) *streamMasker {
	s := &streamMasker{masker: m, pending: map[string]string{}}
	if m != nil {
		for _, v := range m.values {
			if len(v)-1 > s.holdback {
				s.holdback = len(v) - 1
			}
		}
	}
	return s
}

func (s *streamMasker) Write(stream string, chunk []byte) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s == nil || s.masker == nil || len(s.masker.values) == 0 {
		return string(chunk)
	}
	buf := s.pending[stream] + string(chunk)
	// Emit the longest prefix that does not end with a proper prefix
	// of any secret: anything beyond that cut could still complete
	// into a secret with the next chunk, so it stays pending.
	cut := 0
	for end := len(buf); end > 0; end-- {
		if !s.endsWithSecretPrefix(buf[:end]) {
			cut = end
			break
		}
	}
	s.pending[stream] = buf[cut:]
	return s.masker.Mask(buf[:cut])
}

// endsWithSecretPrefix reports whether s ends with a non-empty proper
// prefix of a known secret value.
func (s *streamMasker) endsWithSecretPrefix(text string) bool {
	for _, secret := range s.masker.values {
		maxLen := len(secret) - 1
		if maxLen > len(text) {
			maxLen = len(text)
		}
		for l := 1; l <= maxLen; l++ {
			if text[len(text)-l:] == secret[:l] {
				return true
			}
		}
	}
	return false
}

func (s *streamMasker) Flush(stream string) string {
	if s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
	}
	if s == nil || s.masker == nil {
		return ""
	}
	pending := s.pending[stream]
	delete(s.pending, stream)
	return s.masker.Mask(pending)
}

// Mask replaces every known secret value with a fixed marker.
func (m *masker) Mask(text string) string {
	if m == nil || text == "" {
		return text
	}
	for _, value := range m.values {
		if strings.Contains(text, value) {
			text = strings.ReplaceAll(text, value, "***")
		}
	}
	return text
}
