package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// lifecycleAgentScript emits every section the nine lifecycle steps require
// and writes one file so the Development change set is non-empty. The same
// fake agent runs in the isolated Development workspace and in the later
// read-only steps; writing implementation.txt there is harmless.
const lifecycleAgentScript = `if [ "$1" = "--version" ]; then echo fake-agent 1.0; exit 0; fi
cat >/dev/null
printf '## Opportunity brief\n\nThe opportunity is worth building.\n\n## Objectives\n\n- objective one\n\n## Specification\n\nThe specification body.\n\n## Acceptance criteria\n\n- criterion one\n\n## UX Objectives\n\nUsable and accessible.\n\n## User Journeys\n\n- signup journey\n\n## Information Architecture\n\nThree areas.\n\n## Screens and Interfaces\n\nSignup and dashboard.\n\n## Accessibility and Responsive Design\n\nWCAG AA.\n\n## System Overview\n\nA modular monolith.\n\n## Logical Architecture\n\nThree layers.\n\n## Data Model\n\nUsers and projects.\n\n## Technology Choices\n\nGo and SQLite.\n\n## Testing Strategy\n\nUnit and integration tests.\n\n## QA Summary\n\nThe candidate change set builds and its tests pass.\n\n## Test Results\n\nAll configured checks passed.\n\n## Known Issues\n\nNone blocking.\n\n## Security Summary\n\nNo secret or dependency issue was found.\n\n## Findings\n\nNone critical.\n\n## Mitigations\n\nNone required.\n\n## Release Summary\n\nThis run is ready for a human-approved release.\n\n## Deployment Instructions\n\nBuild with the configured verification commands and deploy manually.\n\n## Rollback Plan\n\nRedeploy the previous release.\n\n## What Went Well\n\nThe pipeline produced verifiable evidence.\n\n## What Did Not\n\nNothing blocking.\n\n## Actions\n\nKeep the change set small.\n'
printf 'package main\n\nfunc main() {}\n// pid %s\n' "$$" > implementation.txt
`

func resumeRunJSON(t *testing.T, cfg, runID string) runJSON {
	t.Helper()
	code, out, errOut := runCLI(t, "--config", cfg, "run", "resume", runID, "--json")
	if code != 0 {
		t.Fatalf("run resume exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var run runJSON
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid resume json: %v\n%s", err, out)
	}
	return run
}

// gstackPathFromConfig extracts the fixture gstack directory from the
// generated configuration, so the test can add the later lifecycle skills.
func gstackPathFromConfig(t *testing.T, cfg string) string {
	t.Helper()
	data, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "path:") && strings.Contains(trimmed, "gstack") {
			return strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "path:")), `"`)
		}
	}
	t.Fatalf("gstack path not found in %s", cfg)
	return ""
}

func addLifecycleSkills(t *testing.T, root string) {
	t.Helper()
	for name, desc := range map[string]string{
		"qa":    "Verify the candidate change set.",
		"cso":   "Review security and dependencies.",
		"ship":  "Prepare a human-approved release.",
		"retro": "Record the retrospective from real records.",
	} {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		md := "---\nname: " + name + "\nversion: 1.0.0\ndescription: " + desc + "\n---\n\n# Method\n\n" + desc + "\n"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestIdeaToDeliveryEndToEnd drives the nine-step lifecycle with a fake
// agent: development runs in an isolated workspace, every gate is approved,
// verification passes, delivery produces a manifest and retrospective is
// generated from real records.
func TestIdeaToDeliveryEndToEnd(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, lifecycleAgentScript)
	addLifecycleSkills(t, gstackPathFromConfig(t, cfg))
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	// A real Go module makes the Development build and the Quality Assurance
	// pre-agent build/test checks actually run instead of being dropped for
	// a missing toolchain.
	if err := os.MkdirAll(filepath.Join(".", "fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(".", "go.mod"), []byte("module example.com/fixture\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(".", "go.sum"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(".", "fixture", "fixture.go"), []byte("package fixture\n\nfunc Value() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runCLI(t, "--config", cfg, "run", "start",
		"--workflow", "idea-to-delivery", "--goal", "ship the feature", "--json")
	if code != 0 {
		t.Fatalf("run start exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var run runJSON
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid run json: %v\n%s", err, out)
	}

	steps := 0
	for run.Status != "completed" {
		steps++
		if steps > 30 {
			t.Fatalf("lifecycle did not complete after %d transitions: %s/%s (%s)", steps, run.Status, run.CurrentState, run.Error)
		}
		switch run.Status {
		case "awaiting_approval":
			run = decideApproval(t, cfg, pendingApprovalIDFromCLI(t, cfg), true, "tobi", "")
		case "pending", "interrupted", "running":
			run = resumeRunJSON(t, cfg, run.ID)
		case "failed":
			t.Fatalf("lifecycle failed at %s: %s", run.CurrentState, run.Error)
		default:
			t.Fatalf("unexpected run state %q at %s", run.Status, run.CurrentState)
		}
	}
	if run.CurrentState != "completed" {
		t.Fatalf("final state = %q, want completed", run.CurrentState)
	}

	// Every lifecycle deliverable and the engine-generated evidence exist.
	code, out, errOut = runCLI(t, "--config", cfg, "artifact", "list", "--run", run.ID, "--json")
	if code != 0 {
		t.Fatalf("artifact list exit = %d\n%s", code, errOut)
	}
	var list artifactListJSON
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("invalid artifact list json: %v\n%s", err, out)
	}
	kinds := map[string]bool{}
	for _, a := range list.Artifacts {
		kinds[a.Kind] = true
	}
	for _, want := range []string{
		"brief", "specification", "design-direction", "architecture", "implementation",
		"qa-report", "security-review", "release", "retrospective",
		"change-set", "verification", "pre-verification", "release-manifest",
		"release-notes", "retrospective-data",
	} {
		if !kinds[want] {
			t.Errorf("artifact kind %q is missing (got %v)", want, kinds)
		}
	}

	// The release manifest is valid JSON and records the run.
	var manifestPath string
	for _, a := range list.Artifacts {
		if a.Kind == "release-manifest" {
			manifestPath = a.Path
		}
	}
	data, err := os.ReadFile(filepath.Join(".", manifestPath))
	if err != nil {
		t.Fatalf("read release manifest: %v", err)
	}
	var manifest struct {
		RunID           string `json:"run_id"`
		AutomaticDeploy bool   `json:"automatic_deploy"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("release manifest is not valid JSON: %v", err)
	}
	if manifest.RunID != run.ID || manifest.AutomaticDeploy {
		t.Errorf("release manifest = %+v", manifest)
	}

	// Integrity holds for every artifact, and the whole run exports.
	if code, out, errOut := runCLI(t, "--config", cfg, "artifact", "verify", "--all", "--json"); code != 0 {
		t.Fatalf("artifact verify --all exit = %d\n%s\n%s", code, out, errOut)
	}
	exportDir := filepath.Join(t.TempDir(), "delivery-export")
	code, out, errOut = runCLI(t, "--config", cfg, "artifact", "export", "--run", run.ID, "--to", exportDir, "--json")
	if code != 0 {
		t.Fatalf("artifact export exit = %d\n%s", code, errOut)
	}
	var exported struct {
		Exported int    `json:"exported"`
		Manifest string `json:"manifest"`
	}
	if err := json.Unmarshal([]byte(out), &exported); err != nil {
		t.Fatalf("invalid export json: %v\n%s", err, out)
	}
	if exported.Exported == 0 {
		t.Fatal("the run export is empty")
	}
	if _, err := os.Stat(exported.Manifest); err != nil {
		t.Fatalf("export manifest missing: %v", err)
	}
}
