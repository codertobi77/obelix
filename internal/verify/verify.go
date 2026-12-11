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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	Passed        Status = "passed"
	Failed        Status = "failed"
	Skipped       Status = "skipped"
	Blocked       Status = "blocked"
	Errored       Status = "error"
	NotApplicable Status = "not_applicable"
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
	Project              *storage.Project
	Store                *storage.Store
	RunID                string
	TaskID               string
	AttemptID            string
	ChangeSetID          string
	ChangeSetHash        string
	DevelopmentAttemptID string
	Phase                string
	Step                 string
	ProjectRoot          string
	WorkspacePath        string
	WorkspaceMode        string
	ChangeSet            *workspace.ChangeSet
	Files                []storage.ChangedFile
	Cfg                  *config.Config
	Clock                core.Clock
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

// AddResult appends one result and recomputes the aggregate outcome.
func (r *Report) AddResult(res Result) {
	r.Results = append(r.Results, res)
	r.RequiredFailed = 0
	r.Status = Passed
	for _, x := range r.Results {
		if !x.Required || x.Status == Passed {
			continue
		}
		r.RequiredFailed++
		if x.Status == Failed {
			r.Status = Failed
		} else if r.Status != Failed {
			r.Status = Blocked
		}
	}
}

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

// Run executes the checks sequentially and persists the campaign. A
// checker failure is recorded as a result; only an infrastructure
// failure to persist the campaign is a Go error. Persistence is part of
// the contract: when the engine has no store or the input has no
// project, Run returns the executed report together with
// ErrPersistenceNotConfigured — the report was run but NOT recorded, and
// callers must not present it as persisted evidence. Callers that only
// want an ephemeral report use Execute (which never persists) and say so.
func (e *Engine) Run(ctx context.Context, in Input, checks []Check) (*Report, error) {
	report, err := e.Execute(ctx, in, checks)
	if err != nil || report == nil {
		return report, err
	}
	if err := e.Persist(in, report); err != nil {
		return report, err
	}
	return report, nil
}

// Execute runs the checks without persisting them. Callers that must
// validate additional invariants (such as workspace immutability) before
// a campaign may be recorded as passed use Execute and Persist directly.
func (e *Engine) Execute(ctx context.Context, in Input, checks []Check) (*Report, error) {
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
	return report, nil
}

// Persist records a previously executed campaign. It is a required
// operation, not a best-effort one: a missing store, a missing project
// or a nil report is an explicit ErrPersistenceNotConfigured error, so
// no caller can mistake an unrecorded report for persisted evidence.
func (e *Engine) Persist(in Input, report *Report) error {
	return e.persist(in, report)
}

// ErrPersistenceNotConfigured reports that a campaign could not be
// persisted because the persistence contract was not satisfied (no
// store, no project, or no report). It is returned, never swallowed:
// critical paths (verification suites, the manual verify command) fail
// closed on it instead of proceeding without evidence.
var ErrPersistenceNotConfigured = errors.New("verification persistence is not configured: store and project are required")

// FingerprintChangeSet computes a stable fingerprint of a persisted
// change set from its identity, patch/after hashes and per-file rows.
// Delivery compares this fingerprint against the one recorded by the
// QA and Security campaigns, so evidence for any other change set (or
// for the same ID with different content) cannot be reused.
func FingerprintChangeSet(cs *storage.ChangeSet, files []storage.ChangedFile) string {
	h := sha256.New()
	if cs != nil {
		fmt.Fprintf(h, "id=%s\x00attempt=%s\x00patch=%s\x00after=%s\x00", cs.ID, cs.AttemptID, cs.PatchSHA256, cs.AfterHash)
	}
	sorted := append([]storage.ChangedFile(nil), files...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Path != sorted[j].Path {
			return sorted[i].Path < sorted[j].Path
		}
		return sorted[i].PreviousPath < sorted[j].PreviousPath
	})
	for _, f := range sorted {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%d\x00%s\x00%s\n", f.Path, f.PreviousPath, f.Status, f.SHA256, f.Size, f.Mode, f.PreviousSHA256)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ChangeSetFromStored rebuilds the full workspace change set (files,
// findings and patch) from its persisted rows. Checkers such as
// delivery must receive this complete view, never a stripped shell.
// The baseline inventory hash is not a column of change_sets: it is the
// workspace snapshot's inventory hash, passed in by callers that loaded
// the snapshot (see ChangeSetFromStoredWithBaseline).
func ChangeSetFromStored(cs *storage.ChangeSet, files []storage.ChangedFile, mode string) *workspace.ChangeSet {
	return ChangeSetFromStoredWithBaseline(cs, files, mode, "")
}

// ChangeSetFromStoredWithBaseline is ChangeSetFromStored with the
// baseline inventory hash hydrated from the workspace snapshot row.
// BaselineHash is the Snapshot.Hash() of the tree before the agent ran
// (path/sha256/size/mode per file plus directory entries); it is created
// at workspace Prepare, persisted as workspace_snapshots.inventory_hash,
// and re-attached here so rebuilt change sets are indistinguishable from
// freshly captured ones. An empty value means the caller did not load
// the snapshot; export paths always load it.
func ChangeSetFromStoredWithBaseline(cs *storage.ChangeSet, files []storage.ChangedFile, mode, baselineHash string) *workspace.ChangeSet {
	if cs == nil {
		return nil
	}
	out := &workspace.ChangeSet{
		WorkspaceID: cs.WorkspaceID, Mode: mode, Patch: cs.Patch, PatchSHA256: cs.PatchSHA256,
		PatchTruncated: cs.PatchTruncated, BaselineHash: baselineHash, AfterHash: cs.AfterHash,
	}
	for _, f := range files {
		change := workspace.Change{
			Path: f.Path, PreviousPath: f.PreviousPath, Status: f.Status, Binary: f.Binary,
			Mode: f.Mode, Size: f.Size, SHA256: f.SHA256, PreviousSHA256: f.PreviousSHA256,
			Patch: f.Patch, Note: f.Note,
		}
		switch f.Status {
		case storage.ChangeCreated:
			out.Added = append(out.Added, change)
		case storage.ChangeModified:
			out.Modified = append(out.Modified, change)
		case storage.ChangeDeleted:
			out.Deleted = append(out.Deleted, change)
		case storage.ChangeRenamed:
			out.Renamed = append(out.Renamed, change)
		default:
			out.Modified = append(out.Modified, change)
		}
	}
	if cs.Findings != "" {
		var findings []workspace.Finding
		if err := json.Unmarshal([]byte(cs.Findings), &findings); err != nil {
			// The persisted findings are part of the evidence. Dropping
			// them would let a corrupted row masquerade as a clean change
			// set, so the corruption itself becomes a blocking finding.
			out.Findings = append(out.Findings, workspace.Finding{
				Kind: "corrupted-findings", Severity: workspace.SeverityBlocking,
				Message: "persisted findings are not valid JSON: " + err.Error(),
			})
		} else {
			// Fail closed on severities this build does not understand
			// (empty, mis-cased, unknown, or from a future version):
			// normalize them to blocking instead of letting them be
			// read as benign downstream.
			for i := range findings {
				if !workspace.ValidSeverity(findings[i].Severity) {
					findings[i].Message = fmt.Sprintf("invalid severity %q: %s", findings[i].Severity, findings[i].Message)
					findings[i].Severity = workspace.SeverityBlocking
				}
			}
			out.Findings = findings
		}
	}
	return out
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
	if e.Store == nil || in.Project == nil || report == nil {
		return ErrPersistenceNotConfigured
	}
	now := core.FormatTime(e.Clock())
	run := storage.VerificationRun{
		ID:                   report.ID,
		ProjectID:            in.Project.ID,
		RunID:                in.RunID,
		TaskID:               in.TaskID,
		AttemptID:            in.AttemptID,
		Step:                 in.Step,
		Status:               string(report.Status),
		RequiredFailed:       report.RequiredFailed,
		Checks:               len(report.Results),
		ChangeSetID:          in.ChangeSetID,
		ChangeSetHash:        in.ChangeSetHash,
		DevelopmentAttemptID: in.DevelopmentAttemptID,
		Phase:                in.Phase,
		StartedAt:            core.FormatTime(report.StartedAt),
		FinishedAt:           core.FormatTime(report.FinishedAt),
		CreatedAt:            now,
	}
	results := make([]storage.CheckerResult, 0, len(report.Results))
	for i, res := range report.Results {
		details, err := json.Marshal(res.Details)
		if err != nil {
			return fmt.Errorf("encode checker %q details: %w", res.CheckID, err)
		}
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
