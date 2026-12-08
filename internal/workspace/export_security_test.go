package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func hashOf(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

func TestExportRefusesSymlinkToOutsideSecret(t *testing.T) {
	ws := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ws, "leak")); err != nil {
		t.Fatal(err)
	}
	cs := &ChangeSet{
		Path: ws,
		Added: []Change{{
			Path: "leak", Status: "created", Mode: "symlink", Binary: true,
			SHA256: hashOf(outside),
		}},
	}
	dest := filepath.Join(t.TempDir(), "export")
	err := cs.Export(dest)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink export must be refused, got %v", err)
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatalf("no export destination may be published, stat err = %v", statErr)
	}
}

func TestExportRefusesSymlinkWithoutRecordedMode(t *testing.T) {
	ws := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ws, "leak.txt")); err != nil {
		t.Fatal(err)
	}
	cs := &ChangeSet{
		Path: ws,
		Added: []Change{{
			Path: "leak.txt", Status: "created", Size: 10, SHA256: hashOf("top-secret"),
		}},
	}
	dest := filepath.Join(t.TempDir(), "export")
	if err := cs.Export(dest); err == nil {
		t.Fatal("a symlink discovered at export time must be refused even without a recorded mode")
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatalf("no export destination may be published, stat err = %v", statErr)
	}
}

func TestExportRefusesModifiedAfterCapture(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	cs := &ChangeSet{
		Path: ws,
		Added: []Change{{
			Path: "a.txt", Status: "created", Size: 8, SHA256: hashOf("original"),
		}},
	}
	dest := filepath.Join(t.TempDir(), "export")
	if err := cs.Export(dest); err == nil {
		t.Fatal("a file modified after capture must be refused")
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatalf("no export destination may be published, stat err = %v", statErr)
	}
}

func TestExportRefusesSymlinkedDestinationAndNonEmpty(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	cs := &ChangeSet{
		Path: ws,
		Added: []Change{{
			Path: "a.txt", Status: "created", Size: 5, SHA256: hashOf("hello"),
		}},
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
	if err := cs.Export(filepath.Join(link, "out")); err == nil {
		t.Fatal("a symlinked destination component must be refused")
	}
	occupied := filepath.Join(base, "occupied")
	if err := os.MkdirAll(occupied, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(occupied, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cs.Export(occupied); err == nil {
		t.Fatal("a non-empty destination must be refused")
	}
	data, err := os.ReadFile(filepath.Join(occupied, "keep.txt"))
	if err != nil || string(data) != "keep" {
		t.Fatalf("existing destination content altered: %q (%v)", data, err)
	}
}

func TestExportPublishesVerifiedContentOnce(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	cs := &ChangeSet{
		Path: ws,
		Added: []Change{{
			Path: "a.txt", Status: "created", Size: 5, SHA256: hashOf("hello"),
		}},
	}
	dest := filepath.Join(t.TempDir(), "export")
	if err := cs.Export(dest); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dest, "files", "a.txt"))
	if err != nil || string(data) != "hello" {
		t.Fatalf("exported content = %q (%v)", data, err)
	}
	if _, err := os.Stat(filepath.Join(dest, "manifest.json")); err != nil {
		t.Fatalf("export manifest missing: %v", err)
	}
	if err := cs.Export(dest); err == nil {
		t.Fatal("a second export into the same destination must be refused")
	}
}
