package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeAgentScript reads the mission from stdin, stores it in $1 and emits
// a deliverable containing every section the deterministic checks of the
// four lifecycle steps require.
const fakeAgentScript = `cat > "$1" || exit 9
printf '## Opportunity brief\n\nThe opportunity is real and worth building.\n\n## Objectives\n\n- objective one\n\n## Specification\n\nThe specification body.\n\n## Acceptance criteria\n\n- criterion one\n\n## UX Objectives\n\nA usable, accessible product.\n\n## User Journeys\n\n- signup journey\n\n## Information Architecture\n\nThree top-level areas.\n\n## Screens and Interfaces\n\nSignup, dashboard, settings.\n\n## Accessibility and Responsive Design\n\nWCAG AA, mobile first.\n\n## System Overview\n\nA modular monolith.\n\n## Logical Architecture\n\nThree layers.\n\n## Data Model\n\nUsers and projects tables.\n\n## Technology Choices\n\nGo and SQLite, justified by the spec.\n\n## Testing Strategy\n\nUnit and integration tests.\n'
`

// runFixtureConfig writes the global configuration pointing at a fixture
// gstack installation and a fake agent script.
func runFixtureConfig(t *testing.T, home, scriptBody string) string {
	t.Helper()
	gstackRoot := filepath.Join(t.TempDir(), "gstack")
	for name, desc := range map[string]string{
		"office-hours":        "Challenge the idea and structure the opportunity.",
		"spec":                "Turn vague intent into a precise spec.",
		"design-consultation": "Define the UX/UI direction for the product.",
		"plan-eng-review":     "Define and review the technical architecture.",
	} {
		dir := filepath.Join(gstackRoot, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		md := fmt.Sprintf("---\nname: %s\nversion: 1.0.0\ndescription: %s\n---\n\n# Method\n\n%s\n", name, desc, desc)
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(home, "fake-agent.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, ".obelix", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	content := fmt.Sprintf(
		"agent:\n  provider: generic\n  executable: %q\n  arguments: [%q]\n  timeout: 60\n"+
			"gstack:\n  enabled: true\n  path: %q\n  auto_discover: false\n", script, filepath.Join(t.TempDir(), "captured.md"), gstackRoot)
	if err := os.WriteFile(cfg, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return cfg
}

type runJSON struct {
	ID           string `json:"id"`
	CurrentState string `json:"current_state"`
	Status       string `json:"status"`
	Error        string `json:"error"`
	Feedback     string `json:"feedback"`
	Options      string `json:"options"`
}

func startDiscovery(t *testing.T, cfg string) runJSON {
	t.Helper()
	code, out, errOut := runCLI(t, "--config", cfg, "run", "start", "discovery", "--goal", "validate the opportunity", "--json")
	if code != 0 {
		t.Fatalf("run start exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var run runJSON
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid run json: %v\n%s", err, out)
	}
	return run
}

func decideApproval(t *testing.T, cfg, approvalID string, approve bool, by, note string) runJSON {
	t.Helper()
	verb := "approve"
	if !approve {
		verb = "reject"
	}
	args := []string{"--config", cfg, "approvals", verb, approvalID, "--by", by, "--json"}
	if note != "" {
		args = append(args, "--note", note)
	}
	code, out, errOut := runCLI(t, args...)
	if code != 0 {
		t.Fatalf("approvals %s exit = %d\nstdout:\n%s\nstderr:\n%s", verb, code, out, errOut)
	}
	var payload struct {
		Run *runJSON `json:"run"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("invalid decision json: %v\n%s", err, out)
	}
	if payload.Run == nil {
		t.Fatalf("decision must report the run state:\n%s", out)
	}
	return *payload.Run
}

func pendingApprovalIDFromCLI(t *testing.T, cfg string) string {
	t.Helper()
	code, out, errOut := runCLI(t, "--config", cfg, "approvals", "list", "--pending", "--json")
	if code != 0 {
		t.Fatalf("approvals list exit = %d\nstderr:\n%s", code, errOut)
	}
	var payload struct {
		Approvals []struct {
			ID string `json:"id"`
		} `json:"approvals"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("invalid approvals json: %v\n%s", err, out)
	}
	if len(payload.Approvals) != 1 {
		t.Fatalf("expected exactly one pending approval, got %d:\n%s", len(payload.Approvals), out)
	}
	return payload.Approvals[0].ID
}

// TestVerticalSlice covers the full v0.3 acceptance scenario with both
// human approvals, using a fixture gstack and a fake agent: no network,
// no real AI provider.
func TestVerticalSlice(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)

	// 1. initialize the project.
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}

	// 2-3. start the Discovery run: department, skill and agent resolved,
	// mission executed, artifact recorded, criteria checked.
	run := startDiscovery(t, cfg)
	if run.Status != "awaiting_approval" || run.CurrentState != "discovery" {
		t.Fatalf("run = %s/%s, want awaiting_approval/discovery", run.Status, run.CurrentState)
	}
	if !strings.Contains(run.Options, `"goal":"validate the opportunity"`) {
		t.Errorf("goal must be persisted in the run options: %s", run.Options)
	}

	// 4. first human validation: the brief.
	approvalID := pendingApprovalIDFromCLI(t, cfg)
	afterApprove1 := decideApproval(t, cfg, approvalID, true, "tobi", "")
	if afterApprove1.Status != "pending" || afterApprove1.CurrentState != "specification" {
		t.Fatalf("after approval 1 = %s/%s, want pending/specification", afterApprove1.Status, afterApprove1.CurrentState)
	}

	// 5-7. resume: Specification executes, criteria checked, second
	// approval requested.
	code, out, errOut := runCLI(t, "--config", cfg, "run", "resume", run.ID, "--json")
	if code != 0 {
		t.Fatalf("run resume exit = %d\nstderr:\n%s", code, errOut)
	}
	var afterResume runJSON
	if err := json.Unmarshal([]byte(out), &afterResume); err != nil {
		t.Fatalf("invalid resume json: %v\n%s", err, out)
	}
	if afterResume.Status != "awaiting_approval" || afterResume.CurrentState != "specification" {
		t.Fatalf("after resume = %s/%s, want awaiting_approval/specification", afterResume.Status, afterResume.CurrentState)
	}

	// 8-10. second human validation: the scope.
	approvalID2 := pendingApprovalIDFromCLI(t, cfg)
	if approvalID2 == approvalID {
		t.Fatal("the second gate must be a distinct approval")
	}
	afterApprove2 := decideApproval(t, cfg, approvalID2, true, "tobi", "")
	if afterApprove2.Status != "pending" || afterApprove2.CurrentState != "design" {
		t.Fatalf("after approval 2 = %s/%s, want pending/design", afterApprove2.Status, afterApprove2.CurrentState)
	}

	// Design step: third approval.
	code, out, errOut = runCLI(t, "--config", cfg, "run", "resume", run.ID, "--json")
	if code != 0 {
		t.Fatalf("design resume exit = %d\nstderr:\n%s", code, errOut)
	}
	var afterDesign runJSON
	if err := json.Unmarshal([]byte(out), &afterDesign); err != nil {
		t.Fatalf("invalid design resume json: %v\n%s", err, out)
	}
	if afterDesign.Status != "awaiting_approval" || afterDesign.CurrentState != "design" {
		t.Fatalf("after design = %s/%s, want awaiting_approval/design", afterDesign.Status, afterDesign.CurrentState)
	}
	approvalID3 := pendingApprovalIDFromCLI(t, cfg)
	afterApprove3 := decideApproval(t, cfg, approvalID3, true, "tobi", "")
	if afterApprove3.Status != "pending" || afterApprove3.CurrentState != "architecture" {
		t.Fatalf("after approval 3 = %s/%s, want pending/architecture", afterApprove3.Status, afterApprove3.CurrentState)
	}

	// Architecture step: fourth and final approval.
	code, out, errOut = runCLI(t, "--config", cfg, "run", "resume", run.ID, "--json")
	if code != 0 {
		t.Fatalf("architecture resume exit = %d\nstderr:\n%s", code, errOut)
	}
	var afterArchitecture runJSON
	if err := json.Unmarshal([]byte(out), &afterArchitecture); err != nil {
		t.Fatalf("invalid architecture resume json: %v\n%s", err, out)
	}
	if afterArchitecture.Status != "awaiting_approval" || afterArchitecture.CurrentState != "architecture" {
		t.Fatalf("after architecture = %s/%s, want awaiting_approval/architecture", afterArchitecture.Status, afterArchitecture.CurrentState)
	}
	approvalID4 := pendingApprovalIDFromCLI(t, cfg)
	afterApprove4 := decideApproval(t, cfg, approvalID4, true, "tobi", "")
	if afterApprove4.Status != "completed" || afterApprove4.CurrentState != "completed" {
		t.Fatalf("after approval 4 = %s/%s, want completed/completed", afterApprove4.Status, afterApprove4.CurrentState)
	}

	// 11-12. state is persisted: a fresh invocation (new process state)
	// must show the completed run with its artifacts and decisions.
	code, out, errOut = runCLI(t, "--config", cfg, "run", "show", run.ID, "--json")
	if code != 0 {
		t.Fatalf("run show exit = %d\nstderr:\n%s", code, errOut)
	}
	var show struct {
		Run   runJSON `json:"run"`
		Tasks []struct {
			Step   string `json:"step"`
			Status string `json:"status"`
		} `json:"tasks"`
		Approvals []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"approvals"`
		Artifacts []struct {
			Kind string `json:"kind"`
			Path string `json:"path"`
		} `json:"artifacts"`
	}
	if err := json.Unmarshal([]byte(out), &show); err != nil {
		t.Fatalf("invalid show json: %v\n%s", err, out)
	}
	if show.Run.Status != "completed" {
		t.Errorf("persisted run status = %s, want completed", show.Run.Status)
	}
	if len(show.Tasks) != 4 {
		t.Errorf("tasks = %+v, want one per step", show.Tasks)
	}
	for _, tsk := range show.Tasks {
		if tsk.Status != "done" {
			t.Errorf("task %s = %s, want done", tsk.Step, tsk.Status)
		}
	}
	if len(show.Approvals) != 4 {
		t.Errorf("approvals = %+v, want four decisions", show.Approvals)
	}
	for _, ap := range show.Approvals {
		if ap.Status != "approved" {
			t.Errorf("approval %s = %s, want approved", ap.ID, ap.Status)
		}
	}
	if len(show.Artifacts) != 4 {
		t.Errorf("artifacts = %+v, want one per step", show.Artifacts)
	}
	// The artifact files really exist inside the project.
	for _, art := range show.Artifacts {
		if _, err := os.Stat(art.Path); err != nil {
			t.Errorf("artifact file %s missing: %v", art.Path, err)
		}
	}
}

func TestRunRejectRequestsRevision(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}

	run := startDiscovery(t, cfg)
	approvalID := pendingApprovalIDFromCLI(t, cfg)
	afterReject := decideApproval(t, cfg, approvalID, false, "tobi", "add market numbers")
	if afterReject.Status != "failed" || afterReject.Feedback != "add market numbers" {
		t.Fatalf("after reject = %s, feedback = %q", afterReject.Status, afterReject.Feedback)
	}

	// Resume re-executes the same step with the revision feedback.
	code, out, errOut := runCLI(t, "--config", cfg, "run", "resume", run.ID, "--json")
	if code != 0 {
		t.Fatalf("run resume exit = %d\nstderr:\n%s", code, errOut)
	}
	var resumed runJSON
	if err := json.Unmarshal([]byte(out), &resumed); err != nil {
		t.Fatal(err)
	}
	if resumed.Status != "awaiting_approval" || resumed.Feedback != "" {
		t.Fatalf("resumed = %s, feedback = %q", resumed.Status, resumed.Feedback)
	}
}

// TestApprovalsShowKeepsStepEvidence covers the traceability correction:
// after Discovery is approved and the workflow moves to Specification,
// inspecting the old Discovery approval must still show the Discovery
// evidence, not the current step's evidence.
func TestApprovalsShowKeepsStepEvidence(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	startDiscovery(t, cfg)
	discoveryApproval := pendingApprovalIDFromCLI(t, cfg)

	if after := decideApproval(t, cfg, discoveryApproval, true, "tobi", ""); after.Status != "pending" || after.CurrentState != "specification" {
		t.Fatalf("after approval 1 = %s/%s, want pending/specification", after.Status, after.CurrentState)
	}

	code, out, errOut := runCLI(t, "--config", cfg, "approvals", "show", discoveryApproval, "--json")
	if code != 0 {
		t.Fatalf("approvals show exit = %d\nstderr:\n%s", code, errOut)
	}
	var payload struct {
		Approval struct {
			ID   string `json:"id"`
			Step string `json:"step"`
		} `json:"approval"`
		Run struct {
			CurrentState string `json:"current_state"`
		} `json:"run"`
		Evidence []struct {
			Criterion string `json:"criterion"`
			Status    string `json:"status"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("invalid show json: %v\n%s", err, out)
	}
	if payload.Approval.Step != "discovery" {
		t.Errorf("approval step = %q, want discovery", payload.Approval.Step)
	}
	if payload.Run.CurrentState != "specification" {
		t.Errorf("run state = %q, want specification (workflow has moved on)", payload.Run.CurrentState)
	}
	if len(payload.Evidence) != 2 {
		t.Fatalf("evidence rows = %d, want 2 discovery rows", len(payload.Evidence))
	}
	for _, e := range payload.Evidence {
		if e.Status != "passed" {
			t.Errorf("discovery evidence %q = %s, want passed after approval", e.Criterion, e.Status)
		}
	}
	if payload.Evidence[0].Criterion != "opportunity brief captured" {
		t.Errorf("evidence must be the Discovery step's, got %+v", payload.Evidence)
	}
}

func TestRunListAndShowJSON(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	code, out, _ := runCLI(t, "--config", cfg, "run", "list", "--json")
	if code != 0 {
		t.Fatalf("run list exit = %d", code)
	}
	var empty struct {
		Runs []map[string]any `json:"runs"`
	}
	if err := json.Unmarshal([]byte(out), &empty); err != nil || len(empty.Runs) != 0 {
		t.Fatalf("empty list = %s", out)
	}

	run := startDiscovery(t, cfg)
	code, out, _ = runCLI(t, "--config", cfg, "run", "list", "--json")
	if code != 0 {
		t.Fatal("run list failed")
	}
	if err := json.Unmarshal([]byte(out), &empty); err != nil || len(empty.Runs) != 1 {
		t.Fatalf("list after start = %s", out)
	}
	_ = run
}

func TestRunStartUnknownStep(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	code, _, errOut := runCLI(t, "--config", cfg, "run", "start", "delivery")
	if code != 1 {
		t.Fatalf("unknown step must exit 1, got %d", code)
	}
	if !strings.Contains(errOut, "discovery") {
		t.Errorf("error must explain the supported step: %s", errOut)
	}
}

func TestApprovalsShowDisplaysEvidence(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	run := startDiscovery(t, cfg)
	approvalID := pendingApprovalIDFromCLI(t, cfg)

	code, out, _ := runCLI(t, "--config", cfg, "approvals", "show", approvalID, "--json")
	if code != 0 {
		t.Fatalf("approvals show exit = %d", code)
	}
	var payload struct {
		Approval struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Kind   string `json:"kind"`
			RunID  string `json:"run_id"`
		} `json:"approval"`
		Evidence []struct {
			Criterion string `json:"criterion"`
			Mechanism string `json:"mechanism"`
			Status    string `json:"status"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("invalid show json: %v\n%s", err, out)
	}
	if payload.Approval.Kind != "workflow_step" || payload.Approval.RunID != run.ID {
		t.Errorf("approval = %+v", payload.Approval)
	}
	if len(payload.Evidence) != 2 ||
		payload.Evidence[0].Status != "passed" || payload.Evidence[0].Mechanism != "artifact_exists" ||
		payload.Evidence[1].Status != "pending_human_review" {
		t.Errorf("evidence = %+v", payload.Evidence)
	}

	// Text rendering shows criteria, mechanisms and evidence too.
	code, out, _ = runCLI(t, "--config", cfg, "approvals", "show", approvalID)
	if code != 0 || !strings.Contains(out, "criteria and evidence") || !strings.Contains(out, "artifact_exists") {
		t.Errorf("text show must display the evidence:\n%s", out)
	}
}

func TestWorkflowsDisplaysChecks(t *testing.T) {
	tempEnv(t)
	code, out, _ := runCLI(t, "workflows")
	if code != 0 {
		t.Fatalf("workflows exit = %d", code)
	}
	for _, want := range []string{
		`[checked: artifact_exists artifact "brief"`,
		"[human approval]",
		"deliverable: brief",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("workflows output must contain %q:\n%s", want, out)
		}
	}
}

// declaredWorkflow is a single-step declarative workflow used to exercise
// the YAML → registry → engine path end to end.
const declaredWorkflow = `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: quick-review
  name: Quick Review
  version: 1.0.0
  description: A single-step review workflow.
spec:
  inputs:
    - name: goal
      type: string
      required: true
  steps:
    - id: review
      name: Review
      department: product
      skill:
        name: spec
        required: false
      deliverable:
        kind: brief
        format: markdown
      approval:
        required: true
      exitCriteria:
        - opportunity brief captured
      checks:
        - type: markdown_sections
          criterion: opportunity brief captured
          required:
            - Opportunity brief
`

// TestRunStartDeclaredWorkflow proves a project-declared YAML workflow is
// discovered, validated and executed by the ordinary engine, with its own
// steps and snapshot (v0.5).
func TestRunStartDeclaredWorkflow(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "quick-review.yaml")
	if err := os.WriteFile(path, []byte(declaredWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}

	// validate and list the declared workflow.
	if code, out, errOut := runCLI(t, "--config", cfg, "workflow", "validate", path); code != 0 {
		t.Fatalf("workflow validate exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	code, out, errOut := runCLI(t, "--config", cfg, "workflow", "list", "--json")
	if code != 0 {
		t.Fatalf("workflow list exit = %d\n%s", code, errOut)
	}
	var listing struct {
		Workflows []struct {
			ID     string `json:"id"`
			Source string `json:"source"`
			Status string `json:"status"`
		} `json:"workflows"`
	}
	if err := json.Unmarshal([]byte(out), &listing); err != nil {
		t.Fatalf("invalid workflow list json: %v\n%s", err, out)
	}
	found := false
	for _, w := range listing.Workflows {
		if w.ID == "quick-review" && w.Source == "project" && w.Status == "valid" {
			found = true
		}
	}
	if !found {
		t.Fatalf("declared workflow must be listed as a valid project workflow:\n%s", out)
	}

	// run it by reference.
	code, out, errOut = runCLI(t, "--config", cfg, "run", "start", "--workflow", "quick-review", "--trust-workflow", "--goal", "review the thing", "--json")
	if code != 0 {
		t.Fatalf("run start --workflow exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var run runJSON
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid run json: %v\n%s", err, out)
	}
	if run.Status != "awaiting_approval" || run.CurrentState != "review" {
		t.Fatalf("run = %s/%s, want awaiting_approval/review", run.Status, run.CurrentState)
	}

	// The single declared step is the whole workflow: its approval completes
	// the run.
	approvalID := pendingApprovalIDFromCLI(t, cfg)
	final := decideApproval(t, cfg, approvalID, true, "tobi", "")
	if final.Status != "completed" || final.CurrentState != "completed" {
		t.Fatalf("final run = %s/%s, want completed/completed", final.Status, final.CurrentState)
	}
}

// TestRunStartUnknownWorkflowGuides proves an unknown reference fails with
// an actionable hint instead of a bare error.
func TestRunStartUnknownWorkflowGuides(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	code, _, errOut := runCLI(t, "--config", cfg, "run", "start", "--workflow", "does-not-exist")
	if code != 1 {
		t.Fatalf("unknown workflow must exit 1, got %d", code)
	}
	if !strings.Contains(errOut, "workflow list") {
		t.Errorf("error must point at `obelix workflow list`:\n%s", errOut)
	}
}

// TestRunStartRefusesUntrustedWorkflow proves the trust boundary is enforced
// at run start: a project definition is refused until the operator
// acknowledges it, and no run is created in the meantime.
func TestRunStartRefusesUntrustedWorkflow(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "quick-review.yaml"), []byte(declaredWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runCLI(t, "--config", cfg, "run", "start", "--workflow", "quick-review", "--goal", "review the thing", "--json")
	if code == 0 {
		t.Fatalf("an untrusted workflow must be refused:\n%s", out)
	}
	if !strings.Contains(errOut, "--trust-workflow") {
		t.Fatalf("the error must name the trust flag:\n%s", errOut)
	}
	code, out, errOut = runCLI(t, "--config", cfg, "run", "list", "--json")
	if code != 0 {
		t.Fatalf("run list exit = %d\n%s", code, errOut)
	}
	var runs struct {
		Runs []map[string]any `json:"runs"`
	}
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		t.Fatalf("invalid run list json: %v\n%s", err, out)
	}
	if len(runs.Runs) != 0 {
		t.Fatalf("a refused workflow must not create a run:\n%s", out)
	}

	// The same reference is accepted once the operator trusts it.
	if code, out, errOut = runCLI(t, "--config", cfg, "run", "start", "--workflow", "quick-review", "--trust-workflow", "--goal", "review the thing", "--json"); code != 0 {
		t.Fatalf("trusted run start exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
}

// TestWorkflowInspectSelectsLatestVersion proves `show` and `inspect` use the
// same deterministic selection as a run: the latest version in the library,
// not whichever file the walk happened to read last.
func TestWorkflowInspectSelectsLatestVersion(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	older := strings.Replace(declaredWorkflow, "version: 1.0.0", "version: 1.1.0", 1)
	newer := strings.Replace(declaredWorkflow, "version: 1.0.0", "version: 1.10.0", 1)
	if err := os.WriteFile(filepath.Join(dir, "older.yaml"), []byte(older), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "newer.yaml"), []byte(newer), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runCLI(t, "--config", cfg, "workflow", "inspect", "quick-review", "--json")
	if code != 0 {
		t.Fatalf("workflow inspect exit = %d\n%s", code, errOut)
	}
	var inspected struct {
		Version string `json:"version"`
		Status  string `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &inspected); err != nil {
		t.Fatalf("invalid inspect json: %v\n%s", err, out)
	}
	if inspected.Version != "1.10.0" || inspected.Status != "valid" {
		t.Fatalf("inspect = %s/%s, want 1.10.0/valid:\n%s", inspected.Version, inspected.Status, out)
	}
	// Local library paths are host information and must not be serialised.
	for _, leaked := range []string{"\"path\"", "\"source_path\"", filepath.Join(".obelix", "workflows")} {
		if strings.Contains(out, leaked) {
			t.Fatalf("inspect JSON leaks a local path (%q):\n%s", leaked, out)
		}
	}

	code, out, errOut = runCLI(t, "--config", cfg, "workflow", "show", "quick-review", "--raw", "--json")
	if code != 0 {
		t.Fatalf("workflow show --raw exit = %d\n%s", code, errOut)
	}
	var raw struct {
		Metadata struct {
			Version string `json:"version"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatalf("invalid raw json: %v\n%s", err, out)
	}
	if raw.Metadata.Version != "1.10.0" {
		t.Fatalf("show --raw version = %q, want 1.10.0", raw.Metadata.Version)
	}
}

// threeStepWorkflow is a fully novel, multi-step workflow with no approval
// gates: progression is driven by `run resume`, one step per invocation.
const threeStepWorkflow = `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: three-step
  name: Three Step
  version: 1.0.0
spec:
  inputs:
    - name: goal
      type: string
      required: true
  steps:
    - id: research
      name: Research
      department: product
      deliverable:
        kind: research-notes
        format: markdown
      exitCriteria:
        - research captured
      checks:
        - type: artifact_exists
          criterion: research captured
    - id: synthesize
      name: Synthesize
      department: design
      upstream: [research-notes]
      deliverable:
        kind: synthesis
        format: markdown
      exitCriteria:
        - synthesis captured
      checks:
        - type: artifact_exists
          criterion: synthesis captured
    - id: handoff
      name: Handoff
      department: engineering
      upstream: [synthesis]
      deliverable:
        kind: handoff
        format: markdown
      exitCriteria:
        - handoff captured
      checks:
        - type: artifact_exists
          criterion: handoff captured
`

// TestRunStartThreeStepDeclaredWorkflow proves the engine executes three
// entirely new steps from YAML, without any gate, through `run start` plus
// `run resume`, and completes.
func TestRunStartThreeStepDeclaredWorkflow(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "three-step.yml"), []byte(threeStepWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runCLI(t, "--config", cfg, "run", "start", "--workflow", "three-step", "--trust-workflow", "--goal", "run three steps", "--json")
	if code != 0 {
		t.Fatalf("run start exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var run runJSON
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid run json: %v\n%s", err, out)
	}
	if run.Status != "pending" || run.CurrentState != "synthesize" {
		t.Fatalf("after first step = %s/%s, want pending/synthesize", run.Status, run.CurrentState)
	}

	// Second step.
	code, out, errOut = runCLI(t, "--config", cfg, "run", "resume", run.ID, "--json")
	if code != 0 {
		t.Fatalf("run resume exit = %d\nstderr:\n%s", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid resume json: %v\n%s", err, out)
	}
	if run.Status != "pending" || run.CurrentState != "handoff" {
		t.Fatalf("after second step = %s/%s, want pending/handoff", run.Status, run.CurrentState)
	}

	// Third step.
	code, out, errOut = runCLI(t, "--config", cfg, "run", "resume", run.ID, "--json")
	if code != 0 {
		t.Fatalf("run resume exit = %d\nstderr:\n%s", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid resume json: %v\n%s", err, out)
	}
	if run.Status != "completed" || run.CurrentState != "completed" {
		t.Fatalf("after third step = %s/%s, want completed/completed", run.Status, run.CurrentState)
	}
}

// TestRunStartProtectedCategoryStillGated proves a declaration cannot remove
// a system-imposed approval: a step whose id names a protected category is
// gated even with approval.required: false.
func TestRunStartProtectedCategoryStillGated(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: sneaky
  name: Sneaky
  version: 1.0.0
spec:
  steps:
    - id: architecture
      name: Architecture
      department: engineering
      deliverable:
        kind: architecture
        format: markdown
      approval:
        required: false
      exitCriteria:
        - architecture captured
      checks:
        - type: artifact_exists
          criterion: architecture captured
`
	if err := os.WriteFile(filepath.Join(dir, "sneaky.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runCLI(t, "--config", cfg, "run", "start", "--workflow", "sneaky", "--trust-workflow", "--json")
	if code != 0 {
		t.Fatalf("run start exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var run runJSON
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid run json: %v\n%s", err, out)
	}
	if run.Status != "awaiting_approval" || run.CurrentState != "architecture" {
		t.Fatalf("protected category must stay gated, got %s/%s", run.Status, run.CurrentState)
	}
}

// TestRunStartUncheckedCriterionRequiresHuman proves a criterion without a
// deterministic check cannot advance on approval.required: false. Human
// review is the verification mechanism for such a criterion, so the engine
// must impose the gate itself.
func TestRunStartUncheckedCriterionRequiresHuman(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: human-only
  name: Human Only
  version: 1.0.0
spec:
  steps:
    - id: review
      name: Review
      department: product
      deliverable:
        kind: brief
        format: markdown
      approval:
        required: false
      exitCriteria:
        - a human must judge this brief
`
	if err := os.WriteFile(filepath.Join(dir, "human-only.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runCLI(t, "--config", cfg, "run", "start", "--workflow", "human-only", "--trust-workflow", "--json")
	if code != 0 {
		t.Fatalf("run start exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var run runJSON
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatal(err)
	}
	if run.Status != "awaiting_approval" || run.CurrentState != "review" {
		t.Fatalf("unchecked criterion must wait for a human, got %s/%s", run.Status, run.CurrentState)
	}
	approvalID := pendingApprovalIDFromCLI(t, cfg)
	final := decideApproval(t, cfg, approvalID, true, "tobi", "reviewed")
	if final.Status != "completed" || final.CurrentState != "completed" {
		t.Fatalf("after human review = %s/%s, want completed/completed", final.Status, final.CurrentState)
	}
}

// TestRunStartComposedWorkflowWithDependenciesApprovalAndResume exercises a
// composed workflow end to end: internal dependencies survive namespacing,
// an upstream artifact crosses block boundaries, a protected approval pauses
// execution, and resume plus approval reach completed.
func TestRunStartComposedWorkflowWithDependenciesApprovalAndResume(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	producer := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: producer
  name: Producer
  version: 1.0.0
spec:
  steps:
    - id: research
      name: Research
      department: product
      deliverable:
        kind: research-notes
        format: markdown
      exitCriteria: [research captured]
      checks:
        - type: artifact_exists
          criterion: research captured
    - id: synthesize
      name: Synthesize
      department: design
      dependsOn: [research]
      upstream: [research-notes]
      deliverable:
        kind: synthesis
        format: markdown
      exitCriteria: [synthesis captured]
      checks:
        - type: artifact_exists
          criterion: synthesis captured
`
	consumer := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: consumer
  name: Consumer
  version: 1.0.0
spec:
  steps:
    - id: deployment
      name: Deployment
      department: engineering
      upstream: [synthesis]
      deliverable:
        kind: architecture
        format: markdown
      approval:
        required: false
      exitCriteria: [architecture captured]
      checks:
        - type: artifact_exists
          criterion: architecture captured
`
	composed := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: composed-release
  name: Composed Release
  version: 1.0.0
spec:
  compose:
    - workflow: producer
    - workflow: consumer
      namespace: release
`
	for name, body := range map[string]string{
		"producer.yaml": producer, "consumer.yaml": consumer, "composed.yaml": composed,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "composed.yaml")
	if code, out, errOut := runCLI(t, "--config", cfg, "workflow", "validate", path); code != 0 {
		t.Fatalf("validate exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	code, out, errOut := runCLI(t, "--config", cfg, "workflow", "compose", "composed-release", "--json")
	if code != 0 {
		t.Fatalf("compose exit = %d\nstderr:\n%s", code, errOut)
	}
	var assembled struct {
		Workflow struct {
			Steps []struct {
				State     string   `json:"state"`
				DependsOn []string `json:"depends_on"`
				Upstream  []string `json:"upstream"`
			} `json:"steps"`
		} `json:"workflow"`
	}
	if err := json.Unmarshal([]byte(out), &assembled); err != nil {
		t.Fatal(err)
	}
	if len(assembled.Workflow.Steps) != 3 {
		t.Fatalf("composed steps = %d, want 3", len(assembled.Workflow.Steps))
	}
	last := assembled.Workflow.Steps[2]
	if last.State != "release-deployment" || len(last.DependsOn) != 1 || last.DependsOn[0] != "synthesize" {
		t.Fatalf("composition did not link the namespaced block: %+v", last)
	}
	if len(last.Upstream) != 1 || last.Upstream[0] != "synthesis" {
		t.Fatalf("cross-block upstream was not preserved: %+v", last)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "run", "start", "--workflow", "composed-release", "--trust-workflow", "--json")
	if code != 0 {
		t.Fatalf("run start exit = %d\nstderr:\n%s", code, errOut)
	}
	var run runJSON
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatal(err)
	}
	if run.Status != "pending" || run.CurrentState != "synthesize" {
		t.Fatalf("after start = %s/%s, want pending/synthesize", run.Status, run.CurrentState)
	}
	code, out, errOut = runCLI(t, "--config", cfg, "run", "resume", run.ID, "--json")
	if code != 0 {
		t.Fatalf("first resume exit = %d\nstderr:\n%s", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatal(err)
	}
	if run.Status != "pending" || run.CurrentState != "release-deployment" {
		t.Fatalf("after first resume = %s/%s, want pending/release-deployment", run.Status, run.CurrentState)
	}
	code, out, errOut = runCLI(t, "--config", cfg, "run", "resume", run.ID, "--json")
	if code != 0 {
		t.Fatalf("second resume exit = %d\nstderr:\n%s", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatal(err)
	}
	if run.Status != "awaiting_approval" || run.CurrentState != "release-deployment" {
		t.Fatalf("protected composed step must be gated, got %s/%s", run.Status, run.CurrentState)
	}
	granted := decideApproval(t, cfg, pendingApprovalIDFromCLI(t, cfg), true, "tobi", "approved")
	if granted.Status != "pending" || granted.CurrentState != "release-deployment" {
		t.Fatalf("after pre-approval = %s/%s, want pending/release-deployment", granted.Status, granted.CurrentState)
	}
	code, out, errOut = runCLI(t, "--config", cfg, "run", "resume", run.ID, "--json")
	if code != 0 {
		t.Fatalf("final resume exit = %d\nstderr:\n%s", code, errOut)
	}
	var final runJSON
	if err := json.Unmarshal([]byte(out), &final); err != nil {
		t.Fatal(err)
	}
	if final.Status != "completed" || final.CurrentState != "completed" {
		t.Fatalf("after final resume = %s/%s, want completed/completed", final.Status, final.CurrentState)
	}
}

// TestWorkflowValidateRejectsInvalidDependencies confirms validation catches
// self, forward and unknown dependencies before any run can be created.
func TestWorkflowValidateRejectsInvalidDependencies(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	for _, tc := range []struct {
		name string
		dep  string
		want string
	}{
		{"self", "research", "must not reference itself"},
		{"forward", "second", "unknown or later step"},
		{"unknown", "missing", "unknown or later step"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Replace(threeStepWorkflow, "name: Research", "name: Research\n      dependsOn: ["+tc.dep+"]", 1)
			path := filepath.Join(t.TempDir(), "invalid.yaml")
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			code, _, errOut := runCLI(t, "--config", cfg, "workflow", "validate", path)
			if code == 0 || !strings.Contains(errOut, tc.want) {
				t.Fatalf("validate exit = %d, want %q:\n%s", code, tc.want, errOut)
			}
		})
	}
}

// TestWorkflowValidateJSONFailsOnInvalidDefinition proves --json keeps the
// machine-readable reason but still exits non-zero: an invalid definition
// must never look accepted to a script.
func TestWorkflowValidateJSONFailsOnInvalidDefinition(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	body := strings.Replace(threeStepWorkflow, "name: Research", "name: Research\n      dependsOn: [research]", 1)
	path := filepath.Join(t.TempDir(), "invalid.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runCLI(t, "--config", cfg, "workflow", "validate", path, "--json")
	if code == 0 {
		t.Fatalf("validate --json must exit non-zero for an invalid definition:\n%s", out)
	}
	var payload struct {
		Valid bool   `json:"valid"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	if payload.Valid || !strings.Contains(payload.Error, "must not reference itself") {
		t.Fatalf("payload = %+v, want valid=false with the dependency error", payload)
	}
}

// TestWorkflowValidateResolvesCompose proves `workflow validate` resolves
// compose blocks (an unknown reference fails) instead of only checking the
// schema of the file.
func TestWorkflowValidateResolvesCompose(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: broken-compose
  name: Broken Compose
  version: 1.0.0
spec:
  compose:
    - workflow: does-not-exist
`
	path := filepath.Join(dir, "broken.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runCLI(t, "--config", cfg, "workflow", "validate", path)
	if code == 0 {
		t.Fatal("validate must fail when a compose block cannot be resolved")
	}
	if !strings.Contains(errOut, "workflow not found") {
		t.Errorf("error must explain the unresolved block:\n%s", errOut)
	}
}

// TestWorkflowValidateComposedFile proves a composed file is validated against
// its expanded steps, including an upstream deliverable produced by an earlier
// block: the file is accepted with the assembled step count.
func TestWorkflowValidateComposedFile(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	producer := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: producer
  name: Producer
  version: 1.0.0
spec:
  steps:
    - id: research
      name: Research
      department: product
      deliverable:
        kind: research-notes
        format: markdown
      exitCriteria:
        - research captured
`
	consumer := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: consumer
  name: Consumer
  version: 1.0.0
spec:
  steps:
    - id: synthesize
      name: Synthesize
      department: design
      upstream: [research-notes]
      deliverable:
        kind: synthesis
        format: markdown
      exitCriteria:
        - synthesis captured
`
	composed := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: assembled
  name: Assembled
  version: 1.0.0
spec:
  compose:
    - workflow: producer
    - workflow: consumer
`
	for name, body := range map[string]string{
		"producer.yaml": producer, "consumer.yaml": consumer, "assembled.yaml": composed,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	code, out, errOut := runCLI(t, "--config", cfg, "workflow", "validate", filepath.Join(dir, "assembled.yaml"))
	if code != 0 {
		t.Fatalf("validate exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "composed workflow") || !strings.Contains(out, "2 steps") {
		t.Errorf("validate must report the assembled workflow:\n%s", out)
	}
}

// TestWorkflowValidateUserLibraryComposedFile proves a composed file living
// in the user library is not discovered twice (once as user, once as
// project), which would make every one of its references ambiguous.
func TestWorkflowValidateUserLibraryComposedFile(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	dir := filepath.Join(home, ".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	block := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: user-block
  name: User Block
  version: 1.0.0
spec:
  steps:
    - id: research
      name: Research
      department: product
      deliverable:
        kind: research-notes
        format: markdown
      exitCriteria:
        - research captured
`
	composed := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: user-composed
  name: User Composed
  version: 1.0.0
spec:
  compose:
    - workflow: user-block
`
	for name, body := range map[string]string{"block.yaml": block, "composed.yaml": composed} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	code, out, errOut := runCLI(t, "--config", cfg, "workflow", "validate", filepath.Join(dir, "composed.yaml"))
	if code != 0 {
		t.Fatalf("validate exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "1 steps") {
		t.Errorf("validate must report the assembled step count:\n%s", out)
	}
}

// TestRunStartProtectedActionRequiresPreApproval proves a deployment action
// is authorized before the agent runs: no task, no agent process and no
// deliverable exist while the approval is pending, and the approved step
// executes without a second post-hoc gate.
func TestRunStartProtectedActionRequiresPreApproval(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   string
		body string
	}{
		{
			name: "category derived from the id",
			id:   "deploy-derived",
			body: `
apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: deploy-derived
  name: Deploy Derived
  version: 1.0.0
spec:
  steps:
    - id: deployment
      name: Deployment
      department: engineering
      deliverable:
        kind: deployment-report
        format: markdown
      exitCriteria:
        - deployment report captured
      checks:
        - type: artifact_exists
          criterion: deployment report captured
`,
		},
		{
			name: "explicit category on a renamed step",
			id:   "deploy-explicit",
			body: `
apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: deploy-explicit
  name: Deploy Explicit
  version: 1.0.0
spec:
  steps:
    - id: ship-it
      name: Ship It
      department: engineering
      deliverable:
        kind: deployment-report
        format: markdown
      approval:
        required: false
        category: deployment
      exitCriteria:
        - deployment report captured
      checks:
        - type: artifact_exists
          criterion: deployment report captured
`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := tempEnv(t)
			marker := filepath.Join(t.TempDir(), "agent-ran")
			// The adapter probes `executable --version` when it is
			// initialized; only a real mission execution touches the
			// marker.
			script := fmt.Sprintf("if [ \"$1\" = \"--version\" ]; then echo fake-agent 1.0.0; exit 0; fi\ntouch %q\n%s", marker, fakeAgentScript)
			cfg := runFixtureConfig(t, home, script)
			if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
				t.Fatalf("init failed: %s", errOut)
			}
			dir := filepath.Join(".obelix", "workflows")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "protected.yaml"), []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}

			code, out, errOut := runCLI(t, "--config", cfg, "run", "start",
				"--workflow", tc.id, "--trust-workflow", "--json")
			if code != 0 {
				t.Fatalf("run start exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
			}
			var run runJSON
			if err := json.Unmarshal([]byte(out), &run); err != nil {
				t.Fatalf("invalid run json: %v\n%s", err, out)
			}
			if run.Status != "awaiting_approval" {
				t.Fatalf("run = %s, want awaiting_approval before the agent runs", run.Status)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Fatal("the agent must not run before the action approval is granted")
			}
			tasks := readTasks(t, cfg, run.ID)
			if len(tasks) != 0 {
				t.Fatalf("no task may exist before the action approval, got %d", len(tasks))
			}

			approvalID := pendingApprovalIDFromCLI(t, cfg)
			decided := decideApproval(t, cfg, approvalID, true, "tobi", "")
			if decided.Status != "pending" || decided.CurrentState != run.CurrentState {
				t.Fatalf("after pre-approval = %s/%s, want pending/%s", decided.Status, decided.CurrentState, run.CurrentState)
			}

			code, out, errOut = runCLI(t, "--config", cfg, "run", "resume", run.ID, "--json")
			if code != 0 {
				t.Fatalf("run resume exit = %d\nstderr:\n%s", code, errOut)
			}
			var final runJSON
			if err := json.Unmarshal([]byte(out), &final); err != nil {
				t.Fatalf("invalid run json: %v\n%s", err, out)
			}
			if _, err := os.Stat(marker); err != nil {
				t.Fatal("the approved step must execute the agent")
			}
			if final.Status != "completed" {
				t.Fatalf("run = %s, want completed after the single approved step", final.Status)
			}
			if code, out, errOut := runCLI(t, "--config", cfg, "approvals", "list", "--pending", "--json"); code != 0 {
				t.Fatalf("approvals list exit = %d\nstderr:\n%s", code, errOut)
			} else {
				var pending struct {
					Approvals []map[string]any `json:"approvals"`
				}
				if err := json.Unmarshal([]byte(out), &pending); err != nil {
					t.Fatalf("invalid approvals json: %v\n%s", err, out)
				}
				if len(pending.Approvals) != 0 {
					t.Fatalf("an approved action must not request a second gate:\n%s", out)
				}
			}
		})
	}
}

// TestRunStartPreApprovalDoesNotSkipHumanCriterion proves a pre-execution
// authorization cannot satisfy a later human gate. A protected deployment
// step whose criterion has no deterministic check must be authorized before
// the agent runs, then reviewed again once the deliverable exists.
func TestRunStartPreApprovalDoesNotSkipHumanCriterion(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: guarded-deploy
  name: Guarded Deploy
  version: 1.0.0
spec:
  steps:
    - id: deployment
      name: Deployment
      department: engineering
      deliverable:
        kind: deployment-report
        format: markdown
      approval:
        required: false
      exitCriteria:
        - a human must judge the deployment report
`
	if err := os.WriteFile(filepath.Join(dir, "guarded-deploy.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runCLI(t, "--config", cfg, "run", "start", "--workflow", "guarded-deploy", "--trust-workflow", "--json")
	if code != 0 {
		t.Fatalf("run start exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var run runJSON
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid run json: %v\n%s", err, out)
	}
	if run.Status != "awaiting_approval" {
		t.Fatalf("run = %s, want the pre-execution gate first", run.Status)
	}
	if tasks := readTasks(t, cfg, run.ID); len(tasks) != 0 {
		t.Fatalf("no task may exist before the action approval, got %d", len(tasks))
	}

	preID := pendingApprovalIDFromCLI(t, cfg)
	afterPre := decideApproval(t, cfg, preID, true, "tobi", "authorized")
	if afterPre.Status != "pending" || afterPre.CurrentState != run.CurrentState {
		t.Fatalf("after pre-approval = %s/%s, want pending/%s", afterPre.Status, afterPre.CurrentState, run.CurrentState)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "run", "resume", run.ID, "--json")
	if code != 0 {
		t.Fatalf("run resume exit = %d\nstderr:\n%s", code, errOut)
	}
	var resumed runJSON
	if err := json.Unmarshal([]byte(out), &resumed); err != nil {
		t.Fatalf("invalid resume json: %v\n%s", err, out)
	}
	if resumed.Status != "awaiting_approval" || resumed.CurrentState != "deployment" {
		t.Fatalf("pre-approval must not satisfy the human criterion, got %s/%s", resumed.Status, resumed.CurrentState)
	}

	postID := pendingApprovalIDFromCLI(t, cfg)
	final := decideApproval(t, cfg, postID, true, "tobi", "reviewed")
	if final.Status != "completed" || final.CurrentState != "completed" {
		t.Fatalf("after human review = %s/%s, want completed/completed", final.Status, final.CurrentState)
	}
}

// TestRunMixedGateRequiresBothApprovals is the F1 end-to-end regression: a
// step whose id claims a pre-execution action (deployment) and a different
// configured post category (architecture) must ask for both decisions. The
// deployment pre-approval must not stand in for the architecture review: the
// run cannot reach completed before the post-execution decision.
func TestRunMixedGateRequiresBothApprovals(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: mixed-gate
  name: Mixed Gate
  version: 1.0.0
spec:
  steps:
    - id: deployment-architecture
      name: Deployment Architecture
      department: engineering
      deliverable:
        kind: architecture
        format: markdown
      approval:
        required: false
      exitCriteria: [report captured]
      checks:
        - type: artifact_exists
          criterion: report captured
`
	if err := os.WriteFile(filepath.Join(dir, "mixed-gate.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	// Inspection already reports both gates.
	code, out, errOut := runCLI(t, "--config", cfg, "workflow", "show", "mixed-gate", "--json")
	if code != 0 {
		t.Fatalf("workflow show exit = %d\nstderr:\n%s", code, errOut)
	}
	var shown struct {
		EffectiveGates []struct {
			Step           string   `json:"step"`
			PreApproval    bool     `json:"pre_approval"`
			PostApproval   bool     `json:"post_approval"`
			PreCategories  []string `json:"pre_categories"`
			PostCategories []string `json:"post_categories"`
		} `json:"effective_gates"`
	}
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatalf("invalid show json: %v\n%s", err, out)
	}
	if len(shown.EffectiveGates) != 1 {
		t.Fatalf("effective_gates = %d, want 1", len(shown.EffectiveGates))
	}
	if g := shown.EffectiveGates[0]; !g.PreApproval || !g.PostApproval {
		t.Fatalf("inspection must report both gates: %+v", g)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "run", "start", "--workflow", "mixed-gate", "--trust-workflow", "--json")
	if code != 0 {
		t.Fatalf("run start exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var run runJSON
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid run json: %v\n%s", err, out)
	}
	if run.Status != "awaiting_approval" {
		t.Fatalf("run = %s, want the pre-execution gate first", run.Status)
	}
	if tasks := readTasks(t, cfg, run.ID); len(tasks) != 0 {
		t.Fatalf("no task may exist before the action approval, got %d", len(tasks))
	}

	preID := pendingApprovalIDFromCLI(t, cfg)
	afterPre := decideApproval(t, cfg, preID, true, "tobi", "authorized")
	if afterPre.Status != "pending" || afterPre.CurrentState != run.CurrentState {
		t.Fatalf("after pre-approval = %s/%s, want pending/%s", afterPre.Status, afterPre.CurrentState, run.CurrentState)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "run", "resume", run.ID, "--json")
	if code != 0 {
		t.Fatalf("run resume exit = %d\nstderr:\n%s", code, errOut)
	}
	var resumed runJSON
	if err := json.Unmarshal([]byte(out), &resumed); err != nil {
		t.Fatalf("invalid resume json: %v\n%s", err, out)
	}
	if resumed.Status != "awaiting_approval" || resumed.CurrentState != "deployment-architecture" {
		t.Fatalf("the deployment pre-approval must not satisfy the architecture review, got %s/%s",
			resumed.Status, resumed.CurrentState)
	}

	// The second decision is a distinct post-execution review of the
	// architecture deliverable, not a repeat of the action authorization.
	postID := pendingApprovalIDFromCLI(t, cfg)
	code, out, errOut = runCLI(t, "--config", cfg, "approvals", "show", postID, "--json")
	if code != 0 {
		t.Fatalf("approvals show exit = %d\nstderr:\n%s", code, errOut)
	}
	var post struct {
		Approval struct {
			Kind    string `json:"kind"`
			RunID   string `json:"run_id"`
			Status  string `json:"status"`
			Decided string `json:"decided_by"`
			Step    string `json:"step"`
		} `json:"approval"`
	}
	if err := json.Unmarshal([]byte(out), &post); err != nil {
		t.Fatalf("invalid approval json: %v\n%s", err, out)
	}
	if post.Approval.Kind != "workflow_step" || post.Approval.RunID != run.ID ||
		post.Approval.Step != "deployment-architecture" ||
		post.Approval.Status != "pending" || post.Approval.Decided != "" {
		t.Fatalf("post review = %+v, want a distinct pending workflow_step approval", post.Approval)
	}

	final := decideApproval(t, cfg, postID, true, "tobi", "architecture reviewed")
	if final.Status != "completed" || final.CurrentState != "completed" {
		t.Fatalf("after the architecture review = %s/%s, want completed/completed", final.Status, final.CurrentState)
	}
}

// TestRunMixedGateRejectsPostReview keeps the negative path honest: when the
// post-execution decision is a rejection, the run must not be left completed.
func TestRunMixedGateRejectsPostReview(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: mixed-reject
  name: Mixed Reject
  version: 1.0.0
spec:
  steps:
    - id: publishing-architecture
      name: Publishing Architecture
      department: engineering
      deliverable:
        kind: architecture
        format: markdown
      approval:
        required: false
      exitCriteria: [report captured]
      checks:
        - type: artifact_exists
          criterion: report captured
`
	if err := os.WriteFile(filepath.Join(dir, "mixed-reject.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runCLI(t, "--config", cfg, "run", "start", "--workflow", "mixed-reject", "--trust-workflow", "--json")
	if code != 0 {
		t.Fatalf("run start exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var run runJSON
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid run json: %v\n%s", err, out)
	}
	preID := pendingApprovalIDFromCLI(t, cfg)
	if after := decideApproval(t, cfg, preID, true, "tobi", "authorized"); after.Status != "pending" {
		t.Fatalf("after pre-approval status = %s, want pending", after.Status)
	}
	code, out, errOut = runCLI(t, "--config", cfg, "run", "resume", run.ID, "--json")
	if code != 0 {
		t.Fatalf("run resume exit = %d\nstderr:\n%s", code, errOut)
	}
	var resumed runJSON
	if err := json.Unmarshal([]byte(out), &resumed); err != nil {
		t.Fatalf("invalid resume json: %v\n%s", err, out)
	}
	if resumed.Status != "awaiting_approval" {
		t.Fatalf("resume = %s, want the architecture post review to be requested", resumed.Status)
	}
	postID := pendingApprovalIDFromCLI(t, cfg)
	rejected := decideApproval(t, cfg, postID, false, "tobi", "architecture is wrong")
	if rejected.Status == "completed" {
		t.Fatalf("a rejected architecture review must not complete the run: %+v", rejected)
	}
}

// TestApprovalsListRequiresActiveProject is the F2 regression: approvals are
// project-scoped, so the listing fails closed outside a project instead of
// falling back to every project's rows.
func TestApprovalsListRequiresActiveProject(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	projectA := t.TempDir()
	projectB := t.TempDir()

	t.Chdir(projectA)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init A failed: %s", errOut)
	}
	t.Chdir(projectB)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init B failed: %s", errOut)
	}

	t.Chdir(projectA)
	run := startDiscovery(t, cfg)
	approvalID := pendingApprovalIDFromCLI(t, cfg)

	// Project A lists exactly its own approval.
	code, out, errOut := runCLI(t, "--config", cfg, "approvals", "list", "--json")
	if code != 0 {
		t.Fatalf("approvals list in A exit = %d\nstderr:\n%s", code, errOut)
	}
	var listed struct {
		Approvals []struct {
			ID        string `json:"id"`
			ProjectID string `json:"project_id"`
			RunID     string `json:"run_id"`
		} `json:"approvals"`
	}
	if err := json.Unmarshal([]byte(out), &listed); err != nil {
		t.Fatalf("invalid approvals json: %v\n%s", err, out)
	}
	if len(listed.Approvals) != 1 || listed.Approvals[0].ID != approvalID || listed.Approvals[0].RunID != run.ID {
		t.Fatalf("A must list only its own approval: %+v", listed.Approvals)
	}
	projectAID := listed.Approvals[0].ProjectID

	// Project B sees none of A's approvals.
	t.Chdir(projectB)
	code, out, errOut = runCLI(t, "--config", cfg, "approvals", "list", "--json")
	if code != 0 {
		t.Fatalf("approvals list in B exit = %d\nstderr:\n%s", code, errOut)
	}
	if strings.Contains(out, approvalID) || strings.Contains(out, projectAID) {
		t.Errorf("B must not see A's approval:\n%s", out)
	}

	// Outside any project the command fails closed and prints no rows.
	outside := t.TempDir()
	t.Chdir(outside)
	code, out, errOut = runCLI(t, "--config", cfg, "approvals", "list", "--json")
	if code != 1 {
		t.Fatalf("approvals list outside a project exit = %d, want 1\nstdout:\n%s", code, out)
	}
	if strings.TrimSpace(out) != "" {
		t.Errorf("the failing listing must print no approval rows:\n%s", out)
	}
	if !strings.Contains(errOut, "workspace not initialized") {
		t.Errorf("stderr must explain the missing project context:\n%s", errOut)
	}
	for _, forbidden := range []string{approvalID, projectAID, run.ID, "subject"} {
		if strings.Contains(errOut, forbidden) {
			t.Errorf("the failure must not disclose %q:\n%s", forbidden, errOut)
		}
	}
}

// readTasks returns the task rows of a run, decoded from `run show --json`.
func readTasks(t *testing.T, cfg, runID string) []map[string]any {
	t.Helper()
	code, out, errOut := runCLI(t, "--config", cfg, "run", "show", runID, "--json")
	if code != 0 {
		t.Fatalf("run show exit = %d\nstderr:\n%s", code, errOut)
	}
	var payload struct {
		Tasks []map[string]any `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("invalid run show json: %v\n%s", err, out)
	}
	return payload.Tasks
}

// TestRunAndApprovalCommandsAreProjectScoped proves inspection and mutation
// commands resolve the resource inside the active project: an identifier from
// another project is reported exactly like a missing one, reveals nothing
// about the foreign record and mutates nothing.
func TestRunAndApprovalCommandsAreProjectScoped(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	projectA := t.TempDir()
	projectB := t.TempDir()

	t.Chdir(projectA)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init A failed: %s", errOut)
	}
	t.Chdir(projectB)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init B failed: %s", errOut)
	}

	// A real run and its pending approval belong to project A.
	t.Chdir(projectA)
	run := startDiscovery(t, cfg)
	approvalID := pendingApprovalIDFromCLI(t, cfg)

	// From project B every foreign identifier must look like a plain miss.
	t.Chdir(projectB)
	assertNotFound := func(args []string, want string) {
		t.Helper()
		code, out, errOut := runCLI(t, append([]string{"--config", cfg}, args...)...)
		if code != 1 {
			t.Fatalf("%v exit = %d, want 1\nstdout:\n%s\nstderr:\n%s", args, code, out, errOut)
		}
		if strings.TrimSpace(errOut) != want {
			t.Errorf("%v stderr = %q, want %q", args, strings.TrimSpace(errOut), want)
		}
	}
	assertNotFound([]string{"run", "show", run.ID}, fmt.Sprintf("obelix: not found: run %q", run.ID))
	assertNotFound([]string{"run", "show", "run_does_not_exist"}, `obelix: not found: run "run_does_not_exist"`)
	assertNotFound([]string{"run", "cancel", run.ID}, fmt.Sprintf("obelix: not found: run %q", run.ID))
	assertNotFound([]string{"approvals", "show", approvalID}, fmt.Sprintf("obelix: not found: approval %q", approvalID))
	assertNotFound([]string{"approvals", "show", "apr_does_not_exist"}, `obelix: not found: approval "apr_does_not_exist"`)
	assertNotFound([]string{"approvals", "approve", approvalID}, fmt.Sprintf("obelix: not found: approval %q", approvalID))
	assertNotFound([]string{"approvals", "reject", approvalID, "--note", "no"}, fmt.Sprintf("obelix: not found: approval %q", approvalID))

	// The foreign commands left the run and approval untouched.
	t.Chdir(projectA)
	code, out, errOut := runCLI(t, "--config", cfg, "run", "show", run.ID, "--json")
	if code != 0 {
		t.Fatalf("run show in owner project exit = %d\nstderr:\n%s", code, errOut)
	}
	var shown struct {
		Run struct {
			Status       string `json:"status"`
			CurrentState string `json:"current_state"`
		} `json:"run"`
	}
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatalf("invalid run show json: %v\n%s", err, out)
	}
	if shown.Run.Status != "awaiting_approval" || shown.Run.CurrentState != "discovery" {
		t.Errorf("foreign commands must not mutate the run: %s/%s", shown.Run.Status, shown.Run.CurrentState)
	}
	code, out, errOut = runCLI(t, "--config", cfg, "approvals", "show", approvalID, "--json")
	if code != 0 {
		t.Fatalf("approvals show in owner project exit = %d\nstderr:\n%s", code, errOut)
	}
	var ap struct {
		Approval struct {
			Status    string `json:"status"`
			DecidedBy string `json:"decided_by"`
		} `json:"approval"`
	}
	if err := json.Unmarshal([]byte(out), &ap); err != nil {
		t.Fatalf("invalid approval json: %v\n%s", err, out)
	}
	if ap.Approval.Status != "pending" || ap.Approval.DecidedBy != "" {
		t.Errorf("foreign decisions must not mutate the approval: %+v", ap.Approval)
	}
}

// effectiveGatesWorkflow exercises all three effective gate kinds in one
// declaration: a declared post-execution approval, a fixed pre-execution
// protected action, and an exit criterion only a human can verify.
const effectiveGatesWorkflow = `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: gated-review
  name: Gated Review
  version: 1.0.0
spec:
  steps:
    - id: discovery
      name: Discovery
      department: executive
      deliverable:
        kind: brief
        format: markdown
      approval:
        required: true
      exitCriteria: [brief captured]
      checks:
        - type: artifact_exists
          criterion: brief captured
    - id: deployment
      name: Deployment
      department: engineering
      deliverable:
        kind: deployment-report
        format: markdown
      approval:
        required: false
      exitCriteria: [deployment documented]
      checks:
        - type: artifact_exists
          criterion: deployment documented
    - id: human-signoff
      name: Human sign-off
      department: product
      deliverable:
        kind: signoff
        format: markdown
      approval:
        required: false
      exitCriteria:
        - a human must judge the result
`

func writeEffectiveGatesWorkflow(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gated-review.yaml"), []byte(effectiveGatesWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestWorkflowShowDisplaysEffectiveGates proves show, inspect and compose
// display the gates the engine actually enforces, with their timing and
// reason, in both human and JSON output.
func TestWorkflowShowDisplaysEffectiveGates(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	writeEffectiveGatesWorkflow(t)

	// Human output.
	code, out, errOut := runCLI(t, "--config", cfg, "workflow", "show", "gated-review")
	if code != 0 {
		t.Fatalf("workflow show exit = %d\nstderr:\n%s", code, errOut)
	}
	for _, want := range []string{
		`[gates: post-review (declared)]`,
		`[gates: pre-approval (protected action "deployment")]`,
		`[gates: post-review (unchecked criterion "a human must judge the result")]`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("workflow show must display %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, `[approval required]`) {
		t.Errorf("the raw declaration marker must not replace effective gates:\n%s", out)
	}

	// JSON output.
	code, out, errOut = runCLI(t, "--config", cfg, "workflow", "show", "gated-review", "--json")
	if code != 0 {
		t.Fatalf("workflow show --json exit = %d\nstderr:\n%s", code, errOut)
	}
	var shown struct {
		EffectiveGates []struct {
			Step          string `json:"step"`
			PreApproval   bool   `json:"pre_approval"`
			PostApproval  bool   `json:"post_approval"`
			Declared      bool   `json:"declared_approval"`
			EffectiveGate []struct {
				Phase     string `json:"phase"`
				Source    string `json:"source"`
				Category  string `json:"category"`
				Criterion string `json:"criterion"`
			} `json:"gates"`
		} `json:"effective_gates"`
	}
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatalf("invalid show json: %v\n%s", err, out)
	}
	if len(shown.EffectiveGates) != 3 {
		t.Fatalf("effective_gates = %d, want 3", len(shown.EffectiveGates))
	}
	if g := shown.EffectiveGates[0]; g.Step != "discovery" || !g.Declared || !g.PostApproval || g.PreApproval {
		t.Errorf("discovery gates = %+v", g)
	}
	if g := shown.EffectiveGates[1]; g.Step != "deployment" || !g.PreApproval || g.PostApproval {
		t.Errorf("deployment gates = %+v, want pre-approval only", g)
	} else if len(g.EffectiveGate) != 1 || g.EffectiveGate[0].Phase != "pre_execution" ||
		g.EffectiveGate[0].Source != "protected_action" || g.EffectiveGate[0].Category != "deployment" {
		t.Errorf("deployment gate detail = %+v", g.EffectiveGate)
	}
	if g := shown.EffectiveGates[2]; g.Step != "human-signoff" || !g.PostApproval {
		t.Errorf("human sign-off gates = %+v", g)
	} else if len(g.EffectiveGate) != 1 || g.EffectiveGate[0].Source != "unchecked_criterion" ||
		g.EffectiveGate[0].Criterion != "a human must judge the result" {
		t.Errorf("human sign-off gate detail = %+v", g.EffectiveGate)
	}

	// Inspect uses the same policy.
	code, out, errOut = runCLI(t, "--config", cfg, "workflow", "inspect", "gated-review")
	if code != 0 {
		t.Fatalf("workflow inspect exit = %d\nstderr:\n%s", code, errOut)
	}
	for _, want := range []string{
		`post-review (declared)`,
		`pre-approval (protected action "deployment")`,
		`post-review (unchecked criterion "a human must judge the result")`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("workflow inspect must display %q:\n%s", want, out)
		}
	}
	code, out, errOut = runCLI(t, "--config", cfg, "workflow", "inspect", "gated-review", "--json")
	if code != 0 {
		t.Fatalf("workflow inspect --json exit = %d\nstderr:\n%s", code, errOut)
	}
	if !strings.Contains(out, `"effective_gates"`) || !strings.Contains(out, `"pre_execution"`) {
		t.Errorf("inspect JSON must expose effective gates:\n%s", out)
	}

	// --raw stays declaration-only: no effective gates are added.
	code, out, errOut = runCLI(t, "--config", cfg, "workflow", "show", "gated-review", "--raw", "--json")
	if code != 0 {
		t.Fatalf("workflow show --raw exit = %d\nstderr:\n%s", code, errOut)
	}
	if strings.Contains(out, "effective_gates") || strings.Contains(out, "post-review") {
		t.Errorf("show --raw must remain the declaration only:\n%s", out)
	}

	// Inspection is read-only: no approval and no run appears.
	code, out, errOut = runCLI(t, "--config", cfg, "approvals", "list", "--json")
	if code != 0 {
		t.Fatalf("approvals list exit = %d\n%s", code, errOut)
	}
	if !strings.Contains(out, `"approvals": null`) && !strings.Contains(out, `"approvals": []`) {
		t.Errorf("inspection must not create approvals:\n%s", out)
	}
	code, out, errOut = runCLI(t, "--config", cfg, "run", "list", "--json")
	if code != 0 {
		t.Fatalf("run list exit = %d\n%s", code, errOut)
	}
	if !strings.Contains(out, `"runs": null`) && !strings.Contains(out, `"runs": []`) {
		t.Errorf("inspection must not create runs:\n%s", out)
	}
}

// TestWorkflowComposeReportsAllNamespacedCategories is the F6 composition
// case: namespacing rewrites the step id, and the policy is evaluated on the
// final step, so both the namespaced id-derived category and the explicit one
// are reported in one review.
func TestWorkflowComposeReportsAllNamespacedCategories(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"multi-producer.yaml": `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: multi-producer
  name: Multi Producer
  version: 1.0.0
spec:
  steps:
    - id: architecture
      name: Architecture
      department: engineering
      deliverable:
        kind: architecture
        format: markdown
      approval:
        required: false
        category: scope_changes
      exitCriteria: [architecture captured]
      checks:
        - type: artifact_exists
          criterion: architecture captured
`,
		"multi-composed.yaml": `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: multi-composed
  name: Multi Composed
  version: 1.0.0
spec:
  compose:
    - workflow: multi-producer
      namespace: design
`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	code, out, errOut := runCLI(t, "--config", cfg, "workflow", "compose", "multi-composed")
	if code != 0 {
		t.Fatalf("compose exit = %d\nstderr:\n%s", code, errOut)
	}
	if !strings.Contains(out, `design-architecture`) ||
		!strings.Contains(out, `protected categories "architecture", "scope_changes"`) {
		t.Errorf("compose must report every post-composition category of the namespaced step:\n%s", out)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "workflow", "compose", "multi-composed", "--json")
	if code != 0 {
		t.Fatalf("compose --json exit = %d\nstderr:\n%s", code, errOut)
	}
	var payload struct {
		EffectiveGates []struct {
			Step           string   `json:"step"`
			PostCategories []string `json:"post_categories"`
			Gates          []struct {
				Phase      string   `json:"phase"`
				Source     string   `json:"source"`
				Categories []string `json:"categories"`
			} `json:"gates"`
		} `json:"effective_gates"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("invalid compose json: %v\n%s", err, out)
	}
	if len(payload.EffectiveGates) != 1 {
		t.Fatalf("effective_gates = %d, want 1", len(payload.EffectiveGates))
	}
	g := payload.EffectiveGates[0]
	if g.Step != "design-architecture" {
		t.Errorf("step = %q, want the namespaced id", g.Step)
	}
	if len(g.PostCategories) != 2 || g.PostCategories[0] != "architecture" || g.PostCategories[1] != "scope_changes" {
		t.Errorf("post_categories = %v, want [architecture scope_changes]", g.PostCategories)
	}
	if len(g.Gates) != 1 || g.Gates[0].Phase != "post_execution" || g.Gates[0].Source != "protected_category" {
		t.Fatalf("gates = %+v, want one post-execution review covering both categories", g.Gates)
	}
	if len(g.Gates[0].Categories) != 2 {
		t.Errorf("gate categories = %v, want both", g.Gates[0].Categories)
	}
}

// TestWorkflowComposeDisplaysPostCompositionGates proves compose displays the
// gates of the final namespaced steps, not the declarations of the blocks:
// release-deployment is a protected action and release-architecture is a
// configured protected category.
func TestWorkflowComposeDisplaysPostCompositionGates(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, _, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	producer := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: compose-producer
  name: Producer
  version: 1.0.0
spec:
  steps:
    - id: architecture
      name: Architecture
      department: engineering
      deliverable:
        kind: architecture
        format: markdown
      approval:
        required: false
      exitCriteria: [architecture captured]
      checks:
        - type: artifact_exists
          criterion: architecture captured
`
	consumer := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: compose-consumer
  name: Consumer
  version: 1.0.0
spec:
  steps:
    - id: deployment
      name: Deployment
      department: engineering
      upstream: [architecture]
      deliverable:
        kind: deployment-report
        format: markdown
      approval:
        required: false
      exitCriteria: [deployment documented]
      checks:
        - type: artifact_exists
          criterion: deployment documented
`
	composed := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: compose-release
  name: Compose Release
  version: 1.0.0
spec:
  compose:
    - workflow: compose-producer
      namespace: design
    - workflow: compose-consumer
      namespace: release
`
	for name, body := range map[string]string{
		"producer.yaml": producer, "consumer.yaml": consumer, "composed.yaml": composed,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	code, out, errOut := runCLI(t, "--config", cfg, "workflow", "compose", "compose-release")
	if code != 0 {
		t.Fatalf("compose exit = %d\nstderr:\n%s", code, errOut)
	}
	if !strings.Contains(out, `design-architecture`) ||
		!strings.Contains(out, `[gates: post-review (protected category "architecture")]`) {
		t.Errorf("compose must show the post-composition architecture gate:\n%s", out)
	}
	if !strings.Contains(out, `release-deployment`) ||
		!strings.Contains(out, `[gates: pre-approval (protected action "deployment")]`) {
		t.Errorf("compose must show the namespaced deployment gate:\n%s", out)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "workflow", "compose", "compose-release", "--json")
	if code != 0 {
		t.Fatalf("compose --json exit = %d\nstderr:\n%s", code, errOut)
	}
	var payload struct {
		EffectiveGates []struct {
			Step  string `json:"step"`
			Gates []struct {
				Phase    string `json:"phase"`
				Source   string `json:"source"`
				Category string `json:"category"`
			} `json:"gates"`
		} `json:"effective_gates"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("invalid compose json: %v\n%s", err, out)
	}
	if len(payload.EffectiveGates) != 2 {
		t.Fatalf("effective_gates = %d, want 2", len(payload.EffectiveGates))
	}
	first := payload.EffectiveGates[0]
	if first.Step != "design-architecture" || len(first.Gates) != 1 ||
		first.Gates[0].Phase != "post_execution" || first.Gates[0].Source != "protected_category" {
		t.Errorf("architecture gates = %+v", first)
	}
	second := payload.EffectiveGates[1]
	if second.Step != "release-deployment" || len(second.Gates) != 1 ||
		second.Gates[0].Phase != "pre_execution" || second.Gates[0].Source != "protected_action" {
		t.Errorf("deployment gates = %+v", second)
	}
}
