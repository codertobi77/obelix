// Package artifact records and stores the documents produced during
// workflows. File contents live inside the project directory; the
// database keeps metadata, provenance and hashes only.
package artifact

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/project"
	"github.com/obelix-agency/obelix/internal/storage"
)

// BaseDir is where artifacts are written inside a project.
const BaseDir = project.MarkerDir + "/artifacts"

// Bounds for a multi-file artifact snapshot. A manifest describes a
// directory; it is never built by loading every file into memory.
const (
	MaxManifestFiles = 5000
	MaxManifestBytes = 256 << 20
)

// Provenance records where an artifact came from. The database stores the
// JSON form and the dedicated columns; it never contains a secret value.
type Provenance struct {
	Producer       string `json:"producer,omitempty"` // obelix | agent:<id> | human:<name>
	AgentID        string `json:"agent_id,omitempty"`
	Step           string `json:"step,omitempty"`
	TaskID         string `json:"task_id,omitempty"`
	AttemptID      string `json:"attempt_id,omitempty"`
	ChangeSetID    string `json:"change_set_id,omitempty"`
	VerificationID string `json:"verification_id,omitempty"`
	Source         string `json:"source,omitempty"` // agent-stdout, engine, export
}

// Options describes one artifact save. The zero Format keeps the historical
// Markdown behavior; provenance fields are optional.
type Options struct {
	Kind       string
	SubDir     string
	Content    string
	RunID      string
	Format     Format
	Provenance Provenance
}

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

// Save writes Markdown content under
// .obelix/artifacts/<subDir>/<kind>-<ts>-<rand>.md and records the
// metadata. It is the historical API and keeps its exact behavior; use
// SaveWith for another format or for provenance.
func (s *Service) Save(proj *storage.Project, kind, subDir, content, runID string) (*storage.Artifact, error) {
	return s.SaveWith(proj, Options{
		Kind: kind, SubDir: subDir, Content: content, RunID: runID, Format: Markdown,
	})
}

// SaveWith writes content inside the project and records the artifact with
// its format, MIME type and provenance. The destination directory is
// resolved through symlinks and confined to the project; the file is
// written to a temporary file in the same verified directory, fsynced and
// renamed atomically. subDir must be a clean relative path without
// traversal; kind must be a plain file name.
//
// Atomicity limits, stated honestly: the file write and the SQLite row are
// not a distributed transaction. The row is created only after the file is
// in place, so a crash can leave an orphan file (ignored by evidence, which
// is database-driven) but never a row without its file.
func (s *Service) SaveWith(proj *storage.Project, opts Options) (*storage.Artifact, error) {
	if _, ok := baseName(opts.Kind); !ok {
		return nil, fmt.Errorf("artifact kind %q must be a plain name", opts.Kind)
	}
	clean := filepath.Clean(opts.SubDir)
	if clean == "." || clean == "" {
		clean = ""
	} else if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return nil, fmt.Errorf("artifact subdirectory %q must stay inside the project", opts.SubDir)
	}
	format := opts.Format
	if format == "" {
		format = Markdown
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

	name := fmt.Sprintf("%s-%s-%s%s", opts.Kind, now.UTC().Format("20060102-150405"), randomSuffix(), format.Extension())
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
	if _, err := tmp.WriteString(opts.Content); err != nil {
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

	sum := sha256.Sum256([]byte(opts.Content))
	rel, err := filepath.Rel(proj.RootPath, full)
	if err != nil {
		return nil, err
	}
	provenance, err := json.Marshal(opts.Provenance)
	if err != nil {
		return nil, fmt.Errorf("encode provenance: %w", err)
	}
	a := &storage.Artifact{
		ID:          core.NewID("art"),
		ProjectID:   proj.ID,
		RunID:       opts.RunID,
		TaskID:      opts.Provenance.TaskID,
		Step:        opts.Provenance.Step,
		AttemptID:   opts.Provenance.AttemptID,
		ChangeSetID: opts.Provenance.ChangeSetID,
		Kind:        opts.Kind,
		Path:        rel,
		SHA256:      hex.EncodeToString(sum[:]),
		SizeBytes:   int64(len(opts.Content)),
		Format:      string(format),
		MIME:        format.MIME(),
		Provenance:  string(provenance),
		Validation:  storage.ArtifactUnvalidated,
		CreatedAt:   core.FormatTime(now),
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
			Payload:    fmt.Sprintf(`{"artifact_id":%q,"path":%q,"run_id":%q,"format":%q}`, a.ID, a.Path, a.RunID, a.Format),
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

// Verify recomputes the size and SHA-256 of an artifact file. It refuses a
// path escaping the project, a symlink, a size change and a content change.
// It does not mutate the row: the caller records the outcome.
func (s *Service) Verify(proj *storage.Project, a storage.Artifact) error {
	full, err := core.ResolveWithin(proj.RootPath, a.Path)
	if err != nil {
		return fmt.Errorf("artifact %s path: %w", a.ID, err)
	}
	info, err := os.Lstat(full)
	if err != nil {
		return fmt.Errorf("artifact %s is unreadable: %w", a.ID, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("artifact %s is a symlink", a.ID)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("artifact %s is not a regular file", a.ID)
	}
	if info.Size() != a.SizeBytes {
		return fmt.Errorf("artifact %s size changed: %d bytes, recorded %d", a.ID, info.Size(), a.SizeBytes)
	}
	f, err := os.Open(full)
	if err != nil {
		return fmt.Errorf("artifact %s is unreadable: %w", a.ID, err)
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return fmt.Errorf("artifact %s is unreadable: %w", a.ID, err)
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != a.SHA256 {
		return fmt.Errorf("artifact %s content changed: sha256 %s, recorded %s", a.ID, got, a.SHA256)
	}
	return nil
}

// ManifestDocument is the JSON manifest written next to a multi-file
// artifact or an explicit export.
type ManifestDocument struct {
	ID        string           `json:"id"`
	Name      string           `json:"name"`
	RunID     string           `json:"run_id,omitempty"`
	CreatedAt string           `json:"created_at"`
	Files     []ManifestFile   `json:"files"`
	Artifacts []ManifestRecord `json:"artifacts,omitempty"`
}

// ManifestFile is one file of a manifest.
type ManifestFile struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
	Format    string `json:"format,omitempty"`
	MIME      string `json:"mime,omitempty"`
}

// ManifestRecord is one artifact entry of an export manifest.
type ManifestRecord struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Format     string `json:"format"`
	MIME       string `json:"mime"`
	Path       string `json:"path"` // inside the export directory
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
	RunID      string `json:"run_id,omitempty"`
	Step       string `json:"step,omitempty"`
	Provenance string `json:"provenance,omitempty"`
}

// Snapshot records a multi-file artifact: it inventories a directory of the
// project artifact tree, writes manifest.json inside it, and persists the
// manifest plus one row per file. Symlinks and special files are refused,
// and both the file count and the total size are bounded.
func (s *Service) Snapshot(proj *storage.Project, name, subDir, runID string) (*storage.ArtifactManifest, error) {
	if _, ok := baseName(name); !ok {
		return nil, fmt.Errorf("artifact manifest name %q must be a plain name", name)
	}
	clean := filepath.Clean(subDir)
	if clean == "." || clean == "" {
		clean = ""
	} else if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return nil, fmt.Errorf("artifact subdirectory %q must stay inside the project", subDir)
	}
	dir, err := core.ResolveWithin(proj.RootPath, filepath.Join(BaseDir, clean))
	if err != nil {
		return nil, fmt.Errorf("artifact manifest destination: %w", err)
	}
	files, total, err := inventory(dir)
	if err != nil {
		return nil, err
	}
	now := core.FormatTime(s.clock())
	doc := ManifestDocument{ID: core.NewID("mnf"), Name: name, RunID: runID, CreatedAt: now}
	doc.Files = files
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode manifest: %w", err)
	}
	manifestPath := filepath.Join(dir, "manifest.json")
	if err := writeAtomic(manifestPath, encoded); err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(proj.RootPath, manifestPath)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(encoded)
	m := storage.ArtifactManifest{
		ID: doc.ID, ProjectID: proj.ID, RunID: runID, Name: name, Path: rel,
		SHA256: hex.EncodeToString(sum[:]), FileCount: len(files), SizeBytes: total, CreatedAt: now,
	}
	rows := make([]storage.ArtifactManifestFile, 0, len(files))
	for _, f := range files {
		rows = append(rows, storage.ArtifactManifestFile{
			ID: core.NewID("mff"), ManifestID: m.ID, Path: f.Path, SHA256: f.SHA256,
			SizeBytes: f.SizeBytes, Format: f.Format, MIME: f.MIME,
		})
	}
	if err := s.store.CreateArtifactManifest(m, rows); err != nil {
		return nil, err
	}
	return &m, nil
}

// inventory lists the regular files of a directory with their hashes. The
// manifest.json itself is excluded so a re-run stays stable.
func inventory(dir string) ([]ManifestFile, int64, error) {
	var files []ManifestFile
	var total int64
	var count int
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if filepath.ToSlash(rel) == "manifest.json" {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("manifest refuses symlink %q", rel)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("manifest refuses special file %q", rel)
		}
		count++
		if count > MaxManifestFiles {
			return fmt.Errorf("manifest exceeds %d files", MaxManifestFiles)
		}
		total += info.Size()
		if total > MaxManifestBytes {
			return fmt.Errorf("manifest exceeds %d bytes", int64(MaxManifestBytes))
		}
		sum, err := hashFile(path)
		if err != nil {
			return err
		}
		format := formatForExtension(path)
		files = append(files, ManifestFile{
			Path: filepath.ToSlash(rel), SHA256: sum, SizeBytes: info.Size(),
			Format: string(format), MIME: format.MIME(),
		})
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, total, err
}

// Export copies the given artifacts into dir under files/, writes
// manifest.json, and returns the manifest path. Every source path is
// confined to the project; an existing destination file is never
// overwritten. Export is explicit and never touches the project itself.
func (s *Service) Export(proj *storage.Project, artifacts []storage.Artifact, dir string) (string, error) {
	if proj == nil {
		return "", fmt.Errorf("export: project is required")
	}
	if strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("an explicit export directory is required")
	}
	base, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := checkArtifactExportDestination(base); err != nil {
		return "", err
	}
	type item struct {
		a   storage.Artifact
		src string
	}
	var items []item
	for _, a := range artifacts {
		src, err := core.ResolveWithin(proj.RootPath, a.Path)
		if err != nil {
			return "", fmt.Errorf("artifact %s path: %w", a.ID, err)
		}
		if err := s.Verify(proj, a); err != nil {
			return "", err
		}
		items = append(items, item{a: a, src: src})
	}
	parent := filepath.Dir(base)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", fmt.Errorf("create export parent: %w", err)
	}
	tmp, err := os.MkdirTemp(parent, ".obelix-artifact-export-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := os.MkdirAll(filepath.Join(tmp, "files"), 0o755); err != nil {
		return "", err
	}
	now := core.FormatTime(s.clock())
	doc := ManifestDocument{ID: core.NewID("exp"), Name: "export", CreatedAt: now}
	for _, it := range items {
		dest := filepath.Join(tmp, "files", it.a.ID+"-"+filepath.Base(it.a.Path))
		if err := copyExclusive(it.src, dest, it.a.SHA256); err != nil {
			return "", err
		}
		doc.Artifacts = append(doc.Artifacts, ManifestRecord{
			ID: it.a.ID, Kind: it.a.Kind, Format: it.a.Format, MIME: it.a.MIME,
			Path:   filepath.ToSlash(filepath.Join("files", filepath.Base(dest))),
			SHA256: it.a.SHA256, SizeBytes: it.a.SizeBytes, RunID: it.a.RunID,
			Step: it.a.Step, Provenance: it.a.Provenance,
		})
	}
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode export manifest: %w", err)
	}
	manifestPath := filepath.Join(tmp, "manifest.json")
	mf, err := os.OpenFile(manifestPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", fmt.Errorf("write export manifest: %w", err)
	}
	if _, err := mf.Write(encoded); err != nil {
		mf.Close()
		return "", fmt.Errorf("write export manifest: %w", err)
	}
	if err := mf.Close(); err != nil {
		return "", fmt.Errorf("write export manifest: %w", err)
	}
	if err := publishArtifactExportDir(tmp, base); err != nil {
		return "", err
	}
	return filepath.Join(base, "manifest.json"), nil
}

// checkArtifactExportDestination refuses symlinked destination
// components and a non-empty existing destination.
func checkArtifactExportDestination(base string) error {
	parts := strings.Split(base, string(filepath.Separator))
	cur := string(filepath.Separator)
	for _, part := range parts {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			break
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing export destination with symlinked component %q", cur)
		}
	}
	info, err := os.Lstat(base)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("export destination %q exists and is not a directory", base)
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("export destination %q already exists and is not empty", base)
	}
	return nil
}

func publishArtifactExportDir(tmp, base string) error {
	if _, err := os.Lstat(base); err == nil {
		if err := os.Remove(base); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(tmp, base); err != nil {
		_ = os.MkdirAll(base, 0o755)
		return err
	}
	return nil
}

func copyExclusive(src, dest, wantSHA string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open artifact: %w", err)
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("artifact source is not a regular file")
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("create export file: %w", err)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, h), in); err != nil {
		out.Close()
		os.Remove(dest)
		return fmt.Errorf("copy artifact: %w", err)
	}
	if err := out.Close(); err != nil {
		os.Remove(dest)
		return fmt.Errorf("close export file: %w", err)
	}
	if wantSHA != "" && hex.EncodeToString(h.Sum(nil)) != wantSHA {
		os.Remove(dest)
		return fmt.Errorf("artifact content changed during export")
	}
	return nil
}

func writeAtomic(full string, data []byte) error {
	dir := filepath.Dir(full)
	tmp, err := os.CreateTemp(dir, ".manifest-*.tmp")
	if err != nil {
		return fmt.Errorf("create manifest: %w", err)
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("write manifest: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("sync manifest: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("close manifest: %w", err)
	}
	if err := os.Rename(name, full); err != nil {
		os.Remove(name)
		return fmt.Errorf("finalize manifest: %w", err)
	}
	return nil
}

func hashFile(full string) (string, error) {
	f, err := os.Open(full)
	if err != nil {
		return "", fmt.Errorf("open %q: %w", full, err)
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return "", fmt.Errorf("hash %q: %w", full, err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func formatForExtension(name string) Format {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".json":
		return JSON
	case ".diff", ".patch":
		return Diff
	case ".md", ".markdown":
		return Markdown
	case ".bin":
		return Binary
	default:
		return Text
	}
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
