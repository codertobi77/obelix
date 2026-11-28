// Package artifact records and stores the documents produced during
// workflows. File contents live inside the project directory; the
// database keeps metadata and references only.
package artifact

import (
	"crypto/rand"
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

// Save writes content under .obelix/artifacts/<subDir>/<kind>-<ts>-<rand>.md
// inside the project and records the artifact metadata. The destination
// directory is resolved through symlinks and confined to the project; the
// file is written to a temporary file in the same verified directory,
// fsynced and renamed atomically. subDir must be a clean relative path
// without traversal; kind must be a plain file name. runID links the
// artifact to the workflow run that produced it (empty for artifacts
// created outside a run).
//
// Atomicity limits, stated honestly: the file write and the SQLite row
// are not a distributed transaction. The row is created only after the
// file is in place, so a crash can leave an orphan file (ignored by
// evidence, which is database-driven) but never a row without its file.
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

	// Confine the destination directory to the project, following
	// symlinks — checked before creation and re-checked after, so a
	// symlinked artifacts subdirectory pointing outside the project is
	// refused and nothing is written through it.
	dir, err := core.ResolveWithin(proj.RootPath, filepath.Join(BaseDir, clean))
	if err != nil {
		return nil, fmt.Errorf("artifact destination: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create artifact directory: %w", err)
	}
	if dir, err = core.ResolveWithin(proj.RootPath, filepath.Join(BaseDir, clean)); err != nil {
		return nil, fmt.Errorf("artifact destination: %w", err)
	}

	name := fmt.Sprintf("%s-%s-%s.md", kind, now.UTC().Format("20060102-150405"), randomSuffix())
	full := filepath.Join(dir, name)
	if _, err := os.Stat(full); err == nil {
		return nil, fmt.Errorf("artifact file %q already exists", name)
	}

	tmp, err := os.CreateTemp(dir, name+".tmp-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary artifact: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	if _, err := tmp.WriteString(content); err != nil {
		cleanup()
		return nil, fmt.Errorf("write artifact: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return nil, fmt.Errorf("sync artifact: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return nil, fmt.Errorf("close artifact: %w", err)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		cleanup()
		return nil, fmt.Errorf("finalize artifact: %w", err)
	}
	if err := os.Rename(tmpName, full); err != nil {
		cleanup()
		return nil, fmt.Errorf("finalize artifact: %w", err)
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

// randomSuffix returns 6 hex characters so concurrent attempts never
// collide on the same artifact file name.
func randomSuffix() string {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano()%(1<<24))
	}
	return hex.EncodeToString(b[:])
}
