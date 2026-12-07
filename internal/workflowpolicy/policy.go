// Package workflowpolicy evaluates the effective human-approval gates of a
// workflow step. It is the single read-only source of truth shared by the
// orchestration engine and the inspection commands, so execution and display
// cannot drift into two approval policies.
package workflowpolicy

import (
	"strings"

	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/workflow"
)

// Phase identifies when a gate is enforced.
type Phase string

const (
	// PhasePreExecution gates the action before any task or agent exists.
	PhasePreExecution Phase = "pre_execution"
	// PhasePostExecution reviews the deliverable after the agent ran.
	PhasePostExecution Phase = "post_execution"
)

// Source identifies why a gate exists.
type Source string

const (
	// SourceDeclared is an explicit approval.required: true.
	SourceDeclared Source = "declared"
	// SourceUncheckedCriterion is an exit criterion without a deterministic
	// check: human review is its verification mechanism.
	SourceUncheckedCriterion Source = "unchecked_criterion"
	// SourceProtectedAction is a fixed engine policy category authorized
	// before execution.
	SourceProtectedAction Source = "protected_action"
	// SourceProtectedCategory is a category protected by
	// execution.require_approval_for and reviewed after execution.
	SourceProtectedCategory Source = "protected_category"
)

// Gate is one effective approval gate. Category and Categories name the
// protected categories the gate covers — Category is the first one and is
// kept for compact output, Categories lists them all when a single gate
// covers several. Criterion is set for a human-verified exit criterion.
type Gate struct {
	Phase      Phase    `json:"phase"`
	Source     Source   `json:"source"`
	Category   string   `json:"category,omitempty"`
	Categories []string `json:"categories,omitempty"`
	Criterion  string   `json:"criterion,omitempty"`
}

// StepGates is the effective approval policy of one step.
type StepGates struct {
	// DeclaredApproval is true when the definition itself asks for a gate.
	DeclaredApproval bool `json:"declared_approval"`
	// PreApproval is true when the engine authorizes a protected action
	// before the agent runs.
	PreApproval bool `json:"pre_approval"`
	// PostApproval is true when a human must review the deliverable.
	PostApproval bool `json:"post_approval"`
	// Categories are the protected categories the step claims, derived
	// from its id and explicit approval category.
	Categories []string `json:"categories,omitempty"`
	// PreCategories are the claimed categories a human authorizes before
	// the agent runs.
	PreCategories []string `json:"pre_categories,omitempty"`
	// PostCategories are the claimed categories that require a
	// post-execution review because execution.require_approval_for
	// protects them and no pre-execution authorization covers them.
	PostCategories []string `json:"post_categories,omitempty"`
	// Gates lists every effective gate with its timing and reason. Several
	// gates on one step are several reasons for the same review: the engine
	// opens at most one approval per phase.
	Gates []Gate `json:"gates"`
}

// PreExecutionCategories are action categories whose approval must happen
// before the agent runs. This is fixed engine policy, not configuration.
var PreExecutionCategories = []string{
	"deployment",
	"publishing",
	"destructive_operations",
}

// Evaluate computes the gates the engine will enforce for a step. The
// requireApprovalFor list is execution.require_approval_for.
//
// A pre-execution authorization covers only its own category: a step that
// also claims a different configured category still needs that category's
// post-execution review. Categories within one phase share a single human
// decision — the engine opens at most one approval per phase — but every
// applicable category is reported, so inspection never hides one.
func Evaluate(step workflow.Step, requireApprovalFor []string) StepGates {
	categories := Categories(step)
	preCategories := preExecutionCategories(categories)
	declared := step.RequireApproval
	unchecked := UncheckedCriteria(step)
	postCategories := configuredPostCategories(categories, requireApprovalFor, preCategories)

	post := declared || len(unchecked) > 0 || len(postCategories) > 0

	gates := make([]Gate, 0, 2+len(unchecked))
	if len(preCategories) > 0 {
		gates = append(gates, Gate{
			Phase:      PhasePreExecution,
			Source:     SourceProtectedAction,
			Category:   preCategories[0],
			Categories: preCategories,
		})
	}
	if declared {
		gates = append(gates, Gate{Phase: PhasePostExecution, Source: SourceDeclared})
	}
	for _, criterion := range unchecked {
		gates = append(gates, Gate{Phase: PhasePostExecution, Source: SourceUncheckedCriterion, Criterion: criterion})
	}
	if len(postCategories) > 0 {
		gates = append(gates, Gate{
			Phase:      PhasePostExecution,
			Source:     SourceProtectedCategory,
			Category:   postCategories[0],
			Categories: postCategories,
		})
	}

	return StepGates{
		DeclaredApproval: declared,
		PreApproval:      len(preCategories) > 0,
		PostApproval:     post,
		Categories:       categories,
		PreCategories:    preCategories,
		PostCategories:   postCategories,
		Gates:            gates,
	}
}

// UncheckedCriteria returns the exit criteria that have no deterministic
// check and therefore require a human decision.
func UncheckedCriteria(step workflow.Step) []string {
	var out []string
	for _, criterion := range step.ExitCriteria {
		checked := false
		for _, check := range step.Checks {
			if check.Criterion == criterion {
				checked = true
				break
			}
		}
		if !checked {
			out = append(out, criterion)
		}
	}
	return out
}

// Categories returns every protected category a step claims: the category
// derived from its id and the explicit approval category. Derived matching
// is segment-based (the whole normalized id, plus every hyphen/underscore-
// separated segment), so a composed namespace such as `prod-architecture`
// still claims `architecture`. Both signals are considered together, so an
// explicit field can add a gate but never remove the id-derived one.
func Categories(step workflow.Step) []string {
	var cats []string
	seen := map[string]bool{}
	add := func(raw string) {
		normalized := Normalize(raw)
		if normalized == "" {
			return
		}
		candidates := append([]string{normalized}, strings.Split(normalized, "_")...)
		for _, candidate := range candidates {
			if core.IsApprovalCategory(candidate) && !seen[candidate] {
				seen[candidate] = true
				cats = append(cats, candidate)
			}
		}
	}
	add(string(step.State))
	add(step.ApprovalCategory)
	return cats
}

// Normalize lowercases a step id or category and treats hyphens and
// underscores alike for comparison.
func Normalize(s string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "-", "_")
}

// preExecutionCategories returns the claimed categories that fixed engine
// policy authorizes before the agent runs, in claim order.
func preExecutionCategories(categories []string) []string {
	var out []string
	for _, claimed := range categories {
		for _, category := range PreExecutionCategories {
			if claimed == category {
				out = append(out, claimed)
				break
			}
		}
	}
	return out
}

// configuredPostCategories returns the claimed categories that
// execution.require_approval_for protects after execution. A category
// already covered by its own pre-execution authorization is deliberately
// excluded: the granted action must not be approved twice. Categories are
// returned in configuration order, so the reported set is deterministic.
func configuredPostCategories(categories, requireApprovalFor, preCategories []string) []string {
	authorized := make(map[string]bool, len(preCategories))
	for _, category := range preCategories {
		authorized[category] = true
	}
	var out []string
	for _, configured := range requireApprovalFor {
		normalized := Normalize(configured)
		if normalized == "" || authorized[normalized] {
			continue
		}
		for _, claimed := range categories {
			if claimed == normalized && !contains(out, normalized) {
				out = append(out, normalized)
				break
			}
		}
	}
	return out
}

// contains reports whether values holds want.
func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
