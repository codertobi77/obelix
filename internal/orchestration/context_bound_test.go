package orchestration

import (
	"strings"
	"testing"

	"github.com/obelix-agency/obelix/internal/department"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/workflow"
)

func TestBuildContextOmitsOversizedOperationDataExplicitly(t *testing.T) {
	dep, ok := department.Get("executive")
	if !ok {
		t.Fatal("executive department missing")
	}
	out := BuildContext(ContextInput{
		Project: &storage.Project{Name: "P", RootPath: "/tmp/p"},
		RunID:   "run_1",
		Step: workflow.Step{
			State: workflow.StateDiscovery, Deliverable: "brief",
			ExitCriteria: []string{"captured"},
		},
		Department:    dep,
		OperationData: strings.Repeat("x", 20000),
	})
	if !strings.Contains(out, "omitted") {
		t.Fatal("oversized operation data must be omitted explicitly, not truncated mid-stream")
	}
	if strings.Contains(out, strings.Repeat("x", 5000)) {
		t.Fatal("oversized operation data leaked into the mission")
	}
}

func TestBuildContextStepNameAppearsOnce(t *testing.T) {
	dep, ok := department.Get("engineering")
	if !ok {
		t.Fatal("engineering department missing")
	}
	out := BuildContext(ContextInput{
		Project: &storage.Project{Name: "P", RootPath: "/tmp/p"},
		RunID:   "run_1",
		Step: workflow.Step{
			State: workflow.StateDiscovery, Name: "Discovery phase", Deliverable: "brief",
			ExitCriteria: []string{"captured"},
		},
		Department: dep,
	})
	if n := strings.Count(out, "Step name:"); n != 1 {
		t.Fatalf("Step name line appears %d times, want exactly 1\n%s", n, out)
	}
}
