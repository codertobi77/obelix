package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// tempEnv isolates the test: HOME points at a fresh directory and the
// working directory at a fresh project directory.
func tempEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(t.TempDir())
	return home
}

func writeConfig(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRootShowsBanner(t *testing.T) {
	tempEnv(t)
	code, out, _ := runCLI(t)
	if code != 0 {
		t.Fatalf("exit = %d, stderr: %s", code, "empty")
	}
	if !strings.Contains(out, "ΦBelix") || !strings.Contains(out, "Usage:") {
		t.Errorf("banner must show the brand and usage, got:\n%s", out)
	}
}

func TestVersionTextAndJSON(t *testing.T) {
	tempEnv(t)
	code, out, _ := runCLI(t, "version")
	if code != 0 || !strings.Contains(out, "obelix") {
		t.Fatalf("version = %d, %q", code, out)
	}
	code, out, _ = runCLI(t, "version", "--json")
	if code != 0 {
		t.Fatalf("version --json exit = %d", code)
	}
	var info map[string]any
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if info["version"] == nil || info["go"] == nil {
		t.Errorf("json payload incomplete: %v", info)
	}
}

func TestInitCreatesWorkspaceAndProject(t *testing.T) {
	home := tempEnv(t)
	code, out, errOut := runCLI(t, "init")
	if code != 0 {
		t.Fatalf("init exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(home, ".obelix", "config.yaml")); err != nil {
		t.Errorf("global config missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".obelix", "data", "obelix.db")); err != nil {
		t.Errorf("database missing: %v", err)
	}
	cwd, _ := os.Getwd()
	if _, err := os.Stat(filepath.Join(cwd, ".obelix", "config.yaml")); err != nil {
		t.Errorf("project config missing: %v", err)
	}
	if !strings.Contains(out, "project") || !strings.Contains(out, "database ready") {
		t.Errorf("init output incomplete:\n%s", out)
	}
	// Idempotent re-init keeps working.
	code, _, _ = runCLI(t, "init")
	if code != 0 {
		t.Fatalf("second init exit = %d", code)
	}
}

func TestStatusBeforeAndAfterInit(t *testing.T) {
	home := tempEnv(t)
	code, out, _ := runCLI(t, "status")
	if code != 0 {
		t.Fatalf("status exit = %d", code)
	}
	if !strings.Contains(out, "not initialized") {
		t.Errorf("status must report uninitialized workspace:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".obelix")); !os.IsNotExist(err) {
		t.Error("status must not create the workspace")
	}

	if code, _, errOut := runCLI(t, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}
	code, out, _ = runCLI(t, "status")
	if code != 0 {
		t.Fatalf("status after init exit = %d", code)
	}
	if !strings.Contains(out, "schema v") || !strings.Contains(out, "project:") {
		t.Errorf("status must show database and project info:\n%s", out)
	}
	code, out, _ = runCLI(t, "status", "--json")
	if code != 0 {
		t.Fatalf("status --json exit = %d", code)
	}
	var info struct {
		Workspace string `json:"workspace"`
		Database  struct {
			SchemaVersion int `json:"schema_version"`
		} `json:"database"`
		Project *struct {
			Name string `json:"name"`
		} `json:"project"`
	}
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	if info.Database.SchemaVersion == 0 || info.Project == nil || info.Project.Name == "" {
		t.Errorf("status json incomplete: %+v", info)
	}
}

func TestDoctorJSONAndExitCodes(t *testing.T) {
	tempEnv(t)
	code, out, _ := runCLI(t, "doctor", "--json")
	if code != 0 {
		t.Fatalf("doctor exit = %d (warnings are allowed)", code)
	}
	var checks []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &checks); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	names := map[string]bool{}
	for _, c := range checks {
		names[c.Name] = true
	}
	for _, want := range []string{"environment", "workspace", "database", "project", "gstack", "agent"} {
		if !names[want] {
			t.Errorf("doctor must report %q, got %v", want, names)
		}
	}
}

func TestSkillsWithConfiguredGstack(t *testing.T) {
	tempEnv(t)
	fixture := gstackFixture(t)
	cfg := writeConfig(t, filepath.Join(t.TempDir(), "config.yaml"),
		fmt.Sprintf("gstack:\n  enabled: true\n  path: %q\n  auto_discover: false\n", fixture))
	code, out, errOut := runCLI(t, "--config", cfg, "skills")
	if code != 0 {
		t.Fatalf("skills exit = %d\nstderr:\n%s", code, errOut)
	}
	for _, want := range []string{"qa", "spec", "gstack v"} {
		if !strings.Contains(out, want) {
			t.Errorf("skills output must contain %q:\n%s", want, out)
		}
	}
	code, out, _ = runCLI(t, "--config", cfg, "skills", "--json")
	if code != 0 {
		t.Fatalf("skills --json exit = %d", code)
	}
	var payload struct {
		Skills []struct {
			Name string `json:"name"`
			Path string `json:"path"`
		} `json:"skills"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if len(payload.Skills) != 2 {
		t.Errorf("got %d skills, want 2", len(payload.Skills))
	}
}

func TestSkillsWithoutGstack(t *testing.T) {
	tempEnv(t)
	code, _, errOut := runCLI(t, "skills")
	if code != 1 {
		t.Errorf("skills without gstack must exit 1, got %d", code)
	}
	if !strings.Contains(errOut, "gstack") {
		t.Errorf("stderr must explain the situation:\n%s", errOut)
	}
}

func TestTeamAndWorkflows(t *testing.T) {
	tempEnv(t)
	code, out, _ := runCLI(t, "team")
	if code != 0 {
		t.Fatalf("team exit = %d", code)
	}
	for _, want := range []string{"Executive / Strategy", "Product", "Design", "Engineering", "Quality & Security", "Operations & Delivery"} {
		if !strings.Contains(out, want) {
			t.Errorf("team output must contain %q", want)
		}
	}
	code, out, _ = runCLI(t, "workflows")
	if code != 0 {
		t.Fatalf("workflows exit = %d", code)
	}
	for _, want := range []string{"discovery", "specification", "architecture", "delivery", "retrospective", "[approval required]"} {
		if !strings.Contains(out, want) {
			t.Errorf("workflows output must contain %q", want)
		}
	}
	if !strings.Contains(out, "obelix workflow list") {
		t.Errorf("workflows must point at the declarative workflows:\n%s", out)
	}
}

func TestConfigCommand(t *testing.T) {
	tempEnv(t)
	code, out, _ := runCLI(t, "config")
	if code != 0 || !strings.Contains(out, "storage") || !strings.Contains(out, "sources:") {
		t.Fatalf("config output:\n%s", out)
	}
	code, out, _ = runCLI(t, "config", "--json")
	if code != 0 {
		t.Fatalf("config --json exit = %d", code)
	}
	var payload struct {
		Sources []string `json:"sources"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if len(payload.Sources) == 0 {
		t.Error("config json must list sources")
	}
}

func TestInvalidGlobalConfigFailsLoudly(t *testing.T) {
	tempEnv(t)
	cfg := writeConfig(t, filepath.Join(t.TempDir(), "bad.yaml"), "agnt:\n  timeout: 5\n")
	code, _, errOut := runCLI(t, "--config", cfg, "status")
	if code != 1 {
		t.Errorf("invalid config must exit 1, got %d", code)
	}
	if !strings.Contains(errOut, "obelix:") || !strings.Contains(errOut, "agnt") {
		t.Errorf("error must be explicit:\n%s", errOut)
	}
}

func TestInitRegistersConfiguredAgent(t *testing.T) {
	tempEnv(t)
	cfg := writeConfig(t, filepath.Join(t.TempDir(), "config.yaml"),
		"agent:\n  provider: generic\n  executable: cat\n  timeout: 30\n")
	code, out, errOut := runCLI(t, "--config", cfg, "init")
	if code != 0 {
		t.Fatalf("init exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	if !strings.Contains(out, `agent "generic" detected`) {
		t.Errorf("init should report the detected agent:\n%s", out)
	}
	code, out, _ = runCLI(t, "--config", cfg, "status", "--json")
	if code != 0 {
		t.Fatal("status --json failed")
	}
	var info struct {
		Agent struct {
			Configured bool `json:"configured"`
			Found      bool `json:"found"`
		} `json:"agent"`
	}
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatal(err)
	}
	if !info.Agent.Configured || !info.Agent.Found {
		t.Errorf("agent must be configured and detected: %+v", info.Agent)
	}
}

func TestInitRefusesGlobalWorkspaceAsProject(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(home)
	code, _, errOut := runCLI(t, "init")
	if code != 1 {
		t.Fatalf("init inside the global workspace root must fail, got exit %d", code)
	}
	if !strings.Contains(errOut, "refusing") {
		t.Errorf("error must explain the refusal:\n%s", errOut)
	}
}

func TestStatusJSONReportsDisabledGstack(t *testing.T) {
	tempEnv(t)
	cfg := writeConfig(t, filepath.Join(t.TempDir(), "config.yaml"),
		"gstack:\n  enabled: false\n")
	code, out, _ := runCLI(t, "--config", cfg, "status", "--json")
	if code != 0 {
		t.Fatal("status --json failed")
	}
	var info struct {
		Gstack struct {
			Disabled bool `json:"disabled"`
			Found    bool `json:"found"`
		} `json:"gstack"`
	}
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatal(err)
	}
	if !info.Gstack.Disabled || info.Gstack.Found {
		t.Errorf("disabled gstack must be reported as disabled: %+v", info.Gstack)
	}
}

// gstackFixture builds a minimal gstack tree with two skills.
func gstackFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, desc := range map[string]string{
		"qa":   "Systematically QA test a web application.",
		"spec": "Turn vague intent into a precise spec.",
	} {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		md := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\ninstructions\n", name, desc)
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestProjectWorkflowDirStopsAtVCSRoot(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	deep := filepath.Join(repo, "pkg", "nested")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A workflow library above the repository belongs to another checkout.
	if err := os.MkdirAll(filepath.Join(root, ".obelix", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := projectWorkflowDir(deep, ""); got != "" {
		t.Fatalf("discovery crossed the VCS root: %q", got)
	}

	marker := filepath.Join(repo, ".obelix")
	if err := os.MkdirAll(marker, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := projectWorkflowDir(deep, ""); got != filepath.Join(marker, "workflows") {
		t.Fatalf("project library = %q, want %q", got, filepath.Join(marker, "workflows"))
	}
}

func TestProjectWorkflowDirRefusesUnsafeMarkers(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	deep := filepath.Join(repo, "pkg")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	// A symlinked marker could relocate the library to an arbitrary host
	// directory.
	elsewhere := filepath.Join(root, "elsewhere")
	if err := os.MkdirAll(filepath.Join(elsewhere, "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(repo, ".obelix")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	if got := projectWorkflowDir(deep, ""); got != "" {
		t.Fatalf("a symlinked marker must be refused, got %q", got)
	}
	if err := os.Remove(filepath.Join(repo, ".obelix")); err != nil {
		t.Fatal(err)
	}

	// A world-writable marker is not trusted either.
	marker := filepath.Join(repo, ".obelix")
	if err := os.MkdirAll(marker, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(marker, 0o777); err != nil {
		t.Fatal(err)
	}
	if got := projectWorkflowDir(deep, ""); got != "" {
		t.Fatalf("a world-writable marker must be refused, got %q", got)
	}

	// A symlinked workflows directory is refused even under a safe marker.
	if err := os.Chmod(marker, 0o755); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(elsewhere, "other")
	if err := os.MkdirAll(linked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(linked, filepath.Join(marker, "workflows")); err != nil {
		t.Fatal(err)
	}
	if got := projectWorkflowDir(deep, ""); got != "" {
		t.Fatalf("a symlinked workflows directory must be refused, got %q", got)
	}

	// A world-writable library lets another local user plant definitions
	// even when every discovered file itself has safe permissions.
	if err := os.Remove(filepath.Join(marker, "workflows")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(marker, "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(marker, "workflows"), 0o777); err != nil {
		t.Fatal(err)
	}
	if got := projectWorkflowDir(deep, ""); got != "" {
		t.Fatalf("a world-writable workflows directory must be refused, got %q", got)
	}
}
