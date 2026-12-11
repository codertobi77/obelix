package orchestration

// Regression tests for AUD-A502-1: collectUpstream must select the latest
// artifact with the same canonical time order (instant, then id) used by
// ListArtifacts, evidence.go and verify/artifactsChecker.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/workflow"
)

func upstreamTestEnv(t *testing.T) (*Engine, *storage.Project) {
	t.Helper()
	root := t.TempDir()
	store, err := storage.Open(filepath.Join(root, "probe.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	proj := &storage.Project{ID: "prj_probe", Name: "probe", RootPath: root}
	if err := store.CreateProject(*proj); err != nil {
		t.Fatal(err)
	}
	return &Engine{deps: Deps{Store: store}}, proj
}

func upstreamAddArtifact(t *testing.T, e *Engine, proj *storage.Project, id, kind, rel, content, createdAt string) {
	t.Helper()
	full := filepath.Join(proj.RootPath, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(content))
	a := storage.Artifact{
		ID: id, ProjectID: proj.ID, RunID: "run_probe", Kind: kind,
		Path: rel, SHA256: hex.EncodeToString(sum[:]),
		SizeBytes: int64(len(content)), CreatedAt: createdAt,
	}
	if err := e.deps.Store.CreateArtifact(a); err != nil {
		t.Fatal(err)
	}
}

func upstreamDocs(t *testing.T, e *Engine, proj *storage.Project, kinds ...string) ([]UpstreamDoc, []string, error) {
	t.Helper()
	run := &storage.WorkflowRun{ID: "run_probe", ProjectID: proj.ID}
	return e.collectUpstream(proj, run, workflow.Step{Upstream: kinds})
}

func upstreamContent(t *testing.T, e *Engine, proj *storage.Project, kind string) string {
	t.Helper()
	docs, _, err := upstreamDocs(t, e, proj, kind)
	if err != nil {
		t.Fatalf("collectUpstream: %v", err)
	}
	if len(docs) != 1 {
		t.Fatalf("docs = %+v, want one entry", docs)
	}
	return docs[0].Content
}

// Equal instants are ordered by id; the last row (art_z) is the latest,
// even when it was inserted first.
func TestUpstreamEqualInstantUsesStorageTieBreaker(t *testing.T) {
	e, proj := upstreamTestEnv(t)
	ts := "2026-12-10T10:00:00.123000000Z"
	upstreamAddArtifact(t, e, proj, "art_z", "brief", ".obelix/artifacts/z.md", "SECOND", ts)
	upstreamAddArtifact(t, e, proj, "art_a", "brief", ".obelix/artifacts/a.md", "FIRST", ts)
	if got := upstreamContent(t, e, proj, "brief"); got != "SECOND" {
		t.Fatalf("upstream = %q, want SECOND (SQL id tie-breaker)", got)
	}
}

// .123Z is 123 ms; .123000001Z is one nanosecond later and must win even
// though the raw strings compare the other way round.
func TestUpstreamMixedPrecisionUsesExactInstant(t *testing.T) {
	e, proj := upstreamTestEnv(t)
	upstreamAddArtifact(t, e, proj, "art_leg", "brief", ".obelix/artifacts/leg.md", "LEGACY", "2026-12-10T10:00:00.123Z")
	upstreamAddArtifact(t, e, proj, "art_cur", "brief", ".obelix/artifacts/cur.md", "CURRENT", "2026-12-10T10:00:00.123000001Z")
	if got := upstreamContent(t, e, proj, "brief"); got != "CURRENT" {
		t.Fatalf("upstream = %q, want CURRENT (1 ns later)", got)
	}
}

// Equal instants expressed with different offsets are still ordered by the
// canonical instant, not by text or by id.
func TestUpstreamOffsetUsesCanonicalInstant(t *testing.T) {
	e, proj := upstreamTestEnv(t)
	upstreamAddArtifact(t, e, proj, "art_z", "brief", ".obelix/artifacts/z.md", "EARLY", "2026-12-10T00:00:00.4Z")
	upstreamAddArtifact(t, e, proj, "art_a", "brief", ".obelix/artifacts/a.md", "LATE", "2026-12-10T01:00:00.5+01:00")
	if got := upstreamContent(t, e, proj, "brief"); got != "LATE" {
		t.Fatalf("upstream = %q, want LATE (00:00:00.5Z)", got)
	}
}

// With several rows of one kind, the last one in storage order is passed on.
func TestUpstreamPicksLastOfSeveralArtifacts(t *testing.T) {
	e, proj := upstreamTestEnv(t)
	upstreamAddArtifact(t, e, proj, "art_c", "brief", ".obelix/artifacts/c.md", "THIRD", "2026-12-10T10:00:00.300000000Z")
	upstreamAddArtifact(t, e, proj, "art_a", "brief", ".obelix/artifacts/a.md", "FIRST", "2026-12-10T10:00:00.100000000Z")
	upstreamAddArtifact(t, e, proj, "art_b", "brief", ".obelix/artifacts/b.md", "SECOND", "2026-12-10T10:00:00.200000000Z")
	if got := upstreamContent(t, e, proj, "brief"); got != "THIRD" {
		t.Fatalf("upstream = %q, want THIRD", got)
	}
}

// The selection is per kind: one latest artifact for each requested kind.
func TestUpstreamSelectsIndependentlyPerKind(t *testing.T) {
	e, proj := upstreamTestEnv(t)
	upstreamAddArtifact(t, e, proj, "art_b1", "brief", ".obelix/artifacts/b1.md", "BRIEF-OLD", "2026-12-10T10:00:00.100000000Z")
	upstreamAddArtifact(t, e, proj, "art_b2", "brief", ".obelix/artifacts/b2.md", "BRIEF-NEW", "2026-12-10T10:00:00.300000000Z")
	upstreamAddArtifact(t, e, proj, "art_r1", "report", ".obelix/artifacts/r1.md", "REPORT-NEW", "2026-12-10T10:00:00.400000000Z")
	upstreamAddArtifact(t, e, proj, "art_r0", "report", ".obelix/artifacts/r0.md", "REPORT-OLD", "2026-12-10T10:00:00.200000000Z")
	docs, _, err := upstreamDocs(t, e, proj, "brief", "report")
	if err != nil {
		t.Fatalf("collectUpstream: %v", err)
	}
	got := map[string]string{}
	for _, d := range docs {
		got[d.Kind] = d.Content
	}
	if got["brief"] != "BRIEF-NEW" || got["report"] != "REPORT-NEW" {
		t.Fatalf("upstream by kind = %+v, want the latest of each", got)
	}
}

// A newer artifact whose file is unreadable is an integrity failure; the
// engine must not silently fall back to an older valid artifact.
func TestUpstreamLatestUnreadableDoesNotFallBack(t *testing.T) {
	e, proj := upstreamTestEnv(t)
	upstreamAddArtifact(t, e, proj, "art_old", "brief", ".obelix/artifacts/old.md", "OLD-OK", "2026-12-10T10:00:00.100000000Z")
	upstreamAddArtifact(t, e, proj, "art_new", "brief", ".obelix/artifacts/missing.md", "NEW", "2026-12-10T10:00:00.200000000Z")
	if err := os.Remove(filepath.Join(proj.RootPath, ".obelix/artifacts/missing.md")); err != nil {
		t.Fatal(err)
	}
	_, _, err := upstreamDocs(t, e, proj, "brief")
	if !errors.Is(err, ErrUpstreamIntegrity) {
		t.Fatalf("err = %v, want ErrUpstreamIntegrity (no fallback to older artifact)", err)
	}
}

// A newer artifact whose recorded hash does not match its bytes is also an
// integrity failure, with the same no-fallback guarantee.
func TestUpstreamLatestHashMismatchDoesNotFallBack(t *testing.T) {
	e, proj := upstreamTestEnv(t)
	upstreamAddArtifact(t, e, proj, "art_old", "brief", ".obelix/artifacts/old.md", "OLD-OK", "2026-12-10T10:00:00.100000000Z")
	upstreamAddArtifact(t, e, proj, "art_new", "brief", ".obelix/artifacts/new.md", "NEW-BAD-HASH", "2026-12-10T10:00:00.200000000Z")
	stored, err := e.deps.Store.ListArtifacts(proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	var wrong string
	for _, a := range stored {
		if a.ID == "art_new" {
			wrong = a.SHA256
		}
	}
	if wrong == "" {
		t.Fatal("art_new not stored")
	}
	corrupt := filepath.Join(proj.RootPath, ".obelix/artifacts/corrupt.md")
	if err := os.WriteFile(corrupt, []byte("DIFFERENT-CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.deps.Store.CreateArtifact(storage.Artifact{
		ID: "art_new_bad_hash", ProjectID: proj.ID, RunID: "run_probe", Kind: "brief",
		Path: ".obelix/artifacts/corrupt.md", SHA256: wrong, SizeBytes: 0,
		CreatedAt: "2026-12-10T10:00:00.300000000Z",
	}); err != nil {
		t.Fatal(err)
	}
	_, _, err = upstreamDocs(t, e, proj, "brief")
	if !errors.Is(err, ErrUpstreamIntegrity) || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("err = %v, want hash integrity failure without fallback", err)
	}
}
