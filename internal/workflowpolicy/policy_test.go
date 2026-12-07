package workflowpolicy

import (
	"reflect"
	"testing"

	"github.com/obelix-agency/obelix/internal/workflow"
)

func TestEvaluateDeclaredApproval(t *testing.T) {
	got := Evaluate(workflow.Step{State: "review", RequireApproval: true}, []string{"architecture"})
	if !got.DeclaredApproval || got.PreApproval || !got.PostApproval {
		t.Fatalf("gates = %+v, want declared post-execution approval only", got)
	}
	want := []Gate{{Phase: PhasePostExecution, Source: SourceDeclared}}
	if !reflect.DeepEqual(got.Gates, want) {
		t.Fatalf("gates = %+v, want %+v", got.Gates, want)
	}
}

func TestEvaluateProtectedActionIsAuthorizedBeforeExecution(t *testing.T) {
	for _, state := range []string{"deployment", "release-publishing", "destructive_operations"} {
		got := Evaluate(workflow.Step{State: workflow.State(state)}, nil)
		if !got.PreApproval || got.PostApproval {
			t.Errorf("%s: gates = %+v, want a single pre-execution gate", state, got)
		}
		if len(got.Gates) != 1 || got.Gates[0].Phase != PhasePreExecution ||
			got.Gates[0].Source != SourceProtectedAction {
			t.Errorf("%s: gates = %+v, want one protected-action gate", state, got.Gates)
		}
	}
}

func TestEvaluatePreApprovalCoversCategoryGate(t *testing.T) {
	// deployment is both a fixed pre-execution category and a configured
	// post-execution category: authorizing the action must not ask for the
	// same category twice.
	got := Evaluate(workflow.Step{State: "deployment"}, []string{"deployment"})
	if !got.PreApproval || got.PostApproval {
		t.Fatalf("gates = %+v, want pre-approval only", got)
	}
	if len(got.Gates) != 1 || got.Gates[0].Phase != PhasePreExecution {
		t.Fatalf("gates = %+v, want only the pre-execution gate", got.Gates)
	}
}

func TestEvaluateConfiguredCategoryRequiresPostReview(t *testing.T) {
	got := Evaluate(workflow.Step{State: "architecture"}, []string{"architecture"})
	if got.PreApproval || !got.PostApproval {
		t.Fatalf("gates = %+v, want a post-execution category gate", got)
	}
	want := []Gate{{
		Phase: PhasePostExecution, Source: SourceProtectedCategory,
		Category: "architecture", Categories: []string{"architecture"},
	}}
	if !reflect.DeepEqual(got.Gates, want) {
		t.Fatalf("gates = %+v, want %+v", got.Gates, want)
	}
}

// TestEvaluatePreApprovalCoversOnlyItsOwnCategory is the F1 regression: a
// pre-execution authorization of one category must not suppress a
// different configured category's post-execution review.
func TestEvaluatePreApprovalCoversOnlyItsOwnCategory(t *testing.T) {
	got := Evaluate(workflow.Step{State: "deployment-architecture"}, []string{"architecture", "deployment"})
	if !got.PreApproval || !got.PostApproval {
		t.Fatalf("gates = %+v, want both a pre-approval and a post-review", got)
	}
	if !reflect.DeepEqual(got.PreCategories, []string{"deployment"}) {
		t.Errorf("pre categories = %v, want [deployment]", got.PreCategories)
	}
	if !reflect.DeepEqual(got.PostCategories, []string{"architecture"}) {
		t.Errorf("post categories = %v, want [architecture]", got.PostCategories)
	}
	want := []Gate{
		{Phase: PhasePreExecution, Source: SourceProtectedAction, Category: "deployment", Categories: []string{"deployment"}},
		{Phase: PhasePostExecution, Source: SourceProtectedCategory, Category: "architecture", Categories: []string{"architecture"}},
	}
	if !reflect.DeepEqual(got.Gates, want) {
		t.Fatalf("gates = %+v, want %+v", got.Gates, want)
	}

	// A different configured category behaves the same way; `publishing` is
	// itself a fixed pre-execution action, so it can never be a post
	// category. `scope_changes` is two words and cannot be derived from id
	// segments, so the explicit approval.category carries it.
	scoped := Evaluate(
		workflow.Step{State: "deployment", ApprovalCategory: "scope_changes"},
		[]string{"publishing", "scope_changes"},
	)
	if !scoped.PreApproval || !scoped.PostApproval {
		t.Fatalf("scope-changes gates = %+v, want pre and post", scoped)
	}
	if !reflect.DeepEqual(scoped.PostCategories, []string{"scope_changes"}) {
		t.Errorf("scope-changes post categories = %v, want [scope_changes]", scoped.PostCategories)
	}

	// Two pre-execution categories share one authorization; neither opens a
	// redundant post gate.
	both := Evaluate(workflow.Step{State: "deployment-publishing"}, []string{"deployment", "publishing"})
	if !both.PreApproval || both.PostApproval {
		t.Fatalf("deployment-publishing gates = %+v, want a single pre-approval", both)
	}
	if !reflect.DeepEqual(both.PreCategories, []string{"deployment", "publishing"}) {
		t.Errorf("pre categories = %v, want both", both.PreCategories)
	}
	if len(both.Gates) != 1 || !reflect.DeepEqual(both.Gates[0].Categories, []string{"deployment", "publishing"}) {
		t.Errorf("gates = %+v, want one pre gate covering both categories", both.Gates)
	}
}

// TestEvaluatePreApprovalCoversSameCategoryOnlyOnce keeps the dedup rule:
// the same category is authorized once, before execution.
func TestEvaluatePreApprovalCoversSameCategoryOnlyOnce(t *testing.T) {
	got := Evaluate(workflow.Step{State: "deployment"}, []string{"deployment"})
	if !got.PreApproval || got.PostApproval {
		t.Fatalf("gates = %+v, want pre-approval only", got)
	}
	if len(got.PostCategories) != 0 {
		t.Errorf("post categories = %v, want none: the pre-approval covers deployment", got.PostCategories)
	}
}

// TestEvaluateExplicitCategoryOnProtectedStep covers approval.category
// adding a category the id does not derive.
func TestEvaluateExplicitCategoryOnProtectedStep(t *testing.T) {
	step := workflow.Step{State: "deployment", ApprovalCategory: "architecture"}
	got := Evaluate(step, []string{"architecture", "deployment"})
	if !got.PreApproval || !got.PostApproval {
		t.Fatalf("gates = %+v, want the deployment pre-approval plus the explicit architecture review", got)
	}
	if !reflect.DeepEqual(got.PostCategories, []string{"architecture"}) {
		t.Errorf("post categories = %v, want [architecture]", got.PostCategories)
	}
}

// TestEvaluateReportsEveryConfiguredPostCategory is the F6 regression: a
// single post-execution review covers all applicable categories, and every
// one of them is reported.
func TestEvaluateReportsEveryConfiguredPostCategory(t *testing.T) {
	// `scope_changes` is a two-word category, so it cannot be derived from
	// id segments: the explicit approval.category is what adds it alongside
	// the id-derived architecture.
	step := workflow.Step{State: "architecture", ApprovalCategory: "scope_changes"}
	got := Evaluate(step, []string{"architecture", "scope_changes", "deployment"})
	if got.PreApproval || !got.PostApproval {
		t.Fatalf("gates = %+v, want a single post-execution review", got)
	}
	if !reflect.DeepEqual(got.PostCategories, []string{"architecture", "scope_changes"}) {
		t.Errorf("post categories = %v, want [architecture scope_changes]", got.PostCategories)
	}
	if len(got.Gates) != 1 {
		t.Fatalf("gates = %+v, want one review covering both categories", got.Gates)
	}
	gate := got.Gates[0]
	if gate.Phase != PhasePostExecution || gate.Source != SourceProtectedCategory {
		t.Errorf("gate = %+v, want a protected-category post review", gate)
	}
	if !reflect.DeepEqual(gate.Categories, []string{"architecture", "scope_changes"}) {
		t.Errorf("gate categories = %v, want both", gate.Categories)
	}
	if gate.Category != "architecture" {
		t.Errorf("gate category = %q, want the first category for compact output", gate.Category)
	}
}

func TestEvaluateExplicitCategoryAddsGate(t *testing.T) {
	step := workflow.Step{State: "ship-it", ApprovalCategory: "deployment"}
	got := Evaluate(step, []string{"deployment"})
	if !got.PreApproval || got.PostApproval {
		t.Fatalf("gates = %+v, want the explicit protected action authorized first", got)
	}
}

func TestEvaluateUncheckedCriterionRequiresHuman(t *testing.T) {
	step := workflow.Step{
		State:        "review",
		ExitCriteria: []string{"reviewed by a human", "artifact exists"},
		Checks:       []workflow.Check{{Criterion: "artifact exists", Kind: workflow.CheckArtifactExists}},
	}
	got := Evaluate(step, nil)
	if !got.PostApproval {
		t.Fatal("a criterion without a deterministic check must require a human")
	}
	want := []Gate{{Phase: PhasePostExecution, Source: SourceUncheckedCriterion, Criterion: "reviewed by a human"}}
	if !reflect.DeepEqual(got.Gates, want) {
		t.Fatalf("gates = %+v, want %+v", got.Gates, want)
	}
}

func TestEvaluatePreApprovalNeverCoversDeclaredOrUnchecked(t *testing.T) {
	declared := Evaluate(workflow.Step{State: "deployment", RequireApproval: true}, []string{"deployment"})
	if !declared.PreApproval || !declared.PostApproval {
		t.Fatalf("declared gates = %+v, want pre and post gates", declared)
	}
	unchecked := Evaluate(workflow.Step{
		State:        "deployment",
		ExitCriteria: []string{"a human must judge the deployment"},
	}, []string{"deployment"})
	if !unchecked.PreApproval || !unchecked.PostApproval {
		t.Fatalf("unchecked gates = %+v, want pre and post gates", unchecked)
	}
	if len(unchecked.Gates) != 2 || unchecked.Gates[1].Source != SourceUncheckedCriterion {
		t.Fatalf("unchecked gates = %+v, want the human criterion preserved", unchecked.Gates)
	}
}

func TestEvaluateCheckedStepHasNoGate(t *testing.T) {
	step := workflow.Step{
		State:        "research",
		ExitCriteria: []string{"notes captured"},
		Checks:       []workflow.Check{{Criterion: "notes captured", Kind: workflow.CheckArtifactExists}},
	}
	got := Evaluate(step, []string{"architecture"})
	if got.DeclaredApproval || got.PreApproval || got.PostApproval || len(got.Gates) != 0 {
		t.Fatalf("gates = %+v, want none", got)
	}
}

func TestEvaluateDoesNotMutateStep(t *testing.T) {
	step := workflow.Step{State: "deployment", ExitCriteria: []string{"criterion"}, Checks: []workflow.Check{}}
	before := step
	_ = Evaluate(step, []string{"deployment"})
	if !reflect.DeepEqual(step, before) {
		t.Fatalf("Evaluate must be read-only: before %+v after %+v", before, step)
	}
}

func TestCategories(t *testing.T) {
	cases := []struct {
		step workflow.Step
		want []string
	}{
		{workflow.Step{State: "architecture"}, []string{"architecture"}},
		{workflow.Step{State: "prod-architecture"}, []string{"architecture"}},
		{workflow.Step{State: "destructive-operations"}, []string{"destructive_operations"}},
		{workflow.Step{State: "ship-it", ApprovalCategory: "deployment"}, []string{"deployment"}},
		{workflow.Step{State: "harmless"}, nil},
	}
	for _, tc := range cases {
		if got := Categories(tc.step); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q + %q: categories = %v, want %v",
				tc.step.State, tc.step.ApprovalCategory, got, tc.want)
		}
	}
}

func TestNormalize(t *testing.T) {
	if got := Normalize("  Scope-Changes "); got != "scope_changes" {
		t.Errorf("Normalize = %q, want scope_changes", got)
	}
}
