package evidence

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obelix-agency/obelix/internal/artifact"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/workflow"
)

type env struct {
	store *storage.Store
	proj  *storage.Project
}

func newEnv(t *testing.T) *env {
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
	proj := &storage.Project{ID: "prj_1", Name: "alpha", RootPath: dir, CreatedAt: "t", UpdatedAt: "t"}
	if err := store.CreateProject(*proj); err != nil {
		t.Fatal(err)
	}
	return &env{store: store, proj: proj}
}

func (e *env) addArtifact(t *testing.T, runID, kind, subDir, content string) {
	t.Helper()
	svc := artifact.New(e.store, core.SystemClock())
	if _, err := svc.Save(e.proj, kind, subDir, content, runID); err != nil {
		t.Fatalf("save artifact: %v", err)
	}
}

func TestEvaluatePassesWithRequiredSections(t *testing.T) {
	e := newEnv(t)
	e.addArtifact(t, "run_1", "brief", "discovery", "# Brief\n\n## Opportunity brief\n\nThe idea.\n\n## Objectives\n\n- ship it\n")

	res, err := Evaluate(e.proj, "run_1", []workflow.Check{
		{Criterion: "opportunity brief captured", Kind: workflow.CheckArtifactExists, Artifact: "brief", Contains: []string{"## Opportunity brief", "## Objectives"}},
	}, e.store)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if len(res) != 1 || res[0].Status != storage.EvidencePassed {
		t.Fatalf("results = %+v", res)
	}
}

func TestEvaluateFailsOnMissingArtifact(t *testing.T) {
	e := newEnv(t)
	res, err := Evaluate(e.proj, "run_1", []workflow.Check{
		{Criterion: "opportunity brief captured", Kind: workflow.CheckArtifactExists, Artifact: "brief"},
	}, e.store)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if res[0].Status != storage.EvidenceFailed || !strings.Contains(res[0].Detail, "no artifact") {
		t.Fatalf("results = %+v", res)
	}
}

func TestEvaluateFailsOnMissingSection(t *testing.T) {
	e := newEnv(t)
	e.addArtifact(t, "run_1", "brief", "discovery", "## Opportunity brief\n\nIncomplete.\n")
	res, err := Evaluate(e.proj, "run_1", []workflow.Check{
		{Criterion: "opportunity brief captured", Kind: workflow.CheckArtifactExists, Artifact: "brief", Contains: []string{"## Objectives"}},
	}, e.store)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != storage.EvidenceFailed || !strings.Contains(res[0].Detail, "## Objectives") {
		t.Fatalf("results = %+v", res)
	}
}

func TestEvaluateUsesLatestAttempt(t *testing.T) {
	e := newEnv(t)
	e.addArtifact(t, "run_1", "brief", "discovery", "incomplete first attempt\n")
	e.addArtifact(t, "run_1", "brief", "discovery", "## Opportunity brief\n\nSecond attempt is complete.\n")
	res, err := Evaluate(e.proj, "run_1", []workflow.Check{
		{Criterion: "opportunity brief captured", Kind: workflow.CheckArtifactExists, Artifact: "brief", Contains: []string{"Second attempt"}},
	}, e.store)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != storage.EvidencePassed {
		t.Fatalf("latest attempt must win: %+v", res)
	}
}

func TestEvaluateIsolatesRuns(t *testing.T) {
	e := newEnv(t)
	e.addArtifact(t, "run_other", "brief", "discovery", "## Opportunity brief\n\nFrom another run.\n")
	res, err := Evaluate(e.proj, "run_1", []workflow.Check{
		{Criterion: "opportunity brief captured", Kind: workflow.CheckArtifactExists, Artifact: "brief"},
	}, e.store)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != storage.EvidenceFailed {
		t.Fatalf("artifacts from other runs must not count: %+v", res)
	}
}

func TestEvaluateRejectsEchoedRequirements(t *testing.T) {
	// A lazy agent that merely echoes the mission satisfies substring
	// matching because the criteria enumeration quotes the section names
	// inline. Section headers must therefore appear at line start.
	e := newEnv(t)
	echoed := "## Exit criteria\n\n1. opportunity brief captured — verified automatically: the \"brief\" artifact must exist and contain: ## Opportunity brief, ## Objectives\n"
	e.addArtifact(t, "run_1", "brief", "discovery", echoed)
	res, err := Evaluate(e.proj, "run_1", []workflow.Check{
		{Criterion: "opportunity brief captured", Kind: workflow.CheckArtifactExists, Artifact: "brief", Contains: []string{"## Opportunity brief", "## Objectives"}},
	}, e.store)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != storage.EvidenceFailed || !strings.Contains(res[0].Detail, "missing required sections") {
		t.Fatalf("echoed requirements must not pass: %+v", res)
	}
}

// TestEvaluateRequiresExactHeading proves a longer heading does not satisfy a
// required shorter heading ("## Objectives and scope" must not pass
// "## Objectives"), nor does a lower-level heading.
func TestEvaluateRequiresExactHeading(t *testing.T) {
	e := newEnv(t)
	e.addArtifact(t, "run_1", "brief", "discovery", "## Objectives and scope\n\nToo broad.\n\n### Objectives\n\nWrong level.\n")
	res, err := Evaluate(e.proj, "run_1", []workflow.Check{
		{Criterion: "opportunity brief captured", Kind: workflow.CheckArtifactExists, Artifact: "brief", Contains: []string{"## Objectives"}},
	}, e.store)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != storage.EvidenceFailed {
		t.Fatalf("a longer or lower-level heading must not satisfy an exact heading: %+v", res)
	}
}

func TestEvaluateUnknownCheckKind(t *testing.T) {
	e := newEnv(t)
	if _, err := Evaluate(e.proj, "run_1", []workflow.Check{
		{Criterion: "x", Kind: "mind_read"},
	}, e.store); err == nil {
		t.Fatal("unknown check kinds must fail loudly")
	}
}

func TestEvaluateRefusesEscapingPath(t *testing.T) {
	e := newEnv(t)
	// A hostile row in the database must not make evidence read outside
	// the project.
	if err := e.store.CreateArtifact(storage.Artifact{
		ID: "art_bad", ProjectID: e.proj.ID, RunID: "run_1", Kind: "brief",
		Path: "../../etc/passwd", SHA256: "x", SizeBytes: 1, CreatedAt: "t",
	}); err != nil {
		t.Fatal(err)
	}
	_, err := Evaluate(e.proj, "run_1", []workflow.Check{
		{Criterion: "opportunity brief captured", Kind: workflow.CheckArtifactExists, Artifact: "brief"},
	}, e.store)
	if err == nil || !strings.Contains(err.Error(), "escapes the project directory") {
		t.Fatalf("escaping path must be refused, got: %v", err)
	}
}

func TestEvaluateMissingFileOnDisk(t *testing.T) {
	e := newEnv(t)
	// Row exists, file was deleted (e.g. partial crash): failed, not error.
	if err := e.store.CreateArtifact(storage.Artifact{
		ID: "art_ghost", ProjectID: e.proj.ID, RunID: "run_1", Kind: "brief",
		Path: ".obelix/artifacts/discovery/ghost.md", SHA256: "x", SizeBytes: 1, CreatedAt: "t",
	}); err != nil {
		t.Fatal(err)
	}
	res, err := Evaluate(e.proj, "run_1", []workflow.Check{
		{Criterion: "opportunity brief captured", Kind: workflow.CheckArtifactExists, Artifact: "brief"},
	}, e.store)
	if err != nil {
		t.Fatalf("unreadable artifact must be a failed check, not an error: %v", err)
	}
	if res[0].Status != storage.EvidenceFailed || !strings.Contains(res[0].Detail, "unreadable") {
		t.Fatalf("results = %+v", res)
	}
}

func (e *env) addStoredArtifact(t *testing.T, id, runID, kind, rel, content, createdAt string) {
	t.Helper()
	full := filepath.Join(e.proj.RootPath, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.store.CreateArtifact(storage.Artifact{
		ID: id, ProjectID: e.proj.ID, RunID: runID, Kind: kind,
		Path: rel, SHA256: "x", SizeBytes: int64(len(content)), CreatedAt: createdAt,
	}); err != nil {
		t.Fatal(err)
	}
}

// TestEvaluateLatestArtifactUsesSQLOrderOnEqualTimestamp is A5-02: when
// several artifacts share an instant, the SQL order (id tie-breaker) decides
// which one is latest. Re-sorting in Go with an unstable comparison would
// silently pick the earlier row.
func TestEvaluateLatestArtifactUsesSQLOrderOnEqualTimestamp(t *testing.T) {
	e := newEnv(t)
	e.addStoredArtifact(t, "art_a", "run_1", "brief", ".obelix/artifacts/a.md", "bad", "2026-12-10T10:00:00.123000000Z")
	e.addStoredArtifact(t, "art_b", "run_1", "brief", ".obelix/artifacts/b.md", "good", "2026-12-10T10:00:00.123000000Z")
	res, err := Evaluate(e.proj, "run_1", []workflow.Check{
		{Criterion: "c", Kind: workflow.CheckArtifactExists, Artifact: "brief", Contains: []string{"good"}},
	}, e.store)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != storage.EvidencePassed {
		t.Fatalf("the higher-id artifact must win the timestamp tie: %+v", res[0])
	}
}

// TestEvaluateLatestArtifactMixedPrecision is A5-02/A5-03 across historical
// and current representations: 123ms precedes 123ms+1ns even though the raw
// strings compare the other way round.
func TestEvaluateLatestArtifactMixedPrecision(t *testing.T) {
	e := newEnv(t)
	e.addStoredArtifact(t, "art_legacy", "run_1", "brief", ".obelix/artifacts/legacy.md", "bad", "2026-12-10T10:00:00.123Z")
	e.addStoredArtifact(t, "art_current", "run_1", "brief", ".obelix/artifacts/current.md", "good", "2026-12-10T10:00:00.123000001Z")
	res, err := Evaluate(e.proj, "run_1", []workflow.Check{
		{Criterion: "c", Kind: workflow.CheckArtifactExists, Artifact: "brief", Contains: []string{"good"}},
	}, e.store)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != storage.EvidencePassed {
		t.Fatalf("the nanosecond-later artifact must win: %+v", res[0])
	}
}

// TestEvaluateLatestArtifactVariableWidth covers the historical
// time.RFC3339Nano form: ".1Z" is 100ms, not a string suffix after
// ".100000001Z".
func TestEvaluateLatestArtifactVariableWidth(t *testing.T) {
	e := newEnv(t)
	e.addStoredArtifact(t, "art_legacy", "run_1", "brief", ".obelix/artifacts/legacy.md", "bad", "2026-12-10T10:00:00.1Z")
	e.addStoredArtifact(t, "art_current", "run_1", "brief", ".obelix/artifacts/current.md", "good", "2026-12-10T10:00:00.100000001Z")
	res, err := Evaluate(e.proj, "run_1", []workflow.Check{
		{Criterion: "c", Kind: workflow.CheckArtifactExists, Artifact: "brief", Contains: []string{"good"}},
	}, e.store)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != storage.EvidencePassed {
		t.Fatalf("the nanosecond-later artifact must win: %+v", res[0])
	}
}

// TestEvaluateLatestArtifactSingle proves the last-element selection also
// holds for a one-row list.
func TestEvaluateLatestArtifactSingle(t *testing.T) {
	e := newEnv(t)
	e.addStoredArtifact(t, "art_only", "run_1", "brief", ".obelix/artifacts/only.md", "good", "2026-12-10T10:00:00Z")
	res, err := Evaluate(e.proj, "run_1", []workflow.Check{
		{Criterion: "c", Kind: workflow.CheckArtifactExists, Artifact: "brief", Contains: []string{"good"}},
	}, e.store)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != storage.EvidencePassed || !strings.Contains(res[0].Detail, "only.md") {
		t.Fatalf("single artifact result = %+v", res[0])
	}
}

func TestContentHasMarkerIgnoresFencedCode(t *testing.T) {
	content := "## Introduction\n\n" +
		"```markdown\n## Objectives\n```\n\n" +
		"~~~\n## Objectives\n~~~\n"
	if contentHasMarker(content, "## Objectives") {
		t.Fatal("a heading quoted inside a fenced code block must not satisfy the check")
	}
	content += "\n## Objectives\n"
	if !contentHasMarker(content, "## Objectives") {
		t.Fatal("a real heading must satisfy the check")
	}
}

func TestContentHasMarkerNormalizesHeading(t *testing.T) {
	for _, content := range []string{
		"## Objectives ##\n",
		"## Objectives   \n",
		"## Objectives ##   \n",
	} {
		if !contentHasMarker(content, "## Objectives") {
			t.Errorf("heading %q must satisfy the check", content)
		}
	}
	if contentHasMarker("## Objectives and scope\n", "## Objectives") {
		t.Fatal("a longer heading must not satisfy the check")
	}
}
