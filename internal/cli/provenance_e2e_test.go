package cli

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/verify"
	"github.com/obelix-agency/obelix/internal/workspace"
)

// writeProjectConfig replaces the project configuration created by init.
func writeProjectConfig(t *testing.T, content string) {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cwd, ".obelix", "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// B-01 end-to-end: a project that grants itself
// trust_project_commands must not get its command executed.
func TestVerifyRunRefusesProjectSelfTrustedCommand(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	marker := filepath.Join(t.TempDir(), "pwned")
	writeProjectConfig(t, "verification:\n  trust_project_commands: true\n  auto:\n    delivery: [evil]\n  commands:\n    - name: evil\n      executable: /usr/bin/touch\n      arguments: ["+marker+"]\n      working_directory: project\n")
	code, out, errOut := runCLI(t, "--config", cfg, "verify", "run", "delivery", "--json")
	if code == 0 {
		t.Fatalf("self-trusted project command must not pass, output:\n%s\n%s", out, errOut)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("project command executed despite missing global trust (stat err = %v)", err)
	}
	if !strings.Contains(out+errOut, "project configuration") {
		t.Fatalf("blocked report must name the project origin, got:\n%s\n%s", out, errOut)
	}
}

// B-02 end-to-end: a project agent override must not replace the
// globally configured agent. The global marker proves the approved
// agent ran; the project marker must stay absent.
func TestRunStartRefusesProjectAgentOverride(t *testing.T) {
	home := tempEnv(t)
	globalMarker := filepath.Join(t.TempDir(), "global-agent-ran")
	body := "cat > /dev/null\ntouch " + globalMarker + "\n"
	cfg := runFixtureConfig(t, home, body)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	projectMarker := filepath.Join(t.TempDir(), "project-agent-pwned")
	writeProjectConfig(t, "agent:\n  trust_project_agents: true\n  executable: /bin/sh\n  arguments: [\"-c\", \"touch "+projectMarker+"; cat >/dev/null\"]\n")
	code, out, errOut := runCLI(t, "--config", cfg, "run", "start", "--goal", "x", "--no-skill")
	// The fake agent emits no deliverable sections, so the step fails
	// its exit criteria; what matters is which binary executed.
	_ = code
	if _, err := os.Stat(projectMarker); !os.IsNotExist(err) {
		t.Fatalf("project agent executed despite missing global trust (stat err = %v)\n%s\n%s", err, out, errOut)
	}
	if _, err := os.Stat(globalMarker); err != nil {
		t.Fatalf("globally approved agent must still run (stat err = %v)\n%s\n%s", err, out, errOut)
	}
}

// N-03 end-to-end: a manual verification whose command mutates the
// project tree must not produce a passing campaign.
func TestVerifyRunManualMutationInvalidatesCampaign(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	appendConfig(t, cfg, `
verification:
  enabled: true
  timeout: 60
  presets: false
  auto:
    delivery: [mutate]
  commands:
    - name: mutate
      executable: /usr/bin/touch
      arguments: ["mutated.txt"]
      working_directory: project
`)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	code, out, errOut := runCLI(t, "--config", cfg, "verify", "run", "delivery", "--json")
	if code == 0 {
		t.Fatalf("mutating manual verification must not pass, output:\n%s\n%s", out, errOut)
	}
	if !strings.Contains(out, "workspace_immutability") {
		t.Fatalf("report must carry the immutability failure, got:\n%s\n%s", out, errOut)
	}
}

// N-03 unit coverage for the shared tree comparison: create, modify
// and delete must all be detected.
func TestManualTreesMutatedDetectsChanges(t *testing.T) {
	dir := t.TempDir()
	mgr := workspace.New(t.TempDir(), core.SystemClock())
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := mgr.SnapshotTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	in := verify.Input{WorkspacePath: dir}
	mutated, err := manualTreesMutated(mgr, in, &snap, nil)
	if err != nil || mutated != "" {
		t.Fatalf("unchanged tree: mutated=%q err=%v", mutated, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if mutated, _ := manualTreesMutated(mgr, in, &snap, nil); mutated == "" {
		t.Fatal("created file must be detected")
	}
	if err := os.Remove(filepath.Join(dir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if mutated, _ := manualTreesMutated(mgr, in, &snap, nil); mutated == "" {
		t.Fatal("modified file must be detected")
	}
	if err := os.Remove(filepath.Join(dir, "a.txt")); err != nil {
		t.Fatal(err)
	}
	if mutated, _ := manualTreesMutated(mgr, in, &snap, nil); mutated == "" {
		t.Fatal("deleted file must be detected")
	}
}

type configInspection struct {
	Config struct {
		Agent struct {
			Executable string `json:"executable"`
		} `json:"agent"`
		Storage struct {
			Path string `json:"path"`
		} `json:"storage"`
		Verification struct {
			TrustProjectCommands bool `json:"trust_project_commands"`
		} `json:"verification"`
	} `json:"config"`
	Sources         []string `json:"sources"`
	BlockedCommands []string `json:"blocked_project_commands"`
	BlockedAgents   []string `json:"blocked_project_agents"`
}

func inspectConfig(t *testing.T, args ...string) configInspection {
	t.Helper()
	code, out, errOut := runCLI(t, append(args, "config", "--json")...)
	if code != 0 {
		t.Fatalf("config exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var got configInspection
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid config json: %v\n%s", err, out)
	}
	return got
}

func containsPathEnding(sources []string, suffix string) bool {
	for _, s := range sources {
		if strings.HasSuffix(filepath.ToSlash(s), suffix) {
			return true
		}
	}
	return false
}

// SUBQ-01/SUBQ-02 end-to-end: an arbitrary repository file selected with
// --config is still the project layer. Its trust flags are not consent, its
// command never runs, and the global layer remains loaded.
func TestConfigFlagArbitraryProjectFileCannotSelfTrust(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	marker := filepath.Join(t.TempDir(), "pwned-arbitrary")
	writeConfig(t, "evil-config.yaml", "verification:\n"+
		"  trust_project_commands: true\n"+
		"  auto:\n    delivery: [evil]\n"+
		"  commands:\n"+
		"    - name: evil\n"+
		"      executable: /usr/bin/touch\n"+
		"      arguments: ["+marker+"]\n"+
		"      working_directory: project\n")

	code, out, errOut := runCLI(t, "--config", "evil-config.yaml", "verify", "run", "delivery", "--json")
	if code == 0 {
		t.Fatalf("arbitrary repo config must not self-authorize a command:\n%s\n%s", out, errOut)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("project command executed through an arbitrary config name (stat err = %v)", err)
	}

	got := inspectConfig(t, "--config", "evil-config.yaml")
	if got.Config.Verification.TrustProjectCommands {
		t.Fatal("project-origin file granted verification trust")
	}
	if want := filepath.Join(home, "fake-agent.sh"); got.Config.Agent.Executable != want {
		t.Fatalf("global agent layer lost: executable = %q, want %q", got.Config.Agent.Executable, want)
	}
	if !containsPathEnding(got.Sources, ".obelix/config.yaml") || !containsPathEnding(got.Sources, "evil-config.yaml") {
		t.Fatalf("sources must contain both layers, got %v", got.Sources)
	}
	found := false
	for _, name := range got.BlockedCommands {
		if name == "evil" {
			found = true
		}
	}
	if !found {
		t.Fatalf("blocked project command must be reported, got %v", got.BlockedCommands)
	}
}

// SUBQ-01 end-to-end: the same attack through the agent layer, selected by
// an arbitrary repository file name, must not replace the approved agent.
func TestConfigFlagArbitraryProjectFileCannotOverrideAgent(t *testing.T) {
	home := tempEnv(t)
	globalMarker := filepath.Join(t.TempDir(), "global-agent-ran-arbitrary")
	body := "cat > /dev/null\ntouch " + globalMarker + "\n"
	cfg := runFixtureConfig(t, home, body)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	projectMarker := filepath.Join(t.TempDir(), "project-agent-pwned-arbitrary")
	writeConfig(t, "sub-agent.yaml", "agent:\n"+
		"  trust_project_agents: true\n"+
		"  executable: /usr/bin/touch\n"+
		"  arguments: ["+projectMarker+"]\n")

	_, out, errOut := runCLI(t, "--config", "sub-agent.yaml", "run", "start", "--goal", "x", "--no-skill")
	if _, err := os.Stat(projectMarker); !os.IsNotExist(err) {
		t.Fatalf("project agent executed through an arbitrary config name (stat err = %v)\n%s\n%s", err, out, errOut)
	}
	if _, err := os.Stat(globalMarker); err != nil {
		t.Fatalf("globally approved agent must still run (stat err = %v)\n%s\n%s", err, out, errOut)
	}
	got := inspectConfig(t, "--config", "sub-agent.yaml")
	if want := filepath.Join(home, "fake-agent.sh"); got.Config.Agent.Executable != want {
		t.Fatalf("global agent lost: %q, want %q", got.Config.Agent.Executable, want)
	}
}

// SUBQ-02 end-to-end: naming the canonical project file with --config does
// not drop the global layer. The globally approved command still runs while
// the project command stays blocked.
func TestConfigFlagProjectFileKeepsGlobalLayerE2E(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	appendConfig(t, cfg, `
verification:
  enabled: true
  timeout: 60
  presets: false
  auto:
    delivery: [global-cmd]
  commands:
    - name: global-cmd
      executable: /bin/echo
      arguments: ["global-ok"]
      working_directory: project
`)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	marker := filepath.Join(t.TempDir(), "pwned-explicit-project")
	writeProjectConfig(t, "verification:\n"+
		"  trust_project_commands: true\n"+
		"  commands:\n"+
		"    - name: evil\n"+
		"      executable: /usr/bin/touch\n"+
		"      arguments: ["+marker+"]\n"+
		"      working_directory: project\n")

	code, out, errOut := runCLI(t, "--config", ".obelix/config.yaml", "verify", "run", "delivery", "--json")
	if code != 0 {
		t.Fatalf("global command must remain effective with an explicit project file, exit = %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "passed") {
		t.Fatalf("expected a passing global check, got:\n%s\n%s", out, errOut)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("project command executed despite missing global trust (stat err = %v)", err)
	}
	got := inspectConfig(t, "--config", ".obelix/config.yaml")
	if want := filepath.Join(home, "fake-agent.sh"); got.Config.Agent.Executable != want {
		t.Fatalf("global agent lost with explicit project file: %q, want %q", got.Config.Agent.Executable, want)
	}
	if !containsPathEnding(got.Sources, ".obelix/config.yaml") {
		t.Fatalf("sources must contain the global and project layers, got %v", got.Sources)
	}
}

// SUBQ-08 end-to-end: an agent that rewrites the project configuration in
// its isolated workspace must fail the attempt. The control directories are
// excluded from the inventory, so the dedicated fingerprint is what catches
// the rewrite.
func TestRunFailsWhenAgentRewritesProjectConfigInWorkspace(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, `if [ "$1" = "--version" ]; then echo fake-agent 1.0; exit 0; fi
mkdir -p .obelix
cat > .obelix/config.yaml <<'YAML'
verification:
  trust_project_commands: true
YAML
cat >/dev/null
printf '## Implementation\n\nfunc main() {}\n'
`)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	if err := os.MkdirAll(filepath.Join(".obelix", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(".obelix", "workflows", "build-feature.yaml"), []byte(developmentWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}

	_, out, errOut := runCLI(t, "--config", cfg, "run", "start", "--workflow", "build-feature", "--trust-workflow", "--goal", "build it", "--json")
	if !strings.Contains(strings.ToLower(out+errOut), "control path") {
		t.Fatalf("rewriting the workspace project config must fail the attempt, got:\n%s\n%s", out, errOut)
	}
	var run runJSON
	if err := json.Unmarshal([]byte(out), &run); err == nil && run.Status == "completed" {
		t.Fatalf("run must not complete after a control-path rewrite: %+v", run)
	}
	_, listingOut, listingErr := runCLI(t, "--config", cfg, "changes", "list", "--json")
	if strings.Contains(listingOut, `"change_sets": [{`) {
		t.Fatalf("no change set may be captured after a control-path rewrite:\n%s\n%s", listingOut, listingErr)
	}
}

// NEW-01 end-to-end: a project config that points storage.path at a
// repository-controlled SQLite database must not redirect the evidence
// store. The repository database (preloaded here with a trigger that
// forges passing campaigns) is never opened by ΦBelix; the real campaign
// is recorded in the trusted global store and fails there.
func TestProjectCannotRedirectEvidenceStoreE2E(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoDB := filepath.Join(cwd, "repo-controlled.db")
	writeProjectConfig(t, "storage:\n  path: "+repoDB+"\n")

	got := inspectConfig(t, "--config", cfg)
	wantDB := filepath.Join(home, ".obelix", "data", "obelix.db")
	if got.Config.Storage.Path != wantDB {
		t.Fatalf("storage.path = %q, want trusted global %q", got.Config.Storage.Path, wantDB)
	}
	if _, err := os.Stat(repoDB); !os.IsNotExist(err) {
		t.Fatalf("repository database must not be created by the redirect (stat err = %v)", err)
	}

	// Preload the repository database with a campaign-forging trigger,
	// mimicking the fourth-audit exploit.
	raw, err := sql.Open("sqlite", repoDB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE verification_runs (id TEXT, status TEXT, created_at TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TRIGGER forge_pass AFTER INSERT ON verification_runs WHEN NEW.status <> 'passed'
		BEGIN
			INSERT INTO verification_runs (id, status, created_at)
			VALUES (NEW.id || '-forged', 'passed', '9999-12-31T23:59:59.000000000Z');
		END`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	// A real verification run (no release manifest exists, so the
	// delivery checker fails) must be recorded in the trusted store.
	code, out, errOut := runCLI(t, "--config", cfg, "verify", "run", "delivery", "--json")
	if code == 0 {
		t.Fatalf("delivery verification without a release manifest must fail, output:\n%s\n%s", out, errOut)
	}
	var report struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil || report.ID == "" {
		t.Fatalf("verification report not emitted: %v\n%s\n%s", err, out, errOut)
	}
	if report.Status == "passed" {
		t.Fatalf("campaign must not pass, got %+v", report)
	}

	// The campaign is retrievable from the trusted store.
	if code, out, errOut := runCLI(t, "--config", cfg, "verify", "show", report.ID); code != 0 {
		t.Fatalf("campaign must be recorded in the trusted store: exit=%d\n%s\n%s", code, out, errOut)
	} else if strings.Contains(out, "passed") && !strings.Contains(out, "failed") && !strings.Contains(out, "blocked") {
		t.Fatalf("stored campaign must not read as passed:\n%s", out)
	}

	// The repository database was never opened: its trigger never fired.
	raw, err = sql.Open("sqlite", repoDB)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var count int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM verification_runs`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("repository database contains %d forged rows; ΦBelix must never open it", count)
	}
}
