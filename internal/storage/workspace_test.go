package storage

import (
	"errors"
	"testing"
)

func TestWorkspaceSnapshotRoundTrip(t *testing.T) {
	store, _ := openTestStore(t)
	ws := WorkspaceSnapshot{
		ID: "wsp_1", ProjectID: "prj_1", RunID: "run_1", TaskID: "tsk_1",
		AttemptID: "att_1", Step: "development", Mode: "git-worktree",
		Path: "/tmp/ws", BaseRef: "abc123", Branch: "main", Status: "clean",
		Files: 12, Bytes: 4096, InventoryHash: "hash", State: WorkspaceStatePrepared, CreatedAt: "2026-01-01T00:00:00Z",
	}
	if err := store.CreateWorkspaceSnapshot(ws); err != nil {
		t.Fatalf("CreateWorkspaceSnapshot: %v", err)
	}
	got, err := store.GetWorkspaceSnapshot(ws.ID)
	if err != nil {
		t.Fatalf("GetWorkspaceSnapshot: %v", err)
	}
	if got != ws {
		t.Errorf("round trip mismatch:\n got %+v\nwant %+v", got, ws)
	}
	list, err := store.ListRunWorkspaces("run_1")
	if err != nil || len(list) != 1 || list[0].ID != ws.ID {
		t.Fatalf("ListRunWorkspaces = %+v, %v", list, err)
	}
	if _, err := store.GetWorkspaceSnapshot("ghost"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing workspace err = %v, want ErrNotFound", err)
	}
}

func TestChangeSetRoundTripAndFiles(t *testing.T) {
	store, _ := openTestStore(t)
	cs := ChangeSet{
		ID: "chs_1", ProjectID: "prj_1", RunID: "run_1", TaskID: "tsk_1",
		AttemptID: "att_1", Step: "development", WorkspaceID: "wsp_1",
		AgentID: "engineering", Status: ChangeSetCaptured,
		FilesAdded: 1, FilesModified: 1, FilesDeleted: 0, FilesRenamed: 1,
		PatchSHA256: "patchhash", Patch: "diff here", Findings: "[]",
		CreatedAt: "2026-01-01T00:00:00Z",
	}
	files := []ChangedFile{
		{ID: "chf_1", ChangeSetID: cs.ID, Path: "new.txt", Status: ChangeCreated, SHA256: "a", Size: 3, Mode: "0644", Patch: "+new", CreatedAt: cs.CreatedAt},
		{ID: "chf_2", ChangeSetID: cs.ID, Path: "bin.dat", Status: ChangeModified, Binary: true, SHA256: "b", CreatedAt: cs.CreatedAt},
	}
	if err := store.CreateChangeSet(cs, files); err != nil {
		t.Fatalf("CreateChangeSet: %v", err)
	}
	got, err := store.GetChangeSet(cs.ID)
	if err != nil {
		t.Fatalf("GetChangeSet: %v", err)
	}
	if got != cs {
		t.Errorf("round trip mismatch:\n got %+v\nwant %+v", got, cs)
	}

	list, err := store.ListChangedFiles(cs.ID)
	if err != nil {
		t.Fatalf("ListChangedFiles: %v", err)
	}
	if len(list) != 2 || list[0].Path != "bin.dat" || list[1].Path != "new.txt" {
		t.Fatalf("changed files = %+v", list)
	}
	if !list[0].Binary {
		t.Error("binary flag was lost")
	}
	if list[1].Patch != "+new" {
		t.Errorf("patch = %q", list[1].Patch)
	}

	if err := store.SetChangeSetStatus(cs.ID, ChangeSetVerified); err != nil {
		t.Fatalf("SetChangeSetStatus: %v", err)
	}
	got, _ = store.GetChangeSet(cs.ID)
	if got.Status != ChangeSetVerified {
		t.Errorf("status = %q", got.Status)
	}

	byRun, err := store.ListRunChangeSets("run_1")
	if err != nil || len(byRun) != 1 {
		t.Fatalf("ListRunChangeSets = %+v, %v", byRun, err)
	}
	byProject, err := store.ListProjectChangeSets("prj_1")
	if err != nil || len(byProject) != 1 {
		t.Fatalf("ListProjectChangeSets = %+v, %v", byProject, err)
	}
	if _, err := store.GetChangeSet("ghost"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing change set err = %v, want ErrNotFound", err)
	}
	if err := store.SetChangeSetStatus("ghost", ChangeSetVerified); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing status update err = %v, want ErrNotFound", err)
	}
}

func TestChangeSetInsertIsAtomic(t *testing.T) {
	store, _ := openTestStore(t)
	cs := ChangeSet{ID: "chs_1", ProjectID: "prj_1", Status: ChangeSetCaptured, CreatedAt: "2026-01-01T00:00:00Z"}
	files := []ChangedFile{
		{ID: "chf_1", ChangeSetID: cs.ID, Path: "a", Status: ChangeCreated},
		{ID: "chf_1", ChangeSetID: cs.ID, Path: "b", Status: ChangeCreated},
	}
	if err := store.CreateChangeSet(cs, files); err == nil {
		t.Fatal("duplicate file id must fail")
	}
	if _, err := store.GetChangeSet(cs.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("failed insert left a change set behind: %v", err)
	}
}
