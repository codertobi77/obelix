package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/obelix-agency/obelix/internal/core"
)

func TestCaptureBaselineChangedDuringExecution(t *testing.T) {
	proj := projectAt(t)
	write(t, filepath.Join(proj.RootPath, "a.txt"), "one\n")
	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	ws, err := m.Prepare(context.Background(), proj, "run_1", 1)
	if err != nil {
		t.Fatal(err)
	}
	// The user edits the source tree while the agent works in its copy:
	// the baseline can no longer be reconstructed reliably.
	write(t, filepath.Join(proj.RootPath, "a.txt"), "source changed\n")
	write(t, filepath.Join(ws.Path, "a.txt"), "two\n")
	cs, err := m.Capture(ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range cs.Modified {
		if f.Path == "a.txt" {
			if !strings.Contains(f.Note, "baseline unavailable") {
				t.Fatalf("expected baseline-unavailable note, got %q", f.Note)
			}
			if f.Patch != "" {
				t.Fatalf("no patch may be fabricated against a changed baseline: %q", f.Patch)
			}
			return
		}
	}
	t.Fatalf("a.txt modification not captured: %+v", cs.Files())
}

func TestCapturePatchTruncatedFlag(t *testing.T) {
	proj := projectAt(t)
	write(t, filepath.Join(proj.RootPath, "a.txt"), strings.Repeat("x", 300)+"\n")
	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	ws, err := m.Prepare(context.Background(), proj, "run_1", 1)
	if err != nil {
		t.Fatal(err)
	}
	m.Limits.MaxPatchBytes = 120
	write(t, filepath.Join(ws.Path, "a.txt"), strings.Repeat("y", 300)+"\n")
	cs, err := m.Capture(ws)
	if err != nil {
		t.Fatal(err)
	}
	if !cs.PatchTruncated {
		t.Fatal("a truncated patch must be flagged instead of presented as complete")
	}
}

func TestCaptureReportsEmptyDirAndSpecialFile(t *testing.T) {
	proj := projectAt(t)
	write(t, filepath.Join(proj.RootPath, "a.txt"), "hello\n")
	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	ws, err := m.Prepare(context.Background(), proj, "run_1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws.Path, "emptydir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(ws.Path, "apipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	cs, err := m.Capture(ws)
	if err != nil {
		t.Fatal(err)
	}
	foundDir := false
	for _, f := range cs.Findings {
		if f.Kind == "directory" && f.Path == "emptydir" {
			foundDir = true
		}
	}
	if !foundDir {
		t.Fatalf("empty directory not reported in findings: %+v", cs.Findings)
	}
	foundSpecial := false
	for _, f := range cs.Files() {
		if f.Path == "apipe" && f.Mode == "special" {
			foundSpecial = true
		}
	}
	if !foundSpecial {
		t.Fatalf("special file not captured: %+v", cs.Files())
	}
}
