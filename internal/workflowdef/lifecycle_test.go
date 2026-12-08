package workflowdef

import (
	"strings"
	"testing"

	"github.com/obelix-agency/obelix/internal/workflow"
)

func TestIdeaToDeliveryBuiltinHasNineSteps(t *testing.T) {
	def, err := NewRegistry("", "").Resolve("idea-to-delivery")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if def.ID != "idea-to-delivery" || def.Version != "1.0.0" {
		t.Fatalf("identity = %q@%q", def.ID, def.Version)
	}
	want := []struct {
		state     workflow.State
		operation string
	}{
		{workflow.StateDiscovery, ""},
		{workflow.StateSpecification, ""},
		{workflow.StateDesign, ""},
		{workflow.StateArchitecture, ""},
		{workflow.StateDevelopment, workflow.OperationDevelopment},
		{workflow.StateQualityAssurance, workflow.OperationQualityAssurance},
		{workflow.StateSecurityReview, workflow.OperationSecurityReview},
		{workflow.StateDelivery, workflow.OperationDelivery},
		{workflow.StateRetrospective, workflow.OperationRetrospective},
	}
	if len(def.Steps) != len(want) {
		t.Fatalf("steps = %d, want %d", len(def.Steps), len(want))
	}
	for i, w := range want {
		step := def.Steps[i]
		if step.State != w.state || step.Operation != w.operation {
			t.Errorf("step %d = %q/%q, want %q/%q", i, step.State, step.Operation, w.state, w.operation)
		}
		if step.Deliverable == "" {
			t.Errorf("step %q has no deliverable", step.State)
		}
	}
	if !def.Steps[7].RequireApproval {
		t.Error("the delivery step must require a human approval")
	}
}

func TestUnknownOperationRefused(t *testing.T) {
	body := strings.Replace(validSingle, "      approval:", "      operation: deploy-by-magic\n      approval:", 1)
	decl, err := Parse([]byte(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := Validate(decl); err == nil || !strings.Contains(err.Error(), "operation") {
		t.Fatalf("an unknown operation must be refused, got %v", err)
	}
}

func TestScopeEscapingProjectRefused(t *testing.T) {
	body := strings.Replace(validSingle, "      approval:", "      scope: [\"../outside\"]\n      approval:", 1)
	decl, err := Parse([]byte(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := Validate(decl); err == nil || !strings.Contains(err.Error(), "stay inside the project") {
		t.Fatalf("a scope escaping the project must be refused, got %v", err)
	}
}
