package artifact

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveRefusesSymlinkedSubDirectory(t *testing.T) {
	svc, store, proj, root := newTestEnv(t)

	// .obelix/artifacts/discovery -> <outside>: writes must be refused
	// and nothing may land outside the project.
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	artifacts := filepath.Join(root, ".obelix", "artifacts")
	if err := os.MkdirAll(artifacts, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(artifacts, "discovery")); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Save(proj, "brief", "discovery", "content", ""); err == nil {
		t.Fatal("a symlinked subdirectory escaping the project must be refused")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("nothing must be written through the symlink, got %v", entries)
	}
	arts, err := store.ListArtifacts(proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(arts) != 0 {
		t.Errorf("no artifact row must exist for a refused save, got %v", arts)
	}
}

func TestSaveRefusesSymlinkedArtifactsRoot(t *testing.T) {
	svc, store, proj, root := newTestEnv(t)

	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	obelix := filepath.Join(root, ".obelix")
	if err := os.MkdirAll(obelix, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(obelix, "artifacts")); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Save(proj, "brief", "", "content", ""); err == nil {
		t.Fatal("a symlinked artifacts root escaping the project must be refused")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("nothing must be written through the symlink, got %v", entries)
	}
	arts, err := store.ListArtifacts(proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(arts) != 0 {
		t.Errorf("no artifact row must exist for a refused save, got %v", arts)
	}
}

func TestSaveAtomicNoResidueOnWriteFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions are not enforced when running as root")
	}
	svc, store, proj, root := newTestEnv(t)

	// First save creates the artifacts directory.
	if _, err := svc.Save(proj, "brief", "discovery", "first", ""); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".obelix", "artifacts", "discovery")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })

	if _, err := svc.Save(proj, "brief", "discovery", "second", ""); err == nil {
		t.Fatal("a write failure must be reported")
	}

	// No partially written final file, no temporary residue, and no
	// SQLite metadata for the failed attempt.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".md") {
			files++
		}
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("temporary residue left behind: %s", e.Name())
		}
	}
	if files != 1 {
		t.Errorf("expected exactly the first artifact file, got %d files", files)
	}
	arts, err := store.ListArtifacts(proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(arts) != 1 {
		t.Errorf("no SQLite row must be created for a failed write, got %d", len(arts))
	}
}

func TestSaveLeavesNoTempOnSuccess(t *testing.T) {
	svc, store, proj, root := newTestEnv(t)
	if _, err := svc.Save(proj, "brief", "discovery", "content", ""); err != nil {
		t.Fatal(err)
	}
	// Two saves in the same second must not collide on the file name.
	if _, err := svc.Save(proj, "brief", "discovery", "content again", ""); err != nil {
		t.Fatalf("naming collision between attempts: %v", err)
	}
	dir := filepath.Join(root, ".obelix", "artifacts", "discovery")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files, temps := 0, 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".md") {
			files++
		}
		if strings.Contains(e.Name(), ".tmp-") {
			temps++
		}
	}
	if files != 2 {
		t.Errorf("both attempts must produce distinct files, got %d", files)
	}
	if temps != 0 {
		t.Errorf("temporary residue after success: %d files", temps)
	}
	arts, err := store.ListArtifacts(proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(arts) != 2 {
		t.Errorf("both attempts must be recorded, got %d rows", len(arts))
	}
}
