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
