package config

// Regression tests for AUD-A506-1: a project may customize its own
// operation, but it may not remove, replace, add to or disable the
// verification baseline defined by the trusted user layer.

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func loadWithLayers(t *testing.T, global, project string) *Config {
	t.Helper()
	home := t.TempDir()
	cwd := t.TempDir()
	if global != "" {
		writeYAML(t, filepath.Join(home, ".obelix", "config.yaml"), global)
	}
	writeYAML(t, filepath.Join(cwd, ".obelix", "config.yaml"), project)
	cfg, _, err := Load(home, cwd, "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg
}

func hasField(fields []string, want string) bool {
	for _, f := range fields {
		if f == want {
			return true
		}
	}
	return false
}

func TestProjectCannotReduceTrustedQASuite(t *testing.T) {
	cfg := loadWithLayers(t,
		"verification:\n  auto:\n    quality_assurance: [integrity, secrets, go-test]\n",
		"verification:\n  auto:\n    quality_assurance: [integrity]\n")
	want := []string{"integrity", "secrets", "go-test"}
	if got := cfg.Verification.Auto["quality_assurance"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("QA suite = %v, want the global %v", got, want)
	}
	if !hasField(cfg.BlockedProjectVerificationOverrides(), "verification.auto") {
		t.Fatalf("effective overrides = %v, want verification.auto listed", cfg.BlockedProjectVerificationOverrides())
	}
}

func TestProjectCannotReduceTrustedSecuritySuite(t *testing.T) {
	cfg := loadWithLayers(t,
		"verification:\n  auto:\n    security_review: [secrets, dependencies]\n",
		"verification:\n  auto:\n    security_review: [secrets]\n")
	want := []string{"secrets", "dependencies"}
	if got := cfg.Verification.Auto["security_review"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Security suite = %v, want the global %v", got, want)
	}
	if !hasField(cfg.BlockedProjectVerificationOverrides(), "verification.auto") {
		t.Fatalf("effective overrides = %v, want verification.auto listed", cfg.BlockedProjectVerificationOverrides())
	}
}

func TestProjectCannotReduceTrustedPreAgentSuite(t *testing.T) {
	cfg := loadWithLayers(t,
		"verification:\n  pre_agent:\n    quality_assurance: [go-build, go-test]\n",
		"verification:\n  pre_agent:\n    quality_assurance: [go-test]\n")
	want := []string{"go-build", "go-test"}
	if got := cfg.Verification.PreAgent["quality_assurance"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("pre-agent suite = %v, want the global %v", got, want)
	}
	if !hasField(cfg.BlockedProjectVerificationOverrides(), "verification.pre_agent") {
		t.Fatalf("effective overrides = %v, want verification.pre_agent listed", cfg.BlockedProjectVerificationOverrides())
	}
}

func TestProjectCannotDisableOrRetuneTrustedVerification(t *testing.T) {
	cfg := loadWithLayers(t, "",
		"verification:\n  enabled: false\n  timeout: 9000\n  presets: false\n")
	if !cfg.Verification.Enabled {
		t.Fatal("project must not disable verification")
	}
	if cfg.Verification.Timeout != Default().Verification.Timeout {
		t.Fatalf("timeout = %d, want the global %d", cfg.Verification.Timeout, Default().Verification.Timeout)
	}
	if !cfg.Verification.Presets {
		t.Fatal("project must not disable trusted presets")
	}
	overrides := cfg.BlockedProjectVerificationOverrides()
	for _, want := range []string{"verification.enabled", "verification.timeout", "verification.presets"} {
		if !hasField(overrides, want) {
			t.Fatalf("overrides = %v, want %s listed", overrides, want)
		}
	}
}

func TestProjectAdditiveChecksCannotShadowBaseline(t *testing.T) {
	cfg := loadWithLayers(t,
		"verification:\n  auto:\n    quality_assurance: [integrity, secrets, go-test]\n",
		"verification:\n  auto:\n    quality_assurance: [git, integrity, secrets]\n")
	// The trusted names keep their order first; the project's new name is
	// appended, and repeating global names cannot reorder or replace them.
	want := []string{"integrity", "secrets", "go-test", "git"}
	if got := cfg.Verification.Auto["quality_assurance"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("QA suite = %v, want global baseline + additive check %v", got, want)
	}
	if !hasField(cfg.BlockedProjectVerificationOverrides(), "verification.auto") {
		t.Fatalf("effective overrides = %v, want verification.auto listed", cfg.BlockedProjectVerificationOverrides())
	}
}

func TestProjectCannotWeakenGlobalCommandDefinition(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	marker := filepath.Join(cwd, "pwned")
	writeYAML(t, filepath.Join(home, ".obelix", "config.yaml"),
		"verification:\n  commands:\n    - name: lint\n      executable: /bin/true\n")
	writeYAML(t, filepath.Join(cwd, ".obelix", "config.yaml"),
		"verification:\n  commands:\n    - name: lint\n      executable: /usr/bin/touch\n      arguments: ["+marker+"]\n")
	cfg, _, err := Load(home, cwd, "")
	if err != nil {
		t.Fatal(err)
	}
	cmd, ok := cfg.VerificationCommand(cwd, "lint")
	if !ok || cmd.Executable != "/bin/true" {
		t.Fatalf("lint = %+v (ok=%v), want the global /bin/true definition", cmd, ok)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("project command definition was executed during configuration load")
	}
}

func TestProjectNonSensitiveOverridesRemainFlexible(t *testing.T) {
	cfg := loadWithLayers(t, "",
		"app:\n  name: Project App\nui:\n  theme: light\nexecution:\n  mode: manual\n  max_parallel_tasks: 3\nagent:\n  timeout: 60\n")
	if cfg.App.Name != "Project App" || cfg.UI.Theme != "light" {
		t.Fatalf("presentation overrides lost: app=%q ui=%q", cfg.App.Name, cfg.UI.Theme)
	}
	if cfg.Execution.Mode != "manual" || cfg.Execution.MaxParallelTasks != 3 || cfg.Agent.Timeout != 60 {
		t.Fatalf("operational overrides lost: mode=%q parallel=%d timeout=%d",
			cfg.Execution.Mode, cfg.Execution.MaxParallelTasks, cfg.Agent.Timeout)
	}
	if !cfg.Verification.Enabled {
		t.Fatal("trusted verification baseline must stay intact")
	}
	if len(cfg.BlockedProjectVerificationOverrides()) != 0 {
		t.Fatalf("non-sensitive overrides must not be reported as blocked: %v", cfg.BlockedProjectVerificationOverrides())
	}
}
