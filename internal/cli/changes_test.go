package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// developmentWorkflow is a single Development step: the only step that runs
// in an isolated workspace.
const developmentWorkflow = `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: build-feature
  name: Build Feature
  version: 1.0.0
  description: A single development step.
spec:
  inputs:
    - name: goal
      type: string
      required: true
  steps:
    - id: development
      name: Development
      department: engineering
      skill:
        name: plan-eng-review
        required: false
      deliverable:
        kind: implementation
        format: markdown
      exitCriteria:
        - implementation complete
      checks:
        - type: markdown_sections
          criterion: implementation complete
          required:
            - Implementation
`

const workspaceAgentScript = `if [ "$1" = "--version" ]; then echo fake-agent 1.0; exit 0; fi
cat >/dev/null
printf '## Implementation\n\nfunc main() {}\n'
printf 'package main\n\nfunc main() {}\n' > implementation.txt
`

func TestDevelopmentRunsInWorkspaceAndCapturesChangeSet(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	dir := filepath.Join(".obelix", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "build-feature.yaml"), []byte(developmentWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runCLI(t, "--config", cfg, "run", "start", "--workflow", "build-feature", "--trust-workflow", "--goal", "build it", "--json")
	if code != 0 {
		t.Fatalf("run start exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var run runJSON
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid run json: %v\n%s", err, out)
	}
	if run.Status != "completed" {
		t.Fatalf("run status = %q, error = %q", run.Status, run.Error)
	}

	// The agent worked in the isolated copy, never in the project root.
	if _, err := os.Stat("implementation.txt"); !os.IsNotExist(err) {
		t.Fatal("the agent wrote directly into the project root")
	}

	code, out, errOut = runCLI(t, "--config", cfg, "changes", "list", "--json")
	if code != 0 {
		t.Fatalf("changes list exit = %d\nstderr:\n%s", code, errOut)
	}
	var listing struct {
		ChangeSets []struct {
			ID            string `json:"id"`
			Step          string `json:"step"`
			Status        string `json:"status"`
			FilesAdded    int    `json:"files_added"`
			FilesModified int    `json:"files_modified"`
		} `json:"change_sets"`
	}
	if err := json.Unmarshal([]byte(out), &listing); err != nil {
		t.Fatalf("invalid changes json: %v\n%s", err, out)
	}
	if len(listing.ChangeSets) != 1 {
		t.Fatalf("change sets = %+v", listing.ChangeSets)
	}
	cs := listing.ChangeSets[0]
	if cs.Step != "development" || cs.Status != "verified" || cs.FilesAdded != 1 {
		t.Fatalf("change set = %+v", cs)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "changes", "show", cs.ID, "--json")
	if code != 0 {
		t.Fatalf("changes show exit = %d\nstderr:\n%s", code, errOut)
	}
	var shown struct {
		Files []struct {
			Path   string `json:"path"`
			Status string `json:"status"`
			Patch  string `json:"patch"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatalf("invalid change set json: %v\n%s", err, out)
	}
	if len(shown.Files) != 1 || shown.Files[0].Path != "implementation.txt" || shown.Files[0].Status != "created" {
		t.Fatalf("files = %+v", shown.Files)
	}
	if !strings.Contains(shown.Files[0].Patch, "+func main()") {
		t.Errorf("patch = %q", shown.Files[0].Patch)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "changes", "verify", cs.ID)
	if code != 0 {
		t.Fatalf("changes verify exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}

	exportDir := t.TempDir()
	code, out, errOut = runCLI(t, "--config", cfg, "changes", "export", cs.ID, "--dir", exportDir)
	if code != 0 {
		t.Fatalf("changes export exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	exported, err := os.ReadFile(filepath.Join(exportDir, "files", "implementation.txt"))
	if err != nil {
		t.Fatalf("exported file: %v", err)
	}
	if !strings.Contains(string(exported), "func main()") {
		t.Errorf("exported content = %q", exported)
	}
	if _, err := os.Stat(filepath.Join(exportDir, "patch.diff")); err != nil {
		t.Errorf("patch not exported: %v", err)
	}

	// SUBQ-05: the export must be a faithful round trip of the stored
	// change set, not just a copy of the working files.
	manifestData, err := os.ReadFile(filepath.Join(exportDir, "manifest.json"))
	if err != nil {
		t.Fatalf("manifest not exported: %v", err)
	}
	var manifest struct {
		WorkspaceID  string `json:"workspace_id"`
		Mode         string `json:"mode"`
		Patch        string `json:"patch"`
		PatchSHA256  string `json:"patch_sha256"`
		BaselineHash string `json:"baseline_hash"`
		AfterHash    string `json:"after_hash"`
		Added        []struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
			Size   int64  `json:"size"`
		} `json:"added"`
	}
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		t.Fatalf("invalid manifest: %v\n%s", err, manifestData)
	}
	if manifest.WorkspaceID == "" || manifest.Mode != "copy" {
		t.Errorf("manifest workspace identity lost: %+v", manifest)
	}
	if manifest.BaselineHash == "" || manifest.AfterHash == "" {
		t.Errorf("manifest inventory hashes lost: %+v", manifest)
	}
	sum := sha256.Sum256([]byte(manifest.Patch))
	if manifest.PatchSHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("manifest patch hash does not match its patch")
	}
	if !strings.Contains(manifest.Patch, "+func main()") {
		t.Errorf("manifest patch lost the change: %q", manifest.Patch)
	}
	if len(manifest.Added) != 1 || manifest.Added[0].Path != "implementation.txt" ||
		manifest.Added[0].SHA256 == "" || manifest.Added[0].Size == 0 {
		t.Errorf("manifest changed-file metadata lost: %+v", manifest.Added)
	}
}

func TestChangesRejectForeignProjectChangeSet(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	code, _, errOut := runCLI(t, "--config", cfg, "changes", "show", "chs_missing")
	if code != 1 || !strings.Contains(errOut, "not found") {
		t.Fatalf("missing change set: exit=%d stderr=%s", code, errOut)
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func TestDevelopmentRefusesDirtyRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	home := tempEnv(t)
	if err := os.WriteFile("README.md", []byte("initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, ".", "init", "-q")
	gitIn(t, ".", "add", "README.md")
	gitIn(t, ".", "commit", "-q", "-m", "initial")

	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	if err := os.MkdirAll(filepath.Join(".obelix", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(".obelix", "workflows", "build-feature.yaml"), []byte(developmentWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}
	// Uncommitted user work must be refused, never moved or stashed.
	if err := os.WriteFile("README.md", []byte("my uncommitted work\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runCLI(t, "--config", cfg, "run", "start", "--workflow", "build-feature", "--trust-workflow", "--goal", "build it", "--json")
	if code != 0 {
		t.Fatalf("run start exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var run runJSON
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid run json: %v\n%s", err, out)
	}
	if run.Status != "failed" || !strings.Contains(run.Error, "uncommitted changes") {
		t.Fatalf("run = %+v", run)
	}
	if data, err := os.ReadFile("README.md"); err != nil || string(data) != "my uncommitted work\n" {
		t.Fatalf("uncommitted work was altered: %q, %v", data, err)
	}
}
