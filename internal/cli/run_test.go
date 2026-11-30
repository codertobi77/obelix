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
