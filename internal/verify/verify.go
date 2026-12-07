// Package verify runs controlled, deterministic verification checks against
// a project, its isolated workspace and the change set an attempt produced.
//
// A workflow or an automatic step suite selects a checker by name; it never
// names an executable. Only named commands declared in the configuration may
// spawn a process, with a separate argv, a confined working directory, a
// filtered environment, a bounded timeout and bounded output. Verification
// is evidence, not an opinion: a required failure blocks the transition and
// no human approval can promote it.
package verify

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/obelix-agency/obelix/internal/config"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/workspace"
)

// Status is the outcome of one checker.
type Status string

// Checker outcomes. skipped and blocked are distinct from passed and are
// never reported as success.
const (
	Passed  Status = "passed"
	Failed  Status = "failed"
	Skipped Status = "skipped"
	Blocked Status = "blocked"
	Errored Status = "error"
)

// Check selects one checker and its parameters. Required checks decide
// whether the step may advance.
type Check struct {
	ID          string         `json:"id,omitempty"`
	Type        string         `json:"type"`
	Description string         `json:"description,omitempty"`
	Required    bool           `json:"required"`
	Params      map[string]any `json:"params,omitempty"`
}

// Input is everything a checker may inspect. It never contains secret
// values: declared environment variables are resolved only by the command
// runner at execution time.
type Input struct {
	Project       *storage.Project
	Store         *storage.Store
	RunID         string
	TaskID        string
	AttemptID     string
	ChangeSetID   string
	Step          string
	ProjectRoot   string
	WorkspacePath string
	WorkspaceMode string
	ChangeSet     *workspace.ChangeSet
	Files         []storage.ChangedFile
	Cfg           *config.Config
	Clock         core.Clock
}

// Result is the outcome of one checker.
type Result struct {
	CheckID     string        `json:"check_id"`
	Type        string        `json:"type"`
	Description string        `json:"description"`
	Required    bool          `json:"required"`
	Status      Status        `json:"status"`
	Summary     string        `json:"summary"`
	Details     []string      `json:"details,omitempty"`
	Duration    time.Duration `json:"duration"`
	ExitCode    int           `json:"exit_code,omitempty"`
	Command     string        `json:"command,omitempty"`
	Output      string        `json:"output,omitempty"`
	Truncated   bool          `json:"truncated,omitempty"`
	Error       string        `json:"error,omitempty"`
}

// Report is the aggregate outcome of a verification campaign.
type Report struct {
	ID             string    `json:"id"`
	Status         Status    `json:"status"`
	RequiredFailed int       `json:"required_failed"`
	Results        []Result  `json:"results"`
	StartedAt      time.Time `json:"started_at"`
	FinishedAt     time.Time `json:"finished_at"`
}

// Passed reports whether every required check passed.
func (r *Report) Passed() bool { return r != nil && r.Status == Passed }

// Failures returns the required results that did not pass.
func (r *Report) Failures() []Result {
	if r == nil {
		return nil
	}
	var out []Result
	for _, res := range r.Results {
		if res.Required && res.Status != Passed {
			out = append(out, res)
		}
	}
	return out
}

// Checker is one controlled verification. Check must never panic; the
// engine still isolates it.
type Checker interface {
	Type() string
	Description() string
	Check(ctx context.Context, in Input, params map[string]any) Result
}

// Registry is the closed set of available checkers.
type Registry struct {
	checkers map[string]Checker
}

// NewRegistry builds an empty registry.
func NewRegistry() *Registry {
	return &Registry{checkers: map[string]Checker{}}
}

// Register adds one checker, refusing duplicates and empty types.
func (r *Registry) Register(c Checker) error {
	if c == nil || c.Type() == "" {
		return fmt.Errorf("verify: checker has no type")
	}
	if _, ok := r.checkers[c.Type()]; ok {
		return fmt.Errorf("verify: checker %q is already registered", c.Type())
	}
	r.checkers[c.Type()] = c
	return nil
}

// Get returns a checker by type.
func (r *Registry) Get(name string) (Checker, bool) {
	c, ok := r.checkers[name]
	return c, ok
}

// List returns the checkers in deterministic order.
func (r *Registry) List() []Checker {
	out := make([]Checker, 0, len(r.checkers))
	for _, c := range r.checkers {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Type() < out[j].Type() })
	return out
}

// Builtins returns the closed registry of built-in checkers.
func Builtins() *Registry {
	r := NewRegistry()
	for _, c := range []Checker{
		integrityChecker{},
		secretsChecker{},
		artifactsChecker{},
		filesChecker{},
		gitChecker{},
		commandChecker{},
		dependenciesChecker{},
		deliveryChecker{},
		priorChecksChecker{},
	} {
		if err := r.Register(c); err != nil {
			panic(err)
		}
	}
	return r
}

// Engine executes checks and persists the campaign when a store is wired.
type Engine struct {
	Registry    *Registry
	Store       *storage.Store
	Clock       core.Clock
	OutputLimit int64
}

// New builds a verification engine with the built-in checkers.
func New(store *storage.Store, clock core.Clock) *Engine {
	if clock == nil {
		clock = core.SystemClock()
	}
	return &Engine{Registry: Builtins(), Store: store, Clock: clock, OutputLimit: 256 << 10}
}

// Run executes the checks sequentially. A checker failure is recorded as a
// result; only an infrastructure failure to persist the campaign is a Go
// error.
func (e *Engine) Run(ctx context.Context, in Input, checks []Check) (*Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if in.Clock == nil {
		in.Clock = e.Clock
	}
	if in.ProjectRoot == "" && in.Project != nil {
		in.ProjectRoot = in.Project.RootPath
	}
	if in.Store == nil {
		in.Store = e.Store
	}
	started := e.Clock()
	report := &Report{ID: core.NewID("ver"), StartedAt: started, Results: make([]Result, 0, len(checks))}
	for _, check := range checks {
		result := e.runOne(ctx, in, check)
		report.Results = append(report.Results, result)
	}
	report.FinishedAt = e.Clock()
	report.Status = Passed
	for _, res := range report.Results {
		if !res.Required || res.Status == Passed {
			continue
		}
		report.RequiredFailed++
		if res.Status == Failed {
			report.Status = Failed
		} else if report.Status != Failed {
			report.Status = Blocked
		}
	}
	if err := e.persist(in, report); err != nil {
		return report, err
	}
	return report, nil
}

func (e *Engine) runOne(ctx context.Context, in Input, check Check) (res Result) {
	started := e.Clock()
	id := check.ID
	if id == "" {
		id = check.Type
	}
	res = Result{
		CheckID:     id,
		Type:        check.Type,
		Description: check.Description,
		Required:    check.Required,
	}
	checker, ok := e.Registry.Get(check.Type)
	if !ok {
		res.Status = Blocked
		res.Summary = fmt.Sprintf("unknown checker %q", check.Type)
		res.Duration = e.Clock().Sub(started)
		return res
	}
	if res.Description == "" {
		res.Description = checker.Description()
	}
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				res.Status = Errored
				res.Summary = "checker panicked"
				res.Error = fmt.Sprintf("%v", recovered)
			}
		}()
		out := checker.Check(ctx, in, check.Params)
		out.CheckID = id
		out.Type = check.Type
		if out.Description == "" {
			out.Description = res.Description
		}
		out.Required = check.Required
		res = out
	}()
	if res.Duration == 0 {
		res.Duration = e.Clock().Sub(started)
	}
	return res
}

func (e *Engine) persist(in Input, report *Report) error {
	if e.Store == nil || in.Project == nil {
		return nil
	}
	now := core.FormatTime(e.Clock())
	run := storage.VerificationRun{
		ID:             report.ID,
		ProjectID:      in.Project.ID,
		RunID:          in.RunID,
		TaskID:         in.TaskID,
		AttemptID:      in.AttemptID,
		Step:           in.Step,
		Status:         string(report.Status),
		RequiredFailed: report.RequiredFailed,
		Checks:         len(report.Results),
		ChangeSetID:    in.ChangeSetID,
		StartedAt:      core.FormatTime(report.StartedAt),
		FinishedAt:     core.FormatTime(report.FinishedAt),
		CreatedAt:      now,
	}
	results := make([]storage.CheckerResult, 0, len(report.Results))
	for i, res := range report.Results {
		details, _ := json.Marshal(res.Details)
		results = append(results, storage.CheckerResult{
			ID:             fmt.Sprintf("%s-%03d", report.ID, i),
			VerificationID: report.ID,
			CheckID:        res.CheckID,
			Type:           res.Type,
			Description:    res.Description,
			Required:       res.Required,
			Status:         string(res.Status),
			Summary:        res.Summary,
			Details:        string(details),
			DurationMS:     res.Duration.Milliseconds(),
			ExitCode:       res.ExitCode,
			Command:        res.Command,
			Output:         res.Output,
			Error:          res.Error,
			CreatedAt:      now,
		})
	}
	return e.Store.CreateVerificationRun(run, results)
}
