package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// appendConfig appends a YAML section to a fixture configuration.
func appendConfig(t *testing.T, cfg, section string) {
	t.Helper()
	f, err := os.OpenFile(cfg, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(section); err != nil {
		t.Fatal(err)
	}
}

const verificationSection = `
verification:
  enabled: true
  timeout: 60
  presets: false
  auto:
    development: [integrity, secrets, catalog]
  commands:
    - name: catalog
      description: echo the project marker
      executable: echo
      arguments: ["catalog-ok"]
      working_directory: workspace
`

type verifyRunJSON struct {
	ID             string `json:"id"`
	Status         string `json:"status"`
	RequiredFailed int    `json:"required_failed"`
	Results        []struct {
		CheckID string `json:"check_id"`
		Type    string `json:"type"`
		Status  string `json:"status"`
	} `json:"results"`
}

func TestVerifyCheckersListsBuiltinsAndCommands(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	appendConfig(t, cfg, verificationSection)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	code, out, errOut := runCLI(t, "--config", cfg, "verify", "checkers", "--json")
	if code != 0 {
		t.Fatalf("verify checkers exit = %d\nstderr:\n%s", code, errOut)
	}
	var payload struct {
		Checkers []struct {
			Type string `json:"type"`
		} `json:"checkers"`
		Commands []struct {
			Name string `json:"name"`
		} `json:"commands"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("invalid checkers json: %v\n%s", err, out)
	}
	var hasSecrets bool
	for _, c := range payload.Checkers {
		if c.Type == "secrets" {
			hasSecrets = true
		}
	}
	if !hasSecrets || len(payload.Checkers) < 5 {
		t.Fatalf("checkers = %+v", payload.Checkers)
	}
	if len(payload.Commands) != 1 || payload.Commands[0].Name != "catalog" {
		t.Fatalf("commands = %+v", payload.Commands)
	}
}

const projectVerificationSection = `
verification:
  enabled: true
  timeout: 60
  presets: false
  auto:
    development: [catalog]
  commands:
    - name: catalog
      executable: echo
      arguments: ["catalog-ok"]
      working_directory: project
`

func TestVerifyRunPersistsPassingCampaign(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	appendConfig(t, cfg, projectVerificationSection)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	code, out, errOut := runCLI(t, "--config", cfg, "verify", "run", "development", "--json")
	if code != 0 {
		t.Fatalf("verify run exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var report verifyRunJSON
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("invalid report json: %v\n%s", err, out)
	}
	if report.Status != "passed" || report.RequiredFailed != 0 || len(report.Results) != 1 {
		t.Fatalf("report = %+v", report)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "verify", "list", "--json")
	if code != 0 {
		t.Fatalf("verify list exit = %d\n%s", code, errOut)
	}
	var listing struct {
		Verifications []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Step   string `json:"step"`
		} `json:"verifications"`
	}
	if err := json.Unmarshal([]byte(out), &listing); err != nil {
		t.Fatalf("invalid list json: %v\n%s", err, out)
	}
	if len(listing.Verifications) != 1 || listing.Verifications[0].ID != report.ID || listing.Verifications[0].Status != "passed" {
		t.Fatalf("listing = %+v", listing.Verifications)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "verify", "show", report.ID, "--json")
	if code != 0 {
		t.Fatalf("verify show exit = %d\n%s", code, errOut)
	}
	var shown struct {
		Results []struct {
			CheckID string `json:"check_id"`
			Status  string `json:"status"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatalf("invalid show json: %v\n%s", err, out)
	}
	if len(shown.Results) != 1 {
		t.Fatalf("results = %+v", shown.Results)
	}
}

func TestVerifyRunFailsOnRequiredCheck(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	appendConfig(t, cfg, `
verification:
  enabled: true
  timeout: 60
  presets: false
  auto:
    development: [false-check]
  commands:
    - name: false-check
      executable: false
`)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	code, out, errOut := runCLI(t, "--config", cfg, "verify", "run", "development", "--json")
	if code != 1 || !strings.Contains(errOut, "verification failed") {
		t.Fatalf("verify run exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var report verifyRunJSON
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("invalid report json: %v\n%s", err, out)
	}
	if report.Status != "failed" || report.RequiredFailed != 1 {
		t.Fatalf("report = %+v", report)
	}
}

func TestVerifyRunWithoutConfigurationIsExplicit(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	appendConfig(t, cfg, "verification:\n  enabled: false\n")
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	code, _, errOut := runCLI(t, "--config", cfg, "verify", "run", "development")
	if code != 1 || !strings.Contains(errOut, "no verification is configured") {
		t.Fatalf("verify run exit = %d stderr=%s", code, errOut)
	}
}

// TestDevelopmentRunVerifiesAutomatically proves the engine runs the
// configured suite inside the isolated workspace and records it.
func TestDevelopmentRunVerifiesAutomatically(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	appendConfig(t, cfg, verificationSection)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	if err := os.MkdirAll(".obelix/workflows", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".obelix/workflows/build-feature.yaml", []byte(developmentWorkflow), 0o644); err != nil {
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
		t.Fatalf("run = %+v", run)
	}
	code, out, errOut = runCLI(t, "--config", cfg, "verify", "list", "--run", run.ID, "--json")
	if code != 0 {
		t.Fatalf("verify list exit = %d\n%s", code, errOut)
	}
	var listing struct {
		Verifications []struct {
			Status string `json:"status"`
			Step   string `json:"step"`
			Checks int    `json:"checks"`
		} `json:"verifications"`
	}
	if err := json.Unmarshal([]byte(out), &listing); err != nil {
		t.Fatalf("invalid list json: %v\n%s", err, out)
	}
	if len(listing.Verifications) != 1 {
		t.Fatalf("verifications = %+v", listing.Verifications)
	}
	v := listing.Verifications[0]
	if v.Status != "passed" || v.Step != "development" || v.Checks != 3 {
		t.Fatalf("verification = %+v", v)
	}
}

// TestDevelopmentRunBlockedByFailingVerification proves a required check
// prevents the step from advancing, even though the agent succeeded.
func TestDevelopmentRunBlockedByFailingVerification(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	appendConfig(t, cfg, `
verification:
  enabled: true
  timeout: 60
  presets: false
  auto:
    development: [false-check]
  commands:
    - name: false-check
      executable: false
`)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	if err := os.MkdirAll(".obelix/workflows", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".obelix/workflows/build-feature.yaml", []byte(developmentWorkflow), 0o644); err != nil {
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
	if run.Status != "failed" || !strings.Contains(run.Error, "verification failed") {
		t.Fatalf("run = %+v", run)
	}
}

func TestVerifyRunWithChangeSetBindsIntegrity(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, workspaceAgentScript)
	appendConfig(t, cfg, verificationSection)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}
	if err := os.MkdirAll(".obelix/workflows", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".obelix/workflows/build-feature.yaml", []byte(developmentWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := runCLI(t, "--config", cfg, "run", "start", "--workflow", "build-feature", "--trust-workflow", "--goal", "build it", "--json"); code != 0 {
		t.Fatalf("run start exit = %d\n%s\n%s", code, out, errOut)
	}
	code, out, errOut := runCLI(t, "--config", cfg, "changes", "list", "--json")
	if code != 0 {
		t.Fatalf("changes list exit = %d\n%s", code, errOut)
	}
	var listed struct {
		ChangeSets []struct {
			ID string `json:"id"`
		} `json:"change_sets"`
	}
	if err := json.Unmarshal([]byte(out), &listed); err != nil || len(listed.ChangeSets) != 1 {
		t.Fatalf("changes list = %v (%v): %s", listed, err, out)
	}
	code, out, errOut = runCLI(t, "--config", cfg, "verify", "run", "development", "--change-set", listed.ChangeSets[0].ID, "--json")
	if code != 0 {
		t.Fatalf("verify run exit = %d\n%s\n%s", code, out, errOut)
	}
	var rep verifyRunJSON
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("invalid verify json: %v\n%s", err, out)
	}
	found := false
	for _, res := range rep.Results {
		if res.CheckID == "integrity" && res.Status == "passed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("integrity must pass with a bound change set, got %+v", rep.Results)
	}
}
