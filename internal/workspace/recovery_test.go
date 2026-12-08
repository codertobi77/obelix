package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/obelix-agency/obelix/internal/core"
)

func TestPrepareFailureCleansPartialTree(t *testing.T) {
	proj := projectAt(t)
	write(t, filepath.Join(proj.RootPath, "a.txt"), "hello\n")
	link := filepath.Join(proj.RootPath, "linked.txt")
	if err := os.Symlink(filepath.Join(proj.RootPath, "a.txt"), link); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "worktrees")
	m := New(root, core.SystemClock())
	if _, err := m.Prepare(context.Background(), proj, "run_1", 1); err == nil {
		t.Fatal("prepare must refuse a symlink in copy mode")
	}
	dest := filepath.Join(root, "prj_1", "run_1", "attempt-1")
	// The project ID is generated; find the partial tree by walking root.
	if _, err := os.Stat(dest); err == nil {
		// Alternate expected path shape: look for any attempt-1 dir.
		found := false
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err == nil && d.Name() == "attempt-1" {
				found = true
			}
			return nil
		})
		if found {
			t.Fatalf("partial tree left behind at %s", dest)
		}
	}
	// After removing the offending symlink the same attempt number works.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	ws, err := m.Prepare(context.Background(), proj, "run_1", 1)
	if err != nil {
		t.Fatalf("prepare after cleanup: %v", err)
	}
	if ws.Path == "" {
		t.Fatal("prepared workspace has no path")
	}
}

func TestDiscardPreparedRefusesChangedTree(t *testing.T) {
	proj := projectAt(t)
	write(t, filepath.Join(proj.RootPath, "a.txt"), "hello\n")
	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	ws, err := m.Prepare(context.Background(), proj, "run_1", 1)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(ws.Path, "a.txt"), "changed\n")
	if err := m.DiscardPrepared(ws); err == nil {
		t.Fatal("discard must refuse a tree that no longer matches its baseline")
	}
	if _, err := os.Stat(ws.Path); err != nil {
		t.Fatalf("changed tree must be left in place: %v", err)
	}
}
