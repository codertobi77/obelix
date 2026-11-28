package project

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
)

func newTestService(t *testing.T) (*Service, *storage.Store) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := storage.Open(filepath.Join(dir, "data", "obelix.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(); err != nil {
		t.Fatal(err)
	}
	clock := core.Clock(func() time.Time { return time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC) })
	return New(s, clock), s
}

func TestInitCreatesMarkerAndRegisters(t *testing.T) {
	svc, store := newTestService(t)
	root := t.TempDir()
	p, err := svc.Init(root)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if p.Name != filepath.Base(root) {
		t.Errorf("name = %q", p.Name)
	}
	if st, err := os.Stat(filepath.Join(root, ".obelix", "config.yaml")); err != nil || st.IsDir() {
		t.Errorf(".obelix/config.yaml must be created: %v", err)
	}
	if got, err := store.GetProjectByPath(root); err != nil || got.ID != p.ID {
		t.Errorf("project not registered: %v, %v", got, err)
	}
	events, _ := store.ListEvents(p.ID, 0)
	if len(events) != 1 || events[0].Kind != "project.initialized" {
		t.Errorf("events = %+v", events)
	}
}

func TestInitIsIdempotentAndKeepsExistingFiles(t *testing.T) {
	svc, _ := newTestService(t)
	root := t.TempDir()
	cfg := filepath.Join(root, ".obelix", "config.yaml")
	if err := os.MkdirAll(filepath.Join(root, ".obelix"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("agent:\n  timeout: 42\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p1, err := svc.Init(root)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(cfg)
	if err != nil || string(data) != "agent:\n  timeout: 42\n" {
		t.Errorf("existing config must not be overwritten, got: %q", data)
	}
	p2, err := svc.Init(root)
	if err != nil {
		t.Fatal(err)
	}
	if p1.ID != p2.ID {
		t.Errorf("re-init must reuse the project, got %s then %s", p1.ID, p2.ID)
	}
	if n, _ := svc.Current(root); n == nil {
		_ = n
	}
}

func TestCurrentWalksUpAndReportsMissing(t *testing.T) {
	svc, _ := newTestService(t)
	root := t.TempDir()
	if _, err := svc.Init(root); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := svc.Current(sub)
	if err != nil {
		t.Fatalf("Current(sub): %v", err)
	}
	if p.RootPath != root {
		t.Errorf("resolved root = %q, want %q", p.RootPath, root)
	}
	if _, err := svc.Current(t.TempDir()); !errors.Is(err, ErrNotInitialized) {
		t.Errorf("uninitialized dir must return ErrNotInitialized, got: %v", err)
	}
}
