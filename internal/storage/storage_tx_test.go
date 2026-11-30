package storage

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTxCommitsAllWrites(t *testing.T) {
	s, _ := openTestStore(t)
	err := s.Tx(func(tx *Store) error {
		if err := tx.CreateProject(Project{ID: "prj_tx", Name: "tx", RootPath: "/tmp/tx", CreatedAt: "t", UpdatedAt: "t"}); err != nil {
			return err
		}
		_, err := tx.AppendEvent(Event{OccurredAt: "t", ProjectID: "prj_tx", Actor: "obelix", Kind: "test.kind", Subject: "s"})
		return err
	})
	if err != nil {
		t.Fatalf("Tx: %v", err)
	}
	if _, err := s.GetProject("prj_tx"); err != nil {
		t.Errorf("project not committed: %v", err)
	}
	if n, _ := s.CountEvents(); n != 1 {
		t.Errorf("event count = %d, want 1", n)
	}
}

func TestTxRollsBackOnError(t *testing.T) {
	s, _ := openTestStore(t)
	boom := errors.New("boom")
	err := s.Tx(func(tx *Store) error {
		if err := tx.CreateProject(Project{ID: "prj_rb", Name: "rb", RootPath: "/tmp/rb", CreatedAt: "t", UpdatedAt: "t"}); err != nil {
			return err
		}
		_, _ = tx.AppendEvent(Event{OccurredAt: "t", Kind: "test.kind", Subject: "s"})
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Tx error = %v, want the original error", err)
	}
	if _, err := s.GetProject("prj_rb"); !errors.Is(err, ErrNotFound) {
		t.Errorf("project must be rolled back, got: %v", err)
	}
	if n, _ := s.CountEvents(); n != 0 {
		t.Errorf("event count = %d, want 0 (rolled back)", n)
	}
}

func TestTxRejectsNesting(t *testing.T) {
	s, _ := openTestStore(t)
	err := s.Tx(func(tx *Store) error {
		return tx.Tx(func(inner *Store) error { return nil })
	})
	if !errors.Is(err, ErrNestedTx) {
		t.Fatalf("nested Tx = %v, want ErrNestedTx", err)
	}
}

func TestUpdateRunRuntimeCAS(t *testing.T) {
	s, _ := openTestStore(t)
	fixture := runFixture(t, s)

	// Correct expected status: every runtime field is persisted.
	upd := *fixture
	upd.Status = RunAwaitingApproval
	upd.Error = "e"
	upd.FinishedAt = "f"
	if err := s.UpdateRunRuntime(upd, RunRunning); err != nil {
		t.Fatalf("UpdateRunRuntime: %v", err)
	}
	got, _ := s.GetRun(fixture.ID)
	if got.Status != RunAwaitingApproval || got.Error != "e" || got.PID != 4242 || got.OwnerID != "own_1" {
		t.Errorf("runtime fields not persisted: %+v", got)
	}

	// Stale observation (the row already moved on): nothing is written.
	stale := *fixture
	stale.Status = RunFailed
	stale.Error = "should not persist"
	if err := s.UpdateRunRuntime(stale, RunRunning); !errors.Is(err, ErrStatusConflict) {
		t.Fatalf("stale update = %v, want ErrStatusConflict", err)
	}
	got, _ = s.GetRun(fixture.ID)
	if got.Error != "e" || got.Status != RunAwaitingApproval {
		t.Errorf("stale update must not write, got %+v", got)
	}
}

func TestMigrateFromPreviousVersionKeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "obelix.db")
	if err := mkDataDir(path); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a database created by the previous release (schema v2).
	if err := s.migrateUpTo(2); err != nil {
		t.Fatalf("migrateUpTo(2): %v", err)
	}
	if err := s.CreateProject(Project{ID: "prj_old", Name: "old", RootPath: "/tmp/old", CreatedAt: "t", UpdatedAt: "t"}); err != nil {
		t.Fatal(err)
	}
	// Rows inserted with the v2 column set, before the new columns exist.
	if _, err := s.db.Exec(`INSERT INTO workflows (id, project_id, name, definition, created_at)
		VALUES ('wfl_old', 'prj_old', 'standard', '{}', 't')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO workflow_runs (id, workflow_id, project_id, current_state, status, started_at, updated_at)
		VALUES ('run_old', 'wfl_old', 'prj_old', 'discovery', 'running', 't', 't')`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// The new binary migrates to v3 without touching existing data.
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if err := s2.Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	v, _ := s2.CurrentVersion()
	if v != len(migrations) {
		t.Errorf("schema version = %d, want %d", v, len(migrations))
	}
	got, err := s2.GetRun("run_old")
	if err != nil {
		t.Fatalf("pre-existing run lost: %v", err)
	}
	if got.OwnerID != "" || got.Options != "{}" {
		t.Errorf("new columns must get their defaults, got %+v", got)
	}
}

func TestEvidenceLifecycle(t *testing.T) {
	s, _ := openTestStore(t)
	fixture := runFixture(t, s)

	rows := []Evidence{
		{ID: "evd_1", RunID: fixture.ID, State: "discovery", Criterion: "opportunity brief captured", Mechanism: "artifact_exists", Status: EvidencePassed, CreatedAt: "t", UpdatedAt: "t"},
		{ID: "evd_2", RunID: fixture.ID, State: "discovery", Criterion: "idea challenged and validated", Mechanism: "human", Status: EvidencePendingHumanReview, CreatedAt: "t", UpdatedAt: "t"},
	}
	if err := s.ReplaceEvidence(fixture.ID, "discovery", rows); err != nil {
		t.Fatalf("ReplaceEvidence: %v", err)
	}
	list, err := s.ListEvidence(fixture.ID, "discovery")
	if err != nil || len(list) != 2 {
		t.Fatalf("ListEvidence = %v, %v", list, err)
	}

	// A failed check must never be promoted by an approval.
	rows[0].Status = EvidenceFailed
	if err := s.ReplaceEvidence(fixture.ID, "discovery", rows); err != nil {
		t.Fatal(err)
	}
	n, err := s.BumpEvidenceToPassed(fixture.ID, "discovery", "tobi", "apr_1", "t2")
	if err != nil {
		t.Fatalf("BumpEvidenceToPassed: %v", err)
	}
	if n != 1 {
		t.Errorf("promoted %d rows, want only the pending one", n)
	}
	list, _ = s.ListEvidence(fixture.ID, "discovery")
	if list[0].Status != EvidenceFailed {
		t.Errorf("failed evidence must stay failed, got %q", list[0].Status)
	}
	if list[1].Status != EvidencePassed || !strings.Contains(list[1].Detail, "tobi") {
		t.Errorf("pending evidence must be promoted with the decision trace: %+v", list[1])
	}

	// Replacing again removes the previous attempt's rows.
	if err := s.ReplaceEvidence(fixture.ID, "discovery", rows[:1]); err != nil {
		t.Fatal(err)
	}
	list, _ = s.ListEvidence(fixture.ID, "discovery")
	if len(list) != 1 {
		t.Errorf("replace must supersede, got %d rows", len(list))
	}
}

// TestEvidenceIsolatedPerState guards the isolation of evidence between
// workflow steps: a decision or a replacement on one step must never
// touch the evidence of another step.
func TestEvidenceIsolatedPerState(t *testing.T) {
	s, _ := openTestStore(t)
	fixture := runFixture(t, s)

	discoveryRows := []Evidence{
		{ID: "evd_d1", RunID: fixture.ID, State: "discovery", Criterion: "opportunity brief captured", Mechanism: "human", Status: EvidencePendingHumanReview, CreatedAt: "t", UpdatedAt: "t"},
	}
	specificationRows := []Evidence{
		{ID: "evd_s1", RunID: fixture.ID, State: "specification", Criterion: "specification written", Mechanism: "human", Status: EvidencePendingHumanReview, CreatedAt: "t", UpdatedAt: "t"},
	}
	if err := s.ReplaceEvidence(fixture.ID, "discovery", discoveryRows); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceEvidence(fixture.ID, "specification", specificationRows); err != nil {
		t.Fatal(err)
	}

	// Approving discovery promotes discovery evidence only.
	n, err := s.BumpEvidenceToPassed(fixture.ID, "discovery", "tobi", "apr_d", "t2")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("promoted %d rows, want 1", n)
	}
	discovery, err := s.ListEvidence(fixture.ID, "discovery")
	if err != nil {
		t.Fatal(err)
	}
	specification, err := s.ListEvidence(fixture.ID, "specification")
	if err != nil {
		t.Fatal(err)
	}
	if discovery[0].Status != EvidencePassed {
		t.Errorf("discovery evidence must be promoted, got %q", discovery[0].Status)
	}
	if specification[0].Status != EvidencePendingHumanReview || specification[0].Detail != "" {
		t.Errorf("specification evidence must be untouched by the discovery approval: %+v", specification[0])
	}

	// Replacing discovery evidence must not touch specification evidence.
	if err := s.ReplaceEvidence(fixture.ID, "discovery", []Evidence{
		{ID: "evd_d2", RunID: fixture.ID, State: "discovery", Criterion: "opportunity brief captured", Mechanism: "artifact_exists", Status: EvidenceFailed, Detail: "retry", CreatedAt: "t3", UpdatedAt: "t3"},
	}); err != nil {
		t.Fatal(err)
	}
	specAfter, err := s.ListEvidence(fixture.ID, "specification")
	if err != nil {
		t.Fatal(err)
	}
	if len(specAfter) != 1 || specAfter[0].ID != "evd_s1" || specAfter[0].Status != EvidencePendingHumanReview {
		t.Errorf("specification evidence must be untouched by the discovery replace: %+v", specAfter)
	}
}

// TestDeleteArtifactPreservesAuditTrail guards the audit requirement: a
// deleted artifact row must not destroy the history needed to audit the
// run — the artifact.saved event and the recorded evidence survive.
func TestDeleteArtifactPreservesAuditTrail(t *testing.T) {
	s, _ := openTestStore(t)
	fixture := runFixture(t, s)

	if err := s.CreateArtifact(Artifact{
		ID: "art_1", ProjectID: fixture.ProjectID, RunID: fixture.ID,
		Kind: "brief", Path: ".obelix/artifacts/discovery/brief.md",
		SHA256: "abc", SizeBytes: 3, CreatedAt: "t",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendEvent(Event{
		OccurredAt: "t", ProjectID: fixture.ProjectID, Actor: "obelix",
		Kind: "artifact.saved", Subject: "brief",
		Payload: `{"artifact_id":"art_1","run_id":"` + fixture.ID + `"}`,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceEvidence(fixture.ID, "discovery", []Evidence{
		{ID: "evd_t1", RunID: fixture.ID, State: "discovery", Criterion: "opportunity brief captured", Mechanism: "artifact_exists", Status: EvidencePassed, Detail: "brief.md", CreatedAt: "t", UpdatedAt: "t"},
	}); err != nil {
		t.Fatal(err)
	}

	// Delete the artifact row (compensation path).
	if err := s.DeleteArtifact("art_1"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteArtifact("art_1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("double delete must be ErrNotFound, got %v", err)
	}

	// The audit trail survives the deletion.
	arts, err := s.ListArtifacts(fixture.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if len(arts) != 0 {
		t.Errorf("the artifact row must be deleted, got %v", arts)
	}
	events, err := s.ListEvents(fixture.ProjectID, 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		if e.Kind == "artifact.saved" && strings.Contains(e.Payload, "art_1") {
			found = true
		}
	}
	if !found {
		t.Errorf("the artifact.saved event must survive the deletion: %+v", events)
	}
	evidence, err := s.ListEvidence(fixture.ID, "discovery")
	if err != nil {
		t.Fatal(err)
	}
	if len(evidence) != 1 || evidence[0].Status != EvidencePassed || evidence[0].Detail != "brief.md" {
		t.Errorf("the recorded evidence must survive the deletion: %+v", evidence)
	}
}

// runFixture stores a project and one running run for run-related tests.
func runFixture(t *testing.T, s *Store) *WorkflowRun {
	t.Helper()
	if err := s.CreateProject(Project{ID: "prj_1", Name: "alpha", RootPath: "/tmp/alpha", CreatedAt: "t", UpdatedAt: "t"}); err != nil {
		t.Fatal(err)
	}
	wid, err := s.EnsureWorkflow("prj_1", "wfl_1", "standard", "{}", "t")
	if err != nil {
		t.Fatal(err)
	}
	r := WorkflowRun{ID: "run_1", WorkflowID: wid, ProjectID: "prj_1", CurrentState: "discovery", Status: RunRunning,
		StartedAt: "t", UpdatedAt: "t", OwnerID: "own_1", PID: 4242, Options: "{}"}
	if err := s.CreateRun(r); err != nil {
		t.Fatal(err)
	}
	return &r
}

func mkDataDir(path string) error {
	return os.MkdirAll(filepath.Dir(path), 0o755)
}
