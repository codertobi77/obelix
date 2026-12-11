package verify

// Integration coverage for AUD-A506-1: the checks of a campaign are drawn
// from the effective (globally anchored) configuration, so a passed
// campaign cannot silently omit a trusted QA/Security control.

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/obelix-agency/obelix/internal/config"
	"github.com/obelix-agency/obelix/internal/core"
)

type passProbeChecker struct{ typ string }

func (p passProbeChecker) Type() string        { return p.typ }
func (p passProbeChecker) Description() string { return "probe checker: always passes" }
func (p passProbeChecker) Check(context.Context, Input, map[string]any) Result {
	return Result{Status: Passed}
}

func writeProbeYAML(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPassedCampaignIncludesTrustedQAChecks(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	writeProbeYAML(t, filepath.Join(home, ".obelix", "config.yaml"),
		"verification:\n  auto:\n    quality_assurance: [integrity, secrets, go-test]\n")
	writeProbeYAML(t, filepath.Join(cwd, ".obelix", "config.yaml"),
		"verification:\n  auto:\n    quality_assurance: [integrity]\n")
	cfg, _, err := config.Load(home, cwd, "")
	if err != nil {
		t.Fatal(err)
	}

	reg := NewRegistry()
	for _, typ := range []string{"integrity", "secrets", "go-test"} {
		if err := reg.Register(passProbeChecker{typ: typ}); err != nil {
			t.Fatal(err)
		}
	}
	checks := ChecksForStep(cfg, reg, cwd, "quality_assurance")
	engine := &Engine{Registry: reg, Clock: core.SystemClock()}
	report, err := engine.Execute(context.Background(), Input{Cfg: cfg, ProjectRoot: cwd}, checks)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(report.Results))
	for _, res := range report.Results {
		got = append(got, res.CheckID)
	}
	sort.Strings(got)
	want := []string{"go-test", "integrity", "secrets"}
	if !equalStrings(got, want) {
		t.Fatalf("campaign checks = %v, want the global baseline %v", got, want)
	}
	if !report.Passed() {
		t.Fatalf("probe campaign should pass with stub checkers: %+v", report)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestTrustedTimeoutIsGlobalOnly(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	writeProbeYAML(t, filepath.Join(home, ".obelix", "config.yaml"), "verification:\n  timeout: 120\n")
	writeProbeYAML(t, filepath.Join(cwd, ".obelix", "config.yaml"), "verification:\n  timeout: 7200\n")
	cfg, _, err := config.Load(home, cwd, "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Verification.Timeout != 120 {
		t.Fatalf("effective timeout = %d, want the global 120", cfg.Verification.Timeout)
	}
}
