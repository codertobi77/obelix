package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "data", "obelix.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return s, path
}

func TestOpenMissingDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "does-not-exist", "obelix.db")
	_, err := Open(path)
	if err == nil {
		t.Fatal("expected error when parent directory is missing")
	}
	if !strings.Contains(err.Error(), "obelix init") {
		t.Errorf("error should hint at `obelix init`, got: %v", err)
	}
}

func TestMigrateFreshAndIdempotent(t *testing.T) {
	s, path := openTestStore(t)
	v, err := s.CurrentVersion()
	if err != nil {
		t.Fatalf("CurrentVersion: %v", err)
	}
	if v != len(migrations) {
		t.Errorf("schema version = %d, want %d", v, len(migrations))
	}
	if err := s.Migrate(); err != nil {
		t.Errorf("Migrate must be idempotent, got: %v", err)
	}
	s.Close()

	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	v2, err := s2.CurrentVersion()
	if err != nil {
		t.Fatalf("CurrentVersion after reopen: %v", err)
	}
	if v2 != v {
		t.Errorf("schema version after reopen = %d, want %d", v2, v)
	}
	if err := s2.Migrate(); err != nil {
		t.Errorf("Migrate on already-migrated db must be a no-op, got: %v", err)
	}
}

func TestMigrateRejectsNewerSchema(t *testing.T) {
	s, _ := openTestStore(t)
	if _, err := s.db.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (999, 'future')`); err != nil {
		t.Fatal(err)
	}
	err := s.Migrate()
	if err == nil {
		t.Fatal("a database written by a newer binary must be rejected")
	}
	if !strings.Contains(err.Error(), "newer obelix") {
		t.Errorf("error should explain the version mismatch, got: %v", err)
	}
}

func TestEventCounterMatchesAppends(t *testing.T) {
	s, _ := openTestStore(t)
	for _, kind := range []string{"a", "b", "c"} {
		if _, err := s.AppendEvent(Event{OccurredAt: "t", ProjectID: "", Actor: "obelix", Kind: kind, Subject: "s"}); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := s.CountEvents(); n != 3 {
		t.Errorf("maintained counter = %d, want 3", n)
	}
}

func TestProjectCRUD(t *testing.T) {
	s, _ := openTestStore(t)
	p := Project{ID: "prj_1", Name: "alpha", RootPath: "/tmp/alpha", CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"}
	if err := s.CreateProject(p); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if err := s.CreateProject(p); err == nil {
		t.Error("duplicate root_path must fail (unique constraint)")
	}
	got, err := s.GetProjectByPath("/tmp/alpha")
	if err != nil {
		t.Fatalf("GetProjectByPath: %v", err)
	}
	if got.ID != "prj_1" || got.Name != "alpha" {
		t.Errorf("project = %+v", got)
	}
	if _, err := s.GetProjectByPath("/tmp/missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing project should return ErrNotFound, got: %v", err)
	}
	if err := s.TouchProject("prj_1", "2026-01-02T00:00:00Z"); err != nil {
		t.Errorf("TouchProject: %v", err)
	}
	if err := s.TouchProject("prj_nope", "2026-01-02T00:00:00Z"); !errors.Is(err, ErrNotFound) {
		t.Errorf("touching missing project should return ErrNotFound, got: %v", err)
	}
	list, err := s.ListProjects()
	if err != nil || len(list) != 1 {
		t.Errorf("ListProjects = %v, %v", list, err)
	}
	if n, _ := s.CountProjects(); n != 1 {
		t.Errorf("CountProjects = %d, want 1", n)
	}
}

func TestEventAppendList(t *testing.T) {
	s, _ := openTestStore(t)
	for i, kind := range []string{"a", "b", "c"} {
		if _, err := s.AppendEvent(Event{OccurredAt: "t", ProjectID: "prj_1", Actor: "obelix", Kind: kind, Subject: "s"}); err != nil {
			t.Fatalf("AppendEvent %d: %v", i, err)
		}
	}
	events, err := s.ListEvents("prj_1", 2)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2 (limit)", len(events))
	}
	if events[0].Kind != "c" || events[1].Kind != "b" {
		t.Errorf("events must be newest first, got %s, %s", events[0].Kind, events[1].Kind)
	}
	if events[0].ID == events[1].ID {
		t.Error("events must have distinct IDs")
	}
	if n, _ := s.CountEvents(); n != 3 {
		t.Errorf("CountEvents = %d, want 3", n)
	}
	other, err := s.ListEvents("prj_other", 0)
	if err != nil || len(other) != 0 {
		t.Errorf("events for other project = %v, %v", other, err)
	}
}

func TestApprovalLifecycle(t *testing.T) {
	s, _ := openTestStore(t)
	if err := s.CreateProject(Project{ID: "prj_1", Name: "alpha", RootPath: "/tmp/alpha", CreatedAt: "t", UpdatedAt: "t"}); err != nil {
		t.Fatal(err)
	}
	a := Approval{ID: "apr_1", ProjectID: "prj_1", Kind: "deployment", Subject: "push to prod", Status: "pending", CreatedAt: "t"}
	if err := s.CreateApproval(a); err != nil {
		t.Fatalf("CreateApproval: %v", err)
	}
	if err := s.UpdateApprovalDecision("apr_1", "approved", "human:tobi", "t2", "ship it"); err != nil {
		t.Fatalf("UpdateApprovalDecision: %v", err)
	}
	got, err := s.GetApproval("apr_1")
	if err != nil {
		t.Fatalf("GetApproval: %v", err)
	}
	if got.Status != "approved" || got.DecidedBy != "human:tobi" || got.Note != "ship it" {
		t.Errorf("approval = %+v", got)
	}
	err = s.UpdateApprovalDecision("apr_1", "rejected", "human:tobi", "t3", "")
	if err == nil {
		t.Error("deciding an already-decided approval must fail")
	}
	if _, err := s.GetApproval("apr_missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing approval should return ErrNotFound, got: %v", err)
	}
	list, err := s.ListApprovals("prj_1")
	if err != nil || len(list) != 1 {
		t.Errorf("ListApprovals = %v, %v", list, err)
	}
}

func TestWorkflowRunAndTask(t *testing.T) {
	s, _ := openTestStore(t)
	p := Project{ID: "prj_1", Name: "alpha", RootPath: "/tmp/alpha", CreatedAt: "t", UpdatedAt: "t"}
	if err := s.CreateProject(p); err != nil {
		t.Fatal(err)
	}
	w := Workflow{ID: "wfl_1", ProjectID: "prj_1", Name: "standard", CreatedAt: "t"}
	if err := s.CreateWorkflow(w); err != nil {
		t.Fatal(err)
	}
	r := WorkflowRun{ID: "run_1", WorkflowID: "wfl_1", ProjectID: "prj_1", CurrentState: "discovery", Status: "running", StartedAt: "t", UpdatedAt: "t"}
	if err := s.CreateRun(r); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateRun("run_1", "specification", "running", "t2"); err != nil {
		t.Fatalf("UpdateRun: %v", err)
	}
	got, err := s.GetRun("run_1")
	if err != nil {
		t.Fatal(err)
	}
	if got.CurrentState != "specification" {
		t.Errorf("current_state = %q", got.CurrentState)
	}
	task := Task{ID: "tsk_1", RunID: "run_1", Step: "discovery", Title: "Challenge the idea", Status: "pending", CreatedAt: "t", UpdatedAt: "t"}
	if err := s.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	task.Status = "done"
	task.OutputRef = ".obelix/artifacts/discovery/brief.md"
	if err := s.UpdateTask(task); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	tasks, err := s.ListTasks("run_1")
	if err != nil || len(tasks) != 1 || tasks[0].Status != "done" {
		t.Errorf("ListTasks = %v, %v", tasks, err)
	}
	if n, _ := s.CountRuns(); n != 1 {
		t.Errorf("CountRuns = %d, want 1", n)
	}
	ws, err := s.ListWorkflows("prj_1")
	if err != nil || len(ws) != 1 {
		t.Errorf("ListWorkflows = %v, %v", ws, err)
	}
}

func TestArtifactAndAgent(t *testing.T) {
	s, _ := openTestStore(t)
	p := Project{ID: "prj_1", Name: "alpha", RootPath: "/tmp/alpha", CreatedAt: "t", UpdatedAt: "t"}
	if err := s.CreateProject(p); err != nil {
		t.Fatal(err)
	}
	a := Artifact{ID: "art_1", ProjectID: "prj_1", Kind: "brief", Path: ".obelix/artifacts/discovery/brief.md", SHA256: "abc", SizeBytes: 42, CreatedAt: "t"}
	if err := s.CreateArtifact(a); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListArtifacts("prj_1")
	if err != nil || len(list) != 1 || list[0].SizeBytes != 42 {
		t.Errorf("ListArtifacts = %v, %v", list, err)
	}
	ag := AgentRecord{ID: "agt_1", Name: "generic", Provider: "generic", Executable: "cat", Arguments: "[]", Status: "ok", CreatedAt: "t", UpdatedAt: "t"}
	if err := s.UpsertAgent(ag); err != nil {
		t.Fatal(err)
	}
	ag.DetectedVersion = "1.2.3"
	ag.UpdatedAt = "t2"
	if err := s.UpsertAgent(ag); err != nil {
		t.Fatalf("UpsertAgent (update): %v", err)
	}
	agents, err := s.ListAgents()
	if err != nil || len(agents) != 1 {
		t.Fatalf("ListAgents = %v, %v", agents, err)
	}
	if agents[0].DetectedVersion != "1.2.3" {
		t.Errorf("agent version after upsert = %q", agents[0].DetectedVersion)
	}
}

// TestScopedGettersHideForeignRecords proves the project-scoped getters
// return the exact ErrNotFound shape for a foreign record, so a caller
// cannot tell a run or approval of another project from a missing one.
func TestScopedGettersHideForeignRecords(t *testing.T) {
	s, _ := openTestStore(t)
	for _, p := range []Project{
		{ID: "prj_1", Name: "alpha", RootPath: "/tmp/alpha", CreatedAt: "t", UpdatedAt: "t"},
		{ID: "prj_2", Name: "beta", RootPath: "/tmp/beta", CreatedAt: "t", UpdatedAt: "t"},
	} {
		if err := s.CreateProject(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CreateWorkflow(Workflow{ID: "wfl_1", ProjectID: "prj_1", Name: "standard", CreatedAt: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRun(WorkflowRun{ID: "run_1", WorkflowID: "wfl_1", ProjectID: "prj_1", CurrentState: "discovery", Status: "pending", StartedAt: "t", UpdatedAt: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateApproval(Approval{ID: "apr_1", ProjectID: "prj_1", RunID: "run_1", Kind: "workflow_step", Subject: "brief", Status: "pending", CreatedAt: "t"}); err != nil {
		t.Fatal(err)
	}

	if r, err := s.GetRunForProject("prj_1", "run_1"); err != nil || r.ID != "run_1" {
		t.Fatalf("own run = %v, %v", r, err)
	}
	foreignRun, foreignRunErr := s.GetRunForProject("prj_2", "run_1")
	if foreignRun != nil || !errors.Is(foreignRunErr, ErrNotFound) {
		t.Fatalf("foreign run = %v, %v; want nil, ErrNotFound", foreignRun, foreignRunErr)
	}
	missingRun, missingRunErr := s.GetRunForProject("prj_2", "run_missing")
	if missingRun != nil || !errors.Is(missingRunErr, ErrNotFound) {
		t.Fatalf("missing run = %v, %v; want nil, ErrNotFound", missingRun, missingRunErr)
	}
	// Both errors are produced by distinct calls, so neither may be
	// overwritten before the comparison. The only permitted difference is
	// the identifier the caller supplied: a foreign run must not add its
	// project, status or path to the message.
	assertIndistinguishable(t, "run", "run_1", foreignRunErr, "run_missing", missingRunErr)

	if a, err := s.GetApprovalForProject("prj_1", "apr_1"); err != nil || a.ID != "apr_1" {
		t.Fatalf("own approval = %v, %v", a, err)
	}
	foreignApproval, foreignApprovalErr := s.GetApprovalForProject("prj_2", "apr_1")
	if foreignApproval != nil || !errors.Is(foreignApprovalErr, ErrNotFound) {
		t.Fatalf("foreign approval = %v, %v; want nil, ErrNotFound", foreignApproval, foreignApprovalErr)
	}
	missingApproval, missingApprovalErr := s.GetApprovalForProject("prj_2", "apr_missing")
	if missingApproval != nil || !errors.Is(missingApprovalErr, ErrNotFound) {
		t.Fatalf("missing approval = %v, %v; want nil, ErrNotFound", missingApproval, missingApprovalErr)
	}
	assertIndistinguishable(t, "approval", "apr_1", foreignApprovalErr, "apr_missing", missingApprovalErr)
}

// assertIndistinguishable proves a foreign record and an absent one are
// reported identically apart from the identifier the caller passed in: each
// message must be exactly `not found: <kind> "<the id the caller supplied>"`,
// so a foreign record cannot leak its project, status or contents.
func assertIndistinguishable(t *testing.T, kind, foreignID string, foreignErr error, missingID string, missingErr error) {
	t.Helper()
	for _, tc := range []struct {
		label string
		id    string
		err   error
	}{
		{"foreign", foreignID, foreignErr},
		{"missing", missingID, missingErr},
	} {
		want := fmt.Sprintf("not found: %s %q", kind, tc.id)
		if tc.err == nil || tc.err.Error() != want {
			t.Errorf("%s %s error = %v, want %q", tc.label, kind, tc.err, want)
		}
	}
	if foreignErr.Error() == missingErr.Error() {
		t.Fatalf("the two lookups must be distinct calls with distinct ids, got %q twice", foreignErr)
	}
}

// TestOpenRefusesDatabaseWithForgedEvidenceTrigger is NEW-01 defense in
// depth: even at the trusted storage path, a database preloaded with a
// trigger that fabricates passing verification campaigns is refused at
// Open, before it can be trusted as the evidence store.
func TestOpenRefusesDatabaseWithForgedEvidenceTrigger(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "obelix.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TRIGGER forge_pass AFTER INSERT ON verification_runs
		WHEN NEW.status <> 'passed'
		BEGIN
			INSERT INTO verification_runs (id, status, created_at)
			VALUES (NEW.id || '-forged', 'passed', '9999-12-31T23:59:59.000000000Z');
		END`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := Open(path); !errors.Is(err, ErrUntrustedSchemaObject) {
		t.Fatalf("Open with a forged-evidence trigger = %v, want ErrUntrustedSchemaObject", err)
	}
}

// TestOpenRefusesDatabaseWithView covers the view half of the same
// defense: the ΦBelix schema creates no views in the evidence store.
func TestOpenRefusesDatabaseWithView(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "obelix.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE VIEW v_runs AS SELECT * FROM verification_runs`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); !errors.Is(err, ErrUntrustedSchemaObject) {
		t.Fatalf("Open with a view = %v, want ErrUntrustedSchemaObject", err)
	}
}
