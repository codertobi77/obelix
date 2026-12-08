package workflowdef

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/department"
)

const (
	MaxDescriptionLength = 2048
	MaxContextItems      = 8
	MaxContextLength     = 2048
	// MaxNameLength bounds a workflow or step display name. Definition
	// text is injected into the agent mission: every field the mission can
	// render is bounded before a run exists.
	MaxNameLength = 128
	// MaxCriterionLength bounds one exit criterion (persisted as evidence,
	// rendered in the mission and in every approval view).
	MaxCriterionLength = 512
	// MaxSkillNameLength bounds a gstack skill reference.
	MaxSkillNameLength = 128
	// MaxMetadataLength bounds free metadata fields (author, description).
	MaxMetadataLength = 256
	// MaxInputNameLength bounds a declared input name.
	MaxInputNameLength = 64
	// MaxSectionLength bounds one required Markdown section.
	MaxSectionLength = 256
	// MaxSemverDigits bounds one X.Y.Z component so comparisons never
	// depend on integer width.
	MaxSemverDigits = 9
)

// Validate checks a parsed declaration against the schema and its
// semantic rules. It reports every violation at once. The declaration is
// an untrusted file: these checks are what makes a definition safe to
// execute (structure only — quality remains a human judgment).
func Validate(d *Decl) error {
	var errs []error
	acc := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}

	// Envelope.
	if d.APIVersion != APIVersion {
		acc("apiVersion must be %q (got %q)", APIVersion, d.APIVersion)
	}
	if d.Kind != KindWorkflow {
		acc("kind must be %q (got %q)", KindWorkflow, d.Kind)
	}
	if !idPattern.MatchString(d.Metadata.ID) {
		acc("metadata.id must match %s (got %q)", idPattern, d.Metadata.ID)
	}
	if strings.TrimSpace(d.Metadata.Name) == "" {
		acc("metadata.name must not be empty")
	} else if len(d.Metadata.Name) > MaxNameLength {
		acc("metadata.name exceeds %d bytes", MaxNameLength)
	}
	if len(d.Metadata.Description) > MaxDescriptionLength {
		acc("metadata.description exceeds %d bytes", MaxDescriptionLength)
	}
	if len(d.Metadata.Author) > MaxMetadataLength {
		acc("metadata.author exceeds %d bytes", MaxMetadataLength)
	}
	if !validSemver(d.Metadata.Version) {
		acc("metadata.version must be a semver X.Y.Z with at most %d digits per component (got %q)", MaxSemverDigits, d.Metadata.Version)
	}

	// Exactly one body kind.
	hasSteps := len(d.Spec.Steps) > 0
	hasCompose := len(d.Spec.Compose) > 0
	switch {
	case hasSteps && hasCompose:
		acc("spec must define either steps or compose, not both")
	case !hasSteps && !hasCompose:
		acc("spec must define steps or compose")
	}

	// Inputs: v0.5 binds only the goal input.
	if len(d.Spec.Inputs) > MaxInputs {
		acc("spec.inputs has %d entries, max %d", len(d.Spec.Inputs), MaxInputs)
	}
	inputSeen := map[string]bool{}
	for _, in := range d.Spec.Inputs {
		if in.Name == "" {
			acc("spec.inputs: name must not be empty")
			continue
		}
		if len(in.Name) > MaxInputNameLength {
			acc("spec.inputs %q: name exceeds %d bytes", in.Name, MaxInputNameLength)
		}
		if inputSeen[in.Name] {
			acc("spec.inputs %q: duplicate input", in.Name)
		}
		inputSeen[in.Name] = true
		if in.Type != "string" {
			acc("spec.inputs %q: type must be %q (got %q)", in.Name, "string", in.Type)
		}
		if in.Name != InputGoal && in.Required {
			acc("spec.inputs %q: v0.5 binds only the %q input; a required custom input cannot be satisfied", in.Name, InputGoal)
		}
	}

	// Composition blocks.
	if len(d.Spec.Compose) > MaxCompose {
		acc("spec.compose has %d blocks, max %d", len(d.Spec.Compose), MaxCompose)
	}
	for _, block := range d.Spec.Compose {
		if block.Workflow == "" {
			acc("spec.compose: workflow must not be empty")
		} else if !idPattern.MatchString(block.Workflow) {
			acc("spec.compose: workflow must match %s (got %q)", idPattern, block.Workflow)
		}
		if block.Version != "" && !validSemver(block.Version) {
			acc("spec.compose %q: version must be a semver X.Y.Z with at most %d digits per component (got %q)", block.Workflow, MaxSemverDigits, block.Version)
		}
		if block.Source != "" && block.Source != SourceBuiltin && block.Source != SourceUser && block.Source != SourceProject {
			acc("spec.compose %q: source must be builtin, user or project (got %q)", block.Workflow, block.Source)
		}
		if block.Namespace != "" && !namespacePattern.MatchString(block.Namespace) {
			acc("spec.compose %q: namespace must match %s (got %q)", block.Workflow, namespacePattern, block.Namespace)
		}
		if len(block.Namespace) > MaxNameLength {
			acc("spec.compose %q: namespace exceeds %d bytes", block.Workflow, MaxNameLength)
		}
	}

	// Steps.
	if len(d.Spec.Steps) > MaxSteps {
		acc("spec.steps has %d steps, max %d", len(d.Spec.Steps), MaxSteps)
	}
	seen := map[string]bool{}
	for _, s := range d.Spec.Steps {
		at := fmt.Sprintf("step %q", s.ID)
		if s.ID == "" {
			acc("%s: id must not be empty", at)
			at = "step (no id)"
		} else {
			if !idPattern.MatchString(s.ID) {
				acc("%s: id must match %s", at, idPattern)
			}
			if reservedStepIDs[s.ID] {
				acc("%s: id %q is reserved by the workflow engine (completed/suspended)", at, s.ID)
			}
			if seen[s.ID] {
				acc("%s: duplicate step id", at)
			}
		}
		seen[s.ID] = true

		if strings.TrimSpace(s.Name) == "" {
			acc("%s: name must not be empty", at)
		} else if len(s.Name) > MaxNameLength {
			acc("%s: name exceeds %d bytes", at, MaxNameLength)
		}
		if len(s.Description) > MaxDescriptionLength {
			acc("%s: description exceeds %d bytes", at, MaxDescriptionLength)
		}
		if len(s.Context) > MaxContextItems {
			acc("%s: context has %d entries, max %d", at, len(s.Context), MaxContextItems)
		}
		for _, context := range s.Context {
			if strings.TrimSpace(context) == "" || len(context) > MaxContextLength {
				acc("%s: context entries must be non-blank and at most %d bytes", at, MaxContextLength)
			}
		}
		if !knownDepartment(s.Department) {
			acc("%s: department %q is unknown (valid departments: %s)", at, s.Department, strings.Join(ValidDepartments(), ", "))
		}

		// Deliverable.
		if s.Deliverable.Kind == "" {
			acc("%s: deliverable.kind must not be empty", at)
		} else if !plainName(s.Deliverable.Kind) {
			acc("%s: deliverable.kind must be a plain lowercase name (got %q)", at, s.Deliverable.Kind)
		}
		if s.Deliverable.Format != FormatMarkdown {
			acc("%s: deliverable.format must be %q (got %q)", at, FormatMarkdown, s.Deliverable.Format)
		}

		// Skill.
		if s.Skill != nil && strings.TrimSpace(s.Skill.Name) == "" {
			acc("%s: skill.name must not be empty when a skill is declared", at)
		}
		if s.Skill != nil && len(s.Skill.Name) > MaxSkillNameLength {
			acc("%s: skill.name exceeds %d bytes", at, MaxSkillNameLength)
		}
		if s.Skill != nil && strings.TrimSpace(s.Skill.Name) == "" && skillRequired(s.Skill) {
			acc("%s: a required skill must name a gstack skill", at)
		}

		// Approval: an explicit protected category must be canonical.
		// The engine also derives categories from the step id, so this
		// field can only add a gate, never remove one.
		if s.Approval.Category != "" && !core.IsApprovalCategory(s.Approval.Category) {
			acc("%s: approval.category must be one of %s (got %q)", at, strings.Join(core.ApprovalCategories, ", "), s.Approval.Category)
		}

		// Exit criteria + checks.
		if len(s.ExitCriteria) == 0 {
			acc("%s: exitCriteria must list at least one criterion", at)
		}
		if len(s.ExitCriteria) > MaxChecks {
			acc("%s: exitCriteria has %d entries, max %d", at, len(s.ExitCriteria), MaxChecks)
		}
		criteria := map[string]bool{}
		for _, c := range s.ExitCriteria {
			if strings.TrimSpace(c) == "" {
				acc("%s: exit criteria must not be blank", at)
				continue
			}
			if len(c) > MaxCriterionLength {
				acc("%s: exit criterion exceeds %d bytes", at, MaxCriterionLength)
			}
			if criteria[c] {
				acc("%s: duplicate exit criterion %q", at, c)
			}
			criteria[c] = true
		}
		if len(s.Checks) > MaxChecks {
			acc("%s: checks has %d entries, max %d", at, len(s.Checks), MaxChecks)
		}
		checked := map[string]bool{}
		if s.Deliverable.Kind == "" && len(s.Checks) > 0 {
			acc("%s: checks require a deliverable.kind", at)
		}
		for _, c := range s.Checks {
			if c.Type != CheckMarkdownSections && c.Type != CheckArtifactExists {
				acc("%s: checks.type must be %q or %q (got %q)", at, CheckArtifactExists, CheckMarkdownSections, c.Type)
				continue
			}
			if c.Criterion == "" || !criteria[c.Criterion] {
				acc("%s: checks.criterion %q must match an exit criterion of the step", at, c.Criterion)
			} else if checked[c.Criterion] {
				acc("%s: criterion %q already has a check", at, c.Criterion)
			}
			checked[c.Criterion] = true
			if c.Type == CheckMarkdownSections && len(c.Required) == 0 {
				acc("%s: a markdown_sections check must require at least one section", at)
				continue
			}
			if c.Type == CheckArtifactExists && len(c.Required) > 0 {
				acc("%s: artifact_exists does not accept required sections", at)
			}
			for _, section := range c.Required {
				if strings.TrimSpace(section) == "" {
					acc("%s: required sections must not be blank", at)
					continue
				}
				if len(section) > MaxSectionLength {
					acc("%s: required section exceeds %d bytes", at, MaxSectionLength)
				}
			}
		}

		// Upstream reference deliverables consumed by this step.
		if len(s.Upstream) > MaxUpstream {
			acc("%s: upstream has %d entries, max %d", at, len(s.Upstream), MaxUpstream)
		}
		upstreamSeen := map[string]bool{}
		for _, kind := range s.Upstream {
			if !plainName(kind) {
				acc("%s: upstream kinds must be plain lowercase names (got %q)", at, kind)
				continue
			}
			if upstreamSeen[kind] {
				acc("%s: upstream kind %q declared twice", at, kind)
			}
			upstreamSeen[kind] = true
		}

		// Operation: a closed set. A workflow can select an engine
		// operation but never invent one.
		if s.Operation != "" && !knownOperation(s.Operation) {
			acc("%s: operation %q is unknown (valid operations: %s)", at, s.Operation, strings.Join(ValidOperations(), ", "))
		}
		// Scope entries are relative path prefixes; they must not escape
		// the project and must not be absolute.
		for _, scope := range s.Scope {
			trimmed := strings.TrimSpace(scope)
			if trimmed == "" || len(trimmed) > MaxScopeLength {
				acc("%s: scope entries must be non-blank and at most %d bytes", at, MaxScopeLength)
				continue
			}
			clean := path.Clean(filepath.ToSlash(trimmed))
			if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
				acc("%s: scope %q must stay inside the project", at, scope)
			}
		}
		if len(s.RequiredCapabilities) > MaxCapabilities {
			acc("%s: requiredCapabilities has %d entries, max %d", at, len(s.RequiredCapabilities), MaxCapabilities)
		}
		for _, capability := range s.RequiredCapabilities {
			if !plainName(capability) {
				acc("%s: required capability %q must be a plain name", at, capability)
			}
		}

		// Dependencies: must reference steps declared earlier (sequential
		// execution); cycles are therefore impossible within one file.
		if len(s.DependsOn) > MaxDeps {
			acc("%s: dependsOn has %d entries, max %d", at, len(s.DependsOn), MaxDeps)
		}
		depSeen := map[string]bool{}
		for _, dep := range s.DependsOn {
			if dep == s.ID {
				acc("%s: dependsOn must not reference itself", at)
				continue
			}
			if !idPattern.MatchString(dep) {
				acc("%s: dependsOn %q is not a valid step id", at, dep)
				continue
			}
			if !seen[dep] {
				acc("%s: dependsOn references unknown or later step %q", at, dep)
				continue
			}
			if depSeen[dep] {
				acc("%s: dependsOn %q declared twice", at, dep)
			}
			depSeen[dep] = true
		}
		for _, u := range s.Upstream {
			if u == s.Deliverable.Kind {
				acc("%s: upstream must not reference its own deliverable %q", at, u)
			}
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("workflow %q invalid: %w", humanID(d.Metadata.ID), errors.Join(errs...))
	}
	return nil
}

// validSemver reports whether s is a bounded X.Y.Z version. Each component
// is limited to MaxSemverDigits so ordering never relies on integer width.
func validSemver(s string) bool {
	if !semverPattern.MatchString(s) {
		return false
	}
	for _, part := range strings.Split(s, ".") {
		if len(part) > MaxSemverDigits {
			return false
		}
	}
	return true
}

// skillRequired reports whether a declared skill is mandatory. An omitted
// required field defaults to required: skills stay fail-fast unless the
// author explicitly opts out with `required: false`.
func skillRequired(s *Skill) bool {
	return s.Required == nil || *s.Required
}

// humanID renders the metadata id or "(unnamed workflow)" when invalid.
func humanID(id string) string {
	if strings.TrimSpace(id) == "" {
		return "(unnamed workflow)"
	}
	return id
}

// knownDepartment reports whether the department id exists in ΦBelix.
func knownDepartment(id string) bool {
	for _, d := range ValidDepartments() {
		if d == id {
			return true
		}
	}
	return false
}

// ValidDepartments lists the accepted department ids.
func ValidDepartments() []string {
	ids := []string{}
	for _, d := range department.All() {
		ids = append(ids, d.ID)
	}
	return ids
}

// plainName reports whether s is a plain lowercase identifier usable as an
// artifact kind.
func plainName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-':
		default:
			return false
		}
	}
	return true
}
