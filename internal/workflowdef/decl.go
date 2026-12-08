// Package workflowdef loads, validates, composes and resolves declarative
// workflow definitions written in YAML (apiVersion fbelix.dev/v1).
//
// Definitions are untrusted data: nothing in a definition can execute code,
// change ΦBelix security policies, bypass human approvals, or alter the
// rules of the orchestration engine. The engine consumes compiled
// workflow.Definition values and never needs to know where a definition
// came from.
package workflowdef

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/obelix-agency/obelix/internal/workflow"
)

// Resource limits guarding untrusted definition files.
const (
	// MaxFileSize caps a definition file size.
	MaxFileSize = 256 << 10 // 256 KiB
	// MaxSteps caps the steps of an assembled definition.
	MaxSteps = 32
	// MaxInputs caps the declared inputs.
	MaxInputs = 8
	// MaxDeps caps the dependsOn entries per step.
	MaxDeps = 8
	// MaxChecks caps the checks per step.
	MaxChecks = 8
	// MaxUpstream caps the upstream kinds per step.
	MaxUpstream = 8
	// MaxCompose caps the compose blocks per definition.
	MaxCompose = 8
	// MaxComposeDepth bounds recursive composition resolution.
	MaxComposeDepth = 4
	// MaxScopeLength caps one scope path prefix.
	MaxScopeLength = 200
	// MaxCapabilities caps the required adapter capabilities per step.
	MaxCapabilities = 8
)

// Accepted declaration values.
const (
	// APIVersion is the supported schema version.
	APIVersion = "fbelix.dev/v1"
	// KindWorkflow is the only accepted declaration kind.
	KindWorkflow = "Workflow"
	// FormatMarkdown is the only accepted deliverable format in v0.5.
	FormatMarkdown = "markdown"
	// CheckMarkdownSections verifies the deliverable has required markdown sections.
	CheckMarkdownSections = "markdown_sections"
	// CheckArtifactExists verifies the expected deliverable exists.
	CheckArtifactExists = "artifact_exists"
	// InputGoal is the only input v0.5 binds (the --goal command flag).
	InputGoal = "goal"
)

var (
	idPattern        = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,62}$`)
	semverPattern    = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	namespacePattern = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
)

// Reserved step ids: they collide with states the FSM machinery uses
// internally (terminal state, suspend/resume history markers).
var reservedStepIDs = map[string]bool{
	"completed": true,
	"suspended": true,
}

// Decl is the parsed declaration file.
type Decl struct {
	APIVersion string   `yaml:"apiVersion" json:"apiVersion"`
	Kind       string   `yaml:"kind"       json:"kind"`
	Metadata   Metadata `yaml:"metadata"   json:"metadata"`
	Spec       Spec     `yaml:"spec"       json:"spec"`
	// Source records where the declaration came from (set by the loader,
	// never read from YAML): builtin | user | project | <file path>.
	// It is never serialized: absolute paths are local information.
	Source string `yaml:"-" json:"-"`
	// Path is the file the declaration was loaded from ("" for built-ins).
	Path string `yaml:"-" json:"-"`
}

// Metadata identifies and versions a workflow definition.
type Metadata struct {
	ID          string `yaml:"id"          json:"id"`
	Name        string `yaml:"name"        json:"name"`
	Version     string `yaml:"version"     json:"version"`
	Description string `yaml:"description" json:"description,omitempty"`
	Author      string `yaml:"author"      json:"author,omitempty"`
}

// Input declares a mission parameter. v0.5 binds only InputGoal (the
// --goal command flag).
type Input struct {
	Name     string `yaml:"name"     json:"name"`
	Type     string `yaml:"type"     json:"type"`
	Required bool   `yaml:"required" json:"required"`
}

// Skill optionally names a gstack skill for the step.
type Skill struct {
	Name     string `yaml:"name"     json:"name"`
	Required *bool  `yaml:"required" json:"required,omitempty"`
}

// Deliverable is the artifact a step must produce.
type Deliverable struct {
	Kind   string `yaml:"kind"   json:"kind"`
	Format string `yaml:"format" json:"format,omitempty"`
}

// Approval is the human gate of a step. Category optionally names a
// protected category explicitly; the engine also derives categories from
// the step id, so the field is an additional signal, never an escape hatch.
type Approval struct {
	Required bool   `yaml:"required" json:"required"`
	Category string `yaml:"category,omitempty" json:"category,omitempty"`
}

// CheckDecl is one deterministic verification. Criterion must textually
// match an exitCriteria entry; Required lists markdown section headers the
// deliverable must contain (matched as line-start headings, so echoing the
// mission's criteria enumeration cannot pass).
type CheckDecl struct {
	Type      string   `yaml:"type"      json:"type"`
	Criterion string   `yaml:"criterion" json:"criterion"`
	Required  []string `yaml:"required"  json:"required,omitempty"`
}

// ComposeBlock references another workflow to assemble into this one.
// Namespace optionally prefixes every step id of the block, so two blocks
// that each declare the same step id can be composed side by side.
type ComposeBlock struct {
	Workflow  string `yaml:"workflow"  json:"workflow"`
	Version   string `yaml:"version"   json:"version,omitempty"`
	Source    string `yaml:"source"    json:"source,omitempty"`
	Namespace string `yaml:"namespace" json:"namespace,omitempty"`
}

// Spec is the body of a declaration.
type Spec struct {
	Inputs  []Input        `yaml:"inputs"  json:"inputs,omitempty"`
	Steps   []Step         `yaml:"steps"   json:"steps,omitempty"`
	Compose []ComposeBlock `yaml:"compose" json:"compose,omitempty"`
}

// Step is one declarative workflow step. Context values are plain text
// supplied to the agent as untrusted reference data; they are never executed.
type Step struct {
	ID           string      `yaml:"id"           json:"id"`
	Name         string      `yaml:"name"         json:"name"`
	Description  string      `yaml:"description"  json:"description,omitempty"`
	Department   string      `yaml:"department"   json:"department"`
	Skill        *Skill      `yaml:"skill"        json:"skill,omitempty"`
	Deliverable  Deliverable `yaml:"deliverable"  json:"deliverable"`
	Approval     Approval    `yaml:"approval"     json:"approval"`
	DependsOn    []string    `yaml:"dependsOn"    json:"depends_on,omitempty"`
	Upstream     []string    `yaml:"upstream"     json:"upstream,omitempty"`
	ExitCriteria []string    `yaml:"exitCriteria" json:"exit_criteria"`
	Checks       []CheckDecl `yaml:"checks"       json:"checks,omitempty"`
	Context      []string    `yaml:"context"      json:"context,omitempty"`
	// Operation selects an engine-executed lifecycle operation. An unknown
	// operation is refused: a workflow cannot invent engine behavior.
	Operation string `yaml:"operation" json:"operation,omitempty"`
	// Scope lists path prefixes a Development change set may touch.
	Scope []string `yaml:"scope" json:"scope,omitempty"`
	// RequiredCapabilities lists adapter features the routed agent must
	// expose (for example "streaming" or "progress").
	RequiredCapabilities []string `yaml:"requiredCapabilities" json:"required_capabilities,omitempty"`
}

// Resolver resolves a referenced workflow ID and optional pinned version.
type Resolver func(id, version, source string) (*workflow.Definition, error)

// RequiresGoal reports whether the declaration binds a required goal
// input; the engine turns it into a --goal requirement on run start.
func (d *Decl) RequiresGoal() bool {
	for _, in := range d.Spec.Inputs {
		if in.Name == InputGoal && in.Required {
			return true
		}
	}
	return false
}

// Summary renders a short human description for listings.
// ValidOperations lists the engine-executed lifecycle operations a
// declaration may select.
func ValidOperations() []string {
	return []string{
		workflow.OperationDevelopment,
		workflow.OperationQualityAssurance,
		workflow.OperationSecurityReview,
		workflow.OperationDelivery,
		workflow.OperationRetrospective,
	}
}

func knownOperation(name string) bool {
	for _, op := range ValidOperations() {
		if op == name {
			return true
		}
	}
	return false
}

func (d *Decl) Summary() string {
	if d.Metadata.Description != "" {
		return d.Metadata.Description
	}
	return d.Metadata.Name
}

// Compile maps a validated declaration onto the executable
// workflow.Definition consumed by the orchestration engine. resolve is used
// to expand compose references when the declaration composes other
// workflows.
func Compile(d *Decl, resolve Resolver) (*workflow.Definition, error) {
	if err := Validate(d); err != nil {
		return nil, err
	}
	steps := make([]workflow.Step, 0, len(d.Spec.Steps))
	for _, s := range d.Spec.Steps {
		steps = append(steps, compileStep(s))
	}
	def := &workflow.Definition{
		ID:           d.Metadata.ID,
		Name:         displayName(d),
		Version:      d.Metadata.Version,
		Source:       d.Source,
		Description:  d.Metadata.Description,
		Steps:        steps,
		RequiresGoal: d.RequiresGoal(),
	}
	if err := ValidateAssembled(def, d.Metadata.ID); err != nil {
		return nil, err
	}
	return def, nil
}

// CompileDeclaration validates a parsed declaration and compiles it to the
// executable definition, refusing any declaration whose upstream references
// are not produced by an earlier step. For composed declarations it uses the
// given resolver to expand every block, then checks the fully assembled
// workflow. It lets a caller validate a definition file with exactly the
// same rules the engine applies at run start.
func CompileDeclaration(d *Decl, resolve Resolver) (*workflow.Definition, error) {
	if err := Validate(d); err != nil {
		return nil, err
	}
	var (
		def *workflow.Definition
		err error
	)
	if len(d.Spec.Compose) > 0 {
		def, err = CompileComposed(d, resolve)
	} else {
		def, err = Compile(d, resolve)
	}
	if err != nil {
		return nil, err
	}
	if err := CheckUpstreamProducers(def); err != nil {
		return nil, err
	}
	return def, nil
}

// CompileComposed assembles a composed declaration: every compose block is
// resolved recursively (depth- and cycle-guarded through the resolver) and
// the resulting step lists are concatenated in declaration order. The
// assembled definition is re-validated before being returned.
func CompileComposed(d *Decl, resolve Resolver) (*workflow.Definition, error) {
	if len(d.Spec.Compose) == 0 {
		return Compile(d, resolve)
	}
	if err := Validate(d); err != nil {
		return nil, err
	}
	steps := make([]workflow.Step, 0, len(d.Spec.Compose)*4)
	prev := make([]workflow.State, 0, len(d.Spec.Compose)*4)
	requiresGoal := d.RequiresGoal()
	untrusted := false
	for _, block := range d.Spec.Compose {
		sub, err := resolve(block.Workflow, block.Version, block.Source)
		if err != nil {
			return nil, fmt.Errorf("compose %q: %w", block.Workflow, err)
		}
		// A composed workflow inherits its requirements: a wrapper without
		// inputs cannot silently drop the --goal requirement of a block.
		requiresGoal = requiresGoal || sub.RequiresGoal
		if sub.Untrusted || (sub.Source != "" && sub.Source != SourceBuiltin) {
			untrusted = true
		}
		subSteps := sub.Steps
		if block.Namespace != "" {
			subSteps = namespaceSteps(sub.Steps, block.Namespace)
		}
		for i, s := range subSteps {
			if containsState(prev, s.State) {
				if block.Namespace == "" {
					return nil, fmt.Errorf("compose %q: duplicate step id %q across composed workflows — set a namespace on one of the blocks to compose them side by side", d.Metadata.ID, s.State)
				}
				return nil, fmt.Errorf("compose %q: duplicate step id %q across composed workflows (namespace %q)", d.Metadata.ID, s.State, block.Namespace)
			}
			if i == 0 && len(steps) > 0 {
				// Composition preserves order by linking adjacent blocks.
				s.DependsOn = append(s.DependsOn, string(steps[len(steps)-1].State))
			}
			steps = append(steps, s)
			prev = append(prev, s.State)
		}
	}
	def := &workflow.Definition{
		ID:           d.Metadata.ID,
		Name:         displayName(d),
		Version:      d.Metadata.Version,
		Source:       d.Source,
		Description:  d.Metadata.Description,
		Steps:        steps,
		RequiresGoal: requiresGoal,
		Untrusted:    untrusted,
	}
	if err := ValidateAssembled(def, d.Metadata.ID); err != nil {
		return nil, err
	}
	return def, nil
}

// ValidateAssembled re-checks an assembled definition: unique non-empty
// step ids and dependencies pointing at earlier steps.
func ValidateAssembled(def *workflow.Definition, id string) error {
	seen := map[workflow.State]bool{}
	var errs []error
	if len(def.Steps) == 0 {
		errs = append(errs, fmt.Errorf("workflow %q has no steps", id))
	}
	if len(def.Steps) > MaxSteps {
		errs = append(errs, fmt.Errorf("workflow %q has %d steps, max %d", id, len(def.Steps), MaxSteps))
	}
	for _, s := range def.Steps {
		if s.State == "" {
			errs = append(errs, fmt.Errorf("workflow %q: empty step id", id))
			continue
		}
		if !idPattern.MatchString(string(s.State)) {
			errs = append(errs, fmt.Errorf("workflow %q: step id %q is not a valid id (must match %s)", id, s.State, idPattern))
		}
		if seen[s.State] {
			errs = append(errs, fmt.Errorf("workflow %q: duplicate step id %q", id, s.State))
		}
		seen[s.State] = true
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	for i, s := range def.Steps {
		for _, dep := range s.DependsOn {
			foundEarlier := false
			for j := 0; j < i; j++ {
				if string(def.Steps[j].State) == dep {
					foundEarlier = true
					break
				}
			}
			if !foundEarlier {
				errs = append(errs, fmt.Errorf("workflow %q: step %q depends on unknown or later step %q", id, s.State, dep))
			}
		}
	}
	return errors.Join(errs...)
}

// CheckUpstreamProducers verifies that every upstream reference of an
// assembled definition is produced by an earlier step of the same
// definition. It is only meaningful on the fully assembled workflow: a
// composed block may legitimately consume a deliverable produced by an
// earlier block.
func CheckUpstreamProducers(def *workflow.Definition) error {
	var errs []error
	produced := map[string]bool{}
	for _, s := range def.Steps {
		for _, kind := range s.Upstream {
			if !produced[kind] {
				errs = append(errs, fmt.Errorf("workflow %q: step %q references upstream artifact %q with no earlier producer", def.Name, s.State, kind))
			}
		}
		if s.Deliverable != "" {
			produced[s.Deliverable] = true
		}
	}
	return errors.Join(errs...)
}

// displayName picks the human label of a compiled definition.
func displayName(d *Decl) string {
	if d.Metadata.Name != "" {
		return d.Metadata.Name
	}
	return d.Metadata.ID
}

// compileStep maps one declared step onto the engine's step model.
func compileStep(s Step) workflow.Step {
	checks := make([]workflow.Check, 0, len(s.Checks))
	for _, c := range s.Checks {
		contains := make([]string, 0, len(c.Required))
		if c.Type == CheckMarkdownSections {
			for _, section := range c.Required {
				contains = append(contains, markdownHeader(section))
			}
		}
		checks = append(checks, workflow.Check{
			Criterion: c.Criterion,
			Kind:      workflow.CheckArtifactExists,
			Artifact:  s.Deliverable.Kind,
			Contains:  contains,
		})
	}
	skillName := ""
	if s.Skill != nil {
		skillName = s.Skill.Name
	}
	return workflow.Step{
		State:                workflow.State(s.ID),
		Name:                 s.Name,
		Description:          s.Description,
		Department:           s.Department,
		Skill:                skillName,
		SkillOptional:        s.Skill != nil && !skillRequired(s.Skill),
		Deliverable:          s.Deliverable.Kind,
		RequireApproval:      s.Approval.Required,
		ApprovalCategory:     s.Approval.Category,
		DependsOn:            append([]string(nil), s.DependsOn...),
		ExitCriteria:         append([]string(nil), s.ExitCriteria...),
		Checks:               checks,
		Upstream:             append([]string(nil), s.Upstream...),
		Context:              append([]string(nil), s.Context...),
		Operation:            s.Operation,
		Scope:                append([]string(nil), s.Scope...),
		RequiredCapabilities: append([]string(nil), s.RequiredCapabilities...),
	}
}

// markdownHeader normalizes a required section into a "## " heading.
func markdownHeader(section string) string {
	section = strings.TrimSpace(section)
	return "## " + strings.TrimLeft(section, "#")
}

// namespaceSteps returns a copy of steps whose ids are prefixed by
// "<namespace>-". Intra-block DependsOn references are rewritten to the
// namespaced ids, so a block keeps its internal ordering. Upstream references
// are artifact kinds, not step ids, and are left untouched.
func namespaceSteps(steps []workflow.Step, namespace string) []workflow.Step {
	ids := make(map[string]string, len(steps))
	for _, s := range steps {
		ids[string(s.State)] = namespace + "-" + string(s.State)
	}
	out := make([]workflow.Step, 0, len(steps))
	for _, s := range steps {
		cp := s
		cp.State = workflow.State(ids[string(s.State)])
		if len(s.DependsOn) > 0 {
			deps := make([]string, 0, len(s.DependsOn))
			for _, dep := range s.DependsOn {
				if renamed, ok := ids[dep]; ok {
					deps = append(deps, renamed)
				} else {
					deps = append(deps, dep)
				}
			}
			cp.DependsOn = deps
		}
		out = append(out, cp)
	}
	return out
}

// containsState reports whether the slice contains the state.
func containsState(states []workflow.State, s workflow.State) bool {
	for _, cur := range states {
		if cur == s {
			return true
		}
	}
	return false
}
