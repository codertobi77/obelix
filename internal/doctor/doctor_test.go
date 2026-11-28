package doctor

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/obelix-agency/obelix/internal/agent"
	"github.com/obelix-agency/obelix/internal/gstack"
	"github.com/obelix-agency/obelix/internal/storage"
)

func openStore(t *testing.T) *storage.Store {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := storage.Open(filepath.Join(dir, "obelix.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRunHealthyEnvironment(t *testing.T) {
	checks := Run(Input{
		GoVersion:       "go1.27.4",
		WorkspacePath:   "/home/u/.obelix",
		WorkspaceExists: true,
		Store:           openStore(t),
		Project:         &storage.Project{Name: "alpha", RootPath: "/tmp/alpha"},
		Gstack:          &gstack.Installation{Root: "/g", Version: "1.2.3"},
		GstackSkills:    7,
		Agent:           &agent.Detection{Found: true, Path: "/usr/bin/agent", Version: "1.0"},
		AgentConfigured: true,
	})
	if len(checks) != 6 {
		t.Fatalf("got %d checks, want 6", len(checks))
	}
	for _, c := range checks {
		if c.Status != StatusOK {
			t.Errorf("check %s = %s (%s), want ok", c.Name, c.Status, c.Detail)
		}
	}
	if HasFailure(checks) {
		t.Error("healthy environment must not report failures")
	}
}

func TestRunDegradedEnvironmentIsWarnNotFail(t *testing.T) {
	checks := Run(Input{
		GoVersion:     "go1.27.4",
		WorkspacePath: "/home/u/.obelix",
		ProjectErr:    errors.New("workspace not initialized in this directory (or any parent): run `obelix init`"),
		GstackErr:     errors.New("gstack installation not found (looked at: /a, /b)"),
	})
	if HasFailure(checks) {
		t.Error("missing workspace/gstack/agent are warnings, not failures")
	}
	var sawWarn bool
	for _, c := range checks {
		if c.Status == StatusWarn {
			sawWarn = true
		}
	}
	if !sawWarn {
		t.Error("degraded environment must produce warnings")
	}
}

func TestRunDatabaseErrorIsFailure(t *testing.T) {
	checks := Run(Input{
		GoVersion:       "go1.27.4",
		WorkspacePath:   "/home/u/.obelix",
		WorkspaceExists: true,
		StoreErr:        errors.New("disk error"),
	})
	if !HasFailure(checks) {
		t.Error("a database error must be reported as a failure")
	}
}
