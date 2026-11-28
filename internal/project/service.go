// Package project manages Obelix projects: the .obelix workspace marker
// inside a repository and their registration in the central database.
package project

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
)

// ErrNotInitialized is returned when the current directory (or any of its
// parents) is not an initialized Obelix project.
var ErrNotInitialized = errors.New("workspace not initialized in this directory (or any parent): run `obelix init`")

// MarkerDir is the per-project directory Obelix creates inside a repo.
const MarkerDir = ".obelix"

// Service registers and resolves projects.
type Service struct {
	store *storage.Store
	clock core.Clock
}

// New builds a project service.
func New(store *storage.Store, clock core.Clock) *Service {
	return &Service{store: store, clock: clock}
}

// Init prepares the current directory as an Obelix project: it creates
// .obelix/ with an empty project configuration when missing, then
// registers (or refreshes) the project in the database. Existing files
// are never overwritten, so Init is idempotent.
func (s *Service) Init(cwd string) (*storage.Project, error) {
	root, err := filepath.Abs(cwd)
	if err != nil {
		return nil, fmt.Errorf("resolve project root: %w", err)
	}
	st, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("project root %q is not accessible: %w", root, err)
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("project root %q is not a directory", root)
	}
	dir := filepath.Join(root, MarkerDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", MarkerDir, err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	fresh := true
	if _, err := os.Stat(cfgPath); err == nil {
		fresh = false
	} else if err := os.WriteFile(cfgPath, []byte("# Obelix project configuration. Overrides ~/.obelix/config.yaml.\n"), 0o644); err != nil {
		return nil, fmt.Errorf("write %s: %w", cfgPath, err)
	}

	now := core.FormatTime(s.clock())
	existing, err := s.store.GetProjectByPath(root)
	switch {
	case err == nil:
		_ = s.store.TouchProject(existing.ID, now)
		if fresh {
			existing.UpdatedAt = now
		}
		return existing, nil
	case errors.Is(err, storage.ErrNotFound):
		p := &storage.Project{
			ID:        core.NewID("prj"),
			Name:      filepath.Base(root),
			RootPath:  root,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := s.store.CreateProject(*p); err != nil {
			return nil, err
		}
		if _, err := s.store.AppendEvent(storage.Event{
			OccurredAt: now,
			ProjectID:  p.ID,
			Actor:      "obelix",
			Kind:       "project.initialized",
			Subject:    p.Name,
			Payload:    fmt.Sprintf(`{"root_path":%q,"fresh":%v}`, root, fresh),
		}); err != nil {
			return nil, err
		}
		return p, nil
	default:
		return nil, err
	}
}

// Current resolves the active project for dir by walking up the tree to
// the nearest .obelix marker, then looking it up in the database.
func (s *Service) Current(dir string) (*storage.Project, error) {
	dir = filepath.Clean(dir)
	for {
		marker := filepath.Join(dir, MarkerDir)
		if st, err := os.Stat(marker); err == nil && st.IsDir() {
			abs, err := filepath.Abs(dir)
			if err != nil {
				return nil, err
			}
			p, err := s.store.GetProjectByPath(abs)
			if errors.Is(err, storage.ErrNotFound) {
				return nil, ErrNotInitialized
			}
			return p, err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, ErrNotInitialized
		}
		dir = parent
	}
}
