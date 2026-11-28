package artifact

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
)

func newTestEnv(t *testing.T) (*Service, *storage.Store, *storage.Project, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(filepath.Join(dir, "data", "obelix.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	clock := core.Clock(func() time.Time { return time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC) })
	proj := &storage.Project{ID: "prj_1", Name: "alpha", RootPath: dir, CreatedAt: "t", UpdatedAt: "t"}
	if err := store.CreateProject(*proj); err != nil {
		t.Fatal(err)
	}
	return New(store, clock), store, proj, dir
}

func TestSaveWritesFileAndMetadata(t *testing.T) {
	svc, store, proj, root := newTestEnv(t)
	content := "# Brief\n\nThe opportunity.\n"
	a, err := svc.Save(proj, "brief", "discovery", content, "run_1")
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	full := filepath.Join(root, a.Path)
	data, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("artifact file not found: %v", err)
	}
	if string(data) != content {
		t.Errorf("content mismatch: %q", data)
	}
	sum := sha256.Sum256([]byte(content))
	if a.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("sha256 = %q", a.SHA256)
	}
	if a.SizeBytes != int64(len(content)) {
		t.Errorf("size = %d", a.SizeBytes)
	}
	if !strings.Contains(a.Path, filepath.Join(".obelix", "artifacts", "discovery")) {
		t.Errorf("path = %q", a.Path)
	}
	list, err := store.ListArtifacts(proj.ID)
	if err != nil || len(list) != 1 {
		t.Errorf("ListArtifacts = %v, %v", list, err)
	}
	if list[0].RunID != "run_1" {
		t.Errorf("artifact run linkage = %q, want run_1", list[0].RunID)
	}
}

func TestSaveRejectsTraversal(t *testing.T) {
	svc, _, proj, _ := newTestEnv(t)
	for _, bad := range []string{"../outside", "/abs/path", "../../.."} {
		if _, err := svc.Save(proj, "brief", bad, "x", ""); err == nil {
			t.Errorf("subDir %q must be rejected", bad)
		}
	}
	// The kind becomes part of the file name and must never escape either.
	for _, bad := range []string{"", "../x", "../../x", "a/b", "/abs", ".."} {
		if _, err := svc.Save(proj, bad, "discovery", "x", ""); err == nil {
			t.Errorf("kind %q must be rejected", bad)
		}
	}
	// A clean relative subdirectory is fine.
	if _, err := svc.Save(proj, "brief", "a/b", "x", "run_1"); err != nil {
		t.Errorf("nested subdirectory must be allowed: %v", err)
	}
}
