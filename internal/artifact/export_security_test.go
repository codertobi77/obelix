package artifact

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obelix-agency/obelix/internal/storage"
)

func TestExportRefusesExistingManifestAndSymlinkDestination(t *testing.T) {
	svc, _, proj, _ := newTestEnv(t)
	a, err := svc.Save(proj, "brief", "discovery", "# Brief\n", "run_1")
	if err != nil {
		t.Fatal(err)
	}
	occupied := filepath.Join(t.TempDir(), "occupied")
	if err := os.MkdirAll(occupied, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(occupied, "manifest.json"), []byte("keepme"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Export(proj, []storage.Artifact{*a}, occupied); err == nil {
		t.Fatal("export into a non-empty destination must be refused")
	}
	data, err := os.ReadFile(filepath.Join(occupied, "manifest.json"))
	if err != nil || string(data) != "keepme" {
		t.Fatalf("existing manifest altered: %q (%v)", data, err)
	}

	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Export(proj, []storage.Artifact{*a}, filepath.Join(link, "out")); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlinked destination must be refused, got %v", err)
	}
}
