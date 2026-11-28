// Package artifact records and stores the documents produced during
// workflows. File contents live inside the project directory; the
// database keeps metadata and references only.
package artifact

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/project"
	"github.com/obelix-agency/obelix/internal/storage"
)

// BaseDir is where artifacts are written inside a project.
const BaseDir = project.MarkerDir + "/artifacts"

// Service saves artifacts on disk and registers their metadata.
type Service struct {
	store *storage.Store
	clock core.Clock
}

// New builds an artifact service.
func New(store *storage.Store, clock core.Clock) *Service {
	return &Service{store: store, clock: clock}
}

// atomic runs fn inside a transaction unless the caller already provides
// one, keeping the artifact row and its event coherent.
func (s *Service) atomic(fn func(tx *storage.Store) error) error {
	if s.store.InTx() {
		return fn(s.store)
	}
	return s.store.Tx(fn)
}

// Save writes content under .obelix/artifacts/<subDir>/<kind>-<ts>.md
// inside the project and records the artifact metadata. subDir must be a
// clean relative path without traversal; kind must be a plain file name.
// runID links the artifact to the workflow run that produced it (empty
// for artifacts created outside a run). The file write happens first;
// the database row and its event commit atomically.
func (s *Service) Save(proj *storage.Project, kind, subDir, content, runID string) (*storage.Artifact, error) {
	if kind == "" || kind != filepath.Base(kind) || strings.Contains(kind, "..") || strings.ContainsAny(kind, `/\`) {
		return nil, fmt.Errorf("artifact kind %q must be a plain name", kind)
	}
	clean := filepath.Clean(subDir)
	if clean == "." || clean == "" {
		clean = ""
	} else if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return nil, fmt.Errorf("artifact subdirectory %q must stay inside the project", subDir)
	}
	now := s.clock()
	dir := filepath.Join(proj.RootPath, BaseDir, clean)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create artifact directory: %w", err)
	}
	name := fmt.Sprintf("%s-%s.md", kind, now.UTC().Format("20060102-150405"))
	full := filepath.Join(dir, name)
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		return nil, fmt.Errorf("write artifact: %w", err)
	}
	sum := sha256.Sum256([]byte(content))
	rel, err := filepath.Rel(proj.RootPath, full)
	if err != nil {
		return nil, err
	}
	a := &storage.Artifact{
		ID:        core.NewID("art"),
		ProjectID: proj.ID,
		RunID:     runID,
		Kind:      kind,
		Path:      rel,
		SHA256:    hex.EncodeToString(sum[:]),
		SizeBytes: int64(len(content)),
		CreatedAt: core.FormatTime(now),
	}
	if err := s.atomic(func(tx *storage.Store) error {
		if err := tx.CreateArtifact(*a); err != nil {
			return err
		}
		_, err := tx.AppendEvent(storage.Event{
			OccurredAt: core.FormatTime(time.Now()),
			ProjectID:  proj.ID,
			Actor:      "obelix",
			Kind:       "artifact.saved",
			Subject:    a.Kind,
			Payload:    fmt.Sprintf(`{"artifact_id":%q,"path":%q,"run_id":%q}`, a.ID, a.Path, a.RunID),
		})
		return err
	}); err != nil {
		return nil, err
	}
	return a, nil
}

// List returns the artifacts of a project.
func (s *Service) List(projectID string) ([]storage.Artifact, error) {
	return s.store.ListArtifacts(projectID)
}
